/* Top-K: HeavyKeeper counters (depth rows x width buckets of fingerprint +
 * count) plus a min-heap of the k heaviest items. Decay decisions use a hash
 * of the item and bucket state instead of a random generator, so replicas and
 * AOF replays reach the same state. */
#include "prob.h"

#include <math.h>
#include <stdio.h>
#include <string.h>
#include <strings.h>

#define TOPK_ENC_VER 0
#define TOPK_MAX_INCR 100000

static ValkeyModuleType *TopkType;

typedef struct {
    uint32_t fp;
    uint32_t count;
} hkBucket;

typedef struct {
    char *item;
    size_t len;
    uint32_t fp;
    uint64_t count;
} heapEntry;

typedef struct {
    uint32_t k, width, depth;
    double decay;
    hkBucket *b;     /* depth * width */
    heapEntry *heap; /* min-heap by count, n entries */
    uint32_t n;
    double lookup[256]; /* decay^i */
} topk;

static void topkInitLookup(topk *t) {
    for (int i = 0; i < 256; i++) t->lookup[i] = pow(t->decay, i);
}

static topk *topkNew(uint32_t k, uint32_t width, uint32_t depth, double decay) {
    topk *t = ValkeyModule_Calloc(1, sizeof(*t));
    t->k = k;
    t->width = width;
    t->depth = depth;
    t->decay = decay;
    t->b = ValkeyModule_Calloc((size_t)width * depth, sizeof(hkBucket));
    t->heap = ValkeyModule_Calloc(k, sizeof(heapEntry));
    topkInitLookup(t);
    return t;
}

static void topkFree(void *p) {
    topk *t = p;
    if (!t) return;
    for (uint32_t i = 0; i < t->n; i++) ValkeyModule_Free(t->heap[i].item);
    ValkeyModule_Free(t->heap);
    ValkeyModule_Free(t->b);
    ValkeyModule_Free(t);
}

static void heapSwap(topk *t, uint32_t a, uint32_t b) {
    heapEntry tmp = t->heap[a];
    t->heap[a] = t->heap[b];
    t->heap[b] = tmp;
}

static void heapDown(topk *t, uint32_t i) {
    for (;;) {
        uint32_t l = 2 * i + 1, r = l + 1, m = i;
        if (l < t->n && t->heap[l].count < t->heap[m].count) m = l;
        if (r < t->n && t->heap[r].count < t->heap[m].count) m = r;
        if (m == i) return;
        heapSwap(t, i, m);
        i = m;
    }
}

static void heapUp(topk *t, uint32_t i) {
    while (i > 0) {
        uint32_t p = (i - 1) / 2;
        if (t->heap[p].count <= t->heap[i].count) return;
        heapSwap(t, i, p);
        i = p;
    }
}

static int heapFind(topk *t, const char *item, size_t len, uint32_t fp) {
    for (uint32_t i = 0; i < t->n; i++)
        if (t->heap[i].fp == fp && t->heap[i].len == len && memcmp(t->heap[i].item, item, len) == 0) return (int)i;
    return -1;
}

/* Add `incr` to the item. Returns the item pushed out of the heap (caller
 * frees) or NULL; *elen gets its length. */
