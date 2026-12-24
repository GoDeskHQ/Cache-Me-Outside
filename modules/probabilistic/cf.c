/* Cuckoo filter: buckets of 8-bit fingerprints, two candidate buckets per
 * item, sub-filters added on demand (each `expansion` times larger). */
#include "prob.h"

#include <string.h>
#include <strings.h>

#define CF_ENC_VER 0
#define CF_DEFAULT_CAPACITY 1024
#define CF_DEFAULT_BUCKET 2
#define CF_DEFAULT_ITER 20
#define CF_DEFAULT_EXPANSION 1
#define CF_MAX_EXPANSIONS 32
#define CF_HEADER_MAGIC "CMOCF1"

static ValkeyModuleType *CfType;

typedef struct {
    uint64_t nbuckets; /* power of two */
    uint8_t *data;     /* nbuckets * bucket_size, 0 = empty */
} cfFilter;

typedef struct {
    uint64_t capacity;
    uint16_t bucket_size;
    uint16_t max_iter;
    uint16_t expansion; /* rounded up to a power of two; 0 = never grow */
    uint16_t nfilters;
    uint64_t items, deletes;
    cfFilter *f;
} cuckoo;

static uint64_t nextPow2(uint64_t v) {
    uint64_t p = 1;
    while (p < v && p < (1ULL << 62)) p <<= 1;
    return p;
}

static void cfAddFilter(cuckoo *c, uint64_t nbuckets) {
    c->f = ValkeyModule_Realloc(c->f, sizeof(cfFilter) * (c->nfilters + 1));
    c->f[c->nfilters].nbuckets = nbuckets;
    c->f[c->nfilters].data = ValkeyModule_Calloc(nbuckets * c->bucket_size, 1);
    c->nfilters++;
}

static cuckoo *cfNew(uint64_t capacity, uint16_t bucket, uint16_t iter, uint16_t expansion) {
    cuckoo *c = ValkeyModule_Calloc(1, sizeof(*c));
    c->capacity = capacity;
    c->bucket_size = bucket;
    c->max_iter = iter;
    c->expansion = expansion ? (uint16_t)nextPow2(expansion) : 0;
    uint64_t nb = capacity / bucket;
    cfAddFilter(c, nextPow2(nb ? nb : 1));
    return c;
}

static void cfFree(void *p) {
    cuckoo *c = p;
    if (!c) return;
    for (int i = 0; i < c->nfilters; i++) ValkeyModule_Free(c->f[i].data);
    ValkeyModule_Free(c->f);
    ValkeyModule_Free(c);
}

typedef struct {
    uint64_t h;
    uint8_t fp;
} cfHash;

static cfHash cfHashItem(const char *item, size_t len) {
    cfHash r;
    r.h = probHash(item, len, 0);
    r.fp = (uint8_t)((r.h >> 32) % 255 + 1);
    return r;
}

static uint64_t cfAlt(uint64_t idx, uint8_t fp, uint64_t mask) {
    return (idx ^ ((uint64_t)fp * 0x5bd1e995ULL)) & mask;
}

static uint8_t *cfBucket(cuckoo *c, cfFilter *f, uint64_t idx) {
    return f->data + idx * c->bucket_size;
}

static int cfBucketPut(cuckoo *c, cfFilter *f, uint64_t idx, uint8_t fp) {
    uint8_t *b = cfBucket(c, f, idx);
    for (int i = 0; i < c->bucket_size; i++)
        if (b[i] == 0) {
            b[i] = fp;
            return 1;
        }
    return 0;
}

static int cfBucketCount(cuckoo *c, cfFilter *f, uint64_t idx, uint8_t fp) {
    uint8_t *b = cfBucket(c, f, idx);
    int n = 0;
    for (int i = 0; i < c->bucket_size; i++) n += b[i] == fp;
    return n;
}

static int cfBucketDel(cuckoo *c, cfFilter *f, uint64_t idx, uint8_t fp) {
    uint8_t *b = cfBucket(c, f, idx);
    for (int i = 0; i < c->bucket_size; i++)
        if (b[i] == fp) {
            b[i] = 0;
            return 1;
        }
    return 0;
}

