"""Exercise server enrollment and explicit LAN in disposable Linux CI as a non-root user."""
from contextlib import contextmanager
import re
import fcntl
import pty
import select
import ssl
import urllib.request
import urllib.error
import http.client
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import time

token = os.urandom(16).hex()
authority = "untrusted.invalid:7443"
remote = {"Host": authority, "Origin": "https://" + authority, "X-Forwarded-For": "192.0.2.2"}


@contextmanager
def host(exe, direct=False):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    command = [exe, "up", "--port", str(port), "--web-dir", str(tmp)]
    if direct:
        command += ["--direct", "--token", token]

    def request(path, headers=remote, method="GET", cookie=False):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=3)
        try:
            conn.request(method, path, headers=headers)
            response = conn.getresponse()
            if cookie:
                return response.status, response.read(), response.getheader("Set-Cookie")
            return response.status, response.read()
        finally:
            conn.close()

    proc = subprocess.Popen(command, env=env, stdout=subprocess.DEVNULL)
    try:
        for _ in range(80):
            if proc.poll() is not None:
                raise RuntimeError("Host exited")
            try:
                request("/", {})
                break
            except ConnectionRefusedError:
                time.sleep(0.05)
        else:
            raise RuntimeError("Host did not start")
        yield request
    finally:
        proc.terminate()
        proc.wait(timeout=10)


def reject_direct(exe):
    proc = subprocess.run([exe, "up", "--direct", "--token", token], env=env,
                          capture_output=True, timeout=5)
    assert proc.returncode == 1 and b"Failed to initialize" in proc.stderr


def check_closed(request):
    assert request("/api/status", {})[0] == 403
    key = (tmp / "tailremote/local.key").read_text().strip()
    code, raw = request("/api/status", {"X-TailRemote-Local": key})
    assert code == 200
    if marker.exists():
        assert "direct" not in json.loads(raw)
        assert request("/", {"X-TailRemote-Local": key})[0] == 403
        assert request("/api/peers", {"X-TailRemote-Local": key})[0] == 403
    assert request("/api/status", dict(remote, **{"X-TailRemote-Local": key}))[0] == 403
    assert request("/")[0] == 403
    assert request("/api/managed/begin", remote, "POST")[0] == 403
    assert request("/t/" + token, {})[0] == 403


def check_lan(exe):
    with host(exe, direct=True) as request:
        with (state / "server.lock").open("r+") as lock:
            try:
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            except BlockingIOError:
                pass
            else:
                raise AssertionError("registration possible during LAN session")
        assert request("/api/status", {})[0] == 401
        code, _, cookie = request("/t/" + token, {}, cookie=True)
        assert code == 302 and "HttpOnly" in cookie
        assert request("/api/status", {"Cookie": cookie.split(";")[0]})[0] == 200


