#!/usr/bin/env bash
set -euo pipefail

HTTP_PORT="${HTTP_PORT:-26980}"
NAME_PREFIX="${NAME_PREFIX:-ariazero-smoke}"
IMAGE="${IMAGE:-}"

if [ -z "${WORKDIR:-}" ]; then
  if [ -d "${HOME}/ariazero-dev" ]; then
    WORKDIR="$(mktemp -d "${HOME}/ariazero-dev/smoke-$(date +%s)-XXXXXX")"
  else
    WORKDIR="$(mktemp -d)"
  fi
else
  mkdir -p "${WORKDIR}"
fi

NET="${NAME_PREFIX}-net"
APP_CTR="${NAME_PREFIX}-app"
HTTP_CTR="${NAME_PREFIX}-http"
BUILD_TEMP_IMAGE=0

if [ -z "${IMAGE}" ]; then
  IMAGE="${NAME_PREFIX}:test"
  BUILD_TEMP_IMAGE=1
fi

HOST_UID="$(id -u)"
HOST_GID="$(id -g)"
BASE_URL="http://127.0.0.1:${HTTP_PORT}"
COOKIE_JAR="${WORKDIR}/cookies.txt"

cleanup() {
  local rc=$?
  docker rm -f "${HTTP_CTR}" "${APP_CTR}" >/dev/null 2>&1 || true
  docker network rm "${NET}" >/dev/null 2>&1 || true
  if [ -d "${WORKDIR}" ]; then
    rm -rf "${WORKDIR}" >/dev/null 2>&1 || \
      docker run --rm --label ariazero.dev=true -v "${WORKDIR}:/cleanup" --entrypoint sh "${IMAGE}" -c "rm -rf /cleanup/* /cleanup/.[!.]*" >/dev/null 2>&1 || true
    rmdir "${WORKDIR}" >/dev/null 2>&1 || true
  fi
  if [ "${BUILD_TEMP_IMAGE}" -eq 1 ]; then
    docker rmi -f "${IMAGE}" >/dev/null 2>&1 || true
  fi
  if [ "${rc}" -eq 0 ]; then
    echo "ALL SMOKE TESTS PASSED"
  else
    echo "SMOKE TEST FAILED (exit=${rc})" >&2
  fi
  exit "${rc}"
}
trap cleanup EXIT

log() {
  echo "[smoke] $*"
}

if [ "${BUILD_TEMP_IMAGE}" -eq 1 ]; then
  log "1. Building image ${IMAGE}..."
  docker build --label ariazero.dev=true -t "${IMAGE}" --build-arg "VERSION=smoke-$(date +%s)" .
else
  log "1. Using existing image ${IMAGE}"
fi

log "1b. Checking in-image dependencies and removed legacy binaries..."
docker run --rm --label ariazero.dev=true --entrypoint sh "${IMAGE}" -c '
set -eu
if ldd /usr/local/bin/aria2c | grep -q "not found"; then
  echo "FAIL: missing shared library for aria2c" >&2
  exit 1
fi
for cmd in nginx supervisord smbd; do
  if command -v "$cmd" >/dev/null 2>&1; then
    echo "FAIL: legacy binary $cmd still present" >&2
    exit 1
  fi
done
if [ -d /opt/jackett ]; then
  echo "FAIL: /opt/jackett still exists" >&2
  exit 1
fi
'

mkdir -p "${WORKDIR}/config" "${WORKDIR}/downloads" "${WORKDIR}/http"
docker network create --label ariazero.dev=true "${NET}" >/dev/null

log "1c. Starting ${APP_CTR} (PUID=${HOST_UID}, PGID=${HOST_GID}) on 127.0.0.1:${HTTP_PORT}..."
docker run -d \
  --name "${APP_CTR}" \
  --label ariazero.dev=true \
  --network "${NET}" \
  -p "127.0.0.1:${HTTP_PORT}:8080" \
  -e "PUID=${HOST_UID}" \
  -e "PGID=${HOST_GID}" \
  -e "UMASK=022" \
  -e "TZ=UTC" \
  -v "${WORKDIR}/config:/config" \
  -v "${WORKDIR}/downloads:/downloads" \
  "${IMAGE}" >/dev/null

