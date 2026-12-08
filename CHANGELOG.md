# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.0-rc.1] - 2026-12-08

### Added
- Go gateway binary `ariazero-server` (`server/`) replacing Nginx + supervisord:
  - Serves embedded Nordic Frost WebUI (`go:embed`) with per-request Content-Security-Policy and security headers.
  - Cookie-based authentication (`az_session`, `HttpOnly`, `SameSite=Strict`, bcrypt cost 12, SQLite session store at `/config/ariazero/ariazero.db`), login rate limiting (5 failures / 15m -> HTTP `429` with `Retry-After`), and CSRF / WebSocket CSWSH `Origin` validation.
  - HTTP + WebSocket `/jsonrpc` proxy with server-side internal token injection, `aria2.shutdown` / `aria2.forceShutdown` blocking, and `dir` / `out` / `index-out` / dangerous-option sandboxing.
  - Child process supervision for `aria2c` and the internal legacy API (`disk_space_api.py` on `127.0.0.1:8081`) with exponential backoff restarts and graceful `SIGTERM` shutdown (`aria2.saveSession`).
  - Gateway rate limits and SSRF/path guards for legacy `/api/*` endpoints (`/api/resolve-torrent`, `/api/resolve-gdrive`, `/api/resolve-media-dir`).
- Login page (`LoginPage.tsx`), `apiFetch()` client helper, session expiry handling (`401` / WebSocket `4401`), `aria2` restart banner (WebSocket `1011`), logout button, conditional search visibility via `/api/config`, and self-hosted `Outfit` font (`@fontsource/outfit`).
- Non-root container entrypoint (`docker/entrypoint.sh`) supporting `PUID`, `PGID`, `UMASK`, plus `tini` PID 1 and `HEALTHCHECK`.
- Multi-stage `Dockerfile` (`node:lts-alpine` -> `golang:1.24-alpine` -> `debian:trixie-slim`) with pinned SHA-256 checksums for `aria2-zero` (`amd64` `v2026.06.10-release.1`, `arm64` `v2025.04.06-release.1`).
- `docker-compose.yml` (with optional Jackett `search` profile), `Makefile`, `scripts/smoke_test.sh`, GitHub Actions `ci.yml` + `release.yml`, `LICENSE` (MIT), and `THIRD_PARTY_NOTICES.md`.

### Changed
- Default HTTP container port changed from `80` to `8080`; internal `aria2c` RPC (`6800`) and legacy API (`8081`) bind strictly to `127.0.0.1` by default.
- BitTorrent peer/DHT port remains `6881` (`tcp` + `udp`).
- `OMDB_API_KEY` is read strictly from environment (or UI `X-OMDb-API-Key` header) with no hardcoded key; Jellyfin placeholder changed to `http://jellyfin:8096`.
- `linux/amd64` Docker image size reduced from `521 MB` (v0.x) to `220 MB` (~58% reduction).

### Removed
- Removed Samba (`smbd`, port `445`, `SMB_USER`/`SMB_PASSWORD` UI and config).
- Removed Nginx, `supervisord`, bundled Jackett/.NET, and automatic Jackett indexer setup script.
- Removed plaintext `/config.js`, `window.AriaZeroServerConfig`, client-side `rpcSecret` storage, and recursive `chmod`/`chown` on `/downloads`.

### Security
- Eliminated exposure of `ARIA2_RPC_SECRET` and passwords to the browser.
- Enforced origin checks on state-changing HTTP routes and WebSocket upgrades, plus localhost-only binding for internal RPC/API processes.

### Upgrade Notes (from v0.x)
- Update port mapping from `16980:80` to `16980:8080`, drop `445:445`, and drop `16800:6800` unless `ARIA2_RPC_EXPOSE=true` is explicitly needed.
- Run `sudo chown -R 1000:1000 /path/to/config /path/to/downloads` once on the host before starting v1.0.
- Retrieve the auto-generated initial password via `docker logs ariazero` if `ARIAZERO_PASSWORD` is not set.

## [0.x] - Legacy Releases
- Monolithic Debian root container running `supervisord`, `nginx`, `aria2-zero`, `disk_space_api.py`, `Jackett`, and `Samba`.
