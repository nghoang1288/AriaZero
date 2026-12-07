"""Pull and redeploy an existing AriaZero Docker image on a remote host over SSH."""

import argparse
import os
from pathlib import Path
import sys

import paramiko


def load_dotenv(env_path: Path) -> None:
    """Load simple KEY=VALUE pairs from a .env file without overriding existing env vars."""
    if not env_path.is_file():
        return
    for raw_line in env_path.read_text(encoding="utf-8").splitlines():
        line = raw_line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        key = key.strip()
        value = value.strip().strip('"').strip("'")
        if key and key not in os.environ:
            os.environ[key] = value


def require_value(cli_val: str | None, env_name: str) -> str:
    """Return a CLI or environment value or exit with a clear error."""
    value = (cli_val if cli_val is not None else os.environ.get(env_name, "")).strip()
    if not value:
        print(f"Error: missing required setting '{env_name}' (pass via CLI flag or env).", file=sys.stderr)
        sys.exit(2)
    return value


def run_ssh_cmd(ssh: paramiko.SSHClient, cmd: str, password: str) -> tuple[str, str]:
    """Execute a command over SSH, feeding sudo password if requested by sudo."""
    print(f"Executing: {cmd}")
    stdin, stdout, stderr = ssh.exec_command(cmd)
    if "sudo -S" in cmd:
        stdin.write(password + "\n")
        stdin.flush()
    out = stdout.read().decode("utf-8", errors="ignore")
    err = stderr.read().decode("utf-8", errors="ignore")
    return out, err


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Pull and restart AriaZero container via SSH.")
    parser.add_argument("--host", help="Target SSH host/IP (or set DEPLOY_HOST)")
    parser.add_argument("--user", help="SSH username (or set DEPLOY_USER)")
    parser.add_argument("--password", help="SSH password (or set DEPLOY_PASSWORD)")
    parser.add_argument("--rpc-secret", help="Aria2 RPC secret (or set ARIA2_RPC_SECRET)")
    parser.add_argument("--image", default=os.environ.get("DEPLOY_IMAGE", "illusion1208/ariazero:dev"))
    parser.add_argument("--container-name", default=os.environ.get("DEPLOY_CONTAINER", "ariazero-dev"))
    parser.add_argument("--config-dir", default=os.environ.get("DEPLOY_CONFIG_DIR", ""))
    parser.add_argument("--downloads-dir", default=os.environ.get("DEPLOY_DOWNLOADS_DIR", ""))
    parser.add_argument("--http-port", default=os.environ.get("DEPLOY_HTTP_PORT", "26980"))
    parser.add_argument("--docker-prefix", default=os.environ.get("DEPLOY_DOCKER_CMD", "docker"))
    return parser.parse_args()


def main() -> None:
    load_dotenv(Path(__file__).resolve().parent / ".env")
    args = parse_args()

    hostname = require_value(args.host, "DEPLOY_HOST")
    username = require_value(args.user, "DEPLOY_USER")
    password = require_value(args.password, "DEPLOY_PASSWORD")
    rpc_secret = (args.rpc_secret if args.rpc_secret is not None else os.environ.get("ARIA2_RPC_SECRET", "")).strip()
    config_dir = require_value(args.config_dir or None, "DEPLOY_CONFIG_DIR")
    downloads_dir = require_value(args.downloads_dir or None, "DEPLOY_DOWNLOADS_DIR")
    docker_cmd = args.docker_prefix

    print(f"Connecting to {hostname}...")
    ssh = paramiko.SSHClient()
    ssh.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    ssh.connect(hostname, username=username, password=password, timeout=10)

    try:
        out, _ = run_ssh_cmd(ssh, f"{docker_cmd} pull {args.image}", password)
        print(out)

        out, _ = run_ssh_cmd(
            ssh,
            f"{docker_cmd} ps -a --filter name=^{args.container_name}$ --format '{{{{.ID}}}}'",
            password,
        )
        for cid in [line.strip() for line in out.splitlines() if line.strip() and not line.startswith("[sudo]")]:
            run_ssh_cmd(ssh, f"{docker_cmd} stop {cid}", password)
            run_ssh_cmd(ssh, f"{docker_cmd} rm {cid}", password)

        secret_flag = f"-e ARIA2_RPC_SECRET={rpc_secret} " if rpc_secret else ""
        run_cmd = (
            f"{docker_cmd} run -d "
            f"--name {args.container_name} "
            f"-p {args.http_port}:80 "
            f"-v {config_dir}:/config "
            f"-v {downloads_dir}:/downloads "
            f"{secret_flag}"
            "--restart unless-stopped "
            f"{args.image}"
        )
        out, err = run_ssh_cmd(ssh, run_cmd, password)
        if err.strip():
            print(f"Stderr output: {err}")
        print(f"Container started: {out.strip()}")
    finally:
        ssh.close()


if __name__ == "__main__":
    main()
