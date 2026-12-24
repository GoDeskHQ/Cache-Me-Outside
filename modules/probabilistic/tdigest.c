/* t-digest (merging variant): sorted centroids plus an unmerged buffer that
 * is folded in when full. Queries run on a merged copy so they never change
 * the stored value (replicas stay identical). */
#include "prob.h"

#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>

#define TD_ENC_VER 0
#define TD_DEFAULT_COMPRESSION 100
#define TD_MAX_COMPRESSION 100000

static ValkeyModuleType *TdType;

typedef struct {
    double mean, weight;
} centroid;

typedef struct {
    long long compression;
    long long cap;          /* 6 * compression + 10 */
    centroid *merged;       /* sorted, nm entries */
    centroid *unmerged;     /* nu entries */
    long long nm, nu;
    double merged_w, unmerged_w;
    double min, max;
    long long compressions;
} tdigest;

static tdigest *tdNew(long long compression) {
    tdigest *t = ValkeyModule_Calloc(1, sizeof(*t));
    t->compression = compression;
    t->cap = 6 * compression + 10;
    t->merged = ValkeyModule_Calloc(t->cap, sizeof(centroid));
    t->unmerged = ValkeyModule_Calloc(t->cap, sizeof(centroid));
    t->min = INFINITY;
    t->max = -INFINITY;
    return t;
}

static void tdFree(void *p) {
    tdigest *t = p;
    if (!t) return;
    ValkeyModule_Free(t->merged);
    ValkeyModule_Free(t->unmerged);
    ValkeyModule_Free(t);
}

static void tdReset(tdigest *t) {
    t->nm = t->nu = 0;
    t->merged_w = t->unmerged_w = 0;
    t->min = INFINITY;
    t->max = -INFINITY;
    t->compressions = 0;
}

static int cmpCentroid(const void *a, const void *b) {
    double x = ((const centroid *)a)->mean, y = ((const centroid *)b)->mean;
    return x < y ? -1 : x > y;
}

/* Largest q reachable from q0 with one unit of the k1 scale. */
static double qLimit(double q0, double compression) {
    double a = asin(2 * q0 - 1) + 2 * M_PI / compression;
    if (a >= M_PI / 2) return 1.0;
    return (sin(a) + 1) / 2;
}

/* Merge `in` (n entries, any order) into `out` (capacity cap); returns count. */
static long long tdCompress(centroid *in, long long n, double total, double compression, centroid *out) {
    if (n == 0) return 0;
    qsort(in, n, sizeof(centroid), cmpCentroid);
    long long m = 0;
    centroid cur = in[0];
    double so_far = 0, limit = qLimit(0, compression);
    for (long long i = 1; i < n; i++) {
        if ((so_far + cur.weight + in[i].weight) / total <= limit) {
            double w = cur.weight + in[i].weight;
            cur.mean += (in[i].mean - cur.mean) * in[i].weight / w;
            cur.weight = w;
        } else {
            out[m++] = cur;
            so_far += cur.weight;
            limit = qLimit(so_far / total, compression);
            cur = in[i];
        }
    }
    out[m++] = cur;
    return m;
}

static void tdMergeBuffer(tdigest *t) {
    if (t->nu == 0) return;
    long long n = t->nm + t->nu;
    centroid *all = ValkeyModule_Alloc(sizeof(centroid) * n);
    memcpy(all, t->merged, sizeof(centroid) * t->nm);
    memcpy(all + t->nm, t->unmerged, sizeof(centroid) * t->nu);
    double total = t->merged_w + t->unmerged_w;
    t->nm = tdCompress(all, n, total, (double)t->compression, t->merged);
    t->merged_w = total;
    t->nu = 0;
    t->unmerged_w = 0;
    t->compressions++;
    ValkeyModule_Free(all);
}

