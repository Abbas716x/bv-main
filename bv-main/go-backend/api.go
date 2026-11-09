package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const requestBodyLimit = 2_000_000

type branchRow struct {
	id                string
	name              string
	username          string
	passwordHash      string
	status            string
	createdAt         string
	lastOpenedAt      sql.NullString
	openCount         int64
	frozenReason      sql.NullString
	frozenAt          sql.NullString
	unfrozenAt        sql.NullString
	deactivatedAt     sql.NullString
	deactivatedReason sql.NullString
}

func (a *API) handleAPI(w http.ResponseWriter, r *http.Request) error {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return fail(http.StatusNotFound, "المسار البرمجي غير موجود")
	}

	path := strings.TrimSuffix(r.URL.Path, "/")
	if path == "" {
		path = "/"
	}

	if r.Method == http.MethodPost && (path == "/api/auth/login" || path == "/api/branches/login") {
		return a.handleBranchLogin(w, r)
	}
	if r.Method == http.MethodPost && (path == "/api/auth/admin-login" || path == "/api/admin/login") {
		return a.handleAdminLogin(w, r)
	}
	if r.Method == http.MethodPost && path == "/api/auth/logout" {
		token := bearerToken(r.Header.Get("Authorization"))
		if token != "" {
			hash := sha256Text(token)
			if _, err := a.db.ExecContext(r.Context(), `DELETE FROM auth_sessions WHERE token_hash = ?`, hash); err != nil {
				return err
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return nil
	}

	current, err := getSession(a.db, bearerToken(r.Header.Get("Authorization")))
	if err != nil {
		return err
	}

	if r.Method == http.MethodGet && path == "/api/auth/session" {
		if current == nil {
			return fail(http.StatusUnauthorized, "انتهت الجلسة أو أنها غير صالحة")
		}
		if current.role == "master_admin" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": current.role})
			return nil
		}
		if current.status != "" && current.status != "active" {
			return &apiError{status: http.StatusForbidden, message: "هذا الفرع غير نشط", extra: map[string]any{"status": current.status}}
		}
		branch, err := a.getBranch(r, current.branchID)
		if err != nil {
			return err
		}
		if branch == nil || branch.status != "active" {
			status := "missing"
			if branch != nil {
				status = branch.status
			}
			return &apiError{status: http.StatusForbidden, message: "هذا الفرع غير نشط", extra: map[string]any{"status": status}}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "role": "branch", "branch": branchJSON(branch)})
		return nil
	}

	if r.Method == http.MethodGet && path == "/api/system/status" {
		var frozen int
		var reason sql.NullString
		if err := a.db.QueryRowContext(r.Context(), `SELECT frozen, reason FROM system_state WHERE id = 1`).Scan(&frozen, &reason); err != nil {
			return err
		}
		var branchesCount, frozenCount int64
		if err := a.db.QueryRowContext(r.Context(), `
			SELECT COUNT(*), COALESCE(SUM(CASE WHEN status = 'frozen' THEN 1 ELSE 0 END), 0)
			FROM branches
		`).Scan(&branchesCount, &frozenCount); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"systemFrozen":        frozen != 0,
			"systemFrozenReason":  nullString(reason),
			"branchesCount":       branchesCount,
			"frozenBranchesCount": frozenCount,
		})
		return nil
	}

	if r.Method == http.MethodGet && strings.HasPrefix(path, "/api/branches/") && strings.HasSuffix(path, "/status") {
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/branches/"), "/status")
		branch, err := a.getBranch(r, id)
		if err != nil {
			return err
		}
		var systemFrozen int
		var systemReason sql.NullString
		if err := a.db.QueryRowContext(r.Context(), `SELECT frozen, reason FROM system_state WHERE id = 1`).Scan(&systemFrozen, &systemReason); err != nil {
			return err
		}
		status := "active"
		name := "الفرع الافتراضي"
		var frozenReason, deactivatedReason, lastOpened any
		if systemFrozen != 0 {
			status = "frozen"
		}
		if branch != nil {
			status, name = branch.status, branch.name
			frozenReason = nullString(branch.frozenReason)
			deactivatedReason = nullString(branch.deactivatedReason)
			lastOpened = nullString(branch.lastOpenedAt)
			if frozenReason == nil {
				frozenReason = nullString(systemReason)
			}
		} else {
			frozenReason = nullString(systemReason)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id": id, "name": name, "status": status, "frozenReason": frozenReason,
			"deactivatedReason": deactivatedReason, "lastOpenedAt": lastOpened, "systemFrozen": systemFrozen != 0,
		})
		return nil
	}

	if path == "/api/admin/branches" && r.Method == http.MethodGet {
		if err := requireRole(current, "master_admin"); err != nil {
			return err
		}
		rows, err := a.db.QueryContext(r.Context(), `SELECT * FROM branches ORDER BY created_at DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		branches := make([]map[string]any, 0)
		for rows.Next() {
			branch, err := scanBranch(rows)
			if err != nil {
				return err
			}
			branches = append(branches, branchJSON(branch))
		}
		if err := rows.Err(); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"branches": branches})
		return nil
	}

	if path == "/api/admin/branches" && r.Method == http.MethodPost {
		if err := requireRole(current, "master_admin"); err != nil {
			return err
		}
		body, err := readJSON(r)
		if err != nil {
			return err
		}
		name := bodyString(body, "name")
		username := strings.ToLower(bodyString(body, "username"))
		password := bodyString(body, "password")
		if name == "" || username == "" || password == "" {
			return fail(http.StatusBadRequest, "يرجى تقديم الاسم واسم المستخدم وكلمة المرور")
		}
		passwordHash, err := hashPassword(password)
		if err != nil {
			return err
		}
		id, err := randomID()
		if err != nil {
			return err
		}
		id = "branch_" + id
		createdAt := time.Now().UTC().Format(time.RFC3339Nano)
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(r.Context(), `
			INSERT INTO branches (id, name, username, password_hash, status, created_at, last_opened_at, open_count)
			VALUES (?, ?, ?, ?, 'active', ?, NULL, 0)
		`, id, name, username, passwordHash, createdAt)
		if err != nil {
			_ = tx.Rollback()
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fail(http.StatusBadRequest, "اسم المستخدم مسجل مسبقاً لفرع آخر")
			}
			return err
		}
		data, err := json.Marshal(defaultTenantData())
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO tenant_data (branch_id, data_json) VALUES (?, ?)`, id, string(data)); err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if err := a.logEvent(r, eventEntry{id: id, name: name, username: username, action: "BRANCH_CREATED", details: "تم إنشاء فرع جديد: " + name}); err != nil {
			return err
		}
		branch, err := a.getBranch(r, id)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": branchJSON(branch), "message": "تم إنشاء الفرع بنجاح"})
		return nil
	}

	parts := pathParts(path)
	if len(parts) == 5 && parts[0] == "api" && parts[1] == "admin" && parts[2] == "branches" && parts[4] == "data" && r.Method == http.MethodGet {
		if err := requireRole(current, "master_admin"); err != nil {
			return err
		}
		id, _ := url.PathUnescape(parts[3])
		branch, err := a.getBranch(r, id)
		if err != nil {
			return err
		}
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		data, err := a.getTenantData(r, id)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": branchJSON(branch), "data": data})
		return nil
	}

	if len(parts) >= 4 && len(parts) <= 5 && parts[0] == "api" && parts[1] == "admin" && parts[2] == "branches" {
		if err := requireRole(current, "master_admin"); err != nil {
			return err
		}
		id, _ := url.PathUnescape(parts[3])
		action := ""
		if len(parts) == 5 {
			action = parts[4]
		}
		if err := a.handleAdminBranchAction(w, r, current, id, action); err != nil {
			return err
		}
		return nil
	}

	if path == "/api/admin/audit-logs" && r.Method == http.MethodGet {
		if err := requireRole(current, "master_admin"); err != nil {
			return err
		}
		rows, err := a.db.QueryContext(r.Context(), `SELECT id, branch_id, branch_name, branch_user, action, details, client_id, timestamp, epoch, severity FROM audit_logs ORDER BY epoch DESC LIMIT 250`)
		if err != nil {
			return err
		}
		defer rows.Close()
		logs := make([]map[string]any, 0)
		for rows.Next() {
			var id, branchID, branchName, branchUser, action, details, clientID, timestamp, severity string
			var epoch int64
			if err := rows.Scan(&id, &branchID, &branchName, &branchUser, &action, &details, &clientID, &timestamp, &epoch, &severity); err != nil {
				return err
			}
			logs = append(logs, map[string]any{
				"id": id, "branchId": branchID, "branchName": branchName, "branchUser": branchUser,
				"action": action, "details": details, "clientId": clientID, "timestamp": timestamp,
				"epoch": epoch, "severity": severity,
			})
		}
		if err := rows.Err(); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
		return nil
	}
	if path == "/api/admin/audit-logs" && r.Method == http.MethodDelete {
		if err := requireRole(current, "master_admin"); err != nil {
			return err
		}
		if _, err := a.db.ExecContext(r.Context(), `DELETE FROM audit_logs`); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "تم مسح سجلات المراقبة بنجاح"})
		return nil
	}

	if len(parts) == 4 && parts[0] == "api" && parts[1] == "branches" && parts[3] == "data" && (r.Method == http.MethodGet || r.Method == http.MethodPost) {
		if err := requireRole(current, "branch"); err != nil {
			return err
		}
		id, _ := url.PathUnescape(parts[2])
		if current.branchID != id {
			return fail(http.StatusUnauthorized, "جلسة غير صالحة لهذا الفرع")
		}
		branch, err := a.getBranch(r, id)
		if err != nil {
			return err
		}
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		if branch.status != "active" {
			return &apiError{status: http.StatusForbidden, message: "الفرع غير نشط", extra: map[string]any{"status": branch.status}}
		}
		if r.Method == http.MethodGet {
			data, err := a.getTenantData(r, id)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "data": data})
			return nil
		}
		body, err := readJSON(r)
		if err != nil {
			return err
		}
		data, ok := body["data"].(map[string]any)
		if !ok {
			return fail(http.StatusBadRequest, "بيانات الفرع غير صالحة")
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err := a.db.ExecContext(r.Context(), `
			INSERT INTO tenant_data (branch_id, data_json) VALUES (?, ?)
			ON CONFLICT(branch_id) DO UPDATE SET data_json = excluded.data_json
		`, id, string(encoded)); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "savedAt": time.Now().UTC().Format(time.RFC3339Nano)})
		return nil
	}

	if path == "/api/audit-logs" && r.Method == http.MethodPost {
		if err := requireRole(current, "branch"); err != nil {
			return err
		}
		body, err := readJSON(r)
		if err != nil {
			return err
		}
		if bodyString(body, "branchId") != current.branchID {
			return fail(http.StatusUnauthorized, "جلسة غير صالحة لتسجيل نشاط الفرع")
		}
		branch, err := a.getBranch(r, current.branchID)
		if err != nil {
			return err
		}
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		action := bodyString(body, "action")
		if action == "" {
			action = "EVENT"
		}
		severity := bodyString(body, "severity")
		if severity == "" {
			severity = "normal"
		}
		if err := a.logEvent(r, eventEntry{id: branch.id, name: branch.name, username: branch.username, action: action, details: bodyString(body, "details"), severity: severity}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return nil
	}

	if len(parts) == 4 && parts[0] == "api" && parts[1] == "branches" && parts[3] == "tamper" && r.Method == http.MethodPost {
		if current == nil || (current.role == "branch" && current.branchID != parts[2]) {
			return fail(http.StatusUnauthorized, "جلسة غير صالحة لتسجيل هذا الحدث")
		}
		body, err := readJSON(r)
		if err != nil {
			return err
		}
		branch, err := a.getBranch(r, parts[2])
		if err != nil {
			return err
		}
		if current.role == "branch" && branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		branchID, name, username := parts[2], "النظام المركزي", "SYSTEM"
		if branch != nil {
			branchID, name, username = branch.id, branch.name, branch.username
		}
		if current.role == "branch" {
			branchID, name, username = branch.id, branch.name, branch.username
		}
		if err := a.logEvent(r, eventEntry{
			id: branchID, name: name, username: username, action: "CLIENT_SECURITY_EVENT",
			details: bodyStringDefault(body, "reason", "تم تسجيل حدث أمني من واجهة الفرع"), severity: "normal",
		}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recorded": true})
		return nil
	}
	if path == "/api/system/tamper" && r.Method == http.MethodPost {
		if current == nil {
			return fail(http.StatusUnauthorized, "جلسة غير صالحة لتسجيل هذا الحدث")
		}
		body, err := readJSON(r)
		if err != nil {
			return err
		}
		entry := eventEntry{
			id: "SYSTEM", name: "النظام المركزي", username: "SYSTEM",
			action: "CLIENT_SECURITY_EVENT", details: bodyStringDefault(body, "reason", "تم تسجيل حدث أمني من واجهة الفرع"),
		}
		if current.role == "branch" {
			branch, err := a.getBranch(r, current.branchID)
			if err != nil {
				return err
			}
			if branch == nil {
				return fail(http.StatusNotFound, "الفرع غير موجود")
			}
			entry.id, entry.name, entry.username = branch.id, branch.name, branch.username
		}
		if err := a.logEvent(r, entry); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "recorded": true})
		return nil
	}

	writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": fmt.Sprintf("المسار البرمجي غير موجود: %s %s", r.Method, path)})
	return nil
}

