// One isolated lab session. Only the local ICE adapter supplies SDP.
// Input is acknowledged over SCTP and never injected into the OS.
#include "tailrtc.h"
#include <inttypes.h>
#include <poll.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

static uint8_t sample[1024 * 1024];
static size_t units[257];
static char offer[65536], answer[65536];

static size_t load_sample(const char *path)
{
    FILE *f = fopen(path, "rb");
    if (!f) return 0;
    size_t size = fread(sample, 1, sizeof(sample), f);
    int ok = feof(f) && !ferror(f);
    fclose(f);
    if (!ok) return 0;
    size_t count = 0;
    for (size_t i = 0; i + 5 < size; ++i) {
        if (memcmp(sample + i, "\0\0\0\1\x09", 5) != 0) continue;
        if (count == 256) return 0;
        units[count++] = i;
    }
    units[count] = size;
    return count;
}

static void input(void *ctx, const uint8_t *data, size_t len)
{
    char reply[1028] = "ack:";
    if (!len || len > sizeof(reply) - 4) return;
    memcpy(reply + 4, data, len);
    tailrtc_t *rtc = *(tailrtc_t **)ctx;
    int rc = tailrtc_send_datachannel(rtc, reply, len + 4);
    fprintf(stderr, "TailRTC input bytes=%zu ack=%d\n", len, rc);
}

static int read_offer(void)
{
    size_t used = 0;
    while (used < sizeof(offer) - 1) {
        char *line = offer + used;
        if (!fgets(line, (int)(sizeof(offer) - used), stdin)) break;
        if (!strcmp(line, "\n") || !strcmp(line, "\r\n")) break;
        used += strlen(line);
    }
    return used > 0 && used < sizeof(offer) - 1 && !ferror(stdin);
}

int main(int argc, char **argv)
{
    size_t count = argc == 2 ? load_sample(argv[1]) : 0;
    if (!count || !read_offer()) {
        fprintf(stderr, "Expected tr-media <sample.h264> and SDP offer on stdin\n");
        return 2;
    }
    tailrtc_t *rtc = NULL;
    tailrtc_config_t cfg = {.user_data = &rtc, .on_datachannel_message = input, .mtu = 1150};
    rtc = tailrtc_create(&cfg);
    if (!rtc) return 3;
    tailrtc_set_preferred_codec(rtc, "H264");
    const char *ips[] = {"127.0.0.1"};
    int rc = tailrtc_handle_offer(rtc, offer, ips, 1, answer, sizeof(answer));
    if (rc) {
        fprintf(stderr, "TailRTC failed SDP negotiation (%d)\n", rc);
        tailrtc_destroy(rtc);
        return 4;
    }
    size_t end = strlen(answer);
    while (end && (answer[end-1] == '\n' || answer[end-1] == '\r')) --end;
    printf("%.*s\r\n\r\n", (int)end, answer);
    fflush(stdout);

    struct pollfd control = {.fd = STDIN_FILENO, .events = POLLIN};
    uint32_t seq = 0;
    tailrtc_stats_t stats;
    for (int tick = 0; tick < 750; tick++) {
        // Blank-line framing makes EOF a cancellation signal. For an offer
        // originally framed by EOF the lab timeout still bounds the session.
        if (poll(&control, feof(stdin) ? 0 : 1, 100) != 0) break;
        tailrtc_get_stats(rtc, &stats);
        if (!stats.connected) continue;
        size_t i = seq % count;
        tailrtc_video_frame_t frame = {
            .codec = TAILRTC_CODEC_H264,
            .data = sample + units[i], .len = units[i+1] - units[i],
            .rtp_timestamp_90khz = (++seq) * 9000u, .is_keyframe = 1
        };
        if (tailrtc_send_video_frame_ex(rtc, &frame) < 0) {
            rc = 5;
            break;
        }
    }
    tailrtc_get_stats(rtc, &stats);
    fprintf(stderr, "TailRTC ice=%d dtls=%d sctp=%d frames=%" PRIu64 " bytes=%" PRIu64
            " drops=%" PRIu64 " rtt_ms=%.2f\n", stats.ice_connected, stats.dtls_connected,
            stats.sctp_connected, stats.frames_sent, stats.bytes_sent, stats.slab_drops, stats.rtt_ms);
    tailrtc_destroy(rtc);
    return rc;
}
