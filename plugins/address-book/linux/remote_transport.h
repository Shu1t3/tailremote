#pragma once
#include "../native/remote.h"
#include "tailrtc.h"
#include <stdbool.h>

// Prepared for the Linux host. The owner serializes offer/ready/packet/end
// and keeps this context alive until tailrtc_destroy has returned. No local
// discovery, listener, screen capture or input injection is started here.
typedef struct {
    TRBookRemoteFn call;
    uint64_t id;
    tailrtc_t *rtc;
} tr_book_path;

bool tr_book_path_offer(tr_book_path *path, TRBookRemoteFn call,
                        const TRBookEvent *offer, const tailrtc_config_t *config);
bool tr_book_path_receive(tr_book_path *path, int kind, const TRBookEvent *event);
// Notify the ABI only after TailRTC accepted the first video frame.
bool tr_book_path_started(const tr_book_path *path);
bool tr_book_path_input(const tr_book_path *path, const uint8_t *data, size_t length);
void tr_book_path_stop(tr_book_path *path);
