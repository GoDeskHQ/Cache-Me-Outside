/*
 * Vector sets (V* commands): a key holds named elements, each with a vector
 * of a fixed dimension and optional JSON attributes.
 *
 * Similarity search is exact: VSIM scores every element (cosine similarity
 * mapped to 0..1, 1 = same direction). There is no HNSW graph; VLINKS reports
 * each element's M nearest neighbours computed on demand, and the EF / M /
 * NOTHREAD / TRUTH options are accepted for compatibility. Vectors are stored
 * as float32 (NOQUANT), int8 with a per-vector scale (Q8, the default) or sign
 * bits (BIN). REDUCE uses a random-sign projection seeded from the key name
 * and dimensions, so replicas and AOF replays build the same matrix.
 */
#include "../../src/valkeymodule.h"

#include <ctype.h>
#include <math.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>

#include "vfilter.h"

#define VS_ENC_VER 0
#define VS_DEFAULT_COUNT 10
#define VS_DEFAULT_M 16
#define VS_DEFAULT_EF 200

enum { Q_NOQUANT = 0, Q_Q8 = 1, Q_BIN = 2 };
static const char *qname[] = {"f32", "int8", "bin"};

static ValkeyModuleType *VsType;

typedef struct {
    char *name;
    size_t nlen;
    void *vec;     /* float[dim] | int8[dim] | bits[(dim+7)/8] */
    float scale;   /* Q8: value = int8 * scale; also the L2 norm for BIN/f32 */
    char *attr;    /* JSON text or NULL */
    size_t alen;
} vsElem;

typedef struct {
    uint32_t dim;      /* stored dimension (after REDUCE) */
    uint32_t orig_dim; /* input dimension */
    int quant;
    uint32_t m;
    uint64_t uid;      /* seed for REDUCE projection */
    float *proj;       /* orig_dim x dim, or NULL */
    vsElem *e;
    uint64_t n, cap;
    ValkeyModuleDict *idx; /* name -> position + 1 */
} vset;

/* ---- helpers ---- */

static uint64_t splitmix(uint64_t *x) {
    uint64_t z = (*x += 0x9e3779b97f4a7c15ULL);
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ULL;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebULL;
    return z ^ (z >> 31);
}

static void vsBuildProjection(vset *v) {
    v->proj = ValkeyModule_Alloc(sizeof(float) * v->orig_dim * v->dim);
    uint64_t s = v->uid;
    float k = 1.0f / sqrtf((float)v->dim);
    for (uint64_t i = 0; i < (uint64_t)v->orig_dim * v->dim; i++) v->proj[i] = (splitmix(&s) & 1) ? k : -k;
}

static vset *vsNew(uint32_t dim, uint32_t orig_dim, int quant, uint32_t m, uint64_t uid) {
    vset *v = ValkeyModule_Calloc(1, sizeof(*v));
    v->dim = dim;
    v->orig_dim = orig_dim;
    v->quant = quant;
    v->m = m;
    v->uid = uid;
    v->idx = ValkeyModule_CreateDict(NULL);
    if (orig_dim != dim) vsBuildProjection(v);
    return v;
}

static void vsElemFree(vsElem *e) {
    ValkeyModule_Free(e->name);
    ValkeyModule_Free(e->vec);
    if (e->attr) ValkeyModule_Free(e->attr);
}

static void vsFree(void *p) {
    vset *v = p;
    if (!v) return;
    for (uint64_t i = 0; i < v->n; i++) vsElemFree(&v->e[i]);
    ValkeyModule_Free(v->e);
    if (v->proj) ValkeyModule_Free(v->proj);
    ValkeyModule_FreeDict(NULL, v->idx);
    ValkeyModule_Free(v);
}

static int64_t vsFind(vset *v, const char *name, size_t len) {
    int nokey;
    void *p = ValkeyModule_DictGetC(v->idx, (void *)name, len, &nokey);
    return nokey ? -1 : (int64_t)(uintptr_t)p - 1;
}

static size_t vecBytes(const vset *v) {
    return v->quant == Q_NOQUANT ? sizeof(float) * v->dim : v->quant == Q_Q8 ? v->dim : (v->dim + 7) / 8;
}

/* Project (if REDUCE) and normalise the input; out has v->dim floats. */
static void vsPrepare(vset *v, const float *in, float *out) {
    if (v->proj) {
        for (uint32_t j = 0; j < v->dim; j++) {
            double acc = 0;
            for (uint32_t i = 0; i < v->orig_dim; i++) acc += in[i] * v->proj[(size_t)i * v->dim + j];
            out[j] = (float)acc;
        }
    } else {
        memcpy(out, in, sizeof(float) * v->dim);
    }
}

static void vsEncode(vset *v, const float *x, vsElem *e) {
    double norm = 0;
    for (uint32_t i = 0; i < v->dim; i++) norm += (double)x[i] * x[i];
    norm = sqrt(norm);
    e->vec = ValkeyModule_Alloc(vecBytes(v));
    if (v->quant == Q_NOQUANT) {
        memcpy(e->vec, x, sizeof(float) * v->dim);
        e->scale = (float)norm;
    } else if (v->quant == Q_Q8) {
        float mx = 0;
        for (uint32_t i = 0; i < v->dim; i++) mx = fabsf(x[i]) > mx ? fabsf(x[i]) : mx;
        float sc = mx > 0 ? mx / 127.0f : 1.0f;
        int8_t *q = e->vec;
        for (uint32_t i = 0; i < v->dim; i++) q[i] = (int8_t)lrintf(x[i] / sc);
        e->scale = sc;
    } else {
        uint8_t *b = e->vec;
        memset(b, 0, vecBytes(v));
        for (uint32_t i = 0; i < v->dim; i++)
            if (x[i] > 0) b[i / 8] |= (uint8_t)(1 << (i % 8));
        e->scale = (float)norm;
    }
}

