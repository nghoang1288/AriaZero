# AriaZero v1.0 — Kế hoạch triển khai

> Đã áp dụng Bổ sung #1 và Bổ sung #2 (môi trường dev/test trên sv222 thay cho mục I của Bổ sung #1).
> Tài liệu cho agent triển khai. Lưu file này vào repo tại `docs/PLAN-v1.md`.
> Đọc hết trước khi làm. Làm tuần tự từng Phase; hết mỗi Phase thì dừng lại cho chủ repo review.

---

## 1. Bối cảnh (hiện trạng v0.x)

Theo `entrypoint.sh` và README hiện tại:

- Một image Debian, dùng `supervisord` để chạy cùng lúc: aria2c (aria2-zero), nginx (serve WebUI React/TS, proxy `/jsonrpc` và `/jackett`), Samba, Jackett, và một service Python (`disk_space_api.py`, có SQLite lưu lịch sử tải).
- `entrypoint.sh` sinh ra `/var/www/html/config.js` chứa `rpcSecret`, `smbUser`, `smbPassword` dạng plaintext. **Ai tải được trang web là đọc được hết.**
- `aria2.conf` mặc định bật `rpc-listen-all=true` và `rpc-allow-origin-all=true`. Không đặt `ARIA2_RPC_SECRET` thì RPC không có secret.
- Basic Auth là tùy chọn, làm qua nginx (`BASIC_AUTH_USER/PASSWORD`), hash bằng SHA1 không salt.
- Jackett được cấu hình sẵn (`BasePathOverride=/jackett`, `AllowExternal=true`), kèm một script tự thêm indexer công khai.
- Mỗi lần khởi động: chạy `chmod -R 755 /downloads` và dùng `sed` ép một loạt option aria2 (force-save, check-integrity, auto-file-renaming, max-tries, retry-wait).
- Tất cả tiến trình chạy bằng root.

## 2. Mục tiêu v1.0

1. Bỏ hoàn toàn Samba.
2. Thay nginx + supervisord + Python bằng **một binary Go `ariazero-server`**. Binary này lo các việc:
   - serve WebUI,
   - đăng nhập,
   - proxy JSON-RPC (cả HTTP lẫn WebSocket), tự chèn secret ở phía server,
   - các API phụ (dung lượng đĩa, lịch sử, tìm kiếm),
   - giám sát tiến trình aria2c.
3. Trình duyệt **không bao giờ** nhận được RPC secret hay bất kỳ mật khẩu nào. Xóa `config.js`.
4. aria2c chỉ nghe trên `127.0.0.1`. Ngoại lệ duy nhất là khi bật chế độ RPC trực tiếp, và khi đó bắt buộc phải có secret.
5. Container chạy bằng user thường, theo `PUID`/`PGID`/`UMASK`.
6. Tách Jackett thành container tùy chọn (xem §13).
7. Image có version; CI tự build và test; có tài liệu hướng dẫn nâng cấp.

## 3. Ngoài phạm vi

- Không sửa hay viết lại aria2-zero, và không link code aria2 vào Go. Giữ ranh giới qua RPC vì aria2 dùng license GPL.
- Không đổi định dạng `aria2.session`.
- Không tích hợp HTTPS; ai cần thì dùng reverse proxy bên ngoài.
- Không làm multi-user, không làm file manager (để sang v1.1).
- Không redesign UI, ngoài những phần bắt buộc: trang login, bỏ phần SMB, đổi endpoint.

## 4. Quy tắc làm việc cho agent

- Mỗi Phase làm trên một branch riêng `v1/phase-N-<tên>`, dùng Conventional Commits. Build và test phải pass rồi mới báo xong.
- **Dừng lại và hỏi chủ repo** khi gặp một trong các trường hợp sau:
  - thấy secret, IP hoặc mật khẩu nằm trong code hay lịch sử git;
  - hành vi thực tế khác với những gì plan này giả định (ghi vào `docs/CURRENT_STATE.md` kèm đề xuất);
  - cần một quyết định nằm trong §13;
  - trước khi push image, tạo release, xóa branch hoặc rewrite lịch sử git.
- **Không được:** push lên Docker Hub; rewrite lịch sử git; thêm framework nặng (Gin, Echo, ORM…). Ưu tiên dùng stdlib.
- Go:
  - dùng `gofmt` và `golangci-lint`;
  - log bằng `log/slog`;
  - wrap error có ngữ cảnh;
  - không dùng global state, trừ config.
- TypeScript: theo convention đang có trong `webui/`.
- Chỗ nào plan yêu cầu "giữ tương thích" mà làm không được thì phải ghi rõ lý do trong PR.

## 5. Kiến trúc đích

```
container ariazero
├── tini (PID 1)
└── entrypoint.sh (root) → tạo user theo PUID/PGID → gosu → ariazero-server
    ├── :8080  /            WebUI (go:embed)
    │          /api/*       auth, config, disk, history, search
    │          /jsonrpc     proxy HTTP + WebSocket → 127.0.0.1:6800 (server tự chèn token)
    └── child process: aria2c (aria2-zero, version pin)
                        RPC 127.0.0.1:6800, BT 6888/tcp+udp

jackett (container riêng, tùy chọn) ← ariazero-server gọi API qua JACKETT_URL
```

### 5.1 Cấu trúc repo

```
server/
  go.mod                      # module github.com/nghoang1288/AriaZero/server
  cmd/ariazero-server/main.go # subcommand: serve (mặc định), healthcheck
  internal/config/            # đọc env, validate, giá trị mặc định
  internal/aria2/             # supervisor tiến trình + RPC client nội bộ + listener notification
  internal/auth/              # login, session, rate limit, middleware
  internal/rpcproxy/          # proxy HTTP/WS, chèn token, chính sách method/option
  internal/store/             # SQLite (modernc.org/sqlite), migrations
  internal/api/               # health, me, config, disk, history, search
  internal/web/               # embed dist, SPA fallback, security headers
  internal/web/dist/.gitkeep  # placeholder để go build chạy được khi chưa build UI
webui/                        # giữ nguyên vị trí
docker/entrypoint.sh
docker/aria2.conf.default
scripts/smoke_test.sh
scripts/dev/                  # deploy_local.py, inspect_and_deploy.py chuyển vào đây
docs/PLAN-v1.md, docs/CURRENT_STATE.md
Dockerfile, docker-compose.yml, Makefile, CHANGELOG.md, LICENSE, THIRD_PARTY_NOTICES.md
```

Thư viện được phép dùng:

- stdlib `net/http` (routing theo pattern của Go ≥1.22)
- `github.com/coder/websocket`
- `modernc.org/sqlite` (pure Go, để build được với `CGO_ENABLED=0`)
- `golang.org/x/crypto/bcrypt`

Dùng Go stable mới nhất (≥1.24) và Node LTS hiện hành.

### 5.2 Biến môi trường

