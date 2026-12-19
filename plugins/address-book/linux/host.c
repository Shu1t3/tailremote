#include "host/tr_host_internal.h"
#include "tr_book.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <unistd.h>

/* This worker never waits for the HTTP reaper or Tailscale discovery. */
static void *watch(void *arg) {
    tr_host_t *h = arg;
    char previous[sizeof(h->ts.url)] = "";
    bool initialized = false;
    while (!atomic_load(&h->book_stop)) {
        char origin[sizeof(previous)];
        pthread_mutex_lock(&h->mu);
        snprintf(origin, sizeof(origin), "%s", h->ts.running ? h->ts.url : "");
        pthread_mutex_unlock(&h->mu);
        if (!initialized || strcmp(origin, previous)) {
            initialized = tr_book_ok("host", origin, TAILREMOTE_VERSION);
            if (initialized) strcpy(previous, origin);
        }
        if (h->managed) {
            for (;;) {
                char *expired = initialized ? tr_book_call("expired", NULL, NULL, NULL, NULL) : NULL;
                bool failed = !expired || *expired == '!';
                atomic_store(&h->book_ready, !failed);
                tr_session_t *dead[TR_MAX_SESSIONS];
                int n = 0;
                pthread_mutex_lock(&h->mu);
                for (int i = 0; i < TR_MAX_SESSIONS; ++i) {
                    tr_session_t *s = h->sessions[i];
                    if (s && s->managed && (failed || !strcmp(s->id, expired)) &&
                        tr_host_detach_session_locked(h, s)) dead[n++] = s;
                }
                if (n) {
                    tr_host_refresh_idle_inhibit_locked(h);
                    tr_host_update_idle_state_locked(h);
                }
                pthread_mutex_unlock(&h->mu);
                for (int i = 0; i < n; ++i) tr_host_teardown_session_resources(dead[i]);
                bool more = !failed && *expired;
                free(expired);
                if (!more) break;
            }
        }
        usleep(initialized ? 100000 : 500000);
    }
    return NULL;
}

void tr_book_host_start(tr_host_t *h) {
    if (h->cfg.direct_mode || !*h->book_dir) return;
    char path[PATH_MAX];
    snprintf(path, sizeof(path), "%s/device.json", h->book_dir);
    struct stat st;
    if (lstat(path, &st) || !S_ISREG(st.st_mode) || !tr_book_load(h->book_dir)) return;
    atomic_store(&h->book_stop, false);
    h->book_running = pthread_create(&h->book_thread, NULL, watch, h) == 0;
}

void tr_book_host_stop(tr_host_t *h) {
    if (!h->book_running) return;
    atomic_store(&h->book_stop, true);
    pthread_join(h->book_thread, NULL);
    h->book_running = false;
    atomic_store(&h->book_ready, false);
    tr_book_ok("stop", NULL, NULL);
}

static const char security[] = "Cache-Control: no-store\r\nX-Frame-Options: DENY\r\nReferrer-Policy: no-referrer\r\n";

/* Called only for a managed remote request after Tailscale and Origin checks. */
bool tr_book_handled(tr_host_t *h, tailhttp_conn_t *conn, const tailhttp_req_t *req, const char *origin) {
    const char *cookie = tailhttp_header(req, "Cookie");
    char *result = NULL;
    if (!atomic_load(&h->book_ready)) goto denied;
    if (!strcmp(req->method,"POST") && !strcmp(req->path,"/api/managed/begin")) {
        result = tr_book_call("begin", origin, NULL, NULL, NULL);
        if (!result || *result == '!') goto denied;
        char *json = strchr(result, '\n');
        if (!json || json-result > 256 || strchr(result, '\r')) goto denied;
        *json++ = 0;
        char headers[512];
        snprintf(headers, sizeof(headers), "%sSet-Cookie: %s; Secure; HttpOnly; SameSite=Strict; Path=/\r\n", security, result);
        tailhttp_send_json(conn, 200, json, strlen(json), headers);
    } else if (!strcmp(req->method,"POST") && !strcmp(req->path,"/api/managed/poll")) {
        result = tr_book_call("poll", origin, cookie, NULL, NULL);
        if (!result || *result == '!') goto denied;
        tailhttp_send_json(conn, 200, result, strlen(result), security);
    } else {
        result = tr_book_call("allow", origin, cookie, req->method, req->path);
        bool allowed = result && !strcmp(result, "OK");
        free(result);
        result = NULL;
        if (!allowed) {
            if (strcmp(req->method,"GET") || (strcmp(req->path,"/") && strcmp(req->path,"/index.html") &&
                strncmp(req->path,"/display/",9))) goto denied;
            result = tr_book_call("page", NULL, NULL, NULL, NULL);
            if (!result || *result == '!') goto denied;
            tailhttp_send_bytes(conn, 200, "text/html; charset=utf-8", result, strlen(result), security);
        } else if (!strcmp(req->path, "/api/managed/current")) {
            tailhttp_send_json(conn, 200, "{}", 2, security);
        } else if (!strcmp(req->path, "/api/offer")) {
            if (!req->body || memchr(req->body, 0, req->body_len)) goto denied;
            char *body = strndup(req->body, req->body_len);
            if (!body) goto denied;
            result = tr_book_call("reserve", origin, cookie, body, NULL);
            free(body);
            if (!result || !*result || *result == '!') goto denied;
            tr_host_handle_offer(h, conn, req, false, 0, result);
            if (*result) tr_book_ok("fail", result, NULL);
        } else return false;
    }
    free(result);
    return true;
denied:
    free(result);
    tailhttp_send_error(conn, 403, "Managed access required.", NULL, false);
    return true;
}
