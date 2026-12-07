# AriaZero v0.x — Báo cáo khảo sát hiện trạng (Phase 0)

> Tài liệu khảo sát read-only thực hiện trên branch `v1/phase-0-survey` (từ commit `9ce69be` trên `main`), phục vụ cho [PLAN-v1.md](./PLAN-v1.md).
> **Lưu ý bảo mật:** Mọi secret/mật khẩu phát hiện trong code hoặc lịch sử git đều đã được che (redact) trong tài liệu này.

---

## 1. Cách `aria2-zero` được đưa vào image

Theo [Dockerfile](../Dockerfile):

- **Phương thức:** Tải prebuilt binary dạng `.zip` từ GitHub Releases của `zeromake/aria2-zero` trong stage `aria2-builder` (`FROM debian:stable-slim AS aria2-builder`) bằng `curl -L`, giải nén bằng `unzip`, sau đó copy `bin/aria2c` vào `/usr/local/bin/aria2c` trong stage runtime (`FROM debian:stable-slim`). **Không** build từ source.
- **Version và URL theo kiến trúc (`TARGETARCH`):**

| Kiến trúc | Version hiện tại | URL tải về | Kiểm tra checksum |
|---|---|---|---|
| `amd64` / `x86_64` | `v2026.06.10-release.1` | `https://github.com/zeromake/aria2-zero/releases/download/v2026.06.10-release.1/aria2-linux-x86_64.zip` | Không |
| `arm64` / `aarch64` | `v2025.04.06-release.1` | `https://github.com/zeromake/aria2-zero/releases/download/v2025.04.06-release.1/aria2-linux-arm64-v8a.zip` | Không |

- **Kiểm tra static vs dynamic linking (phân tích ELF64 header của hai binary tải từ URL trên):**
  - **`amd64` (`v2026.06.10-release.1`, `bin/aria2c`, 9,060,720 bytes):**
    - Loại: **Dynamic (`ET_DYN`)** — **không phải static binary**.
    - `PT_INTERP`: `/lib64/ld-linux-x86-64.so.2`
    - `DT_NEEDED`: `libexpat.so.1`, `libz.so.1`, `libsqlite3.so.0`, `libstdc++.so.6`, `libm.so.6`, `libgcc_s.so.1`, `libc.so.6`
    - SHA256 đo được: zip `5f5e5a6c37f62f756f7064f281a93c62728556eb88705da27d3c340ee23877b4`, binary `2514e74df0ac2e0ad7749935432347d85f8a32428a542ba9fb042c1b238dbc9f`.
  - **`arm64` (`v2025.04.06-release.1`, `bin/aria2c`, 11,452,760 bytes):**
    - Loại: **Static (`ET_EXEC`)**.
    - `PT_INTERP`: không có; `DT_NEEDED`: rỗng.
    - SHA256 đo được: zip `a1839a678ceced073deaef8ced518cc671be4d073f29c014e768f0a8ab71aad1`, binary `6cdb4f2514ef9c2639db0668042b7bae7017c494aff3f7f9027170a30cc5469f`.
- **Hệ quả cho v1.0:** Vì binary `x86_64` là dynamic linking với glibc và các thư viện dùng chung (`libexpat1`, `libsqlite3-0`, `libstdc++6`, `zlib1g`), **không thể đổi base runtime sang Alpine (musl)** nếu giữ release asset hiện tại; phải giữ `debian:stable-slim` và đảm bảo các gói thư viện runtime cần thiết vẫn được cài khi gỡ `nginx-light`, `samba`, `python3-minimal`, `supervisor`.

---

## 2. Bảng mọi endpoint của `disk_space_api.py`

- **Server:** `ThreadingHTTPServer` bind tại `127.0.0.1:8080`.
- **Xác thực hiện tại:** `check_auth()` đọc `ARIA2_RPC_SECRET`. Nếu biến này được đặt, yêu cầu header `Authorization: Bearer <secret>` (trả HTTP `401` `{"error": "Unauthorized"}` nếu thiếu/sai). Nếu không đặt `ARIA2_RPC_SECRET`, mọi endpoint đều mở không cần auth.
- **CORS & giới hạn body:** Mọi response đều gắn `Access-Control-Allow-Origin: *` (`OPTIONS` trả `200`). Các route POST có body giới hạn `1,048,576` bytes (1 MiB, vượt quá trả `413`).

Hiện tại [disk_space_api.py](../disk_space_api.py) có tổng cộng **18 endpoints** (11 GET, 7 POST) — nhiều hơn đáng kể so với mô tả rút gọn trong `PLAN-v1.md`:

