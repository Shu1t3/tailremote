#include "tr_lan.h"
#include <arpa/inet.h>
#include <ifaddrs.h>
#include <limits.h>
#include <net/if.h>
#include <netinet/in.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
static bool lan_interface(const struct ifaddrs *ifa) {
    if (!ifa->ifa_addr || ifa->ifa_addr->sa_family != AF_INET || !ifa->ifa_netmask ||
        !(ifa->ifa_flags & IFF_UP) || (ifa->ifa_flags & (IFF_LOOPBACK | IFF_POINTOPOINT))) return false;
    const char *excluded[] = {"tailscale", "tun", "tap", "wg", "zt", "docker", "veth", "virbr"};
    for (size_t i = 0; i < sizeof(excluded)/sizeof(*excluded); ++i) {
        if (!strncmp(ifa->ifa_name, excluded[i], strlen(excluded[i]))) return false;
    }
    return true;
}

bool tr_lan_peer(const char *ip) {
    struct in_addr peer;
    if (!ip || inet_pton(AF_INET, ip, &peer) != 1) return false;
    if ((ntohl(peer.s_addr) >> 24) == 127) return true;
    struct ifaddrs *ifs = NULL;
    if (getifaddrs(&ifs) != 0) return false;
    bool ok = false;
    for (struct ifaddrs *it = ifs; it; it = it->ifa_next) {
        if (!lan_interface(it)) continue;
        uint32_t mask = ((struct sockaddr_in *)it->ifa_netmask)->sin_addr.s_addr;
        uint32_t local = ((struct sockaddr_in *)it->ifa_addr)->sin_addr.s_addr;
        if (mask && ((local ^ peer.s_addr) & mask) == 0) { ok = true; break; }
    }
    freeifaddrs(ifs);
    return ok;
}

size_t tr_local_ipv4s(char out[][64], size_t max_out) {
    if (!out || max_out == 0) return 0;
    struct ifaddrs *ifaddr = NULL;
    if (getifaddrs(&ifaddr) != 0 || !ifaddr) return 0;

    size_t count = 0;
    for (struct ifaddrs *ifa = ifaddr; ifa && count < max_out; ifa = ifa->ifa_next) {
        if (!lan_interface(ifa)) continue;
        struct sockaddr_in *sin = (struct sockaddr_in *)ifa->ifa_addr;
        char ip[64];
        if (!inet_ntop(AF_INET, &sin->sin_addr, ip, sizeof(ip))) continue;
        bool dup = false;
        for (size_t j = 0; j < count; ++j) {
            if (strcmp(out[j], ip) == 0) { dup = true; break; }
        }
        if (!dup) {
            snprintf(out[count++], 64, "%s", ip);
        }
    }
    freeifaddrs(ifaddr);
    return count;
}
