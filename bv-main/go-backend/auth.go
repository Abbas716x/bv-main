package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	sessionTTL     = 12 * time.Hour
	loginWindow    = time.Minute
	maxLoginTries  = 5
	passwordRounds = 100000
)

type session struct {
	role     string
	branchID string
	status   string
}

func newSession(db *sql.DB, role, branchID string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(token))
	expires := time.Now().Add(sessionTTL).Unix()
	_, err := db.Exec(`INSERT INTO auth_sessions (token_hash, role, branch_id, expires_at) VALUES (?, ?, NULLIF(?, ''), ?)`,
		base64.RawURLEncoding.EncodeToString(hash[:]), role, branchID, expires)
	if err != nil {
		return "", err
	}
	return token, nil
}

func getSession(db *sql.DB, token string) (*session, error) {
	if token == "" {
		return nil, nil
	}
	hash := sha256.Sum256([]byte(token))
	hashText := base64.RawURLEncoding.EncodeToString(hash[:])
	var role string
	var branchID sql.NullString
	var expires int64
	var branchStatus sql.NullString
	err := db.QueryRow(`
		SELECT s.role, s.branch_id, s.expires_at, b.status
		FROM auth_sessions s LEFT JOIN branches b ON b.id = s.branch_id
		WHERE s.token_hash = ?
	`, hashText).Scan(&role, &branchID, &expires, &branchStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if expires <= time.Now().Unix() {
		_, err = db.Exec(`DELETE FROM auth_sessions WHERE token_hash = ?`, hashText)
		return nil, err
	}
	current := &session{role: role, branchID: branchID.String}
	if role == "branch" && branchStatus.String != "active" {
		current.status = branchStatus.String
		if current.status == "" {
			current.status = "missing"
		}
	}
	return current, nil
}

func bearerToken(value string) string {
	const prefix = "Bearer "
	if !strings.HasPrefix(value, prefix) {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(value, prefix))
}

func requireRole(current *session, role string) error {
	if current == nil || current.role != role {
		if role == "master_admin" {
			return fail(http.StatusUnauthorized, "صلاحية غير مصرح بها. يرجى تسجيل الدخول كمسؤول.")
		}
		return fail(http.StatusUnauthorized, "جلسة الفرع غير صالحة أو منتهية. يرجى تسجيل الدخول مجدداً.")
	}
	return nil
}

func checkRateLimit(db *sql.DB, ip string) error {
	now := time.Now().Unix()
	var attempts, resetAt int64
	err := db.QueryRow(`SELECT attempts, reset_at FROM login_attempts WHERE ip = ?`, ip).Scan(&attempts, &resetAt)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && resetAt <= now) {
		_, err = db.Exec(`
			INSERT INTO login_attempts (ip, attempts, reset_at) VALUES (?, 0, ?)
			ON CONFLICT(ip) DO UPDATE SET attempts = 0, reset_at = excluded.reset_at
		`, ip, now+int64(loginWindow.Seconds()))
		return err
	}
	if err != nil {
		return err
	}
	if attempts >= maxLoginTries {
		return fail(http.StatusTooManyRequests, "محاولات كثيرة. يرجى الانتظار دقيقة قبل المحاولة مجدداً.")
	}
	return nil
}

func recordFailedLogin(db *sql.DB, ip string) error {
	now := time.Now().Unix()
	_, err := db.Exec(`
		INSERT INTO login_attempts (ip, attempts, reset_at) VALUES (?, 1, ?)
		ON CONFLICT(ip) DO UPDATE SET
			attempts = CASE WHEN reset_at <= ? THEN 1 ELSE attempts + 1 END,
			reset_at = CASE WHEN reset_at <= ? THEN excluded.reset_at ELSE reset_at END
	`, ip, now+int64(loginWindow.Seconds()), now, now)
	return err
}

func clearFailedLogins(db *sql.DB, ip string) error {
	_, err := db.Exec(`DELETE FROM login_attempts WHERE ip = ?`, ip)
	return err
}

func revokeLegacyAdminSessions(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS app_migrations (
		id TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return err
	}
	var applied int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM app_migrations WHERE id = 'admin-master-key-v1'`).Scan(&applied); err != nil {
		return err
	}
	if applied == 0 {
		if _, err := tx.Exec(`DELETE FROM auth_sessions WHERE role = 'master_admin'`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO app_migrations (id, applied_at) VALUES ('admin-master-key-v1', ?)`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	derived := pbkdf2SHA256([]byte(password), salt, passwordRounds, 32)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", passwordRounds,
		base64.RawURLEncoding.EncodeToString(salt),
		base64.RawURLEncoding.EncodeToString(derived)), nil
}

func verifyPassword(password, stored string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false, nil
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < 10000 || iterations > 500000 {
		return false, nil
	}
	salt, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return false, nil
	}
	expected, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(expected) != 32 {
		return false, nil
	}
	actual := pbkdf2SHA256([]byte(password), salt, iterations, len(expected))
	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

func pbkdf2SHA256(password, salt []byte, iterations, keyLength int) []byte {
	const digestSize = 32
	blocks := (keyLength + digestSize - 1) / digestSize
	result := make([]byte, 0, blocks*digestSize)
	for block := 1; block <= blocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write([]byte{byte(block >> 24), byte(block >> 16), byte(block >> 8), byte(block)})
		current := mac.Sum(nil)
		accumulated := append([]byte(nil), current...)
		for i := 1; i < iterations; i++ {
			mac = hmac.New(sha256.New, password)
			mac.Write(current)
			current = mac.Sum(nil)
			for j := range accumulated {
				accumulated[j] ^= current[j]
			}
		}
		result = append(result, accumulated...)
	}
	return result[:keyLength]
}