/* Count stored copies of the fingerprint over every sub-filter. */
static uint64_t cfCount(cuckoo *c, cfHash h) {
    uint64_t n = 0;
    for (int i = 0; i < c->nfilters; i++) {
        cfFilter *f = &c->f[i];
        uint64_t mask = f->nbuckets - 1, i1 = h.h & mask, i2 = cfAlt(i1, h.fp, mask);
        n += cfBucketCount(c, f, i1, h.fp);
        if (i2 != i1) n += cfBucketCount(c, f, i2, h.fp);
    }
    return n;
}

static int cfExists(cuckoo *c, cfHash h) {
    for (int i = 0; i < c->nfilters; i++) {
        cfFilter *f = &c->f[i];
        uint64_t mask = f->nbuckets - 1, i1 = h.h & mask;
        if (cfBucketCount(c, f, i1, h.fp) || cfBucketCount(c, f, cfAlt(i1, h.fp, mask), h.fp)) return 1;
    }
    return 0;
}

/* Cuckoo kicks in sub-filter f; rolls back on failure so a full filter keeps
 * every fingerprint it had. Victim choice is deterministic. */
static int cfKickInsert(cuckoo *c, cfFilter *f, cfHash h) {
    uint64_t mask = f->nbuckets - 1;
    uint64_t idx = h.h & mask;
    uint8_t fp = h.fp;
    uint64_t *path_idx = ValkeyModule_Alloc(sizeof(uint64_t) * c->max_iter);
    int *path_slot = ValkeyModule_Alloc(sizeof(int) * c->max_iter);
    int steps = 0, ok = 0;
    for (; steps < c->max_iter; steps++) {
        idx = cfAlt(idx, fp, mask);
        if (cfBucketPut(c, f, idx, fp)) {
            ok = 1;
            break;
        }
        int slot = (int)(((h.h >> 8) + (uint64_t)steps) % c->bucket_size);
        uint8_t *b = cfBucket(c, f, idx);
        uint8_t victim = b[slot];
        b[slot] = fp;
        path_idx[steps] = idx;
        path_slot[steps] = slot;
        fp = victim;
    }
    if (!ok) {
        /* Undo the swaps in reverse order. */
        for (int s = steps - 1; s >= 0; s--) {
            uint8_t *b = cfBucket(c, f, path_idx[s]);
            uint8_t cur = b[path_slot[s]];
            b[path_slot[s]] = fp;
            fp = cur;
        }
    }
    ValkeyModule_Free(path_idx);
    ValkeyModule_Free(path_slot);
    return ok;
}

/* 1 added, 0 full. */
static int cfInsert(cuckoo *c, cfHash h) {
    for (int i = 0; i < c->nfilters; i++) {
        cfFilter *f = &c->f[i];
        uint64_t mask = f->nbuckets - 1, i1 = h.h & mask;
        if (cfBucketPut(c, f, i1, h.fp) || cfBucketPut(c, f, cfAlt(i1, h.fp, mask), h.fp)) goto added;
    }
    if (cfKickInsert(c, &c->f[c->nfilters - 1], h)) goto added;
    if (c->expansion == 0 || c->nfilters > CF_MAX_EXPANSIONS) return 0;
    cfAddFilter(c, c->f[c->nfilters - 1].nbuckets * c->expansion);
    {
        cfFilter *f = &c->f[c->nfilters - 1];
        uint64_t mask = f->nbuckets - 1, i1 = h.h & mask;
        if (!cfBucketPut(c, f, i1, h.fp) && !cfBucketPut(c, f, cfAlt(i1, h.fp, mask), h.fp)) return 0;
    }
added:
    c->items++;
    return 1;
}

static int cfDelete(cuckoo *c, cfHash h) {
    for (int i = c->nfilters - 1; i >= 0; i--) {
        cfFilter *f = &c->f[i];
        uint64_t mask = f->nbuckets - 1, i1 = h.h & mask;
        if (cfBucketDel(c, f, i1, h.fp) || cfBucketDel(c, f, cfAlt(i1, h.fp, mask), h.fp)) {
            c->items--;
            c->deletes++;
            return 1;
        }
    }
    return 0;
}

/* ---- commands ---- */

static int cfParseU(ValkeyModuleString *s, long long lo, long long hi, long long *out) {
    return ValkeyModule_StringToLongLong(s, out) == VALKEYMODULE_OK && *out >= lo && *out <= hi;
}

