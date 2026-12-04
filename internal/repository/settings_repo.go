package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// SettingsRepository manages app_settings, sliders, shipping_rules, templates, otp_verifications, and reviews.
type SettingsRepository struct {
	db *sql.DB
}

// NewSettingsRepository creates a SettingsRepository.
func NewSettingsRepository(db *sql.DB) *SettingsRepository {
	return &SettingsRepository{db: db}
}

// ==================== App Settings ====================

func (r *SettingsRepository) GetAppSetting(ctx context.Context, ref string) (map[string]any, error) {
	var raw []byte
	err := r.db.QueryRowContext(ctx, `SELECT payload FROM app_settings WHERE ref = ? LIMIT 1`, ref).Scan(&raw)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any)
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *SettingsRepository) UpsertAppSetting(ctx context.Context, ref, namespace string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = r.db.ExecContext(
		ctx,
		`INSERT INTO app_settings (ref, namespace, payload, updated_at)
		 VALUES (?, ?, ?, UTC_TIMESTAMP(3))
		 ON DUPLICATE KEY UPDATE namespace = VALUES(namespace), payload = VALUES(payload), updated_at = UTC_TIMESTAMP(3)`,
		ref, namespace, string(b),
	)
	return err
}

// ==================== Sliders / Banners ====================

func (r *SettingsRepository) ListSliders(ctx context.Context) ([]domain.Slider, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, file_name, url, sort_order, created_at
		 FROM sliders ORDER BY sort_order ASC, created_at ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Slider, 0)
	for rows.Next() {
		var s domain.Slider
		var createdAt sql.NullTime
		if err := rows.Scan(&s.ID, &s.FileName, &s.URL, &s.SortOrder, &createdAt); err != nil {
			return nil, err
		}
		s.CreatedAt = formatTime(createdAt)
		list = append(list, s)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) CreateSlider(ctx context.Context, s domain.Slider) (*domain.Slider, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO sliders (ref, file_name, url, sort_order, created_at) VALUES (?, ?, ?, ?, ?)`,
			auth.NewTempRef(), s.FileName, s.URL, s.SortOrder, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "sliders", id, auth.RefPrefixSlider)
		return err
	})
	if err != nil {
		return nil, err
	}
	s.ID = createdRef
	s.CreatedAt = formatRequiredTime(now)
	return &s, nil
}

func (r *SettingsRepository) FindSliderByRef(ctx context.Context, ref string) (*domain.Slider, error) {
	var s domain.Slider
	var createdAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, file_name, url, sort_order, created_at FROM sliders WHERE ref = ? LIMIT 1`,
		ref,
	).Scan(&s.ID, &s.FileName, &s.URL, &s.SortOrder, &createdAt)
	if err != nil {
		return nil, err
	}
	s.CreatedAt = formatTime(createdAt)
	return &s, nil
}

func (r *SettingsRepository) DeleteSlider(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM sliders WHERE ref = ?`, ref)
	return err
}

// ==================== Shipping Rules ====================

func (r *SettingsRepository) ListShippingRules(ctx context.Context, onlyActive bool) ([]domain.ShippingRule, error) {
	query := `SELECT ref, name, min_weight, max_weight, rate, is_active, is_incremental, base_weight, per_kg_rate, created_at, updated_at
	          FROM shipping_rules`
	if onlyActive {
		query += ` WHERE is_active = 1`
	}
	query += ` ORDER BY min_weight ASC`

	rows, err := r.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.ShippingRule, 0)
	for rows.Next() {
		var sr domain.ShippingRule
		var baseWeight, perKg sql.NullFloat64
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(&sr.ID, &sr.Name, &sr.MinWeight, &sr.MaxWeight, &sr.Rate, &sr.IsActive, &sr.IsIncremental, &baseWeight, &perKg, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		if baseWeight.Valid {
			v := baseWeight.Float64
			sr.BaseWeight = &v
		}
		if perKg.Valid {
			v := perKg.Float64
			sr.PerKgRate = &v
		}
		sr.CreatedAt = formatTime(createdAt)
		sr.UpdatedAt = formatTime(updatedAt)
		list = append(list, sr)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) FindShippingRuleByRef(ctx context.Context, ref string) (*domain.ShippingRule, error) {
	var sr domain.ShippingRule
	var baseWeight, perKg sql.NullFloat64
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, min_weight, max_weight, rate, is_active, is_incremental, base_weight, per_kg_rate, created_at, updated_at
		 FROM shipping_rules WHERE ref = ? LIMIT 1`,
		ref,
	).Scan(&sr.ID, &sr.Name, &sr.MinWeight, &sr.MaxWeight, &sr.Rate, &sr.IsActive, &sr.IsIncremental, &baseWeight, &perKg, &createdAt, &updatedAt)
	if err != nil {
		return nil, err
	}
	if baseWeight.Valid {
		v := baseWeight.Float64
		sr.BaseWeight = &v
	}
	if perKg.Valid {
		v := perKg.Float64
		sr.PerKgRate = &v
	}
	sr.CreatedAt = formatTime(createdAt)
	sr.UpdatedAt = formatTime(updatedAt)
	return &sr, nil
}