| Method | Path | Tham số (Query / JSON Body) | Status | JSON trả về / Ví dụ thực tế |
|---|---|---|---|---|
| `GET` | `/api/disk` | — | 200 / 500 | `{"total": 1000204886016, "used": 412345678912, "free": 587859207104}` |
| `GET` | `/api/history` | — | 200 / 500 | Mảng JSON các bản ghi từ `download_history` (dedup theo `name`, `totalLength` & `completedLength` kiểu string, gồm cả `files`/`bittorrent` đã parse và `files_json`/`bittorrent_json` raw): `[{"gid":"...","name":"Movie.mkv","totalLength":"123456","completedLength":"123456","status":"complete","errorCode":"","errorMessage":"","completedTime":1730000000,"files":[...],"bittorrent":null,"files_json":"[...]","bittorrent_json":"{}"}]` |
| `POST` | `/api/history/delete` | Body: `{"gid": "<gid>"}` | 200 / 400 / 500 | `{"success": true}` (400 nếu thiếu `gid`: `{"error": "Missing gid"}`) |
| `POST` | `/api/history/clear` | Body: optional (bị bỏ qua) | 200 / 500 | `{"success": true}` |
| `GET` | `/api/settings` | — | 200 / 500 | Map key-value từ bảng `system_settings`: `{"jellyfin_url":"http://...","jellyfin_api_key":"...","gdrive_access_token":"...","gdrive_refresh_token":"..."}` |
| `POST` | `/api/settings` | Body: `{ "<key>": "<value>", ... }` | 200 / 413 / 500 | `{"success": true}` |
| `POST` | `/api/delete-files` | Body: `{"files": ["/downloads/..."]}` | 200 / 413 / 500 | `{"deleted": ["/downloads/foo.mkv"], "errors": []}` (kiểm tra `os.path.realpath` phải nằm trong `/downloads/`, tự xóa thư mục cha nếu rỗng) |
| `POST` | `/api/file-hash` | Body: `{"path": "/downloads/..."}` | 200 / 400 / 403 / 404 / 413 / 500 | Khởi chạy thread tính SHA-256 (chunk 8MB): `{"status": "processing", "progress": 0}` |
| `GET` | `/api/file-hash/status` | Query: `?path=<encoded_path>` | 200 / 400 / 500 | `{"status": "not_started"}` hoặc `{"status": "processing", "progress": 42, "read_bytes": ..., "total_bytes": ...}` hoặc `{"status": "completed", "progress": 100, "hash": "<hex>", "completed_at": ...}` hoặc `{"status": "failed", "progress": 0, "error": "..."}` |
| `GET` | `/api/search` | Query: `?q=<query>&cat=<torznab_cat>` | 200 / 500 | `{"results": [{"title":"...","size":123,"seeders":50,"leechers":10,"magnetUri":"magnet:...","torrentUrl":"...","infoUrl":"...","tracker":"YTS","publishDate":"...","added":1730000000,"category":"2000"}]}` (nếu lỗi/thiếu `q` vẫn trả HTTP 200 kèm `"error": "..."` và `"results": []`) |
| `GET` | `/api/trending` | Query: `?cat=all\|movies\|tv\|games&force=true\|false`; Header: `X-OMDb-API-Key` (tùy chọn) | 200 / 500 | `{"results": [...]}` (tối đa 50 item: kết hợp `apibay.org` + Jackett, chấm `trendingScore`, lọc CJK/Cyrillic & dedup, enrich OMDb `genre`, `rtScore`, `plot`, `poster`) |
| `GET` | `/api/resolve-media-dir` | Query: `?title=...&category=...&base_dir=/downloads` | 200 / 500 | `{"dir": "/downloads/TV Shows/Show Name (2026)/Season 01", "mediaType": "tv"\|"movies"\|"games"}` |
| `GET` | `/api/resolve-torrent` | Query: `?url=<jackett_torrent_url>` | 200 / 500 | `{"magnetUri": "magnet:..."}` hoặc `{"base64": "<torrent_b64>"}` hoặc `{"error": "..."}` |
| `GET` | `/api/resolve-gdrive` | Query: `?url=<gdrive_url>&force=0\|1` | 200 / 500 | Một trong các dạng: `{"directUrl": "...", "filename": "...", "fileId": "...", "authHeader"?: "Authorization: Bearer ..."}`, `{"alreadyQueued": true, "filename": "...", "queueMessage": "..."}`, `{"alreadyCompleted": true, "filename": "...", "message": "..."}`, hoặc `{"error": "...", "autoQueued": true, "queueMessage": "..."}` |
| `GET` | `/api/gdrive-queue` | — | 200 / 500 | Mảng các row `status='pending'` trong `gdrive_retry_queue`: `[{"id":1,"url":"...","filename":"...","added_at":...,"last_tried":...,"attempts":1,"status":"pending","error":"..."}]` |
| `POST` | `/api/gdrive-queue/delete` | Body: `{"id": 1}` hoặc `{"url": "..."}` | 200 / 500 | `{"success": true}` |
| `POST` | `/api/gdrive-queue/retry` | Body: `{"id": 1}` hoặc `{"url": "..."}` | 200 / 400 / 500 | `{"success": true, "downloadStarted": true, "gid": "..."}` hoặc `{"success": false, "error": "..."}` |
| `GET` | `/api/jackett-status` | — | 200 / 500 | `{"running": true\|false, "message": "..."}` |

---