func (a *API) handleBranchLogin(w http.ResponseWriter, r *http.Request) error {
	body, err := readJSON(r)
	if err != nil {
		return err
	}
	username := strings.ToLower(bodyString(body, "username"))
	password := bodyString(body, "password")
	if username == "" || password == "" {
		return fail(http.StatusBadRequest, "يرجى ملء جميع الحقول")
	}
	ip := clientIP(r)
	if err := checkRateLimit(a.db, ip); err != nil {
		return err
	}

	branch, err := a.getBranchByUsername(r, username)
	if err != nil {
		return err
	}
	valid := false
	if branch != nil {
		valid, err = verifyPassword(password, branch.passwordHash)
		if err != nil {
			return err
		}
	}
	if !valid {
		if err := recordFailedLogin(a.db, ip); err != nil {
			return err
		}
		if err := a.logEvent(r, eventEntry{
			id: "SECURITY_ALERT", name: "محاولة وصول غير مصرح", username: username,
			action: "FAILED_LOGIN", details: "محاولة تسجيل دخول ببيانات غير صحيحة", severity: "warning",
		}); err != nil {
			return err
		}
		return fail(http.StatusUnauthorized, "اسم المستخدم أو كلمة المرور غير صحيحة")
	}
	if branch.status == "deactivated" {
		return &apiError{status: http.StatusForbidden, message: "تم تعطيل هذا الفرع بشكل جذري ونهائي بقرار الإدارة العامة. لا يمكن فتح الفرع.", extra: map[string]any{"status": "deactivated"}}
	}
	if branch.status == "frozen" {
		reason := branch.frozenReason.String
		if reason == "" {
			reason = "تجميد إداري"
		}
		return &apiError{status: http.StatusForbidden, message: "هذا الفرع مجمد حالياً (" + reason + "). يرجى مراجعة الإدارة.", extra: map[string]any{"status": "frozen"}}
	}

	if err := clearFailedLogins(a.db, ip); err != nil {
		return err
	}
	openedAt := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := a.db.ExecContext(r.Context(), `UPDATE branches SET last_opened_at = ?, open_count = open_count + 1 WHERE id = ?`, openedAt, branch.id); err != nil {
		return err
	}
	if err := a.logEvent(r, eventEntry{id: branch.id, name: branch.name, username: branch.username, action: "BRANCH_OPENED", details: "تم فتح الفرع وتسجيل الدخول: " + branch.name}); err != nil {
		return err
	}
	token, err := newSession(a.db, "branch", branch.id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "role": "branch", "token": token,
		"branch": map[string]any{"id": branch.id, "name": branch.name, "username": branch.username, "status": branch.status, "lastOpenedAt": openedAt},
	})
	return nil
}

