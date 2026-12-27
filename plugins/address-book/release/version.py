"""Translate a release tag to MSI version and a monotonic update sequence."""
import re
import sys

match = re.fullmatch(r"book-v(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})", sys.argv[1])
if not match:
    raise SystemExit("Expected book-vMAJOR.MINOR.PATCH")
major, minor, patch = map(int, match.groups())
if not (0 < major < 256 and minor < 256 and patch < 65536):
    raise SystemExit("Version outside Windows Installer range")
print(f"version={major}.{minor}.{patch}")
print(f"sequence={(major << 24) + (minor << 16) + patch}")