## 3. SQLite lịch sử & các bảng dữ liệu

- **Đường dẫn file hiện tại:** `/config/ariazero_history.db` (hardcode ở dòng 20 của `disk_space_api.py`, khác với `/config/ariazero/ariazero.db` trong `PLAN-v1.md` §5.3).
- **Schema đầy đủ** (không có bảng `schema_migrations`):

```sql
CREATE TABLE IF NOT EXISTS download_history (
    gid TEXT PRIMARY KEY,
    name TEXT,
    total_length INTEGER,
    completed_length INTEGER,
    status TEXT,
    error_code TEXT,
    error_message TEXT,
    completed_time INTEGER,
    files_json TEXT,
    bittorrent_json TEXT
);

CREATE TABLE IF NOT EXISTS movie_metadata_cache (
    search_key TEXT PRIMARY KEY,
    title TEXT,
    year TEXT,
    genre TEXT,
    rt_score TEXT,
    plot TEXT,
    poster TEXT,
    cached_at INTEGER
);

CREATE TABLE IF NOT EXISTS system_settings (
    key TEXT PRIMARY KEY,
    value TEXT
);

CREATE TABLE IF NOT EXISTS dismissed_history (
    gid TEXT PRIMARY KEY,
    name TEXT
);

CREATE TABLE IF NOT EXISTS gdrive_retry_queue (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    url TEXT UNIQUE,
    filename TEXT,
    added_at INTEGER,
    last_tried INTEGER,
    attempts INTEGER DEFAULT 0,
    status TEXT DEFAULT 'pending',
    error TEXT
);

CREATE TABLE IF NOT EXISTS auto_retry_tasks (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    gid TEXT UNIQUE,
    name TEXT,
    uri TEXT,
    dir TEXT,
    error_code TEXT,
    error_message TEXT,
    attempts INTEGER DEFAULT 0,
    max_attempts INTEGER DEFAULT 5,
    last_attempt INTEGER,
    next_retry INTEGER,
    status TEXT DEFAULT 'pending'
);

CREATE INDEX IF NOT EXISTS idx_art_status_next ON auto_retry_tasks(status, next_retry);
CREATE INDEX IF NOT EXISTS idx_dh_completed_time ON download_history(completed_time DESC);
CREATE INDEX IF NOT EXISTS idx_dh_name ON download_history(name);
```

- **Cơ chế ghi nhận & đồng bộ với `aria2`:**
  - **Không** dùng WebSocket notification; dùng thread `background_poller` **polling mỗi 2 giây** qua HTTP POST batch tới `http://127.0.0.1:6800/jsonrpc` (`aria2.tellStopped(0, 1000)`, `aria2.tellActive()`, `aria2.tellWaiting(0, 1000)`).
  - Bỏ qua task có tên bắt đầu bằng `[metadata]` hoặc `metadata`.
  - Nếu task ở `tellActive`/`tellWaiting` nhưng `total_length > 0 && completed_length >= total_length` (ví dụ torrent đã tải xong và đang **seeding**), vẫn upsert vào `download_history` với `status = 'complete'`.
  - Khi status chuyển sang `complete` lần đầu: gọi `trigger_jellyfin_refresh()` (nếu có `jellyfin_url` và `jellyfin_api_key` trong `system_settings`).
  - Dùng `_deleted_gids` (TTL 120s trong bộ nhớ) + bảng `dismissed_history` để tránh race condition khiến item vừa xóa bị poller ghi lại.
  - **Có gọi `removeDownloadResult` / `purgeDownloadResult`:**
    - Trong `delete_history_record(gid)`: gọi `aria2.forceRemove`, `aria2.removeDownloadResult`, `aria2.saveSession`.
    - Trong `clear_history()`: gọi `aria2.purgeDownloadResult`, `aria2.saveSession`.
    - Trong `upsert_history_records()`: tự động gọi `aria2.removeDownloadResult` trong 3 tình huống: (1) phát hiện file media giả dạng HTML `< 5MB` (lỗi quota GDrive 2KB); (2) lỗi Google Drive được chuyển vào `gdrive_retry_queue`; (3) lỗi thuộc `RETRYABLE_ERROR_CODES` (`2, 5, 6, 8, 19, 22, 29`) được chuyển sang `auto_retry_tasks`.
  - **Lúc khởi động (`init_db`):** chạy `cleanup_bogus_files_on_disk()`, `purge_phantom_completed_history()` (xóa record `complete` nếu file không còn trên `/downloads` hoặc `< 5MB`), `sync_existing_files_to_history()` (quét `/downloads` thêm các file media `>= 1MB` chưa bị dismiss vào `download_history`), `sync_gdrive_queue_status()`.
  - **Các poller nền khác trong `disk_space_api.py`:** `cleanup_orphaned_aria2_files` (mỗi 10s), `trending_poller` (1h), `tracker_updater_poller` (24h, gọi `aria2.changeGlobalOption` cập nhật `bt-tracker` từ GitHub/trackerslist), `gdrive_queue_poller` (30m hoặc woken qua event), `auto_retry_poller` (5s).

