/* Count-Min Sketch: depth rows of width counters; an item's count is the
 * minimum of its counter in each row. */
#include "prob.h"

#include <math.h>
#include <string.h>
#include <strings.h>

#define CMS_ENC_VER 0

static ValkeyModuleType *CmsType;

typedef struct {
    uint64_t width, depth, count;
    uint64_t cell; /* CELL_SIZE in bytes (1, 2, 4, 8): counters stay below 2^(8*cell) */
    uint64_t *c;   /* depth * width */
} cms;

static uint64_t cmsCellMax(const cms *s) {
    return s->cell >= 8 ? UINT64_MAX : (1ULL << (8 * s->cell)) - 1;
}

static cms *cmsNew(uint64_t width, uint64_t depth, uint64_t cell) {
    cms *s = ValkeyModule_Calloc(1, sizeof(*s));
    s->width = width;
    s->depth = depth;
    s->cell = cell;
    s->c = ValkeyModule_Calloc(width * depth, sizeof(uint64_t));
    return s;
}

static void cmsFree(void *p) {
    cms *s = p;
    if (!s) return;
    ValkeyModule_Free(s->c);
    ValkeyModule_Free(s);
}

/* 1 if adding `by` to the item would overflow a counter. */
static int cmsWouldOverflow(cms *s, const char *item, size_t len, uint64_t by) {
    uint64_t max = cmsCellMax(s);
    for (uint64_t r = 0; r < s->depth; r++)
        if (s->c[r * s->width + probHash(item, len, r) % s->width] > max - by) return 1;
    return 0;
}

static uint64_t cmsIncr(cms *s, const char *item, size_t len, uint64_t by) {
    uint64_t min = UINT64_MAX;
    for (uint64_t r = 0; r < s->depth; r++) {
        uint64_t *cell = &s->c[r * s->width + probHash(item, len, r) % s->width];
        *cell += by;
        if (*cell < min) min = *cell;
    }
    s->count = s->count > UINT64_MAX - by ? UINT64_MAX : s->count + by;
    return min;
}

static uint64_t cmsQuery(cms *s, const char *item, size_t len) {
    uint64_t min = UINT64_MAX;
    for (uint64_t r = 0; r < s->depth; r++) {
        uint64_t v = s->c[r * s->width + probHash(item, len, r) % s->width];
        if (v < min) min = v;
    }
    return min;
}

