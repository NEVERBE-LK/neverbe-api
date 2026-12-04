package router_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"server/internal/auth"
	"server/internal/config"
	"server/internal/database"
	"server/internal/router"
)

type testEnv struct {
	t          *testing.T
	Engine     *gin.Engine
	DB         *sql.DB
	AdminToken string
	JWTSecret  string
	EncKey     string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)

	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("MYSQL_TEST_DSN not set; skipping MySQL integration test")
	}

	secret := "neverbe-integration-jwt-secret-2026"
	encKey := os.Getenv("ENCRYPTION_KEY")
	if encKey == "" {
		encKey = "step4-test-encryption-key-2026"
	}

	cfg := config.Config{
		Env:               "testing",
		MySQLDSN:          dsn,
		MySQLMaxOpenConns: 5,
		MySQLMaxIdleConns: 2,
		MySQLConnMaxLife:  5 * time.Minute,
		AllowedOrigins:    []string{"*"},
		JWTSecret:         secret,
		JWTTTL:            time.Hour,
		EncryptionKey:     encKey,
	}

	db, err := database.Connect(context.Background(), cfg)
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	_, _ = db.Exec(
		`INSERT IGNORE INTO roles (ref, name, permissions, is_system) VALUES ('admin', 'ADMIN', ?, 1)`,
		`["manage_roles","view_dashboard","view_users","create_users","update_users","delete_users","view_master_data","create_master_data","update_master_data","delete_master_data","view_inventory","update_inventory","view_adjustments","create_adjustments","view_suppliers","create_suppliers","update_suppliers","delete_suppliers","view_purchase_orders","create_purchase_orders","update_purchase_orders","view_grn","create_grn","view_orders","create_orders","update_orders","delete_orders","view_finance","view_petty_cash","create_petty_cash","update_petty_cash","delete_petty_cash","view_expense_categories","manage_expense_categories","view_bank_accounts","manage_bank_accounts","view_supplier_invoices","create_supplier_invoices","update_supplier_invoices","view_promotions","create_promotions","update_promotions","delete_promotions","view_coupons","create_coupons","update_coupons","delete_coupons","view_combos","create_combos","update_combos","delete_combos","view_website","update_website","view_reports","export_reports","view_settings","update_settings","view_shipping","update_shipping","view_payment_methods","manage_payment_methods","view_tax_settings","update_tax_settings","access_pos","create_pos_orders","view_pos_orders","manage_pos_cart","view_pos_inventory","process_pos_exchange","view_pos_exchanges","view_communications","send_custom_notifications","change_pos_location","create_pos_pretty_cash","view_pos_pretty_cash","update_pos_pretty_cash","delete_pos_pretty_cash","approve_grn","approve_po"]`,
	)

	var adminRoleID uint64
	if err := db.QueryRow(`SELECT id FROM roles WHERE LOWER(ref) = 'admin' LIMIT 1`).Scan(&adminRoleID); err != nil {
		t.Fatalf("lookup admin role: %v", err)
	}

	userRef := auth.NewRef("tst-", 8, true)
	tok := createTestUserSession(t, db, secret, userRef, "admin", adminRoleID, "ADMIN")

	return &testEnv{
		t:          t,
		Engine:     router.New(cfg, db, nil, time.Now().UTC()),
		DB:         db,
		AdminToken: tok,
		JWTSecret:  secret,
		EncKey:     encKey,
	}
}

