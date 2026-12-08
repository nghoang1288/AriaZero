# AriaZero v1.0 — Production Deployment Runbook (`sv222`)

> **CRITICAL RULE:** Do **NOT** run any production command in this runbook until the repository owner explicitly says **`deploy`**.
> Run one step at a time and report the output of each step before proceeding to the next.

---

## 1. Current Production Environment Summary (`sv222` / `ai-docker`)

From [CURRENT_STATE.md §10](./CURRENT_STATE.md#10-m%C3%B4i-tr%C6%B0%E1%BB%9Dng-devtest-tr%C3%AAn-sv222-b%C6%B0%E1%BB%9Bc-0):

- **Current production container:** `ariazero` (`illusion1208/ariazero:latest`, running as `root`).
- **Mounts:**
  - `/home/illusion88/aria2/config` -> `/config`
  - `/home/illusion88/aria2/downloads` -> `/downloads` (CIFS share `//192.168.50.123/downloads`, already mounted with `1000:1000`)
- **Published ports (v0.x):** `16980:80`, `16800:6800`, `445:445`, `6881:6881/tcp+udp`.
- **Jellyfin container (`jellyfin`):** `jellyfin/jellyfin:latest`, `User=1000:101`, `TZ=Asia/Ho_Chi_Minh`, mounts `/home/illusion88/aria2/downloads -> /media/ariazero-downloads`.

---

## 2. Pre-Deployment Confirmations Required from Owner

Confirm every item below before touching `ariazero`:

1. **`PUID` / `PGID` / `UMASK`:**
   - Recommended: `PUID=1000`, `PGID=1000`, `UMASK=022` (matches UID `1000` of Jellyfin and existing `1000:1000` ownership of the CIFS `/downloads` mount).
   - **Verified during Phase 3 migration test:** `/home/illusion88/aria2/config` currently contains `root:root` files (`aria2.session`, `ariazero.db`, `jackett/DataProtection/key-*.xml` `0600`), so Step 5 (`sudo chown -R 1000:1000 /home/illusion88/aria2/config`) is required once. Check whether `sudo` on `/home/illusion88/aria2/downloads` (CIFS mount) is needed or should be skipped because CIFS options already set `uid=1000,gid=1000`.
2. **Direct RPC port `16800`:**
   - Are any browser extensions, mobile apps, or external scripts connecting directly to `:16800`?
   - If **No** (recommended): remove `16800:6800` completely.
   - If **Yes**: publish `16800:6800`, set `ARIA2_RPC_EXPOSE=true`, and provide a new `ARIA2_RPC_SECRET` in `.env` (never reuse secrets previously committed in git history).
3. **Samba port `445` removal:**
   - Any LAN clients mapping `\\192.168.50.222\downloads` will lose Samba access from the container; downloads remain available via NAS `//192.168.50.123/downloads` or host-level Samba if configured separately.
4. **Jackett (`--profile search`):**
   - Existing Jackett config is at `/home/illusion88/aria2/config/jackett` with `"BasePathOverride": "/jackett"`.
   - When starting the separate `jackett` container (`./jackett:/config` or copied `/home/illusion88/aria2/jackett`), either keep `BasePathOverride=/jackett` and set `JACKETT_URL=http://jackett:9117/jackett`, or remove `BasePathOverride` and use `JACKETT_URL=http://jackett:9117`.
   - Remember to set an admin password in Jackett UI (`:9117`).
5. **Compose file & secrets review:**
   - Present the exact `~/ariazero/docker-compose.yml` (without printing secret values) to the owner for explicit approval before Step 7.

---

## 3. Target `~/ariazero/docker-compose.yml` Template (For Approval)

```yaml
services:
  ariazero:
    container_name: ariazero
    image: illusion1208/ariazero:1.0.0-rc.1 # update to released version tag
    ports:
      - "16980:8080"
      - "6881:6881"
      - "6881:6881/udp"
    environment:
      - PUID=1000
      - PGID=1000
      - UMASK=022
      - TZ=Asia/Ho_Chi_Minh
      - JACKETT_URL=http://jackett:9117/jackett
      - JACKETT_PUBLIC_URL=http://192.168.50.222:9117/jackett
    env_file:
      - .env # holds ARIAZERO_PASSWORD, JACKETT_API_KEY, OMDB_API_KEY (chmod 600)
    volumes:
      - /home/illusion88/aria2/config:/config
      - /home/illusion88/aria2/downloads:/downloads
    stop_grace_period: 30s
    restart: unless-stopped

  jackett:
    container_name: ariazero-jackett
    image: lscr.io/linuxserver/jackett:latest
    profiles: ["search"]
    environment:
      - PUID=1000
      - PGID=1000
      - TZ=Asia/Ho_Chi_Minh
    volumes:
      - /home/illusion88/aria2/jackett:/config
    ports:
      - "9117:9117"
    restart: unless-stopped
```

---

## 4. Production Cutover Procedure (Execute Only After `"deploy"`)

### Step 1 — Inspect & Save v0.x Container Configuration
```bash
mkdir -p ~/ariazero-backup ~/ariazero
DATE_TAG="$(date +%Y%m%d-%H%M%S)"
docker inspect ariazero > ~/ariazero-backup/v0-inspect-${DATE_TAG}.json
chmod 600 ~/ariazero-backup/v0-inspect-${DATE_TAG}.json
```

### Step 2 — Tag Current v0.x Image for Rollback
```bash
PROD_IMG_ID="$(docker inspect --format '{{.Image}}' ariazero)"
docker tag "$PROD_IMG_ID" ariazero:v0-rollback
```

### Step 3 — Stop Production Container *(Downtime Starts Here)*
```bash
docker stop -t 30 ariazero
```

### Step 4 — Back Up Production Config
```bash
tar czf ~/ariazero-backup/config-${DATE_TAG}.tgz -C /home/illusion88/aria2/config .
chmod 600 ~/ariazero-backup/config-${DATE_TAG}.tgz
```

### Step 5 — Fix Ownership & Separate Jackett Data
```bash
sudo chown -R 1000:1000 /home/illusion88/aria2/config
# Note: /home/illusion88/aria2/downloads is a CIFS mount already mapped to 1000:1000.
# Move or copy Jackett state to its dedicated volume:
if [ -d /home/illusion88/aria2/config/jackett ] && [ ! -d /home/illusion88/aria2/jackett ]; then
  mv /home/illusion88/aria2/config/jackett /home/illusion88/aria2/jackett
fi
```

### Step 6 — Rename Old Container (Keep for Fast Rollback)
```bash
docker rename ariazero ariazero-v0
```

### Step 7 — Start AriaZero v1.0 Stack
After owner approves `~/ariazero/docker-compose.yml` and `~/ariazero/.env` (`chmod 600`):
```bash
cd ~/ariazero
docker compose --profile search up -d
```

### Step 8 — Post-Deploy Verification Checklist
Run and verify each check sequentially:
1. `curl -fsS http://127.0.0.1:16980/api/health` -> `{"status":"ok","aria2":"up","legacyApi":"up"}`.
2. Log in via `http://192.168.50.222:16980` (check `docker logs ariazero` for initial password if auto-generated).
3. Confirm existing `aria2.conf` settings, `aria2.session` tasks, and SQLite download history match pre-upgrade state.
4. Confirm Torrent Search works against external `ariazero-jackett` (`:9117`), and set Jackett admin password.
5. Download a small test file: verify Jellyfin library refresh fires (if configured) and new files on `/home/illusion88/aria2/downloads` are owned by `1000:1000` (`stat`).
6. Test `/api/resolve-media-dir` folder creation structure for a sample TV/Movie title.

---

## 5. Rollback Procedure (If Any Check in Step 8 Fails)

```bash
cd ~/ariazero
docker compose --profile search down

# Restore /home/illusion88/aria2/config from Step 4 backup (adjust DATE_TAG)
rm -rf /home/illusion88/aria2/config/*
tar xzf ~/ariazero-backup/config-<DATE_TAG>.tgz -C /home/illusion88/aria2/config

docker rename ariazero-v0 ariazero
docker start ariazero
```

Keep `ariazero-v0`, `ariazero:v0-rollback`, and `~/ariazero-backup/*` for at least **7 days** before cleanup by the repository owner.
