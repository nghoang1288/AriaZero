# AriaZero — aria2-zero + AriaZero WebUI in Docker

## Repository Overview

AriaZero v1.0 combines **aria2-zero**, the custom **AriaZero WebUI** (Nordic Frost aesthetic), and the **`ariazero-server`** Go gateway into a single container running as a non-root user (`PUID`/`PGID`).

* **Single Go Gateway (`ariazero-server`)**: Serves the embedded WebUI, handles cookie/session authentication, proxies HTTP & WebSocket JSON-RPC (`/jsonrpc`) with server-side secret injection, and supervises `aria2c` and the internal legacy API (`disk_space_api.py` on `127.0.0.1:8081`).
* **Multi-Arch Support**: `linux/amd64` and `linux/arm64`.
  * **aria2-zero version note:** `linux/amd64` bundles `v2026.06.10-release.1`, while `linux/arm64` pins `v2025.04.06-release.1` because upstream `v2026.06.10-release.1` does not ship a `linux/arm64` binary asset.
* **No Bundled Samba or Jackett**:
  * Samba (SMB) was removed in v1.0. Configure SMB/NFS on your Docker host or NAS if you want LAN file sharing.
  * Jackett was separated into an optional container in `docker-compose.yml` (`profiles: ["search"]`).

> **Note for GitHub repository owner:** Please also update the GitHub repository "About" description manually (it still mentions "AriaNg").

---

## Ports

* `8080`: AriaZero WebUI, `/api/*`, and reverse-proxied JSON-RPC (`/jsonrpc`)
* `6881` (`tcp` & `udp`): BitTorrent peer & DHT port

> `aria2c` RPC (`6800`) and the internal legacy API (`8081`) listen strictly on `127.0.0.1` by default and are never exposed unless `ARIA2_RPC_EXPOSE=true` is explicitly configured with `ARIA2_RPC_SECRET`.

---

## Volumes

* `/config`: Contains `aria2.conf`, `aria2.session`, `ariazero_history.db`, and `/config/ariazero/ariazero.db` + `auth.json`
* `/downloads`: Directory where downloaded files are stored

---

## Running with Docker Compose

```bash
docker compose up -d
# With optional Jackett container:
docker compose --profile search up -d
```

If you enable Jackett, open `http://<host>:9117`, set an admin password, and pass `JACKETT_URL=http://jackett:9117` and `JACKETT_API_KEY=<key>` to the `ariazero` service.

---

## Common Environment Variables

| Variable | Description | Default |
| --- | --- | --- |
| `PUID` / `PGID` | User/Group ID inside the container | `1000` / `1000` |
| `UMASK` | File creation mask | `022` |
| `TZ` | Container timezone | `UTC` (`Asia/Ho_Chi_Minh` in compose) |
| `ARIAZERO_PORT` | HTTP listening port | `8080` |
| `ARIAZERO_USERNAME` | Login username | `admin` |
| `ARIAZERO_PASSWORD` | Login password (auto-generated on first boot if unset; inspect with `docker logs`) | Auto-generated |
| `JACKETT_URL` | Optional Jackett base URL | None |
| `JACKETT_API_KEY` | Optional Jackett API key | None |
| `JACKETT_PUBLIC_URL` | Optional browser-accessible Jackett URL | None |
| `OMDB_API_KEY` | Optional OMDb API key for enriching trending metadata | None |

---

## Development & Build Commands

The [Makefile](./Makefile) defines standard targets (`dev`, `build`, `test`, `lint`, `docker`, `smoke`). On Windows (or systems without `make`), run the equivalent commands directly:

| `Makefile` Target | Equivalent Command |
| --- | --- |
| `make dev` | `cd server && go run ./cmd/ariazero-server serve` (plus `cd webui && npm run dev` in a second shell) |
| `make build` | `cd webui && npm ci && npm run build`, copy `webui/dist/` to `server/internal/web/dist/`, then `cd server && CGO_ENABLED=0 go build -trimpath -o ../bin/ariazero-server ./cmd/ariazero-server` |
| `make test` | `cd server && go test -race ./...` and `python -m py_compile disk_space_api.py` |
| `make lint` | `cd server && go vet ./... && golangci-lint run ./...` and `cd webui && npm run lint` |
| `make docker` | `docker build --build-arg VERSION=dev -t ariazero:dev .` |
| `make smoke` | `IMAGE=ariazero:dev ./scripts/smoke_test.sh` *(added in Phase 5)* |

---

## Connecting to the Service

Open your web browser and navigate to:
`http://<Docker-Host-IP>:16980`
