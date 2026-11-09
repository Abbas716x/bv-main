package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func testAPI(t *testing.T) *API {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &API{
		db:     db,
		logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	}
}

func TestPBKDF2MatchesRFC6070SHA256Vector(t *testing.T) {
	actual := pbkdf2SHA256([]byte("password"), []byte("salt"), 1, 32)
	expected, err := hex.DecodeString("120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, expected) {
		t.Fatalf("unexpected PBKDF2 output: %x", actual)
	}
}

func TestBranchLoginAndTenantDataAuthorization(t *testing.T) {
	api := testAPI(t)
	passwordHash, err := hashPassword("branch-pass")
	if err != nil {
		t.Fatal(err)
	}
	_, err = api.db.Exec(`
		INSERT INTO branches (id, name, username, password_hash, status, created_at)
		VALUES ('branch_1', 'Test Branch', 'test', ?, 'active', '2026-01-01T00:00:00Z')
	`, passwordHash)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(defaultTenantData())
	if _, err := api.db.Exec(`INSERT INTO tenant_data (branch_id, data_json) VALUES ('branch_1', ?)`, string(data)); err != nil {
		t.Fatal(err)
	}

	login := httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(`{"username":"test","password":"branch-pass"}`))
	login.RemoteAddr = "192.0.2.10:1234"
	login.Header.Set("Content-Type", "application/json")
	loginResponse := httptest.NewRecorder()
	api.ServeHTTP(loginResponse, login)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login status = %d, response=%s", loginResponse.Code, loginResponse.Body.String())
	}
	var result struct {
		OK    bool   `json:"ok"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginResponse.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Token == "" {
		t.Fatalf("login did not issue a session: %s", loginResponse.Body.String())
	}

	dataRequest := httptest.NewRequest(http.MethodGet, "/api/branches/branch_1/data", nil)
	dataRequest.Header.Set("Authorization", "Bearer "+result.Token)
	dataResponse := httptest.NewRecorder()
	api.ServeHTTP(dataResponse, dataRequest)
	if dataResponse.Code != http.StatusOK {
		t.Fatalf("tenant data status = %d, response=%s", dataResponse.Code, dataResponse.Body.String())
	}

	otherBranchRequest := httptest.NewRequest(http.MethodGet, "/api/branches/branch_2/data", nil)
	otherBranchRequest.Header.Set("Authorization", "Bearer "+result.Token)
	otherBranchResponse := httptest.NewRecorder()
	api.ServeHTTP(otherBranchResponse, otherBranchRequest)
	if otherBranchResponse.Code != http.StatusUnauthorized {
		t.Fatalf("cross-tenant status = %d, want %d", otherBranchResponse.Code, http.StatusUnauthorized)
	}
}

func TestTamperReportCannotFreezeBranch(t *testing.T) {
	api := testAPI(t)
	token, err := newSession(api.db, "master_admin", "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = api.db.Exec(`
		INSERT INTO branches (id, name, username, password_hash, status, created_at)
		VALUES ('branch_1', 'Test Branch', 'test', 'invalid', 'active', '2026-01-01T00:00:00Z')
	`)
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/branches/branch_1/tamper", strings.NewReader(`{"reason":"test"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("tamper report status = %d, response=%s", response.Code, response.Body.String())
	}
	var status string
	if err := api.db.QueryRow(`SELECT status FROM branches WHERE id = 'branch_1'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("tamper report changed branch status to %q", status)
	}
}

func TestAdminMasterKeyLogin(t *testing.T) {
	api := testAPI(t)
	hash, err := hashPassword("test-master-secret")
	if err != nil {
		t.Fatal(err)
	}
	api.adminMasterKeyHash = hash
	request := httptest.NewRequest(http.MethodPost, "/api/auth/admin-login", strings.NewReader(`{"masterSecret":"test-master-secret"}`))
	response := httptest.NewRecorder()
	api.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("master key login status = %d, response=%s", response.Code, response.Body.String())
	}
	var result struct {
		OK    bool   `json:"ok"`
		Role  string `json:"role"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if !result.OK || result.Role != "master_admin" || result.Token == "" {
		t.Fatalf("unexpected master login response: %+v", result)
	}
}

func TestLegacyAdminSessionsAreRevokedOnce(t *testing.T) {
	api := testAPI(t)
	if _, err := newSession(api.db, "master_admin", ""); err != nil {
		t.Fatal(err)
	}
	branchToken, err := newSession(api.db, "branch", "branch_1")
	if err != nil {
		t.Fatal(err)
	}
	if err := revokeLegacyAdminSessions(api.db); err != nil {
		t.Fatal(err)
	}
	if err := revokeLegacyAdminSessions(api.db); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := api.db.QueryRow(`SELECT COUNT(*) FROM auth_sessions`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("remaining sessions = %d, want the branch session only", count)
	}
	if _, err := getSession(api.db, branchToken); err != nil {
		t.Fatalf("branch session was revoked: %v", err)
	}
}

func TestSessionTokensAreStoredAsHashes(t *testing.T) {
	api := testAPI(t)
	token, err := newSession(api.db, "master_admin", "")
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(token))
	var stored string
	if err := api.db.QueryRow(`SELECT token_hash FROM auth_sessions`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token || stored != sha256Text(token) || stored != base64.RawURLEncoding.EncodeToString(hash[:]) {
		t.Fatal("session token was not stored only as a SHA-256 digest")
	}
}