func (r *SettingsRepository) CreateShippingRule(ctx context.Context, sr domain.ShippingRule) (string, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO shipping_rules (ref, name, min_weight, max_weight, rate, is_active, is_incremental, base_weight, per_kg_rate, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), sr.Name, sr.MinWeight, sr.MaxWeight, sr.Rate, boolToTinyInt(sr.IsActive), boolToTinyInt(sr.IsIncremental),
			sr.BaseWeight, sr.PerKgRate, now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "shipping_rules", id, auth.RefPrefixShippingRule)
		return err
	})
	return createdRef, err
}

func (r *SettingsRepository) UpdateShippingRule(ctx context.Context, ref string, sr domain.ShippingRule) error {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE shipping_rules SET name = ?, min_weight = ?, max_weight = ?, rate = ?, is_active = ?, is_incremental = ?, base_weight = ?, per_kg_rate = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ?`,
		sr.Name, sr.MinWeight, sr.MaxWeight, sr.Rate, boolToTinyInt(sr.IsActive), boolToTinyInt(sr.IsIncremental),
		sr.BaseWeight, sr.PerKgRate, ref,
	)
	return err
}

func (r *SettingsRepository) DeleteShippingRule(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM shipping_rules WHERE ref = ?`, ref)
	return err
}

// ==================== Templates ====================

func (r *SettingsRepository) ListMailTemplates(ctx context.Context) ([]domain.EmailTemplate, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, subject, html, updated_at FROM mail_templates ORDER BY ref ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.EmailTemplate, 0)
	for rows.Next() {
		var t domain.EmailTemplate
		var updatedAt sql.NullTime
		if err := rows.Scan(&t.ID, &t.Subject, &t.HTML, &updatedAt); err != nil {
			return nil, err
		}
		t.UpdatedAt = formatTime(updatedAt)
		list = append(list, t)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) GetMailTemplate(ctx context.Context, ref string) (*domain.EmailTemplate, error) {
	var t domain.EmailTemplate
	var updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, subject, html, updated_at FROM mail_templates WHERE ref = ? LIMIT 1`,
		ref,
	).Scan(&t.ID, &t.Subject, &t.HTML, &updatedAt)
	if err != nil {
		return nil, err
	}
	t.UpdatedAt = formatTime(updatedAt)
	return &t, nil
}

func (r *SettingsRepository) UpsertMailTemplate(ctx context.Context, ref, subject, html string) error {
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO mail_templates (ref, subject, html, updated_at)
		 VALUES (?, ?, ?, UTC_TIMESTAMP(3))
		 ON DUPLICATE KEY UPDATE subject = VALUES(subject), html = VALUES(html), updated_at = UTC_TIMESTAMP(3)`,
		ref, subject, html,
	)
	return err
}

