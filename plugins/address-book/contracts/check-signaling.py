"""Validate wire examples against the draft 2020-12 signaling contract."""
import json
from pathlib import Path

from jsonschema import Draft202012Validator

schema = json.loads(Path(__file__).with_name("signaling-v1.schema.json").read_text())
Draft202012Validator.check_schema(schema)
validator = Draft202012Validator(schema)
base = dict(version=1, requestId="req_1", sessionId="session_1",
            generation="channel_1", expiresAt=1800000000)
token = "abcdefghijklmnop0123456789ABCDEF"
host = {
    "challenge": {"nonce": token},
    "proof": {"deviceId": "dev_1", "signature": "A" * 86 + "=="},
    "heartbeat": {"control": True, "commands": ["status", "start", "end"]},
    "authenticated": {}, "probe": {}, "probe_ok": {},
}
session = {
    "bind": {"ticket": token},
    "ice": {"policy": "relay", "servers": [
        {"url": "turns:turn.example.org:5349?transport=tcp", "username": "demo",
         "credential": "example", "expiresAt": 1800000060}]},
    "offer": {"sdp": "v=0\r\n"}, "answer": {"sdp": "v=0\r\n"},
    "candidate": {"mid": "0", "candidate": "candidate:1 1 udp 100 192.0.2.1 50000 typ relay"},
    "quality": {"fps": 30, "kbps": 8000}, "audio": {"enabled": True},
    "display": {"displayId": "main"}, "status_result": {"displays": ["main"], "audio": True},
    "stats_result": {"fps": 29.5, "kbps": 4500}, "error": {"code": "session_mismatch"},
    **dict.fromkeys("grant accepted renew renewed started status stats start end_candidates ack end".split(), {}),
}
for kind, payload in {**host, **session}.items():
    message = dict(base, type=kind, payload=payload)
    if kind in host:
        message["sessionId"] = None
    validator.validate(message)

invalid = [
    {"version": 2}, {"sessionId": None}, {"type": "http"}, {"generation": ""},
    {"payload": {"url": "http://localhost/"}}, {"type": "challenge", "payload": host["challenge"]},
    {"type": "ice", "payload": {"policy": "relay", "servers": []}},
    {"type": "error", "payload": {"code": "unknown"}}, {"pin": "000000"},
    {"type": "heartbeat", "sessionId": None, "payload": {"control": True, "commands": ["exec"]}},
]
for change in invalid:
    if validator.is_valid({**base, "type": "start", "payload": {}, **change}):
        raise SystemExit(f"Unexpectedly accepted {change}")
print(f"Verified {len(host) + len(session)} message types and {len(invalid)} rejections")
