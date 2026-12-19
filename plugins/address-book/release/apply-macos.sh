#!/bin/sh
# The caller has already checked the signed release manifest and ZIP digest.
set -eu
exec /usr/bin/python3 -I -S - "$@" <<'PY'
import ctypes
import fcntl
import os
from pathlib import Path
import plistlib
import shutil
import signal
import stat
import subprocess as sp
import sys
import tempfile
import time
import zipfile

def require(condition, message):
    if not condition:
        raise SystemExit(message)

require(len(sys.argv) == 3, "usage: apply-macos.sh /absolute/package.zip /absolute/TailRemote.app")
archive, app = map(Path, sys.argv[1:])
require(os.geteuid() != 0, "Run from the logged-in user account, without sudo")
require(archive.is_absolute() and archive.is_file() and not archive.is_symlink(), "Invalid ZIP path")
require(app.is_absolute() and app.name == "TailRemote.app" and app.is_dir() and not app.is_symlink(),
        "Expected an existing TailRemote.app")
app = app.resolve()
require(not app.parent.stat().st_mode & stat.S_IWOTH, "Unsafe installation directory")
exe = Path("Contents/MacOS/TailRemote")
bundle_id = "com.reddawn.tailremote"
testing = os.environ.get("TRBOOK_TEST_ADHOC") == "1"
if testing:
    require(Path(tempfile.gettempdir()).resolve() in app.parents, "Test mode requires a temporary target")

def validate(bundle):
    require((bundle / exe).is_file() and not (bundle / exe).is_symlink(), "Invalid executable")
    sp.run(["/usr/bin/codesign", "--verify", "--deep", "--strict", bundle], check=True)
    metadata = plistlib.loads((bundle / "Contents/Info.plist").read_bytes())
    require(metadata.get("CFBundleIdentifier") == bundle_id and metadata.get("CFBundleExecutable") == "TailRemote",
            "Wrong bundle identifier or executable")
    details = sp.check_output(["/usr/bin/codesign", "-dvv", bundle], stderr=sp.STDOUT, text=True).splitlines()
    require("Identifier=" + bundle_id in details, "Wrong signing identifier")
    if testing:
        require("Signature=adhoc" in details, "Test mode accepts only ad-hoc fixtures")
        return
    require(any(line.startswith("Authority=Developer ID Application:") for line in details), "Developer ID required")
    team = next((line[15:] for line in details if line.startswith("TeamIdentifier=")), "")
    require(team.isalnum(), "Missing signing team")
    sp.run(["/usr/sbin/spctl", "--assess", "--type", "execute", bundle], check=True)
    return team

def unpack(directory):
    with zipfile.ZipFile(archive) as package:
        require(sum(f.file_size for f in package.infolist()) <= 512 * 1024**2, "Oversized bundle")
        for entry in package.infolist():
            name = Path(entry.filename)
            if name.parts and (name.parts[0] == "__MACOSX" or name.name.startswith("._")):
                continue
            mode = entry.external_attr >> 16
            require(name.parts and name.parts[0] == app.name and ".." not in name.parts and
                    stat.S_IFMT(mode) in (0, stat.S_IFREG, stat.S_IFDIR), "Unsafe ZIP member")
            target = directory / name
            if entry.is_dir():
                target.mkdir(parents=True, exist_ok=True)
                continue
            target.parent.mkdir(parents=True, exist_ok=True)
            with package.open(entry) as src, target.open("xb") as dst:
                shutil.copyfileobj(src, dst)
            target.chmod(0o755 if mode & 0o111 else 0o644)

def stopped():
    code = sp.run(["/usr/bin/pgrep", "-x", "TailRemote"], stdout=sp.DEVNULL).returncode
    require(code == 1, "Quit TailRemote and stop its helper before updating")

def swap():
    # RENAME_SWAP keeps both bundles available even on interruption.
    lib = ctypes.CDLL(None, use_errno=True)
    if lib.renamex_np(os.fsencode(app), os.fsencode(candidate), 2):
        raise OSError(ctypes.get_errno(), "Cannot exchange bundles")

def healthy(proc):
    for _ in range(20):
        if proc.poll() is not None:
            return False
        time.sleep(1)
        if sp.run(["/usr/sbin/lsof", "-Pan", "-p", str(proc.pid), "-iTCP:17581", "-sTCP:LISTEN"],
                  stdout=sp.DEVNULL, timeout=5).returncode == 0:
            status = sp.run([app / exe, "status"], stdout=sp.DEVNULL, stderr=sp.DEVNULL, timeout=15)
            return status.returncode == 0 and proc.poll() is None
    return False

def interrupt(*_):
    raise InterruptedError("Interrupted")

lock = os.open(app.parent, os.O_RDONLY)
fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
stopped()
identity = validate(app)
stage = Path(tempfile.mkdtemp(prefix=".tailremote-update-", dir=app.parent))
candidate = stage / app.name
keep = False
try:
    unpack(stage)
    require(validate(candidate) == identity, "Signing teams differ")
    stopped()
    keep = True
    swap()
    proc = None
    try:
        signal.signal(signal.SIGTERM, interrupt)
        signal.signal(signal.SIGHUP, interrupt)
        proc = sp.Popen([app / exe, "--headless"], stdin=sp.DEVNULL, stdout=sp.DEVNULL,
                        stderr=sp.DEVNULL, cwd="/", start_new_session=True)
        require(healthy(proc), "New host failed its startup check")
    except BaseException:
        for sig in (signal.SIGTERM, signal.SIGHUP, signal.SIGINT):
            signal.signal(sig, signal.SIG_IGN)
        if proc and proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=8)
            except sp.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        swap()
        keep = False
        print("Previous app restored. Start it manually.", file=sys.stderr)
        raise
    keep = False
    print("New host passed the local status check")
finally:
    if keep:
        print("Check both bundles before proceeding. Staging directory:", stage, file=sys.stderr)
    else:
        shutil.rmtree(stage)
PY