static void tdAddWeighted(tdigest *t, double v, double w) {
    if (t->nu == t->cap) tdMergeBuffer(t);
    t->unmerged[t->nu].mean = v;
    t->unmerged[t->nu].weight = w;
    t->nu++;
    t->unmerged_w += w;
    if (v < t->min) t->min = v;
    if (v > t->max) t->max = v;
}

/* A read-only merged view. */
typedef struct {
    centroid *c;
    long long n;
    double total, min, max;
} tdView;

static void tdViewInit(tdigest *t, tdView *v) {
    long long n = t->nm + t->nu;
    v->c = ValkeyModule_Alloc(sizeof(centroid) * (n ? n : 1));
    v->total = t->merged_w + t->unmerged_w;
    v->min = t->min;
    v->max = t->max;
    if (t->nu == 0) {
        memcpy(v->c, t->merged, sizeof(centroid) * t->nm);
        v->n = t->nm;
        return;
    }
    centroid *all = ValkeyModule_Alloc(sizeof(centroid) * n);
    memcpy(all, t->merged, sizeof(centroid) * t->nm);
    memcpy(all + t->nm, t->unmerged, sizeof(centroid) * t->nu);
    v->n = tdCompress(all, n, v->total, (double)t->compression, v->c);
    ValkeyModule_Free(all);
}

static void tdViewFree(tdView *v) {
    ValkeyModule_Free(v->c);
}

/* Value bounds of centroid i (its mass is spread uniformly between them). */
static void tdSpan(tdView *v, long long i, double *lo, double *hi) {
    *lo = i == 0 ? v->min : (v->c[i - 1].mean + v->c[i].mean) / 2;
    *hi = i == v->n - 1 ? v->max : (v->c[i].mean + v->c[i + 1].mean) / 2;
}

/* Value at 0-based position idx in [0, total). */
static double tdValueAt(tdView *v, double idx) {
    double cum = 0;
    for (long long i = 0; i < v->n; i++) {
        double w = v->c[i].weight;
        if (idx < cum + w) {
            if (w <= 1) return v->c[i].mean;
            double lo, hi;
            tdSpan(v, i, &lo, &hi);
            return lo + (idx - cum) / w * (hi - lo);
        }
        cum += w;
    }
    return v->max;
}

/* Weight below x plus half the weight equal to x. */
static double tdRankWeight(tdView *v, double x) {
    double r = 0;
    for (long long i = 0; i < v->n; i++) {
        double w = v->c[i].weight, m = v->c[i].mean;
        if (w <= 1) {
            r += m < x ? w : m == x ? w / 2 : 0;
            continue;
        }
        double lo, hi;
        tdSpan(v, i, &lo, &hi);
        if (hi <= lo) r += m < x ? w : m == x ? w / 2 : 0;
        else if (x >= hi) r += w;
        else if (x > lo) r += w * (x - lo) / (hi - lo);
    }
    return r;
}

static double tdQuantile(tdView *v, double q) {
    if (v->total == 0) return NAN;
    if (q == 0) return v->min;
    if (q == 1) return v->max;
    return tdValueAt(v, q * v->total);
}

/* ---- commands ---- */

static tdigest *tdOpenOrReply(ValkeyModuleCtx *ctx, ValkeyModuleString *name, int mode) {
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, name, mode, TdType, &k, &v) != VALKEYMODULE_OK) return NULL;
    if (!v) ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: key does not exist");
    return v;
}

static int tdParseCompression(ValkeyModuleCtx *ctx, ValkeyModuleString *s, long long *out) {
    if (ValkeyModule_StringToLongLong(s, out) != VALKEYMODULE_OK || *out < 1 || *out > TD_MAX_COMPRESSION) {
        ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: compression parameter needs to be a positive integer");
        return VALKEYMODULE_ERR;
    }
    return VALKEYMODULE_OK;
}