| Biến | Mặc định | Ý nghĩa |
|---|---|---|
| `ARIAZERO_PORT` | `8080` | Port HTTP bên trong container |
| `ARIAZERO_USERNAME` | `admin` | |
| `ARIAZERO_PASSWORD` | trống | Để trống thì lần đầu tự sinh mật khẩu ngẫu nhiên 20 ký tự, lưu hash vào `auth.json`, và in plaintext **một lần** ra log kèm banner dễ thấy |
| `ARIAZERO_AUTH_DISABLED` | `false` | Chỉ dùng khi đã có lớp auth bên ngoài (Authelia, Cloudflare Access…). Mỗi lần khởi động đều log cảnh báo |
| `ARIAZERO_SESSION_TTL` | `720h` | Phiên kiểu sliding |
| `ARIAZERO_COOKIE_SECURE` | `auto` | `auto`: bật Secure khi request là TLS, hoặc có `X-Forwarded-Proto=https` từ proxy tin cậy |
| `ARIAZERO_TRUSTED_PROXIES` | trống | Danh sách CIDR được tin `X-Forwarded-For` / `X-Forwarded-Proto` |
| `ARIAZERO_ALLOWED_ORIGINS` | trống | Origin bổ sung được phép (dùng khi dev) |
| `ARIAZERO_CONFIG_DIR` / `ARIAZERO_DOWNLOAD_DIR` | `/config` / `/downloads` | Cho phép chạy ngoài Docker khi dev |
| `ARIAZERO_LOG_LEVEL` | `info` | |
| `ARIA2C_PATH` | đường dẫn hiện tại trong image | |
| `ARIA2_BT_PORT` | `6888` | Dùng cho cả `listen-port` và `dht-listen-port` |
| `ARIA2_RPC_EXPOSE` | `false` | `true` thì aria2 nghe `0.0.0.0:6800`, cho extension trình duyệt hoặc app mobile |
| `ARIA2_RPC_SECRET` | trống | **Bắt buộc** khi `EXPOSE=true`. Thiếu thì thoát với thông báo lỗi rõ ràng |
| `JACKETT_URL`, `JACKETT_API_KEY` | trống | Để trống thì tắt tính năng tìm kiếm |
| `PUID` / `PGID` / `UMASK` / `TZ` | `1000` / `1000` / `022` / `UTC` | |

Các biến cũ (deprecated):

- `BASIC_AUTH_USER/PASSWORD`: nếu chưa đặt `ARIAZERO_USERNAME/PASSWORD` thì dùng thay, kèm log cảnh báo. Xóa hẳn ở v2.
- `SMB_*`: bỏ qua, kèm log cảnh báo.

### 5.3 Dữ liệu trong /config

```
/config/
├── aria2.conf        # user được sửa; các option bắt buộc bị override qua CLI (§8.2)
├── aria2.session
└── ariazero/
    ├── ariazero.db   # SQLite: history, sessions, schema_migrations
    └── auth.json     # bcrypt hash khi mật khẩu tự sinh, chmod 600
```

Nếu Phase 0 phát hiện DB lịch sử đang nằm ở chỗ khác thì xử lý theo một trong hai cách: giữ nguyên đường dẫn cũ, hoặc tự di chuyển một lần lúc khởi động. Ghi rõ đã chọn cách nào.

### 5.4 Routes

| Method | Path | Auth | Mô tả |
|---|---|---|---|
| GET | `/api/health` | không | `{"status":"ok","aria2":"up"\|"down"}` |
| GET | `/api/auth/me` | không | `{authEnabled, authenticated, username}` |
| POST | `/api/auth/login` | không | `{username,password}` → set cookie; trả 401 hoặc 429 (`Retry-After`) |
| POST | `/api/auth/logout` | có | Xóa session |
| GET | `/api/config` | có | `{version, features:{search:boolean}}`, thay cho `config.js` |
| POST | `/jsonrpc` | có | Proxy JSON-RPC qua HTTP |
| GET+Upgrade | `/jsonrpc` | có | Proxy WebSocket |
| GET | `/api/disk` | có | Dung lượng thư mục download. Giữ path và JSON shape như API Python cũ |
| * | endpoint lịch sử | có | Giữ path và JSON shape như API Python cũ |
| GET | `/api/search?q=&cat=` | có | Gọi Jackett ở phía server; trả 404 khi tính năng tắt |
| GET | `/*` | không | WebUI, fallback về `index.html` |

---

## 6. Phase 0 — Khảo sát (chưa sửa code)

Đọc toàn bộ: `Dockerfile`, `entrypoint.sh`, `nginx.conf`, `supervisord.conf`, `disk_space_api.py`, `.github/workflows/*`, `webui/` (package manager, cách gọi RPC, cách đọc `window.AriaZeroServerConfig`, các chỗ gọi `/jackett` và API Python).

Viết `docs/CURRENT_STATE.md`, gồm:

1. **aria2-zero được đưa vào image thế nào:** tải binary hay build từ source, version, URL, có checksum không. Binary đó là static hay dynamic (`ldd`)?
2. **Bảng mọi endpoint của `disk_space_api.py`:** method, path, tham số, JSON trả về, ví dụ thực tế.
3. **SQLite lịch sử:** đường dẫn file, schema đầy đủ, khi nào ghi (polling hay nghe notification), có gọi `removeDownloadResult` không.
4. **Mọi location của nginx:** đặc biệt là header WebSocket và `/jackett`.
5. **Cách WebUI dùng Jackett:** gọi trực tiếp từ trình duyệt hay qua proxy? API key lấy từ đâu?
6. **Các chỗ WebUI phụ thuộc vào SMB.**
7. **Kết quả quét secret:** chạy `gitleaks detect` trên toàn bộ lịch sử git, cộng với đọc tay `deploy_local.py` và `inspect_and_deploy.py`.

**Xong khi:** đã có file `CURRENT_STATE.md`, và chủ repo xác nhận. Nếu có điểm nào lệch so với plan thì đề xuất cách chỉnh.

## 7. Phase 1 — Bỏ Samba, dọn repo (vẫn dùng nginx)

- Gỡ gói samba khỏi `Dockerfile`; gỡ chương trình smbd/nmbd khỏi `supervisord.conf`; gỡ toàn bộ khối Samba trong `entrypoint.sh`; bỏ `EXPOSE 445`.
- Bỏ `smbUser` và `smbPassword` khỏi `config.js`; xóa UI liên quan đến SMB.
- Chuyển `deploy_local.py` và `inspect_and_deploy.py` vào `scripts/dev/`. Mọi IP hoặc mật khẩu hard-code đổi thành tham số hay biến môi trường. Nếu lịch sử git có secret: **báo chủ repo để đổi secret đó**, không tự ý rewrite lịch sử.
- Bỏ `chmod -R` trên `/downloads`.
- Thêm `THIRD_PARTY_NOTICES.md`: ghi aria2-zero (GPL-2.0-or-later kèm ngoại lệ OpenSSL), link source, đúng version đang dùng.
- Thêm `LICENSE` theo quyết định ở §13.
- README: xóa mọi phần nói về SMB. Ghi chú để chủ repo tự sửa mô tả "About" trên GitHub (hiện vẫn ghi "AriaNg").

