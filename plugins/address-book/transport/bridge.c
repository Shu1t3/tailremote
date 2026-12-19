//go:build tailrtc

#include "bridge.h"
#include "_cgo_export.h"

static int send_packet(void *ctx, const uint8_t *bytes, size_t n) {
    return trSend((uintptr_t)ctx, (uint8_t *)bytes, n);
}

static void close_transport(void *ctx) {
    trStop((uintptr_t)ctx);
}

static void input(void *ctx, const uint8_t *bytes, size_t n) {
    if (n && n <= 259) trInput((uintptr_t)ctx, (uint8_t *)bytes, n);
}

static void keyframe(void *ctx) { trKeyframe((uintptr_t)ctx); }

static void disconnected(void *ctx) {
    trDisconnect((uintptr_t)ctx);
}

tailrtc_t *tr_create(uintptr_t handle) {
    tailrtc_config_t cfg = {
        .user_data = (void *)handle,
        .on_datachannel_message = input,
        .on_disconnected = disconnected,
        .on_request_keyframe = keyframe,
        .mtu = 1150
    };
    tailrtc_transport_t io = {
        .version = TAILRTC_TRANSPORT_VERSION, .size = sizeof(io),
        .ctx = (void *)handle, .send = send_packet, .close = close_transport
    };
    return tailrtc_create_external(&cfg, &io);
}

int tr_connected(tailrtc_t *rtc) {
    tailrtc_stats_t stats = {0};
    tailrtc_get_stats(rtc, &stats);
    return stats.connected;
}

int tr_video(tailrtc_t *rtc, uint8_t *bytes, size_t n, uint32_t ts, int keyframe) {
    tailrtc_video_frame_t frame = {
        .codec = TAILRTC_CODEC_H264,
        .data = bytes, .len = n,
        .rtp_timestamp_90khz = ts, .is_keyframe = keyframe
    };
    return tailrtc_send_video_frame_ex(rtc, &frame);
}