/* TDIGEST.CREATE key [COMPRESSION n] */
static int TdCreate(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2 && argc != 4) return ValkeyModule_WrongArity(ctx);
    long long c = TD_DEFAULT_COMPRESSION;
    if (argc == 4) {
        if (strcasecmp(ValkeyModule_StringPtrLen(argv[2], NULL), "COMPRESSION")) return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        if (tdParseCompression(ctx, argv[3], &c) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    }
    ValkeyModuleKey *k;
    void *v;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, TdType, &k, &v) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (v) return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: key already exists");
    ValkeyModule_ModuleTypeSetValue(k, TdType, tdNew(c));
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int tdParseValue(ValkeyModuleString *s, double *out) {
    return ValkeyModule_StringToDouble(s, out) == VALKEYMODULE_OK && isfinite(*out);
}

/* TDIGEST.ADD key value [value ...] */
static int TdAdd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    for (int i = 2; i < argc; i++) {
        double d;
        if (!tdParseValue(argv[i], &d)) return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: error parsing val parameter");
    }
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_WRITE);
    if (!t) return VALKEYMODULE_OK;
    for (int i = 2; i < argc; i++) {
        double d;
        tdParseValue(argv[i], &d);
        tdAddWeighted(t, d, 1);
    }
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "tdigest.add", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

/* TDIGEST.MERGE dest numkeys src [src ...] [COMPRESSION n] [OVERRIDE] */
static int TdMerge(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (probMergeKeys(ctx, argv, argc)) return VALKEYMODULE_OK;
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    long long n;
    if (ValkeyModule_StringToLongLong(argv[2], &n) != VALKEYMODULE_OK || n < 1 || 3 + n > argc)
        return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: invalid numkeys");
    long long comp = 0;
    int override = 0;
    for (int i = 3 + (int)n; i < argc; i++) {
        const char *o = ValkeyModule_StringPtrLen(argv[i], NULL);
        if (!strcasecmp(o, "COMPRESSION") && i + 1 < argc) {
            if (tdParseCompression(ctx, argv[++i], &comp) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
        } else if (!strcasecmp(o, "OVERRIDE")) {
            override = 1;
        } else {
            return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        }
    }
    tdigest **srcs = ValkeyModule_Calloc(n, sizeof(tdigest *));
    long long maxc = 0;
    for (long long i = 0; i < n; i++) {
        ValkeyModuleKey *sk;
        void *sv;
        if (probOpen(ctx, argv[3 + i], VALKEYMODULE_READ, TdType, &sk, &sv) != VALKEYMODULE_OK) {
            ValkeyModule_Free(srcs);
            return VALKEYMODULE_OK;
        }
        if (!sv) {
            ValkeyModule_Free(srcs);
            return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: key does not exist");
        }
        srcs[i] = sv;
        if (srcs[i]->compression > maxc) maxc = srcs[i]->compression;
    }
    ValkeyModuleKey *dk;
    void *dv;
    if (probOpen(ctx, argv[1], VALKEYMODULE_WRITE, TdType, &dk, &dv) != VALKEYMODULE_OK) {
        ValkeyModule_Free(srcs);
        return VALKEYMODULE_OK;
    }
    tdigest *old = dv;
    long long c = comp ? comp : (!old || override) ? maxc : old->compression;
    tdigest *res = tdNew(c);
    /* Feed every centroid (as weighted points) into the result. */
    long long nin = 0;
    for (long long i = 0; i < n; i++) nin += srcs[i]->nm + srcs[i]->nu;
    if (old && !override) nin += old->nm + old->nu;
    centroid *all = ValkeyModule_Alloc(sizeof(centroid) * (nin ? nin : 1));
    double total = 0, mn = INFINITY, mx = -INFINITY;
    long long p = 0;
    for (long long i = 0; i <= n; i++) {
        tdigest *s = i < n ? srcs[i] : (old && !override ? old : NULL);
        if (!s) continue;
        memcpy(all + p, s->merged, sizeof(centroid) * s->nm);
        p += s->nm;
        memcpy(all + p, s->unmerged, sizeof(centroid) * s->nu);
        p += s->nu;
        total += s->merged_w + s->unmerged_w;
        if (s->min < mn) mn = s->min;
        if (s->max > mx) mx = s->max;
    }
    if (p) {
        centroid *out = ValkeyModule_Alloc(sizeof(centroid) * p);
        long long m = tdCompress(all, p, total, (double)c, out);
        if (m > res->cap) {
            /* Lower compression than the inputs: compress again until it fits. */
            m = tdCompress(out, m, total, (double)c, out);
        }
        memcpy(res->merged, out, sizeof(centroid) * (m < res->cap ? m : res->cap));
        res->nm = m < res->cap ? m : res->cap;
        res->merged_w = total;
        res->min = mn;
        res->max = mx;
        res->compressions = 1;
        ValkeyModule_Free(out);
    }
    ValkeyModule_Free(all);
    ValkeyModule_Free(srcs);
    ValkeyModule_ModuleTypeSetValue(dk, TdType, res);
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "tdigest.merge", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int TdResetCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_WRITE);
    if (!t) return VALKEYMODULE_OK;
    tdReset(t);
    ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, "tdigest.reset", argv[1]);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