func (r *SettingsRepository) ListSMSTemplates(ctx context.Context) ([]domain.SMSTemplate, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT ref, name, COALESCE(en, ''), COALESCE(si, ''), COALESCE(ta, ''), variables, updated_at FROM sms_templates ORDER BY ref ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.SMSTemplate, 0)
	for rows.Next() {
		var t domain.SMSTemplate
		var varsRaw []byte
		var updatedAt sql.NullTime
		if err := rows.Scan(&t.ID, &t.Name, &t.EN, &t.SI, &t.TA, &varsRaw, &updatedAt); err != nil {
			return nil, err
		}
		t.Variables = []string{}
		unmarshalJSONSlice(varsRaw, &t.Variables)
		t.UpdatedAt = formatTime(updatedAt)
		list = append(list, t)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) GetSMSTemplate(ctx context.Context, ref string) (*domain.SMSTemplate, error) {
	var t domain.SMSTemplate
	var varsRaw []byte
	var updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, name, COALESCE(en, ''), COALESCE(si, ''), COALESCE(ta, ''), variables, updated_at
		 FROM sms_templates WHERE ref = ? LIMIT 1`,
		ref,
	).Scan(&t.ID, &t.Name, &t.EN, &t.SI, &t.TA, &varsRaw, &updatedAt)
	if err != nil {
		return nil, err
	}
	t.Variables = []string{}
	unmarshalJSONSlice(varsRaw, &t.Variables)
	t.UpdatedAt = formatTime(updatedAt)
	return &t, nil
}

func (r *SettingsRepository) UpsertSMSTemplate(ctx context.Context, t domain.SMSTemplate) error {
	_, err := r.db.ExecContext(
		ctx,
		`INSERT INTO sms_templates (ref, name, en, si, ta, variables, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))
		 ON DUPLICATE KEY UPDATE name = VALUES(name), en = VALUES(en), si = VALUES(si), ta = VALUES(ta), variables = VALUES(variables), updated_at = UTC_TIMESTAMP(3)`,
		t.ID, t.Name, emptyToNull(t.EN), emptyToNull(t.SI), emptyToNull(t.TA), marshalJSONRequired(t.Variables, "[]"),
	)
	return err
}

// ==================== OTP Verifications ====================

func (r *SettingsRepository) FindLatestOTP(ctx context.Context, phoneKey string) (*domain.OTPRecord, error) {
	var o domain.OTPRecord
	var email sql.NullString
	var verifiedAt, createdAt, expiresAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT id, ref, phone, email, otp_hash, purpose, attempts, verified, verified_at, consumed, created_at, expires_at
		 FROM otp_verifications
		 WHERE phone = ?
		 ORDER BY created_at DESC, id DESC
		 LIMIT 1`,
		phoneKey,
	).Scan(&o.ID, &o.Ref, &o.Phone, &email, &o.OTPHash, &o.Purpose, &o.Attempts, &o.Verified, &verifiedAt, &o.Consumed, &createdAt, &expiresAt)
	if err != nil {
		return nil, err
	}
	o.Email = nullStringValue(email)
	o.CreatedAt = formatTime(createdAt)
	o.ExpiresAt = formatTime(expiresAt)
	if createdAt.Valid {
		o.CreatedTS = createdAt.Time.UTC().Unix()
	}
	if expiresAt.Valid {
		o.ExpiresTS = expiresAt.Time.UTC().Unix()
	}
	if verifiedAt.Valid {
		s := formatTime(verifiedAt)
		o.VerifiedAt = &s
	}
	return &o, nil
}

