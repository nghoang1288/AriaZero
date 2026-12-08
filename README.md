# AriaZero — aria2-zero + AriaZero WebUI in Docker

AriaZero v1.0 packages **aria2-zero**, the Nordic Frost React + TypeScript WebUI, and a unified **`ariazero-server`** Go gateway into a hardened non-root container (`debian:trixie-slim`, ~220 MB on `amd64`).

> **Note for GitHub repository owner:** Please update the GitHub repository "About" description manually (it still references "AriaNg").

---

## Key Features

* **Single Authenticated HTTP Entrypoint (`:8080`)**: `ariazero-server` embeds the compiled WebUI, handles bcrypt cookie sessions (`az_session`) and login rate limiting, and proxies HTTP & WebSocket JSON-RPC (`/jsonrpc`) while injecting the internal `aria2` secret strictly on the server side.
* **No Secrets Sent to the Browser**: Legacy `config.js` and client-side `rpcSecret` injection are gone. Fonts (`@fontsource/outfit`) are self-hosted and protected by strict per-request Content-Security-Policy headers.
* **Non-Root Execution**: Runs under `PUID`/`PGID`/`UMASK` via `gosu` + `tini` (`PID 1`).
* **Strangler Compatibility**: Preserves all existing helper APIs (disk usage, download history, GDrive quota retry queue, media directory resolver, SHA-256 verification, Jellyfin refresh, optional Jackett search) behind an authenticated gateway until full Go migration in v1.1–v1.4.
* **Multi-Architecture**: `linux/amd64` and `linux/arm64`.
  * **aria2-zero version note:** `linux/amd64` pins `v2026.06.10-release.1`, while `linux/arm64` pins `v2025.04.06-release.1` because upstream `v2026.06.10-release.1` does not include a `linux/arm64` binary asset. Both downloads are SHA-256 verified at Docker build time.
* **Modular Search & No Bundled Samba**: Samba was removed in v1.0 (use host/NAS SMB/NFS shares instead), and Jackett is separated into an optional Compose service (`profiles: ["search"]`).

---

## Quick Start (Docker Compose)

1. Edit [docker-compose.yml](./docker-compose.yml) and replace `/path/to/downloads` with your host download folder owned by `PUID:PGID` (`1000:1000` by default).
2. Start AriaZero:

```bash
docker compose up -d
```

3. Retrieve the auto-generated initial admin password (if `ARIAZERO_PASSWORD` is unset):

```bash
docker logs ariazero
```

4. Open `http://<Docker-Host-IP>:16980` and sign in as `admin`.

### Optional: Enable Jackett Torrent Search

Start both containers using the `search` profile:

```bash
docker compose --profile search up -d
```

Then:
1. Open Jackett at `http://<Docker-Host-IP>:9117` and **set an admin password** in the Jackett dashboard.
2. Add your preferred indexers and copy the Jackett API key.
3. Configure `JACKETT_URL=http://jackett:9117`, `JACKETT_API_KEY=<your-key>`, and optionally `JACKETT_PUBLIC_URL=http://<Docker-Host-IP>:9117` on the `ariazero` service, then run `docker compose --profile search up -d`.

---

## Ports & Volumes

### Ports

| Container Port | Protocol | Purpose | Exposure |
|---|---|---|---|
| `8080` | TCP | WebUI, `/api/*`, and JSON-RPC proxy (`/jsonrpc`) | Published (e.g. `16980:8080`) |
| `6881` | TCP + UDP | BitTorrent peer & DHT port | Published (`6881:6881`) |
| `6800` | TCP | `aria2c` internal JSON-RPC | `127.0.0.1` only (unless `ARIA2_RPC_EXPOSE=true`) |
| `8081` | TCP | Internal legacy API (`disk_space_api.py`) | `127.0.0.1` only (never publish) |

### Volumes & `/config` Layout

