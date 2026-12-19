#include "tailrtc.h"
tailrtc_t *tr_create(uintptr_t handle);
int tr_video(tailrtc_t *rtc, uint8_t *bytes, size_t n, uint32_t ts, int keyframe);
int tr_connected(tailrtc_t *rtc);