static void vsDecode(const vset *v, const vsElem *e, float *out) {
    if (v->quant == Q_NOQUANT) {
        memcpy(out, e->vec, sizeof(float) * v->dim);
    } else if (v->quant == Q_Q8) {
        const int8_t *q = e->vec;
        for (uint32_t i = 0; i < v->dim; i++) out[i] = q[i] * e->scale;
    } else {
        const uint8_t *b = e->vec;
        for (uint32_t i = 0; i < v->dim; i++) out[i] = (b[i / 8] >> (i % 8)) & 1 ? 1.0f : -1.0f;
    }
}

/* Similarity in [0, 1]: (cosine + 1) / 2. */
static double vsSim(const vset *v, const float *q, double qnorm, const vsElem *e, float *tmp) {
    vsDecode(v, e, tmp);
    double dot = 0, en = 0;
    for (uint32_t i = 0; i < v->dim; i++) {
        dot += (double)q[i] * tmp[i];
        en += (double)tmp[i] * tmp[i];
    }
    if (qnorm == 0 || en == 0) return 0.5;
    double c = dot / (qnorm * sqrt(en));
    if (c > 1) c = 1;
    if (c < -1) c = -1;
    return (c + 1) / 2;
}

static int vsParseVector(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc, int *pos, float **out, uint32_t *dim) {
    const char *t = ValkeyModule_StringPtrLen(argv[*pos], NULL);
    if (!strcasecmp(t, "FP32")) {
        if (*pos + 1 >= argc) return ValkeyModule_WrongArity(ctx), VALKEYMODULE_ERR;
        size_t len;
        const char *blob = ValkeyModule_StringPtrLen(argv[*pos + 1], &len);
        if (len == 0 || len % 4) {
            ValkeyModule_ReplyWithError(ctx, "ERR invalid FP32 vector blob");
            return VALKEYMODULE_ERR;
        }
        *dim = (uint32_t)(len / 4);
        *out = ValkeyModule_Alloc(len);
        memcpy(*out, blob, len);
        *pos += 2;
        return VALKEYMODULE_OK;
    }
    if (!strcasecmp(t, "VALUES")) {
        long long n;
        if (*pos + 1 >= argc || ValkeyModule_StringToLongLong(argv[*pos + 1], &n) != VALKEYMODULE_OK || n < 1 || n > 65536) {
            ValkeyModule_ReplyWithError(ctx, "ERR invalid vector dimension");
            return VALKEYMODULE_ERR;
        }
        if (*pos + 2 + n > argc) {
            ValkeyModule_ReplyWithError(ctx, "ERR not enough vector values");
            return VALKEYMODULE_ERR;
        }
        float *f = ValkeyModule_Alloc(sizeof(float) * n);
        for (long long i = 0; i < n; i++) {
            double d;
            if (ValkeyModule_StringToDouble(argv[*pos + 2 + i], &d) != VALKEYMODULE_OK || !isfinite(d)) {
                ValkeyModule_Free(f);
                ValkeyModule_ReplyWithError(ctx, "ERR invalid vector value");
                return VALKEYMODULE_ERR;
            }
            f[i] = (float)d;
        }
        *dim = (uint32_t)n;
        *out = f;
        *pos += 2 + (int)n;
        return VALKEYMODULE_OK;
    }
    ValkeyModule_ReplyWithError(ctx, "ERR expected FP32 or VALUES");
    return VALKEYMODULE_ERR;
}

static int vsOpen(ValkeyModuleCtx *ctx, ValkeyModuleString *name, int mode, ValkeyModuleKey **kp, vset **v) {
    ValkeyModuleKey *k = ValkeyModule_OpenKey(ctx, name, mode);
    int t = ValkeyModule_KeyType(k);
    *kp = k;
    *v = NULL;
    if (t == VALKEYMODULE_KEYTYPE_EMPTY) return VALKEYMODULE_OK;
    if (t != VALKEYMODULE_KEYTYPE_MODULE || ValkeyModule_ModuleTypeGetType(k) != VsType) {
        ValkeyModule_ReplyWithError(ctx, VALKEYMODULE_ERRORMSG_WRONGTYPE);
        return VALKEYMODULE_ERR;
    }
    *v = ValkeyModule_ModuleTypeGetValue(k);
    return VALKEYMODULE_OK;
}

static void vsSetAttr(vsElem *e, const char *a, size_t len) {
    if (e->attr) ValkeyModule_Free(e->attr);
    e->attr = NULL;
    e->alen = 0;
    if (len) {
        e->attr = ValkeyModule_Alloc(len + 1);
        memcpy(e->attr, a, len);
        e->attr[len] = '\0';
        e->alen = len;
    }
}

/* Insert or update; returns 1 when the element is new. */
static int vsUpsert(vset *v, const char *name, size_t nlen, const float *x, const char *attr, size_t alen, int set_attr) {
    int64_t pos = vsFind(v, name, nlen);
    float *tmp = ValkeyModule_Alloc(sizeof(float) * v->dim);
    vsPrepare(v, x, tmp);
    if (pos >= 0) {
        vsElem *e = &v->e[pos];
        ValkeyModule_Free(e->vec);
        vsEncode(v, tmp, e);
        if (set_attr) vsSetAttr(e, attr, alen);
        ValkeyModule_Free(tmp);
        return 0;
    }
    if (v->n == v->cap) {
        v->cap = v->cap ? v->cap * 2 : 16;
        v->e = ValkeyModule_Realloc(v->e, sizeof(vsElem) * v->cap);
    }
    vsElem *e = &v->e[v->n];
    memset(e, 0, sizeof(*e));
    e->name = ValkeyModule_Alloc(nlen ? nlen : 1);
    memcpy(e->name, name, nlen);
    e->nlen = nlen;
    vsEncode(v, tmp, e);
    if (set_attr) vsSetAttr(e, attr, alen);
    v->n++;
    ValkeyModule_DictSetC(v->idx, (void *)name, nlen, (void *)(uintptr_t)v->n);
    ValkeyModule_Free(tmp);
    return 1;
}

