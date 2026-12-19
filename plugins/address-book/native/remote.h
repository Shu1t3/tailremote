#pragma once
#include <stdint.h>
/* DLL ABI for one SYSTEM host. Caller owns all buffers for the duration of a
   call. Session IDs are opaque and change with every grant. No key crosses
   the boundary. All operations return -1 on failure. */
#define TR_BOOK_ABI 2
enum {
 TRB_VERSION=0, TRB_OPEN, TRB_STOP, TRB_STATUS, TRB_NEXT, TRB_ACTIVE,
 TRB_ANSWER=10, TRB_SEND, TRB_STARTED, TRB_FAILED, TRB_INPUT, TRB_STATS
};
enum {
 TRB_OFFER=1, TRB_READY, TRB_PACKET, TRB_END, TRB_QUALITY, TRB_AUDIO, TRB_DISPLAY
};
typedef struct {
 uint64_t id;
 int32_t a,b,length;
 uint8_t bytes[49152];
} TRBookEvent;
typedef int32_t (*TRBookRemoteFn)(int32_t version, int32_t op, uint64_t id,
                                void *buffer, int32_t size, int32_t a, int32_t b);