static int cmsCreateIn(ValkeyModuleCtx *ctx, ValkeyModuleString *name, uint64_t w, uint64_t d, uint64_t cell) {
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, name, VALKEYMODULE_WRITE, CmsType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (v) return ValkeyModule_ReplyWithError(ctx, "CMS: key already exists");
    ValkeyModule_ModuleTypeSetValue(k, CmsType, cmsNew(w, d, cell));
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

/* Optional trailing "CELL_SIZE n" at argv[pos]. */
static int cmsParseCell(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc, int pos, uint64_t *cell) {
    *cell = 4;
    if (argc == pos) return VALKEYMODULE_OK;
    long long v;
    if (argc != pos + 2 || strcasecmp(ValkeyModule_StringPtrLen(argv[pos], NULL), "CELL_SIZE") ||
        ValkeyModule_StringToLongLong(argv[pos + 1], &v) != VALKEYMODULE_OK || (v != 1 && v != 2 && v != 4 && v != 8)) {
        ValkeyModule_ReplyWithError(ctx, "CMS: CELL_SIZE must be 1, 2, 4 or 8");
        return VALKEYMODULE_ERR;
    }
    *cell = (uint64_t)v;
    return VALKEYMODULE_OK;
}

/* CMS.INITBYDIM key width depth [CELL_SIZE n] */
static int CmsInitByDim(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4 && argc != 6) return ValkeyModule_WrongArity(ctx);
    uint64_t cell;
    if (cmsParseCell(ctx, argv, argc, 4, &cell) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    long long w, d;
    if (ValkeyModule_StringToLongLong(argv[2], &w) != VALKEYMODULE_OK || w < 1)
        return ValkeyModule_ReplyWithError(ctx, "CMS: invalid width");
    if (ValkeyModule_StringToLongLong(argv[3], &d) != VALKEYMODULE_OK || d < 1)
        return ValkeyModule_ReplyWithError(ctx, "CMS: invalid depth");
    if ((unsigned long long)w * (unsigned long long)d > (1ULL << 32))
        return ValkeyModule_ReplyWithError(ctx, "CMS: width x depth is too large");
    return cmsCreateIn(ctx, argv[1], (uint64_t)w, (uint64_t)d, cell);
}

/* CMS.INITBYPROB key error probability [CELL_SIZE n] */
static int CmsInitByProb(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4 && argc != 6) return ValkeyModule_WrongArity(ctx);
    uint64_t cell;
    if (cmsParseCell(ctx, argv, argc, 4, &cell) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    double err, prob;
    if (ValkeyModule_StringToDouble(argv[2], &err) != VALKEYMODULE_OK || err <= 0 || err >= 1)
        return ValkeyModule_ReplyWithError(ctx, "CMS: invalid overestimation value");
    if (ValkeyModule_StringToDouble(argv[3], &prob) != VALKEYMODULE_OK || prob <= 0 || prob >= 1)
        return ValkeyModule_ReplyWithError(ctx, "CMS: invalid prob value");
    uint64_t w = (uint64_t)ceil(2.0 / err);
    uint64_t d = (uint64_t)ceil(log10(prob) / log10(0.5));
    if (d < 1) d = 1;
    if (w * d > (1ULL << 32)) return ValkeyModule_ReplyWithError(ctx, "CMS: width x depth is too large");
    return cmsCreateIn(ctx, argv[1], w, d, cell);
}

/* CMS.INCRBY key item increment [item increment ...] */
static int CmsIncrBy(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4 || (argc - 2) % 2) return ValkeyModule_WrongArity(ctx);
    for (int i = 3; i < argc; i += 2) {
        long long by;
        if (ValkeyModule_StringToLongLong(argv[i], &by) != VALKEYMODULE_OK || by < 0)
            return ValkeyModule_ReplyWithError(ctx, "CMS: Cannot parse number");
    }
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, CmsType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "CMS: key does not exist");
    cms *s = v;
    /* All or nothing: refuse the whole command if any counter would overflow. */
    for (int i = 2; i < argc; i += 2) {
        long long by;
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        ValkeyModule_StringToLongLong(argv[i + 1], &by);
        if (cmsWouldOverflow(s, item, len, (uint64_t)by)) return ValkeyModule_ReplyWithError(ctx, "CMS: INCRBY overflow");
    }
    ValkeyModule_ReplyWithArray(ctx, (argc - 2) / 2);
    for (int i = 2; i < argc; i += 2) {
        long long by;
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        ValkeyModule_StringToLongLong(argv[i + 1], &by);
        ValkeyModule_ReplyWithLongLong(ctx, (long long)cmsIncr(s, item, len, (uint64_t)by));
    }
    ValkeyModule_ReplicateVerbatim(ctx);
    return VALKEYMODULE_OK;
}

/* CMS.QUERY key item [item ...] */
static int CmsQueryCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_READ, CmsType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "CMS: key does not exist");
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 2; i < argc; i++) {
        size_t len;
        const char *item = ValkeyModule_StringPtrLen(argv[i], &len);
        ValkeyModule_ReplyWithLongLong(ctx, (long long)cmsQuery(v, item, len));
    }
    return VALKEYMODULE_OK;
}

