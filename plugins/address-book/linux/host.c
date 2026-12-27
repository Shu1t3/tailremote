#include "host/tr_host_internal.h"
#include "tr_book.h"
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* The worker owns this session exclusively. It never enters the HTTP session
 * table. The bridge checks the current grant again on every send and input. */
static tr_session_t *open_stream(tr_host_t *h, TRBookRemoteFn call, const TRBookEvent *event) {
    tr_display_t d[TR_MAX_DISPLAYS];
    if (tr_capture_list_displays(d, TR_MAX_DISPLAYS) < 1) return NULL;
    tr_session_t *s = calloc(1, sizeof(*s));
    if (!s) return NULL;
    s->host = h;
    s->fps = 30;
    s->show_cursor = true;
    s->codec = TR_CODEC_H264;
    s->target_bitrate_bps = s->max_bitrate_bps = 4000000;
    snprintf(s->display_id, sizeof(s->display_id), "%s", d[0].id);
    pthread_mutex_init(&s->media_mu, NULL);
    atomic_init(&s->force_idr, true);
    s->input = tr_input_create_for_display(s->display_id);
    tailrtc_config_t cfg = tr_host_rtc_config(s);
    if (!tr_book_path_offer(&s->path, call, event, &cfg)) goto failed;
    s->rtc = s->path.rtc;
    tailrtc_stats_t stats = {0};
    tailrtc_get_stats(s->rtc, &stats);
    s->capture_limits = tr_capture_fit_resolve_h264(stats.negotiated_profile_level_id);
    s->cap = tr_host_create_capture(s);
    if (!s->cap || tr_capture_start(s->cap) != 0) goto failed;
    if (s->input) tr_input_set_portal_session(s->input, tr_capture_get_portal_session(s->cap));
    return s;
failed:
    tr_host_teardown_session_resources(s);
    return NULL;
}

static bool dispatch(tr_session_t *s, int kind, const TRBookEvent *e) {
    if (kind == TRB_DISPLAY) return e->a == 1;
    if (kind == TRB_AUDIO) {
        if (e->a && !s->audio) tr_host_start_audio(s);
        if (!e->a && s->audio) {
            tr_audio_stop(s->audio);
            tr_audio_destroy(s->audio);
            s->audio = NULL;
        }
        return true;
    }
    if (kind == TRB_QUALITY) {
        if (e->a < 1 || e->a > 120 || e->b < 1 || e->b > 100000) return false;
        pthread_mutex_lock(&s->media_mu);
        s->fps = e->a;
        s->max_bitrate_bps = e->b * 1000;
        atomic_store(&s->pending_bitrate_bps, s->max_bitrate_bps);
        atomic_store(&s->pending_bitrate_dirty, true);
        pthread_mutex_unlock(&s->media_mu);
        tr_capture_set_fps(s->cap, e->a);
        return true;
    }
    return tr_book_path_receive(&s->path, kind, e);
}

static void *watch(void *arg) {
    tr_host_t *h = arg;
    TRBookRemoteFn call = tr_book_remote();
    if (call(TR_BOOK_ABI, TRB_OPEN, 0, h->book_dir, strlen(h->book_dir), 1, 0) != 1) return NULL;
    tr_session_t *s = NULL;
    TRBookEvent e;
    uint64_t next_stats = 0, previous = 0;
    while (!atomic_load(&h->book_stop)) {
        int kind = call(TR_BOOK_ABI, TRB_NEXT, 0, &e, sizeof(e), 0, 0);
        if (kind < 0) break;
        if (s && call(TR_BOOK_ABI, TRB_ACTIVE, s->path.id, NULL, 0, 0, 0) != 1) {
            tr_host_teardown_session_resources(s);
            s = NULL;
        }
        if (kind == TRB_OFFER && !s) {
            atomic_store(&h->book_ready, true);
            s = open_stream(h, call, &e);
            next_stats = tr_host_now_ms() + 1000;
            previous = 0;
            if (!s) call(TR_BOOK_ABI, TRB_FAILED, e.id, NULL, 0, 0, 0);
        } else if (kind && s && e.id == s->path.id && !dispatch(s, kind, &e)) {
            call(TR_BOOK_ABI, TRB_FAILED, e.id, NULL, 0, 0, 0);
            tr_host_teardown_session_resources(s);
            s = NULL;
        }
        uint64_t now = tr_host_now_ms();
        if (s && now >= next_stats) {
            uint64_t frames = atomic_load(&s->frames_encoded);
            pthread_mutex_lock(&s->media_mu);
            int kbps = s->target_bitrate_bps / 1000;
            pthread_mutex_unlock(&s->media_mu);
            call(TR_BOOK_ABI, TRB_STATS, s->path.id, NULL, 0, (int)(frames - previous), kbps);
            previous = frames;
            next_stats = now + 1000;
        }
        atomic_store(&h->book_ready, s != NULL);
    }
    call(TR_BOOK_ABI, TRB_STOP, 0, NULL, 0, 0, 0);
    tr_host_teardown_session_resources(s);
    atomic_store(&h->book_ready, false);
    return NULL;
}

void tr_book_host_start(tr_host_t *h) {
    if (!h->managed || h->cfg.direct_mode || !*h->book_dir || !tr_book_load(h->book_dir)) return;
    TRBookRemoteFn call = tr_book_remote();
    if (!call || call(TR_BOOK_ABI, TRB_VERSION, 0, NULL, 0, 0, 0) != sizeof(TRBookEvent)) return;
    atomic_store(&h->book_stop, false);
    h->book_running = pthread_create(&h->book_thread, NULL, watch, h) == 0;
}

void tr_book_host_stop(tr_host_t *h) {
    if (!h->book_running) return;
    atomic_store(&h->book_stop, true);
    pthread_join(h->book_thread, NULL);
    h->book_running = false;
}
