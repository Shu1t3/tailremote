"""Run as UID 0 (test Tailscale proxy) in isolated Linux CI with a disposable HOME and no published ports."""
from contextlib import contextmanager
import base64
import pty
import select
import ssl
import urllib.request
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

authority = "pc.example.ts.net:7443"
remote = {"Host": authority, "Origin": "https://" + authority, "X-Forwarded-For": "100.64.0.2"}


@contextmanager
def host(exe, direct=False):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    command = [exe, "up", "--no-serve", "--port", str(port), "--web-dir", str(tmp)]
    if direct:
        command += ["--direct", "--token", "0123456789abcdef0123456789abcdef"]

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
        yield request
    finally:
        proc.terminate()
        proc.wait(timeout=10)


def live_check(server, admin):
    # Exercise hidden terminal input. Never touch the operator's profile.
    tls = ssl.create_default_context(cafile=env["SSL_CERT_FILE"])
    session = {}

    def post(path, body):
        req = urllib.request.Request(server + "/api/v1/" + path, json.dumps(body).encode(),
                                     {"Content-Type": "application/json", "Origin": server, **session})
        with urllib.request.urlopen(req, context=tls, timeout=5) as response:
            if "Set-Cookie" in response.headers:
                session["Cookie"] = response.headers["Set-Cookie"].split(";")[0]
            return json.load(response)

    def approve(link):
        assert link.startswith(server + "/#access=")
        post("access-requests/" + link.split("=")[-1], {"pin": "003421"})

    def console(*args, prompts=()):
        master, slave = pty.openpty()
        try:
            with subprocess.Popen([admin, *args], env=env, stdin=slave, stdout=slave, stderr=slave) as proc:
                try:
                    output = b""
                    for prompt, answer in prompts:
                        while prompt.encode() not in output:
                            if not select.select([master], [], [], 5)[0]:
                                raise RuntimeError("Missing CLI prompt: " + prompt)
                            output += os.read(master, 4096)
                        # Allow ReadPassword to turn off echo before writing.
                        time.sleep(.05)
                        os.write(master, answer.encode() + b"\n")
                        output = b""
                    if args[-1] == "enable":
                        while b"/#access=" not in output or not output.endswith(b"\n"):
                            if not select.select([master], [], [], 5)[0]:
                                raise RuntimeError("Missing approval link")
                            output += os.read(master, 4096)
                        approve(output.decode().splitlines()[-1])
                    assert proc.wait(timeout=10) == 0
                finally:
                    if proc.poll() is None:
                        proc.kill()
        finally:
            os.close(slave)
            os.close(master)

    origin = remote["Origin"]
    console("-host", origin, "-server", server, "-name", "Linux test", "register",
            prompts=[("сервера:", "001234"), ("для отмены):", "003421"), ("Повторите PIN:", "003421")])
    post("auth", {"secret": "001234"})
    console("-host", origin, "enable")
    assert marker.is_file()
    with host(exe) as request:
        assert request("/api/status")[0] == 403
        status, body, cookie = request("/api/managed/begin", remote, "POST", True)
        assert status == 200 and "HttpOnly" in cookie and "Secure" in cookie
        browser = dict(remote, Cookie=cookie.split(";")[0])
        assert not json.loads(request("/api/managed/poll", browser, "POST")[1])["approved"]
        approve(json.loads(body)["portal"])
        assert json.loads(request("/api/managed/poll", browser, "POST")[1])["approved"]
        assert request("/api/status")[0] == 403
        status, body = request("/api/status", browser)
        assert status == 200 and "direct" not in json.loads(body)
        assert b"/api/managed/current" in request("/", browser)[1]
        assert request("/api/files/download", browser)[0] == 403
    console("disable")
    assert not marker.exists() and not (state / "device.json").exists()
    print("Linux CLI, TLS server, portal approval and live host OK")


if len(sys.argv) != 3:
    raise SystemExit("usage: boundary.py <without-module/tailremote> <with-module/tailremote>")

@contextmanager
def mock_tailscale():
    # Upstream accepts only root-owned Tailscale binaries in trusted directories.
    if os.getuid() != 0 or not Path("/.dockerenv").exists():
        raise SystemExit("Run in a disposable Docker container as root, without Tailscale")
    ts = Path("/usr/local/bin/tailscale")
    if any(Path(path).exists() for path in ("/usr/bin/tailscale", "/bin/tailscale")):
        raise SystemExit("Use a container without Tailscale")
    with ts.open("x") as stub:
        stub.write("""#!/bin/sh
echo '{"BackendState":"Running","Self":{"DNSName":"pc.example.ts.net.","HostName":"pc","TailscaleIPs":["100.64.0.1"]}}'
""")
    try:
        ts.chmod(0o700)
        yield
    finally:
        ts.unlink()


