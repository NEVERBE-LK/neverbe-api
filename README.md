# server

High-performance Go API server built with **Gin**, **MySQL/MariaDB**, and **Cloudflare R2**.

## Environments (`testing` & `production`)

- **Testing (local default):** `.env.testing`
  - Local MySQL `8.4` database: `neverbe_testing` (47-table schema synced from production data)
  - Dedicated Cloudflare R2 testing bucket: `neverbe-object-storage-testing` (`https://test-storage.neverbe.lk`)
- **Production (`5.222.49.34`):** `.env.production`
  - MariaDB `11.8` database: `neverbe`
  - Cloudflare R2 bucket: `neverbe-object-storage` (`https://storage.neverbe.lk`)

## Local Development

```bash
# Hot-reload server on :8080 using .env.testing
make dev

# Or run without hot-reload
make run-testing
```

Verify health:
```bash
curl http://localhost:8080/health
```

## Testing & Database Commands

```bash
# Unit tests only
make test

# Unit + MySQL integration tests (against neverbe_testing)
make test-int

# Refresh local neverbe_testing data from production (ssh neverbe)
make db-sync
```

## Build & Deploy to Hetzner (`5.222.49.34`)

```bash
make build-linux
scp bin/server neverbe:/usr/local/bin/api-server
```

## CI/CD (GitHub Actions → Hetzner)

- Workflow: [`.github/workflows/ci-deploy.yml`](.github/workflows/ci-deploy.yml) runs `go vet`, MariaDB `11.8` integration tests (`go test -race -count=1 ./...`), builds the static Linux binary, and deploys atomically to `/opt/neverbe/releases/<sha>` on `main` pushes.
- Systemd unit template: [`deploy/neverbe-api.service`](deploy/neverbe-api.service) (expects `/etc/neverbe/api.env` and `/opt/neverbe/current/api-server`).
- Required GitHub repository secrets: `HETZNER_HOST`, `HETZNER_USER`, `HETZNER_SSH_KEY`, `HETZNER_KNOWN_HOSTS`.
