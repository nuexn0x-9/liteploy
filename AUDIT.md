# Audit liteploy — 2026-12-12 — tier standard
Stack: Go 1.25 + Docker + Caddy + HTMX/xterm.js (zero DB) | Scope: repo `f:/LITEPLOY/liteploy` (no live URL) | Safety: read-only audit + verified fixes

## Summary
- Initial findings: CRIT 0 · HIGH 4 · MED 7 · LOW 5 · NOT TESTED 8
- After fixes (`go vet ./...`, `go test ./...`, `quick_scan.sh`): **11 FIXED (retest ok)** · Remaining open: HIGH 1 (operational off-host backup) · MED 1 (CI vuln scan) · LOW 3 (Docker root for socket, `DestroySession` Secure flag, operational alerts/runbook)
- Domain scores (pass/fail/partial/na/not-tested):
  - `security`: 14/0/1/3/1 (9 fixed, 1 partial open)
  - `data`: 2/1/0/8/0 (backup import fixed; automated off-host backup open)
  - `app-code`: 15/0/0/4/2 (2 fixed)
  - `infra-network`: 4/0/1/2/6 (2 fixed; root USER partial for `docker.sock`)
  - `devops-qa`: 6/0/1/2/2 (1 fixed; CI vuln scan partial)
  - `observability-dr`: 3/1/2/0/2
  - `perf`: 3/0/0/1/5 (1 fixed)
  - `product-compliance`: 2/0/0/3/1

Top 5 fixed/open items:
1. `SEC-01` [HIGH -> FIXED] Secret redaction (`webhook_secret`, `git_token`, `git_ssh_key`, `registry_auth.password`) on `/api/applications*` JSON responses.
2. `SEC-02` [HIGH -> FIXED] Per-IP rate limiting added on `POST /login`, `POST /setup`, and `POST /api/webhooks/{app_id}`.
3. `SEC-06` [HIGH -> FIXED] `ImportBackup` path traversal/volume guard, 256 MB decompression cap, and `MaxBytesReader` (50 MB).
4. `INF-01` [HIGH -> FIXED] `Dockerfile` builder updated from `golang:1.23-alpine` to `golang:1.25-alpine` + `HEALTHCHECK` & `.dockerignore` added.
5. `DATA-01` [HIGH -> OPEN] Manual backup export/import exists, but automated scheduled off-host encrypted backup & restore drill remain operational tasks.

## Findings

### Security
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
SEC-01 | HIGH | FIXED (retest ok) | `internal/api/handlers_app.go:557-660` | Raw `*application.Application` serialized `webhook_secret`, `git_token`, `git_ssh_key`, `registry_auth.password` | Redact sensitive fields via `sanitizeAppForAPI` (`TestAPI_RedactsSecrets` pass).
SEC-02 | HIGH | FIXED (retest ok) | `internal/api/ratelimit.go`, `internal/api/server.go:130-210` | `POST /login`, `POST /setup`, `/api/webhooks/{app_id}` had no rate limiting | Added bounded per-IP rate limiter (`TestSecurity_LoginRateLimit` pass).
SEC-03 | MED | FIXED (retest ok) | `internal/api/server.go:223-236` | No `X-Content-Type-Options`, `X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`, `CSP`, `HSTS` | Added `securityMiddleware` (`TestSecurity_HeadersAndStaticCache` pass).
SEC-04 | MED | FIXED (retest ok) | `internal/auth/users.go:19-175`, `internal/auth/auth.go:41-130`, `internal/api/handlers_app.go:547-555` | Password change left existing stateless sessions valid | Added `TokenVersion` checked on auth & bumped on `ChangePassword`/`ResetPassword` (`TestSecurity_PasswordChangeInvalidatesOldSession` pass).
SEC-05 | MED | FIXED (retest ok) | `internal/api/handlers_auth.go:88-120`, `internal/api/handlers_app.go:580-660` | Cookie-auth mutating `/api/*` endpoints lacked CSRF/Origin/media-type guards | Added `Sec-Fetch-Site`, `Origin`, optional `X-CSRF-Token`, and `application/json` checks (`TestSecurity_APICSRFOriginAndMediaTypeGuards` pass).
SEC-06 | HIGH | FIXED (retest ok) | `internal/storage/backup.go:81-158`, `internal/api/handlers_app.go:804-832` | `ImportBackup` lacked `MaxBytesReader`, tar decompression cap, and `s.safePath` / `IsAbs` check | Added `MaxBytesReader`, 256 MB cap, `s.safePath`, and generic error redirects (`TestImportBackup_RejectsPathTraversal` pass).
SEC-07 | MED | FIXED (retest ok) | `internal/api/handlers_app.go`, `internal/api/handlers_auth.go:196`, `internal/api/handlers_extra.go:317` | Unbounded JSON bodies & raw `err.Error()` leaked in 500/redirects | Added `MaxBytesReader` (1 MB), escaped redirect errors, and logged raw errors server-side.
SEC-09 | MED | FIXED (retest ok) | `internal/api/server.go:211-221` | No HTTP panic recovery middleware | Added `recoverMiddleware` logging panics and returning 500.
SEC-08 | LOW | PARTIAL | `internal/auth/auth.go:166-200` | `DestroySession` omits `Secure`; `IsHTTPSRequest` trusts `X-Forwarded-Proto` from any peer | Restrict forwarded proto trust to loopback/private proxy peers when deploying behind reverse proxy.

