/* The Aragonite v2 pack codec: up to 16 NBT records of one 4 x 4 chunk area, coded together.
 *
 * Non-voxel NBT (chunk metadata, entities, POIs, palettes, and 64-cell vanilla biomes) is
 * schema-deduplicated, columnarized into typed streams and compressed with zstd, so entity and POI
 * packs decode in ~10 us. Block states, 4096-cell Calcite biomes, and sky/block light use a
 * decoupled L1-resident 3D predictor (vertical slice/row copy, unanimous run-length, and a 4 KiB
 * online pair-EWMA table) backed by 8-way interleaved 16-bit-refill 4-symbol rANS
 * (AVX2-accelerated under AG_NEWER). Heightmaps are reconstructed top-down from learned block-stop
 * bitsets during block decoding. Every operation is integer arithmetic, deterministic across all
 * architectures and compiler flags. */
#include "codec.h"
#ifdef AG_NEWER
#define ag_encode ag_encode_newer
#define ag_decode ag_decode_newer
#endif
#include "dictionary.h"
#include "../vendor/zstd.h"
#include <setjmp.h>
#include <stdatomic.h>
#include <stdlib.h>
#include <string.h>
#if defined(AG_NEWER) && defined(__x86_64__) && defined(__AVX2__)
#include <immintrin.h>
#define AG_AVX2 1
#endif

typedef uint8_t u8;
typedef uint16_t u16;
typedef uint32_t u32;
typedef uint64_t u64;
typedef int64_t i64;

#define INLINE static inline __attribute__((always_inline))
#define NOINLINE static __attribute__((noinline))
#define LIKELY(x) __builtin_expect(!!(x), 1)
#define UNLIKELY(x) __builtin_expect(!!(x), 0)

enum {
    VER_FULL = 20,
    VER_NBT = 21,
    MAX_DEPTH = 64,
    MAX_SECTIONS = 256,
    MAX_LAYERS = 256,
    MAX_STRINGS = 65535,
    MAX_STATES = 65535,
    MAX_SCHEMAS = 2048,
    MAX_PALS = 1024,
    MAX_NIDS = 1 << 20,
    MAX_TEXT = 64u << 20,
    MAX_NBT_GROUP = 64u << 20,
    MAX_RANS_CTX_SYM = 4u << 20,
    MAX_RANS_TOT_SYM = 8u << 20,
    SIDE = 66,
    LAYER = SIDE * SIDE,
    LSIDE = 18,
    LLAYER = LSIDE * LSIDE,
    NONE = 0xFFFF,
    LNONE8 = 0xFF,
    STR_HASH_BITS = 15,
    STR_HASH_SIZE = 1 << STR_HASH_BITS,
    STATE_HASH_BITS = 14,
    STATE_HASH_SIZE = 1 << STATE_HASH_BITS,
    SCHEMA_HASH_BITS = 12,
    SCHEMA_HASH_SIZE = 1 << SCHEMA_HASH_BITS,
    PAL_HASH_BITS = 11,
    PAL_HASH_SIZE = 1 << PAL_HASH_BITS,
    EDGE_HIST_SIZE = 4096,
    RANS_BITS = 12,
    RANS_SCALE = 1 << RANS_BITS,
    RANS_L = 1u << 16,
};

enum {
    S_NBT_SCHEMA = 0,
    S_NBT_STRUCT = 1,
    S_NBT_PAL = 2,
    S_NBT_STR = 3,
    S_NBT_INT = 4,
    S_NBT_RAW = 5,
    S_HEIGHT = 6,
    S_BLK_RUN = 7,
    S_BLK_MISS = 8,
    S_BIO_RUN = 9,
    S_BIO_MISS = 10,
    S_LGT_VAL = 11,
    S_RANS_HDR = 12,
    N_BUFS = 13,
};

enum {
    /* Blocks: 0..63 */
    CTX_BLK_SLICE = 0,      /* 0..3 */
    CTX_BLK_ROW_U = 4,      /* 4..7 */
    CTX_BLK_ROW_C = 8,      /* 8..13 */
    CTX_BLK_TRANS = 14,     /* 14..17 */
    CTX_BLK_EDGE = 18,      /* 18..49: 4 cases * 8 logit bins */

    /* Biomes: 50..71 */
    CTX_BIO_SLICE = 50,     /* 50..53 */
    CTX_BIO_ROW_U = 54,     /* 54..55 */
    CTX_BIO_ROW_C = 56,     /* 56..61 */
    CTX_BIO_TRANS = 62,     /* 62..63 */
    CTX_BIO_EDGE = 64,      /* 64..71: 4 cases * 2 hist */

    /* Light: 72..103 */
    CTX_LGT_UNIF = 72,      /* 72..73 */
    CTX_LGT_UDEF = 74,      /* 74..75 */
    CTX_LGT_SLICE = 76,     /* 76..77 */
    CTX_LGT_ROW = 78,       /* 78..79 */
    CTX_LGT_OPQ = 80,       /* 80..81: opaque block -> v==0 */
    CTX_LGT_EMIT = 82,      /* 82..83: emitter block -> v==15 */
    CTX_LGT_UNAN = 84,      /* 84..87 */
    CTX_LGT_EDGE = 88,      /* 88..103 */
    N_RANS_CTX = 104,
};

#ifdef AG_STATS
#ifndef AG_NEWER
double ag_stats[8];
#else
extern double ag_stats[8];
#endif
#endif

typedef struct { u8 *d; size_t n, cap; } Buf;
typedef struct { const u8 *p, *end; } Rd;
typedef struct { const u8 *ptr; u32 hash, len; } StrEnt;
typedef struct { u32 off, hash, len; } DynEnt;
typedef struct { u8 type; u32 key_id; } Field;
typedef struct { u32 start, n, hash; } Schema;
typedef struct { u32 start, n, hash; u8 type; } PalList;

typedef struct {
    int y;
    int nblocks, nbiomes;
    u32 pblocks, pbiomes;
    u8 *blocks, *biomes;
    u8 *block_light, *sky_light;
    i64 lblocks, lbiomes;
    int bblocks, bbiomes;
    u8 has_y;
} Section;

typedef struct { u8 *at; u32 key; } Heights;
typedef struct { int nsections, nheights; Section s[MAX_SECTIONS]; Heights h[8]; } Chunk;

struct AgCodec {
    ZSTD_CCtx *cctx;
    ZSTD_DCtx *dctx;
    Buf sb[N_BUFS];
    Rd sr[N_BUFS];
    Buf rb[N_RANS_CTX];
    const u8 *rp[N_RANS_CTX];
    const u8 *rp_end[N_RANS_CTX];
    Buf nbt_group, hdr, zbuf, rans_tmp;
    u8 *dec_nbt; size_t dec_nbt_cap;
    DynEnt *dyn_str; u32 dyn_str_n;
    u16 *dyn_str_slots;
    u32 *dyn_str_used; u32 dyn_str_used_n;
    DynEnt *states; u32 states_n;
    u16 *state_slots;
    u32 *state_used; u32 state_used_n;
    Schema *schemas; u32 nschemas;
    u16 *schema_slots;
    u32 *schema_used; u32 schema_used_n;
    Field *fields; u32 nfields, fields_cap;
    PalList *pals; u32 npals;
    u16 *pal_slots;
    u32 *pal_used; u32 pal_used_n;
    u32 pal_mtf[32][32]; u8 pal_mtf_n[32];
    u32 max_blk_state;
    u8 *text; u32 text_len, text_cap;
    u16 *ids; u32 nids, ids_cap;
    i64 last_int[512];
    Chunk *chunks;
    Section *sec_grid[16][MAX_LAYERS];
    int cx, cz;
    u8 *rec, *rec_end;
    int clean;
    u16 *vol; /* 18 * LAYER */
    u8 *blk_fp; size_t blk_fp_cap;
    u8 *light_vol;
    u8 *hstops; /* 8 * 8192 */
    u16 *hpred; /* 8 * 16 * 256 */
    u32 *hit_c, *pass_c; u32 hcnt_cap;
    u32 hkeys[8]; int nhk;
    u8 *out_data; size_t out_data_cap;
    u16 *g2l;   /* 65536 */
    u16 *trans; /* 65536 */
    u8 edge_hist[EDGE_HIST_SIZE];
    u8 trans_hist[512];
    int g2l_dirty;
    int newer;
    jmp_buf fail;
};

#define FAIL(c) longjmp((c)->fail, 1)

static const u8 LOGIT8[256] = {
    0,0,0,0,0,0,0,0, 1,1,1,1,1,1,1,1, 1,1,1,1,1,1,1,1, 1,1,1,1,
    2,2,2,2,2,2,2,2, 2,2,2,2,2,2,2,2, 2,2,2,2,2,2,2,2, 2,2,2,2, 2,2,2,2, 2,2,2,2,
    3,3,3,3,3,3,3,3, 3,3,3,3,3,3,3,3, 3,3,3,3,3,3,3,3, 3,3,3,3, 3,3,3,3,
    3,3,3,3,3,3,3,3, 3,3,3,3,3,3,3,3, 3,3,3,3,3,3,3,3, 3,3,3,3, 3,3,3,3,
    4,4,4,4,4,4,4,4, 4,4,4,4,4,4,4,4, 4,4,4,4,4,4,4,4, 4,4,4,4, 4,4,4,4,
    4,4,4,4,4,4,4,4, 4,4,4,4,4,4,4,4, 4,4,4,4,4,4,4,4, 4,4,4,4, 4,4,4,4,
    5,5,5,5,5,5,5,5, 5,5,5,5,5,5,5,5, 5,5,5,5,5,5,5,5, 5,5,5,5, 5,5,5,5, 5,5,5,5,
    6,6,6,6,6,6,6,6, 6,6,6,6,6,6,6,6, 6,6,6,6, 7,7,7,7,7,7,7,7
};

/* ---- numbers & hashing ---- */
INLINE u32 be16(const u8 *p) { return (u32)p[0] << 8 | p[1]; }
INLINE u32 be32(const u8 *p) { return (u32)p[0] << 24 | (u32)p[1] << 16 | (u32)p[2] << 8 | p[3]; }
INLINE u64 be64(const u8 *p) { return (u64)be32(p) << 32 | be32(p + 4); }
INLINE void put16(u8 *p, u32 v) { p[0] = (u8)(v >> 8); p[1] = (u8)v; }
INLINE void put32(u8 *p, u32 v) { p[0] = (u8)(v >> 24); p[1] = (u8)(v >> 16); p[2] = (u8)(v >> 8); p[3] = (u8)v; }
INLINE void put64(u8 *p, u64 v) { put32(p, (u32)(v >> 32)); put32(p + 4, (u32)v); }
INLINE u16 le16(const u8 *p) { return (u16)((u32)p[0] | (u32)p[1] << 8); }
INLINE u32 le32(const u8 *p) { return (u32)p[0] | (u32)p[1] << 8 | (u32)p[2] << 16 | (u32)p[3] << 24; }
INLINE void put_le16(u8 *p, u16 v) { p[0] = (u8)v; p[1] = (u8)(v >> 8); }
INLINE void put_le32(u8 *p, u32 v) { p[0] = (u8)v; p[1] = (u8)(v >> 8); p[2] = (u8)(v >> 16); p[3] = (u8)(v >> 24); }
INLINE u64 zig(i64 v) { return ((u64)v << 1) ^ (u64)(v >> 63); }
INLINE i64 zag(u64 v) { return (i64)(v >> 1) ^ -(i64)(v & 1); }
INLINE int log2_up(int n) { int b = 0; while (1 << b < n) b++; return b; }
INLINE u32 longs_of(int cells, int bits) { int per = 64 / bits; return (u32)((cells + per - 1) / per); }

INLINE u32 mix2(u32 a, u32 b) { u32 h = (a ^ (b * 0x9E3779B1u)) * 0x85EBCA77u; return h ^ (h >> 15); }
INLINE u32 mix3(u32 a, u32 b, u32 d) { return mix2(mix2(a, b), d); }

INLINE u32 hash_bytes(const u8 *p, u32 n) {
    u32 h = 2166136261u ^ n;
    while (n >= 4) {
        u32 w = (u32)p[0] | ((u32)p[1] << 8) | ((u32)p[2] << 16) | ((u32)p[3] << 24);
        h = (h ^ w) * 0x85EBCA77u;
        h ^= h >> 13;
        p += 4;
        n -= 4;
    }
    while (n--) h = (h ^ *p++) * 16777619u;
    return h ^ (h >> 16);
}

INLINE void need(AgCodec *c, const u8 *p, size_t n) {
    if (UNLIKELY((size_t)(c->rec_end - p) < n)) FAIL(c);
}

/* ---- growable byte buffers & safe readers ---- */
static void buf_grow(AgCodec *c, Buf *b, size_t need_n) {
    if (need_n > SIZE_MAX - b->n) FAIL(c);
    size_t want = b->n + need_n;
    if (want <= b->cap) return;
    size_t cap = b->cap ? b->cap * 2 : 4096;
    while (cap < want) {
        if (cap > SIZE_MAX / 2) { cap = want; break; }
        cap *= 2;
    }
    u8 *d = realloc(b->d, cap);
    if (!d) FAIL(c);
    b->d = d;
    b->cap = cap;
}

INLINE void buf_u8(AgCodec *c, Buf *b, u8 v) {
    if (UNLIKELY(b->n >= b->cap)) buf_grow(c, b, 1);
    b->d[b->n++] = v;
}

INLINE void buf_bytes(AgCodec *c, Buf *b, const void *p, size_t n) {
    if (!n) return;
    if (UNLIKELY(n > b->cap - b->n)) buf_grow(c, b, n);
    memcpy(b->d + b->n, p, n);
    b->n += n;
}

INLINE void buf_var32(AgCodec *c, Buf *b, u32 v) {
    if (UNLIKELY(5 > b->cap - b->n)) buf_grow(c, b, 5);
    while (v >= 0x80) { b->d[b->n++] = (u8)(v | 0x80); v >>= 7; }
    b->d[b->n++] = (u8)v;
}

INLINE void buf_var64(AgCodec *c, Buf *b, u64 v) {
    if (UNLIKELY(10 > b->cap - b->n)) buf_grow(c, b, 10);
    while (v >= 0x80) { b->d[b->n++] = (u8)(v | 0x80); v >>= 7; }
    b->d[b->n++] = (u8)v;
}

INLINE u8 rd_u8(AgCodec *c, Rd *r) {
    if (UNLIKELY(r->p >= r->end)) FAIL(c);
    return *r->p++;
}

INLINE void rd_bytes(AgCodec *c, Rd *r, void *dst, size_t n) {
    if (UNLIKELY((size_t)(r->end - r->p) < n)) FAIL(c);
    if (n) memcpy(dst, r->p, n);
    r->p += n;
}

INLINE u32 rd_var32(AgCodec *c, Rd *r) {
    u32 v = 0;
    for (int s = 0; s < 35; s += 7) {
        if (UNLIKELY(r->p >= r->end)) FAIL(c);
        u8 b = *r->p++;
        if (s == 28 && (b & 0xF0u)) FAIL(c);
        v |= (u32)(b & 0x7Fu) << s;
        if (!(b & 0x80u)) return v;
    }
    FAIL(c);
}

INLINE u64 rd_var64(AgCodec *c, Rd *r) {
    u64 v = 0;
    for (int s = 0; s < 70; s += 7) {
        if (UNLIKELY(r->p >= r->end)) FAIL(c);
        u8 b = *r->p++;
        if (s == 63 && (b & 0xFEu)) FAIL(c);
        v |= (u64)(b & 0x7Fu) << s;
        if (!(b & 0x80u)) return v;
    }
    FAIL(c);
}

/* ---- 8-way interleaved 16-bit-refill 4-symbol rANS ---- */
static void normalize4(const u32 cnt[4], u16 freq[4]) {
    u64 tot = (u64)cnt[0] + cnt[1] + cnt[2] + cnt[3];
    if (!tot) { freq[0] = RANS_SCALE; freq[1] = freq[2] = freq[3] = 0; return; }
    int active = 0, best = 0;
    u32 sum = 0;
    for (int i = 0; i < 4; i++) {
        if (!cnt[i]) { freq[i] = 0; continue; }
        active++;
        u32 f = (u32)(((u64)cnt[i] * RANS_SCALE + tot / 2) / tot);
        if (f == 0) f = 1;
        freq[i] = (u16)f;
        sum += f;
        if (cnt[i] > cnt[best]) best = i;
    }
    if (active == 1) {
        for (int i = 0; i < 4; i++) freq[i] = cnt[i] ? RANS_SCALE : 0;
        return;
    }
    while (sum > RANS_SCALE) {
        int pick = -1;
        for (int i = 0; i < 4; i++)
            if (freq[i] > 1 && (pick < 0 || freq[i] > freq[pick])) pick = i;
        freq[pick]--;
        sum--;
    }
    while (sum < RANS_SCALE) { freq[best]++; sum++; }
}