- **Đề xuất cho v1.0 (§5.3):** Chọn phương án **tự di chuyển một lần lúc khởi động** từ `/config/ariazero_history.db` sang `/config/ariazero/ariazero.db` (tạo `/config/ariazero/`, copy nguyên DB cũ sang đích khi đích chưa tồn tại, giữ file cũ đổi tên thành `.migrated` để dự phòng), sau đó chạy SQLite migrations bổ sung bảng `sessions` và `schema_migrations` trên các bảng sẵn có.

---

## 4. Mọi location của `nginx.conf` (và phần chèn từ `entrypoint.sh`)

Theo [nginx.conf](../nginx.conf) và [entrypoint.sh](../entrypoint.sh):

- **Server block:** `listen 80 default_server; listen [::]:80 default_server; server_tokens off; gzip on; root /var/www/html; index index.html;`.
- **Basic Auth động (`entrypoint.sh:105-110`):** Nếu đặt cả `BASIC_AUTH_USER` và `BASIC_AUTH_PASSWORD`, tạo `/etc/nginx/.htpasswd` bằng SHA1 không salt (`{SHA}...`) và chèn `auth_basic "AriaZero Restricted Area"; auth_basic_user_file /etc/nginx/.htpasswd;` ngay dưới `server_name _;`, áp dụng cho toàn bộ site (bao gồm cả `/jsonrpc` và `/jackett/`).
- **Security headers mức `server` (`nginx.conf:21-24`):**
  - `X-Frame-Options: SAMEORIGIN`
  - `X-Content-Type-Options: nosniff`
  - `Referrer-Policy: no-referrer-when-downgrade`
  - `Content-Security-Policy: default-src 'self' 'unsafe-inline' 'unsafe-eval' data: blob: https: ws: wss:;`
- **Rate limit zones:** `api_general` = `10r/s`, `api_search` = `2r/s`.

| Location | Mục đích & Upstream | Headers & Cấu hình đáng chú ý |
|---|---|---|
| `location /` | Static SPA fallback (`try_files $uri $uri/ /index.html;`) | Lặp lại các security header + `Cache-Control: no-store, no-cache, must-revalidate, proxy-revalidate, max-age=0` |
| `location /assets/` | Static assets của Vite | Security headers + `Cache-Control: public, max-age=31536000, immutable` |
| `location = /config.js` | File config sinh bởi `entrypoint.sh` | Security headers + `Cache-Control: no-store, no-cache, must-revalidate, proxy-revalidate, max-age=0` |
| `location /api/search` | Proxy `http://127.0.0.1:8080/api/search` | `limit_req zone=api_search burst=5;`, `proxy_redirect off`, `Host $host`, `X-Real-IP $remote_addr` |
| `location /api/` | Proxy `http://127.0.0.1:8080/api/` | `limit_req zone=api_general burst=20 nodelay;`, `proxy_redirect off`, `Host $host`, `X-Real-IP $remote_addr` |
| `location /jsonrpc` | Proxy HTTP & WebSocket tới `http://127.0.0.1:6800/jsonrpc` | `Host $host`, `X-Real-IP $remote_addr`, `X-Forwarded-For $proxy_add_x_forwarded_for`, `X-Forwarded-Proto $scheme`, `proxy_http_version 1.1`, `Upgrade $http_upgrade`, `Connection "upgrade"`, `proxy_read_timeout 86400s`, `proxy_send_timeout 86400s` (không cấu hình `client_max_body_size`, dùng mặc định nginx `1m`) |
| `location /jackett/` | Proxy Jackett Dashboard & API tới `http://127.0.0.1:9117` | `Host $host`, `X-Real-IP $remote_addr`, `X-Forwarded-For $proxy_add_x_forwarded_for`, `X-Forwarded-Proto $scheme`, `X-Forwarded-Host $host`, `proxy_buffering off` |

---

## 5. Cách WebUI và backend dùng Jackett

