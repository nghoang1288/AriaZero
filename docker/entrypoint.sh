#!/bin/sh
set -eu

PUID="${PUID:-1000}"
PGID="${PGID:-1000}"
UMASK="${UMASK:-022}"
CONFIG_DIR="${ARIAZERO_CONFIG_DIR:-/config}"
DOWNLOAD_DIR="${ARIAZERO_DOWNLOAD_DIR:-/downloads}"
ALLOW_RO_DOWNLOADS="${ARIAZERO_ALLOW_RO_DOWNLOADS:-false}"

case "$PUID" in
    ''|*[!0-9]*) echo "ERROR: PUID must be a non-negative integer, got '$PUID'." >&2; exit 1 ;;
esac
case "$PGID" in
    ''|*[!0-9]*) echo "ERROR: PGID must be a non-negative integer, got '$PGID'." >&2; exit 1 ;;
esac

mkdir -p "$CONFIG_DIR"
[ -d "$DOWNLOAD_DIR" ] || mkdir -p "$DOWNLOAD_DIR"

if [ "$#" -eq 0 ]; then
    set -- /usr/local/bin/ariazero-server serve
fi

if [ "$PUID" -eq 0 ]; then
    echo "WARN: PUID=0 — running ariazero-server as root is not recommended." >&2
    if [ "$ALLOW_RO_DOWNLOADS" = "true" ]; then
        echo "WARN: ARIAZERO_ALLOW_RO_DOWNLOADS=true — skipping write check on ${DOWNLOAD_DIR}" >&2
    elif ! test -w "$DOWNLOAD_DIR"; then
        echo "ERROR: ${DOWNLOAD_DIR} is not writable." >&2
        echo "Hint: check mount permissions or read-only flags on the host volume." >&2
        exit 1
    fi
    umask "$UMASK"
    exec "$@"
fi

if ! getent group "$PGID" >/dev/null 2>&1; then
    if getent group ariazero >/dev/null 2>&1; then
        groupmod -g "$PGID" ariazero
    else
        groupadd -g "$PGID" ariazero
    fi
fi

if ! getent passwd "$PUID" >/dev/null 2>&1; then
    if id -u ariazero >/dev/null 2>&1; then
        usermod -u "$PUID" -g "$PGID" ariazero
    else
        useradd -M -u "$PUID" -g "$PGID" -s /usr/sbin/nologin -d "$CONFIG_DIR" ariazero
    fi
fi

chown -R "${PUID}:${PGID}" "$CONFIG_DIR"

if [ "$ALLOW_RO_DOWNLOADS" = "true" ]; then
    echo "WARN: ARIAZERO_ALLOW_RO_DOWNLOADS=true — skipping write check on ${DOWNLOAD_DIR}" >&2
elif ! gosu "${PUID}:${PGID}" test -w "$DOWNLOAD_DIR"; then
    echo "ERROR: ${DOWNLOAD_DIR} is not writable by UID=${PUID} GID=${PGID}." >&2
    echo "Hint: fix ownership on the host directory with: sudo chown -R ${PUID}:${PGID} /path/to/downloads" >&2
    echo "      (or set PUID/PGID to match the existing owner of that directory)." >&2
    exit 1
fi

export HOME="$CONFIG_DIR"
umask "$UMASK"
exec gosu "${PUID}:${PGID}" "$@"