typedef enum { Q_QUANTILE, Q_CDF, Q_RANK, Q_REVRANK, Q_BYRANK, Q_BYREVRANK } tdQueryKind;

static int tdMultiQuery(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc, tdQueryKind kind) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    double *vals = ValkeyModule_Alloc(sizeof(double) * (argc - 2));
    for (int i = 2; i < argc; i++) {
        if (kind == Q_BYRANK || kind == Q_BYREVRANK) {
            long long r;
            if (ValkeyModule_StringToLongLong(argv[i], &r) != VALKEYMODULE_OK || r < 0) {
                ValkeyModule_Free(vals);
                return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: rank needs to be non negative");
            }
            vals[i - 2] = (double)r;
        } else if (ValkeyModule_StringToDouble(argv[i], &vals[i - 2]) != VALKEYMODULE_OK || isnan(vals[i - 2])) {
            ValkeyModule_Free(vals);
            return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: error parsing value");
        } else if (kind == Q_QUANTILE && (vals[i - 2] < 0 || vals[i - 2] > 1)) {
            ValkeyModule_Free(vals);
            return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: quantile should be in [0,1]");
        }
    }
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) {
        ValkeyModule_Free(vals);
        return VALKEYMODULE_OK;
    }
    tdView v;
    tdViewInit(t, &v);
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 0; i < argc - 2; i++) {
        double x = vals[i];
        switch (kind) {
        case Q_QUANTILE: probReplyDouble(ctx, tdQuantile(&v, x)); break;
        case Q_CDF:
            if (v.total == 0)
                probReplyDouble(ctx, NAN);
            else
                probReplyDouble(ctx, x < v.min ? 0 : x > v.max ? 1 : tdRankWeight(&v, x) / v.total);
            break;
        case Q_RANK:
            if (v.total == 0) ValkeyModule_ReplyWithLongLong(ctx, -2);
            else if (x < v.min) ValkeyModule_ReplyWithLongLong(ctx, -1);
            else if (x > v.max) ValkeyModule_ReplyWithLongLong(ctx, (long long)v.total);
            else ValkeyModule_ReplyWithLongLong(ctx, (long long)floor(tdRankWeight(&v, x)));
            break;
        case Q_REVRANK:
            if (v.total == 0) ValkeyModule_ReplyWithLongLong(ctx, -2);
            else if (x > v.max) ValkeyModule_ReplyWithLongLong(ctx, -1);
            else if (x < v.min) ValkeyModule_ReplyWithLongLong(ctx, (long long)v.total);
            else ValkeyModule_ReplyWithLongLong(ctx, (long long)floor(v.total - tdRankWeight(&v, x)));
            break;
        case Q_BYRANK:
            if (v.total == 0) probReplyDouble(ctx, NAN);
            else if (x >= v.total) probReplyDouble(ctx, INFINITY);
            else probReplyDouble(ctx, x == 0 ? v.min : x == v.total - 1 ? v.max : tdValueAt(&v, x));
            break;
        case Q_BYREVRANK:
            if (v.total == 0) probReplyDouble(ctx, NAN);
            else if (x >= v.total) probReplyDouble(ctx, -INFINITY);
            else probReplyDouble(ctx, x == 0 ? v.max : x == v.total - 1 ? v.min : tdValueAt(&v, v.total - 1 - x));
            break;
        }
    }
    tdViewFree(&v);
    ValkeyModule_Free(vals);
    return VALKEYMODULE_OK;
}