func createTestUserSession(t *testing.T, db *sql.DB, jwtSecret, userRef, roleRef string, roleID uint64, claimsRole string) string {
	t.Helper()
	jti, _ := auth.NewSessionID()
	res, err := db.Exec(
		`INSERT INTO users (ref, username, email, role_id, role_ref, auth_provider, email_verified, status, is_deleted)
		 VALUES (?, ?, ?, ?, ?, 'password', 1, 1, 0)`,
		userRef, "Tester "+userRef, userRef+"@test.neverbe.local", roleID, roleRef,
	)
	if err != nil {
		t.Fatalf("insert test user: %v", err)
	}
	uidInt, _ := res.LastInsertId()
	uid := uint64(uidInt)

	if _, err := db.Exec(
		`INSERT INTO user_sessions (jti, user_id, expires_at) VALUES (?, ?, DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 1 HOUR))`,
		jti, uid,
	); err != nil {
		t.Fatalf("insert test session: %v", err)
	}

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM user_sessions WHERE jti = ?`, jti)
		_, _ = db.Exec(`DELETE FROM users WHERE id = ?`, uid)
	})

	tok, err := auth.SignToken(auth.Claims{
		SessionID: jti,
		UserID:    uid,
		UserRef:   userRef,
		Email:     userRef + "@test.neverbe.local",
		Username:  "Tester " + userRef,
		Role:      claimsRole,
	}, jwtSecret, time.Hour, time.Now().UTC())
	if err != nil {
		t.Fatalf("SignToken failed: %v", err)
	}
	return tok
}

func (e *testEnv) createScopedUser(perms []string) string {
	e.t.Helper()
	roleRef := auth.NewRef("tr-", 6, true)
	permJSON, _ := json.Marshal(perms)
	res, err := e.DB.Exec(
		`INSERT INTO roles (ref, name, permissions, is_system) VALUES (?, ?, ?, 0)`,
		roleRef, "Role "+roleRef, string(permJSON),
	)
	if err != nil {
		e.t.Fatalf("insert scoped role: %v", err)
	}
	rid, _ := res.LastInsertId()
	e.t.Cleanup(func() {
		_, _ = e.DB.Exec(`DELETE FROM roles WHERE id = ?`, rid)
	})
	return createTestUserSession(e.t, e.DB, e.JWTSecret, auth.NewRef("tu-", 6, true), roleRef, uint64(rid), roleRef)
}

func (e *testEnv) doReq(method, path, token string, body []byte, contentType string) *httptest.ResponseRecorder {
	var r *bytes.Reader
	if body != nil {
		r = bytes.NewReader(body)
	} else {
		r = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	e.Engine.ServeHTTP(w, req)
	return w
}

func (e *testEnv) authedGet(path string) *httptest.ResponseRecorder {
	return e.doReq(http.MethodGet, path, e.AdminToken, nil, "")
}

func (e *testEnv) authedJSON(method, path string, payload any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(payload)
	return e.doReq(method, path, e.AdminToken, b, "application/json")
}

func (e *testEnv) authedMultipartData(method, path string, payload any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(payload)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("data", string(b))
	_ = mw.Close()
	return e.doReq(method, path, e.AdminToken, buf.Bytes(), mw.FormDataContentType())
}

// seedStockAndProduct inserts an isolated stock, product, variant, and inventory row cleaned up on test exit.
func (e *testEnv) seedStockAndProduct(qty int, buyingPrice, sellingPrice float64) (stockRef, prodRef string, stockID, prodID int64, invRef string) {
	e.t.Helper()
	suffix := strings.ToLower(auth.NewRef("s-", 6, true))
	stockRef = "st-" + suffix
	prodRef = "pr-" + suffix
	invRef = "iv-" + suffix

	sRes, err := e.DB.Exec(`INSERT INTO stocks (ref, name, status, is_deleted) VALUES (?, ?, 1, 0)`, stockRef, "Stock "+suffix)
	if err != nil {
		e.t.Fatalf("seed stock: %v", err)
	}
	stockID, _ = sRes.LastInsertId()

	pRes, err := e.DB.Exec(
		`INSERT INTO products (ref, name, name_lower, category, brand, buying_price, selling_price, market_price, discount, listing, status, is_deleted, total_stock, in_stock)
		 VALUES (?, ?, ?, 'Sneakers', 'Nike', ?, ?, ?, 0, 1, 1, 0, ?, ?)`,
		prodRef, "Shoe "+suffix, "shoe "+suffix, buyingPrice, sellingPrice, sellingPrice+500, qty, qty > 0,
	)
	if err != nil {
		e.t.Fatalf("seed product: %v", err)
	}
	prodID, _ = pRes.LastInsertId()

	if _, err := e.DB.Exec(
		`INSERT INTO product_variants (ref, product_id, variant_name, sizes, status, is_deleted) VALUES ('v1', ?, 'Black', '["42"]', 1, 0)`,
		prodID,
	); err != nil {
		e.t.Fatalf("seed variant: %v", err)
	}

	if _, err := e.DB.Exec(
		`INSERT INTO stock_inventory (ref, product_id, variant_ref, size, stock_id, quantity) VALUES (?, ?, 'v1', '42', ?, ?)`,
		invRef, prodID, stockID, qty,
	); err != nil {
		e.t.Fatalf("seed inventory: %v", err)
	}

	e.t.Cleanup(func() {
		_, _ = e.DB.Exec(`DELETE FROM stock_inventory WHERE ref = ?`, invRef)
		_, _ = e.DB.Exec(`DELETE FROM product_variants WHERE product_id = ?`, prodID)
		_, _ = e.DB.Exec(`DELETE FROM products WHERE id = ?`, prodID)
		_, _ = e.DB.Exec(`DELETE FROM stocks WHERE id = ?`, stockID)
	})
	return stockRef, prodRef, stockID, prodID, invRef
}