static const u8 *rans8_encode_all(AgCodec *c, Buf *hdr, size_t *len_out) {
    u16 freq[N_RANS_CTX][4], cdf[N_RANS_CTX][4];
    u8 active_mask[N_RANS_CTX] = {0};
    u32 n_nonempty = 0;
    for (int ctx = 0; ctx < N_RANS_CTX; ctx++) if (c->rb[ctx].n) n_nonempty++;
    buf_var32(c, hdr, n_nonempty);
    size_t max_bytes = 64;
    u64 tot_sym = 0;
    for (int ctx = 0; ctx < N_RANS_CTX; ctx++) {
        size_t n = c->rb[ctx].n;
        if (!n) continue;
        if (n > MAX_RANS_CTX_SYM) FAIL(c);
        tot_sym += n;
        if (tot_sym > MAX_RANS_TOT_SYM) FAIL(c);
        u32 cnt[4] = {0};
        const u8 *d = c->rb[ctx].d;
        for (size_t i = 0; i < n; i++) cnt[d[i] & 3u]++;
        normalize4(cnt, freq[ctx]);
        u32 cur = 0;
        u8 mask = 0;
        for (int s = 0; s < 4; s++) {
            cdf[ctx][s] = (u16)cur;
            cur += freq[ctx][s];
            if (freq[ctx][s]) mask |= (u8)(1u << s);
        }
        active_mask[ctx] = mask;
        buf_u8(c, hdr, (u8)ctx);
        buf_var32(c, hdr, (u32)n);
        buf_u8(c, hdr, mask);
        int nb = __builtin_popcount(mask);
        if (nb > 1) {
            /* Worst case: 2 bytes per symbol + slack */
            if (n > (SIZE_MAX - max_bytes - 32) / 2) FAIL(c);
            max_bytes += n * 2 + 16;
            int left = nb - 1;
            for (int s = 0; s < 4 && left; s++)
                if ((mask >> s) & 1) { buf_var32(c, hdr, freq[ctx][s]); left--; }
        }
    }
    c->rans_tmp.n = 0;
    if (max_bytes + 64 > c->rans_tmp.cap) buf_grow(c, &c->rans_tmp, max_bytes + 64);
    u8 *end = c->rans_tmp.d + max_bytes + 64;
    u8 *ptr = end;
    u32 st[8];
    for (int l = 0; l < 8; l++) st[l] = RANS_L;
    for (int ctx = N_RANS_CTX - 1; ctx >= 0; ctx--) {
        if (__builtin_popcount(active_mask[ctx]) <= 1) continue;
        const u8 *d = c->rb[ctx].d;
        size_t n = c->rb[ctx].n;
        const u16 *fr = freq[ctx], *cd = cdf[ctx];
        for (size_t i = n; i-- > 0;) {
            int lane = (int)(i & 7u);
            u8 s = d[i] & 3u;
            u32 f = fr[s], start = cd[s], x = st[lane];
            u32 x_max = ((RANS_L >> RANS_BITS) << 16) * f;
            if (x >= x_max) { ptr -= 2; put_le16(ptr, (u16)x); x >>= 16; }
            st[lane] = ((x / f) << RANS_BITS) + (x % f) + start;
        }
    }
    for (int lane = 7; lane >= 0; lane--) { ptr -= 4; put_le32(ptr, st[lane]); }
    *len_out = (size_t)(end - ptr);
    return ptr;
}

static void rans8_decode_all(AgCodec *c, Rd *hr, const u8 *in, size_t len) {
    u32 n_nonempty = rd_var32(c, hr);
    if (n_nonempty > N_RANS_CTX) FAIL(c);
    u16 freq[N_RANS_CTX][4] = {{0}}, cdf[N_RANS_CTX][4] = {{0}};
    u8 active_mask[N_RANS_CTX] = {0}, seen[N_RANS_CTX] = {0};
    u32 counts[N_RANS_CTX] = {0};
    u64 tot_sym = 0;
    for (int ctx = 0; ctx < N_RANS_CTX; ctx++) c->rb[ctx].n = 0;
    for (u32 i = 0; i < n_nonempty; i++) {
        u8 ctx = rd_u8(c, hr);
        if (ctx >= N_RANS_CTX || seen[ctx]) FAIL(c);
        seen[ctx] = 1;
        u32 n = rd_var32(c, hr);
        u8 mask = rd_u8(c, hr);
        if (n == 0 || n > MAX_RANS_CTX_SYM || mask == 0 || mask > 15) FAIL(c);
        tot_sym += n;
        if (tot_sym > MAX_RANS_TOT_SYM) FAIL(c);
        counts[ctx] = n;
        active_mask[ctx] = mask;
        int nb = __builtin_popcount(mask);
        if (nb == 1) {
            freq[ctx][__builtin_ctz(mask)] = RANS_SCALE;
        } else {
            u32 sum = 0;
            int left = nb - 1, last_s = 0;
            for (int s = 0; s < 4; s++) if ((mask >> s) & 1) {
                if (left) {
                    u32 f = rd_var32(c, hr);
                    if (f == 0 || f >= RANS_SCALE || sum + f >= RANS_SCALE) FAIL(c);
                    freq[ctx][s] = (u16)f;
                    sum += f;
                    left--;
                } else last_s = s;
            }
            if (sum >= RANS_SCALE) FAIL(c);
            freq[ctx][last_s] = (u16)(RANS_SCALE - sum);
        }
        u32 cur = 0;
        for (int s = 0; s < 4; s++) { cdf[ctx][s] = (u16)cur; cur += freq[ctx][s]; }
    }
    if (hr->p != hr->end) FAIL(c);
    if (len < 32) FAIL(c);
    const u8 *ptr = in, *in_end = in + len;
    u32 st[8];
    for (int l = 0; l < 8; l++) {
        st[l] = le32(ptr);
        if (st[l] < RANS_L) FAIL(c);
        ptr += 4;
    }
    for (int ctx = 0; ctx < N_RANS_CTX; ctx++) {
        u32 n = counts[ctx];
        if (!n) continue;
        c->rb[ctx].n = 0;
        if (n > c->rb[ctx].cap) buf_grow(c, &c->rb[ctx], n);
        c->rb[ctx].n = n;
        u8 *dst = c->rb[ctx].d;
        int nb = __builtin_popcount(active_mask[ctx]);
        if (nb == 1) {
            memset(dst, __builtin_ctz(active_mask[ctx]), n);
            continue;
        }
        u32 c1 = cdf[ctx][1], c2 = cdf[ctx][2], c3 = cdf[ctx][3];
        const u16 *fr = freq[ctx], *cd = cdf[ctx];
        u32 i = 0;
#ifdef AG_AVX2
        __m256i vs = _mm256_loadu_si256((const __m256i *)st);
        const __m256i vmask = _mm256_set1_epi32(RANS_SCALE - 1);
        const __m256i vzero = _mm256_setzero_si256();
        if (nb == 2 && active_mask[ctx] == 3) {
            const __m256i vf0 = _mm256_set1_epi32((int)fr[0]);
            const __m256i vf1 = _mm256_set1_epi32((int)fr[1]);
            const __m256i vc1m1 = _mm256_set1_epi32((int)fr[0] - 1);
            for (; i + 8 <= n; i += 8) {
                __m256i slot = _mm256_and_si256(vs, vmask);
                __m256i ge = _mm256_cmpgt_epi32(slot, vc1m1);
                __m256i sym32 = _mm256_sub_epi32(vzero, ge);
                __m128i lo = _mm256_castsi256_si128(sym32), hi = _mm256_extracti128_si256(sym32, 1);
                __m128i pk16 = _mm_packs_epi32(lo, hi);
                _mm_storel_epi64((__m128i *)(dst + i), _mm_packus_epi16(pk16, pk16));
                __m256i fv = _mm256_blendv_epi8(vf0, vf1, ge);
                __m256i cv = _mm256_and_si256(vf0, ge);
                vs = _mm256_add_epi32(_mm256_mullo_epi32(fv, _mm256_srli_epi32(vs, RANS_BITS)), _mm256_sub_epi32(slot, cv));
                int rmask = _mm256_movemask_ps(_mm256_castsi256_ps(_mm256_cmpeq_epi32(_mm256_srli_epi32(vs, 16), vzero)));
                if (rmask) {
                    u32 tmp[8];
                    _mm256_storeu_si256((__m256i *)tmp, vs);
                    while (rmask) {
                        int l = __builtin_ctz((u32)rmask);
                        rmask &= rmask - 1;
                        if (UNLIKELY((size_t)(in_end - ptr) < 2)) FAIL(c);
                        tmp[l] = (tmp[l] << 16) | le16(ptr);
                        ptr += 2;
                    }
                    vs = _mm256_loadu_si256((const __m256i *)tmp);
                }
            }
        } else {
            const __m256i vc1 = _mm256_set1_epi32((int)c1 - 1);
            const __m256i vc2 = _mm256_set1_epi32((int)c2 - 1);
            const __m256i vc3 = _mm256_set1_epi32((int)c3 - 1);
            const __m256i vf_lut = _mm256_setr_epi32(fr[0], fr[1], fr[2], fr[3], 0, 0, 0, 0);
            const __m256i vc_lut = _mm256_setr_epi32(cd[0], cd[1], cd[2], cd[3], 0, 0, 0, 0);
            for (; i + 8 <= n; i += 8) {
                __m256i slot = _mm256_and_si256(vs, vmask);
                __m256i g1 = _mm256_cmpgt_epi32(slot, vc1);
                __m256i g2 = _mm256_cmpgt_epi32(slot, vc2);
                __m256i g3 = _mm256_cmpgt_epi32(slot, vc3);
                __m256i sym32 = _mm256_sub_epi32(vzero, _mm256_add_epi32(_mm256_add_epi32(g1, g2), g3));
                __m128i lo = _mm256_castsi256_si128(sym32), hi = _mm256_extracti128_si256(sym32, 1);
                __m128i pk16 = _mm_packs_epi32(lo, hi);
                _mm_storel_epi64((__m128i *)(dst + i), _mm_packus_epi16(pk16, pk16));
                __m256i fv = _mm256_permutevar8x32_epi32(vf_lut, sym32);
                __m256i cv = _mm256_permutevar8x32_epi32(vc_lut, sym32);
                vs = _mm256_add_epi32(_mm256_mullo_epi32(fv, _mm256_srli_epi32(vs, RANS_BITS)), _mm256_sub_epi32(slot, cv));
                int rmask = _mm256_movemask_ps(_mm256_castsi256_ps(_mm256_cmpeq_epi32(_mm256_srli_epi32(vs, 16), vzero)));
                if (rmask) {
                    u32 tmp[8];
                    _mm256_storeu_si256((__m256i *)tmp, vs);
                    while (rmask) {
                        int l = __builtin_ctz((u32)rmask);
                        rmask &= rmask - 1;
                        if (UNLIKELY((size_t)(in_end - ptr) < 2)) FAIL(c);
                        tmp[l] = (tmp[l] << 16) | le16(ptr);
                        ptr += 2;
                    }
                    vs = _mm256_loadu_si256((const __m256i *)tmp);
                }
            }
        }
        _mm256_storeu_si256((__m256i *)st, vs);
#else
        if (nb == 2 && active_mask[ctx] == 3) {
            u32 f0 = fr[0], f1 = fr[1];
            u32 s0 = st[0], s1 = st[1], s2 = st[2], s3 = st[3];
            u32 s4 = st[4], s5 = st[5], s6 = st[6], s7 = st[7];
#define STEP2(S, IDX) do { \
    u32 _sl = (S) & (RANS_SCALE - 1); \
    u8 _sym = (u8)(_sl >= f0); \
    dst[i + (IDX)] = _sym; \
    (S) = (_sym ? f1 : f0) * ((S) >> RANS_BITS) + _sl - (_sym ? f0 : 0); \
    if ((S) < RANS_L) { if (UNLIKELY((size_t)(in_end - ptr) < 2)) FAIL(c); (S) = ((S) << 16) | le16(ptr); ptr += 2; } \
} while (0)
            for (; i + 8 <= n; i += 8) {
                STEP2(s0, 0); STEP2(s1, 1); STEP2(s2, 2); STEP2(s3, 3);
                STEP2(s4, 4); STEP2(s5, 5); STEP2(s6, 6); STEP2(s7, 7);
            }
#undef STEP2
            st[0] = s0; st[1] = s1; st[2] = s2; st[3] = s3;
            st[4] = s4; st[5] = s5; st[6] = s6; st[7] = s7;
        } else {
            u32 s0 = st[0], s1 = st[1], s2 = st[2], s3 = st[3];
            u32 s4 = st[4], s5 = st[5], s6 = st[6], s7 = st[7];
#define STEP4(S, IDX) do { \
    u32 _sl = (S) & (RANS_SCALE - 1); \
    u8 _sym = (u8)((_sl >= c1) + (_sl >= c2) + (_sl >= c3)); \
    dst[i + (IDX)] = _sym; \
    (S) = (u32)fr[_sym] * ((S) >> RANS_BITS) + _sl - cd[_sym]; \
    if ((S) < RANS_L) { if (UNLIKELY((size_t)(in_end - ptr) < 2)) FAIL(c); (S) = ((S) << 16) | le16(ptr); ptr += 2; } \
} while (0)
            for (; i + 8 <= n; i += 8) {
                STEP4(s0, 0); STEP4(s1, 1); STEP4(s2, 2); STEP4(s3, 3);
                STEP4(s4, 4); STEP4(s5, 5); STEP4(s6, 6); STEP4(s7, 7);
            }
#undef STEP4
            st[0] = s0; st[1] = s1; st[2] = s2; st[3] = s3;
            st[4] = s4; st[5] = s5; st[6] = s6; st[7] = s7;
        }
#endif
        for (; i < n; i++) {
            int l = (int)(i & 7u);
            u32 x = st[l], sl = x & (RANS_SCALE - 1);
            u8 sym = (u8)((sl >= c1) + (sl >= c2) + (sl >= c3));
            dst[i] = sym;
            x = (u32)fr[sym] * (x >> RANS_BITS) + sl - cd[sym];
            if (x < RANS_L) {
                if (UNLIKELY((size_t)(in_end - ptr) < 2)) FAIL(c);
                x = (x << 16) | le16(ptr);
                ptr += 2;
            }
            st[l] = x;
        }
    }
    if (ptr != in_end) FAIL(c);
    for (int l = 0; l < 8; l++) if (st[l] != RANS_L) FAIL(c);
    for (int ctx = 0; ctx < N_RANS_CTX; ctx++) {
        c->rp[ctx] = c->rb[ctx].d;
        c->rp_end[ctx] = c->rb[ctx].n ? c->rb[ctx].d + c->rb[ctx].n : c->rb[ctx].d;
    }
}

/* ---- static base string dictionary (initialized once, thread-safely) ---- */
#ifndef AG_NEWER
static StrEnt base_str[4096];
static u32 base_str_n;
static u16 base_str_slots[STR_HASH_SIZE];
static _Atomic int base_state;

void ag_init_base_dict(void) {
    if (atomic_load_explicit(&base_state, memory_order_acquire) == 2) return;
    int expected = 0;
    if (atomic_compare_exchange_strong(&base_state, &expected, 1)) {
        const u8 *p = (const u8 *)DICTIONARY;
        while (*p && base_str_n < 4096) {
            u32 n = (u32)strlen((const char *)p);
            u32 h = hash_bytes(p, n);
            u32 i = h & (STR_HASH_SIZE - 1);
            int dup = 0;
            while (base_str_slots[i]) {
                StrEnt *e = &base_str[base_str_slots[i] - 1];
                if (e->hash == h && e->len == n && !memcmp(e->ptr, p, n)) { dup = 1; break; }
                i = (i + 1) & (STR_HASH_SIZE - 1);
            }
            if (!dup) {
                base_str[base_str_n] = (StrEnt){p, h, n};
                base_str_slots[i] = (u16)(++base_str_n);
            }
            p += n + 1;
        }
        atomic_store_explicit(&base_state, 2, memory_order_release);
    } else {
        while (atomic_load_explicit(&base_state, memory_order_acquire) != 2) {}
    }
}
const StrEnt *ag_base_str_ptr(u32 *n_out, const u16 **slots_out) {
    *n_out = base_str_n;
    *slots_out = base_str_slots;
    return base_str;
}
#else
void ag_init_base_dict(void);
const StrEnt *ag_base_str_ptr(u32 *n_out, const u16 **slots_out);
#endif

