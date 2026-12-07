# AriaZero — aria2-zero + AriaZero WebUI in Docker

## Repository Overview

AriaZero is a multi-architecture (`amd64` / `arm64`) Docker container combining **aria2-zero** and the custom **AriaZero WebUI** behind Nginx.

* **Custom WebUI**: React + TypeScript frontend (Nordic Frost aesthetic) with real-time speed graphs, task details drawer, bandwidth scheduler, and torrent search.
* **Multi-Arch Support**: Supports `linux/amd64` and `linux/arm64`.
* **Port Consolidation**: Nginx serves the WebUI and reverse-proxies JSON-RPC (`/jsonrpc`) and API endpoints (`/api/`) over a single HTTP port (`80`).

> **Note for GitHub repository owner:** Please also update the GitHub repository "About" description manually (it still mentions "AriaNg").
> **Note:** Samba (SMB) support was removed in v1.0 Phase 1. To share `/downloads` on your LAN, configure an SMB/NFS share directly on the Docker host or NAS.

## Ports
* `80`: Web UI (AriaZero) and reverse-proxied JSON-RPC (`/jsonrpc`)
* `6800`: Direct Aria2 RPC port (optional)
* `6881` (`tcp` & `udp`): BitTorrent peer & DHT port

## Volumes
* `/config`: Location of `aria2.conf`, `aria2.session`, `ariazero_history.db`, and Jackett config
* `/downloads`: Directory where downloaded files are stored

---

## Running the Container

```bash
docker run -d \
  --name ariazero \
  -p 16980:80 \
  -p 16800:6800 \
  -p 6881:6881 \
  -p 6881:6881/udp \
  -v /path/to/downloads:/downloads \
  -v /path/to/config:/config \
  -e ARIA2_RPC_SECRET=mysecurepassword \
  --restart unless-stopped \
  illusion1208/ariazero:latest
```

---

## Configuration Variables

| Variable | Description | Default |
| --- | --- | --- |
| `ARIA2_RPC_SECRET` | Secret token (password) for Aria2 JSON-RPC authentication | None |
| `BASIC_AUTH_USER` | Optional Nginx HTTP Basic Auth username | None |
| `BASIC_AUTH_PASSWORD` | Optional Nginx HTTP Basic Auth password | None |
| `OMDB_API_KEY` | Optional OMDb API key for enriching trending Movies/TV metadata | None |

---

## Connecting to the Service

Open your web browser and navigate to:
`http://<Docker-Host-IP>:16980`