static int TdQuantile(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMultiQuery(c, a, n, Q_QUANTILE);
}
static int TdCdf(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMultiQuery(c, a, n, Q_CDF);
}
static int TdRank(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMultiQuery(c, a, n, Q_RANK);
}
static int TdRevRank(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMultiQuery(c, a, n, Q_REVRANK);
}
static int TdByRank(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMultiQuery(c, a, n, Q_BYRANK);
}
static int TdByRevRank(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMultiQuery(c, a, n, Q_BYREVRANK);
}

static int tdMinMax(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc, int max) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    if (t->merged_w + t->unmerged_w == 0) {
        probReplyDouble(ctx, NAN);
        return VALKEYMODULE_OK;
    }
    probReplyDouble(ctx, max ? t->max : t->min);
    return VALKEYMODULE_OK;
}
static int TdMin(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMinMax(c, a, n, 0);
}
static int TdMax(ValkeyModuleCtx *c, ValkeyModuleString **a, int n) {
    return tdMinMax(c, a, n, 1);
}

/* TDIGEST.TRIMMED_MEAN key low high */
static int TdTrimmedMean(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4) return ValkeyModule_WrongArity(ctx);
    double lo, hi;
    if (ValkeyModule_StringToDouble(argv[2], &lo) != VALKEYMODULE_OK || ValkeyModule_StringToDouble(argv[3], &hi) != VALKEYMODULE_OK ||
        lo < 0 || hi > 1 || !(lo < hi))
        return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: low_cut_percentile and high_cut_percentile should be in [0,1] and low < high");
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    tdView v;
    tdViewInit(t, &v);
    if (v.total == 0) {
        tdViewFree(&v);
        probReplyDouble(ctx, NAN);
        return VALKEYMODULE_OK;
    }
    double from = lo * v.total, to = hi * v.total, cum = 0, sum = 0, w = 0;
    for (long long i = 0; i < v.n; i++) {
        double a = cum, b = cum + v.c[i].weight;
        double o = (b < to ? b : to) - (a > from ? a : from);
        if (o > 0) {
            sum += v.c[i].mean * o;
            w += o;
        }
        cum = b;
    }
    tdViewFree(&v);
    probReplyDouble(ctx, w > 0 ? sum / w : NAN);
    return VALKEYMODULE_OK;
}

static size_t tdBytes(const tdigest *t) {
    return sizeof(*t) + 2 * (size_t)t->cap * sizeof(centroid);
}

static int TdInfo(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_READ);
    if (!t) return VALKEYMODULE_OK;
    struct {
        const char *n;
        long long v;
    } f[] = {{"Compression", t->compression},
             {"Capacity", t->cap},
             {"Merged nodes", t->nm},
             {"Unmerged nodes", t->nu},
             {"Merged weight", (long long)t->merged_w},
             {"Unmerged weight", (long long)t->unmerged_w},
             {"Observations", (long long)(t->merged_w + t->unmerged_w)},
             {"Total compressions", t->compressions},
             {"Memory usage", (long long)tdBytes(t)}};
    ValkeyModule_ReplyWithMap(ctx, 9);
    for (int i = 0; i < 9; i++) {
        ValkeyModule_ReplyWithSimpleString(ctx, f[i].n);
        ValkeyModule_ReplyWithLongLong(ctx, f[i].v);
    }
    return VALKEYMODULE_OK;
}