**Xong khi:**
- `docker build` thành công;
- `docker run --rm <img> sh -c 'command -v smbd'` không ra gì;
- tải thử một file qua UI vẫn chạy bình thường.

## 8. Phase 2 — Backend Go `ariazero-server`

### 8.1 Config
- Đọc toàn bộ env ở §5.2 và validate.
- Có lỗi cấu hình thì thoát với exit code ≠0 và thông báo dễ hiểu. Ví dụ: `EXPOSE=true` mà không có secret.

### 8.2 aria2 supervisor

**Chuẩn bị trước khi chạy:**
- Nếu thiếu `aria2.conf` thì ghi template từ `docker/aria2.conf.default` (embed sẵn trong binary). Template này = nội dung mặc định hiện tại, bỏ các dòng `rpc-*`, cộng thêm các option trước đây bị ép bằng `sed`.
- `touch aria2.session`.
- **Không** sửa `aria2.conf` của user mỗi lần khởi động nữa.

**Lệnh chạy:**

```
aria2c --conf-path=$CONFIG/aria2.conf
       --dir=$DOWNLOADS
       --input-file=$CONFIG/aria2.session --save-session=$CONFIG/aria2.session
       --save-session-interval=60 --force-save=false
       --enable-rpc=true --rpc-listen-port=6800
       --rpc-listen-all=<ARIA2_RPC_EXPOSE> --rpc-allow-origin-all=false
       --rpc-secret=<secret> --rpc-max-request-size=32M
       --listen-port=$ARIA2_BT_PORT --dht-listen-port=$ARIA2_BT_PORT
```

Tham số CLI được ưu tiên hơn file conf. Nhờ vậy các dòng `rpc-secret`, `rpc-listen-all` còn sót trong conf cũ sẽ bị vô hiệu; ghi một dòng log info cho việc này.

**Secret:**
- `EXPOSE=false`: sinh 32 byte ngẫu nhiên mỗi lần khởi động, chỉ giữ trong bộ nhớ.
- `EXPOSE=true`: dùng `ARIA2_RPC_SECRET`.
- Secret có thể nhìn thấy qua `/proc` bên trong container; chấp nhận được và ghi chú điều này trong code.

**Sẵn sàng:** gọi `aria2.getVersion` 200ms một lần, tối đa 15s. Thành công thì health trả `aria2: up`.

**Tự khởi động lại khi crash:** backoff 1s → 2s → 4s … tối đa 30s. Chạy ổn 60s thì reset backoff.

**Tắt (SIGTERM/SIGINT):**
1. Ngừng nhận HTTP mới (`Shutdown`, timeout 5s).
2. Gọi `aria2.saveSession`.
3. Gửi SIGTERM cho aria2c, chờ tối đa 10s, quá thì SIGKILL.

**Log:** stdout/stderr của aria2c đi qua slog với `component=aria2`.

### 8.3 Auth

**Mật khẩu:**
- Lấy từ env; nếu không có thì đọc hash trong `auth.json`; nếu vẫn không có thì tự sinh (§5.2).
- Muốn reset: xóa `auth.json` rồi khởi động lại.

**Đăng nhập:**
- So username bằng `subtle.ConstantTimeCompare`; mật khẩu hash bằng bcrypt cost 12.
- Rate limit theo IP: sai 5 lần trong 15 phút thì trả 429 kèm `Retry-After`.
- IP lấy từ `RemoteAddr`; chỉ đọc `X-Forwarded-For` khi request đến từ `TRUSTED_PROXIES`.

**Session:**
- Token 32 byte ngẫu nhiên, mã hóa base64url.
- Trong SQLite chỉ lưu **sha256 của token**, cùng user và expires_at. Phiên tự gia hạn khi đã dùng hết hơn nửa TTL.
- Cookie tên `az_session`, với các cờ `HttpOnly`, `SameSite=Strict`, `Path=/`, `Secure` theo `ARIAZERO_COOKIE_SECURE`.

**Chống CSRF và CSWSH:** mọi POST/PUT/PATCH/DELETE và mọi WebSocket upgrade đều phải có `Origin` khớp `Host` (hoặc nằm trong `ALLOWED_ORIGINS`). Sai thì trả 403.

**Thứ tự middleware:** recover → access log → security headers → auth (áp cho `/api/*` trừ health/me/login, và cho `/jsonrpc`) → handler.

### 8.4 JSON-RPC proxy

**HTTP POST `/jsonrpc`:**
- Giới hạn body 32MB.
- Parse được cả request đơn lẫn batch (mảng).
- Biến đổi từng request (xem bên dưới), forward tới `http://127.0.0.1:6800/jsonrpc`, trả nguyên response về.
- GET không kèm Upgrade trả 405, để chặn kiểu gọi JSONP của aria2.

**WebSocket `/jsonrpc`:**
- Kiểm tra cookie và Origin trước khi upgrade, rồi mở kết nối tới `ws://127.0.0.1:6800/jsonrpc`.
- Chiều client → aria2: biến đổi từng message.
- Chiều aria2 → client: chuyển nguyên (cả response lẫn notification).
- Giới hạn message 32MB, có ping keepalive.
- Session hết hạn thì đóng với mã **4401**; aria2 không kết nối được thì đóng với mã **1011**.

**Biến đổi mỗi request:**
1. Với method bắt đầu bằng `aria2.`:
   - nếu `params[0]` là chuỗi bắt đầu bằng `token:` thì bỏ phần tử đó;
   - sau đó chèn `"token:<secret>"` vào đầu `params`.
2. Với `system.multicall`: áp bước 1 cho từng `{methodName, params}` bên trong.
3. `system.listMethods` và `system.listNotifications`: giữ nguyên.
4. Chặn `aria2.shutdown` và `aria2.forceShutdown`, kể cả khi nằm trong multicall. Trả JSON-RPC error.

**Chính sách option.** Áp sau khi đã chèn token. Vị trí object options trong `params`:

| Method | Vị trí options |
|---|---|
| `aria2.addUri` | 2 |
| `aria2.addTorrent` | 3 |
| `aria2.addMetalink` | 2 |
| `aria2.changeOption` | 2 |
| `aria2.changeGlobalOption` | 1 |

Các luật:
- `dir`: phải là đường dẫn tuyệt đối; sau `filepath.Clean` phải nằm trong `ARIAZERO_DOWNLOAD_DIR`.
- `out`, và phần PATH trong `index-out` (dạng `INDEX=PATH`): không được là đường dẫn tuyệt đối, không chứa đoạn `..`.
- Từ chối các key bắt đầu bằng `on-` hoặc `rpc-`.
- Từ chối các key: `log`, `save-session`, `save-cookies`, `load-cookies`, `server-stat-of`, `server-stat-if`, `input-file`, `conf-path`, `dht-file-path`, `dht-file-path6`, `netrc-path`, `ca-certificate`, `certificate`, `private-key`, `daemon`, `enable-rpc`.
- Vi phạm thì trả JSON-RPC error `{code:1, message:"option <key> không được phép"}` và **không** forward request đó.

