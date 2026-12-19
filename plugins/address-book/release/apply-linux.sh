#!/bin/sh
# Internal callback. trbook-update verifies signature, sequence and digest first.
set -eu
exec python3 -I - "$@" <<'PY'
import ctypes
import fcntl
import http.client
import json
import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def private(path):
    stat = path.stat()
    require(stat.st_uid == os.getuid() and not stat.st_mode & 0o022,
            "Expected an owned directory without group or public write permission")


def stage(archive, temporary):
    arch = {"aarch64": "arm64", "x86_64": "amd64"}[platform.machine()]
    name = "tailremote-book-linux-" + arch
    target = temporary / name
    # No links, devices, duplicate entries or paths outside the package root.
    files = set()
    total = 0
    with tarfile.open(archive, "r:gz") as tar:
        for entry in tar:
            path = Path(entry.name)
            total += entry.size
            require(total <= 256 * 1024**2 and len(files) < 2048 and
                    path.parts and path.parts[0] == name and ".." not in path.parts
                    and path not in files and (entry.isfile() or entry.isdir()),
                    "Invalid Linux package")
            files.add(path)
            tar.extract(entry, temporary, filter="data")
    for item in ["tailremote", "tailremote-host", "libtrbook.so", "trbook-admin",
                 "trbook-update", "apply-linux.sh", "web/index.html", "web/app.js",
                 "SHA256SUMS", "VERSION"]:
        require((target / item).is_file(), "Missing package file: " + item)
    subprocess.run(["sha256sum", "--check", "--strict", "--quiet", "SHA256SUMS"],
                   cwd=target, check=True)
    require("tailremote book" in subprocess.check_output(
        [target / "tailremote", "--help"], text=True), "Missing book support")
    subprocess.run([sys.executable, "-I", "-c",
                    "import ctypes,sys; lib=ctypes.CDLL(sys.argv[1]); lib.TRBook; lib.TRBookFree",
                    target / "libtrbook.so"], check=True)
    return target


def service(action, *args):
    return subprocess.check_output(
        ["systemctl", "--user", action, "tailremote-host.service", *args],
        text=True, timeout=40).strip()


def matches():
    pid = int(service("show", "-p", "MainPID", "--value"))
    return pid > 0 and Path(f"/proc/{pid}/exe").resolve() == executable


def stop():
    require(matches(), "Active service does not match the installation")
    service("stop")


def running():
    for path in Path("/proc").glob("[0-9]*/exe"):
        try:
            if path.samefile(executable):
                return True
        except (FileNotFoundError, ProcessLookupError, PermissionError):
            pass
    return False


def start_and_check():
    service("start")
    for _ in range(20):
        time.sleep(0.5)
        if not matches():
            continue
        conn = http.client.HTTPConnection("127.0.0.1", 7442, timeout=1)
        try:
            conn.request("GET", "/api/status", headers={
                "X-TailRemote-Local": (config / "local.key").read_text().strip()})
            reply = conn.getresponse()
            if reply.status == 200 and isinstance(json.load(reply), dict):
                return
        except (OSError, ValueError, http.client.HTTPException):
            pass
        finally:
            conn.close()
    raise RuntimeError("Host did not become ready")


def exchange():
    # renameat2(RENAME_EXCHANGE) leaves both complete trees in place.
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.renameat2(-100, os.fsencode(current), -100, os.fsencode(candidate), 2):
        raise OSError(ctypes.get_errno(), "Cannot exchange installation directories")


archive, current = map(Path, sys.argv[1:])
require(current.is_absolute() and current.resolve() == current and current != Path("/")
        and archive.is_absolute() and not archive.resolve().is_relative_to(current),
        "Expected absolute paths outside each other")
private(current.parent)
private(current)
executable = current / "tailremote-host"
require(executable.is_file() and not executable.is_symlink() and (current / "libtrbook.so").is_file(),
        "Not a pilot installation")
config = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config") / "tailremote"
require(not config.resolve().is_relative_to(current), "Keep settings outside installation")
lock = os.open(current.parent, os.O_DIRECTORY)
fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
temporary = Path(tempfile.mkdtemp(prefix=".tailremote-", dir=current.parent))
swapped = False
try:
    candidate = stage(archive, temporary)
    stop()
    try:
        require(not running(), "Close running panels before updating")
        exchange()
        swapped = True
        start_and_check()
    except BaseException:
        if swapped:
            if service("show", "-p", "MainPID", "--value") != "0":
                stop()
            else:
                # A failed unit may have a pending automatic restart.
                service("stop")
            require(not running(), "New host is still running")
            exchange()
            swapped = False
        start_and_check()
        raise
finally:
    if swapped:
        print("Previous package:", candidate)
    else:
        shutil.rmtree(temporary)
PY