* `/downloads`: Download destination directory. Must already be writable by `PUID:PGID`. AriaZero never runs `chown`/`chmod` recursively on `/downloads`.
* `/config`:
  ```
  /config/
  ├── aria2.conf          # User-editable; security-critical flags are overridden via CLI
  ├── aria2.session       # Active/waiting/paused queue state
  ├── ariazero_history.db # Legacy SQLite database (history, settings, caches)
  └── ariazero/
      ├── ariazero.db     # Go SQLite database (sessions, schema_migrations)
      └── auth.json       # Bcrypt hash of auto-generated admin password (0600)
  ```

---

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `PUID` / `PGID` | `1000` / `1000` | UID and GID used to run `ariazero-server`, `aria2c`, and legacy API |
| `UMASK` | `022` | File creation mask |
| `TZ` | `UTC` | Container timezone (e.g. `Asia/Ho_Chi_Minh`) |
| `ARIAZERO_PORT` | `8080` | HTTP listening port inside the container |
| `ARIAZERO_USERNAME` | `admin` | Login username |
| `ARIAZERO_PASSWORD` | Empty | If unset, generates a random 20-char password on first boot and prints it once in container logs |
| `ARIAZERO_AUTH_DISABLED` | `false` | Disables built-in login **only** when protected by an external auth proxy; logs a warning |
| `ARIAZERO_SESSION_TTL` | `720h` | Sliding session duration |
| `ARIAZERO_COOKIE_SECURE` | `auto` | `auto`, `true`, or `false` (`auto` sets `Secure` over TLS or trusted `X-Forwarded-Proto=https`) |
| `ARIAZERO_TRUSTED_PROXIES` | Empty | Comma-separated proxy CIDRs/IPs trusted for `X-Forwarded-For` and `X-Forwarded-Proto` |
| `ARIAZERO_ALLOWED_ORIGINS` | Empty | Additional comma-separated allowed CORS/CSWSH origins (`http(s)://host[:port]`) |
| `ARIAZERO_CONFIG_DIR` / `ARIAZERO_DOWNLOAD_DIR` | `/config` / `/downloads` | Override directories when running outside Docker |
| `ARIAZERO_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error` |
| `ARIA2_BT_PORT` | `6881` | BitTorrent listen & DHT port |
| `ARIA2_RPC_EXPOSE` | `false` | Set `true` only if external clients must access `:6800` directly; requires `ARIA2_RPC_SECRET` |
| `ARIA2_RPC_SECRET` | Empty | Required if `ARIA2_RPC_EXPOSE=true`; otherwise randomized per start in memory |
| `LEGACY_API_PORT` | `8081` | Internal localhost port for `disk_space_api.py` |
| `JACKETT_URL` | Empty | Base URL to external Jackett (e.g. `http://jackett:9117`) |
| `JACKETT_API_KEY` | Empty | Jackett API key (falls back to `/config/jackett/ServerConfig.json` if mounted) |
| `JACKETT_PUBLIC_URL` | Empty | Optional browser link to Jackett Dashboard shown in Search UI |
| `OMDB_API_KEY` | Empty | Optional OMDb API key for enriching trending Movies/TV metadata |

**Deprecated v0.x variables:**
* `BASIC_AUTH_USER` / `BASIC_AUTH_PASSWORD`: Mapped to `ARIAZERO_USERNAME` / `ARIAZERO_PASSWORD` with a startup warning (will be removed in v2).
* `SMB_USER` / `SMB_PASSWORD`: Ignored with a startup warning (Samba was removed in v1.0).

---

## Security Notes

* **Reverse Proxy & HTTPS:** AriaZero intentionally does not terminate TLS itself. If exposing AriaZero beyond your LAN, place it behind an HTTPS reverse proxy (Caddy, Nginx, Traefik, Cloudflare Tunnel), set `ARIAZERO_TRUSTED_PROXIES` to the proxy subnet/IP so login rate limiting sees real client IPs and `ARIAZERO_COOKIE_SECURE=auto` enables `Secure` cookies.
* **Credential Management:** Delete `/config/ariazero/auth.json` and restart the container to regenerate a new initial password (or set `ARIAZERO_PASSWORD`).
* **Direct RPC (`ARIA2_RPC_EXPOSE=true`):** Avoid enabling this unless required by browser extensions or mobile apps; if enabled, use a strong `ARIA2_RPC_SECRET`.
* **Jackett Isolation:** Jackett runs in its own container; configure an admin password in Jackett before exposing port `9117`.

