#pragma once
#include <stddef.h>
#include <stdbool.h>
#define TR_MAX_PEERS 64
size_t tr_local_ipv4s(char out[][64], size_t max_out);
bool tr_lan_peer(const char *ip);
