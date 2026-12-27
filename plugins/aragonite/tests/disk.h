/* A disk that can lose power: what wasn't synced may be on it, in part, or not. */
#ifndef DISK_H
#define DISK_H
#include "../src/store.h"
#include <assert.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
typedef struct { char name[64]; uint8_t *now, *safe; size_t len, safe_len; int there, safe_there; } File;
typedef struct { File f[512]; int n; uint64_t clock; int fail_in; long writes; int quiet; } Disk;
static uint64_t rng = 88172645463325252ull;
static uint64_t rnd(void) { rng ^= rng << 13; rng ^= rng >> 7; rng ^= rng << 17; return rng; }
static File *disk_file(Disk *d, const char *name, int make) {
    for (int i = 0; i < d->n; i++) if (!strcmp(d->f[i].name, name)) return &d->f[i];
    if (!make) return NULL;
    assert(d->n < 512);
    File *f = &d->f[d->n++];
    memset(f, 0, sizeof *f);
    snprintf(f->name, sizeof f->name, "%s", name);
    return f;
}
static int broken(Disk *d) { return d->fail_in > 0 && --d->fail_in == 0; }
static int64_t d_size(void *of, const char *n) { File *f = disk_file(of, n, 0); return f && f->there ? (int64_t)f->len : -1; }
static int d_read(void *of, const char *n, uint64_t at, uint8_t *to, size_t len) { File *f = disk_file(of, n, 0); if (broken(of) || !f || !f->there || at + len > f->len) return -1; memcpy(to, f->now + at, len); return 0; }
static void grow(File *f, size_t len) { if (len > f->len) { f->now = realloc(f->now, len + 1); memset(f->now + f->len, 0, len - f->len); f->len = len; } }
static int d_write(void *of, const char *n, uint64_t at, const uint8_t *from, size_t len) {
    Disk *d = of; File *f = disk_file(d, n, 1);
    d->writes++;
    f->there = 1;
    if (broken(d)) { size_t part = len ? rnd() % len : 0; grow(f, at + part); memcpy(f->now + at, from, part); return -1; }
    grow(f, at + len); memcpy(f->now + at, from, len); return 0;
}
static void keep_safe(File *f) { f->safe = realloc(f->safe, f->len + 1); if (f->len) memcpy(f->safe, f->now, f->len); f->safe_len = f->len; f->safe_there = f->there; }
static int d_sync(void *of, const char *n) { File *f = disk_file(of, n, 0); if (broken(of) || !f || !f->there) return -1; keep_safe(f); return 0; }
static int d_replace(void *of, const char *n, const uint8_t *from, size_t len) { if (broken(of)) return -1; File *f = disk_file(of, n, 1); f->len = 0; f->there = 1; grow(f, len); memcpy(f->now, from, len); keep_safe(f); return 0; }
static int d_rename(void *of, const char *a, const char *b) { File *f = disk_file(of, a, 0); if (broken(of) || !f || !f->there) return -1; int r = d_replace(of, b, f->now, f->len); f = disk_file(of, a, 0); f->there = f->safe_there = 0; f->len = f->safe_len = 0; return r; }
static int d_remove(void *of, const char *n) { File *f = disk_file(of, n, 0); if (f) { f->there = f->safe_there = 0; f->len = f->safe_len = 0; } return 0; }
static uint64_t d_now(void *of) { return ((Disk *)of)->clock; }
static void d_log(void *of, int level, const char *line) { if (!((Disk *)of)->quiet) printf("    log %d: %s\n", level, line); }
/* The power goes: each unsynced 512-byte sector is on the disk or it isn't, and so is how long a file is. */
__attribute__((unused)) static void lose_power(Disk *d) {
    for (int i = 0; i < d->n; i++) {
        File *f = &d->f[i];
        size_t len = f->safe_len;
        if (f->len > len && rnd() % 4) len += rnd() % (f->len - len + 1);
        uint8_t *b = calloc(1, len + 1);
        for (size_t at = 0; at < len; at += 512) {
            size_t n = len - at < 512 ? len - at : 512, old = at < f->safe_len ? (f->safe_len - at < n ? f->safe_len - at : n) : 0;
            if (rnd() % 3) memcpy(b + at, f->now + at, n); else if (old) memcpy(b + at, f->safe + at, old);
        }
        free(f->now);
        f->now = b; f->len = len;
        if (!f->safe_there && len == 0) f->there = 0;
        keep_safe(f);
    }
}
static AgFiles disk_files(Disk *d) { return (AgFiles){d, d_size, d_read, d_write, d_sync, d_replace, d_rename, d_remove, d_now, d_log}; }
#endif