def live_check(server, admin):
    tls = ssl.create_default_context(cafile=env["SSL_CERT_FILE"])
    session = {}

    def api(path, body=None, method="POST"):
        req = urllib.request.Request(server + "/api/" + path,
                                     json.dumps(body).encode() if body is not None else None,
                                     {"Content-Type": "application/json", "Origin": server, **session}, method=method)
        with urllib.request.urlopen(req, context=tls, timeout=5) as response:
            if "Set-Cookie" in response.headers:
                session["Cookie"] = response.headers["Set-Cookie"].split(";")[0]
            return json.load(response)

    def console(*args, prompts=()):
        master, slave = pty.openpty()
        try:
            with subprocess.Popen([admin, *args], env=env, stdin=slave, stdout=slave, stderr=slave) as proc:
                try:
                    output = b""
                    for prompt, answer in prompts:
                        while prompt.encode() not in output:
                            if not select.select([master], [], [], 10)[0]:
                                raise RuntimeError("Missing CLI prompt: " + prompt)
                            output += os.read(master, 4096)
                        # Allow ReadPassword to turn off echo before writing.
                        time.sleep(.05)
                        if callable(answer):
                            answer()
                        else:
                            os.write(master, answer.encode() + b"\n")
                        output = b""
                    assert proc.wait(timeout=10) == 0
                finally:
                    if proc.poll() is None:
                        proc.kill()
        finally:
            os.close(slave)
            os.close(master)

    api("v1/auth", {"secret": "001234"})
    invitation = api("v2/invitations")["token"]
    assert re.fullmatch("tr1_[A-Za-z0-9_-]{43}", invitation)
    console("-name", "Linux test", "register",
            prompts=[("ссылка из портала:", server + "/#enroll=" + invitation),
                     ("для отмены):", "003421"), ("Повторите PIN:", "003421")])
    assert marker.read_text() == "server-v2"
    assert invitation not in (state / "server-v2").read_text()
    reject_direct(exe)
    devices = api("v2/devices", method="GET")["devices"]
    assert len(devices) == 1
    device = devices[0]
    assert device["platform"] == "linux" and device["pinSet"] and device["mode"] == "server"
    public_id = device["publicId"]

    def approve():
        path = "v2/access-requests"
        for _ in range(50):
            try:
                grant = api(path, {"publicId": public_id, "signalingVersion": 1, "policy": "auto",
                                   "probe": True, "commands": ["status", "start", "offer", "answer", "end"]})
                break
            except urllib.error.HTTPError as error:
                if json.load(error)["code"] != "host_offline":
                    raise
                time.sleep(.1)
        else:
            raise RuntimeError("Host did not connect for the PIN probe")
        approved = api(path + "/" + grant["id"], {"pin": "003421", "tabKey": grant["tabKey"]})
        assert approved["probe"] and not approved.get("ticket")

    console("enable", prompts=[(server + "/#probe=" + public_id, approve), ("введите ДА:", "ДА")])
    reject_direct(exe)
    with host(exe) as request:
        check_closed(request)
        for _ in range(100):
            if api("v2/devices/" + public_id, method="GET")["state"] == "online":
                break
            time.sleep(.1)
        else:
            raise RuntimeError("Host did not reach online via WSS")
    console("disable")
    assert not marker.exists() and not (state / "server-v2").exists()
    assert api("v2/devices/" + public_id, method="GET")["revoked"]
    check_lan(exe)
    print("Linux CLI invitation, PIN, WSS, managed isolation, revocation and explicit LAN OK")


if len(sys.argv) != 3:
    raise SystemExit("usage: boundary.py <without-module/tailremote> <with-module/tailremote>")
if os.geteuid() == 0 or shutil.which("tailscale") or not Path("/.dockerenv").exists():
    raise SystemExit("Run in a disposable Docker container without Tailscale as a non-root user")

with tempfile.TemporaryDirectory() as directory:
    tmp = Path(directory)
    env = dict(os.environ, XDG_CONFIG_HOME=directory, XDG_RUNTIME_DIR=directory, HOME=directory, PATH="/usr/bin:/bin")
    env.pop("TAILREMOTE_SETTINGS_PATH", None)
    (tmp / "index.html").write_text("<script>viewer()</script>")
    state = tmp / "tailremote/address-book-host"
    state.mkdir(parents=True, mode=0o700)
    marker = state / "managed"
    exe = tmp / "host-test"
    for binary in sys.argv[1:]:
        shutil.copy(binary, exe)
        assert "tailscale" not in subprocess.check_output([exe, "--help"], env=env, text=True).lower()
        marker.write_text("server-v2")
        reject_direct(exe)
        with host(exe) as request:
            check_closed(request)
        marker.unlink()
        with host(exe) as request:
            check_closed(request)
        check_lan(exe)
        print("Linux host without module or library fails closed, explicit LAN OK", binary)

    real = Path(sys.argv[-1]).with_name("libtrbook.so")
    shutil.copy(real, tmp)
    marker.write_text("server-v2")
    (state / "server-v2").write_text("{}")
    with host(exe) as request:
        check_closed(request)
    reject_direct(exe)
    (state / "server-v2").unlink()
    marker.unlink()
    if os.getenv("TRBOOK_TEST_URL"):
        live_check(os.environ["TRBOOK_TEST_URL"], real.with_name("trbook-admin"))