static void codec_reset(AgCodec *c) {
    for (int i = 0; i < N_BUFS; i++) c->sb[i].n = 0;
    for (int i = 0; i < N_RANS_CTX; i++) c->rb[i].n = 0;
    for (u32 i = 0; i < c->dyn_str_used_n; i++) c->dyn_str_slots[c->dyn_str_used[i]] = 0;
    c->dyn_str_used_n = c->dyn_str_n = 0;
    for (u32 i = 0; i < c->state_used_n; i++) c->state_slots[c->state_used[i]] = 0;
    c->state_used_n = c->states_n = c->max_blk_state = 0;
    for (u32 i = 0; i < c->schema_used_n; i++) c->schema_slots[c->schema_used[i]] = 0;
    c->schema_used_n = c->nschemas = c->nfields = 0;
    for (u32 i = 0; i < c->pal_used_n; i++) c->pal_slots[c->pal_used[i]] = 0;
    c->pal_used_n = c->npals = 0;
    memset(c->pal_mtf_n, 0, sizeof c->pal_mtf_n);
    c->text_len = c->nids = 0;
    memset(c->last_int, 0, sizeof c->last_int);
    for (int k = 0; k < 16; k++) c->chunks[k].nsections = c->chunks[k].nheights = 0;
    if (c->g2l_dirty) {
        memset(c->g2l, 0, 65536 * sizeof(u16));
        c->g2l_dirty = 0;
    }
}

static u32 text_alloc(AgCodec *c, const u8 *p, u32 n) {
    if (n > MAX_TEXT || c->text_len > MAX_TEXT - n) FAIL(c);
    if (c->text_len + n > c->text_cap) {
        u32 cap = c->text_cap ? c->text_cap : (1u << 18);
        while (cap < c->text_len + n) cap = cap > MAX_TEXT / 2 ? MAX_TEXT : cap * 2;
        u8 *d = realloc(c->text, cap);
        if (!d) FAIL(c);
        c->text = d;
        c->text_cap = cap;
    }
    u32 off = c->text_len;
    if (n) memcpy(c->text + off, p, n);
    c->text_len += n;
    return off;
}

INLINE u32 str_find_or_add(AgCodec *c, const u8 *p, u32 n, int *is_new) {
    u32 b_n; const u16 *b_slots;
    const StrEnt *b_str = ag_base_str_ptr(&b_n, &b_slots);
    u32 h = hash_bytes(p, n);
    u32 i = h & (STR_HASH_SIZE - 1);
    while (b_slots[i]) {
        const StrEnt *e = &b_str[b_slots[i] - 1];
        if (e->hash == h && e->len == n && !memcmp(e->ptr, p, n)) { *is_new = 0; return (u32)(b_slots[i] - 1); }
        i = (i + 1) & (STR_HASH_SIZE - 1);
    }
    i = h & (STR_HASH_SIZE - 1);
    while (c->dyn_str_slots[i]) {
        DynEnt *e = &c->dyn_str[c->dyn_str_slots[i] - 1];
        if (e->hash == h && e->len == n && !memcmp(c->text + e->off, p, n)) { *is_new = 0; return b_n + (u32)(c->dyn_str_slots[i] - 1); }
        i = (i + 1) & (STR_HASH_SIZE - 1);
    }
    if (c->dyn_str_n >= MAX_STRINGS - b_n || c->dyn_str_used_n >= STR_HASH_SIZE - 64) FAIL(c);
    *is_new = 1;
    u32 off = text_alloc(c, p, n);
    u32 id = c->dyn_str_n++;
    c->dyn_str[id] = (DynEnt){off, h, n};
    c->dyn_str_slots[i] = (u16)(id + 1);
    c->dyn_str_used[c->dyn_str_used_n++] = i;
    return b_n + id;
}

INLINE int str_find_only(AgCodec *c, const u8 *p, u32 n, u32 *id_out) {
    u32 b_n; const u16 *b_slots;
    const StrEnt *b_str = ag_base_str_ptr(&b_n, &b_slots);
    u32 h = hash_bytes(p, n);
    u32 i = h & (STR_HASH_SIZE - 1);
    while (b_slots[i]) {
        const StrEnt *e = &b_str[b_slots[i] - 1];
        if (e->hash == h && e->len == n && !memcmp(e->ptr, p, n)) { *id_out = (u32)(b_slots[i] - 1); return 1; }
        i = (i + 1) & (STR_HASH_SIZE - 1);
    }
    i = h & (STR_HASH_SIZE - 1);
    while (c->dyn_str_slots[i]) {
        DynEnt *e = &c->dyn_str[c->dyn_str_slots[i] - 1];
        if (e->hash == h && e->len == n && !memcmp(c->text + e->off, p, n)) { *id_out = b_n + (u32)(c->dyn_str_slots[i] - 1); return 1; }
        i = (i + 1) & (STR_HASH_SIZE - 1);
    }
    return 0;
}

INLINE void str_get(AgCodec *c, u32 id, const u8 **s_out, u32 *n_out) {
    u32 b_n; const u16 *b_slots;
    const StrEnt *b_str = ag_base_str_ptr(&b_n, &b_slots);
    if (id < b_n) { *s_out = b_str[id].ptr; *n_out = b_str[id].len; return; }
    u32 d = id - b_n;
    if (UNLIKELY(d >= c->dyn_str_n)) FAIL(c);
    *s_out = c->text + c->dyn_str[d].off;
    *n_out = c->dyn_str[d].len;
}

INLINE int is_name(AgCodec *c, u32 id, const char *s) {
    const u8 *p; u32 n;
    str_get(c, id, &p, &n);
    size_t sl = strlen(s);
    return n == sl && !memcmp(p, s, sl);
}

INLINE int state_find_only(AgCodec *c, const u8 *p, u32 n, u32 *id_out) {
    u32 h = hash_bytes(p, n);
    u32 i = h & (STATE_HASH_SIZE - 1);
    while (c->state_slots[i]) {
        DynEnt *e = &c->states[c->state_slots[i] - 1];
        if (e->hash == h && e->len == n && !memcmp(c->text + e->off, p, n)) { *id_out = (u32)(c->state_slots[i] - 1); return 1; }
        i = (i + 1) & (STATE_HASH_SIZE - 1);
    }
    return 0;
}

INLINE int state_find_or_add(AgCodec *c, const u8 *p, u32 n, u32 *id_out) {
    u32 h = hash_bytes(p, n);
    u32 i = h & (STATE_HASH_SIZE - 1);
    while (c->state_slots[i]) {
        DynEnt *e = &c->states[c->state_slots[i] - 1];
        if (e->hash == h && e->len == n && !memcmp(c->text + e->off, p, n)) { *id_out = (u32)(c->state_slots[i] - 1); return 0; }
        i = (i + 1) & (STATE_HASH_SIZE - 1);
    }
    if (c->states_n >= MAX_STATES || c->state_used_n >= STATE_HASH_SIZE - 64) FAIL(c);
    u32 off = text_alloc(c, p, n);
    u32 id = c->states_n++;
    c->states[id] = (DynEnt){off, h, n};
    c->state_slots[i] = (u16)(id + 1);
    c->state_used[c->state_used_n++] = i;
    *id_out = id;
    return 1;
}

static void push_id(AgCodec *c, u16 id) {
    if (c->nids >= MAX_NIDS) FAIL(c);
    if (c->nids == c->ids_cap) {
        u32 cap = c->ids_cap ? c->ids_cap * 2 : 16384;
        if (cap > MAX_NIDS) cap = MAX_NIDS;
        u16 *d = realloc(c->ids, (size_t)cap * sizeof(u16));
        if (!d) FAIL(c);
        c->ids = d;
        c->ids_cap = cap;
    }
    c->ids[c->nids++] = id;
}

static int packs_cleanly(const u8 *p, int cells, int bits, u32 most) {
    int per = 64 / bits;
    u64 mask = (1ull << bits) - 1;
    for (int k = 0; k < cells; p += 8) {
        u64 v = be64(p);
        for (int j = 0; j < per && k < cells; j++, k++, v >>= bits)
            if ((v & mask) >= most) return 0;
        if (v) return 0;
    }
    return 1;
}

static const u8 *skip_nbt(AgCodec *c, const u8 *p, int type, int depth) {
    static const u8 SZ[7] = {0, 1, 2, 4, 8, 4, 8};
    if (depth > MAX_DEPTH) FAIL(c);
    if (type < 0 || type > 12) FAIL(c);
    if (type < 7) { need(c, p, SZ[type]); return p + SZ[type]; }
    if (type == 8) { need(c, p, 2); u32 l = be16(p); need(c, p + 2, l); return p + 2 + l; }
    if (type == 10) {
        for (;;) {
            need(c, p, 1);
            int t = *p;
            if (!t) return p + 1;
            need(c, p, 3);
            u32 l = be16(p + 1);
            need(c, p + 3, l);
            p = skip_nbt(c, p + 3 + l, t, depth + 1);
        }
    }
    int of = type;
    if (type == 9) { need(c, p, 1); of = *p++; if (of > 12) FAIL(c); }
    need(c, p, 4);
    u32 n = be32(p);
    p += 4;
    if (type != 9) {
        size_t mul = type == 7 ? 1 : type == 11 ? 4 : 8;
        if (n > (size_t)(c->rec_end - p) / mul) FAIL(c);
        return p + (size_t)n * mul;
    }
    if (of == 0 && n > 0) FAIL(c);
    while (n--) p = skip_nbt(c, p, of, depth + 1);
    return p;
}

static int container_clean(AgCodec *c, const u8 *p, int least_bits, int depth) {
    const u8 *cells = NULL;
    u32 longs = 0, n = 0;
    struct { u32 hash, len; const u8 *at; } e[256];
    for (;;) {
        need(c, p, 1);
        int type = *p;
        if (!type) break;
        if (type > 12) FAIL(c);
        need(c, p, 3);
        u32 len = be16(p + 1);
        const u8 *name = p + 3;
        need(c, name, len);
        p = name + len;
        if (type == 12 && len == 4 && !memcmp(name, "data", 4)) {
            if (cells) return 0;
            need(c, p, 4);
            longs = be32(p);
            cells = p + 4;
        }
        if (type == 9 && len == 7 && !memcmp(name, "palette", 7)) {
            if (n) return 0;
            need(c, p, 5);
            int of = p[0];
            n = be32(p + 1);
            if (n < 2 || n > 255 || of == 0 || of > 12) return 0;
            const u8 *q = p + 5;
            for (u32 i = 0; i < n; i++) {
                const u8 *end = skip_nbt(c, q, of, depth + 1);
                e[i].at = q;
                e[i].len = (u32)(end - q);
                e[i].hash = hash_bytes(q, e[i].len);
                for (u32 j = 0; j < i; j++)
                    if (e[j].hash == e[i].hash && e[j].len == e[i].len && !memcmp(e[j].at, q, e[i].len)) return 0;
                q = end;
            }
        }
        p = skip_nbt(c, p, type, depth + 1);
    }
    if (!cells || !n) return 0;
    int bits = log2_up((int)n);
    if (bits < least_bits) bits = least_bits;
    if (longs != longs_of(4096, bits)) return 0;
    need(c, cells, (size_t)longs * 8);
    return packs_cleanly(cells, 4096, bits, n);
}

/* ---- NBT columnar + schema/palette deduplicating codec ---- */
typedef struct { u32 key, path; int chunk_at; Section *sec; } Place;

INLINE void emit_str_id(AgCodec *c, Buf *dst, const u8 *s, u32 n, u32 *id_out) {
    int is_new = 0;
    u32 id = str_find_or_add(c, s, n, &is_new);
    buf_var32(c, dst, id);
    if (is_new) {
        buf_var32(c, &c->sb[S_NBT_STR], n);
        buf_bytes(c, &c->sb[S_NBT_STR], s, n);
    }
    *id_out = id;
}

INLINE u32 read_str_id(AgCodec *c, Rd *src, const u8 **s_out, u32 *n_out) {
    u32 b_n; const u16 *b_slots;
    const StrEnt *b_str = ag_base_str_ptr(&b_n, &b_slots);
    u32 id = rd_var32(c, src);
    if (id < b_n) { *s_out = b_str[id].ptr; *n_out = b_str[id].len; return id; }
    u32 d = id - b_n;
    if (d == c->dyn_str_n) {
        if (c->dyn_str_n >= MAX_STRINGS - b_n) FAIL(c);
        u32 n = rd_var32(c, &c->sr[S_NBT_STR]);
        if (n > 65535u || (size_t)(c->sr[S_NBT_STR].end - c->sr[S_NBT_STR].p) < n) FAIL(c);
        u32 off = text_alloc(c, c->sr[S_NBT_STR].p, n);
        c->sr[S_NBT_STR].p += n;
        c->dyn_str[c->dyn_str_n++] = (DynEnt){off, 0, n};
    } else if (UNLIKELY(d > c->dyn_str_n)) FAIL(c);
    *s_out = c->text + c->dyn_str[d].off;
    *n_out = c->dyn_str[d].len;
    return id;
}

INLINE u8 *code_str(AgCodec *c, int dec, u8 *p, u32 *id_out) {
    if (!dec) {
        need(c, p, 2);
        u32 n = be16(p);
        need(c, p + 2, n);
        emit_str_id(c, &c->sb[S_NBT_STRUCT], p + 2, n, id_out);
        return p + 2 + n;
    }
    const u8 *s; u32 n;
    *id_out = read_str_id(c, &c->sr[S_NBT_STRUCT], &s, &n);
    if (n > 65535u) FAIL(c);
    need(c, p, 2 + (size_t)n);
    put16(p, n);
    if (n) memcpy(p + 2, s, n);
    return p + 2 + n;
}

INLINE i64 code_int(AgCodec *c, int dec, u8 *p, int size, u32 path) {
    u32 slot = path & 511u;
    need(c, p, (size_t)size);
    if (size == 1) {
        int8_t v = dec ? (int8_t)rd_u8(c, &c->sr[S_NBT_INT]) : (int8_t)p[0];
        if (!dec) {
            u8 d = (u8)((u32)(u8)v - (u32)(u8)c->last_int[slot]);
            buf_u8(c, &c->sb[S_NBT_INT], d);
        } else {
            v = (int8_t)((u8)((u32)(u8)v + (u32)(u8)c->last_int[slot]));
            p[0] = (u8)v;
        }
        c->last_int[slot] = v;
        return v;
    }
    i64 v = 0;
    if (!dec) {
        u64 u = 0;
        for (int i = 0; i < size; i++) u = (u << 8) | p[i];
        int up = 64 - size * 8;
        v = (i64)(u << up) >> up;
        buf_var64(c, &c->sb[S_NBT_INT], zig((i64)((u64)v - (u64)c->last_int[slot])));
    } else {
        i64 d = zag(rd_var64(c, &c->sr[S_NBT_INT]));
        v = (i64)((u64)c->last_int[slot] + (u64)d);
        u64 u = (u64)v;
        for (int i = size - 1; i >= 0; i--, u >>= 8) p[i] = (u8)u;
    }
    c->last_int[slot] = v;
    return v;
}

static u8 *code_compound(AgCodec *c, int dec, u8 *p, Place at, int depth);
static u8 *code_payload(AgCodec *c, int dec, u8 *p, int type, Place at, int depth);

INLINE void pal_mtf_enc(AgCodec *c, int bucket, u32 id) {
    u32 *m = c->pal_mtf[bucket], mn = c->pal_mtf_n[bucket];
    for (u32 i = 0; i < mn; i++) if (m[i] == id) {
        buf_var32(c, &c->sb[S_NBT_PAL], i + 1);
        if (i) { memmove(m + 1, m, i * 4); m[0] = id; }
        return;
    }
    buf_var32(c, &c->sb[S_NBT_PAL], 0);
    buf_var32(c, &c->sb[S_NBT_PAL], id);
    if (mn < 32) { memmove(m + 1, m, mn * 4); c->pal_mtf_n[bucket]++; }
    else memmove(m + 1, m, 31 * 4);
    m[0] = id;
}

INLINE u32 pal_mtf_dec(AgCodec *c, int bucket) {
    u32 *m = c->pal_mtf[bucket], mn = c->pal_mtf_n[bucket];
    u32 r = rd_var32(c, &c->sr[S_NBT_PAL]);
    if (r) {
        u32 idx = r - 1;
        if (idx >= mn) FAIL(c);
        u32 id = m[idx];
        if (idx) { memmove(m + 1, m, idx * 4); m[0] = id; }
        return id;
    }
    u32 id = rd_var32(c, &c->sr[S_NBT_PAL]);
    if (mn < 32) { memmove(m + 1, m, mn * 4); c->pal_mtf_n[bucket]++; }
    else memmove(m + 1, m, 31 * 4);
    m[0] = id;
    return id;
}

