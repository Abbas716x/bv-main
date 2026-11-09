package main

import (
	"context"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

type API struct {
	db                 *sql.DB
	adminMasterKeyHash string
	proxySecret        string
	logger             *slog.Logger
}

type apiError struct {
	status  int
	message string
	extra   map[string]any
}

func (e *apiError) Error() string { return e.message }

func fail(status int, message string) *apiError {
	return &apiError{status: status, message: message}
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	dbPath := envOr("TX71_DB_PATH", filepath.Join("data", "tx71.db"))
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		logger.Error("create database directory", "error", err)
		os.Exit(1)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		logger.Error("open database", "error", err)
		os.Exit(1)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `PRAGMA journal_mode = WAL; PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;`); err != nil {
		logger.Error("configure database", "error", err)
		os.Exit(1)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		logger.Error("apply database schema", "error", err)
		os.Exit(1)
	}
	if err := revokeLegacyAdminSessions(db); err != nil {
		logger.Error("revoke legacy admin sessions", "error", err)
		os.Exit(1)
	}

	api := &API{
		db:                 db,
		adminMasterKeyHash: os.Getenv("ADMIN_MASTER_KEY_HASH"),
		proxySecret:        os.Getenv("TX71_PROXY_SECRET"),
		logger:             logger,
	}
	port := envOr("PORT", "8080")
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           api,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      20 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	logger.Info("TX71 Go API listening", "port", port)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("HTTP server stopped", "error", err)
		os.Exit(1)
	}
}

func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")

	if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
		if err := a.db.PingContext(r.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}

	if a.proxySecret != "" {
		provided := r.Header.Get("X-TX71-Proxy-Secret")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(a.proxySecret)) != 1 {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "غير مصرح"})
			return
		}
	}

	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	defer func() {
		if recovered := recover(); recovered != nil {
			a.logger.Error("request panic", "path", r.URL.Path, "panic", fmt.Sprint(recovered))
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "حدث خطأ غير متوقع في الخادم"})
		}
	}()

	if err := a.handleAPI(w, r); err != nil {
		var expected *apiError
		if errors.As(err, &expected) {
			payload := map[string]any{"ok": false, "error": expected.message}
			for key, value := range expected.extra {
				payload[key] = value
			}
			writeJSON(w, expected.status, payload)
			return
		}
		a.logger.Error("API request failed", "method", r.Method, "path", r.URL.Path, "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "حدث خطأ غير متوقع في الخادم"})
	}
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		return
	}
}

func clientIP(r *http.Request) string {
	if forwarded := strings.TrimSpace(r.Header.Get("CF-Connecting-IP")); forwarded != "" {
		return forwarded
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}