func (a *API) handleAdminLogin(w http.ResponseWriter, r *http.Request) error {
	body, err := readJSON(r)
	if err != nil {
		return err
	}
	masterSecret := bodyString(body, "masterSecret")
	if masterSecret == "" || len(masterSecret) > 512 {
		return fail(http.StatusBadRequest, "أدخل المفتاح السري للمدير")
	}
	if a.adminMasterKeyHash == "" {
		return &apiError{status: http.StatusServiceUnavailable, message: "لم يتم إعداد المفتاح السري للمدير على الخادم"}
	}
	ip := clientIP(r)
	if err := checkRateLimit(a.db, ip); err != nil {
		return err
	}
	valid, err := verifyPassword(masterSecret, a.adminMasterKeyHash)
	if err != nil {
		return err
	}
	if !valid {
		if err := recordFailedLogin(a.db, ip); err != nil {
			return err
		}
		return fail(http.StatusUnauthorized, "المفتاح السري غير صحيح")
	}
	if err := clearFailedLogins(a.db, ip); err != nil {
		return err
	}
	if err := a.logEvent(r, eventEntry{
		id: "MASTER_ADMIN", name: "المدير العام", username: "MASTER_KEY",
		action: "ADMIN_LOGIN_SUCCESS", details: "تسجيل دخول ناجح باستخدام المفتاح السري الرئيسي",
	}); err != nil {
		return err
	}
	token, err := newSession(a.db, "master_admin", "")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "isAdmin": true, "role": "master_admin", "token": token, "redirect": "/admin"})
	return nil
}