static char *topkAdd(topk *t, const char *item, size_t len, uint32_t incr, size_t *elen) {
    uint64_t h = probHash(item, len, 0x746f706bULL);
    uint32_t fp = (uint32_t)(h >> 32) | 1;
    uint64_t est = 0;
    for (uint32_t r = 0; r < t->depth; r++) {
        hkBucket *bk = &t->b[(size_t)r * t->width + probHash(item, len, r) % t->width];
        if (bk->count == 0) {
            bk->fp = fp;
            bk->count = incr;
        } else if (bk->fp == fp) {
            bk->count = bk->count > UINT32_MAX - incr ? UINT32_MAX : bk->count + incr;
        } else {
            for (uint32_t step = 0; step < incr; step++) {
                double p = bk->count < 256 ? t->lookup[bk->count] : pow(t->decay, bk->count);
                /* Deterministic "random" in [0,1) from the item, row and bucket state. */
                uint64_t s = h ^ ((uint64_t)r << 48) ^ ((uint64_t)bk->count << 16) ^ step;
                double u = (double)(probHash((const char *)&s, sizeof(s), 0x6b656570ULL) >> 11) / 9007199254740992.0;
                if (u < p) {
                    bk->count--;
                    if (bk->count == 0) {
                        bk->fp = fp;
                        bk->count = incr - step;
                        break;
                    }
                }
            }
        }
        if (bk->fp == fp && bk->count > est) est = bk->count;
    }
    *elen = 0;
    int pos = heapFind(t, item, len, fp);
    if (pos >= 0) {
        if (est > t->heap[pos].count) t->heap[pos].count = est;
        heapDown(t, (uint32_t)pos);
        return NULL;
    }
    if (t->n < t->k) {
        heapEntry *e = &t->heap[t->n];
        e->item = ValkeyModule_Alloc(len ? len : 1);
        memcpy(e->item, item, len);
        e->len = len;
        e->fp = fp;
        e->count = est;
        t->n++;
        heapUp(t, t->n - 1);
        return NULL;
    }
    if (est > t->heap[0].count) {
        char *out = t->heap[0].item;
        *elen = t->heap[0].len;
        t->heap[0].item = ValkeyModule_Alloc(len ? len : 1);
        memcpy(t->heap[0].item, item, len);
        t->heap[0].len = len;
        t->heap[0].fp = fp;
        t->heap[0].count = est;
        heapDown(t, 0);
        return out;
    }
    return NULL;
}

static uint64_t topkCount(topk *t, const char *item, size_t len) {
    uint64_t h = probHash(item, len, 0x746f706bULL);
    uint32_t fp = (uint32_t)(h >> 32) | 1;
    uint64_t est = 0;
    for (uint32_t r = 0; r < t->depth; r++) {
        hkBucket *bk = &t->b[(size_t)r * t->width + probHash(item, len, r) % t->width];
        if (bk->fp == fp && bk->count > est) est = bk->count;
    }
    return est;
}

/* TOPK.RESERVE key topk [width depth decay] */
static int TopkReserve(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3 && argc != 6) return ValkeyModule_WrongArity(ctx);
    long long k, w = 8, d = 7;
    double decay = 0.9;
    if (ValkeyModule_StringToLongLong(argv[2], &k) != VALKEYMODULE_OK || k < 1 || k > 100000)
        return ValkeyModule_ReplyWithError(ctx, "TopK: invalid k");
    if (argc == 6) {
        if (ValkeyModule_StringToLongLong(argv[3], &w) != VALKEYMODULE_OK || w < 1 || w > (1LL << 24))
            return ValkeyModule_ReplyWithError(ctx, "TopK: invalid width");
        if (ValkeyModule_StringToLongLong(argv[4], &d) != VALKEYMODULE_OK || d < 1 || d > 1024)
            return ValkeyModule_ReplyWithError(ctx, "TopK: invalid depth");
        if (ValkeyModule_StringToDouble(argv[5], &decay) != VALKEYMODULE_OK || decay <= 0 || decay > 1)
            return ValkeyModule_ReplyWithError(ctx, "TopK: invalid decay value. must be '<= 1' & '> 0'");
    }
    ValkeyModuleKey *key;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, TopkType, &key, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (v) return ValkeyModule_ReplyWithError(ctx, "TopK: key already exists");
    ValkeyModule_ModuleTypeSetValue(key, TopkType, topkNew((uint32_t)k, (uint32_t)w, (uint32_t)d, decay));
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static topk *topkOpenOrReply(ValkeyModuleCtx *ctx, ValkeyModuleString *name, int mode) {
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, name, mode, TopkType, &k, &v) != VALKEYMODULE_OK) return NULL;
    if (!v) ValkeyModule_ReplyWithError(ctx, "TopK: key does not exist");
    return v;
}

static void replyExpelled(ValkeyModuleCtx *ctx, char *out, size_t len) {
    if (out) {
        ValkeyModule_ReplyWithStringBuffer(ctx, out, len);
        ValkeyModule_Free(out);
    } else {
        ValkeyModule_ReplyWithNull(ctx);
    }
}

