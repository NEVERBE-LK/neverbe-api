package router_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"server/internal/auth"
	"server/internal/config"
	"server/internal/router"
)

func TestProtectedEndpointsRequireJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eng := router.New(config.Config{Env: "testing", JWTSecret: "auth-guard-secret"}, nil, nil)

	paths := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/auth/me"},
		{http.MethodGet, "/api/v1/erp/notifications"},
		{http.MethodPatch, "/api/v1/erp/notifications"},
		{http.MethodDelete, "/api/v1/erp/notifications"},
		{http.MethodDelete, "/api/v1/erp/notifications/NT000001"},
		{http.MethodPost, "/api/v1/erp/auth/verify"},
		{http.MethodGet, "/api/v1/erp/communications"},
		{http.MethodGet, "/api/v1/erp/master/brands"},
		{http.MethodGet, "/api/v1/erp/master/products"},
		{http.MethodGet, "/api/v1/erp/master/combos"},
		{http.MethodGet, "/api/v1/erp/master/coupons"},
		{http.MethodGet, "/api/v1/erp/master/promotions"},
		{http.MethodGet, "/api/v1/erp/inventory"},
		{http.MethodGet, "/api/v1/erp/procurement/suppliers"},
		{http.MethodGet, "/api/v1/erp/orders"},
		{http.MethodGet, "/api/v1/erp/finance/dashboard"},
		{http.MethodGet, "/api/v1/erp/users"},
		{http.MethodGet, "/api/v1/erp/users/roles"},
		{http.MethodGet, "/api/v1/erp/settings/erp"},
		{http.MethodGet, "/api/v1/erp/dashboard/summary"},
		{http.MethodGet, "/api/v1/erp/reports/pnl?from=2026-01-01&to=2026-12-31"},
		{http.MethodPost, "/api/v1/erp/ai/generate-description"},
		{http.MethodPost, "/api/v1/pos/auth/verify"},
		{http.MethodGet, "/api/v1/pos/stocks"},
		{http.MethodGet, "/api/v1/pos/cart?stockId=test"},
		{http.MethodGet, "/api/v1/pos/orders/processing-count"},
	}

	for _, tc := range paths {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		eng.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s expected 401, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestRBACPermissionEnforcement(t *testing.T) {
	env := newTestEnv(t)

	// Staff member granted ONLY "access_pos"
	posOnlyTok := env.createScopedUser([]string{"access_pos"})

	// Allowed: GET /pos/stocks
	okW := env.doReq(http.MethodGet, "/api/v1/pos/stocks", posOnlyTok, nil, "")
	if okW.Code != http.StatusOK {
		t.Fatalf("expected 200 with access_pos permission, got %d (%s)", okW.Code, okW.Body.String())
	}

	// Forbidden: ERP finance dashboard, ERP users, ERP reports
	for _, path := range []string{
		"/api/v1/erp/finance/dashboard",
		"/api/v1/erp/users",
		"/api/v1/erp/reports/pnl?from=2026-01-01&to=2026-12-31",
	} {
		denyW := env.doReq(http.MethodGet, path, posOnlyTok, nil, "")
		if denyW.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for %s without permission, got %d (%s)", path, denyW.Code, denyW.Body.String())
		}
	}
}