/* CMS.MERGE dest numKeys src [src ...] [WEIGHTS w [w ...]] */
static int CmsMerge(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (probMergeKeys(ctx, argv, argc)) return VALKEYMODULE_OK;
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    long long n;
    if (ValkeyModule_StringToLongLong(argv[2], &n) != VALKEYMODULE_OK || n < 1)
        return ValkeyModule_ReplyWithError(ctx, "CMS: invalid numkeys");
    if (3 + n > argc) return ValkeyModule_WrongArity(ctx);
    int wpos = 3 + (int)n;
    long long *weights = ValkeyModule_Calloc(n, sizeof(long long));
    for (long long i = 0; i < n; i++) weights[i] = 1;
    int ret = VALKEYMODULE_OK;
    if (wpos < argc) {
        if (strcasecmp(ValkeyModule_StringPtrLen(argv[wpos], NULL), "WEIGHTS") || argc - wpos - 1 != n) {
            ValkeyModule_ReplyWithError(ctx, "CMS: wrong number of keys/weights");
            goto done;
        }
        for (long long i = 0; i < n; i++)
            if (ValkeyModule_StringToLongLong(argv[wpos + 1 + i], &weights[i]) != VALKEYMODULE_OK) {
                ValkeyModule_ReplyWithError(ctx, "CMS: invalid weight value");
                goto done;
            }
    }
    ValkeyModuleKey *dk;
    void *dv;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, CmsType, &dk, &dv) != VALKEYMODULE_OK) goto done;
    if (!dv) {
        ValkeyModule_ReplyWithError(ctx, "CMS: key does not exist");
        goto done;
    }
    cms *dst = dv;
    cms **srcs = ValkeyModule_Calloc(n, sizeof(cms *));
    for (long long i = 0; i < n; i++) {
        ValkeyModuleKey *sk;
        void *sv;
        if (probOpen(ctx, argv[3 + i], VALKEYMODULE_READ, CmsType, &sk, &sv) != VALKEYMODULE_OK) {
            ValkeyModule_Free(srcs);
            goto done;
        }
        if (!sv) {
            ValkeyModule_ReplyWithError(ctx, "CMS: key does not exist");
            ValkeyModule_Free(srcs);
            goto done;
        }
        cms *s = sv;
        if (s->width != dst->width || s->depth != dst->depth || s->cell != dst->cell) {
            ValkeyModule_ReplyWithError(ctx, "CMS: width/depth is not equal");
            ValkeyModule_Free(srcs);
            goto done;
        }
        srcs[i] = s;
    }
    /* Sources may include the destination: build into a scratch array. */
    uint64_t cells = dst->width * dst->depth;
    uint64_t *acc = ValkeyModule_Calloc(cells, sizeof(uint64_t));
    long long total = 0;
    uint64_t max = cmsCellMax(dst);
    for (long long i = 0; i < n; i++) {
        for (uint64_t c = 0; c < cells; c++) {
            long long sum = (long long)acc[c] + (long long)srcs[i]->c[c] * weights[i];
            acc[c] = sum < 0 ? 0 : (uint64_t)sum > max ? max : (uint64_t)sum;
        }
        total += (long long)srcs[i]->count * weights[i];
    }
    memcpy(dst->c, acc, cells * sizeof(uint64_t));
    dst->count = total < 0 ? 0 : (uint64_t)total;
    ValkeyModule_Free(acc);
    ValkeyModule_Free(srcs);
    ValkeyModule_ReplicateVerbatim(ctx);
    ValkeyModule_ReplyWithSimpleString(ctx, "OK");
done:
    ValkeyModule_Free(weights);
    return ret;
}

/* CMS.INFO key */
static int CmsInfo(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_READ, CmsType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "CMS: key does not exist");
    cms *s = v;
    ValkeyModule_ReplyWithMap(ctx, 4);
    ValkeyModule_ReplyWithSimpleString(ctx, "width");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)s->width);
    ValkeyModule_ReplyWithSimpleString(ctx, "depth");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)s->depth);
    ValkeyModule_ReplyWithSimpleString(ctx, "count");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)s->count);
    ValkeyModule_ReplyWithSimpleString(ctx, "cell size");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)s->cell);
    return VALKEYMODULE_OK;
}

static void *CmsRdbLoad(ValkeyModuleIO *io, int encver) {
    if (encver != CMS_ENC_VER) return NULL;
    uint64_t w = ValkeyModule_LoadUnsigned(io), d = ValkeyModule_LoadUnsigned(io);
    uint64_t cell = ValkeyModule_LoadUnsigned(io);
    cms *s = cmsNew(w, d, cell);
    s->count = ValkeyModule_LoadUnsigned(io);
    size_t len;
    char *buf = ValkeyModule_LoadStringBuffer(io, &len);
    if (len == w * d * sizeof(uint64_t)) memcpy(s->c, buf, len);
    ValkeyModule_Free(buf);
    return s;
}

static void CmsRdbSave(ValkeyModuleIO *io, void *value) {
    cms *s = value;
    ValkeyModule_SaveUnsigned(io, s->width);
    ValkeyModule_SaveUnsigned(io, s->depth);
    ValkeyModule_SaveUnsigned(io, s->cell);
    ValkeyModule_SaveUnsigned(io, s->count);
    ValkeyModule_SaveStringBuffer(io, (const char *)s->c, s->width * s->depth * sizeof(uint64_t));
}

