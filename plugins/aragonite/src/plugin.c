/* Aragonite as a Calcite storage provider: Calcite's storage calls (docs/plugins/STORAGE.md there) on one
 * side, `store.c` on the other. Every world and dimension has a store of its own, which Calcite calls from
 * one thread at a time. Jobs come on other threads and touch no store. */
#include "calcite_v1.h"
#include "store.h"
#include <pthread.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>

enum { FORMAT = 2, OPEN = 0, CLOSE, READ, SAVE, DELETE, FLUSH, PRESENCE, SCAN, AHEAD = 10, PLAN, WORK, FINISH, OFFERS_JOBS = 2, PIECE = 8 << 20, MOST = 16 << 20 };
#define NEEDS 0x1001bu /* ABI 1.27, the first with jobs */

typedef struct Dimension {
    struct Dimension *next;
    uint8_t world[16];
    char name[256];
    uint64_t handle, ctx;
    AgStore *store;
    uint8_t *in, *out;
    size_t in_cap, out_cap;
} Dimension;

/* Held only around the lists, never across a call to Calcite, which may not come back. */
static pthread_mutex_t lock = PTHREAD_MUTEX_INITIALIZER;
static Dimension *dimensions;

typedef struct WorkScratch {
    struct WorkScratch *next;
    uint8_t *in, *out;
    size_t in_cap, out_cap;
} WorkScratch;
static WorkScratch *scratch_pool;
static int scratch_count;

static WorkScratch *scratch_acquire(void) {
    WorkScratch *ws = NULL;
    pthread_mutex_lock(&lock);
    if (scratch_pool) { ws = scratch_pool; scratch_pool = ws->next; ws->next = NULL; scratch_count--; }
    pthread_mutex_unlock(&lock);
    return ws ? ws : calloc(1, sizeof *ws);
}

static void scratch_release(WorkScratch *ws) {
    if (!ws) return;
    int kept = 0;
    if (ws->in_cap <= (4u << 20) && ws->out_cap <= (4u << 20)) {
        pthread_mutex_lock(&lock);
        if (scratch_count < 32) { ws->next = scratch_pool; scratch_pool = ws; scratch_count++; kept = 1; }
        pthread_mutex_unlock(&lock);
    }
    if (!kept) { free(ws->in); free(ws->out); free(ws); }
}

__attribute__((destructor))
static void plugin_cleanup(void) {
    pthread_mutex_lock(&lock);
    WorkScratch *ws = scratch_pool;
    scratch_pool = NULL;
    scratch_count = 0;
    pthread_mutex_unlock(&lock);
    while (ws) {
        WorkScratch *next = ws->next;
        free(ws->in);
        free(ws->out);
        free(ws);
        ws = next;
    }
}

static uint32_t get32(const uint8_t *p) { return (uint32_t)p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24; }
static uint64_t get64(const uint8_t *p) { return get32(p) | (uint64_t)get32(p + 4) << 32; }
static void set32(uint8_t *p, uint32_t v) { for (int i = 0; i < 4; i++) p[i] = (uint8_t)(v >> i * 8); }
static void set64(uint8_t *p, uint64_t v) { set32(p, (uint32_t)v); set32(p + 4, (uint32_t)(v >> 32)); }

/* ---- the store's files, through Calcite ---- */
#define OF Dimension *d = of; const uint8_t *n = (const uint8_t *)name; size_t l = strlen(name)

static int64_t file_size(void *of, const char *name) {
    OF;
    uint64_t size = 0;
    int32_t code = calcite_v1_storage_file_size(d->ctx, d->handle, n, l, &size);
    return code == CALCITE_V1_STATUS_NOT_FOUND ? -1 : code < 0 ? -2 : (int64_t)size;
}
static int file_read(void *of, const char *name, uint64_t at, uint8_t *to, size_t len) {
    OF;
    for (size_t done = 0; done < len;) {
        uint32_t part = (uint32_t)(len - done < PIECE ? len - done : PIECE);
        if (calcite_v1_storage_file_read_at(d->ctx, d->handle, n, l, at + done, part, to + done, part) != (int32_t)part) return -1;
        done += part;
    }
    return 0;
}
static int file_write(void *of, const char *name, uint64_t at, const uint8_t *from, size_t len) {
    OF;
    for (size_t done = 0; done < len;) {
        size_t part = len - done < PIECE ? len - done : PIECE;
        if (calcite_v1_storage_file_write_at(d->ctx, d->handle, n, l, at + done, from + done, part) < 0) return -1;
        done += part;
    }
    return 0;
}
static int file_sync(void *of, const char *name) { OF; return calcite_v1_storage_file_sync(d->ctx, d->handle, n, l) < 0 ? -1 : 0; }
static int file_replace(void *of, const char *name, const uint8_t *from, size_t len) { OF; return calcite_v1_storage_file_replace(d->ctx, d->handle, n, l, from, len) < 0 ? -1 : 0; }
static int file_rename(void *of, const char *name, const char *to) { OF; return calcite_v1_storage_file_rename(d->ctx, d->handle, n, l, (const uint8_t *)to, strlen(to)) < 0 ? -1 : 0; }
static int file_remove(void *of, const char *name) { OF; int32_t code = calcite_v1_storage_file_remove(d->ctx, d->handle, n, l); return code < 0 && code != CALCITE_V1_STATUS_NOT_FOUND ? -1 : 0; }
static uint64_t now_ms(void *of) {
    struct timespec t;
    (void)of;
    clock_gettime(CLOCK_MONOTONIC, &t);
    return (uint64_t)t.tv_sec * 1000 + (uint64_t)t.tv_nsec / 1000000;
}
static void say(void *of, int level, const char *line) { Dimension *d = of; calcite_v1_log(d->ctx, level > 1 ? CALCITE_V1_LOG_LEVEL_ERROR : CALCITE_V1_LOG_LEVEL_WARN, (const uint8_t *)line, strlen(line)); }