log "Waiting for container healthcheck..."
HEALTH_STATUS=""
for _ in $(seq 1 45); do
  HEALTH_STATUS="$(docker inspect --format '{{.State.Health.Status}}' "${APP_CTR}" 2>/dev/null || echo "starting")"
  if [ "${HEALTH_STATUS}" = "healthy" ]; then
    break
  fi
  sleep 1
done
if [ "${HEALTH_STATUS}" != "healthy" ]; then
  echo "FAIL: container health=${HEALTH_STATUS}" >&2
  docker logs "${APP_CTR}" | grep -v -E 'Password:|ARIAZERO' >&2 || true
  exit 1
fi

log "2. Checking GET /api/health..."
HEALTH_JSON="$(curl -fsS "${BASE_URL}/api/health")"
echo "${HEALTH_JSON}" | grep -q '"status":"ok"'
echo "${HEALTH_JSON}" | grep -q '"aria2":"up"'
echo "${HEALTH_JSON}" | grep -q '"legacyApi":"up"'

log "3. Checking /config.js (404) and no leaked secret in HTML/JS..."
CFG_CODE="$(curl -s -o /dev/null -w '%{http_code}' "${BASE_URL}/config.js")"
if [ "${CFG_CODE}" != "404" ]; then
  echo "FAIL: expected /config.js HTTP 404, got ${CFG_CODE}" >&2
  exit 1
fi

# Read auto-generated admin password from container logs without echoing it.
ADMIN_PASS="$(docker logs "${APP_CTR}" 2>&1 | grep -E '^[[:space:]]*Password:[[:space:]]*' | head -n1 | sed 's/^[[:space:]]*Password:[[:space:]]*//' | tr -d '\r')"
if [ -z "${ADMIN_PASS}" ]; then
  echo "FAIL: could not read auto-generated password from container logs" >&2
  exit 1
fi

HTML_BODY="$(curl -fsS "${BASE_URL}/")"
if echo "${HTML_BODY}" | grep -Fq "${ADMIN_PASS}"; then
  echo "FAIL: generated password found in index.html" >&2
  exit 1
fi
if echo "${HTML_BODY}" | grep -qE "config\.js|AriaZeroServerConfig|fonts\.googleapis\.com"; then
  echo "FAIL: forbidden legacy string found in index.html" >&2
  exit 1
fi
JS_PATH="$(echo "${HTML_BODY}" | grep -oE '/assets/[^"'\'' ]+\.js' | head -n1)"
if [ -n "${JS_PATH}" ]; then
  JS_BODY="$(curl -fsS "${BASE_URL}${JS_PATH}")"
  if echo "${JS_BODY}" | grep -Fq "${ADMIN_PASS}"; then
    echo "FAIL: generated password found in JS bundle" >&2
    exit 1
  fi
fi

log "4. Checking unauthenticated /jsonrpc and /api/disk return 401..."
RPC_UNAUTH_CODE="$(curl -s -o /dev/null -w '%{http_code}' -X POST -H 'Content-Type: application/json' -H "Origin: ${BASE_URL}" -d '{"jsonrpc":"2.0","id":"1","method":"aria2.getVersion"}' "${BASE_URL}/jsonrpc")"
if [ "${RPC_UNAUTH_CODE}" != "401" ]; then
  echo "FAIL: expected unauthenticated /jsonrpc 401, got ${RPC_UNAUTH_CODE}" >&2
  exit 1
fi
DISK_UNAUTH_CODE="$(curl -s -o /dev/null -w '%{http_code}' "${BASE_URL}/api/disk")"
if [ "${DISK_UNAUTH_CODE}" != "401" ]; then
  echo "FAIL: expected unauthenticated /api/disk 401, got ${DISK_UNAUTH_CODE}" >&2
  exit 1