func TestStatefulJWTLifecycle(t *testing.T) {
	env := newTestEnv(t)

	hash, err := auth.HashPassword("TestPass!123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}

	_, _ = env.DB.Exec(`DELETE FROM users WHERE ref = 'test-auth-user'`)
	_, _ = env.DB.Exec(`DELETE FROM roles WHERE ref = 'test_auth_role'`)

	resRole, err := env.DB.Exec(`INSERT INTO roles (ref, name, permissions, is_system) VALUES ('test_auth_role', 'TEST AUTH ROLE', '["view_dashboard"]', 0)`)
	if err != nil {
		t.Fatalf("insert test role: %v", err)
	}
	roleID, _ := resRole.LastInsertId()

	resUser, err := env.DB.Exec(
		`INSERT INTO users (ref, username, email, role_id, role_ref, password_hash, status, is_deleted)
		 VALUES ('test-auth-user', 'authstaff', 'authstaff@neverbe.local', ?, 'test_auth_role', ?, 1, 0)`,
		roleID, hash,
	)
	if err != nil {
		t.Fatalf("insert test user: %v", err)
	}
	userID, _ := resUser.LastInsertId()
	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM user_sessions WHERE user_id = ?`, userID)
		_, _ = env.DB.Exec(`DELETE FROM users WHERE id = ?`, userID)
		_, _ = env.DB.Exec(`DELETE FROM roles WHERE id = ?`, roleID)
	})

	// 1. Invalid password rejected with 401
	badLogin, _ := json.Marshal(map[string]string{"email": "authstaff@neverbe.local", "password": "WrongPassword"})
	badW := env.doReq(http.MethodPost, "/api/v1/auth/login", "", badLogin, "application/json")
	if badW.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got %d", badW.Code)
	}

	// 2. Valid login creates stateful session
	loginBody, _ := json.Marshal(map[string]string{"email": "authstaff@neverbe.local", "password": "TestPass!123"})
	loginW := env.doReq(http.MethodPost, "/api/v1/auth/login", "", loginBody, "application/json")
	if loginW.Code != http.StatusOK {
		t.Fatalf("login expected 200, got %d: %s", loginW.Code, loginW.Body.String())
	}

	var loginResp struct {
		Token string `json:"token"`
		User  struct {
			ID     uint64 `json:"id"`
			UserID string `json:"userId"`
		} `json:"user"`
	}
	if err := json.Unmarshal(loginW.Body.Bytes(), &loginResp); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if loginResp.Token == "" || loginResp.User.ID != uint64(userID) || loginResp.User.UserID != "test-auth-user" {
		t.Fatalf("unexpected login response: %+v", loginResp)
	}

	// 3. Active token succeeds on /api/v1/auth/me and /erp/auth/verify
	meW := env.doReq(http.MethodGet, "/api/v1/auth/me", loginResp.Token, nil, "")
	if meW.Code != http.StatusOK {
		t.Fatalf("me before logout expected 200, got %d: %s", meW.Code, meW.Body.String())
	}
	verifyBody, _ := json.Marshal(map[string]string{"username": "authstaff@neverbe.local", "password": "TestPass!123"})
	vW := env.doReq(http.MethodPost, "/api/v1/erp/auth/verify", loginResp.Token, verifyBody, "application/json")
	if vW.Code != http.StatusOK {
		t.Fatalf("erp verify expected 200, got %d: %s", vW.Code, vW.Body.String())
	}

	// 4. Logout revokes session in MySQL -> reusing token fails with 401
	outW := env.doReq(http.MethodPost, "/api/v1/auth/logout", loginResp.Token, nil, "")
	if outW.Code != http.StatusOK {
		t.Fatalf("logout expected 200, got %d", outW.Code)
	}
	meAfterW := env.doReq(http.MethodGet, "/api/v1/auth/me", loginResp.Token, nil, "")
	if meAfterW.Code != http.StatusUnauthorized {
		t.Fatalf("me after logout expected 401, got %d: %s", meAfterW.Code, meAfterW.Body.String())
	}
}

func TestERPAdminUsersRolesSpammersAndSettings(t *testing.T) {
	env := newTestEnv(t)

	// 1. Read endpoints (users, roles, spammers, settings, notifications)
	for _, ep := range []string{
		"/api/v1/erp/users?page=1&size=10",
		"/api/v1/erp/users/roles",
		"/api/v1/erp/spammers?page=1&size=10",
		"/api/v1/erp/settings/erp",
		"/api/v1/erp/settings/tax",
		"/api/v1/erp/settings/ecom-web/banners",
		"/api/v1/erp/settings/ecom-web/navigation",
		"/api/v1/erp/notifications",
	} {
		w := env.authedGet(ep)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s failed: %d (%s)", ep, w.Code, w.Body.String())
		}
	}

	// 2. Role CRUD round-trip
	roleSuffix := auth.NewRef("", 6, true)
	rCreate := env.authedJSON(http.MethodPost, "/api/v1/erp/users/roles", map[string]any{
		"name":        "Integration Temp Role " + roleSuffix,
		"description": "Temp role for router test",
		"permissions": []string{"view_dashboard", "view_orders"},
	})
	if rCreate.Code != http.StatusCreated {
		t.Fatalf("CreateRole failed: %d (%s)", rCreate.Code, rCreate.Body.String())
	}
	var createdRole map[string]any
	_ = json.Unmarshal(rCreate.Body.Bytes(), &createdRole)
	roleID, _ := createdRole["roleId"].(string)
	if roleID == "" {
		t.Fatalf("expected roleId in CreateRole response, got %s", rCreate.Body.String())
	}
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM roles WHERE ref = ?`, roleID)
	})

	if getW := env.authedGet("/api/v1/erp/users/roles/" + roleID); getW.Code != http.StatusOK {
		t.Fatalf("GetRole failed: %d (%s)", getW.Code, getW.Body.String())
	}
	if putW := env.authedJSON(http.MethodPut, "/api/v1/erp/users/roles/"+roleID, map[string]any{
		"name":        "Integration Temp Role Updated",
		"permissions": []string{"view_dashboard"},
	}); putW.Code != http.StatusOK {
		t.Fatalf("UpdateRole failed: %d (%s)", putW.Code, putW.Body.String())
	}
	if delW := env.doReq(http.MethodDelete, "/api/v1/erp/users/roles/"+roleID, env.AdminToken, nil, ""); delW.Code != http.StatusOK {
		t.Fatalf("DeleteRole failed: %d (%s)", delW.Code, delW.Body.String())
	}

	// 3. Spammer Create -> Check -> Delete round-trip
	spamPhone := "0778889991"
	sCreate := env.authedJSON(http.MethodPost, "/api/v1/erp/spammers", map[string]any{
		"name":     "Blocked Tester",
		"phone":    spamPhone,
		"reason":   "Repeated refused COD",
		"severity": "HIGH",
	})
	if sCreate.Code != http.StatusCreated {
		t.Fatalf("CreateSpammer failed: %d (%s)", sCreate.Code, sCreate.Body.String())
	}
	var spamResp map[string]any
	_ = json.Unmarshal(sCreate.Body.Bytes(), &spamResp)
	spamID, _ := spamResp["id"].(string)
	env.t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM spammers WHERE ref = ?`, spamID)
	})

	chkW := env.authedGet("/api/v1/erp/spammers/check?phone=" + spamPhone)
	if chkW.Code != http.StatusOK {
		t.Fatalf("CheckSpammer failed: %d (%s)", chkW.Code, chkW.Body.String())
	}
	var chkBody struct {
		IsBlacklisted bool `json:"isBlacklisted"`
	}
	_ = json.Unmarshal(chkW.Body.Bytes(), &chkBody)
	if !chkBody.IsBlacklisted {
		t.Fatalf("expected seeded spammer phone to report isBlacklisted=true, got %s", chkW.Body.String())
	}
}

func TestERPNotificationsDeleteAndClear(t *testing.T) {
	env := newTestEnv(t)

	prefix := "NT_TEST_" + auth.NewRef("", 6, true)
	ref1 := prefix + "_1"
	ref2 := prefix + "_2"
	ref3 := prefix + "_3"

	t.Cleanup(func() {
		_, _ = env.DB.Exec(`DELETE FROM erp_notifications WHERE ref LIKE ?`, prefix+"%")
	})

	for i, ref := range []string{ref1, ref2, ref3} {
		if _, err := env.DB.Exec(
			`INSERT INTO erp_notifications (ref, type, title, message, metadata, is_read, created_at)
			 VALUES (?, 'SYSTEM', ?, 'Notification delete test', '{}', 0, UTC_TIMESTAMP(3))`,
			ref, "Test Alert "+string(rune('A'+i)),
		); err != nil {
			t.Fatalf("seed notification %s: %v", ref, err)
		}
	}

	listW := env.authedGet("/api/v1/erp/notifications?limit=50")
	if listW.Code != http.StatusOK {
		t.Fatalf("GET notifications failed: %d (%s)", listW.Code, listW.Body.String())
	}

	// Missing parameters should return 400
	badDel := env.doReq(http.MethodDelete, "/api/v1/erp/notifications", env.AdminToken, nil, "")
	if badDel.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when deleting with no id/all/readOnly, got %d (%s)", badDel.Code, badDel.Body.String())
	}

	// Single delete by ref
	delOne := env.doReq(http.MethodDelete, "/api/v1/erp/notifications/"+ref1, env.AdminToken, nil, "")
	if delOne.Code != http.StatusOK {
		t.Fatalf("DELETE single notification failed: %d (%s)", delOne.Code, delOne.Body.String())
	}
	var count int
	if err := env.DB.QueryRow(`SELECT COUNT(*) FROM erp_notifications WHERE ref = ?`, ref1).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected %s to be deleted, count=%d err=%v", ref1, count, err)
	}

	// Mark ref2 read, then clear readOnly=true
	markW := env.authedJSON(http.MethodPatch, "/api/v1/erp/notifications", map[string]any{"id": ref2})
	if markW.Code != http.StatusOK {
		t.Fatalf("PATCH mark read failed: %d (%s)", markW.Code, markW.Body.String())
	}
	delRead := env.doReq(http.MethodDelete, "/api/v1/erp/notifications?readOnly=true", env.AdminToken, nil, "")
	if delRead.Code != http.StatusOK {
		t.Fatalf("DELETE readOnly failed: %d (%s)", delRead.Code, delRead.Body.String())
	}
	if err := env.DB.QueryRow(`SELECT COUNT(*) FROM erp_notifications WHERE ref = ?`, ref2).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected read notification %s to be deleted, count=%d err=%v", ref2, count, err)
	}
	if err := env.DB.QueryRow(`SELECT COUNT(*) FROM erp_notifications WHERE ref = ?`, ref3).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected unread notification %s to remain, count=%d err=%v", ref3, count, err)
	}

	// Clear all
	delAll := env.doReq(http.MethodDelete, "/api/v1/erp/notifications?all=true", env.AdminToken, nil, "")
	if delAll.Code != http.StatusOK {
		t.Fatalf("DELETE all failed: %d (%s)", delAll.Code, delAll.Body.String())
	}
	if err := env.DB.QueryRow(`SELECT COUNT(*) FROM erp_notifications`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("expected all notifications cleared, count=%d err=%v", count, err)
	}
}