/* ---- calls ---- */
static uint8_t *room(uint8_t **buf, size_t *cap, size_t n) {
    if (n > *cap) {
        size_t c = n + n / 4 + 4096;
        uint8_t *b = realloc(*buf, c);
        if (!b) return NULL;
        *buf = b;
        *cap = c;
    }
    return *buf;
}

static int32_t give(uint64_t ctx, const uint8_t *out, size_t len) { return calcite_v1_invocation_output(ctx, out, len); }

static int32_t give_words(uint64_t ctx, const uint8_t *head, size_t lead, const char *why) {
    uint8_t out[512];
    size_t n = strlen(why);
    if (n > sizeof out - 16) n = sizeof out - 16;
    memcpy(out, head, lead);
    set32(out + lead, (uint32_t)n);
    memcpy(out + lead + 4, why, n);
    return give(ctx, out, lead + 4 + n);
}
static int32_t give_failure(uint64_t ctx, const char *why) { return give_words(ctx, (const uint8_t[]){3, 0}, 2, why); }

static int32_t give_code(Dimension *d, int code) {
    if (code == AG_CORRUPT) return give_words(d->ctx, (const uint8_t[]){2}, 1, ag_store_error(d->store));
    if (code == AG_CONFLICT) return give(d->ctx, (const uint8_t[]){4}, 1);
    return give_failure(d->ctx, ag_store_error(d->store));
}

static void end(Dimension *d) {
    ag_store_free(d->store);
    free(d->in);
    free(d->out);
    free(d);
}

static Dimension *take_out(uint64_t handle, const uint8_t *world, const char *name) {
    pthread_mutex_lock(&lock);
    Dimension **p = &dimensions, *d;
    while ((d = *p) && !(world ? !memcmp(d->world, world, 16) && !strcmp(d->name, name) : d->handle == handle)) p = &d->next;
    if (d) *p = d->next;
    pthread_mutex_unlock(&lock);
    return d;
}

static int32_t open_store(uint64_t ctx, const uint8_t *in, uint32_t len) {
    /* 16 bytes of world, the dimension's name, the format and the store's handle. */
    if (len < 28) return -1;
    uint32_t n = get32(in + 24);
    if (len != 40 + n || n >= sizeof ((Dimension *)0)->name || memchr(in + 28, 0, n)) return -1;
    if (get32(in + 28 + n) != FORMAT) return give_failure(ctx, "this Aragonite doesn't read that format");
    Dimension *d = calloc(1, sizeof *d);
    if (!d) return give_failure(ctx, "out of memory");
    memcpy(d->world, in + 8, 16);
    memcpy(d->name, in + 28, n);
    d->handle = get64(in + 32 + n);
    d->ctx = ctx;
    /* One that a call of Calcite's never came back to. Calcite has given up on it. */
    Dimension *old = take_out(0, d->world, d->name);
    if (old) end(old);
    AgFiles files = {d, file_size, file_read, file_write, file_sync, file_replace, file_rename, file_remove, now_ms, say};
    d->store = ag_store_open(files, AG_DEFAULTS);
    if (!d->store) { free(d); return give_failure(ctx, "out of memory"); }
    pthread_mutex_lock(&lock);
    d->next = dimensions;
    dimensions = d;
    pthread_mutex_unlock(&lock);
    return give(ctx, (const uint8_t[]){0, OFFERS_JOBS, 0, 0, 0}, 5);
}