### Data
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
DATA-01 | HIGH | FAIL | `internal/storage/backup.go`, `docs/backup.md` | Only manual `/settings/backup/export` & import exist; no automated encrypted off-host cron or restore test | Schedule automated encrypted off-host backup of `LITEPLOY_DATA_DIR` and verify periodic restore drills.

### App Code
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
APP-01 | LOW | FIXED (retest ok) | `internal/system/settings.go:220-238` | `defer resp.Body.Close()` inside loop in `GetServerPublicIP` | Close `resp.Body` immediately per iteration.
APP-02 | LOW | FIXED (retest ok) | `internal/api/handlers_app.go:690-701` | `handleAPIDeleteApplication` returned 500 with raw error on missing app | Return 404 on not-found and generic 500 on internal errors.

### Infra & Network
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
INF-01 | HIGH | FIXED (retest ok) | `Dockerfile:2` vs `go.mod:3` | `Dockerfile` used `golang:1.23-alpine` for `go 1.25.0` module | Updated builder base image to `golang:1.25-alpine`.
INF-02 | MED | FIXED (retest ok) | `Dockerfile:46-49`, `.dockerignore` | Missing `HEALTHCHECK` and `.dockerignore` | Added `HEALTHCHECK` on `/health` and `.dockerignore` (`quick_scan.sh` clean).
INF-03 | LOW | PARTIAL | `Dockerfile:27-49` | Runtime container runs as `root` (required if host `/var/run/docker.sock` is mounted without GID mapping) | Run with mapped `docker` group GID or rootless Docker socket proxy in hardened prod setups.

### DevOps & QA
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
DEV-02 | LOW | FIXED (retest ok) | `.env.example`, `.gitignore:29-31` | Missing `.env.example` and `.env` not in `.gitignore` | Added `.env.example` and `.env` / `.env.*` ignores in `.gitignore`.
DEV-01 | MED | PARTIAL | `.github/workflows/ci.yml:1-42` | CI runs `gofmt`, `go vet`, `go test`, `go build`, but lacks `govulncheck` / secret scan | Add `govulncheck ./...` and secret scan step to `.github/workflows/ci.yml`.

### Observability & DR
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
OBS-01 | MED | FAIL | `docs/` | No uptime/alerting config, formal RPO/RTO target, or DR runbook in repo | Document RPO/RTO and incident runbooks in `docs/` and configure external `/health` uptime alerting.

### Performance
ID | Sev | Status | Where | Evidence | Fix
---|---|---|---|---|---
PERF-01 | MED | FIXED (retest ok) | `internal/api/server.go:124-129` | Embedded `/static/` assets (`xterm.min.js` 289 KB, `app.css` 64 KB) served without `Cache-Control` | Added `Cache-Control: public, max-age=3600` on `/static/` (`TestSecurity_HeadersAndStaticCache` pass).

## Not tested (reason)
- Live TLS/HTTPS headers, cert expiry, DNS records, and origin firewall isolation: no live URL or VPS SSH access provided.
- `govulncheck ./...` dependency CVE scan: `go install` blocked by local TLS proxy certificate (`x509: certificate signed by unknown authority`).
- Core Web Vitals, p95 latency, load/concurrency stress test, and backup restore drill: no running server/browser target in scope.

## Next step
- Rotate/verify any production `LITEPLOY_SESSION_SECRET` and configure automated off-host encrypted backups + external `/health` monitoring before production cutover.