with tempfile.TemporaryDirectory() as directory, mock_tailscale():
    tmp = Path(directory)
    env = dict(os.environ, XDG_CONFIG_HOME=directory, XDG_RUNTIME_DIR=directory, HOME=directory, PATH="/usr/bin:/bin")
    env.pop("TAILREMOTE_SETTINGS_PATH", None)
    (tmp / "index.html").write_text("<script>viewer()</script>")
    state = tmp / "tailremote/address-book-host"
    state.mkdir(parents=True, mode=0o700)
    (state / "device.json").write_text("{}")
    marker = state / "managed"
    exe = tmp / "host-test"
    for binary in sys.argv[1:]:
        shutil.copy(binary, exe)
        marker.touch()
        with host(exe) as request:
            assert request("/api/status", {})[0] == 403
            key = (tmp / "tailremote/local.key").read_text().strip()
            assert request("/api/status", {"X-TailRemote-Local": key})[0] == 200
            assert request("/api/status", dict(remote, **{"X-TailRemote-Local": key}))[0] == 403
            assert request("/api/status")[0] == 403
            assert request("/")[0] == 403
            assert request("/api/managed/begin", remote, "POST")[0] == 403
        with host(exe, direct=True) as request:
            assert request("/t/0123456789abcdef0123456789abcdef", {})[0] == 403
        marker.unlink()
        with host(exe) as request:
            assert request("/api/status")[0] == 200
            assert b"__trInitialStatus" in request("/")[1]
        print("Linux host lifecycle OK", binary)

    marker.touch()
    real = Path(sys.argv[-1]).with_name("libtrbook.so")
    if real.is_file():
        shutil.copy(real, tmp)
        (state / "device.json").write_text(json.dumps({
            "ID": "test", "Server": "https://127.0.0.1:1", "Platform": "linux",
            "Seed": base64.b64encode(os.urandom(32)).decode(),
        }))
        with host(exe) as request:
            for _ in range(20):
                code, page = request("/")
                if code == 200:
                    break
                time.sleep(0.05)
            assert code == 200 and b"/api/managed/" in page and b"__trInitialStatus" not in page
            assert request("/api/status")[0] == 403
            assert request("/api/managed/begin", remote, "POST")[0] == 403
            print("Real Linux library unavailable-server behavior OK")

        if os.getenv("TRBOOK_TEST_URL"):
            marker.unlink()
            (state / "device.json").unlink()
            live_check(os.environ["TRBOOK_TEST_URL"], real.with_name("trbook-admin"))
            marker.touch()
            (state / "device.json").write_text("{}")

    subprocess.run(["cc", "-shared", "-fPIC", "-o", tmp / "libtrbook.so", "-xc", "-"], check=True,
                   text=True, input=r'''
#include <stdlib.h>
#include <string.h>
void TRBookFree(char *p) { free(p); }
char *TRBook(const char *op,const char *dir,const char *a,const char *b,const char *c,const char *d) {
    if (!strcmp(op,"host")) return strdup("OK");
    if (!strcmp(op,"expired")) return strdup("");
    if (!strcmp(op,"page")) return strdup("Login");
    if (!strcmp(op,"begin")) return strdup("__Host-cookie=test\n{}");
    if (!strcmp(op,"poll")) return strdup("{\"approved\":true}");
    if (!strcmp(op,"allow") && !strcmp(b,"__Host-cookie=test") &&
        (!strcmp(d,"/") || !strcmp(d,"/api/status"))) return strdup("OK");
    if (!strcmp(op,"script")) return strdup("<script>expiry()</script>");
    if (!strcmp(op,"status")) return strdup("{\"safe\":true}");
    return strdup("!denied");
}
''')
    with host(exe) as request:
        for _ in range(20):
            if request("/") == (200, b"Login"):
                break
            time.sleep(0.05)
        else:
            raise AssertionError("Login page unavailable")
        assert request("/api/managed/begin", dict(remote, Origin="https://other.invalid"), "POST")[0] == 403
        assert request("/api/managed/begin", remote, "POST")[0] == 200
        browser = dict(remote, Cookie="__Host-cookie=test")
        assert request("/api/managed/poll", browser, "POST")[0] == 200
        assert request("/", browser)[1] == b"<script>expiry()</script><script>viewer()</script>"
        assert request("/api/status", browser) == (200, b'{"safe":true}')
        assert request("/api/files/download", browser)[0] == 403
        assert request("/api/wake", browser, "POST")[0] == 403
        print("Linux HTTP adapter OK")