- **Cơ chế gọi:** WebUI **không** gọi trực tiếp Jackett API và **không** biết Jackett API key. Toàn bộ tìm kiếm đi qua API Python ở `127.0.0.1:8080` (proxy qua nginx `/api/*`):
  1. [SearchTorrentsPage.tsx](../webui/src/components/SearchTorrentsPage.tsx#L71-L156) gọi `GET /api/jackett-status`, `GET /api/trending?cat=...`, `GET /api/search?q=...&cat=...`, và `GET /api/resolve-torrent?url=...`.
  2. Backend Python (`disk_space_api.py:1046-1067`) tự đọc `APIKey` từ `/config/jackett/ServerConfig.json` rồi gọi `GET http://127.0.0.1:9117/jackett/api/v2.0/indexers/all/results/torznab/api?apikey=...&q=...&t=search[&cat=...]` (timeout 12s), parse **Torznab XML** thành JSON.
  3. Khi kết quả chỉ có URL tải `.torrent` của Jackett (`torrentUrl`) mà chưa có `magnetUri`, WebUI gọi `GET /api/resolve-torrent?url=...`; backend fetch URL đó, bắt redirect `magnet:` hoặc trả `base64` để WebUI gọi `aria2.addTorrent`.
- **Link `/jackett/` trong WebUI:** `SearchTorrentsPage.tsx` có 2 thẻ `<a href="/jackett/" target="_blank">` ở dòng 286 (`Jackett Dashboard`) và dòng 307 (`Configure Jackett Service`) để người dùng mở UI cấu hình của Jackett.
- **Khởi tạo Jackett trong `entrypoint.sh`:** Ghi `/config/jackett/ServerConfig.json` với `BasePathOverride: "/jackett"`, `AllowExternal: true`, `UpdateDisabled: true`, và chạy nền `/usr/local/bin/setup_jackett_indexers.py` tự xóa `1337x.json` và tự thêm 4 indexer `thepiratebay`, `yts`, `eztv`, `limetorrents`.

---

## 6. Phụ thuộc SMB, `config.js` và tổng quan kỹ thuật WebUI

### 6.1 Các chỗ WebUI phụ thuộc vào SMB
- [webui/src/App.tsx](../webui/src/App.tsx#L1233-L1253): Khối `Samba Share` ở cuối sidebar hiển thị `\\${window.location.hostname}\downloads`, `window.AriaZeroServerConfig?.smbUser`, `window.AriaZeroServerConfig?.smbPassword` cùng state `showSambaPass` (dòng 623) và nút toggle hiện/ẩn mật khẩu.
- [webui/src/useAria2.ts](../webui/src/useAria2.ts#L92-L97): Khai báo TypeScript interface `Window.AriaZeroServerConfig` gồm `smbUser?: string` và `smbPassword?: string`.

### 6.2 Các chỗ WebUI phụ thuộc vào `config.js` / `window.AriaZeroServerConfig`
- [webui/index.html](../webui/index.html#L7): `<script src="/config.js?v=1"></script>`.
- [webui/src/useAria2.ts](../webui/src/useAria2.ts#L102-L104): `getRpcSecret()` đọc `window.AriaZeroServerConfig?.rpcSecret || localStorage.getItem('ariazero_rpc_secret') || ''`, dùng để chèn `token:${secret}` vào mọi payload WebSocket JSON-RPC (`sendRpc`, `sendBatchRpc`) và gửi `Authorization: Bearer ${secret}` khi gọi `/api/history*`.
- Gửi `Authorization: Bearer ${window.AriaZeroServerConfig?.rpcSecret}` ở 5 file khác:
  - `webui/src/App.tsx` (dòng 123, 194, 660, 732, 805) cho `/api/resolve-media-dir`, `/api/resolve-gdrive`, `/api/disk`, `/api/delete-files`
  - `webui/src/components/DownloadsPage.tsx` (dòng 70, 93, 116) cho `/api/gdrive-queue*`
  - `webui/src/components/SearchTorrentsPage.tsx` (dòng 56) cho `/api/jackett-status`, `/api/trending`, `/api/search`, `/api/resolve-media-dir`, `/api/resolve-torrent`
  - `webui/src/components/TaskDetailsDrawer.tsx` (dòng 269) cho `/api/file-hash*`
  - `webui/src/SettingsPanel.tsx` (dòng 1126, 1147) cho `/api/settings`
- Lưu ý: Trong `SettingsPanel.tsx` hiện tại **không** còn ô nhập RPC Secret (chỉ hiển thị Connection Info gồm Host, Port, Protocol, `/jsonrpc`); chỉ còn `localStorage.getItem('ariazero_rpc_secret')` fallback trong `useAria2.ts`.

### 6.3 Chi tiết build, dev proxy & các điểm nhạy cảm với CSP
- **Package manager & toolchain:** `npm` (có `webui/package-lock.json`). React `19.2.6`, Vite `8.0.12`, TypeScript `~6.0.2`, Tailwind CSS `4.3.0` (`@tailwindcss/vite`), ESLint `10.3.0`.
- **Scripts hiện có trong `webui/package.json`:** `dev`, `build` (`tsc -b && vite build`), `lint` (`eslint .`), `preview`. Hiện **chưa** có script `typecheck` hay `ci` riêng.
- **Dev proxy (`webui/vite.config.ts`):** Chưa cấu hình `server.proxy`. Thay vào đó, `useApiUrl.ts:4-6` và `useAria2.ts:331` đang kiểm tra `location.port === '5173'` để hardcode gọi sang port `:16980`.
- **Tài nguyên ngoài có nguy cơ bị chặn bởi CSP ở `PLAN-v1.md` §8.7** (`default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; ...`):
  1. `webui/src/index.css:1`: `@import url('https://fonts.googleapis.com/css2?family=Outfit:wght@300;400;500;600;700&display=swap');` — stylesheet từ `fonts.googleapis.com` và font từ `fonts.gstatic.com` sẽ bị chặn bởi `style-src` và `font-src` (rơi vào `default-src 'self'`).
  2. `webui/src/components/SearchTorrentsPage.tsx:587`: `<img src={item.poster} ... />` — ảnh poster từ OMDb (`https://m.media-amazon.com/...`) sẽ bị chặn bởi `img-src 'self' data: blob:`.
  3. `webui/src/useAria2.ts:333`: WebSocket tới `ws://` / `wss://` cùng host — cần kiểm tra thực tế với `connect-src 'self'` (nếu trình duyệt/webview chặn scheme `ws:`/`wss:` với `'self'` thì có thể cần bổ sung rõ scheme hoặc kiểm chứng trong smoke/browser test).

---

## 7. Kết quả quét secret (toàn bộ lịch sử git + đọc thủ công)

- **Phương pháp kiểm tra:**
  - `gitleaks` chưa được cài đặt trong môi trường hiện tại (`NOT FOUND` trong PATH).
  - Đã chạy script quét toàn bộ lịch sử git (`75` commits, `540` objects, `239` blobs duy nhất trên mọi ref) kết hợp đọc trực tiếp từng file `deploy_local.py`, `inspect_and_deploy.py`, `Dockerfile`, `disk_space_api.py`, `entrypoint.sh`, `.github/workflows/docker.yml` và các file `webui/src/*`.
  - Nên chạy bổ sung `gitleaks detect` trên Linux CI hoặc sau khi cài `gitleaks` để đối chiếu.

| Loại phát hiện | Vị trí hiện tại & lịch sử git | Giá trị (đã redact) | Mức độ / Khuyến nghị |
|---|---|---|---|
| SSH Password & RPC Secret fallback | [deploy_local.py](../deploy_local.py#L9-L12), [inspect_and_deploy.py](../inspect_and_deploy.py#L5-L8) (và cả lịch sử git các commit trước, gồm dạng hardcode trực tiếp lẫn comment ở dòng 45) | IP `192.168.50.222` (lịch sử cũ có `192.168.50.226`), user `il***88`, `password = "ar***on"`, `rpc_secret = "ar***on"` | **Cao.** Đã lộ trong lịch sử git công khai. Chủ repo cần đổi mật khẩu SSH trên host `192.168.50.222`/`.226` và đổi `ARIA2_RPC_SECRET`. |
| API Key OMDb hardcode | [Dockerfile](../Dockerfile#L96), [disk_space_api.py](../disk_space_api.py#L21), [SettingsPanel.tsx](../webui/src/SettingsPanel.tsx#L1095) | `OMDB_API_KEY="2b***76"` (8 ký tự) | **Trung bình.** Key mặc định nằm sẵn trong repo & Docker image; nên xoay vòng key nếu là key cá nhân trả phí/giới hạn quota và bỏ khỏi `Dockerfile`/source. |
| IP LAN nội bộ hardcode | [SettingsPanel.tsx](../webui/src/SettingsPanel.tsx#L1201-L1206) (lịch sử cũ cũng có ở `useAria2.ts`, `useApiUrl.ts`, `App.tsx`, `TaskDetailsDrawer.tsx`) | `192.168.50.226` (placeholder Jellyfin `http://192.168.50.226:8096`) | **Thấp.** Nên thay placeholder thành `http://jellyfin:8096` hoặc `http://localhost:8096`. |
| Google OAuth Client ID | [disk_space_api.py](../disk_space_api.py#L1600) | `40***7n.apps.googleusercontent.com` | **Thông tin.** Đây là Client ID công khai mặc định của Google OAuth2 Playground, không kèm `client_secret`. |
| SMB Password mặc định | [entrypoint.sh](../entrypoint.sh#L98-L146), [README.md](../README.md#L34-L91) | `ad***in` / `12***56` | Mật khẩu mặc định v0.x; sẽ bị xóa cùng Samba ở Phase 1. |
| Chuỗi test cũ trong lịch sử | `apply_settings.js` (commit cũ `41ee46d`, file đã xóa) | `secret: 'se***et'` | Giá trị test placeholder cũ, không phải secret thật. |

Không phát hiện file `.env`, `.db`, `.key`, `.pem`, `auth.json`, Docker Hub token, hay GitHub token nào trong lịch sử git.

---

## 8. Sai lệch so với `PLAN-v1.md` & Đề xuất điều chỉnh

1. **`disk_space_api.py` có nhiều tính năng hơn hẳn dự kiến của Plan:**
   - *Thực tế:* Ngoài `/api/disk` và `/api/history`, backend Python còn cung cấp `/api/trending` (Top 30 Movies/TV/Games + OMDb), `/api/resolve-media-dir` (tổ chức thư mục Jellyfin `TV Shows/<Show>/Season XX`), `/api/resolve-torrent`, `/api/resolve-gdrive` & `/api/gdrive-queue*`, `/api/settings`, `/api/delete-files`, `/api/file-hash*`, `/api/jackett-status`, và các poller nền (`tracker_updater_poller`, `auto_retry_poller`, `cleanup_orphaned_aria2_files`, `trigger_jellyfin_refresh`).
   - *Đề xuất:* Xác nhận với chủ repo trước Phase 2 xem v1.0 sẽ **port đầy đủ** các endpoint & background job đang hoạt động này sang Go (để không làm mất tính năng đang có trên `main`), hay chỉ giữ một phần và hoãn phần còn lại sang v1.1.
2. **Đường dẫn & cấu trúc SQLite:**
   - *Thực tế:* `/config/ariazero_history.db` với 6 bảng (`download_history`, `movie_metadata_cache`, `system_settings`, `dismissed_history`, `gdrive_retry_queue`, `auto_retry_tasks`).
   - *Đề xuất:* Tự động migrate một lần lúc khởi động từ `/config/ariazero_history.db` sang `/config/ariazero/ariazero.db`, giữ toàn bộ 6 bảng cũ + thêm `sessions` và `schema_migrations`.
3. **Jackett API & link `/jackett/` trên UI:**
   - *Thực tế:* Backend gọi Torznab XML (`/jackett/api/v2.0/indexers/all/results/torznab/api`) và trả `{results: [{..., magnetUri, torrentUrl?, infoUrl, tracker, added, category}]}`; UI còn link `/jackett/` để mở dashboard. Ngoài ra image `lscr.io/linuxserver/jackett` mặc định không bật `BasePathOverride=/jackett`.
   - *Đề xuất:* Trong Go `/api/search`, nhận `JACKETT_URL` linh hoạt (không cứng `/jackett`), tiếp tục giữ JSON shape tương thích với `SearchTorrentsPage.tsx` (hoặc cập nhật đồng bộ cả Go và TS), giữ `/api/resolve-torrent` để UI không phải chạm trực tiếp tới host nội bộ `jackett`, và bỏ link `/jackett/` trên UI khi tách container (thay bằng ghi chú port 9117 nếu cần).
4. **Hành vi `aria2` seeding & polling lịch sử:**
   - *Thực tế:* `background_poller` poll 2s và đánh dấu `complete` ngay cả khi torrent vẫn đang seeding trong `tellActive`.
   - *Đề xuất:* Khi chuyển sang WebSocket listener ở Phase 2 (§8.5), đảm bảo bắt cả `aria2.onBtDownloadComplete` để ghi nhận torrent hoàn thành ngay khi xong download (trước khi chuyển sang trạng thái seeding), và giữ đối soát định kỳ qua `tellStopped` + `tellActive` (nếu torrent seeding hoàn tất trước khi server restart).
5. **`aria2-zero` binary dynamic trên `amd64`:**
   - *Thực tế:* `amd64` (`v2026.06.10-release.1`) là dynamic binary phụ thuộc glibc + `libexpat1`, `libsqlite3-0`, `libstdc++6`, `zlib1g`, còn `arm64` (`v2025.04.06-release.1`) là static binary.
   - *Đề xuất:* Giữ `debian:stable-slim` ở Phase 3 (không dùng Alpine), cài rõ runtime libs tối thiểu nếu cần, và thêm kiểm tra SHA256 cho cả hai kiến trúc trong `Dockerfile`.
6. **Port BitTorrent mặc định:**
   - *Thực tế:* `Dockerfile` và `README.md` đang dùng `6881` (`6881/tcp`, `6881/udp`), trong khi `PLAN-v1.md` §5.2 dùng `ARIA2_BT_PORT=6888`.
   - *Đề xuất:* Dùng `6888` theo `PLAN-v1.md` và ghi chú đổi port này trong mục nâng cấp §14 ở README (cũng nhắc cả `deploy_local.py` / `docker-compose.yml`).
7. **CSP ở §8.7 với Google Fonts & OMDb Posters:**
   - *Thực tế:* `webui/src/index.css` dùng `fonts.googleapis.com` và `SearchTorrentsPage.tsx` hiển thị `<img>` poster ngoài.
   - *Đề xuất:* Nên đóng gói font `Outfit` cục bộ trong `webui/` (tránh phụ thuộc Google Fonts và giữ `style-src 'self' 'unsafe-inline'`) và điều chỉnh `img-src` (ví dụ `img-src 'self' data: blob: https:`) hoặc proxy poster nếu giữ tính năng Trending + OMDb.
8. **CI workflow & npm scripts:**
   - *Thực tế:* Hiện chỉ có [.github/workflows/docker.yml](../.github/workflows/docker.yml) build & push image lên Docker Hub (gắn `latest` cho cả `main`), không có test/lint; `webui/package.json` chưa có script `typecheck`.
   - *Đề xuất:* Bổ sung `"typecheck": "tsc --noEmit"` vào `webui/package.json` ở Phase 4, và thay `docker.yml` bằng `ci.yml` + `release.yml` ở Phase 5.
9. **Hiện trạng công cụ trên máy dev (Windows):**
   - **Đã có:** `git`, `gh`, `node`, `npm`, `pnpm`, `python`.
   - **Chưa có trong PATH:** `go`, `docker`, `gitleaks`. Trước khi bước sang Phase 1–3, cần cài `go` (≥1.24) và `docker` (hoặc dùng máy Linux / CI để chạy `docker build` và `smoke_test.sh`).

---

## 9. Quyết định đã chốt sau Phase 0 (Bổ sung #1 & #2)

Các điểm mở ở mục 8 và §13 đã được chủ repo chốt trong [PLAN-v1.md](./PLAN-v1.md) (Bổ sung #1 và #2):

- **Phạm vi v1.0 (Strangler):** Go làm gateway chính (HTTP/WS `/jsonrpc`, auth, security headers, supervisor); `disk_space_api.py` tiếp tục chạy nội bộ ở `127.0.0.1:8081` phía sau Go để giữ nguyên 18 endpoints & pollers hiện có, và sẽ port dần sang Go từ v1.1 đến v1.4.
- **Database:** v1.0 giữ nguyên `/config/ariazero_history.db` (chỉ Python ghi); Go dùng DB riêng `/config/ariazero/ariazero.db` (`sessions`, `schema_migrations`). Gộp ở v1.4.
- **Port BitTorrent:** Giữ `6881` (`tcp+udp`), `ARIA2_BT_PORT=6881`.
- **Base image:** `debian:trixie-slim` cho mọi stage Debian (không dùng Alpine).
- **Jackett:** Tách container riêng (profile `search`), bỏ script tự thêm indexer.
- **Môi trường dev/test:** Thực hiện build Docker, Go test/lint, WebUI build và smoke test trực tiếp trên `sv222` (SSH alias `ai-docker`); không cần cài Go/Docker trên Windows.

---

## 10. Môi trường dev/test trên sv222 (Bước 0)

Khảo sát read-only trên host `192.168.50.222` (SSH alias `ai-docker`):

- **Kiến trúc (`uname -m`):** `x86_64`
- **Docker / Compose:** Docker `29.1.3` (Server & Client), `DockerRootDir=/var/lib/docker`, Docker Compose `v2.40.3+ds1-0ubuntu1~24.04.1`
- **User SSH (`id`):** `uid=1000(illusion88) gid=1000(illusion88)`, thuộc nhóm `docker` (`113`)
- **Dung lượng đĩa (`df -h`):**
  - `/` (`/dev/sda1`): `58G` total, `46G` used, **`12G` avail** (`81%`) — đạt ngưỡng `>= 10 GB`, cần theo dõi kỹ trước mỗi lần build.
  - `/data` (`/dev/sdb`): `59G` total, `14G` used, `43G` avail (`25%`).
  - `//192.168.50.123/downloads` mounted tại `/home/illusion88/aria2/downloads` (`295G` total, `20G` avail).
- **Port đang bị chiếm (tổng quan các container đang chạy):**
  - `ariazero`: `445/tcp`, `6881/tcp+udp`, `16980->80/tcp`, `16800->6800/tcp`
  - `jellyfin`: `8096/tcp`, `8920/tcp`
  - Các dịch vụ khác trên host: `1455`, `1883`, `2283`, `3000`, `8082`, `8083`, `8085`, `8091`, `8226`, `8317`, `8765`, `8789`, `9001`, `11451`, `20128`, `51121`, `54545` (dải dev `26980–26999` hoàn toàn trống).
- **Container AriaZero production (`ariazero`):**
  - Image: `illusion1208/ariazero:latest` (`sha256:e80d0ead8bf77f376054573b12eaf4f592fe3e9b867862396cc781634517fc88`)
  - User: `<default/root>`
  - Mounts:
    - `/home/illusion88/aria2/config` → `/config` (`rw=true`, owner `1000:1000`)
    - `/home/illusion88/aria2/downloads` → `/downloads` (`rw=true`, CIFS share `//192.168.50.123/downloads`, owner `1000:1000`)
  - Port bindings: `80/tcp -> 16980`, `6800/tcp -> 16800`, `445/tcp -> 445`, `6881/tcp -> 6881`, `6881/udp -> 6881`
  - Tên các biến env (đã ẩn toàn bộ giá trị): `PATH`, `OMDB_API_KEY`, `ARIA2_RPC_SECRET`
- **Container Jellyfin (`jellyfin`):**
  - Image: `jellyfin/jellyfin:latest`
  - User: **`1000:101`** (`TZ=Asia/Ho_Chi_Minh`)
  - Mounts: `/home/illusion88/aria2/downloads` → `/media/ariazero-downloads` (`rw=true`), `/home/illusion88/docker-apps/qbittorrent/downloads` → `/media/downloads` (`rw=true`), `/home/illusion88/docker-apps/jellyfin/{cache,config}`
  - Ghi chú cho Phase 6: UID của Jellyfin là `1000` trùng với owner hiện tại (`1000:1000`) của `/home/illusion88/aria2/downloads` (CIFS mount) và `/home/illusion88/aria2/config`. Khi deploy v1 production, dùng `PUID=1000`, `PGID=1000` (hoặc đồng bộ group/UMASK phù hợp với CIFS mount).