static u8 *code_list(AgCodec *c, int dec, u8 *p, Place at, int depth) {
    if (depth > MAX_DEPTH) FAIL(c);
    int palette = at.sec && ((at.chunk_at == 4 && !at.sec->nblocks) || (at.chunk_at == 5 && !at.sec->nbiomes)) && is_name(c, at.key, "palette");
    int bucket = at.chunk_at == 5 ? 31 : (at.sec ? (int)((u32)(at.sec->y + 64) % 31u) : 0);
    if (palette) {
        if (!dec) {
            need(c, p, 5);
            int type = p[0];
            u32 n = be32(p + 1);
            if (type > 12 || (type == 0 && n > 0)) FAIL(c);
            if (n >= 1 && n <= 255 && c->npals < MAX_PALS && c->pal_used_n < PAL_HASH_SIZE - 32) {
                u16 ids_tmp[256];
                const u8 *q = p + 5;
                int all_known = 1;
                u32 ph = mix2(0x7F4A7C15u, (u32)type | (n << 8));
                for (u32 i = 0; i < n; i++) {
                    const u8 *end = skip_nbt(c, q, type, depth);
                    u32 id = 0;
                    if (!state_find_only(c, q, (u32)(end - q), &id)) { all_known = 0; break; }
                    ids_tmp[i] = (u16)id;
                    ph = mix2(ph, id);
                    q = end;
                }
                int found = -1;
                if (all_known) {
                    u32 hi = ph & (PAL_HASH_SIZE - 1);
                    while (c->pal_slots[hi]) {
                        u32 pid = c->pal_slots[hi] - 1;
                        PalList *pl = &c->pals[pid];
                        if (pl->hash == ph && pl->n == n && pl->type == (u8)type && !memcmp(&c->ids[pl->start], ids_tmp, n * 2)) {
                            found = (int)pid;
                            break;
                        }
                        hi = (hi + 1) & (PAL_HASH_SIZE - 1);
                    }
                }
                if (found >= 0) {
                    buf_var32(c, &c->sb[S_NBT_PAL], (u32)(found + 2));
                    PalList *pl = &c->pals[found];
                    if (at.chunk_at == 4) {
                        at.sec->pblocks = pl->start;
                        at.sec->nblocks = (int)n;
                        for (u32 i = 0; i < n; i++)
                            if ((u32)c->ids[pl->start + i] + 1 > c->max_blk_state)
                                c->max_blk_state = (u32)c->ids[pl->start + i] + 1;
                    } else {
                        at.sec->pbiomes = pl->start;
                        at.sec->nbiomes = (int)n;
                    }
                    return (u8 *)q;
                }
                buf_var32(c, &c->sb[S_NBT_PAL], 1);
                buf_u8(c, &c->sb[S_NBT_PAL], (u8)type);
                buf_var32(c, &c->sb[S_NBT_PAL], n);
                p += 5;
                u32 start = c->nids;
                if (at.chunk_at == 4) at.sec->pblocks = start, at.sec->nblocks = (int)n;
                else at.sec->pbiomes = start, at.sec->nbiomes = (int)n;
                Place in = {0, mix2(at.path, 0x83 + (u32)type), 0, NULL};
                ph = mix2(0x7F4A7C15u, (u32)type | (n << 8));
                for (u32 i = 0; i < n; i++) {
                    const u8 *end = skip_nbt(c, p, type, depth);
                    u32 elen = (u32)(end - p), id;
                    int is_new = state_find_or_add(c, p, elen, &id);
                    pal_mtf_enc(c, bucket, id);
                    if (is_new) p = code_payload(c, 0, p, type, in, depth);
                    else p = (u8 *)end;
                    if (at.chunk_at == 4 && id + 1 > c->max_blk_state) c->max_blk_state = id + 1;
                    push_id(c, (u16)id);
                    ph = mix2(ph, id);
                }
                u32 pid = c->npals++;
                c->pals[pid] = (PalList){start, n, ph, (u8)type};
                u32 hi = ph & (PAL_HASH_SIZE - 1);
                while (c->pal_slots[hi]) hi = (hi + 1) & (PAL_HASH_SIZE - 1);
                c->pal_slots[hi] = (u16)(pid + 1);
                c->pal_used[c->pal_used_n++] = hi;
                return p;
            }
            buf_var32(c, &c->sb[S_NBT_PAL], 0);
        } else {
            u32 code = rd_var32(c, &c->sr[S_NBT_PAL]);
            if (code >= 2) {
                u32 pid = code - 2;
                if (pid >= c->npals) FAIL(c);
                PalList *pl = &c->pals[pid];
                need(c, p, 5);
                p[0] = pl->type;
                put32(p + 1, pl->n);
                p += 5;
                if (at.chunk_at == 4) {
                    at.sec->pblocks = pl->start;
                    at.sec->nblocks = (int)pl->n;
                    for (u32 i = 0; i < pl->n; i++)
                        if ((u32)c->ids[pl->start + i] + 1 > c->max_blk_state)
                            c->max_blk_state = (u32)c->ids[pl->start + i] + 1;
                } else {
                    at.sec->pbiomes = pl->start;
                    at.sec->nbiomes = (int)pl->n;
                }
                for (u32 i = 0; i < pl->n; i++) {
                    u16 sid = c->ids[pl->start + i];
                    if (sid >= c->states_n) FAIL(c);
                    DynEnt *e = &c->states[sid];
                    need(c, p, e->len);
                    memcpy(p, c->text + e->off, e->len);
                    p += e->len;
                }
                return p;
            }
            if (code == 1) {
                if (c->npals >= MAX_PALS) FAIL(c);
                int type = rd_u8(c, &c->sr[S_NBT_PAL]);
                u32 n = rd_var32(c, &c->sr[S_NBT_PAL]);
                if (type == 0 || type > 12 || n < 1 || n > 255) FAIL(c);
                need(c, p, 5);
                p[0] = (u8)type;
                put32(p + 1, n);
                p += 5;
                u32 start = c->nids;
                if (at.chunk_at == 4) at.sec->pblocks = start, at.sec->nblocks = (int)n;
                else at.sec->pbiomes = start, at.sec->nbiomes = (int)n;
                Place in = {0, mix2(at.path, 0x83 + (u32)type), 0, NULL};
                for (u32 i = 0; i < n; i++) {
                    u32 id = pal_mtf_dec(c, bucket);
                    if (id == c->states_n) {
                        if (c->states_n >= MAX_STATES) FAIL(c);
                        u8 *from = p;
                        p = code_payload(c, 1, p, type, in, depth);
                        u32 elen = (u32)(p - from);
                        u32 off = text_alloc(c, from, elen);
                        c->states[c->states_n++] = (DynEnt){off, 0, elen};
                    } else if (id < c->states_n) {
                        DynEnt *e = &c->states[id];
                        need(c, p, e->len);
                        memcpy(p, c->text + e->off, e->len);
                        p += e->len;
                    } else FAIL(c);
                    if (at.chunk_at == 4 && id + 1 > c->max_blk_state) c->max_blk_state = id + 1;
                    push_id(c, (u16)id);
                }
                c->pals[c->npals++] = (PalList){start, n, 0, (u8)type};
                return p;
            }
        }
    }
    need(c, p, 5);
    int type;
    u32 n;
    if (!dec) {
        type = p[0];
        n = be32(p + 1);
        if (type > 12 || (type == 0 && n > 0)) FAIL(c);
        buf_u8(c, &c->sb[S_NBT_STRUCT], (u8)type);
        buf_var32(c, &c->sb[S_NBT_STRUCT], n);
    } else {
        type = rd_u8(c, &c->sr[S_NBT_STRUCT]);
        n = rd_var32(c, &c->sr[S_NBT_STRUCT]);
        if (type > 12 || (type == 0 && n > 0)) FAIL(c);
        p[0] = (u8)type;
        put32(p + 1, n);
    }
    p += 5;
    int sections = at.chunk_at == 1 && type == 10 && is_name(c, at.key, "sections");
    Chunk *ch = &c->chunks[c->cx + c->cz * 4];
    Place in = {0, mix2(at.path, 0x83 + (u32)type), 0, NULL};
    for (u32 i = 0; i < n; i++) {
        if (sections && ch->nsections < MAX_SECTIONS) {
            in.chunk_at = 3;
            in.sec = &ch->s[ch->nsections++];
            memset(in.sec, 0, sizeof *in.sec);
        } else {
            in.chunk_at = 0;
            in.sec = NULL;
        }
        p = code_payload(c, dec, p, type, in, depth);
    }
    return p;
}

static u8 *code_array(AgCodec *c, int dec, u8 *p, int size, Place at) {
    Section *s = at.sec;
    int model = 0;
    if (s && size == 8 && at.chunk_at == 4 && !s->blocks && is_name(c, at.key, "data")) model = 1;
    else if (s && size == 8 && at.chunk_at == 5 && !s->biomes && is_name(c, at.key, "data")) model = 2;
    else if (s && size == 1 && at.chunk_at == 3 && is_name(c, at.key, "BlockLight") && !s->block_light) model = 3;
    else if (s && size == 1 && at.chunk_at == 3 && is_name(c, at.key, "SkyLight") && !s->sky_light) model = 4;
    else if (size == 8 && at.chunk_at == 6 && c->chunks[c->cx + c->cz * 4].nheights < 8) model = 5;
    if (model) {
        need(c, p, 4);
        u32 n = 0;
        int ok = 1;
        if (!dec) {
            n = be32(p);
            if (model < 3) ok = c->clean;
            else if (model < 5) ok = (n == 2048);
            else {
                if (n == 37) { need(c, p + 4, 37 * 8); ok = packs_cleanly(p + 4, 256, 9, 512); }
                else ok = 0;
            }
            buf_u8(c, &c->sb[S_NBT_STRUCT], (u8)ok);
            if (ok && model < 3) buf_var32(c, &c->sb[S_NBT_STRUCT], n);
        } else {
            ok = rd_u8(c, &c->sr[S_NBT_STRUCT]);
            if (ok > 1) FAIL(c);
            if (ok) {
                n = model < 3 ? rd_var32(c, &c->sr[S_NBT_STRUCT]) : (model < 5 ? 2048u : 37u);
                if (model < 3 && n > 512) FAIL(c);
                put32(p, n);
            }
        }
        if (ok) {
            p += 4;
            size_t bytes = (size_t)n * (size_t)size;
            need(c, p, bytes);
            if (model == 1) s->blocks = p, s->lblocks = n;
            else if (model == 2) s->biomes = p, s->lbiomes = n;
            else if (model == 3) s->block_light = p;
            else if (model == 4) s->sky_light = p;
            else {
                Chunk *ch = &c->chunks[c->cx + c->cz * 4];
                ch->h[ch->nheights++] = (Heights){p, at.key};
            }
            return p + bytes;
        }
    }
    need(c, p, 4);
    u32 n;
    if (!dec) { n = be32(p); buf_var32(c, &c->sb[S_NBT_STRUCT], n); }
    else { n = rd_var32(c, &c->sr[S_NBT_STRUCT]); put32(p, n); }
    p += 4;
    if (n > (size_t)(c->rec_end - p) / (size_t)size) FAIL(c);
    if (size == 4 && n <= 16) {
        for (u32 i = 0; i < n; i++, p += 4) code_int(c, dec, p, 4, mix2(at.path, i));
        return p;
    }
    size_t bytes = (size_t)n * (size_t)size;
    if (!dec) buf_bytes(c, &c->sb[S_NBT_RAW], p, bytes);
    else rd_bytes(c, &c->sr[S_NBT_RAW], p, bytes);
    return p + bytes;
}

static u8 *code_payload(AgCodec *c, int dec, u8 *p, int type, Place at, int depth) {
    static const u8 SZ[7] = {0, 1, 2, 4, 8, 4, 8};
    if (depth > MAX_DEPTH) FAIL(c);
    if (type >= 1 && type <= 4) {
        i64 v = code_int(c, dec, p, SZ[type], at.path);
        if (at.sec && at.chunk_at == 3 && type == 1 && is_name(c, at.key, "Y"))
            at.sec->y = (int)v, at.sec->has_y = 1;
        return p + SZ[type];
    }
    if (type == 5 || type == 6) {
        size_t sz = SZ[type];
        need(c, p, sz);
        if (!dec) buf_bytes(c, &c->sb[S_NBT_RAW], p, sz);
        else rd_bytes(c, &c->sr[S_NBT_RAW], p, sz);
        return p + sz;
    }
    if (type == 7) return code_array(c, dec, p, 1, at);
    if (type == 8) { u32 id; return code_str(c, dec, p, &id); }
    if (type == 9) return code_list(c, dec, p, at, depth + 1);
    if (type == 10) return code_compound(c, dec, p, at, depth + 1);
    if (type == 11) return code_array(c, dec, p, 4, at);
    if (type == 12) return code_array(c, dec, p, 8, at);
    FAIL(c);
}

INLINE Place child_place(AgCodec *c, Place at, u32 id, u8 type) {
    Place in = {id, mix3(at.path, id, type), 0, at.sec};
    if (at.chunk_at == 1 && type == 9) in.chunk_at = 1;
    if (at.chunk_at == 1 && type == 10 && is_name(c, id, "Heightmaps")) in.chunk_at = 6;
    if (at.chunk_at == 3) {
        in.chunk_at = 3;
        if (type == 10) {
            if (is_name(c, id, "block_states") && at.sec && !at.sec->nblocks && !at.sec->blocks) in.chunk_at = 4;
            else if (is_name(c, id, "biomes") && at.sec && !at.sec->nbiomes && !at.sec->biomes) in.chunk_at = 5;
            else in.chunk_at = 0;
        }
    }
    if (at.chunk_at >= 4) in.chunk_at = (type == 9 || type == 12) ? at.chunk_at : 0;
    return in;
}

static u8 *code_compound(AgCodec *c, int dec, u8 *p, Place at, int depth) {
    if (depth > MAX_DEPTH) FAIL(c);
    if (!dec) {
        struct { u8 type; const u8 *name; u32 nlen; } raw[64];
        u32 nf = 0;
        const u8 *q = p;
        int can_schema = (c->nschemas < MAX_SCHEMAS && c->schema_used_n < SCHEMA_HASH_SIZE - 32);
        for (;;) {
            need(c, q, 1);
            u8 t = *q;
            if (!t) break;
            if (t > 12) FAIL(c);
            need(c, q, 3);
            u32 nl = be16(q + 1);
            need(c, q + 3, nl);
            if (can_schema && nf < 64) {
                raw[nf].type = t;
                raw[nf].name = q + 3;
                raw[nf].nlen = nl;
                nf++;
            } else {
                can_schema = 0;
                break;
            }
            q = skip_nbt(c, q + 3 + nl, t, depth);
        }
        if (can_schema) {
            Field tmp[64];
            int all_known = 1;
            u32 sh = 0x517CC1B7u;
            for (u32 i = 0; i < nf; i++) {
                u32 id = 0;
                if (!str_find_only(c, raw[i].name, raw[i].nlen, &id)) { all_known = 0; break; }
                tmp[i] = (Field){raw[i].type, id};
                sh = mix3(sh, raw[i].type, id);
            }
            int found = -1;
            if (all_known) {
                u32 hi = sh & (SCHEMA_HASH_SIZE - 1);
                while (c->schema_slots[hi]) {
                    u32 sid = c->schema_slots[hi] - 1;
                    Schema *sc = &c->schemas[sid];
                    if (sc->hash == sh && sc->n == nf) {
                        int eq = 1;
                        for (u32 i = 0; i < nf; i++)
                            if (c->fields[sc->start + i].type != tmp[i].type || c->fields[sc->start + i].key_id != tmp[i].key_id) {
                                eq = 0;
                                break;
                            }
                        if (eq) { found = (int)sid; break; }
                    }
                    hi = (hi + 1) & (SCHEMA_HASH_SIZE - 1);
                }
            }
            if (found >= 0) {
                buf_var32(c, &c->sb[S_NBT_STRUCT], (u32)(found + 2));
            } else {
                buf_var32(c, &c->sb[S_NBT_STRUCT], 1);
                buf_var32(c, &c->sb[S_NBT_SCHEMA], nf);
                if (c->nfields + nf > c->fields_cap) {
                    u32 cap = (c->nfields + nf) * 2;
                    Field *d = realloc(c->fields, (size_t)cap * sizeof *d);
                    if (!d) FAIL(c);
                    c->fields = d;
                    c->fields_cap = cap;
                }
                u32 start = c->nfields;
                sh = 0x517CC1B7u;
                for (u32 i = 0; i < nf; i++) {
                    buf_u8(c, &c->sb[S_NBT_SCHEMA], raw[i].type);
                    u32 id;
                    emit_str_id(c, &c->sb[S_NBT_SCHEMA], raw[i].name, raw[i].nlen, &id);
                    tmp[i] = (Field){raw[i].type, id};
                    c->fields[c->nfields++] = tmp[i];
                    sh = mix3(sh, raw[i].type, id);
                }
                u32 sid = c->nschemas++;
                c->schemas[sid] = (Schema){start, nf, sh};
                u32 hi = sh & (SCHEMA_HASH_SIZE - 1);
                while (c->schema_slots[hi]) hi = (hi + 1) & (SCHEMA_HASH_SIZE - 1);
                c->schema_slots[hi] = (u16)(sid + 1);
                c->schema_used[c->schema_used_n++] = hi;
            }
            for (u32 i = 0; i < nf; i++) {
                u8 type = raw[i].type;
                p += 3 + raw[i].nlen;
                u32 id = tmp[i].key_id;
                Place in = child_place(c, at, id, type);
                if (at.chunk_at == 3 && in.chunk_at >= 4) c->clean = container_clean(c, p, in.chunk_at == 4 ? 4 : 1, depth);
                p = code_payload(c, 0, p, type, in, depth);
            }
            need(c, p, 1);
            if (*p != 0) FAIL(c);
            return p + 1;
        }
        buf_var32(c, &c->sb[S_NBT_STRUCT], 0);
        for (;;) {
            need(c, p, 1);
            u8 type = p[0];
            if (type > 12) FAIL(c);
            buf_u8(c, &c->sb[S_NBT_STRUCT], type);
            p++;
            if (!type) return p;
            u32 id;
            p = code_str(c, 0, p, &id);
            Place in = child_place(c, at, id, type);
            if (at.chunk_at == 3 && in.chunk_at >= 4) c->clean = container_clean(c, p, in.chunk_at == 4 ? 4 : 1, depth);
            p = code_payload(c, 0, p, type, in, depth);
        }
    } else {
        u32 code = rd_var32(c, &c->sr[S_NBT_STRUCT]);
        if (code == 0) {
            for (;;) {
                u8 type = rd_u8(c, &c->sr[S_NBT_STRUCT]);
                if (type > 12) FAIL(c);
                need(c, p, 1);
                *p++ = type;
                if (!type) return p;
                u32 id;
                p = code_str(c, 1, p, &id);
                Place in = child_place(c, at, id, type);
                p = code_payload(c, 1, p, type, in, depth);
            }
        }
        u32 sid;
        if (code == 1) {
            if (c->nschemas >= MAX_SCHEMAS) FAIL(c);
            u32 nf = rd_var32(c, &c->sr[S_NBT_SCHEMA]);
            if (nf > 64) FAIL(c);
            if (c->nfields + nf > c->fields_cap) {
                u32 cap = (c->nfields + nf) * 2;
                Field *d = realloc(c->fields, (size_t)cap * sizeof *d);
                if (!d) FAIL(c);
                c->fields = d;
                c->fields_cap = cap;
            }
            u32 start = c->nfields;
            for (u32 i = 0; i < nf; i++) {
                u8 t = rd_u8(c, &c->sr[S_NBT_SCHEMA]);
                if (t == 0 || t > 12) FAIL(c);
                const u8 *s; u32 nl;
                u32 id = read_str_id(c, &c->sr[S_NBT_SCHEMA], &s, &nl);
                c->fields[c->nfields++] = (Field){t, id};
            }
            sid = c->nschemas++;
            c->schemas[sid] = (Schema){start, nf, 0};
        } else {
            sid = code - 2;
            if (sid >= c->nschemas) FAIL(c);
        }
        u32 start = c->schemas[sid].start, nf = c->schemas[sid].n;
        for (u32 i = 0; i < nf; i++) {
            Field f = c->fields[start + i];
            const u8 *s; u32 nl;
            str_get(c, f.key_id, &s, &nl);
            if (nl > 65535u) FAIL(c);
            need(c, p, 3 + (size_t)nl);
            p[0] = f.type;
            put16(p + 1, nl);
            if (nl) memcpy(p + 3, s, nl);
            p += 3 + nl;
            Place in = child_place(c, at, f.key_id, f.type);
            p = code_payload(c, 1, p, f.type, in, depth);
        }
        need(c, p, 1);
        *p++ = 0;
        return p;
    }
}