static int32_t work(uint64_t ctx, WorkScratch *ws, const uint8_t *in, uint32_t len) {
    AgBytes made;
    if (len < 12 || get32(in + 8) != len - 12) return -1;
    /* Reserve 21 bytes so both the WORK reply (+5) and subsequent FINISH input (+21) fit in MOST. */
    if (ag_job_work(in + 12, len - 12, &made) || made.len > MOST - 21) { free(made.data); return give_failure(ctx, "the job can't be done"); }
    uint8_t *out = ws ? room(&ws->out, &ws->out_cap, made.len + 5) : malloc(made.len + 5);
    int32_t code = -1;
    if (out) {
        out[0] = 0;
        set32(out + 1, (uint32_t)made.len);
        memcpy(out + 5, made.data, made.len);
        code = give(ctx, out, 5 + made.len);
    }
    free(made.data);
    if (!ws) free(out);
    return code;
}

static int32_t save(Dimension *d, const uint8_t *in, uint32_t len, int deletes) {
    /* The key, the sequence, whether there's a base, the base, the new revision and the record. */
    if (len < 26) return -1;
    size_t at = in[25] ? 42 : 26;
    if (in[25] > 1 || len < at + 16) return -1;
    const uint8_t *base = in[25] ? in + 26 : NULL, *next = in + at;
    const uint8_t *data = NULL;
    size_t size = 0;
    at += 16;
    if (deletes ? len != at : len < at + 4 || get32(in + at) != len - at - 4) return -1;
    if (!deletes) { data = in + at + 4; size = len - at - 4; }
    int code = ag_store_save(d->store, in[8], (int32_t)get32(in + 9), (int32_t)get32(in + 13), base, next, data, size);
    if (code) return give_code(d, code);
    uint8_t out[17] = {0};
    memcpy(out + 1, next, 16);
    return give(d->ctx, out, 17);
}

static int32_t load(Dimension *d, const uint8_t *in) {
    uint8_t revision[16];
    AgBytes got;
    uint64_t job = 0;
    int code = ag_store_load(d->store, in[8], (int32_t)get32(in + 9), (int32_t)get32(in + 13), revision, &got, &job);
    if (code == AG_ABSENT) return give(d->ctx, (const uint8_t[]){1}, 1);
    if (code == AG_LATER) { uint8_t later[9] = {5}; set64(later + 1, job); return give(d->ctx, later, 9); }
    if (code) return give_code(d, code);
    uint8_t *out = room(&d->out, &d->out_cap, 21 + got.len);
    if (!out) return give_failure(d->ctx, "out of memory");
    out[0] = 0;
    memcpy(out + 1, revision, 16);
    set32(out + 17, (uint32_t)got.len);
    if (got.len) memcpy(out + 21, got.data, got.len);
    return give(d->ctx, out, 21 + got.len);
}

static int32_t scan(Dimension *d, int kind) {
    int32_t *xz = NULL;
    int n = ag_store_regions(d->store, kind, NULL, 0);
    if (n < 0) return give_code(d, AG_FAILED);
    uint8_t *out = room(&d->out, &d->out_cap, 5 + (size_t)n * 8);
    if (!out || (n && !(xz = malloc((size_t)n * 8)))) return give_failure(d->ctx, "out of memory");
    ag_store_regions(d->store, kind, xz, n);
    out[0] = 0;
    set32(out + 1, (uint32_t)n);
    for (int i = 0; i < n * 2; i++) set32(out + 5 + i * 4, (uint32_t)xz[i]);
    free(xz);
    return give(d->ctx, out, 5 + (size_t)n * 8);
}

static int32_t plan(Dimension *d, int upkeep) {
    AgBytes job;
    uint64_t id = ag_store_plan(d->store, upkeep, &job);
    if (id && job.len > MOST - 17) { free(job.data); ag_store_finish(d->store, id, NULL, 0); id = 0; job.data = NULL; job.len = 0; }
    uint8_t *out = room(&d->out, &d->out_cap, 17 + job.len);
    if (!out) {
        free(job.data);
        if (id) ag_store_finish(d->store, id, NULL, 0);
        return -1;
    }
    out[0] = 0;
    set64(out + 1, id);
    set32(out + 9, 500);
    set32(out + 13, (uint32_t)job.len);
    if (job.len) memcpy(out + 17, job.data, job.len);
    size_t len = 17 + job.len;
    free(job.data);
    int32_t rc = give(d->ctx, out, len);
    if (rc < 0 && id) ag_store_finish(d->store, id, NULL, 0);
    return rc;
}