/* CF.RESERVE key capacity [BUCKETSIZE n] [MAXITERATIONS n] [EXPANSION n] */
static int CfReserve(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3 || argc % 2 == 0) return ValkeyModule_WrongArity(ctx);
    long long cap, bucket = CF_DEFAULT_BUCKET, iter = CF_DEFAULT_ITER, exp = CF_DEFAULT_EXPANSION;
    if (!cfParseU(argv[2], 1, 1LL << 32, &cap)) return ValkeyModule_ReplyWithError(ctx, "ERR Bad capacity");
    for (int i = 3; i < argc; i += 2) {
        const char *o = ValkeyModule_StringPtrLen(argv[i], NULL);
        if (!strcasecmp(o, "BUCKETSIZE")) {
            if (!cfParseU(argv[i + 1], 1, 255, &bucket)) return ValkeyModule_ReplyWithError(ctx, "ERR Bad bucket size");
        } else if (!strcasecmp(o, "MAXITERATIONS")) {
            if (!cfParseU(argv[i + 1], 1, 65535, &iter)) return ValkeyModule_ReplyWithError(ctx, "ERR Bad maxIterations");
        } else if (!strcasecmp(o, "EXPANSION")) {
            if (!cfParseU(argv[i + 1], 0, 32768, &exp)) return ValkeyModule_ReplyWithError(ctx, "ERR Bad expansion");
        } else {
            return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        }
    }
    if (cap < bucket * 2) cap = bucket * 2;
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, CfType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (v) return ValkeyModule_ReplyWithError(ctx, "ERR item exists");
    ValkeyModule_ModuleTypeSetValue(k, CfType, cfNew((uint64_t)cap, (uint16_t)bucket, (uint16_t)iter, (uint16_t)exp));
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static cuckoo *cfOpenOrCreate(ValkeyModuleCtx *ctx, ValkeyModuleString *name, uint64_t cap, int nocreate, int *replied) {
    ValkeyModuleKey *k;
    void *v;
    *replied = 0;
    if (probOpen(ctx, name, VALKEYMODULE_WRITE, CfType, &k, &v) != VALKEYMODULE_OK) {
        *replied = 1;
        return NULL;
    }
    if (v) return v;
    if (nocreate) {
        ValkeyModule_ReplyWithError(ctx, "ERR not found");
        *replied = 1;
        return NULL;
    }
    cuckoo *c = cfNew(cap, CF_DEFAULT_BUCKET, CF_DEFAULT_ITER, CF_DEFAULT_EXPANSION);
    ValkeyModule_ModuleTypeSetValue(k, CfType, c);
    return c;
}

static int cfAddGeneric(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc, int nx) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    int replied;
    cuckoo *c = cfOpenOrCreate(ctx, argv[1], CF_DEFAULT_CAPACITY, 0, &replied);
    if (!c) return VALKEYMODULE_OK;
    size_t len;
    const char *item = ValkeyModule_StringPtrLen(argv[2], &len);
    cfHash h = cfHashItem(item, len);
    if (nx && cfExists(c, h)) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    if (!cfInsert(c, h)) return ValkeyModule_ReplyWithError(ctx, "ERR Filter is full");
    ValkeyModule_ReplicateVerbatim(ctx);
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, nx ? "cf.addnx" : "cf.add", argv[1]);
    return ValkeyModule_ReplyWithLongLong(ctx, 1);
}

static int CfAdd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    return cfAddGeneric(ctx, argv, argc, 0);
}
static int CfAddNx(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    return cfAddGeneric(ctx, argv, argc, 1);
}