fi

log "5. Checking login rate limit (6 wrong attempts from isolated peer IP -> 429)..."
docker run --rm -i --label ariazero.dev=true --network "${NET}" --entrypoint python3 "${IMAGE}" - <<PY
import json, urllib.error, urllib.request
base = "http://${APP_CTR}:8080"
codes = []
for i in range(6):
    req = urllib.request.Request(
        base + "/api/auth/login",
        data=json.dumps({"username": "admin", "password": f"wrong-{i}"}).encode(),
        headers={"Content-Type": "application/json", "Origin": base},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=5) as r:
            codes.append(r.status)
    except urllib.error.HTTPError as e:
        codes.append(e.code)
        if i == 5:
            assert e.headers.get("Retry-After"), "Missing Retry-After header on 429"
print("Login failure status sequence:", codes)
assert codes[0] == 401 and codes[5] == 429, f"Unexpected rate limit sequence: {codes}"
PY

log "6. Logging in with auto-generated credentials and verifying cookie + /api/disk..."
LOGIN_HDR="${WORKDIR}/login_headers.txt"
LOGIN_CODE="$(curl -sS -D "${LOGIN_HDR}" -c "${COOKIE_JAR}" -o /dev/null -w '%{http_code}' \
  -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d "{\"username\":\"admin\",\"password\":\"${ADMIN_PASS}\"}" \
  "${BASE_URL}/api/auth/login")"
if [ "${LOGIN_CODE}" != "200" ]; then
  echo "FAIL: login failed with HTTP ${LOGIN_CODE}" >&2
  exit 1
fi
if ! grep -qi 'Set-Cookie:.*az_session=' "${LOGIN_HDR}" || ! grep -qi 'HttpOnly' "${LOGIN_HDR}" || ! grep -qi 'SameSite=Strict' "${LOGIN_HDR}"; then
  echo "FAIL: session cookie missing expected flags" >&2
  exit 1
fi
curl -fsS -b "${COOKIE_JAR}" "${BASE_URL}/api/disk" | grep -q '"free"'

log "7. Checking aria2.getVersion via /jsonrpc..."
VER_RESP="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":"ver","method":"aria2.getVersion"}' "${BASE_URL}/jsonrpc")"
echo "${VER_RESP}" | grep -q '"version"'

log "8. Downloading 5MB test file via internal HTTP server and verifying SHA-256 + owner UID..."
dd if=/dev/urandom of="${WORKDIR}/http/smoke5mb.bin" bs=1M count=5 status=none
SRC_SHA="$(sha256sum "${WORKDIR}/http/smoke5mb.bin" | awk '{print $1}')"
docker run -d --name "${HTTP_CTR}" --label ariazero.dev=true --network "${NET}" \
  -v "${WORKDIR}/http:/srv:ro" -w /srv --entrypoint python3 "${IMAGE}" -m http.server 8000 >/dev/null
sleep 1

ADD_RESP="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d "{\"jsonrpc\":\"2.0\",\"id\":\"add5m\",\"method\":\"aria2.addUri\",\"params\":[[\"http://${HTTP_CTR}:8000/smoke5mb.bin\"],{\"out\":\"smoke5mb.bin\"}]}" \
  "${BASE_URL}/jsonrpc")"

TASK_GID="$(echo "${ADD_RESP}" | docker run --rm -i --label ariazero.dev=true --entrypoint python3 "${IMAGE}" -c 'import json, sys; print(json.load(sys.stdin)["result"])')"
if [ -z "${TASK_GID}" ]; then
  echo "FAIL: aria2.addUri did not return GID: ${ADD_RESP}" >&2
  exit 1
fi

DL_DONE=0
for _ in $(seq 1 30); do
  STATUS_RESP="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
    -d "{\"jsonrpc\":\"2.0\",\"id\":\"st\",\"method\":\"aria2.tellStatus\",\"params\":[\"${TASK_GID}\"]}" \
    "${BASE_URL}/jsonrpc")"
  if echo "${STATUS_RESP}" | grep -q '"status":"complete"'; then
    DL_DONE=1
    break
  fi
  sleep 0.5
