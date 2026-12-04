# neverbe-api (`server/`) Rules

- **Go binary:** `/home/nadun-malwenna/.local/go/bin/go` (`go.mod` targets Go `1.26.10`).
- **Tests & Build:**
  - `MYSQL_TEST_DSN="neverbe_dev:neverbe_dev_pass@tcp(127.0.0.1:3306)/neverbe_testing?parseTime=true&loc=UTC&charset=utf8mb4" go test -race -count=1 ./...`
  - `make build-linux` produces static `CGO_ENABLED=0 GOOS=linux GOARCH=amd64` binary at `bin/server`.
- **Self-Contained Tests:** All tests in `internal/router/*_test.go` and `internal/database/*_test.go` must pass on a fresh empty `migrations/001_initial_schema.sql` MariaDB `11.8` database (as run in `.github/workflows/ci-deploy.yml`).
- **Key Invariants:**
  - Never commit `.env*` files or `bin/` binaries.
  - Keep `ProductionAllowedOrigins()` in `internal/config/config.go` aligned with `neverbe.lk`, `erp.neverbe.lk`, `pos.neverbe.lk` (with/without `www.`).
  - Keep in-house fraud detection in `internal/service/fraud_service.go` (no external fraud API).
  - Keep both `cost` and `shippingCost` in `POST /api/v1/web/shipping/calculate` (`internal/handler/web_settings_handler.go`).
- **Operations, Backups & CI/CD:** See `README.md`, `.github/workflows/ci-deploy.yml`, `.github/workflows/health-monitor.yml`, `deploy/neverbe-api@.service`, `deploy/neverbe-switch-upstream.sh`, and `deploy/neverbe-db-backup.*`.