/* ---- SIMD / SWAR helpers ---- */
INLINE int all16_u8(const u8 *p, u8 v) {
    u64 all = (u64)v * 0x0101010101010101ull, a, b;
    memcpy(&a, p, 8);
    memcpy(&b, p + 8, 8);
    return !((a ^ all) | (b ^ all));
}

INLINE int eq16_u8(const u8 *a, const u8 *b) {
    u64 x0, x1, y0, y1;
    memcpy(&x0, a, 8);
    memcpy(&x1, a + 8, 8);
    memcpy(&y0, b, 8);
    memcpy(&y1, b + 8, 8);
    return !((x0 ^ y0) | (x1 ^ y1));
}

INLINE int has_none16(const u8 *p) {
#ifdef AG_AVX2
    return _mm_movemask_epi8(_mm_cmpeq_epi8(_mm_loadu_si128((const __m128i *)p), _mm_set1_epi8((char)LNONE8))) != 0;
#else
    for (int i = 0; i < 16; i++) if (p[i] == LNONE8) return 1;
    return 0;
#endif
}

static void pack_lvol(u8 *dst, const u8 *lvol, int bits) {
#ifdef AG_AVX2
    if (bits == 4) {
        const __m128i mul = _mm_set1_epi16(0x1001);
        const __m128i bswap = _mm_setr_epi8(7, 6, 5, 4, 3, 2, 1, 0, 15, 14, 13, 12, 11, 10, 9, 8);
        for (int y = 0; y < 16; y++) {
            const u8 *sl = lvol + (y + 2) * LLAYER + LSIDE + 1;
            for (int z = 0; z < 16; z += 2) {
                __m128i r0 = _mm_loadu_si128((const __m128i *)(sl + z * LSIDE));
                __m128i r1 = _mm_loadu_si128((const __m128i *)(sl + (z + 1) * LSIDE));
                __m128i pk = _mm_packus_epi16(_mm_maddubs_epi16(r0, mul), _mm_maddubs_epi16(r1, mul));
                _mm_storeu_si128((__m128i *)dst, _mm_shuffle_epi8(pk, bswap));
                dst += 16;
            }
        }
        return;
    }
    if (bits == 1) {
        for (int y = 0; y < 16; y++) {
            const u8 *sl = lvol + (y + 2) * LLAYER + LSIDE + 1;
            for (int z = 0; z < 16; z += 4) {
                u64 w = (u64)(u32)_mm_movemask_epi8(_mm_slli_epi16(_mm_loadu_si128((const __m128i *)(sl + (z + 0) * LSIDE)), 7))
                      | ((u64)(u32)_mm_movemask_epi8(_mm_slli_epi16(_mm_loadu_si128((const __m128i *)(sl + (z + 1) * LSIDE)), 7)) << 16)
                      | ((u64)(u32)_mm_movemask_epi8(_mm_slli_epi16(_mm_loadu_si128((const __m128i *)(sl + (z + 2) * LSIDE)), 7)) << 32)
                      | ((u64)(u32)_mm_movemask_epi8(_mm_slli_epi16(_mm_loadu_si128((const __m128i *)(sl + (z + 3) * LSIDE)), 7)) << 48);
                put64(dst, w);
                dst += 8;
            }
        }
        return;
    }
    if (bits == 2) {
        const __m128i m1 = _mm_set1_epi16(0x0401);
        const __m128i m2 = _mm_set1_epi16(0x1001);
        for (int y = 0; y < 16; y++) {
            const u8 *sl = lvol + (y + 2) * LLAYER + LSIDE + 1;
            for (int z = 0; z < 16; z += 2) {
                __m128i r0 = _mm_loadu_si128((const __m128i *)(sl + z * LSIDE));
                __m128i r1 = _mm_loadu_si128((const __m128i *)(sl + (z + 1) * LSIDE));
                __m128i p8 = _mm_packus_epi16(_mm_maddubs_epi16(r0, m1), _mm_maddubs_epi16(r1, m1));
                __m128i b = _mm_maddubs_epi16(p8, m2);
                u64 w = (u64)_mm_cvtsi128_si64(_mm_packus_epi16(b, b));
                put64(dst, w);
                dst += 8;
            }
        }
        return;
    }
#endif
    if (bits == 4) {
        for (int y = 0; y < 16; y++) {
            const u8 *sl = lvol + (y + 2) * LLAYER + LSIDE + 1;
            for (int z = 0; z < 16; z++, dst += 8) {
                const u8 *s = sl + z * LSIDE;
                u64 w = (u64)s[0] | ((u64)s[1] << 4) | ((u64)s[2] << 8) | ((u64)s[3] << 12)
                      | ((u64)s[4] << 16) | ((u64)s[5] << 20) | ((u64)s[6] << 24) | ((u64)s[7] << 28)
                      | ((u64)s[8] << 32) | ((u64)s[9] << 36) | ((u64)s[10] << 40) | ((u64)s[11] << 44)
                      | ((u64)s[12] << 48) | ((u64)s[13] << 52) | ((u64)s[14] << 56) | ((u64)s[15] << 60);
                put64(dst, w);
            }
        }
        return;
    }
    int per = 64 / bits;
    u64 w = 0;
    int bj = 0;
    for (int y = 0; y < 16; y++) {
        const u8 *sl = lvol + (y + 2) * LLAYER + LSIDE + 1;
        for (int z = 0; z < 16; z++) {
            const u8 *r = sl + z * LSIDE;
            for (int x = 0; x < 16; x++) {
                w |= (u64)r[x] << (bj * bits);
                if (++bj == per) { put64(dst, w); dst += 8; w = 0; bj = 0; }
            }
        }
    }
    if (bj) put64(dst, w);
}

INLINE u8 sym_io(AgCodec *c, int dec, int ctx, u8 v) {
    if (!dec) { buf_u8(c, &c->rb[ctx], v); return v; }
    if (UNLIKELY(c->rp[ctx] >= c->rp_end[ctx])) FAIL(c);
    return *c->rp[ctx]++;
}