func (r *SettingsRepository) CreateOTP(ctx context.Context, _ string, phoneKey, email, otpHash, purpose string, expiresAt time.Time) error {
	now := time.Now().UTC()
	return database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO otp_verifications (ref, phone, email, otp_hash, purpose, attempts, verified, consumed, expires_at, created_at)
			 VALUES (?, ?, ?, ?, ?, 0, 0, 0, ?, ?)`,
			auth.NewTempRef(), phoneKey, emptyToNull(email), otpHash, purpose, expiresAt.UTC(), now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		_, err = database.AssignRefTx(ctx, tx, "otp_verifications", id, auth.RefPrefixOTP)
		return err
	})
}

func (r *SettingsRepository) IncrementOTPAttempts(ctx context.Context, id uint64, attempts int) error {
	_, err := r.db.ExecContext(ctx, `UPDATE otp_verifications SET attempts = ? WHERE id = ?`, attempts, id)
	return err
}

func (r *SettingsRepository) MarkOTPVerified(ctx context.Context, id uint64, consume bool) error {
	if consume {
		_, err := r.db.ExecContext(
			ctx,
			`UPDATE otp_verifications SET verified = 1, verified_at = UTC_TIMESTAMP(3), consumed = 1, consumed_at = UTC_TIMESTAMP(3) WHERE id = ?`,
			id,
		)
		return err
	}
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE otp_verifications SET verified = 1, verified_at = UTC_TIMESTAMP(3) WHERE id = ?`,
		id,
	)
	return err
}

func (r *SettingsRepository) HasRecentVerifiedOTP(ctx context.Context, phoneKey string, window time.Duration) (bool, error) {
	cutoff := time.Now().UTC().Add(-window)
	var count int
	err := r.db.QueryRowContext(
		ctx,
		`SELECT COUNT(*) FROM otp_verifications WHERE phone = ? AND verified = 1 AND consumed = 0 AND verified_at >= ?`,
		phoneKey, cutoff,
	).Scan(&count)
	return count > 0, err
}

func (r *SettingsRepository) ConsumeLatestOTP(ctx context.Context, phoneKey string) error {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE otp_verifications SET consumed = 1, consumed_at = UTC_TIMESTAMP(3) WHERE phone = ? AND verified = 1 AND consumed = 0`,
		phoneKey,
	)
	return err
}

func (r *SettingsRepository) DeleteLatestUnverifiedOTP(ctx context.Context, phoneKey string) error {
	_, err := r.db.ExecContext(
		ctx,
		`DELETE FROM otp_verifications WHERE phone = ? AND verified = 0 AND consumed = 0 ORDER BY created_at DESC, id DESC LIMIT 1`,
		phoneKey,
	)
	return err
}

// ==================== Reviews ====================

func (r *SettingsRepository) ListUserReviews(ctx context.Context, userRef string) ([]domain.Review, error) {
	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, COALESCE(product_ref, ''), COALESCE(user_ref, ''), user_name, rating, COALESCE(review, ''),
		        images, source, COALESCE(external_id, ''), status, is_deleted, created_at, updated_at
		 FROM reviews
		 WHERE user_ref = ? AND is_deleted = 0
		 ORDER BY created_at DESC`,
		userRef,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]domain.Review, 0)
	for rows.Next() {
		var rv domain.Review
		var imgsRaw []byte
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&rv.ID, &rv.ItemID, &rv.UserID, &rv.UserName, &rv.Rating, &rv.Review,
			&imgsRaw, &rv.Source, &rv.ExternalID, &rv.Status, &rv.IsDeleted, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		rv.ReviewID = rv.ID
		unmarshalJSONSlice(imgsRaw, &rv.Images)
		rv.CreatedAt = formatTime(createdAt)
		rv.UpdatedAt = formatTime(updatedAt)
		list = append(list, rv)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) ListWebReviews(ctx context.Context, limit int, itemRef, source string) ([]domain.Review, error) {
	clauses := []string{"status = 'APPROVED'", "is_deleted = 0"}
	args := make([]any, 0)
	if itemRef != "" {
		clauses = append(clauses, "product_ref = ?")
		args = append(args, itemRef)
	}
	if source != "" {
		clauses = append(clauses, "source = ?")
		args = append(args, source)
	}
	args = append(args, limit)

	rows, err := r.db.QueryContext(
		ctx,
		`SELECT ref, COALESCE(product_ref, ''), COALESCE(user_ref, ''), user_name, rating, COALESCE(review, ''),
		        images, source, COALESCE(external_id, ''), status, is_deleted, created_at, updated_at
		 FROM reviews
		 WHERE `+joinClauses(clauses)+`
		 ORDER BY created_at DESC LIMIT ?`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.Review, 0)
	for rows.Next() {
		var rv domain.Review
		var imgsRaw []byte
		var createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&rv.ID, &rv.ItemID, &rv.UserID, &rv.UserName, &rv.Rating, &rv.Review,
			&imgsRaw, &rv.Source, &rv.ExternalID, &rv.Status, &rv.IsDeleted, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		rv.ReviewID = rv.ID
		unmarshalJSONSlice(imgsRaw, &rv.Images)
		rv.CreatedAt = formatTime(createdAt)
		rv.UpdatedAt = formatTime(updatedAt)
		list = append(list, rv)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) CreateReview(ctx context.Context, rv domain.Review) (*domain.Review, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var prodID any
		if rv.ItemID != "" {
			var pid uint64
			if tx.QueryRowContext(ctx, `SELECT id FROM products WHERE ref = ? LIMIT 1`, rv.ItemID).Scan(&pid) == nil {
				prodID = pid
			}
		}

		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO reviews (ref, product_id, product_ref, user_id, user_ref, user_name, rating, review, images, source, external_id, status, is_deleted, created_at, updated_at)
			 VALUES (?, ?, ?, NULL, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
			auth.NewTempRef(), prodID, emptyToNull(rv.ItemID), emptyToNull(rv.UserID), rv.UserName, rv.Rating,
			emptyToNull(rv.Review), marshalJSONOrNull(rv.Images), rv.Source, emptyToNull(rv.ExternalID),
			rv.Status, now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "reviews", id, auth.RefPrefixReview)
		return err
	})
	if err != nil {
		return nil, err
	}
	rv.ID = createdRef
	rv.ReviewID = createdRef
	rv.CreatedAt = formatRequiredTime(now)
	rv.UpdatedAt = formatRequiredTime(now)
	return &rv, nil
}

