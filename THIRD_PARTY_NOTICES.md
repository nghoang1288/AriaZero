# Third-Party Notices

AriaZero's original source code (WebUI, helper APIs, and container scripts) is licensed under the MIT License (see [LICENSE](./LICENSE)).

This container image bundles or interacts with the following third-party software components:

## 1. aria2-zero (aria2c)
- **Upstream project:** https://github.com/zeromake/aria2-zero (fork of https://github.com/aria2/aria2)
- **Bundled versions (Phase 1):**
  - `linux/amd64`: `v2026.06.10-release.1`
  - `linux/arm64`: `v2025.04.06-release.1`
- **License:** GNU General Public License v2.0 or later (`GPL-2.0-or-later`) with the OpenSSL linking exception (as distributed by aria2 / aria2-zero).
- **Integration boundary:** `aria2c` is executed as a separate OS process and communicated with strictly over its JSON-RPC interface; no GPL source code is linked into AriaZero's own code.

## 2. Jackett *(bundled during Phase 1; scheduled for separation in Phase 3)*
- **Upstream project:** https://github.com/Jackett/Jackett
- **License:** GNU General Public License v2.0 (`GPL-2.0`).
- **Integration boundary:** Runs as an independent process accessed over HTTP.

## 3. System & WebUI Dependencies
- **Runtime base & packages:** Debian (`trixie-slim`), `nginx-light`, `supervisor`, `python3-minimal`, `ca-certificates`, `procps`, `libicu76`.
- **WebUI npm packages:** React (`MIT`), Lucide Icons (`ISC`), Framer Motion (`MIT`), Tailwind CSS (`MIT`), Vite (`MIT`) — see `webui/package.json` and `webui/package-lock.json`.