static int vsRemove(vset *v, const char *name, size_t nlen) {
    int64_t pos = vsFind(v, name, nlen);
    if (pos < 0) return 0;
    ValkeyModule_DictDelC(v->idx, (void *)name, nlen, NULL);
    vsElemFree(&v->e[pos]);
    if ((uint64_t)pos != v->n - 1) {
        v->e[pos] = v->e[v->n - 1];
        ValkeyModule_DictReplaceC(v->idx, v->e[pos].name, v->e[pos].nlen, (void *)(uintptr_t)(pos + 1));
    }
    v->n--;
    return 1;
}

/* ---- commands ---- */

/* VADD key [REDUCE dim] (FP32 blob | VALUES n v...) element [CAS] [NOQUANT|Q8|BIN] [EF n] [SETATTR json] [M n] */
static int VAdd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    int pos = 2;
    long long reduce = 0;
    if (!strcasecmp(ValkeyModule_StringPtrLen(argv[pos], NULL), "REDUCE")) {
        if (pos + 1 >= argc || ValkeyModule_StringToLongLong(argv[pos + 1], &reduce) != VALKEYMODULE_OK || reduce < 1)
            return ValkeyModule_ReplyWithError(ctx, "ERR invalid REDUCE dimension");
        pos += 2;
    }
    float *x = NULL;
    uint32_t dim;
    if (vsParseVector(ctx, argv, argc, &pos, &x, &dim) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (pos >= argc) {
        ValkeyModule_Free(x);
        return ValkeyModule_WrongArity(ctx);
    }
    ValkeyModuleString *elem = argv[pos++];
    int quant = Q_Q8, quant_given = 0, set_attr = 0;
    long long m = VS_DEFAULT_M, ef;
    const char *attr = NULL;
    size_t alen = 0;
    for (; pos < argc; pos++) {
        const char *o = ValkeyModule_StringPtrLen(argv[pos], NULL);
        if (!strcasecmp(o, "CAS")) continue;
        if (!strcasecmp(o, "NOQUANT")) quant = Q_NOQUANT, quant_given = 1;
        else if (!strcasecmp(o, "Q8")) quant = Q_Q8, quant_given = 1;
        else if (!strcasecmp(o, "BIN")) quant = Q_BIN, quant_given = 1;
        else if (!strcasecmp(o, "EF") && pos + 1 < argc && ValkeyModule_StringToLongLong(argv[pos + 1], &ef) == VALKEYMODULE_OK && ef > 0) pos++;
        else if (!strcasecmp(o, "M") && pos + 1 < argc && ValkeyModule_StringToLongLong(argv[pos + 1], &m) == VALKEYMODULE_OK && m >= 4 && m <= 4096) pos++;
        else if (!strcasecmp(o, "SETATTR") && pos + 1 < argc) {
            attr = ValkeyModule_StringPtrLen(argv[++pos], &alen);
            set_attr = 1; /* stored as given; invalid JSON never matches a FILTER */
        } else {
            ValkeyModule_Free(x);
            return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        }
    }
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_WRITE, &k, &v) != VALKEYMODULE_OK) {
        ValkeyModule_Free(x);
        return VALKEYMODULE_OK;
    }
    if (!v) {
        uint32_t sdim = reduce ? (uint32_t)reduce : dim;
        if (reduce && (uint32_t)reduce > dim) {
            ValkeyModule_Free(x);
            return ValkeyModule_ReplyWithError(ctx, "ERR REDUCE dimension must not exceed the vector dimension");
        }
        size_t kl;
        const char *kn = ValkeyModule_StringPtrLen(argv[1], &kl);
        uint64_t uid = 1469598103934665603ULL; /* FNV-1a of name + dims */
        for (size_t i = 0; i < kl; i++) uid = (uid ^ (unsigned char)kn[i]) * 1099511628211ULL;
        uid ^= ((uint64_t)dim << 32) | sdim;
        v = vsNew(sdim, dim, quant, (uint32_t)m, uid);
        ValkeyModule_ModuleTypeSetValue(k, VsType, v);
    } else {
        if (dim != v->orig_dim) {
            ValkeyModule_Free(x);
            return ValkeyModule_ReplyWithErrorFormat(ctx, "ERR Vector dimension mismatch - got %u but set has %u", dim, v->orig_dim);
        }
        if (reduce && (uint32_t)reduce != v->dim) {
            ValkeyModule_Free(x);
            return ValkeyModule_ReplyWithError(ctx, "ERR REDUCE dimension does not match the set");
        }
        if (quant_given && quant != v->quant) {
            ValkeyModule_Free(x);
            return ValkeyModule_ReplyWithError(ctx, "ERR asked quantization mismatch with existing vector set");
        }
    }
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(elem, &nlen);
    int added = vsUpsert(v, name, nlen, x, attr, alen, set_attr);
    ValkeyModule_Free(x);
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "vadd", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithLongLong(ctx, added);
}

typedef struct {
    uint64_t i;
    double s;
} hit;