/* TOPK.ADD key item [item ...] */
static int TopkAddCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_WRITE);
    if (!t) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 2; i < argc; i++) {
        size_t len, elen = 0;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        char *out = topkAdd(t, item, len, 1, &elen);
        replyExpelled(ctx, out, elen);
    }
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "topk.add", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return VALKEYMODULE_OK;
}

/* TOPK.INCRBY key item increment [item increment ...] */
static int TopkIncrBy(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4 || (argc - 2) % 2) return ValkeyModule_WrongArity(ctx);
    for (int i = 3; i < argc; i += 2) {
        long long by;
        if (ValkeyModule_StringToLongLong(argv[i], &by) != VALKEYMODULE_OK || by < 0 || by > TOPK_MAX_INCR)
            return ValkeyModule_ReplyWithError(ctx, "TopK: increment must be an integer between 0 and 100000");
    }
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_WRITE);
    if (!t) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, (argc - 2) / 2);
    for (int i = 2; i < argc; i += 2) {
        long long by;
        size_t len, elen = 0;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        ValkeyModule_StringToLongLong(argv[i + 1], &by);
        if (by == 0) {
            ValkeyModule_ReplyWithNull(ctx);
            continue;
        }
        char *out = topkAdd(t, item, len, (uint32_t)by, &elen);
        replyExpelled(ctx, out, elen);
    }
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "topk.incrby", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return VALKEYMODULE_OK;
}

static int TopkQuery(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 2; i < argc; i++) {
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        uint64_t h = probHash(item, len, 0x746f706bULL);
        ValkeyModule_ReplyWithLongLong(ctx, heapFind(t, item, len, (uint32_t)(h >> 32) | 1) >= 0);
    }
    return VALKEYMODULE_OK;
}

static int TopkCountCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 2; i < argc; i++) {
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        ValkeyModule_ReplyWithLongLong(ctx, (long long)topkCount(t, item, len));
    }
    return VALKEYMODULE_OK;
}

static int cmpByCountDesc(const void *a, const void *b) {
    const heapEntry *x = *(const heapEntry *const *)a, *y = *(const heapEntry *const *)b;
    if (x->count != y->count) return x->count > y->count ? -1 : 1;
    size_t l = x->len < y->len ? x->len : y->len;
    int c = memcmp(x->item, y->item, l);
    return c ? c : (x->len < y->len ? -1 : x->len > y->len);
}

/* TOPK.LIST key [WITHCOUNT] */
static int TopkList(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2 && argc != 3) return ValkeyModule_WrongArity(ctx);
    int withcount = 0;
    if (argc == 3) {
        if (strcasecmp(ValkeyModule_StringPtrLen(argv[2], NULL), "WITHCOUNT")) return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        withcount = 1;
    }
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    heapEntry **sorted = ValkeyModule_Alloc(sizeof(heapEntry *) * (t->n ? t->n : 1));
    for (uint32_t i = 0; i < t->n; i++) sorted[i] = &t->heap[i];
    qsort(sorted, t->n, sizeof(heapEntry *), cmpByCountDesc);
    ValkeyModule_ReplyWithArray(ctx, (long)t->n * (withcount ? 2 : 1));
    for (uint32_t i = 0; i < t->n; i++) {
        ValkeyModule_ReplyWithStringBuffer(ctx, sorted[i]->item, sorted[i]->len);
        if (withcount) ValkeyModule_ReplyWithLongLong(ctx, (long long)sorted[i]->count);
    }
    ValkeyModule_Free(sorted);
    return VALKEYMODULE_OK;
}

static int TopkInfo(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithMap(ctx, 4);
    ValkeyModule_ReplyWithSimpleString(ctx, "k");
    ValkeyModule_ReplyWithLongLong(ctx, t->k);
    ValkeyModule_ReplyWithSimpleString(ctx, "width");
    ValkeyModule_ReplyWithLongLong(ctx, t->width);
    ValkeyModule_ReplyWithSimpleString(ctx, "depth");
    ValkeyModule_ReplyWithLongLong(ctx, t->depth);
    ValkeyModule_ReplyWithSimpleString(ctx, "decay");
    ValkeyModule_ReplyWithDouble(ctx, t->decay);
    return VALKEYMODULE_OK;
}