/* CF.INSERT[NX] key [CAPACITY n] [NOCREATE] ITEMS item [item ...] */
static int cfInsertGeneric(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc, int nx) {
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    long long cap = CF_DEFAULT_CAPACITY;
    int nocreate = 0, has_cap = 0, pos = 2;
    while (pos < argc) {
        const char *o = ValkeyModule_StringPtrLen(argv[pos], NULL);
        if (!strcasecmp(o, "CAPACITY") && pos + 1 < argc) {
            if (!cfParseU(argv[pos + 1], 1, 1LL << 32, &cap)) return ValkeyModule_ReplyWithError(ctx, "ERR Bad capacity");
            has_cap = 1;
            pos += 2;
        } else if (!strcasecmp(o, "NOCREATE")) {
            nocreate = 1;
            pos++;
        } else if (!strcasecmp(o, "ITEMS")) {
            pos++;
            break;
        } else {
            return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        }
    }
    if (pos >= argc) return ValkeyModule_WrongArity(ctx);
    if (nocreate && has_cap) return ValkeyModule_ReplyWithError(ctx, "ERR NOCREATE and CAPACITY can't be used together");
    if (cap < CF_DEFAULT_BUCKET * 2) cap = CF_DEFAULT_BUCKET * 2;
    int replied;
    cuckoo *c = cfOpenOrCreate(ctx, argv[1], (uint64_t)cap, nocreate, &replied);
    if (!c) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, argc - pos);
    for (int i = pos; i < argc; i++) {
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        cfHash h = cfHashItem(item, len);
        if (nx && cfExists(c, h))
            ValkeyModule_ReplyWithLongLong(ctx, 0);
        else
            ValkeyModule_ReplyWithLongLong(ctx, cfInsert(c, h) ? 1 : -1);
    }
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, nx ? "cf.insertnx" : "cf.insert", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return VALKEYMODULE_OK;
}

static int CfInsert(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    return cfInsertGeneric(ctx, argv, argc, 0);
}
static int CfInsertNx(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    return cfInsertGeneric(ctx, argv, argc, 1);
}

/* Read-side open: wrong type and missing both read as "not there". */
static cuckoo *cfOpenRead(ValkeyModuleCtx *ctx, ValkeyModuleString *name) {
    ValkeyModuleKey *k = ValkeyModule_OpenKey(ctx, name, VALKEYMODULE_READ);
    if (ValkeyModule_KeyType(k) != VALKEYMODULE_KEYTYPE_MODULE || ValkeyModule_ModuleTypeGetType(k) != CfType) return NULL;
    return ValkeyModule_ModuleTypeGetValue(k);
}

static int CfExists(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    cuckoo *c = cfOpenRead(ctx, argv[1]);
    size_t len;
    const char *item = ValkeyModule_StringPtrLen(argv[2], &len);
    return ValkeyModule_ReplyWithLongLong(ctx, c && cfExists(c, cfHashItem(item, len)));
}

static int CfMexists(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    cuckoo *c = cfOpenRead(ctx, argv[1]);
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 2; i < argc; i++) {
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        ValkeyModule_ReplyWithLongLong(ctx, c && cfExists(c, cfHashItem(item, len)));
    }
    return VALKEYMODULE_OK;
}

static int CfCount(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_READ, CfType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    size_t len;
    const char *item = ValkeyModule_StringPtrLen(argv[2], &len);
    return ValkeyModule_ReplyWithLongLong(ctx, (long long)cfCount(v, cfHashItem(item, len)));
}

static int CfDel(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, CfType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "ERR not found");
    size_t len;
    const char *item = ValkeyModule_StringPtrLen(argv[2], &len);
    int ok = cfDelete(v, cfHashItem(item, len));
    if (ok) {
        ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "cf.del", argv[1]);
        ValkeyModule_ReplicateVerbatim(ctx);
    }
    return ValkeyModule_ReplyWithLongLong(ctx, ok);
}

static size_t cfBytes(const cuckoo *c) {
    size_t n = sizeof(*c);
    for (int i = 0; i < c->nfilters; i++) n += sizeof(cfFilter) + c->f[i].nbuckets * c->bucket_size;
    return n;
}

static int CfInfo(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_READ, CfType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "ERR not found");
    cuckoo *c = v;
    uint64_t buckets = 0;
    for (int i = 0; i < c->nfilters; i++) buckets += c->f[i].nbuckets;
    struct {
        const char *name;
        long long val;
    } f[] = {{"Size", (long long)cfBytes(c)},
             {"Number of buckets", (long long)buckets},
             {"Number of filters", c->nfilters},
             {"Number of items inserted", (long long)c->items},
             {"Number of items deleted", (long long)c->deletes},
             {"Bucket size", c->bucket_size},
             {"Expansion rate", c->expansion},
             {"Max iterations", c->max_iter}};
    ValkeyModule_ReplyWithMap(ctx, 8);
    for (int i = 0; i < 8; i++) {
        ValkeyModule_ReplyWithSimpleString(ctx, f[i].name);
        ValkeyModule_ReplyWithLongLong(ctx, f[i].val);
    }
    return VALKEYMODULE_OK;
}