done
if [ "${DL_DONE}" -ne 1 ]; then
  echo "FAIL: 5MB download did not complete in time" >&2
  exit 1
fi

DL_FILE="${WORKDIR}/downloads/smoke5mb.bin"
if [ ! -f "${DL_FILE}" ]; then
  echo "FAIL: downloaded file missing at ${DL_FILE}" >&2
  exit 1
fi
DST_SHA="$(sha256sum "${DL_FILE}" | awk '{print $1}')"
if [ "${DST_SHA}" != "${SRC_SHA}" ]; then
  echo "FAIL: SHA-256 mismatch (${DST_SHA} != ${SRC_SHA})" >&2
  exit 1
fi
DL_UID="$(stat -c '%u' "${DL_FILE}")"
if [ "${DL_UID}" != "${HOST_UID}" ]; then
  echo "FAIL: expected file UID ${HOST_UID}, got ${DL_UID}" >&2
  exit 1
fi

log "9. Checking option sandbox guards (dir=/etc and changeGlobalOption log)..."
BAD_DIR="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d "{\"jsonrpc\":\"2.0\",\"id\":\"baddir\",\"method\":\"aria2.addUri\",\"params\":[[\"http://${HTTP_CTR}:8000/smoke5mb.bin\"],{\"dir\":\"/etc\"}]}" \
  "${BASE_URL}/jsonrpc")"
echo "${BAD_DIR}" | grep -q '"error"'

BAD_LOG="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":"badlog","method":"aria2.changeGlobalOption","params":[{"log":"/config/x"}]}' \
  "${BASE_URL}/jsonrpc")"
echo "${BAD_LOG}" | grep -q '"error"'

log "9b. Checking legacy gateway SSRF guard (400) and search rate limit (429)..."
SSRF_CODE="$(curl -s -b "${COOKIE_JAR}" -o /dev/null -w '%{http_code}' "${BASE_URL}/api/resolve-torrent?url=http://169.254.169.254/")"
if [ "${SSRF_CODE}" != "400" ]; then
  echo "FAIL: expected SSRF guard 400, got ${SSRF_CODE}" >&2
  exit 1
fi
HIT_429=0
for _ in $(seq 1 10); do
  SCODE="$(curl -s -b "${COOKIE_JAR}" -o /dev/null -w '%{http_code}' "${BASE_URL}/api/search?q=test")"
  if [ "${SCODE}" = "429" ]; then
    HIT_429=1
    break
  fi
done
if [ "${HIT_429}" -ne 1 ]; then
  echo "FAIL: expected at least one 429 from 10 rapid /api/search requests" >&2
  exit 1
fi

log "10. Checking WebSocket CSWSH protection (evil Origin -> 403)..."
SESSION_COOKIE="$(awk '$6 == "az_session" {print $7}' "${COOKIE_JAR}" | tail -n1)"
docker run --rm -i --label ariazero.dev=true --network "${NET}" \
  -e "SESSION_COOKIE=${SESSION_COOKIE}" \
  --entrypoint python3 "${IMAGE}" - <<PY
import os, socket

cookie = os.environ["SESSION_COOKIE"]
req = (
    f"GET /jsonrpc HTTP/1.1\r\n"
    f"Host: ${APP_CTR}:8080\r\n"
    f"Upgrade: websocket\r\n"
    f"Connection: Upgrade\r\n"
    f"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
    f"Sec-WebSocket-Version: 13\r\n"
    f"Origin: http://evil.example\r\n"
    f"Cookie: az_session={cookie}\r\n"
    f"\r\n"
)
with socket.create_connection(("${APP_CTR}", 8080), timeout=5) as s:
    s.sendall(req.encode())
    resp = s.recv(1024).decode("utf-8", "replace")
