#include "remote_transport.h"
#include <assert.h>
#include <string.h>

static int live = 1, started, answered, ended;
static int32_t mock(int32_t v, int32_t op, uint64_t id, void *buf, int32_t n, int32_t a, int32_t b) {
    assert(v == TR_BOOK_ABI && !a && !b);
    if (op == TRB_VERSION) return sizeof(TRBookEvent);
    assert(id == 8);
    if (op == TRB_ACTIVE) return live;
    if (op == TRB_STARTED) { started = live; return started; }
    if (op == TRB_INPUT) return live && started;
    if (op == TRB_ANSWER) {
        assert(n > 0 && !strstr(buf, "a=candidate:"));
        ++answered;
        return 1;
    }
    if (op == TRB_FAILED) ++ended;
    return 0;
}

int main(void) {
    tr_book_path path = {0};
    tailrtc_config_t cfg = {0};
    TRBookEvent e = {.id = 8};
    const char offer[] =
        "v=0\r\no=- 1001 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\n"
        "a=group:BUNDLE 0\r\nm=video 9 UDP/TLS/RTP/SAVPF 104\r\n"
        "c=IN IP4 0.0.0.0\r\na=ice-ufrag:test\r\na=ice-pwd:123456789012345678901234\r\n"
        "a=fingerprint:sha-256 01:02:03:04:05:06:07:08:09:10:11:12:13:14:15:16:"
        "17:18:19:20:21:22:23:24:25:26:27:28:29:30:31:32\r\n"
        "a=setup:active\r\na=mid:0\r\na=recvonly\r\na=rtcp-mux\r\n"
        "a=rtpmap:104 H264/90000\r\n"
        "a=fmtp:104 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f\r\n";
    e.length = sizeof(offer)-1;
    memcpy(e.bytes, offer, e.length);
    assert(!tr_book_path_offer(&path, NULL, &e, &cfg));
    assert(tr_book_path_offer(&path, mock, &e, &cfg) && answered == 1);
    assert(!tr_book_path_offer(&path, mock, &e, &cfg));
    ++e.id;
    assert(!tr_book_path_receive(&path, TRB_READY, &e));
    --e.id;
    assert(tr_book_path_receive(&path, TRB_READY, &e));
    const uint8_t key[] = {5,0,0,4,'K','e','y','A'};
    assert(!tr_book_path_input(&path, (const uint8_t *)"{}", 2));
    assert(!tr_book_path_input(&path, key, sizeof(key)));
    assert(tr_book_path_started(&path));
    assert(tr_book_path_input(&path, key, sizeof(key)));
    live = 0;
    assert(!tr_book_path_started(&path));
    assert(!tr_book_path_input(&path, key, sizeof(key)));
    assert(!tr_book_path_receive(&path, TRB_PACKET, &e));
    tr_book_path_stop(&path);
    live = 1;
    assert(tr_book_path_offer(&path, mock, &e, &cfg));
    tr_book_path_stop(&path);
    tr_book_path_stop(&path);
    assert(ended == 1);
}