static int cmpHit(const void *a, const void *b) {
    const hit *x = a, *y = b;
    if (x->s != y->s) return x->s > y->s ? -1 : 1;
    return x->i < y->i ? -1 : x->i > y->i;
}

/* VSIM key (ELE e | FP32 blob | VALUES n v...) [WITHSCORES] [WITHATTRIBS] [COUNT n] [EPSILON d] [EF n] [FILTER expr] [FILTER-EF n] [TRUTH] [NOTHREAD] */
static int VSim(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    int pos = 2;
    float *q = NULL;
    uint32_t qdim = 0;
    int by_ele = 0;
    if (!strcasecmp(ValkeyModule_StringPtrLen(argv[pos], NULL), "ELE")) {
        if (pos + 1 >= argc) return ValkeyModule_WrongArity(ctx);
        by_ele = 1;
        pos += 2;
    } else if (vsParseVector(ctx, argv, argc, &pos, &q, &qdim) != VALKEYMODULE_OK) {
        return VALKEYMODULE_OK;
    }
    int withscores = 0, withattribs = 0;
    long long count = VS_DEFAULT_COUNT, tmpll;
    double epsilon = -1;
    vfExpr *filter = NULL;
    int ret = VALKEYMODULE_OK;
    for (; pos < argc; pos++) {
        const char *o = ValkeyModule_StringPtrLen(argv[pos], NULL);
        if (!strcasecmp(o, "WITHSCORES")) withscores = 1;
        else if (!strcasecmp(o, "WITHATTRIBS")) withattribs = 1;
        else if (!strcasecmp(o, "TRUTH") || !strcasecmp(o, "NOTHREAD")) continue;
        else if (!strcasecmp(o, "COUNT") && pos + 1 < argc && ValkeyModule_StringToLongLong(argv[pos + 1], &count) == VALKEYMODULE_OK && count > 0) pos++;
        else if (!strcasecmp(o, "EPSILON") && pos + 1 < argc && ValkeyModule_StringToDouble(argv[pos + 1], &epsilon) == VALKEYMODULE_OK && epsilon >= 0 && epsilon <= 1) pos++;
        else if ((!strcasecmp(o, "EF") || !strcasecmp(o, "FILTER-EF")) && pos + 1 < argc && ValkeyModule_StringToLongLong(argv[pos + 1], &tmpll) == VALKEYMODULE_OK && tmpll > 0) pos++;
        else if (!strcasecmp(o, "FILTER") && pos + 1 < argc) {
            size_t flen;
            const char *f = ValkeyModule_StringPtrLen(argv[++pos], &flen);
            char err[128];
            if (filter) vfFree(filter);
            filter = vfCompile(f, flen, err, sizeof(err));
            if (!filter) {
                ValkeyModule_ReplyWithErrorFormat(ctx, "ERR syntax error in FILTER expression: %s", err);
                goto done;
            }
        } else {
            ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
            goto done;
        }
    }
    if (!v) {
        ValkeyModule_ReplyWithEmptyArray(ctx);
        goto done;
    }
    float *qv = ValkeyModule_Alloc(sizeof(float) * v->dim);
    if (by_ele) {
        size_t nlen;
        const char *name = ValkeyModule_StringPtrLen(argv[3], &nlen);
        int64_t p = vsFind(v, name, nlen);
        if (p < 0) {
            ValkeyModule_Free(qv);
            ValkeyModule_ReplyWithError(ctx, "ERR element not found in set");
            goto done;
        }
        vsDecode(v, &v->e[p], qv);
    } else {
        if (qdim != v->orig_dim) {
            ValkeyModule_Free(qv);
            ValkeyModule_ReplyWithErrorFormat(ctx, "ERR Vector dimension mismatch - got %u but set has %u", qdim, v->orig_dim);
            goto done;
        }
        vsPrepare(v, q, qv);
    }
    double qn = 0;
    for (uint32_t i = 0; i < v->dim; i++) qn += (double)qv[i] * qv[i];
    qn = sqrt(qn);
    hit *hits = ValkeyModule_Alloc(sizeof(hit) * (v->n ? v->n : 1));
    uint64_t nh = 0;
    float *tmp = ValkeyModule_Alloc(sizeof(float) * v->dim);
    for (uint64_t i = 0; i < v->n; i++) {
        if (filter && !vfMatch(filter, v->e[i].attr, v->e[i].alen)) continue;
        double s = vsSim(v, qv, qn, &v->e[i], tmp);
        if (epsilon >= 0 && 1 - s > epsilon) continue;
        hits[nh].i = i;
        hits[nh].s = s;
        nh++;
    }
    qsort(hits, nh, sizeof(hit), cmpHit);
    if ((uint64_t)count < nh) nh = (uint64_t)count;
    int per = 1 + withscores + withattribs;
    if (per > 1 && ValkeyModule_GetContextFlags(ctx) & VALKEYMODULE_CTX_FLAGS_RESP3)
        ValkeyModule_ReplyWithMap(ctx, (long)nh);
    else
        ValkeyModule_ReplyWithArray(ctx, (long)(nh * per));
    for (uint64_t i = 0; i < nh; i++) {
        vsElem *e = &v->e[hits[i].i];
        ValkeyModule_ReplyWithStringBuffer(ctx, e->name, e->nlen);
        if (withscores && withattribs && (ValkeyModule_GetContextFlags(ctx) & VALKEYMODULE_CTX_FLAGS_RESP3))
            ValkeyModule_ReplyWithArray(ctx, 2);
        if (withscores) ValkeyModule_ReplyWithDouble(ctx, hits[i].s);
        if (withattribs) {
            if (e->attr)
                ValkeyModule_ReplyWithStringBuffer(ctx, e->attr, e->alen);
            else
                ValkeyModule_ReplyWithNull(ctx);
        }
    }
    ValkeyModule_Free(tmp);
    ValkeyModule_Free(hits);
    ValkeyModule_Free(qv);
done:
    if (filter) vfFree(filter);
    if (q) ValkeyModule_Free(q);
    return ret;
}

