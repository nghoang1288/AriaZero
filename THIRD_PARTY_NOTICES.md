# Third-Party Notices

AriaZero's original source code (Go server, WebUI, helper APIs, and container scripts) is licensed under the MIT License (see [LICENSE](./LICENSE)).

This container image bundles or interacts with the following third-party software components:

## 1. aria2-zero (`aria2c`)
- **Upstream project:** https://github.com/zeromake/aria2-zero (fork of https://github.com/aria2/aria2)
- **Bundled versions & SHA-256 digests:**
  - `linux/amd64`: `v2026.06.10-release.1` (`aria2-linux-x86_64.zip`, SHA-256 `5f5e5a6c37f62f756f7064f281a93c62728556eb88705da27d3c340ee23877b4`, dynamically linked against glibc and Debian runtime libraries)
  - `linux/arm64`: `v2025.04.06-release.1` (`aria2-linux-arm64-v8a.zip`, SHA-256 `a1839a678ceced073deaef8ced518cc671be4d073f29c014e768f0a8ab71aad1`, statically linked)
- **Version discrepancy note:** `zeromake/aria2-zero` `v2026.06.10-release.1` does not provide a `linux/arm64` release asset, so `linux/arm64` builds intentionally pin the latest upstream release with Linux arm64 support (`v2025.04.06-release.1`).
- **License:** GNU General Public License v2.0 or later (`GPL-2.0-or-later`) with the OpenSSL linking exception (as distributed by aria2 / aria2-zero).
- **Integration boundary:** `aria2c` is executed as a separate OS process (`127.0.0.1:6800`) and communicated with strictly over its JSON-RPC interface; no GPL source code is linked into AriaZero's Go or Python code.

## 2. Jackett *(optional external container)*
- **Upstream project:** https://github.com/Jackett/Jackett
- **Packaging:** Removed from the AriaZero image in v1.0 Phase 3; run optionally as a separate container via `docker compose --profile search up -d`.
- **License:** GNU General Public License v2.0 (`GPL-2.0`).
- **Integration boundary:** Accessed over HTTP via `JACKETT_URL` and `JACKETT_API_KEY`.

## 3. System, Go & WebUI Dependencies
- **Runtime base & packages:** Debian (`debian:trixie-slim`), `ca-certificates`, `tzdata`, `tini` (`MIT`), `gosu` (`Apache-2.0`), `python3` (`PSF-2.0`), `libexpat1`, `zlib1g`, `libsqlite3-0`, `libstdc++6`, `libgcc-s1`.
- **Go modules (`server/go.mod`):**
  - `github.com/coder/websocket` (`ISC`)
  - `golang.org/x/crypto` (`BSD-3-Clause`)
  - `golang.org/x/time` (`BSD-3-Clause`)
  - `modernc.org/sqlite` (`BSD-3-Clause`)
- **WebUI npm packages:** React (`MIT`), Lucide Icons (`ISC`), Framer Motion (`MIT`), Tailwind CSS (`MIT`), Vite (`MIT`) — see `webui/package.json` and `webui/package-lock.json`.
