#include "tr_book.h"
#include "../native/book.h"
#include <dlfcn.h>
#include <limits.h>
#include <string.h>
#include <stdlib.h>
#include <unistd.h>

/* Load only from the executable directory. Never unload a Go runtime. */
static TRBookFn call;
static TRBookRemoteFn remote;
TRBookRemoteFn tr_book_remote(void) { return remote; }
static TRBookFreeFn release;
static char directory[PATH_MAX];

bool tr_book_load(const char *dir) {
    if (!dir || dir[0] != '/' || strlen(dir) >= sizeof(directory)) return false;
    if (call) return !strcmp(directory, dir);
    char path[PATH_MAX];
    ssize_t n = readlink("/proc/self/exe", path, sizeof(path));
    if (n <= 0 || (size_t)n >= sizeof(path)) return false;
    path[n] = 0;
    char *slash = strrchr(path, '/');
    if (!slash || (size_t)(slash-path) + sizeof("/libtrbook.so") > sizeof(path)) return false;
    strcpy(slash, "/libtrbook.so");
    void *lib = dlopen(path, RTLD_NOW | RTLD_LOCAL);
    if (!lib) return false;
    remote = (TRBookRemoteFn)dlsym(lib, "TRBookRemote");
    release = (TRBookFreeFn)dlsym(lib, "TRBookFree");
    if (!release) return false;
    strcpy(directory, dir);
    call = (TRBookFn)dlsym(lib, "TRBook");
    return call != NULL;
}

char *tr_book_call(const char *op, const char *a, const char *b, const char *c, const char *d) {
    if (!call) return NULL;
    char *raw = call(op, directory, a ? a : "", b ? b : "", c ? c : "", d ? d : "");
    if (!raw) return NULL;
    char *out = strdup(raw);
    release(raw);
    return out;
}

bool tr_book_ok(const char *op, const char *a, const char *b) {
    char *out = tr_book_call(op, a, b, NULL, NULL);
    bool ok = out && !strcmp(out, "OK");
    free(out);
    return ok;
}