/* No command recreates raw counters, so AOF rewrite stores the value as a
 * RESTORE-style payload through the module's own internal command. */
static void CmsAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *key, void *value) {
    cms *s = value;
    ValkeyModule_EmitAOF(aof, "CMS._LOAD", "slllb", key, (long long)s->width, (long long)s->depth, (long long)s->cell, (const char *)s->c,
                         (size_t)(s->width * s->depth * sizeof(uint64_t)));
    char cnt[32];
    snprintf(cnt, sizeof(cnt), "%llu", (unsigned long long)s->count);
    ValkeyModule_EmitAOF(aof, "CMS._SETCOUNT", "sc", key, cnt);
}

/* CMS._LOAD key width depth cell counters (AOF rewrite only) */
static int CmsLoadCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 6) return ValkeyModule_WrongArity(ctx);
    long long w, d, cell;
    size_t len;
    const char *buf = ValkeyModule_StringPtrLen(argv[5], &len);
    if (ValkeyModule_StringToLongLong(argv[2], &w) != VALKEYMODULE_OK || ValkeyModule_StringToLongLong(argv[3], &d) != VALKEYMODULE_OK ||
        ValkeyModule_StringToLongLong(argv[4], &cell) != VALKEYMODULE_OK || w < 1 || d < 1 ||
        (cell != 1 && cell != 2 && cell != 4 && cell != 8) || len != (size_t)(w * d) * sizeof(uint64_t))
        return ValkeyModule_ReplyWithError(ctx, "CMS: invalid payload");
    ValkeyModuleKey *k = ValkeyModule_OpenKey(ctx, argv[1], VALKEYMODULE_WRITE);
    cms *s = cmsNew((uint64_t)w, (uint64_t)d, (uint64_t)cell);
    memcpy(s->c, buf, len);
    ValkeyModule_ModuleTypeSetValue(k, CmsType, s);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int CmsSetCountCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, CmsType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    unsigned long long c;
    if (!v || ValkeyModule_StringToULongLong(argv[2], &c) != VALKEYMODULE_OK) return ValkeyModule_ReplyWithError(ctx, "CMS: invalid payload");
    ((cms *)v)->count = c;
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static size_t CmsMemUsage(const void *value) {
    const cms *s = value;
    return sizeof(*s) + s->width * s->depth * sizeof(uint64_t);
}

static void CmsDigest(ValkeyModuleDigest *md, void *value) {
    cms *s = value;
    ValkeyModule_DigestAddLongLong(md, (long long)s->width);
    ValkeyModule_DigestAddLongLong(md, (long long)s->depth);
    ValkeyModule_DigestAddLongLong(md, (long long)s->count);
    ValkeyModule_DigestAddStringBuffer(md, (const char *)s->c, s->width * s->depth * sizeof(uint64_t));
    ValkeyModule_DigestEndSequence(md);
}

static void *CmsCopy(ValkeyModuleString *f, ValkeyModuleString *t, const void *value) {
    (void)f;
    (void)t;
    const cms *s = value;
    cms *n = cmsNew(s->width, s->depth, s->cell);
    n->count = s->count;
    memcpy(n->c, s->c, s->width * s->depth * sizeof(uint64_t));
    return n;
}

int CMS_Init(ValkeyModuleCtx *ctx) {
    ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                  .rdb_load = CmsRdbLoad,
                                  .rdb_save = CmsRdbSave,
                                  .aof_rewrite = CmsAofRewrite,
                                  .mem_usage = CmsMemUsage,
                                  .free = cmsFree,
                                  .digest = CmsDigest,
                                  .copy = CmsCopy};
    CmsType = ValkeyModule_CreateDataType(ctx, "cmo-cmskt", CMS_ENC_VER, &tm);
    if (!CmsType) return VALKEYMODULE_ERR;
    if (probRegister(ctx, "cms.initbydim", CmsInitByDim, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cms.initbyprob", CmsInitByProb, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cms.incrby", CmsIncrBy, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "cms.query", CmsQueryCmd, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cms.merge", CmsMerge, "write deny-oom getkeys-api", "write slow", 1, 1, 1) ||
        probRegister(ctx, "cms.info", CmsInfo, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "cms._load", CmsLoadCmd, "write deny-oom", "write slow", 1, 1, 1) ||
        probRegister(ctx, "cms._setcount", CmsSetCountCmd, "write", "write slow", 1, 1, 1))
        return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