/* ---- type methods ---- */

static void tdSaveCentroids(ValkeyModuleIO *io, centroid *c, long long n) {
    ValkeyModule_SaveUnsigned(io, (uint64_t)n);
    for (long long i = 0; i < n; i++) {
        ValkeyModule_SaveDouble(io, c[i].mean);
        ValkeyModule_SaveDouble(io, c[i].weight);
    }
}

static long long tdLoadCentroids(ValkeyModuleIO *io, centroid *c, long long cap, double *w) {
    long long n = (long long)ValkeyModule_LoadUnsigned(io);
    *w = 0;
    for (long long i = 0; i < n; i++) {
        double m = ValkeyModule_LoadDouble(io), wt = ValkeyModule_LoadDouble(io);
        if (i < cap) {
            c[i].mean = m;
            c[i].weight = wt;
            *w += wt;
        }
    }
    return n < cap ? n : cap;
}

static void *TdRdbLoad(ValkeyModuleIO *io, int encver) {
    if (encver != TD_ENC_VER) return NULL;
    long long c = (long long)ValkeyModule_LoadUnsigned(io);
    if (c < 1 || c > TD_MAX_COMPRESSION) return NULL;
    tdigest *t = tdNew(c);
    t->min = ValkeyModule_LoadDouble(io);
    t->max = ValkeyModule_LoadDouble(io);
    t->compressions = (long long)ValkeyModule_LoadUnsigned(io);
    t->nm = tdLoadCentroids(io, t->merged, t->cap, &t->merged_w);
    t->nu = tdLoadCentroids(io, t->unmerged, t->cap, &t->unmerged_w);
    return t;
}

static void TdRdbSave(ValkeyModuleIO *io, void *value) {
    tdigest *t = value;
    ValkeyModule_SaveUnsigned(io, (uint64_t)t->compression);
    ValkeyModule_SaveDouble(io, t->min);
    ValkeyModule_SaveDouble(io, t->max);
    ValkeyModule_SaveUnsigned(io, (uint64_t)t->compressions);
    tdSaveCentroids(io, t->merged, t->nm);
    tdSaveCentroids(io, t->unmerged, t->nu);
}

/* AOF rewrite: TDIGEST.CREATE + TDIGEST._LOAD with the exact centroids. */
static void TdAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *key, void *value) {
    tdigest *t = value;
    ValkeyModule_EmitAOF(aof, "TDIGEST.CREATE", "scl", key, "COMPRESSION", t->compression);
    long long n = t->nm + t->nu;
    if (n == 0) return;
    size_t len = sizeof(double) * (2 * (size_t)n + 2);
    double *buf = ValkeyModule_Alloc(len);
    buf[0] = t->min;
    buf[1] = t->max;
    for (long long i = 0; i < t->nm; i++) {
        buf[2 + 2 * i] = t->merged[i].mean;
        buf[3 + 2 * i] = t->merged[i].weight;
    }
    for (long long i = 0; i < t->nu; i++) {
        buf[2 + 2 * (t->nm + i)] = t->unmerged[i].mean;
        buf[3 + 2 * (t->nm + i)] = t->unmerged[i].weight;
    }
    ValkeyModule_EmitAOF(aof, "TDIGEST._LOAD", "sllb", key, t->nm, t->compressions, (const char *)buf, len);
    ValkeyModule_Free(buf);
}