### 8.5 Port API Python
- Viết lại **từng** endpoint đã liệt kê ở Phase 0, giữ nguyên path và JSON shape.
- Disk dùng `syscall.Statfs`.
- Lịch sử:
  - dùng một WebSocket client nội bộ nghe `aria2.onDownloadComplete`, `onBtDownloadComplete`, `onDownloadError`, `onDownloadStop`;
  - khi có sự kiện thì gọi `tellStatus` rồi upsert vào DB;
  - cứ 60s đối soát lại bằng `tellStopped`, để không mất sự kiện trong lúc restart;
  - giữ đúng hành vi cũ đã ghi trong `CURRENT_STATE.md`.
- Có bảng `schema_migrations`. Nếu gặp DB cũ thì đọc tiếp được, không mất dữ liệu.

### 8.6 Search (Jackett)
- `GET /api/search`: server gọi `GET {JACKETT_URL}/api/v2.0/indexers/all/results?apikey=...&Query=...` (có lọc category nếu có).
- Chuẩn hóa kết quả về dạng `{title, size, seeders, leechers, indexer, publishDate, magnet?, link?}`. Timeout 30s.
- API key không bao giờ gửi xuống trình duyệt.
- Link `.torrent` của Jackett trỏ tới host `jackett` trong mạng của compose. UI chỉ gửi link đó cho aria2 qua `addUri`, không mở trực tiếp trên trình duyệt.

### 8.7 Static và security headers
- Embed bằng `//go:embed all:dist`.
- Cache: `/assets/*` để `max-age=31536000, immutable`; `index.html` để `no-cache`.
- Header cho mọi response:
  - `X-Content-Type-Options: nosniff`
  - `Referrer-Policy: same-origin`
  - `X-Frame-Options: DENY`
  - CSP: `default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'`
- Kiểm tra UI chạy đủ chức năng với CSP này. Phải nới chỗ nào thì ghi lý do.
- Subcommand `ariazero-server healthcheck` gọi `/api/health` trên localhost, trả exit 0 hoặc 1.

### 8.8 Unit test bắt buộc (`go test -race ./...`)
- **Chèn token:** request đơn, batch, multicall, token do client tự gửi bị loại bỏ, notification không có id.
- **Chính sách option:** `dir` nằm ngoài thư mục, `dir` tương đối, `../` lồng nhiều lớp, `out` tuyệt đối, `index-out` traversal, `on-download-complete`, `log` trong changeGlobalOption, shutdown nằm trong multicall.
- **Auth:** sai mật khẩu; đủ 5 lần sai thì nhận 429; cờ cookie đúng; session hết hạn; Origin lạ bị 403; WebSocket với Origin lạ bị từ chối.
- **Config:** `EXPOSE=true` mà thiếu secret; biến deprecated được map đúng.
- **Supervisor:** dùng một script giả thay aria2c, chết liên tục, để kiểm tra backoff.

## 9. Phase 3 — Đóng gói Docker

Dockerfile multi-stage. Stage Node và stage Go chạy trên `$BUILDPLATFORM` để cross-compile, không cần QEMU:

```dockerfile
FROM --platform=$BUILDPLATFORM node:lts-alpine AS webui
WORKDIR /src/webui
COPY webui/package*.json ./
RUN npm ci
COPY webui/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:<stable>-alpine AS server
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src/server
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
COPY --from=webui /src/webui/dist ./internal/web/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/ariazero-server ./cmd/ariazero-server

FROM <base Debian slim hiện tại> AS final
# Lấy aria2-zero đúng theo cách cũ (xem CURRENT_STATE.md),
# nhưng pin bằng ARG ARIA2_ZERO_VERSION và kiểm tra sha256 nếu là file tải về.
# Chỉ cài: ca-certificates tzdata tini gosu. KHÔNG cài nginx, supervisor, python3, samba, jackett.
COPY --from=server /out/ariazero-server /usr/local/bin/
COPY docker/entrypoint.sh /entrypoint.sh
EXPOSE 8080 6888 6888/udp
VOLUME ["/config", "/downloads"]
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s CMD ["/usr/local/bin/ariazero-server","healthcheck"]
ENTRYPOINT ["/usr/bin/tini","--","/entrypoint.sh"]
```

Dùng package manager mà webui đang dùng (npm, pnpm hay bun). Nếu aria2c là binary static thì có thể cân nhắc chuyển base sang alpine.

`docker/entrypoint.sh` (khoảng 40 dòng, chạy bằng root):
1. Tạo group và user `ariazero` theo `PGID`/`PUID`. Nếu ID đã tồn tại thì dùng lại.
2. `mkdir -p /config /downloads`, rồi `chown -R ariazero:ariazero /config`. **Không** chown hay chmod đệ quy `/downloads`.
3. Kiểm tra `gosu ariazero test -w /downloads`. Không ghi được thì in hướng dẫn sửa quyền rồi `exit 1`.
4. Chạy `umask $UMASK` rồi `exec gosu ariazero ariazero-server`.
5. Nếu `PUID=0` thì chạy bằng root và log cảnh báo.

Xóa các file: `nginx.conf`, `supervisord.conf`, `disk_space_api.py`, `entrypoint.sh` cũ ở thư mục gốc, toàn bộ phần setup Jackett và phần sinh `config.js`.

Thêm `docker-compose.yml`:

```yaml
services:
  ariazero:
    image: illusion1208/ariazero:1
    ports: ["16980:8080", "6888:6888", "6888:6888/udp"]
    environment:
      - PUID=1000
      - PGID=1000
      - TZ=Asia/Ho_Chi_Minh
      # - ARIAZERO_PASSWORD=...
      # - JACKETT_URL=http://jackett:9117
      # - JACKETT_API_KEY=...
    volumes: ["./config:/config", "/path/to/downloads:/downloads"]
    stop_grace_period: 30s
    restart: unless-stopped

  jackett:
    image: lscr.io/linuxserver/jackett:latest
    profiles: ["search"]
    environment: [PUID=1000, PGID=1000, TZ=Asia/Ho_Chi_Minh]
    volumes: ["./jackett:/config"]
    ports: ["9117:9117"]   # README: nhắc đặt admin password cho Jackett
    restart: unless-stopped
```

Thêm `Makefile` với các target `dev`, `build`, `test`, `docker`, `smoke`. README cũng ghi lệnh tương đương, cho ai dev trên Windows mà không có make.

## 10. Phase 4 — WebUI

- Xóa `<script src="config.js">` và mọi chỗ dùng `window.AriaZeroServerConfig`. Thay bằng `/api/auth/me` và `/api/config`.
- RPC client:
  - kết nối tới `${location.protocol==='https:'?'wss':'ws'}://${location.host}/jsonrpc`;
  - **không gửi token**;
  - xóa ô nhập RPC secret trong Settings nếu đang có.