/* ---- decoupled L1-hot 3D volume codec ---- */
INLINE void code_volume(AgCodec *c, int dec, int which, int layers) {
    const int ctx_slice = which ? CTX_BIO_SLICE : CTX_BLK_SLICE;
    const int ctx_row_u = which ? CTX_BIO_ROW_U : CTX_BLK_ROW_U;
    const int ctx_row_c = which ? CTX_BIO_ROW_C : CTX_BLK_ROW_C;
    const int ctx_trans = which ? CTX_BIO_TRANS : CTX_BLK_TRANS;
    const int ctx_edge  = which ? CTX_BIO_EDGE  : CTX_BLK_EDGE;
    const int run_sb    = which ? S_BIO_RUN     : S_BLK_RUN;
    const int miss_sb   = which ? S_BIO_MISS    : S_BLK_MISS;

    if (!which) {
        memset(c->edge_hist, 0xB0, sizeof c->edge_hist);
        memset(c->trans_hist, 0x60, sizeof c->trans_hist);
    } else {
        memset(c->trans_hist, 0x60, sizeof c->trans_hist);
    }
    memset(c->trans, 0xFF, (size_t)(c->states_n + 1) * sizeof(u16));

    u16 *vol = c->vol;
    memset(vol, 0xFF, 2 * LAYER * sizeof(u16));
    u16 *g2l = c->g2l;
    u8 lvol[18 * LLAYER];
    u8 idx8[4096];
    u32 max_bs = c->max_blk_state;
    int nhk = (!which) ? c->nhk : 0;
    if (nhk) memset(c->hpred, 0, (size_t)nhk * 16 * 256 * sizeof(u16));

    u32 run = dec ? rd_var32(c, &c->sr[run_sb]) : 0;

    for (int sy = 0; sy < layers; sy++) {
        if (sy > 0) memcpy(vol, vol + 16 * LAYER, 2 * LAYER * sizeof(u16));
        for (int k = 0; k < 16; k++) {
            Section *s = c->sec_grid[k][sy];
            u16 *o = vol + 2 * LAYER + (size_t)((k >> 2) * 16 + 1) * SIDE + (size_t)(k & 3) * 16 + 1;
            int n = s ? (which ? s->nbiomes : s->nblocks) : 0;
            u8 *cells = s ? (which ? s->biomes : s->blocks) : NULL;
            if (!s || !n || (!cells && n != 1)) {
                for (int y = 14; y < 16; y++)
                    for (int z = 0; z < 16; z++)
                        memset(o + y * LAYER + z * SIDE, 0xFF, 32);
                if ((k & 3) < 3)
                    for (int y = 0; y < 14; y++)
                        for (int z = 0; z < 16; z++)
                            o[y * LAYER + z * SIDE + 15] = NONE;
                if ((k >> 2) < 3)
                    for (int y = 0; y < 14; y++)
                        memset(o + y * LAYER + 15 * SIDE, 0xFF, 32);
                continue;
            }
            const u16 *ids = c->ids + (which ? s->pbiomes : s->pblocks);
            if (!cells) {
                u16 id0 = ids[0];
                for (int y = 14; y < 16; y++)
                    for (int z = 0; z < 16; z++) {
                        u16 *dst = o + y * LAYER + z * SIDE;
                        for (int x = 0; x < 16; x++) dst[x] = id0;
                    }
                if ((k & 3) < 3)
                    for (int y = 0; y < 14; y++)
                        for (int z = 0; z < 16; z++)
                            o[y * LAYER + z * SIDE + 15] = id0;
                if ((k >> 2) < 3)
                    for (int y = 0; y < 14; y++) {
                        u16 *dst = o + y * LAYER + 15 * SIDE;
                        for (int x = 0; x < 16; x++) dst[x] = id0;
                    }
                if (!which) {
                    u8 fp = id0 < 255 ? (u8)id0 : 255;
                    u8 *bo = c->blk_fp + (size_t)(sy * 16 + 2) * LAYER + (size_t)((k >> 2) * 16 + 1) * SIDE + (size_t)(k & 3) * 16 + 1;
                    for (int y = 0; y < 16; y++)
                        for (int z = 0; z < 16; z++)
                            memset(bo + y * LAYER + z * SIDE, fp, 16);
                    if (nhk && id0 < max_bs) {
                        u16 hval = (u16)((sy + 1) * 16);
                        for (int hk = 0; hk < nhk; hk++)
                            if ((c->hstops[(size_t)hk * 8192 + (id0 >> 3)] >> (id0 & 7)) & 1) {
                                u16 *hp = c->hpred + ((size_t)hk * 16 + (size_t)k) * 256;
                                for (int i = 0; i < 256; i++) hp[i] = hval;
                            }
                    }
                }
                continue;
            }
            if (n < 2 || n > 255) FAIL(c);
            int bits = which ? s->bbiomes : s->bblocks;
            int per = 64 / bits;
            u64 mask = (1ull << bits) - 1;
            c->g2l_dirty = 1;
            for (int j = 0; j < n; j++) g2l[ids[j]] = (u16)(j + 1);
            if (!dec) {
                const u8 *p = cells;
                for (int i = 0; i < 4096; p += 8) {
                    u64 v = be64(p);
                    for (int j = 0; j < per && i < 4096; j++, v >>= bits) {
                        u8 idx = (u8)(v & mask);
                        if (UNLIKELY(idx >= n)) FAIL(c);
                        idx8[i++] = idx;
                    }
                }
            }
            for (int by = 0; by < 2; by++) {
                const u16 *sb = o - (2 - by) * LAYER;
                u8 *db = lvol + by * LLAYER;
                for (int z = 0; z < 18; z++) {
                    const u16 *src = sb + (z - 1) * SIDE - 1;
                    u8 *dst = db + z * LSIDE;
                    for (int x = 0; x < 18; x++) {
                        u16 g = src[x];
                        dst[x] = (g != NONE && g2l[g]) ? (u8)(g2l[g] - 1) : LNONE8;
                    }
                }
            }
            for (int y = 0; y < 16; y++) {
                u8 *sl = lvol + (y + 2) * LLAYER;
                const u16 *gs = o + y * LAYER;
                if (k >> 2) {
                    for (int x = 0; x < 18; x++) {
                        u16 g = gs[-SIDE + x - 1];
                        sl[x] = (g != NONE && g2l[g]) ? (u8)(g2l[g] - 1) : LNONE8;
                    }
                } else memset(sl, LNONE8, 18);
                memset(sl + 17 * LSIDE, LNONE8, 18);
                if (k & 3) {
                    for (int z = 1; z <= 16; z++) {
                        u16 g = gs[(z - 1) * SIDE - 1];
                        sl[z * LSIDE] = (g != NONE && g2l[g]) ? (u8)(g2l[g] - 1) : LNONE8;
                        sl[z * LSIDE + 17] = LNONE8;
                    }
                } else {
                    for (int z = 1; z <= 16; z++) {
                        sl[z * LSIDE] = LNONE8;
                        sl[z * LSIDE + 17] = LNONE8;
                    }
                }
            }

            u8 mtf[64];
            if (n <= 64) for (int j = 0; j < n; j++) mtf[j] = (u8)j;
            u32 hist = 0;
            u8 xor_n = 0;
            if (n <= 4) for (int j = 0; j < n; j++) xor_n ^= (u8)j;
            int prev_slice_same = 0;
            u8 below_row_clean[16];
            int below_slice_clean = 1;
            {
                const u8 *b0 = lvol + 1 * LLAYER + LSIDE + 1;
                for (int z = 0; z < 16; z++) {
                    int cl = !has_none16(b0 + z * LSIDE);
                    below_row_clean[z] = (u8)cl;
                    below_slice_clean &= cl;
                }
            }

            for (int y = 0; y < 16; y++) {
                u8 *slice = lvol + (y + 2) * LLAYER + LSIDE + 1;
                const u8 *bslice = slice - LLAYER;
                int b_clean = (y > 0) ? 1 : below_slice_clean;
                if (b_clean) {
                    u8 bd0 = bslice[0];
                    int b_unif = all16_u8(bslice, bd0) && all16_u8(bslice + 15 * LSIDE, bd0) && all16_u8(bslice + 8 * LSIDE, bd0);
                    u8 ssame = 0;
                    if (!dec) {
                        ssame = 1;
                        for (int z = 0; z < 16; z++)
                            if (!eq16_u8(&idx8[y * 256 + z * 16], bslice + z * LSIDE)) { ssame = 0; break; }
                    }
                    ssame = sym_io(c, dec, ctx_slice + b_unif * 2 + prev_slice_same, ssame);
                    if (dec && ssame > 1) FAIL(c);
                    prev_slice_same = ssame;
                    if (LIKELY(ssame)) {
                        for (int z = 0; z < 16; z++) memcpy(slice + z * LSIDE, bslice + z * LSIDE, 16);
                        hist = 0;
                        continue;
                    }
                } else prev_slice_same = 0;

                int prev_rc = 0;
                for (int z = 0; z < 16; z++) {
                    u8 *q = slice + z * LSIDE;
                    const u8 *b_row = q - LLAYER, *n_row = q - LSIDE;
                    u8 d0 = b_row[0];
                    if (d0 != LNONE8 && q[-1] == d0 && all16_u8(b_row, d0) && all16_u8(n_row, d0)) {
                        int a31 = all16_u8(q - LLAYER - LSIDE, d0) & all16_u8(q - LLAYER + LSIDE, d0)
                                & all16_u8(q - 2 * LLAYER, d0) & (q[-LLAYER - 1] == d0) & (q[-LLAYER + 16] == d0);
                        u8 whole = dec ? 0 : (u8)all16_u8(&idx8[y * 256 + z * 16], d0);
                        int rctx = which ? (ctx_row_u + a31) : (ctx_row_u + a31 * 2 + (hist != 0));
                        whole = sym_io(c, dec, rctx, whole);
                        if (dec && whole > 1) FAIL(c);
                        if (LIKELY(whole)) { memset(q, d0, 16); hist = 0; prev_rc = 1; continue; }
                        prev_rc = 0;
                    } else {
                        int rb_ok = (y > 0) ? 1 : below_row_clean[z];
                        int rn_ok = (z > 0) ? 1 : !has_none16(n_row);
                        if (rb_ok && rn_ok) {
                            int bn_eq = eq16_u8(b_row, n_row);
                            u8 rc = 0;
                            if (!dec) {
                                const u8 *cur = &idx8[y * 256 + z * 16];
                                if (eq16_u8(cur, b_row)) rc = 1;
                                else if (!bn_eq && eq16_u8(cur, n_row)) rc = 2;
                            }
                            rc = sym_io(c, dec, ctx_row_c + bn_eq * 3 + prev_rc, rc);
                            if (dec && (rc > 2 || (bn_eq && rc > 1))) FAIL(c);
                            prev_rc = rc;
                            if (rc) { memcpy(q, rc == 1 ? b_row : n_row, 16); hist = 0; continue; }
                        } else prev_rc = 0;
                    }

                    for (int x = 0; x < 16; x++) {
                        u8 *p = q + x;
                        u8 d = p[-LLAYER], w = p[-1], m = p[-LSIDE];
                        u8 v = dec ? 0 : idx8[y * 256 + z * 16 + x];
                        if (LIKELY(d == w && w == m && d != LNONE8)) {
                            if (!dec) {
                                if (LIKELY(v == d)) { run++; p[0] = d; hist <<= 1; continue; }
                                buf_var32(c, &c->sb[run_sb], run);
                                run = 0;
                            } else {
                                if (LIKELY(run > 0)) { run--; p[0] = d; hist <<= 1; continue; }
                                run = rd_var32(c, &c->sr[run_sb]);
                            }
                            hist = (hist << 1) | 1u;
                            if (n == 2) { p[0] = (u8)(1 - d); continue; }
                            u32 gd = ids[d];
                            u16 gtr = c->trans[gd];
                            u8 excl0 = d, excl1 = LNONE8;
                            if (gtr != NONE && g2l[gtr] && (u8)(g2l[gtr] - 1) != d) {
                                u8 ltr = (u8)(g2l[gtr] - 1);
                                u32 th = (gd * 31u + gtr) & 511u;
                                u8 tp = c->trans_hist[th];
                                int tc = which ? (ctx_trans + (tp >> 7)) : (ctx_trans + (tp >> 6));
                                u8 thit = sym_io(c, dec, tc, (u8)(v == ltr));
                                if (dec && thit > 1) FAIL(c);
                                c->trans_hist[th] = (u8)((int)tp + (((thit ? 255 : 0) - (int)tp) >> 2));
                                if (thit) { p[0] = ltr; continue; }
                                excl1 = ltr;
                                if (n == 3) { p[0] = (u8)(xor_n ^ d ^ ltr); c->trans[gd] = ids[p[0]]; continue; }
                            }
                            if (!dec) {
                                if (n <= 64) {
                                    int pos = 0, rank = 0;
                                    while (pos < n && mtf[pos] != v) { if (mtf[pos] != excl0 && mtf[pos] != excl1) rank++; pos++; }
                                    if (UNLIKELY(pos >= n)) FAIL(c);
                                    memmove(mtf + 1, mtf, (size_t)pos);
                                    mtf[0] = v;
                                    buf_u8(c, &c->sb[miss_sb], (u8)rank);
                                } else buf_u8(c, &c->sb[miss_sb], v);
                                p[0] = v;
                            } else {
                                u8 rank = rd_u8(c, &c->sr[miss_sb]);
                                if (n <= 64) {
                                    int pos = 0;
                                    u32 seen = 0;
                                    for (; pos < n; pos++)
                                        if (mtf[pos] != excl0 && mtf[pos] != excl1) { if (seen == rank) break; seen++; }
                                    if (UNLIKELY(pos >= n)) FAIL(c);
                                    v = mtf[pos];
                                    memmove(mtf + 1, mtf, (size_t)pos);
                                    mtf[0] = v;
                                } else {
                                    if (UNLIKELY(rank >= n)) FAIL(c);
                                    v = rank;
                                }
                                p[0] = v;
                            }
                            c->trans[gd] = ids[p[0]];
                            continue;
                        }

                        /* Edge cell: asymmetric 3-neighbor geometry + L1 4 KiB online pair-EWMA! */
                        u8 cand[3];
                        int nc = 0, sup_cls = 0;
                        u32 eh = 0;
                        if (LIKELY(d != LNONE8 && w != LNONE8 && m != LNONE8)) {
                            if (w == m) {
                                cand[0] = w; cand[1] = d; nc = 2; sup_cls = 0;
                                if (!which) eh = ((u32)ids[w] * 0x9E37u ^ (u32)ids[d] * 0x85EBu ^ 0u) & (EDGE_HIST_SIZE - 1);
                            } else if (d == w) {
                                cand[0] = d; cand[1] = m; nc = 2; sup_cls = 1;
                                if (!which) eh = ((u32)ids[d] * 0x9E37u ^ (u32)ids[m] * 0x85EBu ^ 1u) & (EDGE_HIST_SIZE - 1);
                            } else if (d == m) {
                                cand[0] = d; cand[1] = w; nc = 2; sup_cls = 2;
                                if (!which) eh = ((u32)ids[d] * 0x9E37u ^ (u32)ids[w] * 0x85EBu ^ 2u) & (EDGE_HIST_SIZE - 1);
                            } else {
                                cand[0] = w; cand[1] = m; cand[2] = d; nc = 3; sup_cls = 3;
                                if (!which) eh = ((u32)ids[w] * 0x9E37u ^ (u32)ids[m] * 0x85EBu ^ 3u) & (EDGE_HIST_SIZE - 1);
                            }
                        } else {
                            if (d != LNONE8) cand[nc++] = d;
                            if (w != LNONE8 && w != d) cand[nc++] = w;
                            if (m != LNONE8 && m != d && m != w) cand[nc++] = m;
                            if (!which) {
                                u32 g0 = nc > 0 ? ids[cand[0]] : 0;
                                u32 g1 = nc > 1 ? ids[cand[1]] : 0xFFFFu;
                                eh = (g0 * 0x9E37u ^ g1 * 0x85EBu ^ ((u32)nc << 8)) & (EDGE_HIST_SIZE - 1);
                            }
                        }
                        u8 sym = 3;
                        if (!dec) {
                            for (int j = 0; j < nc; j++) if (v == cand[j]) { sym = (u8)j; break; }
                        }
                        if (LIKELY(nc > 0)) {
                            if (!which) {
                                u8 p0 = c->edge_hist[eh];
                                int ectx = ctx_edge + sup_cls * 8 + LOGIT8[p0];
                                sym = sym_io(c, dec, ectx, sym);
                                c->edge_hist[eh] = (u8)((int)p0 + (((sym == 0 ? 255 : 0) - (int)p0) >> 3));
                            } else {
                                sym = sym_io(c, dec, ctx_edge + sup_cls * 2 + (int)(hist & 1u), sym);
                            }
                            if (dec && sym > 3) FAIL(c);
                        }
                        if (LIKELY(sym < nc)) { p[0] = cand[sym]; hist <<= 1; continue; }
                        if (dec && sym != 3) FAIL(c);
                        hist = (hist << 1) | 1u;
                        if (n - nc == 1) {
                            u8 xa = xor_n;
                            for (int j = 0; j < nc; j++) xa ^= cand[j];
                            p[0] = xa;
                            continue;
                        }
                        if (!dec) {
                            if (n <= 64) {
                                int pos = 0, rank = 0;
                                while (pos < n && mtf[pos] != v) {
                                    int ex = 0;
                                    for (int j = 0; j < nc; j++) ex |= (mtf[pos] == cand[j]);
                                    if (!ex) rank++;
                                    pos++;
                                }
                                if (UNLIKELY(pos >= n)) FAIL(c);
                                memmove(mtf + 1, mtf, (size_t)pos);
                                mtf[0] = v;
                                buf_u8(c, &c->sb[miss_sb], (u8)rank);
                            } else buf_u8(c, &c->sb[miss_sb], v);
                            p[0] = v;
                        } else {
                            u8 rank = rd_u8(c, &c->sr[miss_sb]);
                            if (n <= 64) {
                                int pos = 0;
                                u32 seen = 0;
                                for (; pos < n; pos++) {
                                    int ex = 0;
                                    for (int j = 0; j < nc; j++) ex |= (mtf[pos] == cand[j]);
                                    if (!ex) { if (seen == rank) break; seen++; }
                                }
                                if (UNLIKELY(pos >= n)) FAIL(c);
                                v = mtf[pos];
                                memmove(mtf + 1, mtf, (size_t)pos);
                                mtf[0] = v;
                            } else {
                                if (UNLIKELY(rank >= n)) FAIL(c);
                                v = rank;
                            }
                            p[0] = v;
                        }
                    }
                }
            }

            for (int y = 14; y < 16; y++)
                for (int z = 0; z < 16; z++) {
                    const u8 *src = lvol + (y + 2) * LLAYER + (z + 1) * LSIDE + 1;
                    u16 *dst = o + y * LAYER + z * SIDE;
                    for (int x = 0; x < 16; x++) dst[x] = ids[src[x]];
                }
            if ((k & 3) < 3)
                for (int y = 0; y < 14; y++)
                    for (int z = 0; z < 16; z++)
                        o[y * LAYER + z * SIDE + 15] = ids[lvol[(y + 2) * LLAYER + (z + 1) * LSIDE + 16]];
            if ((k >> 2) < 3)
                for (int y = 0; y < 14; y++) {
                    const u8 *src = lvol + (y + 2) * LLAYER + 16 * LSIDE + 1;
                    u16 *dst = o + y * LAYER + 15 * SIDE;
                    for (int x = 0; x < 16; x++) dst[x] = ids[src[x]];
                }

            if (!which) {
                u8 *bo = c->blk_fp + (size_t)(sy * 16 + 2) * LAYER + (size_t)((k >> 2) * 16 + 1) * SIDE + (size_t)(k & 3) * 16 + 1;
                u8 lfp[256], lhmask[256];
                u8 any_stop = 0;
                for (int j = 0; j < n; j++) {
                    u16 st = ids[j];
                    lfp[j] = st < 255 ? (u8)st : 255;
                    u8 hm = 0;
                    for (int hk = 0; hk < nhk; hk++)
                        if (st < max_bs && ((c->hstops[(size_t)hk * 8192 + (st >> 3)] >> (st & 7)) & 1))
                            hm |= (u8)(1u << hk);
                    lhmask[j] = hm;
                    any_stop |= hm;
                }
#ifdef AG_AVX2
                if (n <= 16) {
                    __m128i lut_fp = _mm_loadu_si128((const __m128i *)lfp);
                    for (int y = 0; y < 16; y++)
                        for (int z = 0; z < 16; z++) {
                            __m128i sv = _mm_loadu_si128((const __m128i *)(lvol + (y + 2) * LLAYER + (z + 1) * LSIDE + 1));
                            _mm_storeu_si128((__m128i *)(bo + y * LAYER + z * SIDE), _mm_shuffle_epi8(lut_fp, sv));
                        }
                } else
#endif
                {
                    for (int y = 0; y < 16; y++)
                        for (int z = 0; z < 16; z++) {
                            const u8 *src = lvol + (y + 2) * LLAYER + (z + 1) * LSIDE + 1;
                            u8 *bq = bo + y * LAYER + z * SIDE;
                            for (int x = 0; x < 16; x++) bq[x] = lfp[src[x]];
                        }
                }
                if (any_stop) {
                    u16 rem[8][16];
                    u16 zrem[8] = {0};
                    u8 active_hk = 0;
                    for (int hk = 0; hk < nhk; hk++) {
                        if ((any_stop >> hk) & 1) {
                            active_hk |= (u8)(1u << hk);
                            zrem[hk] = 0xFFFFu;
                            for (int z = 0; z < 16; z++) rem[hk][z] = 0xFFFFu;
                        }
                    }
#ifdef AG_AVX2
                    __m128i lut_hm = (n <= 16) ? _mm_loadu_si128((const __m128i *)lhmask) : _mm_setzero_si128();
#endif
                    for (int y = 15; y >= 0 && active_hk; y--) {
                        u16 hval = (u16)(sy * 16 + y + 1);
                        u32 z_any = 0;
                        for (int hk = 0; hk < nhk; hk++) z_any |= zrem[hk];
                        while (z_any) {
                            int z = __builtin_ctz(z_any);
                            z_any &= z_any - 1;
                            const u8 *src = lvol + (y + 2) * LLAYER + (z + 1) * LSIDE + 1;
                            u8 hbuf[16];
#ifdef AG_AVX2
                            if (n <= 16) {
                                __m128i hv = _mm_shuffle_epi8(lut_hm, _mm_loadu_si128((const __m128i *)src));
                                _mm_storeu_si128((__m128i *)hbuf, hv);
                            } else
#endif
                            { for (int x = 0; x < 16; x++) hbuf[x] = lhmask[src[x]]; }
                            u32 a = active_hk;
                            while (a) {
                                int hk = __builtin_ctz(a);
                                a &= a - 1;
                                u16 rm = rem[hk][z];
                                if (!rm) continue;
                                u32 hit_m = 0;
#ifdef AG_AVX2
                                __m128i hv = _mm_loadu_si128((const __m128i *)hbuf);
                                __m128i bit = _mm_set1_epi8((char)(1u << hk));
                                hit_m = (u32)_mm_movemask_epi8(_mm_cmpeq_epi8(_mm_and_si128(hv, bit), bit)) & rm;
#else
                                for (int x = 0; x < 16; x++)
                                    if (((hbuf[x] >> hk) & 1) && ((rm >> x) & 1)) hit_m |= 1u << x;
#endif
                                if (!hit_m) continue;
                                u16 *hp = c->hpred + ((size_t)hk * 16 + (size_t)k) * 256 + (size_t)(z << 4);
                                if (hit_m == 0xFFFFu) {
                                    for (int x = 0; x < 16; x++) hp[x] = hval;
                                } else {
                                    u32 m2 = hit_m;
                                    while (m2) { int x = __builtin_ctz(m2); m2 &= m2 - 1; hp[x] = hval; }
                                }
                                rm = (u16)(rm & ~hit_m);
                                rem[hk][z] = rm;
                                if (!rm) {
                                    zrem[hk] &= (u16)~(1u << z);
                                    if (!zrem[hk]) active_hk &= (u8)~(1u << hk);
                                }
                            }
                        }
                    }
                }
                if (dec) pack_lvol(cells, lvol, bits);
            } else if (dec) {
                pack_lvol(cells, lvol, bits);
            }
            for (int j = 0; j < n; j++) g2l[ids[j]] = 0;
            c->g2l_dirty = 0;
        }
    }
    if (!dec) buf_var32(c, &c->sb[run_sb], run);
    else if (run != 0) FAIL(c);
}

NOINLINE void vol_blk_enc(AgCodec *c, int layers) { code_volume(c, 0, 0, layers); }
NOINLINE void vol_blk_dec(AgCodec *c, int layers) { code_volume(c, 1, 0, layers); }
NOINLINE void vol_bio_enc(AgCodec *c, int layers) { code_volume(c, 0, 1, layers); }
NOINLINE void vol_bio_dec(AgCodec *c, int layers) { code_volume(c, 1, 1, layers); }

