#pragma once
/* UTF-8 ABI v1. Load trbook.dll / libtrbook.so beside the executable.
   Call TRBookFree on each result. Failure starts with '!', otherwise "OK"
   or value below. Use "" for unused arguments. No embedded NUL accepted.
   dir is the absolute PRIVATE state directory. Host dir contains marker
   "managed" checked by core at startup even if plugin missing, plus device.json.
   Panel dir MUST be per-user and separate. Go build from native/:
   go build -buildmode=c-shared -o trbook.dll ./bridge (or libtrbook.so)
   go build -o trbook-admin ./admin (CLI --dir DIR).
   Arguments after op and dir:
     login  a=server HTTPS origin b=secret       -> OK
     list   a=query(optional) b="1" favorites only -> JSON below (network sync)
     list2  same as list, independent Windows panel, API v2 ID targets only, no disk cache
     filter a=query b="1" favorites only -> same, memory/cache only
     favorite a=entry id (toggle) -> OK
     add a=name b=absolute http(s) URL -> OK
     logout -> OK
     server -> configured origin (empty if unconfigured)
   JSON: {"server":"https://...","offline":false,"updated":unixSeconds,
   "entries":[{"id":"...","name":"...","address":"..." (display only),"url":"..." (empty if blocked),
   "folder":"full path","favorite":true,"status":"online|offline|pending|revoked|unknown"}]}
   Host operations, callers keep original network & POST Origin checks:
     host a=own Tailscale HTTPS origin b=version -> OK (start/change heartbeat;
       call even standalone if device.json exists; use only for registered host)
     page -> login HTML for unauthenticated GET / and /display/{id}
     begin a=origin -> cookieName=value + LF + JSON {"portal":"..."}
       POST /api/managed/begin. Add ; Secure; HttpOnly; SameSite=Strict; Path=/
     poll a=origin b=raw Cookie -> JSON {"approved":bool} POST /api/managed/poll
     allow a=origin b=raw Cookie c=method d=path -> OK (also GET /api/managed/current)
     status a=raw status JSON -> safe JSON. Disable inline status on managed pages.
     script -> HTML script to inject before first script of managed viewer (expiry)
     reserve a=origin b=raw Cookie c=offer JSON -> reservation token or !error
     bind a=reservation b=session id -> OK, on failure close media
     fail a=reservation -> OK (if offer failed)
     connected a=session id -> OK (async)
     ended a=session id -> OK (async)
     expired -> one session ID needing immediate close, or "" if none. Poll continuously
       on a timer independent of HTTP even without requests. On plugin failure close all.
     stop -> invalidate all.
*/
#ifdef __cplusplus
extern "C" {
#endif
typedef char *(*TRBookFn)(const char*,const char*,const char*,const char*,const char*,const char*);
typedef void (*TRBookFreeFn)(char*);
#ifdef __cplusplus
}
#endif