func (r *SettingsRepository) FindReviewByRef(ctx context.Context, ref string) (*domain.Review, error) {
	var rv domain.Review
	var imgsRaw []byte
	var createdAt, updatedAt sql.NullTime
	err := r.db.QueryRowContext(
		ctx,
		`SELECT ref, COALESCE(product_ref, ''), COALESCE(user_ref, ''), user_name, rating, COALESCE(review, ''),
		        images, source, COALESCE(external_id, ''), status, is_deleted, created_at, updated_at
		 FROM reviews WHERE ref = ? AND is_deleted = 0 LIMIT 1`,
		ref,
	).Scan(
		&rv.ID, &rv.ItemID, &rv.UserID, &rv.UserName, &rv.Rating, &rv.Review,
		&imgsRaw, &rv.Source, &rv.ExternalID, &rv.Status, &rv.IsDeleted, &createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	rv.ReviewID = rv.ID
	unmarshalJSONSlice(imgsRaw, &rv.Images)
	rv.CreatedAt = formatTime(createdAt)
	rv.UpdatedAt = formatTime(updatedAt)
	return &rv, nil
}

func (r *SettingsRepository) UpdateReview(ctx context.Context, ref string, rating *int, reviewText *string, status string) error {
	sets := []string{"updated_at = UTC_TIMESTAMP(3)"}
	args := make([]any, 0)
	if rating != nil {
		sets = append(sets, "rating = ?")
		args = append(args, *rating)
	}
	if reviewText != nil {
		sets = append(sets, "review = ?")
		args = append(args, *reviewText)
	}
	if status != "" {
		sets = append(sets, "status = ?")
		args = append(args, status)
	}
	args = append(args, ref)
	_, err := r.db.ExecContext(ctx, "UPDATE reviews SET "+joinComma(sets)+" WHERE ref = ? AND is_deleted = 0", args...)
	return err
}

func (r *SettingsRepository) SoftDeleteReview(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE reviews SET is_deleted = 1, updated_at = UTC_TIMESTAMP(3) WHERE ref = ?`, ref)
	return err
}

func joinClauses(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += " AND "
		}
		out += p
	}
	return out
}

func joinComma(parts []string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += ", "
		}
		out += p
	}
	return out
}