- Luồng auth:
  - lúc khởi động gọi `/api/auth/me`; chưa đăng nhập thì hiện trang Login (theo style Nordic Frost);
  - đăng nhập xong thì mở kết nối RPC;
  - gặp HTTP 401 hoặc WebSocket đóng với mã 4401 thì quay về trang Login;
  - WebSocket đóng với mã 1011 thì hiện banner "aria2 đang khởi động lại" và tự kết nối lại;
  - có nút Đăng xuất.
- Trang Login hiển thị lỗi sai thông tin, và báo 429 kèm thời gian chờ lấy từ `Retry-After`.
- Search: gọi `/api/search`; ẩn hẳn khi `features.search=false`.
- Disk và lịch sử: trỏ sang endpoint mới. Nếu đã giữ nguyên path thì không cần sửa gì.
- Cấu hình proxy dev cho Vite: `'/api'` → `http://localhost:8080`, và `'/jsonrpc'` → `{ target: 'http://localhost:8080', ws: true }`. **Không** bật `changeOrigin`, để Origin vẫn khớp Host.
- Chạy được `lint`, `tsc --noEmit` và `build` mà không có lỗi.

## 11. Phase 5 — CI/CD, tài liệu, phát hành

Đọc các workflow hiện có rồi sửa lại, không tạo thêm workflow trùng chức năng.

**`ci.yml`** (chạy khi có PR hoặc push):
- `golangci-lint`, `go test -race`;
- webui: `ci`, `lint`, `typecheck`, `build`;
- `docker build` cho amd64;
- chạy `scripts/smoke_test.sh`.

**`release.yml`** (chạy khi push tag `v*`):
- buildx cho amd64 và arm64;
- dùng `docker/metadata-action` để tạo tag `X.Y.Z`, `X.Y`, `X`; tag `latest` chỉ gắn cho bản không phải pre-release;
- quét bằng Trivy (báo CRITICAL);
- tạo GitHub Release, nội dung lấy từ CHANGELOG.
- Phát hành bản đầu tiên là `v1.0.0-rc.1`. **Agent không tự push tag**; chủ repo sẽ làm.

**Tài liệu:**
- Viết lại README: tính năng, Quick Start bằng compose, bảng biến môi trường, ports, lưu ý bảo mật, mục nâng cấp từ 0.x (§14), hướng dẫn dev.
- Thêm `CHANGELOG.md` theo định dạng Keep a Changelog.

## 12. Smoke test và Definition of Done

`scripts/smoke_test.sh` chạy trên CI Linux, các bước:

1. Build image; chạy container với thư mục tạm và `PUID=$(id -u)`; chờ healthy.
2. `GET /api/health` → 200.
3. `GET /config.js` → 404. Nội dung HTML và JS được serve không chứa chuỗi secret.
4. `POST /jsonrpc` khi chưa có cookie → 401.
5. Đăng nhập sai 6 lần → lần thứ 6 nhận 429.
6. Đăng nhập đúng (đọc mật khẩu tự sinh từ log) → có cookie.
7. `aria2.getVersion` qua `/jsonrpc` (có cookie và Origin hợp lệ) → OK.
8. Dựng một container `python -m http.server` phục vụ file 5MB, rồi gọi `addUri`. Poll đến khi tải xong; kiểm tra file tồn tại và owner = PUID.
9. `addUri` với `dir=/etc` → JSON-RPC error. `changeGlobalOption {log:"/config/x"}` → JSON-RPC error.
10. WebSocket với `Origin: http://evil.example` → bị từ chối.
11. Không truy cập được port 6800 từ host; bên trong container, aria2 chỉ nghe 127.0.0.1.
12. Thêm một download rồi pause, chạy `docker restart`. Download đó phải còn trong danh sách. Lịch sử cũ vẫn còn.

**Definition of Done v1.0:**
- [ ] Tất cả Phase đã merge; CI xanh; smoke test pass trên amd64 (arm64 tối thiểu build được).
- [ ] Image không còn nginx, supervisor, python3, samba, jackett.
- [ ] Không có secret hay mật khẩu nào xuất hiện trong response gửi xuống trình duyệt.
- [ ] Từ bản 0.x nâng lên giữ được `aria2.conf`, `aria2.session` và lịch sử.
- [ ] Image amd64 nhỏ hơn bản 0.x; ghi số liệu trước và sau vào PR.
- [ ] README, CHANGELOG, LICENSE, THIRD_PARTY_NOTICES đã đầy đủ.

## 13. Quyết định chờ chủ repo (agent dùng giá trị mặc định nếu chưa có trả lời)

| # | Câu hỏi | Mặc định |
|---|---|---|
| 1 | Jackett: tách container riêng / giữ trong image / bỏ hẳn | Tách container riêng (profile `search`) |
| 2 | Có giữ script tự thêm indexer (TPB, YTS, EZTV, LimeTorrents) không | Bỏ; để user tự chọn indexer trong Jackett |
| 3 | Port bên trong container: 8080 hay giữ 80 | 8080 |
| 4 | License cho code của chủ repo | MIT |
| 5 | `allow-overwrite=true` + `auto-file-renaming=false` (file trùng tên sẽ bị ghi đè) | Giữ như hành vi cũ, chỉ đưa vào template mặc định |
| 6 | Khi nào gắn tag `latest` | Chỉ khi chủ repo duyệt bản phát hành chính thức |

## 14. Nâng cấp từ 0.x (đưa vào README)

- Đổi `-p 16980:80` thành `-p 16980:8080`. Bỏ `-p 445:445`. Bỏ `-p 16800:6800`, trừ khi dùng `ARIA2_RPC_EXPOSE=true`.
- Bỏ `SMB_USER` và `SMB_PASSWORD`. Muốn truy cập file qua mạng thì dùng share SMB của host hoặc NAS, trỏ vào thư mục downloads.
- `BASIC_AUTH_USER/PASSWORD` → đổi sang `ARIAZERO_USERNAME/PASSWORD`. Tên cũ vẫn chạy trong v1.x nhưng có cảnh báo.
- `ARIA2_RPC_SECRET` giờ chỉ cần khi bật `ARIA2_RPC_EXPOSE=true`.
- Bản cũ chạy bằng root, nên cần chạy một lần trên host: `sudo chown -R 1000:1000 /path/to/config /path/to/downloads` (hoặc theo PUID/PGID đã chọn).
- Jackett: chuyển `/config/jackett` sang volume của container Jackett, theo đường dẫn mà image Jackett yêu cầu. Nhớ đặt admin password cho Jackett.
- Lần chạy đầu tiên: lấy mật khẩu đăng nhập trong `docker logs ariazero`.

## 15. Sau v1.0 (backlog, chưa làm)

- File manager:
  - list, xóa, đổi tên, tải file về (hỗ trợ Range qua `http.ServeContent`);
  - giới hạn đường dẫn trong thư mục download, đã resolve symlink.
