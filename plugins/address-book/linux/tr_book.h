#pragma once
#include <stdbool.h>
#include <stddef.h>

#include "tailhttp/tailhttp.h"

struct tr_host;
bool tr_book_load(const char *dir);
char *tr_book_call(const char *op, const char *a, const char *b, const char *c, const char *d);
bool tr_book_ok(const char *op, const char *a, const char *b);
void tr_book_host_start(struct tr_host *host);
void tr_book_host_stop(struct tr_host *host);
int tr_book_panel(int argc, char **argv);
void tr_book_launch(const char *name, const char *url);
bool tr_book_handled(struct tr_host *h, tailhttp_conn_t *conn, const tailhttp_req_t *req, const char *origin);