static int VRem(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_WRITE, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(argv[2], &nlen);
    int ok = vsRemove(v, name, nlen);
    if (ok) {
        if (v->n == 0) ValkeyModule_DeleteKey(k);
        ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "vrem", argv[1]);
        ValkeyModule_ReplicateVerbatim(ctx);
    }
    return ValkeyModule_ReplyWithLongLong(ctx, ok);
}

static int VCard(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    return ValkeyModule_ReplyWithLongLong(ctx, v ? (long long)v->n : 0);
}

static int VDim(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithError(ctx, "ERR key does not exist");
    return ValkeyModule_ReplyWithLongLong(ctx, v->dim);
}

/* VEMB key element [RAW] */
static int VEmb(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3 && argc != 4) return ValkeyModule_WrongArity(ctx);
    int raw = argc == 4;
    if (raw && strcasecmp(ValkeyModule_StringPtrLen(argv[3], NULL), "RAW")) return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(argv[2], &nlen);
    int64_t p = v ? vsFind(v, name, nlen) : -1;
    if (p < 0) return ValkeyModule_ReplyWithNull(ctx);
    vsElem *e = &v->e[p];
    if (raw) {
        ValkeyModule_ReplyWithArray(ctx, v->quant == Q_Q8 ? 4 : 3);
        ValkeyModule_ReplyWithSimpleString(ctx, qname[v->quant]);
        ValkeyModule_ReplyWithStringBuffer(ctx, e->vec, vecBytes(v));
        double norm = 0;
        float *tmp = ValkeyModule_Alloc(sizeof(float) * v->dim);
        vsDecode(v, e, tmp);
        for (uint32_t i = 0; i < v->dim; i++) norm += (double)tmp[i] * tmp[i];
        ValkeyModule_Free(tmp);
        ValkeyModule_ReplyWithDouble(ctx, sqrt(norm));
        if (v->quant == Q_Q8) ValkeyModule_ReplyWithDouble(ctx, e->scale);
        return VALKEYMODULE_OK;
    }
    float *tmp = ValkeyModule_Alloc(sizeof(float) * v->dim);
    vsDecode(v, e, tmp);
    ValkeyModule_ReplyWithArray(ctx, v->dim);
    for (uint32_t i = 0; i < v->dim; i++) ValkeyModule_ReplyWithDouble(ctx, tmp[i]);
    ValkeyModule_Free(tmp);
    return VALKEYMODULE_OK;
}

/* VLINKS key element [WITHSCORES]: the M nearest neighbours (no graph is kept). */
static int VLinks(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3 && argc != 4) return ValkeyModule_WrongArity(ctx);
    int withscores = argc == 4;
    if (withscores && strcasecmp(ValkeyModule_StringPtrLen(argv[3], NULL), "WITHSCORES")) return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(argv[2], &nlen);
    int64_t p = v ? vsFind(v, name, nlen) : -1;
    if (p < 0) return ValkeyModule_ReplyWithNull(ctx);
    float *qv = ValkeyModule_Alloc(sizeof(float) * v->dim), *tmp = ValkeyModule_Alloc(sizeof(float) * v->dim);
    vsDecode(v, &v->e[p], qv);
    double qn = 0;
    for (uint32_t i = 0; i < v->dim; i++) qn += (double)qv[i] * qv[i];
    qn = sqrt(qn);
    hit *hits = ValkeyModule_Alloc(sizeof(hit) * (v->n ? v->n : 1));
    uint64_t nh = 0;
    for (uint64_t i = 0; i < v->n; i++) {
        if ((int64_t)i == p) continue;
        hits[nh].i = i;
        hits[nh].s = vsSim(v, qv, qn, &v->e[i], tmp);
        nh++;
    }
    qsort(hits, nh, sizeof(hit), cmpHit);
    if (nh > v->m) nh = v->m;
    /* One level (layer 0). */
    ValkeyModule_ReplyWithArray(ctx, 1);
    ValkeyModule_ReplyWithArray(ctx, (long)(withscores ? nh * 2 : nh));
    for (uint64_t i = 0; i < nh; i++) {
        ValkeyModule_ReplyWithStringBuffer(ctx, v->e[hits[i].i].name, v->e[hits[i].i].nlen);
        if (withscores) ValkeyModule_ReplyWithDouble(ctx, hits[i].s);
    }
    ValkeyModule_Free(hits);
    ValkeyModule_Free(tmp);
    ValkeyModule_Free(qv);
    return VALKEYMODULE_OK;
}

static int VGetAttr(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(argv[2], &nlen);
    int64_t p = v ? vsFind(v, name, nlen) : -1;
    if (p < 0 || !v->e[p].attr) return ValkeyModule_ReplyWithNull(ctx);
    return ValkeyModule_ReplyWithStringBuffer(ctx, v->e[p].attr, v->e[p].alen);
}

/* VSETATTR key element json ("" removes) */
static int VSetAttr(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4) return ValkeyModule_WrongArity(ctx);
    size_t alen;
    const char *a = ValkeyModule_StringPtrLen(argv[3], &alen);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_WRITE, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(argv[2], &nlen);
    int64_t p = v ? vsFind(v, name, nlen) : -1;
    if (p < 0) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    vsSetAttr(&v->e[p], a, alen);
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "vsetattr", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithLongLong(ctx, 1);
}