/* ---- learned heightmap block-stop bitset ---- */
static void learn_heights_enc(AgCodec *c, int layers) {
    u32 max_bs = c->max_blk_state;
    if (!c->nhk || !max_bs) return;
    if (max_bs + 1 > c->hcnt_cap) {
        u32 cap = max_bs + 256;
        u32 *hc = realloc(c->hit_c, (size_t)cap * sizeof(u32));
        if (!hc) FAIL(c);
        c->hit_c = hc;
        u32 *pc = realloc(c->pass_c, (size_t)cap * sizeof(u32));
        if (!pc) FAIL(c);
        c->pass_c = pc;
        c->hcnt_cap = cap;
    }
    for (int hk = 0; hk < c->nhk; hk++) {
        u32 key = c->hkeys[hk];
        u8 *hstop = c->hstops + (size_t)hk * 8192;
        size_t bbytes = ((size_t)max_bs + 7) / 8;
        memset(hstop, 0, bbytes);
        memset(c->hit_c, 0, (size_t)(max_bs + 1) * sizeof(u32));
        memset(c->pass_c, 0, (size_t)(max_bs + 1) * sizeof(u32));
        for (int k = 0; k < 16; k++)
            for (int h = 0; h < c->chunks[k].nheights; h++) {
                if (c->chunks[k].h[h].key != key) continue;
                u8 *hp = c->chunks[k].h[h].at;
                for (int i = 0; i < 256; i++) {
                    int v = (int)((be64(hp + (i / 7) * 8) >> ((i % 7) * 9)) & 511);
                    if (v > 0 && v <= layers * 16) {
                        int y = v - 1, sy = y >> 4, ly = y & 15;
                        Section *s = (sy < layers) ? c->sec_grid[k][sy] : NULL;
                        if (s && s->nblocks) {
                            u16 st;
                            if (!s->blocks) st = c->ids[s->pblocks];
                            else {
                                int ci = (ly << 8) | i, per = 64 / s->bblocks;
                                u32 idx = (u32)((be64(s->blocks + (ci / per) * 8) >> ((ci % per) * s->bblocks)) & ((1ull << s->bblocks) - 1));
                                st = idx < (u32)s->nblocks ? c->ids[s->pblocks + idx] : 0;
                            }
                            if (st < max_bs) c->hit_c[st]++;
                        }
                    }
                    for (int dy = 0; dy < 4 && v + dy < layers * 16; dy++) {
                        int y = v + dy, sy = y >> 4, ly = y & 15;
                        Section *s = (sy < layers) ? c->sec_grid[k][sy] : NULL;
                        if (s && s->nblocks) {
                            u16 st;
                            if (!s->blocks) st = c->ids[s->pblocks];
                            else {
                                int ci = (ly << 8) | i, per = 64 / s->bblocks;
                                u32 idx = (u32)((be64(s->blocks + (ci / per) * 8) >> ((ci % per) * s->bblocks)) & ((1ull << s->bblocks) - 1));
                                st = idx < (u32)s->nblocks ? c->ids[s->pblocks + idx] : 0;
                            }
                            if (st < max_bs) c->pass_c[st]++;
                        }
                    }
                }
            }
        for (u32 st = 0; st < max_bs; st++)
            if (c->hit_c[st] > c->pass_c[st]) hstop[st >> 3] |= (u8)(1u << (st & 7));
    }
}

/* ---- fast 3D light codec ---- */
INLINE void pack_nib16(u8 dst[8], const u8 src[16]) {
#ifdef AG_AVX2
    __m128i p = _mm_maddubs_epi16(_mm_loadu_si128((const __m128i *)src), _mm_set1_epi16(0x1001));
    _mm_storel_epi64((__m128i *)dst, _mm_packus_epi16(p, p));
#else
    for (int x = 0; x < 16; x += 2) dst[x >> 1] = (u8)(src[x] | (src[x + 1] << 4));
#endif
}

static void code_light(AgCodec *c, int dec, int sky, int layers) {
    u8 *vol = c->light_vol;
    size_t cells = (size_t)(layers * 16 + 4) * LAYER;
    memset(vol, 0, cells);
    if (sky) memset(vol + (size_t)(layers * 16 + 2) * LAYER, 15, 2 * LAYER);
    const u8 *blocks = c->blk_fp;
    const u8 def_lv = sky ? 15 : 0;
    /* Per-block-state online light classifier (1.5 KiB in L1): detects opaque (v==0) and emitter (v==15) blocks. */
    u16 zcnt[256] = {0}, fcnt[256] = {0}, ocnt[256] = {0};

    for (int sy = layers - 1; sy >= 0; sy--)
        for (int k = 0; k < 16; k++) {
            Section *s = c->sec_grid[k][sy];
            u8 *cl = s ? (sky ? s->sky_light : s->block_light) : NULL;
            size_t base = (size_t)(sy * 16 + 2) * LAYER + (size_t)((k >> 2) * 16 + 1) * SIDE + (size_t)(k & 3) * 16 + 1;
            if (!cl) {
                for (int y = 15; y >= 0; y--)
                    for (int z = 0; z < 16; z++) {
                        size_t at = base + (size_t)y * LAYER + (size_t)z * SIDE;
                        memcpy(vol + at, vol + at + LAYER, 16);
                    }
                continue;
            }
            u8 unif = 1, lv = 0;
            if (!dec) {
                u8 b0 = cl[0];
                lv = b0 & 15u;
                if ((b0 >> 4) != lv) unif = 0;
                else for (int i = 1; i < 2048; i++) if (cl[i] != b0) { unif = 0; break; }
            }
            u8 is_unif = sym_io(c, dec, CTX_LGT_UNIF + sky, unif);
            if (dec && is_unif > 1) FAIL(c);
            if (is_unif) {
                u8 is_def = sym_io(c, dec, CTX_LGT_UDEF + sky, (u8)(lv == def_lv));
                if (dec && is_def > 1) FAIL(c);
                if (is_def) lv = def_lv;
                else if (!dec) buf_u8(c, &c->sb[S_LGT_VAL], lv);
                else { lv = rd_u8(c, &c->sr[S_LGT_VAL]); if (lv > 15) FAIL(c); }
                if (dec) memset(cl, (u8)(lv | (lv << 4)), 2048);
                for (int y = 15; y >= 0; y--)
                    for (int z = 0; z < 16; z++)
                        memset(vol + base + (size_t)y * LAYER + (size_t)z * SIDE, lv, 16);
                /* Feed uniform section sample into block-state light classifier. */
                u8 bs0 = blocks[base];
                if (bs0 < 255) {
                    if (lv == 0) { if (zcnt[bs0] < 60000) zcnt[bs0] += 16; }
                    else if (lv == 15) { if (fcnt[bs0] < 60000) fcnt[bs0] += 16; }
                    else { if (ocnt[bs0] < 60000) ocnt[bs0] += 16; }
                }
                continue;
            }
            for (int y = 15; y >= 0; y--) {
                u8 sb = 1;
                if (!dec) {
                    for (int z = 0; z < 16 && sb; z++) {
                        u8 *ab = vol + base + (size_t)(y + 1) * LAYER + (size_t)z * SIDE;
                        u8 *row = cl + ((y << 7) | (z << 3));
                        for (int x = 0; x < 16; x++)
                            if (((row[x >> 1] >> ((x & 1) * 4)) & 15) != ab[x]) { sb = 0; break; }
                    }
                }
                u8 is_sb = sym_io(c, dec, CTX_LGT_SLICE + sky, sb);
                if (dec && is_sb > 1) FAIL(c);
                if (is_sb) {
                    for (int z = 0; z < 16; z++) {
                        size_t at = base + (size_t)y * LAYER + (size_t)z * SIDE;
                        memcpy(vol + at, vol + at + LAYER, 16);
                        if (dec) pack_nib16(cl + ((y << 7) | (z << 3)), vol + at);
                    }
                    continue;
                }
                for (int z = 0; z < 16; z++) {
                    size_t row_at = base + (size_t)y * LAYER + (size_t)z * SIDE;
                    u8 *q = vol + row_at;
                    u8 *row_cl = cl + ((y << 7) | (z << 3));
                    const u8 *b = blocks + row_at;
                    u8 u0 = q[LAYER];
                    if (q[-1] == u0 && all16_u8(q + LAYER, u0) && all16_u8(q - SIDE, u0)) {
                        u8 rw = 1;
                        if (!dec) {
                            u8 b2 = (u8)(u0 | (u0 << 4));
                            for (int i = 0; i < 8; i++) if (row_cl[i] != b2) { rw = 0; break; }
                        }
                        u8 is_rw = sym_io(c, dec, CTX_LGT_ROW + sky, rw);
                        if (dec && is_rw > 1) FAIL(c);
                        if (is_rw) {
                            memset(q, u0, 16);
                            if (dec) memset(row_cl, (u8)(u0 | (u0 << 4)), 8);
                            continue;
                        }
                    }
                    for (int x = 0; x < 16; x++) {
                        u8 u = q[x + LAYER], w = q[x - 1], m = q[x - SIDE];
                        u8 v = dec ? 0 : (u8)((row_cl[x >> 1] >> ((x & 1) * 4)) & 15);
                        u8 bs = b[x];
                        if (bs < 255) {
                            u32 zc = zcnt[bs], fc = fcnt[bs], oc = ocnt[bs];
                            if (zc > (fc + oc) * 4u + 4u) {
                                u8 hit0 = sym_io(c, dec, CTX_LGT_OPQ + sky, (u8)(v == 0));
                                if (dec && hit0 > 1) FAIL(c);
                                if (LIKELY(hit0)) {
                                    q[x] = 0;
                                    if (zc < 60000) zcnt[bs] = (u16)(zc + 1);
                                    continue;
                                }
                            } else if (!sky && fc > (zc + oc) * 4u + 4u) {
                                u8 hitf = sym_io(c, dec, CTX_LGT_EMIT + sky, (u8)(v == 15));
                                if (dec && hitf > 1) FAIL(c);
                                if (LIKELY(hitf)) {
                                    q[x] = 15;
                                    if (fc < 60000) fcnt[bs] = (u16)(fc + 1);
                                    continue;
                                }
                            }
                        }
                        int same_b = (bs == b[x + LAYER]) & (bs == b[x - 1]);
                        if (LIKELY(u == w && w == m)) {
                            u8 uh = sym_io(c, dec, CTX_LGT_UNAN + sky * 2 + same_b, (u8)(v == u));
                            if (dec && uh > 1) FAIL(c);
                            if (LIKELY(uh)) {
                                q[x] = u;
                                if (bs < 255) {
                                    if (u == 0) { if (zcnt[bs] < 60000) zcnt[bs]++; }
                                    else if (u == 15) { if (fcnt[bs] < 60000) fcnt[bs]++; }
                                    else { if (ocnt[bs] < 60000) ocnt[bs]++; }
                                }
                                continue;
                            }
                        }
                        u8 most = u > w ? u : w;
                        if (m > most) most = m;
                        u8 nw = q[x - SIDE - 1];
                        int rising = ((w > nw && w >= m) || (m > nw && m >= w)) && most > 0 && most < 15;
                        int hflat = (w == m && w != u);
                        u8 c0, c1, c2;
                        if (sky && u == 15 && bs == b[x + LAYER]) {
                            c0 = 15; c1 = 14; c2 = 0;
                        } else if (hflat) {
                            c0 = w;
                            c1 = u;
                            c2 = w > u ? (w < 15 ? (u8)(w + 1) : 14) : (w ? (u8)(w - 1) : 0);
                        } else if (rising) {
                            c0 = (u8)(most + 1);
                            c1 = most;
                            c2 = (u8)(most - 1);
                        } else {
                            c0 = most ? (u8)(most - 1) : 0;
                            c1 = most;
                            c2 = (most > 0 && most < 15) ? (u8)(most + 1) : 0;
                        }
                        u8 sym = 3;
                        if (!dec) {
                            if (v == c0) sym = 0;
                            else if (v == c1) sym = 1;
                            else if (v == c2) sym = 2;
                        }
                        int lctx = CTX_LGT_EDGE + sky * 8 + (hflat ? 2 : rising) * 2 + same_b;
                        sym = sym_io(c, dec, lctx, sym);
                        if (sym == 0) v = c0;
                        else if (sym == 1) v = c1;
                        else if (sym == 2) v = c2;
                        else if (sym == 3) {
                            if (!dec) buf_u8(c, &c->sb[S_LGT_VAL], (u8)((v - most) & 15u));
                            else {
                                u8 dv = rd_u8(c, &c->sr[S_LGT_VAL]);
                                if (dv > 15) FAIL(c);
                                v = (u8)((most + dv) & 15u);
                            }
                        } else FAIL(c);
                        q[x] = v;
                        if (bs < 255) {
                            if (v == 0) { if (zcnt[bs] < 60000) zcnt[bs]++; }
                            else if (v == 15) { if (fcnt[bs] < 60000) fcnt[bs]++; }
                            else { if (ocnt[bs] < 60000) ocnt[bs]++; }
                        }
                    }
                    if (dec) pack_nib16(row_cl, q);
                }
            }
        }
}

static void ensure_vol_bufs(AgCodec *c, int layers) {
    size_t cells = (size_t)(layers * 16 + 4) * LAYER;
    if (cells > c->blk_fp_cap) {
        u8 *bf = realloc(c->blk_fp, cells);
        if (!bf) FAIL(c);
        c->blk_fp = bf;
        u8 *lv = realloc(c->light_vol, cells);
        if (!lv) FAIL(c);
        c->light_vol = lv;
        c->blk_fp_cap = cells;
    }
}

static int validate_sections(AgCodec *c, int *lo_out, int *hi_out) {
    int lo = 1 << 20, hi = -(1 << 20), has_blk = 0;
    c->nhk = 0;
    for (int k = 0; k < 16; k++) {
        Chunk *ch = &c->chunks[k];
        for (int i = 0; i < ch->nsections; i++) {
            Section *s = &ch->s[i];
            int uses_vol = s->blocks || s->biomes || s->block_light || s->sky_light || s->nblocks || s->nbiomes;
            if (!uses_vol) continue;
            if (!s->has_y) FAIL(c);
            for (int j = 0; j < i; j++)
                if (ch->s[j].has_y && ch->s[j].y == s->y) FAIL(c);
            if (s->blocks) {
                if (s->nblocks < 2 || s->nblocks > 255) FAIL(c);
                int b = log2_up(s->nblocks);
                if (b < 4) b = 4;
                if (s->lblocks != (i64)longs_of(4096, b)) FAIL(c);
                s->bblocks = b;
            }
            if (s->biomes) {
                if (s->nbiomes < 2 || s->nbiomes > 255) FAIL(c);
                int b = log2_up(s->nbiomes);
                if (b < 1) b = 1;
                if (s->lbiomes != (i64)longs_of(4096, b)) FAIL(c);
                s->bbiomes = b;
            }
            if (s->y < lo) lo = s->y;
            if (s->y > hi) hi = s->y;
            has_blk = 1;
        }
        for (int h = 0; h < ch->nheights; h++) {
            u32 key = ch->h[h].key;
            int found = 0;
            for (int i = 0; i < c->nhk; i++) if (c->hkeys[i] == key) { found = 1; break; }
            if (!found) {
                if (c->nhk >= 8) FAIL(c);
                c->hkeys[c->nhk++] = key;
            }
            has_blk = 1;
        }
    }
    if (has_blk) {
        if (hi < lo) lo = hi = 0;
        int layers = hi - lo + 1;
        if (layers > MAX_LAYERS) FAIL(c);
        for (int k = 0; k < 16; k++) {
            memset(c->sec_grid[k], 0, (size_t)layers * sizeof(Section *));
            Chunk *ch = &c->chunks[k];
            for (int i = 0; i < ch->nsections; i++) {
                Section *s = &ch->s[i];
                int uses_vol = s->blocks || s->biomes || s->block_light || s->sky_light || s->nblocks || s->nbiomes;
                if (!uses_vol) continue;
                int sy = s->y - lo;
                if (sy < 0 || sy >= layers || c->sec_grid[k][sy]) FAIL(c);
                c->sec_grid[k][sy] = s;
            }
        }
    }
    *lo_out = lo;
    *hi_out = hi;
    return has_blk;
}

