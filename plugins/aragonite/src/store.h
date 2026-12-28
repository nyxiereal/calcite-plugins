/* A dimension's records in region files of Aragonite's own. It knows nothing of Calcite: it reads and
 * writes through `AgFiles`, so the plugin, the offline tool and the tests share it.
 *
 * A region is one file, `r.X.Z.arag`, that's only added to. A save is a record of its own, compressed
 * fast. Once an area of 4 x 4 chunks has been quiet for a while its records are packed together, which
 * takes about a quarter of the room, and once enough of a file is out of date it's written anew. */
#ifndef ARAGONITE_STORE_H
#define ARAGONITE_STORE_H
#include <stddef.h>
#include <stdint.h>

enum { AG_OK = 0, AG_ABSENT = 1, AG_CORRUPT = 2, AG_FAILED = 3, AG_CONFLICT = 4, AG_LATER = 5 };
enum { AG_KINDS = 3 };

/* What the store reads and writes through. Each gives 0, or below 0 where it failed. Names are plain file names. */
typedef struct {
    void *of;
    /* The file's size, or -1 where there's none, or -2 where it can't be told. */
    int64_t (*size)(void *of, const char *name);
    /* Reads exactly `len` bytes. */
    int (*read)(void *of, const char *name, uint64_t at, uint8_t *to, size_t len);
    int (*write)(void *of, const char *name, uint64_t at, const uint8_t *from, size_t len);
    int (*sync)(void *of, const char *name);
    /* Both are all or nothing, and on the disk once they return. */
    int (*replace)(void *of, const char *name, const uint8_t *from, size_t len);
    int (*rename)(void *of, const char *from, const char *to);
    int (*remove)(void *of, const char *name);
    /* Milliseconds on a clock that only goes on. */
    uint64_t (*now)(void *of);
    void (*log)(void *of, int level, const char *line);
} AgFiles;

typedef struct {
    /* How long an area has to be quiet before its first pack, and before it's packed again, in ms. */
    uint32_t settle_ms, resettle_ms;
    /* The most decoded packs to keep, in bytes. */
    size_t cache_bytes;
    /* zstd's level for a fresh save. */
    int level;
} AgSettings;
extern const AgSettings AG_DEFAULTS;

typedef struct {
    uint64_t reads, read_ahead_hits, cache_hits, decodes, saves, packs, rewrites, conflicts, corrupt;
    uint64_t raw_bytes_packed, packed_bytes; /* what went into packs and what came out */
    uint64_t regions_open, waiting_areas;
} AgStats;

typedef struct AgStore AgStore;
typedef struct { uint8_t *data; size_t len; } AgBytes;

AgStore *ag_store_open(AgFiles files, AgSettings settings);
void ag_store_free(AgStore *s);
const char *ag_store_error(AgStore *s);
const AgStats *ag_store_stats(AgStore *s);

/* The newest record of a chunk. `out` is the store's own and stays until its next call. A record that was
 * deleted is AG_OK with no bytes. AG_LATER, where `job` isn't NULL, says that a planned job is decoding it:
 * finish that one, then ask again. */
int ag_store_load(AgStore *s, int kind, int x, int z, uint8_t revision[16], AgBytes *out, uint64_t *job);
/* Says which chunks will be read soon, as x and z in turn, so `ag_store_plan` can have them decoded. */
void ag_store_ahead(AgStore *s, int kind, const int32_t *xz, int n);
/* Saves a record, or deletes it where `data` is NULL, if what's there is `base` (NULL for nothing). */
int ag_store_save(AgStore *s, int kind, int x, int z, const uint8_t *base, const uint8_t next[16], const uint8_t *data, size_t len);
/* Everything saved so far is on the disk once this gives AG_OK. */
int ag_store_flush(AgStore *s);
/* A bit for each of the region's chunks that has a record, deleted ones too. */
int ag_store_presence(AgStore *s, int kind, int rx, int rz, uint8_t bits[128]);
/* The regions with a record of the kind, as x and z in turn. Gives how many there are, even past `most`, or below 0. */
int ag_store_regions(AgStore *s, int kind, int32_t *out, int most);

/* Work for other threads. `plan` gives a job and its number, or 0 where there's nothing to do; it may do small
 * upkeep itself. `ag_job_work` does the job anywhere, with nothing of the store. `finish` takes what it made,
 * or NULL where it failed. */
uint64_t ag_store_plan(AgStore *s, int may_pack, AgBytes *job);
int ag_store_finish(AgStore *s, uint64_t job, const uint8_t *made, size_t len);
/* `out` is to be freed. */
int ag_job_work(const uint8_t *job, size_t len, AgBytes *out);

/* For tools: packs everything there is to pack in a region now and writes its file anew. */
int ag_store_settle_region(AgStore *s, int rx, int rz);
/* For tools: reads every record of a region. Gives how many are bad, or below 0. */
int ag_store_check_region(AgStore *s, int rx, int rz, uint64_t *records);
int ag_region_name(const char *name, int *rx, int *rz);
#endif