func (a *API) handleAdminBranchAction(w http.ResponseWriter, r *http.Request, current *session, id, action string) error {
	branch, err := a.getBranch(r, id)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if r.Method == http.MethodPut || r.Method == http.MethodPost {
		body, err = readJSON(r)
		if err != nil {
			return err
		}
	}

	if action == "" && r.Method == http.MethodDelete {
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		for _, query := range []string{
			`DELETE FROM tenant_data WHERE branch_id = ?`,
			`DELETE FROM auth_sessions WHERE branch_id = ?`,
			`DELETE FROM branches WHERE id = ?`,
		} {
			if _, err := tx.ExecContext(r.Context(), query, id); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		if err := a.logEvent(r, eventEntry{id: id, name: branch.name, username: branch.username, action: "BRANCH_DELETED", details: "تم حذف الفرع نهائياً: " + branch.name, severity: "warning"}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "تم حذف الفرع (" + branch.name + ") بنجاح"})
		return nil
	}

	if action == "" && r.Method == http.MethodPut {
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		name := bodyStringDefault(body, "name", branch.name)
		username := strings.ToLower(bodyStringDefault(body, "username", branch.username))
		if name == "" || username == "" {
			return fail(http.StatusBadRequest, "الاسم واسم المستخدم مطلوبان")
		}
		passwordHash := branch.passwordHash
		password := bodyString(body, "password")
		if password != "" {
			passwordHash, err = hashPassword(password)
			if err != nil {
				return err
			}
		}
		if _, err := a.db.ExecContext(r.Context(), `UPDATE branches SET name = ?, username = ?, password_hash = ? WHERE id = ?`, name, username, passwordHash, id); err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fail(http.StatusBadRequest, "اسم المستخدم مسجل مسبقاً لفرع آخر")
			}
			return err
		}
		if password != "" {
			if _, err := a.db.ExecContext(r.Context(), `DELETE FROM auth_sessions WHERE branch_id = ?`, id); err != nil {
				return err
			}
		}
		updated, err := a.getBranch(r, id)
		if err != nil {
			return err
		}
		if err := a.logEvent(r, eventEntry{id: id, name: name, username: username, action: "BRANCH_UPDATED", details: "تم تعديل بيانات الفرع: " + name}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": branchJSON(updated), "message": "تم تحديث بيانات الفرع (" + name + ") بنجاح"})
		return nil
	}

	switch {
	case action == "freeze" && r.Method == http.MethodPut:
		return a.freezeBranch(w, r, id, body, branch)
	case action == "deactivate" && r.Method == http.MethodPut:
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		reason := bodyStringDefault(body, "reason", "تم تعطيل الفرع بقرار الإدارة العامة")
		if _, err := a.db.ExecContext(r.Context(), `UPDATE branches SET status = 'deactivated', deactivated_reason = ?, deactivated_at = ? WHERE id = ?`, reason, time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
			return err
		}
		if _, err := a.db.ExecContext(r.Context(), `DELETE FROM auth_sessions WHERE branch_id = ?`, id); err != nil {
			return err
		}
		updated, err := a.getBranch(r, id)
		if err != nil {
			return err
		}
		if err := a.logEvent(r, eventEntry{id: id, name: branch.name, username: branch.username, action: "BRANCH_DEACTIVATED_RADICAL", details: "تعطيل الفرع " + branch.name + ": " + reason, severity: "critical"}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": branchJSON(updated), "message": "تم تعطيل الفرع جذرياً بنجاح"})
		return nil
	case action == "wipe" && r.Method == http.MethodPost:
		if branch == nil {
			return fail(http.StatusNotFound, "الفرع غير موجود")
		}
		data, err := json.Marshal(defaultTenantData())
		if err != nil {
			return err
		}
		if _, err := a.db.ExecContext(r.Context(), `UPDATE tenant_data SET data_json = ? WHERE branch_id = ?`, string(data), id); err != nil {
			return err
		}
		if err := a.logEvent(r, eventEntry{id: id, name: branch.name, username: branch.username, action: "BRANCH_DATA_WIPED", details: "تم تصفير بيانات الفرع: " + branch.name, severity: "warning"}); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "تم تصفير بيانات الفرع (" + branch.name + ") بنجاح"})
		return nil
	}
	return fail(http.StatusNotFound, "المسار البرمجي غير موجود")
}