- Tự cập nhật danh sách tracker (URL cấu hình được) → `changeGlobalOption bt-tracker`.
- Thông báo khi tải xong qua Telegram, ntfy hoặc webhook.
- Expose các option `--category-dir` / `--category-dir-scope` của aria2-zero trong Settings.
- PWA, i18n vi/en.

---

# PLAN-v1 — Bổ sung #1 (sau Phase 0)

> Chỗ nào bổ sung này mâu thuẫn với PLAN-v1.md thì làm theo bổ sung này.

## A. Quyết định đã chốt

| # | Nội dung | Chốt |
|---|---|---|
| A1 | Phạm vi v1.0 | **Strangler.** Go làm cổng chính. `disk_space_api.py` tiếp tục chạy như "legacy API" nội bộ phía sau Go. **Không** port 18 endpoint và các poller trong v1.0; port dần ở v1.1–v1.4 (mục H). |
| A2 | Database | Trong v1.0 giữ nguyên `/config/ariazero_history.db` và schema của nó, chỉ Python được ghi. Go dùng DB riêng `/config/ariazero/ariazero.db` (bảng `sessions`, `schema_migrations`). Gộp hai DB ở v1.4. |
| A3 | Port BitTorrent | Giữ **6881** (tcp+udp), `ARIA2_BT_PORT=6881`. Bỏ con số 6888 trong plan cũ. |
| A4 | Base image | `debian:trixie-slim` cho mọi stage Debian. Không dùng Alpine. |
| A5 | Jackett | Tách container riêng như plan. Legacy API đọc `JACKETT_URL` và `JACKETT_API_KEY` từ env. |
| A6 | Secret trong lịch sử git | Chủ repo tự đổi mật khẩu. Agent **không** rewrite lịch sử. |

## B. Phase 1 — làm thêm

- Xóa OMDb key hard-code ở `Dockerfile`, `disk_space_api.py`, `SettingsPanel.tsx`.
  - Python đọc key từ env `OMDB_API_KEY` (không có giá trị mặc định). Header `X-OMDb-API-Key` gửi từ UI vẫn được ưu tiên nếu có.
  - Không có key thì trending vẫn chạy, chỉ bỏ phần làm giàu dữ liệu từ OMDb.
- Đổi placeholder Jellyfin `http://192.168.50.226:8096` thành `http://jellyfin:8096`.
- `scripts/dev/deploy_local.py`, `scripts/dev/inspect_and_deploy.py`:
  - đọc host, user, password, secret từ env hoặc tham số dòng lệnh, không có giá trị mặc định;
  - thêm `scripts/dev/.env.example`;
  - thêm `.env` vào `.gitignore`.

## C. Phase 2 — thay §8.5 và §8.6 bằng "Legacy API gateway"

### C1. Sửa Python ở mức tối thiểu (không đổi logic, path, JSON shape hay schema)
- Port bind lấy từ env `LEGACY_API_PORT` (mặc định `8081`), vẫn chỉ nghe `127.0.0.1`.
- Jackett:
  - `JACKETT_URL` (ví dụ `http://jackett:9117`), không gắn cứng `/jackett`;
  - `JACKETT_API_KEY`, nếu không có thì đọc `/config/jackett/ServerConfig.json` như cũ;
  - chưa cấu hình gì thì `/api/jackett-status` trả `running:false` kèm message.
- Secret cho aria2 RPC vẫn đọc từ `ARIA2_RPC_SECRET`. Go sẽ truyền secret nội bộ vào biến này khi khởi chạy Python.
- Bỏ header `Access-Control-Allow-Origin: *` và handler OPTIONS.

### C2. Go supervisor quản lý thêm tiến trình Python
- Dùng chung cơ chế với aria2c: tự khởi động lại kèm backoff, log với `component=legacy-api`. Chỉ khởi chạy Python sau khi aria2 đã sẵn sàng.
- Env truyền cho Python: `ARIA2_RPC_SECRET` (secret nội bộ), `LEGACY_API_PORT`, `JACKETT_URL`, `JACKETT_API_KEY`, `OMDB_API_KEY`, `TZ`.
- `/api/health` thêm trường `"legacyApi":"up"|"down"`.
- Khi tắt: gửi SIGTERM cho Python trước, sau đó mới tắt aria2 như §8.2.

### C3. Proxy `/api/*` sang Python
- Các route Go tự xử lý: `/api/health`, `/api/auth/*`, `/api/config`. Mọi `/api/*` còn lại được reverse proxy tới `127.0.0.1:$LEGACY_API_PORT`, và **bắt buộc đã đăng nhập**.
- Xóa header `Authorization` do client gửi lên; Go tự gắn `Authorization: Bearer <secret nội bộ>`.
- Xóa mọi header `Access-Control-*` trong response trả về.
- Body tối đa 1 MiB.
- Rate limit theo IP (dùng `golang.org/x/time/rate`):
  - `/api/search` và `/api/trending`: 2 req/s, burst 5;
  - các `/api/*` còn lại: 10 req/s, burst 20;
  - vượt giới hạn thì trả 429.
- Chặn SSRF và path ngay ở gateway, vi phạm thì trả 400:
  - `/api/resolve-torrent`: `url` phải là http/https và có host:port trùng với `JACKETT_URL`.
  - `/api/resolve-gdrive`: host phải là `drive.google.com`, `docs.google.com` hoặc `drive.usercontent.google.com`.
  - `/api/resolve-media-dir`: `base_dir` sau khi `Clean` phải nằm trong thư mục download.
- Viết unit test cho từng guard ở trên.

### C4. CSP (thay §8.7)
- Tự host font Outfit bằng `@fontsource/outfit` (hoặc bản variable); bỏ `@import` Google Fonts.
- CSP sinh theo từng request:
  - `connect-src 'self' ws://<Host> wss://<Host>`
  - `img-src 'self' data: blob: https:` (cho poster OMDb)
  - `font-src 'self'`
  - các directive còn lại giữ như §8.7.
- Kiểm tra thực tế trên Chrome và Firefox; có Safari thì kiểm tra thêm.

## D. Phase 3 — Docker (bổ sung)

- Giữ đúng các gói python3 mà legacy API đang dùng. Gỡ `nginx-light`, `supervisor`, `samba`, Jackett/.NET và script setup indexer.
- Cài rõ thư viện runtime cho aria2c bản amd64: `libexpat1`, `zlib1g`, `libsqlite3-0`, `libstdc++6`, `libgcc-s1`.
- Kiểm tra sha256 của cả hai file zip (giá trị trong `CURRENT_STATE.md` §1). Sai lệch thì build phải fail.
- Kiểm tra release mới nhất của `zeromake/aria2-zero` có asset arm64 không:
  - có thì nâng arm64 lên cùng version với amd64;
  - không có thì giữ nguyên, và ghi rõ chênh lệch version trong README và `THIRD_PARTY_NOTICES.md`.
- `EXPOSE 8080 6881 6881/udp`. Không publish `LEGACY_API_PORT`.