/* ---- public API ---- */
#ifndef AG_NEWER
AgCodec *ag_codec_new(void) {
    ag_init_base_dict();
    AgCodec *c = calloc(1, sizeof *c);
    if (!c) return NULL;
#ifdef AG_TWICE
    __builtin_cpu_init();
    c->newer = __builtin_cpu_supports("avx2") && __builtin_cpu_supports("bmi") && __builtin_cpu_supports("bmi2") && __builtin_cpu_supports("fma");
#endif
    c->cctx = ZSTD_createCCtx();
    c->dctx = ZSTD_createDCtx();
    c->dyn_str = malloc(sizeof(DynEnt) * MAX_STRINGS);
    c->dyn_str_slots = calloc(STR_HASH_SIZE, sizeof(u16));
    c->dyn_str_used = malloc(sizeof(u32) * STR_HASH_SIZE);
    c->states = malloc(sizeof(DynEnt) * MAX_STATES);
    c->state_slots = calloc(STATE_HASH_SIZE, sizeof(u16));
    c->state_used = malloc(sizeof(u32) * STATE_HASH_SIZE);
    c->schemas = malloc(sizeof(Schema) * MAX_SCHEMAS);
    c->schema_slots = calloc(SCHEMA_HASH_SIZE, sizeof(u16));
    c->schema_used = malloc(sizeof(u32) * SCHEMA_HASH_SIZE);
    c->fields_cap = 8192;
    c->fields = malloc(sizeof(Field) * c->fields_cap);
    c->pals = malloc(sizeof(PalList) * MAX_PALS);
    c->pal_slots = calloc(PAL_HASH_SIZE, sizeof(u16));
    c->pal_used = malloc(sizeof(u32) * PAL_HASH_SIZE);
    c->text_cap = 1u << 18;
    c->text = malloc(c->text_cap);
    c->chunks = calloc(16, sizeof(Chunk));
    c->vol = malloc(sizeof(u16) * 18 * LAYER);
    c->hstops = malloc(8 * 8192);
    c->hpred = malloc(8 * 16 * 256 * sizeof(u16));
    c->g2l = calloc(65536, sizeof(u16));
    c->trans = malloc(65536 * sizeof(u16));
    if (!c->cctx || !c->dctx || !c->dyn_str || !c->dyn_str_slots || !c->dyn_str_used ||
        !c->states || !c->state_slots || !c->state_used || !c->schemas || !c->schema_slots || !c->schema_used ||
        !c->fields || !c->pals || !c->pal_slots || !c->pal_used || !c->text || !c->chunks || !c->vol ||
        !c->hstops || !c->hpred || !c->g2l || !c->trans) {
        ag_codec_free(c);
        return NULL;
    }
    memset(c->vol, 0xFF, sizeof(u16) * 18 * LAYER);
    return c;
}

void ag_codec_free(AgCodec *c) {
    if (!c) return;
    ZSTD_freeCCtx(c->cctx);
    ZSTD_freeDCtx(c->dctx);
    for (int i = 0; i < N_BUFS; i++) free(c->sb[i].d);
    for (int i = 0; i < N_RANS_CTX; i++) free(c->rb[i].d);
    free(c->nbt_group.d);
    free(c->hdr.d);
    free(c->zbuf.d);
    free(c->rans_tmp.d);
    free(c->dec_nbt);
    free(c->dyn_str);
    free(c->dyn_str_slots);
    free(c->dyn_str_used);
    free(c->states);
    free(c->state_slots);
    free(c->state_used);
    free(c->schemas);
    free(c->schema_slots);
    free(c->schema_used);
    free(c->fields);
    free(c->pals);
    free(c->pal_slots);
    free(c->pal_used);
    free(c->text);
    free(c->ids);
    free(c->chunks);
    free(c->vol);
    free(c->blk_fp);
    free(c->light_vol);
    free(c->hstops);
    free(c->hpred);
    free(c->hit_c);
    free(c->pass_c);
    free(c->out_data);
    free(c->g2l);
    free(c->trans);
    free(c);
}

size_t ag_codec_mem(const AgCodec *c) {
    if (!c) return 0;
    size_t mem = c->nbt_group.cap + c->hdr.cap + c->zbuf.cap + c->rans_tmp.cap +
                 c->dec_nbt_cap + c->text_cap + c->blk_fp_cap * 2 + c->out_data_cap +
                 (size_t)c->ids_cap * sizeof(u16) + (size_t)c->fields_cap * sizeof(Field) +
                 (size_t)c->hcnt_cap * sizeof(u32) * 2;
    for (int i = 0; i < N_BUFS; i++) mem += c->sb[i].cap;
    for (int i = 0; i < N_RANS_CTX; i++) mem += c->rb[i].cap;
    return mem;
}

#ifdef AG_TWICE
size_t ag_encode_newer(AgCodec *c, const AgRecord *records, int n, u8 *out, size_t cap);
int ag_decode_newer(AgCodec *c, const u8 *in, size_t len, AgRecord records[AG_SLOTS]);
#endif
#else
size_t ag_encode_newer(AgCodec *c, const AgRecord *records, int n, u8 *out, size_t cap);
int ag_decode_newer(AgCodec *c, const u8 *in, size_t len, AgRecord records[AG_SLOTS]);
#endif

size_t ag_encode(AgCodec *c, const AgRecord *records, int n, u8 *out, size_t cap) {
    if (!c || !records || !out || n < 1 || n > AG_SLOTS) return 0;
#ifdef AG_TWICE
    if (c->newer) return ag_encode_newer(c, records, n, out, cap);
#endif
    if (setjmp(c->fail)) return 0;
    codec_reset(c);

    u16 mask = 0;
    size_t total_rec = 0;
    for (int i = 0; i < n; i++) {
        if (records[i].slot > 15 || (mask >> records[i].slot) || records[i].len < 4 || records[i].len > AG_RECORD_MAX) return 0;
        mask |= (u16)(1u << records[i].slot);
        total_rec += records[i].len;
    }
    for (int i = 0; i < n; i++) {
        u8 *p = records[i].data;
        if (!p || p[0] != 10 || p[1] || p[2]) return 0;
        c->cx = records[i].slot & 3;
        c->cz = records[i].slot >> 2;
        c->rec = p;
        c->rec_end = p + records[i].len;
        u8 *end = code_compound(c, 0, p + 3, (Place){0, 0x1000, 1, NULL}, 0);
        if (end != c->rec_end) return 0;
    }

    int lo = 0, hi = 0;
    int has_blk = validate_sections(c, &lo, &hi);
    const u8 *rans_ptr = NULL;
    size_t rans_len = 0;
    if (has_blk) {
        int layers = hi - lo + 1;
        ensure_vol_bufs(c, layers);
        memset(c->blk_fp, 0xFF, (size_t)(layers * 16 + 4) * LAYER);
        learn_heights_enc(c, layers);
        size_t bbytes = ((size_t)c->max_blk_state + 7) / 8;
        if (bbytes > 8192) return 0;
        for (int hk = 0; hk < c->nhk; hk++)
            buf_bytes(c, &c->sb[S_HEIGHT], c->hstops + (size_t)hk * 8192, bbytes);

        vol_blk_enc(c, layers);
        for (int hk = 0; hk < c->nhk; hk++) {
            u32 key = c->hkeys[hk];
            for (int k = 0; k < 16; k++)
                for (int h = 0; h < c->chunks[k].nheights; h++) {
                    if (c->chunks[k].h[h].key != key) continue;
                    u8 *hp = c->chunks[k].h[h].at;
                    u16 *pred = c->hpred + ((size_t)hk * 16 + (size_t)k) * 256;
                    u32 exc = 0;
                    u8 pos[256];
                    i64 dv[256];
                    for (int i = 0; i < 256; i++) {
                        u32 v = (u32)((be64(hp + (i / 7) * 8) >> ((i % 7) * 9)) & 511);
                        if (v != pred[i]) {
                            pos[exc] = (u8)i;
                            dv[exc] = (i64)v - (i64)pred[i];
                            exc++;
                        }
                    }
                    buf_var32(c, &c->sb[S_HEIGHT], exc);
                    for (u32 e = 0; e < exc; e++) {
                        buf_u8(c, &c->sb[S_HEIGHT], pos[e]);
                        buf_var32(c, &c->sb[S_HEIGHT], (u32)zig(dv[e]));
                    }
                }
        }
        vol_bio_enc(c, layers);
        code_light(c, 0, 1, layers);
        code_light(c, 0, 0, layers);
        rans_ptr = rans8_encode_all(c, &c->sb[S_RANS_HDR], &rans_len);
    }

    c->nbt_group.n = 0;
    u32 bmask = 0;
    size_t nbt_tot = 0;
    for (int i = 0; i < N_BUFS; i++) if (c->sb[i].n) {
        bmask |= (1u << i);
        if (c->sb[i].n > MAX_NBT_GROUP - nbt_tot) return 0;
        nbt_tot += c->sb[i].n;
    }
    buf_var32(c, &c->nbt_group, bmask);
    for (int i = 0; i < N_BUFS; i++) if ((bmask >> i) & 1) buf_var32(c, &c->nbt_group, (u32)c->sb[i].n);
    if (c->nbt_group.n > MAX_NBT_GROUP - nbt_tot) return 0;
    for (int i = 0; i < N_BUFS; i++) if ((bmask >> i) & 1) buf_bytes(c, &c->nbt_group, c->sb[i].d, c->sb[i].n);

    ZSTD_CCtx_reset(c->cctx, ZSTD_reset_session_only);
    ZSTD_CCtx_setParameter(c->cctx, ZSTD_c_compressionLevel, 9);
    ZSTD_CCtx_setParameter(c->cctx, ZSTD_c_contentSizeFlag, 0);
    ZSTD_CCtx_setParameter(c->cctx, ZSTD_c_checksumFlag, 0);

    size_t zb = ZSTD_compressBound(c->nbt_group.n);
    c->zbuf.n = 0;
    if (zb > c->zbuf.cap) buf_grow(c, &c->zbuf, zb);
    size_t zlen = ZSTD_compress2(c->cctx, c->zbuf.d, c->zbuf.cap, c->nbt_group.d, c->nbt_group.n);
    if (ZSTD_isError(zlen)) return 0;

    c->hdr.n = 0;
    buf_u8(c, &c->hdr, (u8)(has_blk ? VER_FULL : VER_NBT));
    buf_u8(c, &c->hdr, (u8)mask);
    buf_u8(c, &c->hdr, (u8)(mask >> 8));
    buf_var32(c, &c->hdr, (u32)total_rec);
    buf_var32(c, &c->hdr, (u32)c->nbt_group.n);
    buf_var32(c, &c->hdr, (u32)zlen);
    if (has_blk) buf_var32(c, &c->hdr, (u32)rans_len);

#ifdef AG_STATS
    ag_stats[0] += (double)(c->hdr.n + zlen);
    ag_stats[1] += (double)rans_len;
#endif
    if (c->hdr.n > cap || zlen > cap - c->hdr.n || rans_len > cap - c->hdr.n - zlen) return 0;
    memcpy(out, c->hdr.d, c->hdr.n);
    memcpy(out + c->hdr.n, c->zbuf.d, zlen);
    if (rans_len) memcpy(out + c->hdr.n + zlen, rans_ptr, rans_len);
    return c->hdr.n + zlen + rans_len;
}

int ag_decode(AgCodec *c, const u8 *in, size_t len, AgRecord records[AG_SLOTS]) {
    if (!c || !in || !records || len < 4) return -1;
#ifdef AG_TWICE
    if (c->newer) return ag_decode_newer(c, in, len, records);
#endif
    if (setjmp(c->fail)) return -1;
    codec_reset(c);

    Rd hr = {in, in + len};
    u8 ver = rd_u8(c, &hr);
    if (ver != VER_FULL && ver != VER_NBT) return -1;
    int has_rans = (ver == VER_FULL);
    u8 m0 = rd_u8(c, &hr);
    u8 m1 = rd_u8(c, &hr);
    u16 mask = (u16)((u16)m0 | ((u16)m1 << 8));
    if (!mask) return -1;
    int n = 0;
    for (int k = 0; k < 16; k++)
        if ((mask >> k) & 1) records[n++] = (AgRecord){(u8)k, NULL, 0};

    u32 total_rec = rd_var32(c, &hr);
    if (total_rec < (u32)n * 4u || (size_t)total_rec > (size_t)n * AG_RECORD_MAX) return -1;
    u32 nbt_raw = rd_var32(c, &hr);
    u32 nbt_comp = rd_var32(c, &hr);
    u32 rans_len = has_rans ? rd_var32(c, &hr) : 0;
    if (nbt_raw == 0 || nbt_raw > MAX_NBT_GROUP) return -1;
    size_t rem = (size_t)(hr.end - hr.p);
    if (nbt_comp > rem || rans_len != rem - nbt_comp) return -1;
    const u8 *zptr = hr.p;
    const u8 *rptr = hr.p + nbt_comp;

    if (nbt_raw > c->dec_nbt_cap) {
        u8 *d = realloc(c->dec_nbt, (size_t)nbt_raw + 4096);
        if (!d) return -1;
        c->dec_nbt = d;
        c->dec_nbt_cap = (size_t)nbt_raw + 4096;
    }
    size_t got = ZSTD_decompressDCtx(c->dctx, c->dec_nbt, nbt_raw, zptr, nbt_comp);
    if (ZSTD_isError(got) || got != nbt_raw) return -1;

    Rd gr = {c->dec_nbt, c->dec_nbt + nbt_raw};
    u32 bmask = rd_var32(c, &gr);
    if (bmask >> N_BUFS) return -1;
    u32 slen[N_BUFS] = {0};
    for (int i = 0; i < N_BUFS; i++)
        if ((bmask >> i) & 1) slen[i] = rd_var32(c, &gr);
    const u8 *sp = gr.p;
    size_t grem = (size_t)(gr.end - sp);
    for (int i = 0; i < N_BUFS; i++) {
        if (slen[i] > grem) return -1;
        c->sr[i] = (Rd){sp, sp + slen[i]};
        sp += slen[i];
        grem -= slen[i];
    }
    if (grem != 0) return -1;

    if (total_rec > c->out_data_cap) {
        u8 *d = realloc(c->out_data, (size_t)total_rec + 4096);
        if (!d) return -1;
        c->out_data = d;
        c->out_data_cap = (size_t)total_rec + 4096;
    }
    u8 *p = c->out_data;
    c->rec_end = c->out_data + total_rec;
    for (int i = 0; i < n; i++) {
        need(c, p, 4);
        records[i].data = p;
        c->rec = p;
        p[0] = 10;
        p[1] = 0;
        p[2] = 0;
        c->cx = records[i].slot & 3;
        c->cz = records[i].slot >> 2;
        u8 *end = code_compound(c, 1, p + 3, (Place){0, 0x1000, 1, NULL}, 0);
        size_t rlen = (size_t)(end - p);
        if (rlen > AG_RECORD_MAX) return -1;
        records[i].len = (u32)rlen;
        p = end;
    }
    if (p != c->out_data + total_rec) return -1;

    int lo = 0, hi = 0;
    int has_blk = validate_sections(c, &lo, &hi);
    if (has_rans != has_blk) return -1;

    if (has_rans) {
        rans8_decode_all(c, &c->sr[S_RANS_HDR], rptr, rans_len);
        int layers = hi - lo + 1;
        ensure_vol_bufs(c, layers);
        memset(c->blk_fp, 0xFF, (size_t)(layers * 16 + 4) * LAYER);
        size_t bbytes = ((size_t)c->max_blk_state + 7) / 8;
        if (bbytes > 8192) return -1;
        for (int hk = 0; hk < c->nhk; hk++)
            rd_bytes(c, &c->sr[S_HEIGHT], c->hstops + (size_t)hk * 8192, bbytes);

        vol_blk_dec(c, layers);
        for (int hk = 0; hk < c->nhk; hk++) {
            u32 key = c->hkeys[hk];
            for (int k = 0; k < 16; k++)
                for (int h = 0; h < c->chunks[k].nheights; h++) {
                    if (c->chunks[k].h[h].key != key) continue;
                    u8 *hp = c->chunks[k].h[h].at;
                    const u16 *pred = c->hpred + ((size_t)hk * 16 + (size_t)k) * 256;
                    u16 vals[256];
                    memcpy(vals, pred, sizeof vals);
                    u32 exc = rd_var32(c, &c->sr[S_HEIGHT]);
                    if (exc > 256) return -1;
                    for (u32 e = 0; e < exc; e++) {
                        u8 idx = rd_u8(c, &c->sr[S_HEIGHT]);
                        i64 dv = zag(rd_var32(c, &c->sr[S_HEIGHT]));
                        i64 hv = (i64)vals[idx] + dv;
                        if (hv < 0 || hv > 511) return -1;
                        vals[idx] = (u16)hv;
                    }
                    u64 word = 0;
                    for (int i = 0; i < 256; i++) {
                        int bit = (i % 7) * 9;
                        if (!bit) word = 0;
                        word |= (u64)vals[i] << bit;
                        if (i % 7 == 6 || i == 255) put64(hp + (i / 7) * 8, word);
                    }
                }
        }
        vol_bio_dec(c, layers);
        code_light(c, 1, 1, layers);
        code_light(c, 1, 0, layers);
        for (int ctx = 0; ctx < N_RANS_CTX; ctx++)
            if (c->rp[ctx] != c->rp_end[ctx]) return -1;
    }
    for (int i = 0; i < N_BUFS; i++)
        if (c->sr[i].p != c->sr[i].end) return -1;
    return n;
}
