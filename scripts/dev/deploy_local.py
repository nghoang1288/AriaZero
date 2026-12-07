"""Build and deploy AriaZero to a remote Docker host over SSH."""

import argparse
import os
from pathlib import Path
import sys

import paramiko

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8")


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


def run_ssh_cmd(ssh: paramiko.SSHClient, cmd: str, password: str, check: bool = False) -> tuple[str, str]:
    """Execute a command over SSH, feeding sudo password if requested by sudo."""
    print(f"Executing: {cmd}")
    stdin, stdout, stderr = ssh.exec_command(cmd)
    if "sudo -S" in cmd:
        stdin.write(password + "\n")
        stdin.flush()
    out = stdout.read().decode("utf-8", errors="replace")
    err = stderr.read().decode("utf-8", errors="replace")
    exit_status = stdout.channel.recv_exit_status()
    if check and exit_status != 0:
        raise RuntimeError(f"Command failed with exit status {exit_status}:\n{err or out}")
    return out, err


def parse_args() -> argparse.Namespace:
    default_local_dir = str(Path(__file__).resolve().parents[2])
    parser = argparse.ArgumentParser(description="Build and deploy AriaZero to a remote Docker host via SSH.")
    parser.add_argument("--host", help="Target SSH host/IP (or set DEPLOY_HOST)")
    parser.add_argument("--user", help="SSH username (or set DEPLOY_USER)")
    parser.add_argument("--password", help="SSH password (or set DEPLOY_PASSWORD)")
    parser.add_argument("--rpc-secret", help="Aria2 RPC secret (or set ARIA2_RPC_SECRET)")
    parser.add_argument("--image", default=os.environ.get("DEPLOY_IMAGE", "illusion1208/ariazero:dev"))
    parser.add_argument("--container-name", default=os.environ.get("DEPLOY_CONTAINER", "ariazero-dev"))
    parser.add_argument("--remote-dir", default=os.environ.get("DEPLOY_REMOTE_DIR", "/tmp/ariazero_build"))
    parser.add_argument("--local-dir", default=os.environ.get("DEPLOY_LOCAL_DIR", default_local_dir))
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
    local_dir = args.local_dir
    remote_dir = args.remote_dir
    docker_cmd = args.docker_prefix

    print(f"Connecting to {hostname}...")
    ssh = paramiko.SSHClient()
    ssh.set_missing_host_key_policy(paramiko.AutoAddPolicy())
    ssh.connect(hostname, username=username, password=password, timeout=10)

    try:
        run_ssh_cmd(ssh, f"rm -rf {remote_dir} && mkdir -p {remote_dir}", password, check=True)
        sftp = ssh.open_sftp()
        skip_parts = {".git", "node_modules", "dist", "__pycache__", ".agents", ".github"}
        skip_files = {"ariazero_history.db", ".gitignore", ".env"}

        for root, _, files in os.walk(local_dir):
            rel_path = os.path.relpath(root, local_dir).replace("\\", "/")
            if any(part in skip_parts for part in rel_path.split("/")):
                continue

            rem_path = remote_dir if rel_path == "." else f"{remote_dir}/{rel_path}"
            if rel_path != ".":
                try:
                    sftp.mkdir(rem_path)
                except IOError:
                    pass

            for file in files:
                if file in skip_files:
                    continue
                local_file = os.path.join(root, file)
                remote_file = f"{rem_path}/{file}"
                sftp.put(local_file, remote_file)
        sftp.close()

        out, _ = run_ssh_cmd(ssh, f"{docker_cmd} build -t {args.image} {remote_dir}", password, check=True)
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
        out, _ = run_ssh_cmd(ssh, run_cmd, password, check=True)
        print(f"Container started: {out.strip()}")
    finally:
        ssh.close()


if __name__ == "__main__":
    main()