first_line = resp.splitlines()[0] if resp else ""
print("WS evil Origin response:", first_line)
assert "403" in first_line, f"Expected 403 Forbidden for evil Origin WS upgrade, got: {first_line}"
PY

log "11. Checking ports 6800 & 8081 are unreachable externally and bound to 127.0.0.1..."
PUBLISHED_PORTS="$(docker port "${APP_CTR}")"
if echo "${PUBLISHED_PORTS}" | grep -qE '^(6800|8081|6881)/'; then
  echo "FAIL: unexpected published internal/BT port: ${PUBLISHED_PORTS}" >&2
  exit 1
fi
docker run --rm -i --label ariazero.dev=true --network "${NET}" --entrypoint python3 "${IMAGE}" - <<PY
import socket
for port in (6800, 8081):
    s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    s.settimeout(2)
    err = s.connect_ex(("${APP_CTR}", port))
    s.close()
    assert err != 0, f"Port {port} is reachable from sibling container!"
PY
docker exec "${APP_CTR}" python3 - <<'PY'
# Hex port 6800 = 1A90, port 8081 = 1F91; 127.0.0.1 = 0100007F in /proc/net/tcp
with open("/proc/net/tcp", "r") as f:
    lines = f.read().splitlines()[1:]
found = {}
for line in lines:
    cols = line.split()
    if len(cols) < 4 or cols[3] != "0A":  # TCP_LISTEN
        continue
    ip_hex, port_hex = cols[1].split(":")
    if port_hex in ("1A90", "1F91"):
        found[port_hex] = ip_hex
        assert ip_hex == "0100007F", f"Port {port_hex} bound to {ip_hex} instead of 127.0.0.1"
assert "1A90" in found and "1F91" in found, f"Expected 6800 & 8081 listening on 127.0.0.1, got {found}"
print("Socket bind verified (127.0.0.1):", found)
PY

log "12. Checking download & history persistence across container restart..."
HIST_READY=0
for _ in $(seq 1 15); do
  if curl -fsS -b "${COOKIE_JAR}" "${BASE_URL}/api/history" | grep -q "smoke5mb.bin"; then
    HIST_READY=1
    break
  fi
  sleep 1
done
if [ "${HIST_READY}" -ne 1 ]; then
  echo "FAIL: completed smoke5mb.bin not recorded in /api/history before restart" >&2
  exit 1
fi

PAUSE_RESP="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d "{\"jsonrpc\":\"2.0\",\"id\":\"pause1\",\"method\":\"aria2.addUri\",\"params\":[[\"http://${HTTP_CTR}:8000/smoke5mb.bin\"],{\"out\":\"paused_persist.bin\",\"pause\":\"true\"}]}" \
  "${BASE_URL}/jsonrpc")"
echo "${PAUSE_RESP}" | grep -q '"result"'

docker restart -t 30 "${APP_CTR}" >/dev/null
HEALTH_AFTER=""
for _ in $(seq 1 45); do
  HEALTH_AFTER="$(docker inspect --format '{{.State.Health.Status}}' "${APP_CTR}" 2>/dev/null || echo "starting")"
  if [ "${HEALTH_AFTER}" = "healthy" ]; then
    break
  fi
  sleep 1
done
if [ "${HEALTH_AFTER}" != "healthy" ]; then
  echo "FAIL: container did not become healthy after restart (health=${HEALTH_AFTER})" >&2
  exit 1
fi

curl -fsS -b "${COOKIE_JAR}" "${BASE_URL}/api/config" | grep -q '"features"'
WAITING_AFTER="$(curl -fsS -b "${COOKIE_JAR}" -X POST -H "Origin: ${BASE_URL}" -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":"w","method":"aria2.tellWaiting","params":[0,100]}' "${BASE_URL}/jsonrpc")"
echo "${WAITING_AFTER}" | grep -q "paused_persist.bin"
curl -fsS -b "${COOKIE_JAR}" "${BASE_URL}/api/history" | grep -q "smoke5mb.bin"