## E. Phase 4 — WebUI (cụ thể theo `CURRENT_STATE.md` §6)

- Xóa:
  - `<script src="/config.js?v=1">` trong `index.html`;
  - interface `AriaZeroServerConfig` và hàm `getRpcSecret()`;
  - fallback `localStorage.ariazero_rpc_secret` (đồng thời xóa key này khỏi localStorage khi app khởi động).
- Xóa phần chèn `token:` trong `sendRpc` và `sendBatchRpc`.
- Xóa toàn bộ header `Authorization: Bearer` trong `App.tsx`, `DownloadsPage.tsx`, `SearchTorrentsPage.tsx`, `TaskDetailsDrawer.tsx`, `SettingsPanel.tsx`, `useAria2.ts`.
- Gom mọi lệnh fetch về một helper `apiFetch()` dùng chung: credentials same-origin, gặp 401 thì chuyển về trang login.
- Xóa khối Samba Share trong `App.tsx` và state `showSambaPass`.
- Bỏ hack `location.port === '5173'` → `:16980` trong `useApiUrl.ts` và `useAria2.ts`. Thay bằng URL tương đối cộng với `server.proxy` của Vite (§10).
- Link `/jackett/`:
  - thêm env tùy chọn `JACKETT_PUBLIC_URL`, trả về qua `/api/config`;
  - có giá trị thì link tới đó; không có thì ẩn link và hiện một dòng hướng dẫn ngắn.
- Bỏ OMDb key mặc định trong UI.
- Thêm script `typecheck` vào `package.json`, viết phù hợp với cấu hình tsconfig hiện có.

## F. Phase 5 — CI (bổ sung)

- Thay `docker.yml` (đang push `latest` mỗi lần push lên main) bằng `ci.yml` + `release.yml`.
- Trong `ci.yml` thêm:
  - bước quét secret bằng gitleaks (`gitleaks/gitleaks-action`);
  - bước `python -m py_compile disk_space_api.py`.

## G. Smoke test (bổ sung §12)

- `ldd /usr/local/bin/aria2c` không có dòng "not found".
- `/api/health` trả `legacyApi: up`.
- `/api/disk` qua gateway: có cookie → 200, không có cookie → 401.
- `/api/resolve-torrent?url=http://169.254.169.254/` → 400.
- Gọi 10 request `/api/search` liên tiếp → có ít nhất một lần 429.
- Từ host không truy cập được port 8081.

## H. Lộ trình port Python → Go (sau v1.0)

| Bản | Nhóm endpoint / job |
|---|---|
| v1.1 | disk, delete-files, file-hash (+status), settings (GET che giá trị token/key, POST bỏ qua giá trị đã che), jackett-status, search, resolve-torrent |
| v1.2 | history + dismissed + poller: nghe WS notification và đối soát định kỳ bằng tellStopped/tellActive; giữ quy tắc "đang seeding = complete", bỏ qua `[metadata]`. Thêm: auto-retry, dọn file mồ côi, tracker updater, Jellyfin refresh, resolve-media-dir |
| v1.3 | GDrive: resolve, OAuth refresh, retry queue. Go tự gọi `aria2.addUri` kèm header, **không** trả access token về trình duyệt; dùng OAuth client riêng thay vì client của OAuth Playground. Trending: apibay + Jackett + cache OMDb |
| v1.4 | Gỡ Python khỏi image. Go tiếp quản DB cũ: copy sang `/config/ariazero/ariazero.db`, đổi tên file cũ thành `.migrated`, chạy migrations |

Quy tắc áp dụng cho mỗi nhóm:
1. Trước khi port, ghi lại request/response thật của Python thành fixture.
2. Bản Go phải pass đúng các fixture đó (contract test).
3. Gateway chuyển từng route từ Python sang Go. Phải có cách đưa route quay lại Python bằng env để rollback trong một bản phát hành.

## I. Môi trường dev

- Đã được thay thế bởi **Bổ sung #2: môi trường dev/test trên sv222** bên dưới.

---

# PLAN-v1 — Bổ sung #2: môi trường dev/test trên sv222

> Bổ sung này thay cho mục I của Bổ sung #1.
> sv222 (`ssh sv222`, 192.168.50.222) đang chạy **AriaZero v0.x thật (production)**. Mục 3 là quy tắc cứng, không có ngoại lệ.

## 1. Tổng quan
- Mọi việc dưới đây đều chạy trên sv222 qua `ssh sv222`: build Docker, `go test`, lint, build WebUI, smoke test, instance để chủ repo review.
- Máy Windows chỉ dùng để sửa code, chạy git và ssh. Không cần Go hay Docker trên Windows.
- GitHub Actions vẫn giữ như Phase 5, dùng cho build multi-arch và release.

## 2. Quy trình

### 2.1 Bước 0 (làm một lần, ghi kết quả vào `docs/CURRENT_STATE.md` §10)
- Chạy `uname -m`, `docker version`, `docker compose version`, `id`, `df -h`.
- Chạy `docker ps --format '{{.Names}}\t{{.Image}}\t{{.Ports}}'` để biết tên container production và các port đang bị chiếm.
- Với container AriaZero production: chỉ ghi lại image, đường dẫn mount trên host, các port binding, và **tên** các biến env. **Không ghi giá trị env**, vì trong đó có secret.
- Nếu có container Jellyfin: ghi lại PUID/PGID của nó (hoặc UID/GID của file trong thư viện media). Thông tin này dùng cho mục 4.

### 2.2 Đồng bộ code
- Repo dev trên server nằm ở `~/ariazero-dev/repo`, clone từ GitHub bằng https.
- Đồng bộ code bằng git:
  1. Trên Windows: `git push origin <branch>`.
  2. Sau đó chạy: `ssh sv222 "cd ~/ariazero-dev/repo && git fetch origin && git checkout -B <branch> origin/<branch>"`.
- Không scp/rsync code lên server, không sửa code trực tiếp trên server.

### 2.3 Lệnh test (chạy trong thư mục `~/ariazero-dev/repo` trên sv222)

```bash
mkdir -p ~/ariazero-dev/cache/go ~/ariazero-dev/cache/npm

# Go: test + race
docker run --rm --label ariazero.dev=true -u "$(id -u):$(id -g)" -e HOME=/tmp \
  -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod \
  -v ~/ariazero-dev/cache/go:/cache -v "$PWD/server":/src -w /src \
  golang:<stable> go test -race ./...

# Go lint: dùng image golangci/golangci-lint, cùng cách mount như trên

# WebUI
docker run --rm --label ariazero.dev=true -u "$(id -u):$(id -g)" -e HOME=/tmp \
  -e npm_config_cache=/cache -v ~/ariazero-dev/cache/npm:/cache \
  -v "$PWD/webui":/src -w /src node:lts \
  sh -c "npm ci && npm run lint && npm run typecheck && npm run build"

# Image
docker build --label ariazero.dev=true -t ariazero:dev-<branch-sanitized> \
  --build-arg VERSION=dev-$(git rev-parse --short HEAD) .
```