static int32_t call(Dimension *d, const uint8_t *in, uint32_t len) {
    uint32_t op = get32(in + 4);
    int kind = len > 8 ? in[8] : 0;
    if (((op >= READ && op <= DELETE) || (op >= PRESENCE && op <= AHEAD)) && (len < 9 || kind >= AG_KINDS)) return -1;
    switch (op) {
    case READ: return len == 17 ? load(d, in) : -1;
    case SAVE: return save(d, in, len, 0);
    case DELETE: return save(d, in, len, 1);
    case FLUSH: {
        if (len != 16) return -1;
        int code = ag_store_flush(d->store);
        if (code) return give_code(d, code);
        uint8_t out[9] = {0};
        memcpy(out + 1, in + 8, 8);
        return give(d->ctx, out, 9);
    }
    case PRESENCE: {
        uint8_t out[129] = {0};
        if (len != 17) return -1;
        int code = ag_store_presence(d->store, kind, (int32_t)get32(in + 9), (int32_t)get32(in + 13), out + 1);
        return code ? give_code(d, code) : give(d->ctx, out, 129);
    }
    case SCAN: return len == 9 ? scan(d, kind) : -1;
    case AHEAD: {
        if (len < 13 || (len - 13) % 8 || get32(in + 9) != (len - 13) / 8) return -1;
        int n = (int)((len - 13) / 8);
        int32_t xz[128];
        for (int i = 0; i < n; i += 64) {
            int part = n - i < 64 ? n - i : 64;
            for (int j = 0; j < part * 2; j++) xz[j] = (int32_t)get32(in + 13 + i * 8 + j * 4);
            ag_store_ahead(d->store, kind, xz, part);
        }
        return give(d->ctx, (const uint8_t[]){0}, 1);
    }
    case PLAN: return len == 9 ? plan(d, in[8]) : -1;
    case FINISH: {
        if (len < 21 || get32(in + 17) != len - 21) return -1;
        /* What didn't come of it is tried again later, or done as it's read. */
        ag_store_finish(d->store, get64(in + 8), in[16] ? in + 21 : NULL, len - 21);
        return give(d->ctx, (const uint8_t[]){0}, 1);
    }
    default: return -1;
    }
}

CALCITE_V1_EXPORT uint32_t calcite_v1_plugin_abi(void) { return CALCITE_V1_ABI_VERSION; }

CALCITE_V1_EXPORT int32_t calcite_v1_on_load(uint64_t ctx) {
    static const char target[] = "aragonite:world", old[] = "This Calcite is too old for Aragonite, which needs plugin API 1.27.";
    uint32_t version = 0;
    uint64_t claim;
    if (calcite_v1_abi_version(ctx, &version) < 0 || version < NEEDS) {
        calcite_v1_log(ctx, CALCITE_V1_LOG_LEVEL_ERROR, (const uint8_t *)old, sizeof old - 1);
        return CALCITE_V1_STATUS_UNSUPPORTED;
    }
    int32_t code = calcite_v1_storage_claim(ctx, (const uint8_t *)target, sizeof target - 1, FORMAT, &claim);
    /* A server none of whose worlds a plugin keeps offers no storage. */
    return code == CALCITE_V1_STATUS_UNSUPPORTED ? 0 : code;
}

CALCITE_V1_EXPORT int32_t calcite_v1_on_call(uint64_t ctx, uint32_t kind, uint64_t target, uint32_t len) {
    (void)target;
    if (kind != CALCITE_V1_CALL_KIND_PROVIDER || len < 8) return CALCITE_V1_STATUS_UNSUPPORTED;
    /* A small look first, as a worker has no store and so no buffer of its own. */
    uint64_t handle = 0;
    Dimension *d = NULL;
    int has = calcite_v1_storage_current_handle(ctx, &handle) == 0;
    if (has) {
        pthread_mutex_lock(&lock);
        for (d = dimensions; d && d->handle != handle; d = d->next) {}
        pthread_mutex_unlock(&lock);
    }
    WorkScratch *ws = d ? NULL : scratch_acquire();
    uint8_t *in = d ? room(&d->in, &d->in_cap, len) : (ws ? room(&ws->in, &ws->in_cap, len) : NULL);
    int32_t code = -1;
    if (!in || calcite_v1_invocation_input(ctx, in, len) != (int32_t)len || get32(in) != 1) goto done;
    uint32_t op = get32(in + 4);
    if (op == OPEN) code = open_store(ctx, in, len);
    else if (op == WORK) code = work(ctx, ws, in, len);
    else if (d) {
        d->ctx = ctx;
        if (op == CLOSE) {
            /* Calcite has flushed it. */
            d = take_out(handle, NULL, NULL);
            in = NULL;
            if (d) end(d);
            code = give(ctx, (const uint8_t[]){0}, 1);
        } else code = call(d, in, len);
    }
done:
    scratch_release(ws);
    return code;
}