/* TDIGEST._LOAD key merged_count compressions payload (AOF rewrite only). */
static int TdLoadCmd(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 5) return ValkeyModule_WrongArity(ctx);
    tdigest *t = tdOpenOrReply(ctx, argv[1], VALKEYMODULE_WRITE);
    if (!t) return VALKEYMODULE_OK;
    long long nm, comps;
    size_t len;
    const char *p = ValkeyModule_StringPtrLen(argv[4], &len);
    if (ValkeyModule_StringToLongLong(argv[2], &nm) != VALKEYMODULE_OK || ValkeyModule_StringToLongLong(argv[3], &comps) != VALKEYMODULE_OK ||
        len % (2 * sizeof(double)) || len < 2 * sizeof(double))
        return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: invalid payload");
    long long n = (long long)(len / sizeof(double) - 2) / 2;
    if (nm < 0 || nm > n || nm > t->cap || n - nm > t->cap) return ValkeyModule_ReplyWithError(ctx, "ERR T-Digest: invalid payload");
    double *d = ValkeyModule_Alloc(len);
    memcpy(d, p, len);
    tdReset(t);
    t->min = d[0];
    t->max = d[1];
    for (long long i = 0; i < n; i++) {
        centroid c = {d[2 + 2 * i], d[3 + 2 * i]};
        if (i < nm) {
            t->merged[t->nm++] = c;
            t->merged_w += c.weight;
        } else {
            t->unmerged[t->nu++] = c;
            t->unmerged_w += c.weight;
        }
    }
    t->compressions = comps;
    ValkeyModule_Free(d);
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static size_t TdMemUsage(const void *value) {
    return tdBytes(value);
}

static void TdDigest(ValkeyModuleDigest *md, void *value) {
    tdigest *t = value;
    ValkeyModule_DigestAddLongLong(md, t->compression);
    ValkeyModule_DigestAddStringBuffer(md, (const char *)t->merged, sizeof(centroid) * t->nm);
    ValkeyModule_DigestAddStringBuffer(md, (const char *)t->unmerged, sizeof(centroid) * t->nu);
    ValkeyModule_DigestEndSequence(md);
}

static void *TdCopy(ValkeyModuleString *f, ValkeyModuleString *to, const void *value) {
    (void)f;
    (void)to;
    const tdigest *s = value;
    tdigest *t = tdNew(s->compression);
    memcpy(t->merged, s->merged, sizeof(centroid) * s->nm);
    memcpy(t->unmerged, s->unmerged, sizeof(centroid) * s->nu);
    t->nm = s->nm;
    t->nu = s->nu;
    t->merged_w = s->merged_w;
    t->unmerged_w = s->unmerged_w;
    t->min = s->min;
    t->max = s->max;
    t->compressions = s->compressions;
    return t;
}

int TDIGEST_Init(ValkeyModuleCtx *ctx) {
    ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                  .rdb_load = TdRdbLoad,
                                  .rdb_save = TdRdbSave,
                                  .aof_rewrite = TdAofRewrite,
                                  .mem_usage = TdMemUsage,
                                  .free = tdFree,
                                  .digest = TdDigest,
                                  .copy = TdCopy};
    TdType = ValkeyModule_CreateDataType(ctx, "cmo-tdgst", TD_ENC_VER, &tm);
    if (!TdType) return VALKEYMODULE_ERR;
    if (probRegister(ctx, "tdigest.create", TdCreate, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "tdigest.add", TdAdd, "write deny-oom fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "tdigest.merge", TdMerge, "write deny-oom getkeys-api", "write slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.reset", TdResetCmd, "write fast", "write fast", 1, 1, 1) ||
        probRegister(ctx, "tdigest.quantile", TdQuantile, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.cdf", TdCdf, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.rank", TdRank, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.revrank", TdRevRank, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.byrank", TdByRank, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.byrevrank", TdByRevRank, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.min", TdMin, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "tdigest.max", TdMax, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "tdigest.trimmed_mean", TdTrimmedMean, "readonly", "read slow", 1, 1, 1) ||
        probRegister(ctx, "tdigest.info", TdInfo, "readonly fast", "read fast", 1, 1, 1) ||
        probRegister(ctx, "tdigest._load", TdLoadCmd, "write deny-oom", "write slow", 1, 1, 1))
        return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