func (a *API) freezeBranch(w http.ResponseWriter, r *http.Request, id string, body map[string]any, branch *branchRow) error {
	if id == "all" || id == "system" || id == "SYSTEM_WIDE" {
		status := "active"
		if bodyString(body, "status") == "frozen" {
			status = "frozen"
		}
		reason := bodyStringDefault(body, "reason", "تم تجميد الفرع بقرار إداري من المدير العام")
		tx, err := a.db.BeginTx(r.Context(), nil)
		if err != nil {
			return err
		}
		if status == "frozen" {
			_, err = tx.ExecContext(r.Context(), `UPDATE branches SET status = 'frozen', frozen_reason = ?, frozen_at = ? WHERE status != 'deactivated'`, reason, time.Now().UTC().Format(time.RFC3339Nano))
		} else {
			_, err = tx.ExecContext(r.Context(), `UPDATE branches SET status = 'active', frozen_reason = NULL, frozen_at = NULL, unfrozen_at = ? WHERE status = 'frozen'`, time.Now().UTC().Format(time.RFC3339Nano))
		}
		if err == nil {
			frozen := 0
			var reasonValue any
			if status == "frozen" {
				frozen, reasonValue = 1, reason
			}
			_, err = tx.ExecContext(r.Context(), `UPDATE system_state SET frozen = ?, reason = ? WHERE id = 1`, frozen, reasonValue)
		}
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": status, "message": "تم تحديث حالة كافة الفروع بنجاح"})
		return nil
	}
	if branch == nil {
		return fail(http.StatusNotFound, "الفرع غير موجود")
	}
	status := "active"
	if bodyString(body, "status") == "frozen" {
		status = "frozen"
	}
	reason := bodyStringDefault(body, "reason", "تم تجميد الفرع بقرار إداري من المدير العام")
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if status == "frozen" {
		_, err := a.db.ExecContext(r.Context(), `UPDATE branches SET status = 'frozen', frozen_reason = ?, frozen_at = ? WHERE id = ?`, reason, now, id)
		if err != nil {
			return err
		}
	} else {
		_, err := a.db.ExecContext(r.Context(), `UPDATE branches SET status = 'active', frozen_reason = NULL, frozen_at = NULL, unfrozen_at = ? WHERE id = ?`, now, id)
		if err != nil {
			return err
		}
		if _, err := a.db.ExecContext(r.Context(), `UPDATE system_state SET frozen = 0, reason = NULL WHERE id = 1`); err != nil {
			return err
		}
	}
	updated, err := a.getBranch(r, id)
	if err != nil {
		return err
	}
	action, details, severity := "BRANCH_UNFROZEN", "تم فك تجميد الفرع: "+branch.name, "normal"
	if status == "frozen" {
		action, details, severity = "BRANCH_FROZEN", "تم تجميد الفرع: "+branch.name+". السبب: "+reason, "warning"
	}
	if err := a.logEvent(r, eventEntry{id: id, name: branch.name, username: branch.username, action: action, details: details, severity: severity}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": branchJSON(updated), "status": status})
	return nil
}

func (a *API) getBranch(r *http.Request, id string) (*branchRow, error) {
	row := a.db.QueryRowContext(r.Context(), `SELECT * FROM branches WHERE id = ?`, id)
	branch, err := scanBranchRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return branch, err
}

func (a *API) getBranchByUsername(r *http.Request, username string) (*branchRow, error) {
	row := a.db.QueryRowContext(r.Context(), `SELECT * FROM branches WHERE username = ?`, username)
	branch, err := scanBranchRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return branch, err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanBranchRow(row scanner) (*branchRow, error) {
	branch := &branchRow{}
	err := row.Scan(
		&branch.id, &branch.name, &branch.username, &branch.passwordHash, &branch.status,
		&branch.createdAt, &branch.lastOpenedAt, &branch.openCount, &branch.frozenReason,
		&branch.frozenAt, &branch.unfrozenAt, &branch.deactivatedAt, &branch.deactivatedReason,
	)
	return branch, err
}

func scanBranch(rows *sql.Rows) (*branchRow, error) { return scanBranchRow(rows) }

func branchJSON(branch *branchRow) map[string]any {
	result := map[string]any{
		"id": branch.id, "name": branch.name, "username": branch.username, "status": branch.status,
		"createdAt": branch.createdAt, "lastOpenedAt": nullString(branch.lastOpenedAt), "openCount": branch.openCount,
	}
	for key, value := range map[string]sql.NullString{
		"frozenReason": branch.frozenReason, "frozenAt": branch.frozenAt,
		"unfrozenAt": branch.unfrozenAt, "deactivatedAt": branch.deactivatedAt,
		"deactivatedReason": branch.deactivatedReason,
	} {
		if v := nullString(value); v != nil {
			result[key] = v
		}
	}
	return result
}

func (a *API) getTenantData(r *http.Request, id string) (map[string]any, error) {
	var raw string
	err := a.db.QueryRowContext(r.Context(), `SELECT data_json FROM tenant_data WHERE branch_id = ?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultTenantData(), nil
	}
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, fail(http.StatusInternalServerError, "تعذر قراءة بيانات الفرع المخزنة")
	}
	return data, nil
}

func defaultTenantData() map[string]any {
	return map[string]any{
		"tables": []any{}, "debts": []any{}, "invoices": []any{},
		"categories": []map[string]any{
			{"id": "c1", "name": "صالات البليستيشن", "icon": "🎮"},
			{"id": "c2", "name": "المشروبات الباردة والساخنة", "icon": "🥤"},
		},
		"products": []map[string]any{
			{"id": "p1", "catId": "c1", "name": "ساعة PS5 VIP", "icon": "🕐", "type": "countdown", "duration": 60, "price": 4000},
		},
		"revenue": map[string]any{"daily": 0, "yesterday": 0, "monthly": 0},
	}
}

type eventEntry struct {
	id       string
	name     string
	username string
	action   string
	details  string
	severity string
}

func (a *API) logEvent(r *http.Request, entry eventEntry) error {
	id, err := randomID()
	if err != nil {
		return err
	}
	if entry.id == "" {
		entry.id = "SYSTEM"
	}
	if entry.name == "" {
		entry.name = "النظام المركزي"
	}
	if entry.username == "" {
		entry.username = "SYSTEM"
	}
	if entry.action == "" {
		entry.action = "EVENT"
	}
	if entry.severity == "" {
		entry.severity = "normal"
	}
	details := []rune(entry.details)
	if len(details) > 2000 {
		entry.details = string(details[:2000])
	}
	now := time.Now().UTC()
	_, err = a.db.ExecContext(r.Context(), `
		INSERT INTO audit_logs (id, branch_id, branch_name, branch_user, action, details, client_id, timestamp, epoch, severity)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, "LOG_"+now.Format("150405.000000000")+"_"+id[:8], entry.id, entry.name, entry.username, entry.action, entry.details, clientIP(r), now.Format(time.RFC3339Nano), now.UnixMilli(), entry.severity)
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(r.Context(), `DELETE FROM audit_logs WHERE id IN (SELECT id FROM audit_logs ORDER BY epoch DESC LIMIT -1 OFFSET 250)`)
	return err
}

func readJSON(r *http.Request) (map[string]any, error) {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, requestBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > requestBodyLimit {
		return nil, fail(http.StatusRequestEntityTooLarge, "حجم الطلب أكبر من الحد المسموح")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return map[string]any{}, nil
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil || body == nil {
		return nil, fail(http.StatusBadRequest, "صيغة بيانات الطلب غير صالحة")
	}
	return body, nil
}

func bodyString(body map[string]any, key string) string {
	value, _ := body[key].(string)
	return strings.TrimSpace(value)
}

func bodyStringDefault(body map[string]any, key, fallback string) string {
	if value := bodyString(body, key); value != "" {
		return value
	}
	return fallback
}

func pathParts(path string) []string {
	return strings.Split(strings.Trim(path, "/"), "/")
}

func nullString(value sql.NullString) any {
	if !value.Valid || value.String == "" {
		return nil
	}
	return value.String
}

func randomID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

func sha256Text(value string) string {
	hash := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(hash[:])
}