/* ---- type methods ---- */

static void *TopkRdbLoad(ValkeyModuleIO *io, int encver) {
    if (encver != TOPK_ENC_VER) return NULL;
    uint32_t k = (uint32_t)ValkeyModule_LoadUnsigned(io), w = (uint32_t)ValkeyModule_LoadUnsigned(io),
             d = (uint32_t)ValkeyModule_LoadUnsigned(io);
    double decay = ValkeyModule_LoadDouble(io);
    topk *t = topkNew(k, w, d, decay);
    size_t len;
    char *buf = ValkeyModule_LoadStringBuffer(io, &len);
    if (len == (size_t)w * d * sizeof(hkBucket)) memcpy(t->b, buf, len);
    ValkeyModule_Free(buf);
    t->n = (uint32_t)ValkeyModule_LoadUnsigned(io);
    if (t->n > k) t->n = k;
    for (uint32_t i = 0; i < t->n; i++) {
        t->heap[i].item = ValkeyModule_LoadStringBuffer(io, &t->heap[i].len);
        t->heap[i].fp = (uint32_t)ValkeyModule_LoadUnsigned(io);
        t->heap[i].count = ValkeyModule_LoadUnsigned(io);
    }
    return t;
}

static void TopkRdbSave(ValkeyModuleIO *io, void *value) {
    topk *t = value;
    ValkeyModule_SaveUnsigned(io, t->k);
    ValkeyModule_SaveUnsigned(io, t->width);
    ValkeyModule_SaveUnsigned(io, t->depth);
    ValkeyModule_SaveDouble(io, t->decay);
    ValkeyModule_SaveStringBuffer(io, (const char *)t->b, (size_t)t->width * t->depth * sizeof(hkBucket));
    ValkeyModule_SaveUnsigned(io, t->n);
    for (uint32_t i = 0; i < t->n; i++) {
        ValkeyModule_SaveStringBuffer(io, t->heap[i].item, t->heap[i].len);
        ValkeyModule_SaveUnsigned(io, t->heap[i].fp);
        ValkeyModule_SaveUnsigned(io, t->heap[i].count);
    }
}

/* AOF rewrite: TOPK._LOAD carries the counters and heap (internal command). */
static void TopkAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *key, void *value) {
    topk *t = value;
    char decay[64];
    snprintf(decay, sizeof(decay), "%.17g", t->decay);
    ValkeyModule_EmitAOF(aof, "TOPK._LOAD", "slllcb", key, (long long)t->k, (long long)t->width, (long long)t->depth, decay,
                         (const char *)t->b, (size_t)t->width * t->depth * sizeof(hkBucket));
    for (uint32_t i = 0; i < t->n; i++)
        ValkeyModule_EmitAOF(aof, "TOPK._LOADITEM", "sbll", key, t->heap[i].item, t->heap[i].len, (long long)t->heap[i].fp,
                             (long long)t->heap[i].count);
}