/* ---- SCANDUMP / LOADCHUNK ----
 * Chunk 1 is a header (magic, parameters, sub-filter sizes); chunk k+2 is the
 * bucket data of sub-filter k. The final reply is [0, nil]. */

static void putU64(char *p, uint64_t v) {
    for (int i = 0; i < 8; i++) p[i] = (char)((v >> (8 * i)) & 0xff);
}
static uint64_t getU64(const char *p) {
    uint64_t v = 0;
    for (int i = 0; i < 8; i++) v |= (uint64_t)(unsigned char)p[i] << (8 * i);
    return v;
}

static char *cfHeader(cuckoo *c, size_t *len) {
    *len = 6 + 8 * 7 + 8 * (size_t)c->nfilters;
    char *h = ValkeyModule_Alloc(*len), *p = h;
    memcpy(p, CF_HEADER_MAGIC, 6);
    p += 6;
    uint64_t fields[7] = {c->capacity, c->bucket_size, c->max_iter, c->expansion, c->nfilters, c->items, c->deletes};
    for (int i = 0; i < 7; i++, p += 8) putU64(p, fields[i]);
    for (int i = 0; i < c->nfilters; i++, p += 8) putU64(p, c->f[i].nbuckets);
    return h;
}

static cuckoo *cfFromHeader(const char *h, size_t len) {
    if (len < 6 + 56 || memcmp(h, CF_HEADER_MAGIC, 6)) return NULL;
    const char *p = h + 6;
    uint64_t fl[7];
    for (int i = 0; i < 7; i++, p += 8) fl[i] = getU64(p);
    if (fl[1] < 1 || fl[1] > 255 || fl[4] < 1 || fl[4] > CF_MAX_EXPANSIONS + 1 || len != 6 + 56 + 8 * fl[4]) return NULL;
    cuckoo *c = ValkeyModule_Calloc(1, sizeof(*c));
    c->capacity = fl[0];
    c->bucket_size = (uint16_t)fl[1];
    c->max_iter = (uint16_t)fl[2];
    c->expansion = (uint16_t)fl[3];
    c->items = fl[5];
    c->deletes = fl[6];
    for (uint64_t i = 0; i < fl[4]; i++, p += 8) {
        uint64_t nb = getU64(p);
        if (nb == 0 || (nb & (nb - 1)) || nb > (1ULL << 40)) {
            cfFree(c);
            return NULL;
        }
        cfAddFilter(c, nb);
    }
    return c;
}

static int CfScanDump(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    long long it;
    if (ValkeyModule_StringToLongLong(argv[2], &it) != VALKEYMODULE_OK || it < 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR Invalid iterator");
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_READ, CfType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "ERR not found");
    cuckoo *c = v;
    ValkeyModule_ReplyWithArray(ctx, 2);
    if (it == 0) {
        size_t len;
        char *h = cfHeader(c, &len);
        ValkeyModule_ReplyWithLongLong(ctx, 1);
        ValkeyModule_ReplyWithStringBuffer(ctx, h, len);
        ValkeyModule_Free(h);
    } else if (it <= c->nfilters) {
        cfFilter *f = &c->f[it - 1];
        ValkeyModule_ReplyWithLongLong(ctx, it + 1);
        ValkeyModule_ReplyWithStringBuffer(ctx, (const char *)f->data, f->nbuckets * c->bucket_size);
    } else {
        ValkeyModule_ReplyWithLongLong(ctx, 0);
        ValkeyModule_ReplyWithNull(ctx);
    }
    return VALKEYMODULE_OK;
}

static int CfLoadChunk(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4) return ValkeyModule_WrongArity(ctx);
    long long it;
    if (ValkeyModule_StringToLongLong(argv[2], &it) != VALKEYMODULE_OK || it < 1)
        return ValkeyModule_ReplyWithError(ctx, "ERR Invalid iterator");
    size_t len;
    const char *data = ValkeyModule_StringPtrLen(argv[3], &len);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, CfType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (it == 1) {
        cuckoo *c = cfFromHeader(data, len);
        if (!c) return ValkeyModule_ReplyWithError(ctx, "ERR received bad data");
        ValkeyModule_ModuleTypeSetValue(k, CfType, c);
    } else {
        cuckoo *c = v;
        if (!c) return ValkeyModule_ReplyWithError(ctx, "ERR not found");
        if (it - 2 >= c->nfilters || len != c->f[it - 2].nbuckets * c->bucket_size)
            return ValkeyModule_ReplyWithError(ctx, "ERR received bad data");
        memcpy(c->f[it - 2].data, data, len);
    }
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

