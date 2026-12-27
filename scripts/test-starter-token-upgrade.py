"""Exercise an existing Laravel bearer token across a real Starter upgrade."""
import base64
from contextlib import contextmanager
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import socket
import subprocess
import tempfile
import time

from fixture_env import fixture_environment
from upgrade_database import SQLite

ROOT = Path(__file__).resolve().parents[1]
BASE = "49a7d9cb680f4b068653c48ae0773616dc0edc15"
CLIENT = ROOT / "ui/dist/react"
HOST = "127.0.0.1"
NAME = "Starter upgrade"
SCOPES = ["profile:read"]


def build(source, binary):
    env = fixture_environment()
    subprocess.run([os.environ.get("GO", "go"), "-C", "examples/starter", "build",
                    "-mod=readonly", "-buildvcs=false", "-o", binary, "."],
                   cwd=source, env=env, check=True)


def installation(directory, db):
    with socket.socket() as reservation:
        reservation.bind((HOST, 0))
        port = str(reservation.getsockname()[1])
    # Use one application key, origin and isolated database across both starts.
    # No dotenv files, caller database settings or browser cookies participate.
    return dict(
        PATH=os.environ["PATH"], HOME=str(directory), APP_BASE_PATH=str(directory),
        APP_ENV="testing", TZ="UTC", APP_URL=f"http://{HOST}:{port}", SERVER_HOST=HOST, SERVER_PORT=port,
        APP_KEY="base64:" + base64.b64encode(secrets.token_bytes(32)).decode(),
        DATABASE_URL=db.url, BCRYPT_ROUNDS="4", LOG_CHANNEL="stderr",
        FLINT_CLIENT_DIR=str(CLIENT), FLINT_INDEPENDENT_AUTH="true",
        FLINT_ACCESS="true", FLINT_DEMO_API_TOKENS="true", FLINT_DEMO_CATALOG="true",
    )


def exchange(port, method, path, token=None, data=None):
    headers = {"Accept": "application/json"}
    if token:
        headers["Authorization"] = "Bearer " + token
    body = None
    if data is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(data).encode()
    connection = http.client.HTTPConnection(HOST, port, timeout=5)
    try:
        connection.request(method, path, body=body, headers=headers)
        response = connection.getresponse()
        return response.status, response.read()
    finally:
        connection.close()


def request(port, method, path, expected, **kwargs):
    # Never include HTTP bodies, authorization headers or credentials in diagnostics.
    try:
        status, body = exchange(port, method, path, **kwargs)
        if status != expected:
            raise SystemExit(f"{method} {path}: expected {expected}, got {status}")
        print(f"  {method} {path}: {status}", flush=True)
        if status in (200, 201):
            return json.loads(body)
    except (ValueError, OSError, http.client.HTTPException):
        raise SystemExit(f"{method} {path}: HTTP or JSON error") from None


@contextmanager
def serve(binary, env):
    port = int(env["SERVER_PORT"])
    with subprocess.Popen([binary, "serve"], env=env, cwd=env["APP_BASE_PATH"],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as process:
        try:
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    raise SystemExit(f"{binary.name} exited before readiness ({process.returncode})")
                try:
                    if exchange(port, "GET", "/healthz")[0] == 204:
                        break
                except OSError:
                    pass
                time.sleep(0.1)
            else:
                raise SystemExit(f"{binary.name} did not become ready")
            yield port
        finally:
            if process.poll() is None:
                process.terminate()
            try:
                status = process.wait(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                raise SystemExit(f"{binary.name} did not shut down") from None
        if status != 0:
            raise SystemExit(f"{binary.name} exited with status {status}")


def migrate(binary, env, db, *, previous):
    def run(*args):
        subprocess.run([binary, *args, "--force"], env=env, cwd=env["APP_BASE_PATH"],
                       check=True, timeout=60, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    run("migrate")
    if previous:
        run("db:seed", "demo")
    count = db.sql("SELECT count(*) FROM sqlite_master WHERE type='table' AND name='flint_admin_tokens'")
    if count != ("0" if previous else "1"):
        raise SystemExit(f"{binary.name}: unexpected independent token schema")


def profile(port, token, email, record):
    result = request(port, "GET", "/api/me", 200, token=token)
    user, metadata = result["user"], result["token"]
    if user["email"] != email or metadata["name"] != NAME or metadata["scopes"] != SCOPES:
        raise SystemExit("Unexpected Laravel token owner, name or scopes")
    for key in ("id", "created_at", "expires_at"):
        if metadata[key] != record[key]:
            raise SystemExit(f"Laravel token {key} changed")
    request(port, "GET", "/api/products", 403, token=token)
    return user["id"]


def upgrade(work):
    if not (CLIENT / "flint-manifest.json").is_file():
        raise SystemExit("Run make ui-build first to prepare the shared React client")
    previous, app = work / "previous", work / "app"
    previous.mkdir()
    app.mkdir()
    old, new = work / "starter-before", work / "starter-after"
    print(f"Building Starter from {BASE} and the candidate working tree", flush=True)
    archive = work / "previous.tar"
    subprocess.run(["git", "--no-replace-objects", "archive", "--output", archive, BASE], check=True, cwd=ROOT)
    subprocess.run(["tar", "-xf", archive, "-C", previous], check=True)
    build(previous, old)
    build(ROOT, new)
    # Read the archived seeder's public development fixture in memory.
    seeder = (previous / "examples/starter/database/seeders/seeders.go").read_text()
    credentials = dict(re.findall(r'^const Demo(Email|Password) = "([^"]+)"$', seeder, re.M))
    db = SQLite(app)
    env = installation(app, db)
    print("Previous Starter (fresh SQLite)", flush=True)
    migrate(old, env, db, previous=True)
    with serve(old, env) as port:
        issued = request(port, "POST", "/api/tokens", 201, data={
            "email": credentials["Email"], "password": credentials["Password"], "name": NAME, "scopes": SCOPES,
        })
        token, record = issued["token"], issued["record"]
        if not token or not record["id"] or not record["expires_at"]:
            raise SystemExit("Missing bearer token or token metadata")
        owner = profile(port, token, credentials["Email"], record)
    print("Candidate Starter (existing SQLite, migration only)", flush=True)
    migrate(new, env, db, previous=False)
    with serve(new, env) as port:
        if profile(port, token, credentials["Email"], record) != owner:
            raise SystemExit("Laravel token changed owner during upgrade")
        request(port, "GET", "/api/catalog/sellers", 401, token=token)
        request(port, "DELETE", "/api/tokens/current", 204, token=token)
        request(port, "GET", "/api/me", 401, token=token)
    print("PASS Starter kept the original Laravel token and revoked it after upgrade")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="flint-starter-token-upgrade.") as folder:
        upgrade(Path(folder).resolve())
