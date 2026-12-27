#include "tr_host_internal.h"

/* Compatibility response for local clients. Remote devices live in the portal. */
void tr_host_handle_peers(tr_host_t *host, tailhttp_conn_t *conn, const tailhttp_req_t *req) {
    (void)host;
    (void)req;
    tailhttp_send_json(conn, 200, "[]", 2, "X-Discovery-Complete: 1\r\n");
}