/* ---- type methods ---- */

static void *CfRdbLoad(ValkeyModuleIO *io, int encver) {
    if (encver != CF_ENC_VER) return NULL;
    size_t hl;
    char *h = ValkeyModule_LoadStringBuffer(io, &hl);
    cuckoo *c = cfFromHeader(h, hl);
    ValkeyModule_Free(h);
    if (!c) return NULL;
    for (int i = 0; i < c->nfilters; i++) {
        size_t dl;
        char *d = ValkeyModule_LoadStringBuffer(io, &dl);
        if (dl == c->f[i].nbuckets * c->bucket_size) memcpy(c->f[i].data, d, dl);
        ValkeyModule_Free(d);
    }
    return c;
}

static void CfRdbSave(ValkeyModuleIO *io, void *value) {
    cuckoo *c = value;
    size_t hl;
    char *h = cfHeader(c, &hl);
    ValkeyModule_SaveStringBuffer(io, h, hl);
    ValkeyModule_Free(h);
    for (int i = 0; i < c->nfilters; i++)
        ValkeyModule_SaveStringBuffer(io, (const char *)c->f[i].data, c->f[i].nbuckets * c->bucket_size);
}

static void CfAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *key, void *value) {
    cuckoo *c = value;
    size_t hl;
    char *h = cfHeader(c, &hl);
    ValkeyModule_EmitAOF(aof, "CF.LOADCHUNK", "slb", key, 1LL, h, hl);
    ValkeyModule_Free(h);
    for (int i = 0; i < c->nfilters; i++)
        ValkeyModule_EmitAOF(aof, "CF.LOADCHUNK", "slb", key, (long long)i + 2, (const char *)c->f[i].data,
                             (size_t)(c->f[i].nbuckets * c->bucket_size));
}

static size_t CfMemUsage(const void *value) {
    return cfBytes(value);
}

static void CfDigest(ValkeyModuleDigest *md, void *value) {
    cuckoo *c = value;
    size_t hl;
    char *h = cfHeader(c, &hl);
    ValkeyModule_DigestAddStringBuffer(md, h, hl);
    ValkeyModule_Free(h);
    for (int i = 0; i < c->nfilters; i++)
        ValkeyModule_DigestAddStringBuffer(md, (const char *)c->f[i].data, c->f[i].nbuckets * c->bucket_size);
    ValkeyModule_DigestEndSequence(md);
}

static void *CfCopy(ValkeyModuleString *f, ValkeyModuleString *t, const void *value) {
    (void)f;
    (void)t;
    const cuckoo *s = value;
    size_t hl;
    char *h = cfHeader((cuckoo *)s, &hl);
    cuckoo *c = cfFromHeader(h, hl);
    ValkeyModule_Free(h);
    for (int i = 0; i < c->nfilters; i++) memcpy(c->f[i].data, s->f[i].data, s->f[i].nbuckets * s->bucket_size);
    return c;
}

int CF_Init(ValkeyModuleCtx *ctx) {
    ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                  .rdb_load = CfRdbLoad,
                                  .rdb_save = CfRdbSave,
                                  .aof_rewrite = CfAofRewrite,
                                  .mem_usage = CfMemUsage,
                                  .free = cfFree,
                                  .digest = CfDigest,
                                  .copy = CfCopy};
    CfType = ValkeyModule_CreateDataType(ctx, "cmo-cfltr", CF_ENC_VER, &tm);
    if (!CfType) return VALKEYMODULE_ERR;
    if (probRegister(ctx, "cf.reserve", CfReserve, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cf.add", CfAdd, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cf.addnx", CfAddNx, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cf.insert", CfInsert, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cf.insertnx", CfInsertNx, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cf.exists", CfExists, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cf.mexists", CfMexists, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cf.count", CfCount, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cf.del", CfDel, "write fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cf.info", CfInfo, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cf.scandump", CfScanDump, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cf.loadchunk", CfLoadChunk, "write deny-oom", "write slow", 1, 1, 1))
        return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