static int VIsMember(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    size_t nlen;
    const char *name = ValkeyModule_StringPtrLen(argv[2], &nlen);
    return ValkeyModule_ReplyWithLongLong(ctx, v && vsFind(v, name, nlen) >= 0);
}

/* VRANDMEMBER key [count]: deterministic per call (seeded by the clock). */
static int VRandMember(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2 && argc != 3) return ValkeyModule_WrongArity(ctx);
    long long count = 0;
    if (argc == 3 && ValkeyModule_StringToLongLong(argv[2], &count) != VALKEYMODULE_OK)
        return ValkeyModule_ReplyWithError(ctx, "ERR value is not an integer or out of range");
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    uint64_t seed = (uint64_t)ValkeyModule_Microseconds();
    if (argc == 2) {
        if (!v) return ValkeyModule_ReplyWithNull(ctx);
        vsElem *e = &v->e[splitmix(&seed) % v->n];
        return ValkeyModule_ReplyWithStringBuffer(ctx, e->name, e->nlen);
    }
    if (!v || count == 0) return ValkeyModule_ReplyWithEmptyArray(ctx);
    if (count > 0) {
        uint64_t n = (uint64_t)count < v->n ? (uint64_t)count : v->n;
        uint64_t *perm = ValkeyModule_Alloc(sizeof(uint64_t) * v->n);
        for (uint64_t i = 0; i < v->n; i++) perm[i] = i;
        for (uint64_t i = 0; i < n; i++) {
            uint64_t j = i + splitmix(&seed) % (v->n - i), t = perm[i];
            perm[i] = perm[j];
            perm[j] = t;
        }
        ValkeyModule_ReplyWithArray(ctx, (long)n);
        for (uint64_t i = 0; i < n; i++) ValkeyModule_ReplyWithStringBuffer(ctx, v->e[perm[i]].name, v->e[perm[i]].nlen);
        ValkeyModule_Free(perm);
    } else {
        ValkeyModule_ReplyWithArray(ctx, -count);
        for (long long i = 0; i < -count; i++) {
            vsElem *e = &v->e[splitmix(&seed) % v->n];
            ValkeyModule_ReplyWithStringBuffer(ctx, e->name, e->nlen);
        }
    }
    return VALKEYMODULE_OK;
}

static int VInfo(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) return ValkeyModule_ReplyWithNullArray(ctx);
    ValkeyModule_ReplyWithMap(ctx, 6);
    ValkeyModule_ReplyWithSimpleString(ctx, "quant-type");
    ValkeyModule_ReplyWithSimpleString(ctx, qname[v->quant]);
    ValkeyModule_ReplyWithSimpleString(ctx, "vector-dim");
    ValkeyModule_ReplyWithLongLong(ctx, v->dim);
    ValkeyModule_ReplyWithSimpleString(ctx, "size");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)v->n);
    ValkeyModule_ReplyWithSimpleString(ctx, "max-level");
    ValkeyModule_ReplyWithLongLong(ctx, 0);
    ValkeyModule_ReplyWithSimpleString(ctx, "vset-uid");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)(v->uid & 0x7fffffffffffffffULL));
    ValkeyModule_ReplyWithSimpleString(ctx, "hnsw-max-node-uid");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)v->n);
    return VALKEYMODULE_OK;
}

/* VRANGE key start end [count]: elements in memcmp order; bounds are
 * "[x" (inclusive), "(x" (exclusive), "-" or "+". */
typedef struct {
    const char *s;
    size_t l;
    int incl, inf; /* inf: -1 = "-", 1 = "+" */
} vbound;

static int parseVBound(ValkeyModuleString *a, vbound *b) {
    size_t l;
    const char *s = ValkeyModule_StringPtrLen(a, &l);
    memset(b, 0, sizeof(*b));
    if (l == 1 && s[0] == '-') return b->inf = -1, 1;
    if (l == 1 && s[0] == '+') return b->inf = 1, 1;
    if (l >= 1 && (s[0] == '[' || s[0] == '(')) {
        b->incl = s[0] == '[';
        b->s = s + 1;
        b->l = l - 1;
        return 1;
    }
    return 0;
}

static int nameCmp(const char *a, size_t al, const char *b, size_t bl) {
    size_t l = al < bl ? al : bl;
    int c = memcmp(a, b, l);
    return c ? c : (al < bl ? -1 : al > bl);
}

static int aboveLo(const vbound *lo, const vsElem *e) {
    if (lo->inf == -1) return 1;
    if (lo->inf == 1) return 0;
    int c = nameCmp(e->name, e->nlen, lo->s, lo->l);
    return lo->incl ? c >= 0 : c > 0;
}

static int belowHi(const vbound *hi, const vsElem *e) {
    if (hi->inf == 1) return 1;
    if (hi->inf == -1) return 0;
    int c = nameCmp(e->name, e->nlen, hi->s, hi->l);
    return hi->incl ? c <= 0 : c < 0;
}

static vset *sortCtx;
static int cmpByName(const void *a, const void *b) {
    const vsElem *x = &sortCtx->e[*(const uint64_t *)a], *y = &sortCtx->e[*(const uint64_t *)b];
    return nameCmp(x->name, x->nlen, y->name, y->nlen);
}

