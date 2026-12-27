/* A dimension's folder on this machine's disk, for the tools. */
#ifndef ARAGONITE_FILES_H
#define ARAGONITE_FILES_H
#include "../src/store.h"
#include <errno.h>
#include <fcntl.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>

typedef struct { char dir[3072]; int writable, quiet; } Folder;

static int folder_path(void *of, const char *name, char out[4096]) { return snprintf(out, 4096, "%s/%s", ((Folder *)of)->dir, name) >= 4096; }
static int64_t folder_size(void *of, const char *name) {
    char p[4096];
    struct stat st;
    if (folder_path(of, name, p)) return -2;
    return stat(p, &st) ? errno == ENOENT ? -1 : -2 : st.st_size;
}
static int folder_read(void *of, const char *name, uint64_t at, uint8_t *to, size_t len) {
    char p[4096];
    int f = folder_path(of, name, p) ? -1 : open(p, O_RDONLY | O_CLOEXEC);
    if (f < 0) return -1;
    while (len) {
        ssize_t n = pread(f, to, len, (off_t)at);
        if (n <= 0) break;
        to += n; at += (uint64_t)n; len -= (size_t)n;
    }
    close(f);
    return len ? -1 : 0;
}
static int folder_put(void *of, const char *name, uint64_t at, const uint8_t *from, size_t len, int flags) {
    char p[4096];
    int f = !((Folder *)of)->writable || folder_path(of, name, p) ? -1 : open(p, O_WRONLY | O_CREAT | O_CLOEXEC | flags, 0644);
    if (f < 0) return -1;
    while (len) {
        ssize_t n = pwrite(f, from, len, (off_t)at);
        if (n <= 0) break;
        from += n; at += (uint64_t)n; len -= (size_t)n;
    }
    int bad = flags && fsync(f);
    return close(f) || bad || len ? -1 : 0;
}
static int folder_write(void *of, const char *name, uint64_t at, const uint8_t *from, size_t len) { return folder_put(of, name, at, from, len, 0); }
static int folder_sync(void *of, const char *name) {
    char p[4096];
    int f = folder_path(of, name, p) ? -1 : open(p, O_RDONLY | O_CLOEXEC);
    if (f < 0) return -1;
    int bad = fsync(f);
    return close(f) || bad ? -1 : 0;
}
static int folder_rename(void *of, const char *from, const char *to) {
    char a[4096], b[4096];
    if (!((Folder *)of)->writable || folder_path(of, from, a) || folder_path(of, to, b) || rename(a, b)) return -1;
    return folder_sync(of, ".");
}
static int folder_replace(void *of, const char *name, const uint8_t *from, size_t len) {
    char fresh[256];
    if (snprintf(fresh, sizeof fresh, "%s.tool", name) >= (int)sizeof fresh || folder_put(of, fresh, 0, from, len, O_TRUNC)) return -1;
    return folder_rename(of, fresh, name);
}
static int folder_remove(void *of, const char *name) {
    char p[4096];
    if (!((Folder *)of)->writable || folder_path(of, name, p)) return -1;
    return unlink(p) && errno != ENOENT ? -1 : 0;
}
static uint64_t folder_now(void *of) {
    struct timespec t;
    (void)of;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return (uint64_t)t.tv_sec * 1000 + (uint64_t)t.tv_nsec / 1000000;
}
static void folder_log(void *of, int level, const char *line) { (void)level; if (!((Folder *)of)->quiet) fprintf(stderr, "%s\n", line); }

/* The store in `dir`, which it only reads unless `writable`. `at` stays as long as the store does. */
static AgStore *folder_open(Folder *at, const char *dir, int writable, int quiet) {
    *at = (Folder){.writable = writable, .quiet = quiet};
    if (snprintf(at->dir, sizeof at->dir, "%s", dir) >= (int)sizeof at->dir) return NULL;
    return ag_store_open((AgFiles){at, folder_size, folder_read, folder_write, folder_sync, folder_replace, folder_rename, folder_remove, folder_now, folder_log}, AG_DEFAULTS);
}
#endif
