#include "remote_transport.h"
#include <string.h>

_Static_assert(sizeof(TRBookEvent) == 49176, "unexpected book event layout");

static bool active(const tr_book_path *p) {
    return p && p->call && p->id && p->call(TR_BOOK_ABI, TRB_ACTIVE, p->id, NULL, 0, 0, 0) == 1;
}

static int send_packet(void *ctx, const uint8_t *data, size_t n) {
    const tr_book_path *p = ctx;
    if (!data || !n || n > 2048 || !active(p)) return -1;
    return p->call(TR_BOOK_ABI, TRB_SEND, p->id, (void *)data, (int32_t)n, 0, 0);
}

static void closed(void *ctx) {
    const tr_book_path *p = ctx;
    if (active(p)) p->call(TR_BOOK_ABI, TRB_FAILED, p->id, NULL, 0, 0, 0);
}

void tr_book_path_stop(tr_book_path *p) {
    if (!p) return;
    if (p->rtc) tailrtc_destroy(p->rtc);
    *p = (tr_book_path){0};
}

bool tr_book_path_offer(tr_book_path *p, TRBookRemoteFn call,
                        const TRBookEvent *offer, const tailrtc_config_t *config) {
    if (!p || p->rtc || !config || !offer || !call ||
        call(TR_BOOK_ABI, TRB_VERSION, 0, NULL, 0, 0, 0) != sizeof(*offer) ||
        offer->length <= 0 || (size_t)offer->length > sizeof(offer->bytes) ||
        memchr(offer->bytes, 0, offer->length)) return false;
    *p = (tr_book_path){.call = call, .id = offer->id};
    if (!active(p)) return false;
    tailrtc_transport_t io = {TAILRTC_TRANSPORT_VERSION, sizeof(io), p, send_packet, closed};
    tailrtc_config_t cfg = *config;
    cfg.mtu = 1150;
    p->rtc = tailrtc_create_external(&cfg, &io);
    if (!p->rtc) {
        closed(p);
        return false;
    }
    char sdp[sizeof(offer->bytes)+1], answer[sizeof(offer->bytes)];
    memcpy(sdp, offer->bytes, offer->length);
    sdp[offer->length] = 0;
    tailrtc_set_preferred_codec(p->rtc, "H264");
    if (tailrtc_handle_offer(p->rtc, sdp, NULL, 0, answer, sizeof(answer)) == 0) {
        tailrtc_stats_t stats = {0};
        tailrtc_get_stats(p->rtc, &stats);
        if (stats.negotiated_codec == TAILRTC_CODEC_H264 && active(p) &&
            call(TR_BOOK_ABI, TRB_ANSWER, p->id, answer, (int32_t)strlen(answer), 0, 0) == 1)
            return true;
    }
    tr_book_path_stop(p);
    return false;
}

bool tr_book_path_receive(tr_book_path *p, int kind, const TRBookEvent *e) {
    if (!p || !p->rtc || !e || p->id != e->id || !active(p)) return false;
    if (kind == TRB_READY) return tailrtc_transport_ready(p->rtc) == 0;
    return kind == TRB_PACKET && e->length > 0 && e->length <= 2048 &&
           tailrtc_transport_receive(p->rtc, e->bytes, e->length) >= 0;
}

bool tr_book_path_started(const tr_book_path *p) {
    return p && p->rtc && active(p) &&
           p->call(TR_BOOK_ABI, TRB_STARTED, p->id, NULL, 0, 0, 0) == 1;
}

bool tr_book_path_input(const tr_book_path *p, const uint8_t *data, size_t n) {
    return data && n >= 2 && n <= 259 && data[0] >= 1 && data[0] <= 6 &&
           active(p) && p->call(TR_BOOK_ABI, TRB_INPUT, p->id, (void *)data, (int32_t)n, 0, 0) == 1;
}