static int VRange(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4 && argc != 5) return ValkeyModule_WrongArity(ctx);
    vbound lo, hi;
    if (!parseVBound(argv[2], &lo) || !parseVBound(argv[3], &hi))
        return ValkeyModule_ReplyWithError(ctx, "ERR range bounds must start with '[' or '(', or be '-' / '+'");
    long long count = -1;
    if (argc == 5 && ValkeyModule_StringToLongLong(argv[4], &count) != VALKEYMODULE_OK)
        return ValkeyModule_ReplyWithError(ctx, "ERR value is not an integer or out of range");
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_READ, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v || count == 0) return ValkeyModule_ReplyWithEmptyArray(ctx);
    uint64_t *order = ValkeyModule_Alloc(sizeof(uint64_t) * v->n);
    for (uint64_t i = 0; i < v->n; i++) order[i] = i;
    sortCtx = v;
    qsort(order, v->n, sizeof(uint64_t), cmpByName);
    ValkeyModule_ReplyWithArray(ctx, VALKEYMODULE_POSTPONED_LEN);
    long long n = 0;
    for (uint64_t i = 0; i < v->n && (count < 0 || n < count); i++) {
        vsElem *e = &v->e[order[i]];
        if (!aboveLo(&lo, e)) continue;
        if (!belowHi(&hi, e)) break;
        ValkeyModule_ReplyWithStringBuffer(ctx, e->name, e->nlen);
        n++;
    }
    ValkeyModule_ReplySetArrayLength(ctx, n);
    ValkeyModule_Free(order);
    return VALKEYMODULE_OK;
}

/* ---- type methods ---- */

static void *VsRdbLoad(ValkeyModuleIO *io, int encver) {
    if (encver != VS_ENC_VER) return NULL;
    uint32_t dim = (uint32_t)ValkeyModule_LoadUnsigned(io), od = (uint32_t)ValkeyModule_LoadUnsigned(io);
    int quant = (int)ValkeyModule_LoadUnsigned(io);
    uint32_t m = (uint32_t)ValkeyModule_LoadUnsigned(io);
    uint64_t uid = ValkeyModule_LoadUnsigned(io);
    vset *v = vsNew(dim, od, quant, m, uid);
    uint64_t n = ValkeyModule_LoadUnsigned(io);
    for (uint64_t i = 0; i < n; i++) {
        size_t nl, vl, al;
        char *name = ValkeyModule_LoadStringBuffer(io, &nl);
        char *vec = ValkeyModule_LoadStringBuffer(io, &vl);
        float scale = ValkeyModule_LoadFloat(io);
        char *attr = ValkeyModule_LoadStringBuffer(io, &al);
        if (v->n == v->cap) {
            v->cap = v->cap ? v->cap * 2 : 16;
            v->e = ValkeyModule_Realloc(v->e, sizeof(vsElem) * v->cap);
        }
        vsElem *e = &v->e[v->n];
        memset(e, 0, sizeof(*e));
        e->name = name;
        e->nlen = nl;
        e->vec = vec;
        e->scale = scale;
        if (al) vsSetAttr(e, attr, al);
        ValkeyModule_Free(attr);
        v->n++;
        ValkeyModule_DictSetC(v->idx, name, nl, (void *)(uintptr_t)v->n);
        (void)vl;
    }
    return v;
}

static void VsRdbSave(ValkeyModuleIO *io, void *value) {
    vset *v = value;
    ValkeyModule_SaveUnsigned(io, v->dim);
    ValkeyModule_SaveUnsigned(io, v->orig_dim);
    ValkeyModule_SaveUnsigned(io, (uint64_t)v->quant);
    ValkeyModule_SaveUnsigned(io, v->m);
    ValkeyModule_SaveUnsigned(io, v->uid);
    ValkeyModule_SaveUnsigned(io, v->n);
    for (uint64_t i = 0; i < v->n; i++) {
        vsElem *e = &v->e[i];
        ValkeyModule_SaveStringBuffer(io, e->name, e->nlen);
        ValkeyModule_SaveStringBuffer(io, e->vec, vecBytes(v));
        ValkeyModule_SaveFloat(io, e->scale);
        ValkeyModule_SaveStringBuffer(io, e->attr ? e->attr : "", e->alen);
    }
}

/* AOF rewrite: VSET._LOAD per element carries the stored (already reduced and
 * quantised) vector so a reload is exact. */
static void VsAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *key, void *value) {
    vset *v = value;
    for (uint64_t i = 0; i < v->n; i++) {
        vsElem *e = &v->e[i];
        char hdr[160];
        snprintf(hdr, sizeof(hdr), "%u:%u:%d:%u:%llu:%.9g", v->dim, v->orig_dim, v->quant, v->m, (unsigned long long)v->uid, (double)e->scale);
        ValkeyModule_EmitAOF(aof, "VSET._LOAD", "scbbb", key, hdr, e->name, e->nlen, (const char *)e->vec, vecBytes(v),
                             e->attr ? e->attr : "", e->alen);
    }
}