static int TopkLoadCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 7) return ValkeyModule_WrongArity(ctx);
    long long k, w, d;
    double decay;
    size_t len;
    const char *buf = ValkeyModule_StringPtrLen(argv[6], &len);
    if (ValkeyModule_StringToLongLong(argv[2], &k) != VALKEYMODULE_OK || ValkeyModule_StringToLongLong(argv[3], &w) != VALKEYMODULE_OK ||
        ValkeyModule_StringToLongLong(argv[4], &d) != VALKEYMODULE_OK || ValkeyModule_StringToDouble(argv[5], &decay) != VALKEYMODULE_OK ||
        k < 1 || w < 1 || d < 1 || len != (size_t)(w * d) * sizeof(hkBucket))
        return ValkeyModule_ReplyWithError(ctx, "TopK: invalid payload");
    ValkeyModuleKey *key = ValkeyModule_OpenKey(ctx, argv[1], VALKEYMODULE_WRITE);
    topk *t = topkNew((uint32_t)k, (uint32_t)w, (uint32_t)d, decay);
    memcpy(t->b, buf, len);
    ValkeyModule_ModuleTypeSetValue(key, TopkType, t);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int TopkLoadItemCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 5) return ValkeyModule_WrongArity(ctx);
    topk *t = topkOpenOrReply(ctx, argv[1], VALKEYMODULE_WRITE);
    if (!t) return VALKEYMODULE_OK;
    long long fp, count;
    if (ValkeyModule_StringToLongLong(argv[3], &fp) != VALKEYMODULE_OK || ValkeyModule_StringToLongLong(argv[4], &count) != VALKEYMODULE_OK ||
        t->n >= t->k)
        return ValkeyModule_ReplyWithError(ctx, "TopK: invalid payload");
    size_t len;
    const char *item = ValkeyModule_StringPtrLen(argv[2], &len);
    heapEntry *e = &t->heap[t->n];
    e->item = ValkeyModule_Alloc(len ? len : 1);
    memcpy(e->item, item, len);
    e->len = len;
    e->fp = (uint32_t)fp;
    e->count = (uint64_t)count;
    t->n++;
    heapUp(t, t->n - 1);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static size_t TopkMemUsage(const void *value) {
    const topk *t = value;
    size_t n = sizeof(*t) + (size_t)t->width * t->depth * sizeof(hkBucket) + t->k * sizeof(heapEntry);
    for (uint32_t i = 0; i < t->n; i++) n += t->heap[i].len;
    return n;
}

static void TopkDigest(ValkeyModuleDigest *md, void *value) {
    topk *t = value;
    ValkeyModule_DigestAddStringBuffer(md, (const char *)t->b, (size_t)t->width * t->depth * sizeof(hkBucket));
    ValkeyModule_DigestEndSequence(md);
    for (uint32_t i = 0; i < t->n; i++) {
        ValkeyModule_DigestAddStringBuffer(md, t->heap[i].item, t->heap[i].len);
        ValkeyModule_DigestAddLongLong(md, (long long)t->heap[i].count);
        ValkeyModule_DigestEndSequence(md);
    }
}

static void *TopkCopy(ValkeyModuleString *f, ValkeyModuleString *to, const void *value) {
    (void)f;
    (void)to;
    const topk *s = value;
    topk *t = topkNew(s->k, s->width, s->depth, s->decay);
    memcpy(t->b, s->b, (size_t)s->width * s->depth * sizeof(hkBucket));
    for (uint32_t i = 0; i < s->n; i++) {
        t->heap[i] = s->heap[i];
        t->heap[i].item = ValkeyModule_Alloc(s->heap[i].len ? s->heap[i].len : 1);
        memcpy(t->heap[i].item, s->heap[i].item, s->heap[i].len);
    }
    t->n = s->n;
    return t;
}

int TOPK_Init(ValkeyModuleCtx *ctx) {
    ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                  .rdb_load = TopkRdbLoad,
                                  .rdb_save = TopkRdbSave,
                                  .aof_rewrite = TopkAofRewrite,
                                  .mem_usage = TopkMemUsage,
                                  .free = topkFree,
                                  .digest = TopkDigest,
                                  .copy = TopkCopy};
    TopkType = ValkeyModule_CreateDataType(ctx, "cmo-topkh", TOPK_ENC_VER, &tm);
    if (!TopkType) return VALKEYMODULE_ERR;
    if (probRegister(ctx, "topk.reserve", TopkReserve, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "topk.add", TopkAddCmd, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "topk.incrby", TopkIncrBy, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "topk.query", TopkQuery, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "topk.count", TopkCountCmd, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "topk.list", TopkList, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "topk.info", TopkInfo, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "topk._load", TopkLoadCmd, "write deny-oom", "write slow", 1, 1, 1) ||
        probRegister(ctx, "topk._loaditem", TopkLoadItemCmd, "write deny-oom", "write slow", 1, 1, 1))
        return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
