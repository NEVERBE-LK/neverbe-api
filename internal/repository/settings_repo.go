package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"server/internal/auth"
	"server/internal/database"
	"server/internal/domain"
)

// SettingsRepository manages app_settings, storefront_media, shipping_rules, and otp_verifications.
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

// ==================== Storefront Media ====================

func scanStorefrontMedia(row interface{ Scan(...any) error }) (*domain.StorefrontMedia, error) {
	var m domain.StorefrontMedia
	var eyebrow, subtitle, ctaLabel, ctaHref, secLabel, secHref sql.NullString
	var createdAt, updatedAt sql.NullTime
	if err := row.Scan(
		&m.ID, &m.Slot, &eyebrow, &m.Title, &subtitle,
		&ctaLabel, &ctaHref, &secLabel, &secHref,
		&m.ImageURL, &m.AltText, &m.FileName, &m.SortOrder, &m.IsActive,
		&createdAt, &updatedAt,
	); err != nil {
		return nil, err
	}
	m.Eyebrow = nullStringValue(eyebrow)
	m.Subtitle = nullStringValue(subtitle)
	m.CTALabel = nullStringValue(ctaLabel)
	m.CTAHref = nullStringValue(ctaHref)
	m.SecondaryCTALabel = nullStringValue(secLabel)
	m.SecondaryCTAHref = nullStringValue(secHref)
	m.CreatedAt = formatTime(createdAt)
	m.UpdatedAt = formatTime(updatedAt)
	return &m, nil
}

func (r *SettingsRepository) ListStorefrontMedia(ctx context.Context, slot string, activeOnly bool) ([]domain.StorefrontMedia, error) {
	query := `SELECT ref, slot, eyebrow, title, subtitle, cta_label, cta_href, secondary_cta_label, secondary_cta_href,
	                 image_url, alt_text, file_name, sort_order, is_active, created_at, updated_at
	          FROM storefront_media WHERE 1=1`
	args := make([]any, 0, 2)
	if slot != "" {
		query += ` AND slot = ?`
		args = append(args, slot)
	}
	if activeOnly {
		query += ` AND is_active = 1`
	}
	query += ` ORDER BY sort_order ASC, id ASC`

	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]domain.StorefrontMedia, 0)
	for rows.Next() {
		item, err := scanStorefrontMedia(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, *item)
	}
	return list, rows.Err()
}

func (r *SettingsRepository) FindStorefrontMediaByRef(ctx context.Context, ref string) (*domain.StorefrontMedia, error) {
	row := r.db.QueryRowContext(
		ctx,
		`SELECT ref, slot, eyebrow, title, subtitle, cta_label, cta_href, secondary_cta_label, secondary_cta_href,
		        image_url, alt_text, file_name, sort_order, is_active, created_at, updated_at
		 FROM storefront_media WHERE ref = ? LIMIT 1`,
		ref,
	)
	return scanStorefrontMedia(row)
}

func (r *SettingsRepository) CreateStorefrontMedia(ctx context.Context, m domain.StorefrontMedia) (*domain.StorefrontMedia, error) {
	now := time.Now().UTC()
	var createdRef string
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(
			ctx,
			`INSERT INTO storefront_media
			 (ref, slot, eyebrow, title, subtitle, cta_label, cta_href, secondary_cta_label, secondary_cta_href,
			  image_url, alt_text, file_name, sort_order, is_active, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			auth.NewTempRef(), m.Slot, nullableString(m.Eyebrow), m.Title, nullableString(m.Subtitle),
			nullableString(m.CTALabel), nullableString(m.CTAHref), nullableString(m.SecondaryCTALabel), nullableString(m.SecondaryCTAHref),
			m.ImageURL, m.AltText, m.FileName, m.SortOrder, boolToTinyInt(m.IsActive), now, now,
		)
		if err != nil {
			return err
		}
		id, _ := res.LastInsertId()
		createdRef, err = database.AssignRefTx(ctx, tx, "storefront_media", id, auth.RefPrefixStorefrontMedia)
		return err
	})
	if err != nil {
		return nil, err
	}
	m.ID = createdRef
	m.CreatedAt = formatRequiredTime(now)
	m.UpdatedAt = formatRequiredTime(now)
	return &m, nil
}

func (r *SettingsRepository) UpdateStorefrontMedia(ctx context.Context, ref string, m domain.StorefrontMedia) (*domain.StorefrontMedia, error) {
	_, err := r.db.ExecContext(
		ctx,
		`UPDATE storefront_media
		 SET slot = ?, eyebrow = ?, title = ?, subtitle = ?, cta_label = ?, cta_href = ?,
		     secondary_cta_label = ?, secondary_cta_href = ?, image_url = ?, alt_text = ?,
		     file_name = ?, sort_order = ?, is_active = ?, updated_at = UTC_TIMESTAMP(3)
		 WHERE ref = ?`,
		m.Slot, nullableString(m.Eyebrow), m.Title, nullableString(m.Subtitle),
		nullableString(m.CTALabel), nullableString(m.CTAHref), nullableString(m.SecondaryCTALabel), nullableString(m.SecondaryCTAHref),
		m.ImageURL, m.AltText, m.FileName, m.SortOrder, boolToTinyInt(m.IsActive), ref,
	)
	if err != nil {
		return nil, err
	}
	return r.FindStorefrontMediaByRef(ctx, ref)
}

func (r *SettingsRepository) DeleteStorefrontMedia(ctx context.Context, ref string) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM storefront_media WHERE ref = ?`, ref)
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

// IssueOTPWithCooldown checks the per-phone cooldown and creates a new OTP row inside a single transaction.
// Returns (retryAfterSeconds, nil) if blocked by cooldown, or (0, nil) when created.
func (r *SettingsRepository) IssueOTPWithCooldown(
	ctx context.Context,
	phoneKey, email, otpHash, purpose string,
	expiresAt time.Time,
	cooldown time.Duration,
) (int64, error) {
	now := time.Now().UTC()
	var retryAfter int64
	err := database.WithTx(ctx, r.db, func(tx *sql.Tx) error {
		var createdAt sql.NullTime
		err := tx.QueryRowContext(
			ctx,
			`SELECT created_at FROM otp_verifications WHERE phone = ? ORDER BY created_at DESC, id DESC LIMIT 1 FOR UPDATE`,
			phoneKey,
		).Scan(&createdAt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err == nil && createdAt.Valid {
			since := now.Unix() - createdAt.Time.UTC().Unix()
			cooldownSecs := int64(cooldown.Seconds())
			if since < cooldownSecs {
				retryAfter = cooldownSecs - since
				return nil
			}
		}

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
	return retryAfter, err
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