static int VLoad(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 6) return ValkeyModule_WrongArity(ctx);
    unsigned dim, od, m;
    int quant;
    unsigned long long uid;
    double scale;
    const char *hdr = ValkeyModule_StringPtrLen(argv[2], NULL);
    if (sscanf(hdr, "%u:%u:%d:%u:%llu:%lg", &dim, &od, &quant, &m, &uid, &scale) != 6 || quant < 0 || quant > 2 || dim == 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid payload");
    ValkeyModuleKey *k;
    vset *v;
    if (vsOpen(ctx, argv[1], VALKEYMODULE_WRITE, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!v) {
        v = vsNew(dim, od, quant, m, uid);
        ValkeyModule_ModuleTypeSetValue(k, VsType, v);
    }
    size_t nl, vl, al;
    const char *name = ValkeyModule_StringPtrLen(argv[3], &nl);
    const char *vec = ValkeyModule_StringPtrLen(argv[4], &vl);
    const char *attr = ValkeyModule_StringPtrLen(argv[5], &al);
    if (vl != vecBytes(v) || vsFind(v, name, nl) >= 0) return ValkeyModule_ReplyWithError(ctx, "ERR invalid payload");
    if (v->n == v->cap) {
        v->cap = v->cap ? v->cap * 2 : 16;
        v->e = ValkeyModule_Realloc(v->e, sizeof(vsElem) * v->cap);
    }
    vsElem *e = &v->e[v->n];
    memset(e, 0, sizeof(*e));
    e->name = ValkeyModule_Alloc(nl ? nl : 1);
    memcpy(e->name, name, nl);
    e->nlen = nl;
    e->vec = ValkeyModule_Alloc(vl);
    memcpy(e->vec, vec, vl);
    e->scale = (float)scale;
    if (al) vsSetAttr(e, attr, al);
    v->n++;
    ValkeyModule_DictSetC(v->idx, e->name, nl, (void *)(uintptr_t)v->n);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static size_t VsMemUsage(const void *value) {
    const vset *v = value;
    size_t n = sizeof(*v) + v->cap * sizeof(vsElem) + (v->proj ? sizeof(float) * v->orig_dim * v->dim : 0);
    for (uint64_t i = 0; i < v->n; i++) n += v->e[i].nlen + vecBytes(v) + v->e[i].alen + 32;
    return n;
}

static void VsDigest(ValkeyModuleDigest *md, void *value) {
    vset *v = value;
    for (uint64_t i = 0; i < v->n; i++) {
        vsElem *e = &v->e[i];
        ValkeyModule_DigestAddStringBuffer(md, e->name, e->nlen);
        ValkeyModule_DigestAddStringBuffer(md, e->vec, vecBytes(v));
        ValkeyModule_DigestAddStringBuffer(md, e->attr ? e->attr : "", e->alen);
        ValkeyModule_DigestEndSequence(md);
    }
}

static void *VsCopy(ValkeyModuleString *f, ValkeyModuleString *t, const void *value) {
    (void)f;
    (void)t;
    const vset *s = value;
    vset *v = vsNew(s->dim, s->orig_dim, s->quant, s->m, s->uid);
    for (uint64_t i = 0; i < s->n; i++) {
        if (v->n == v->cap) {
            v->cap = v->cap ? v->cap * 2 : 16;
            v->e = ValkeyModule_Realloc(v->e, sizeof(vsElem) * v->cap);
        }
        vsElem *e = &v->e[v->n];
        const vsElem *o = &s->e[i];
        memset(e, 0, sizeof(*e));
        e->name = ValkeyModule_Alloc(o->nlen ? o->nlen : 1);
        memcpy(e->name, o->name, o->nlen);
        e->nlen = o->nlen;
        e->vec = ValkeyModule_Alloc(vecBytes(s));
        memcpy(e->vec, o->vec, vecBytes(s));
        e->scale = o->scale;
        if (o->attr) vsSetAttr(e, o->attr, o->alen);
        v->n++;
        ValkeyModule_DictSetC(v->idx, e->name, e->nlen, (void *)(uintptr_t)v->n);
    }
    return v;
}

static int reg(ValkeyModuleCtx *ctx, const char *name, ValkeyModuleCmdFunc fn, const char *flags, const char *acl) {
    if (ValkeyModule_CreateCommand(ctx, name, fn, flags, 1, 1, 1) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    ValkeyModuleCommand *cmd = ValkeyModule_GetCommand(ctx, name);
    if (cmd && ValkeyModule_SetCommandACLCategories) ValkeyModule_SetCommandACLCategories(cmd, acl);
    return VALKEYMODULE_OK;
}

int ValkeyModule_OnLoad(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    VALKEYMODULE_NOT_USED(argv);
    VALKEYMODULE_NOT_USED(argc);
    if (ValkeyModule_Init(ctx, "vectorset", 1, VALKEYMODULE_APIVER_1) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                  .rdb_load = VsRdbLoad,
                                  .rdb_save = VsRdbSave,
                                  .aof_rewrite = VsAofRewrite,
                                  .mem_usage = VsMemUsage,
                                  .free = vsFree,
                                  .digest = VsDigest,
                                  .copy = VsCopy};
    VsType = ValkeyModule_CreateDataType(ctx, "cmo-vsets", VS_ENC_VER, &tm);
    if (!VsType) return VALKEYMODULE_ERR;
    struct {
        const char *n;
        ValkeyModuleCmdFunc f;
        const char *flags, *acl;
    } c[] = {
        {"vadd", VAdd, "write deny-oom", "write slow"},
        {"vsim", VSim, "readonly", "read slow"},
        {"vrem", VRem, "write", "write slow"},
        {"vcard", VCard, "readonly fast", "read fast"},
        {"vdim", VDim, "readonly fast", "read fast"},
        {"vemb", VEmb, "readonly fast", "read fast"},
        {"vlinks", VLinks, "readonly", "read slow"},
        {"vgetattr", VGetAttr, "readonly fast", "read fast"},
        {"vsetattr", VSetAttr, "write deny-oom fast", "write fast"},
        {"vismember", VIsMember, "readonly fast", "read fast"},
        {"vrandmember", VRandMember, "readonly", "read slow"},
        {"vinfo", VInfo, "readonly fast", "read fast"},
        {"vrange", VRange, "readonly", "read slow"},
        {"vset._load", VLoad, "write deny-oom", "write slow"},
    };
    for (size_t i = 0; i < sizeof(c) / sizeof(c[0]); i++)
        if (reg(ctx, c[i].n, c[i].f, c[i].flags, c[i].acl) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