### 2.4 Smoke test
- `scripts/smoke_test.sh` nhận các env sau:
  - `IMAGE`
  - `HTTP_PORT` (mặc định 26980)
  - `NAME_PREFIX` (mặc định `ariazero-smoke`)
  - `WORKDIR` (mặc định `~/ariazero-dev/smoke-<timestamp>`)
- Script tự dọn container, network và thư mục tạm của nó bằng `trap EXIT`.
- Không publish port BT.
- HTTP server dùng để test tải file phải chạy trong network riêng của smoke test.

### 2.5 Instance review cho chủ repo
- Compose project `ariazero-dev`. Phase 1 vẫn còn nginx nên map port `26980:80`; từ Phase 2 trở đi map `26980:8080`.
- Dữ liệu nằm ở `~/ariazero-dev/data/{config,downloads}`. Không publish port BT.
- Mật khẩu đăng nhập và secret để trong `~/ariazero-dev/.env` (chmod 600, không commit).
- Xong mỗi Phase thì redeploy instance này và báo chủ repo mở `http://192.168.50.222:26980`.

### 2.6 Test migration (làm ở Phase 3 và trước khi release)

**Chuẩn bị:**
- Copy (chỉ đọc từ production, không ghi gì vào đó) sang `~/ariazero-dev/prod-copy/config` các file: `aria2.conf`, `aria2.session`, `ariazero_history.db*` (gồm cả `-wal`/`-shm` nếu có), và thư mục `jackett/`.
- Mở bản copy DB và chạy `PRAGMA integrity_check`. Nếu không ra `ok` thì copy lại.

**Chạy:**
- Chạy image dev với các điều kiện:
  - config là bản copy ở trên;
  - `/downloads` là thư mục downloads production mount **`:ro`**;
  - container nằm trong một network `docker network create --internal ariazero-dev-migr`, tức không có internet, nên aria2 không tải hay seed thật được.
- Gọi API bằng một container curl trong cùng network đó.

**Phải đạt:**
- `/api/health` trả up.
- Đăng nhập được.
- `/api/history` trả số bản ghi bằng với DB copy (sai khác do logic dọn dẹp của Python thì ghi rõ lý do).
- `tellWaiting` / `tellActive` liệt kê được các task có trong session.
- Các option tùy chỉnh trong `aria2.conf` vẫn còn khi kiểm tra bằng `getGlobalOption`.

## 3. Quy tắc cứng để bảo vệ production
1. **Không** stop, restart, rm, exec, update hay recreate container production, và không đụng image của nó. Tên container lấy từ Bước 0.
2. **Không** ghi vào các thư mục mount của production. Chỉ được đọc/copy ở mục 2.6; downloads production chỉ được mount `:ro`.
3. Mọi container, network, volume, image dev đều có tên bắt đầu bằng `ariazero-dev` hoặc `ariazero-smoke`, và có label `ariazero.dev=true`.
   - Chỉ dọn dẹp theo label, ví dụ `docker ps -aq --filter label=ariazero.dev=true`.
   - **Cấm** chạy `docker system prune`, `docker image prune -a`, `docker volume prune`.
4. Port dev chỉ dùng dải 26980–26999.
   - **Không** publish các port 16980, 16800, 445, 6881, 9117.
   - Không publish port BT.
5. **Không** sửa Docker daemon, firewall, sshd, systemd, crontab, hay cài gói apt trên sv222. Cần gì thì dừng lại và hỏi chủ repo.
6. **Không** ghi mật khẩu hay secret vào repo, commit, PR, log hoặc tin nhắn. Muốn biết mật khẩu thì chủ repo tự xem bằng `docker logs`.
7. Trước mỗi lần build, chạy `df -h`. Còn trống dưới 10 GB thì dừng lại và báo.

## 4. Phase 6 — Deploy v1 lên production sv222

> Agent viết runbook này vào `docs/DEPLOY-sv222.md` ở Phase 5.
> **Chỉ chạy khi chủ repo nói rõ "deploy".** Chạy từng bước, sau mỗi bước báo kết quả rồi mới làm bước tiếp theo.

### Kiểm tra trước, cần chủ repo xác nhận
- **PUID/PGID:** chọn trùng với user của Jellyfin. Nếu không trùng thì phải cùng group và dùng `UMASK=002`, để Jellyfin vẫn đọc và xóa được file.
- **Port 16800:** có thứ gì đang gọi RPC trực tiếp qua port này không (extension trình duyệt, app điện thoại)? Nếu có thì đặt `ARIA2_RPC_EXPOSE=true` kèm secret mới.
- **Samba:** máy nào đang map `\\192.168.50.222\downloads` sẽ mất kết nối sau khi deploy. Nếu vẫn cần share thì phải dựng SMB ở mức host, việc này nằm ngoài phạm vi plan.
- **Jackett:** dữ liệu cũ nằm trong `<config>/jackett`. Nếu giữ `BasePathOverride=/jackett` thì `JACKETT_URL` phải có cả đường dẫn đó, ví dụ `http://jackett:9117/jackett`.

### Các bước
1. Lưu cấu hình container cũ: `docker inspect <prod> > ~/ariazero-backup/v0-inspect-<date>.json`, sau đó `chmod 600` file này.
2. Tag lại image đang chạy: `docker tag <image id của prod> ariazero:v0-rollback`.
3. `docker stop <prod>`. Từ đây bắt đầu downtime.
4. Sao lưu config: `tar czf ~/ariazero-backup/config-<date>.tgz -C <config path> .`
5. Đổi chủ sở hữu file: `sudo chown -R PUID:PGID <config path> <downloads path>`. Thư mục downloads lớn thì bước này sẽ lâu.
6. Đổi tên container cũ: `docker rename <prod> ariazero-v0`. Giữ nguyên, không xóa, để còn rollback.
7. Chạy v1 bằng `~/ariazero/docker-compose.yml` (chủ repo duyệt nội dung file trước), dùng đúng các đường dẫn host cũ. Nếu dùng Jackett thì bật profile `search`.
8. Kiểm tra lần lượt:
   - `/api/health` trả up;
   - đăng nhập được;
   - danh sách download và lịch sử khớp với trước khi deploy;
   - tìm kiếm chạy được;
   - tải thử một file nhỏ: Jellyfin được refresh, và file mới có đúng owner;
   - thư mục media do resolve-media-dir tạo ra đúng cấu trúc.

### Rollback (khi bất kỳ bước kiểm tra nào ở bước 8 bị lỗi)
1. `docker compose down`
2. Xóa nội dung `<config path>` rồi giải nén lại bản sao lưu ở bước 4 vào đó.
3. `docker rename ariazero-v0 <tên cũ> && docker start <tên cũ>`

Giữ container `ariazero-v0`, image `ariazero:v0-rollback` và các file sao lưu ít nhất 7 ngày. Sau đó chủ repo tự xóa.