---

## Upgrading from v0.x to v1.0

Review each change carefully before upgrading an existing v0.x container:

1. **Port mapping changed:** Change `-p 16980:80` to **`-p 16980:8080`**. Remove `-p 445:445` (Samba removed) and remove `-p 16800:6800` unless you explicitly enable `ARIA2_RPC_EXPOSE=true`. Keep `6881:6881` (`tcp` and `udp`).
2. **Samba removed:** Remove `SMB_USER` and `SMB_PASSWORD`. Share your downloads directory from the Docker host or NAS instead.
3. **Authentication env renamed:** Replace `BASIC_AUTH_USER` / `BASIC_AUTH_PASSWORD` with `ARIAZERO_USERNAME` / `ARIAZERO_PASSWORD` (old names still work in v1.x with a warning).
4. **RPC secret no longer required for WebUI:** `ARIA2_RPC_SECRET` is now only needed if `ARIA2_RPC_EXPOSE=true`. The WebUI authenticates via session cookie and Go injects an ephemeral internal secret automatically.
5. **Fix host ownership once (v0.x ran as root):** Run once on the host before starting v1.0:
   ```bash
   sudo chown -R 1000:1000 /path/to/config /path/to/downloads
   ```
   *(Adjust `1000:1000` if you choose different `PUID`/`PGID` values, e.g. to match Jellyfin.)*
6. **Jackett separated:** Move `/path/to/config/jackett` to the separate `jackett` service volume (`./jackett:/config`). If your existing `ServerConfig.json` has `"BasePathOverride": "/jackett"`, set `JACKETT_URL=http://jackett:9117/jackett` (or clear `BasePathOverride` and use `http://jackett:9117`). Set an admin password in Jackett.
7. **First login after upgrade:** On first startup (when `ARIAZERO_PASSWORD` is not set), inspect container logs (`docker logs ariazero`) to obtain the generated admin password. Existing `aria2.conf`, `aria2.session`, and `ariazero_history.db` are preserved.

---

## Development & Testing

Requirements: Go `>=1.24`, Node.js `LTS`, Python 3, Docker.

### Using `Makefile` (Linux / macOS)

* `make dev` — Run `ariazero-server` on `:8080` (run `cd webui && npm run dev` on `:5173` in a second terminal; Vite proxies `/api` and `/jsonrpc` without `changeOrigin`).
* `make build` — Build WebUI and compile static Go binary `./bin/ariazero-server`.
* `make test` — Run `go test -race ./...` and `python3 -m py_compile disk_space_api.py`.
* `make lint` — Run `go vet ./...`, `golangci-lint run ./...`, and `npm run lint`.
* `make docker` — Build Docker image `ariazero:dev`.
* `make smoke` — Run full end-to-end container smoke tests ([scripts/smoke_test.sh](./scripts/smoke_test.sh)).

### Without `make` (Windows / Manual Commands)

| Task | Command |
|---|---|
| Backend dev server | `cd server && go run ./cmd/ariazero-server serve` |
| Frontend dev server | `cd webui && npm run dev` |
| WebUI checks | `cd webui && npm ci && npm run lint && npm run typecheck && npm run build` |
| Go checks | `cd server && go vet ./... && golangci-lint run ./... && go test -race ./...` |
| Python syntax check | `python -m py_compile disk_space_api.py` |
| Docker build | `docker build --build-arg VERSION=dev -t ariazero:dev .` |
| End-to-end smoke test (Linux) | `IMAGE=ariazero:dev ./scripts/smoke_test.sh` |

---

## License & Third-Party Notices

* Source code is licensed under the [MIT License](./LICENSE).
* Third-party components and licenses (`aria2-zero`, Jackett, Debian runtime libraries, Go modules, npm packages) are documented in [THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md).
