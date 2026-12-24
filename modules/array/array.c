/*
 * AR* array type: a sparse map from a 64-bit index to a string value.
 *
 * Indexes run from 0 to 2^64-1 and gaps cost nothing. ARLEN is the highest set
 * index + 1, ARCOUNT the number of set slots. An insert cursor, shared by
 * ARINSERT and ARRING, is read with ARNEXT and moved with ARSEEK. Removing the
 * last element deletes the key.
 *
 * Storage: an ordered radix dict keyed by the big-endian index, so ranges and
 * scans walk only set slots. Saved through the module type (RDB, AOF rewrite,
 * DEBUG DIGEST, COPY); writes replicate verbatim.
 */
#define _GNU_SOURCE /* FNM_CASEFOLD */
#include "../../src/valkeymodule.h"

#include <ctype.h>
#include <errno.h>
#include <limits.h>
#include <fnmatch.h>
#include <math.h>
#include <regex.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>

#define AR_TYPE_NAME "cmo-array"
#define AR_ENC_VER 1
#define AR_REPLY_CAP 1000000ULL
#define AR_SLICE_SIZE 4096ULL

static ValkeyModuleType *ArType;

typedef struct arValue {
    size_t len;
    char buf[];
} arValue;

typedef struct array {
    ValkeyModuleDict *d; /* 8-byte big-endian index -> arValue* */
    uint64_t count;      /* set slots */
    uint64_t len;        /* highest set index + 1 (0 when empty) */
    uint64_t cursor;     /* next ARINSERT index */
    int exhausted;       /* cursor ran past 2^64-1 */
} array;

/* ------------------------------------------------------------------ */

static void keyEnc(unsigned char *out, uint64_t idx) {
    for (int i = 7; i >= 0; i--) {
        out[i] = (unsigned char)(idx & 0xff);
        idx >>= 8;
    }
}

static uint64_t keyDec(const unsigned char *in) {
    uint64_t v = 0;
    for (int i = 0; i < 8; i++) v = (v << 8) | in[i];
    return v;
}

static arValue *valNew(const char *p, size_t len) {
    arValue *v = ValkeyModule_Alloc(sizeof(*v) + len);
    v->len = len;
    memcpy(v->buf, p, len);
    return v;
}

static array *arrayNew(void) {
    array *a = ValkeyModule_Calloc(1, sizeof(*a));
    a->d = ValkeyModule_CreateDict(NULL);
    return a;
}

static void arrayFree(void *p) {
    array *a = p;
    if (!a) return;
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "^", NULL, 0);
    void *v;
    while (ValkeyModule_DictNextC(it, NULL, &v)) ValkeyModule_Free(v);
    ValkeyModule_DictIteratorStop(it);
    ValkeyModule_FreeDict(NULL, a->d);
    ValkeyModule_Free(a);
}

static arValue *arrayGet(array *a, uint64_t idx) {
    unsigned char k[8];
    keyEnc(k, idx);
    int nokey;
    void *v = ValkeyModule_DictGetC(a->d, k, 8, &nokey);
    return nokey ? NULL : v;
}

/* Set a slot; returns 1 if the slot was empty before. */
static int arraySet(array *a, uint64_t idx, const char *p, size_t len) {
    unsigned char k[8];
    keyEnc(k, idx);
    int nokey;
    arValue *old = ValkeyModule_DictGetC(a->d, k, 8, &nokey);
    if (!nokey) ValkeyModule_Free(old);
    ValkeyModule_DictReplaceC(a->d, k, 8, valNew(p, len));
    uint64_t end = idx == UINT64_MAX ? UINT64_MAX : idx + 1; /* ARLEN saturates */
    if (end > a->len) a->len = end;
    if (nokey) a->count++;
    return nokey;
}

static void arrayRecomputeLen(array *a) {
    if (a->count == 0) {
        a->len = 0;
        return;
    }
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "$", NULL, 0);
    size_t klen;
    unsigned char *k = ValkeyModule_DictPrevC(it, &klen, NULL);
    uint64_t last = k ? keyDec(k) : 0;
    a->len = !k ? 0 : last == UINT64_MAX ? UINT64_MAX : last + 1;
    ValkeyModule_DictIteratorStop(it);
}

/* Delete a slot; returns 1 if it existed. Caller fixes len. */
static int arrayDelRaw(array *a, uint64_t idx) {
    unsigned char k[8];
    keyEnc(k, idx);
    void *old;
    if (ValkeyModule_DictDelC(a->d, k, 8, &old) != VALKEYMODULE_OK) return 0;
    ValkeyModule_Free(old);
    a->count--;
    return 1;
}

/* ------------------------------------------------------------------ */

static int parseIndex(ValkeyModuleCtx *ctx, ValkeyModuleString *s, uint64_t *out) {
    unsigned long long v;
    if (ValkeyModule_StringToULongLong(s, &v) != VALKEYMODULE_OK) {
        ValkeyModule_ReplyWithError(ctx, "ERR index must be an unsigned 64-bit integer");
        return VALKEYMODULE_ERR;
    }
    *out = v;
    return VALKEYMODULE_OK;
}

/* Open the key; *a is NULL when missing. Replies WRONGTYPE and returns ERR. */
static int openArray(ValkeyModuleCtx *ctx, ValkeyModuleString *name, int mode, ValkeyModuleKey **kp, array **a) {
    ValkeyModuleKey *k = ValkeyModule_OpenKey(ctx, name, mode);
    int t = ValkeyModule_KeyType(k);
    *kp = k;
    *a = NULL;
    if (t == VALKEYMODULE_KEYTYPE_EMPTY) return VALKEYMODULE_OK;
    if (t != VALKEYMODULE_KEYTYPE_MODULE || ValkeyModule_ModuleTypeGetType(k) != ArType) {
        ValkeyModule_ReplyWithError(ctx, VALKEYMODULE_ERRORMSG_WRONGTYPE);
        return VALKEYMODULE_ERR;
    }
    *a = ValkeyModule_ModuleTypeGetValue(k);
    return VALKEYMODULE_OK;
}

static array *createIn(ValkeyModuleKey *k) {
    array *a = arrayNew();
    ValkeyModule_ModuleTypeSetValue(k, ArType, a);
    return a;
}

/* After a write: delete the key when empty, notify, replicate. */
static void afterWrite(ValkeyModuleCtx *ctx, ValkeyModuleKey *k, array *a, const char *event, ValkeyModuleString *name) {
    if (a && a->count == 0) {
        ValkeyModule_DeleteKey(k);
        ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_GENERIC, "del", name);
    } else {
        ValkeyModule_NotifyKeyspaceEvent(ctx, VALKEYMODULE_NOTIFY_MODULE, event, name);
    }
    ValkeyModule_ReplicateVerbatim(ctx);
}

/* Indexes above LLONG_MAX do not fit a RESP integer; send them as a big
 * number (a bulk string on RESP2). */
static int replyIndex(ValkeyModuleCtx *ctx, uint64_t idx) {
    if (idx <= (uint64_t)LLONG_MAX) return ValkeyModule_ReplyWithLongLong(ctx, (long long)idx);
    char buf[24];
    int n = snprintf(buf, sizeof(buf), "%llu", (unsigned long long)idx);
    return ValkeyModule_ReplyWithBigNumber(ctx, buf, (size_t)n);
}

static void replyValue(ValkeyModuleCtx *ctx, arValue *v) {
    if (v)
        ValkeyModule_ReplyWithStringBuffer(ctx, v->buf, v->len);
    else
        ValkeyModule_ReplyWithNull(ctx);
}

/* ------------------------------------------------------------------ */
/* ARSET key index value [value ...] */
static int ArSet_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    uint64_t idx;
    if (parseIndex(ctx, argv[2], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if ((uint64_t)(argc - 4) > UINT64_MAX - idx) return ValkeyModule_ReplyWithError(ctx, "ERR index out of range");
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) a = createIn(k);
    long long added = 0;
    for (int i = 3; i < argc; i++) {
        size_t len;
        const char *p = ValkeyModule_StringPtrLen(argv[i], &len);
        added += arraySet(a, idx + (uint64_t)(i - 3), p, len);
    }
    afterWrite(ctx, k, a, "arset", argv[1]);
    return ValkeyModule_ReplyWithLongLong(ctx, added);
}

/* ARMSET key index value [index value ...] */
static int ArMset_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4 || (argc - 2) % 2) return ValkeyModule_WrongArity(ctx);
    for (int i = 2; i < argc; i += 2) {
        uint64_t idx;
        if (parseIndex(ctx, argv[i], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) a = createIn(k);
    long long added = 0;
    for (int i = 2; i < argc; i += 2) {
        uint64_t idx;
        unsigned long long v;
        ValkeyModule_StringToULongLong(argv[i], &v);
        idx = v;
        size_t len;
        const char *p = ValkeyModule_StringPtrLen(argv[i + 1], &len);
        added += arraySet(a, idx, p, len);
    }
    afterWrite(ctx, k, a, "armset", argv[1]);
    return ValkeyModule_ReplyWithLongLong(ctx, added);
}

/* ARGET key index */
static int ArGet_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    uint64_t idx;
    if (parseIndex(ctx, argv[2], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    replyValue(ctx, a ? arrayGet(a, idx) : NULL);
    return VALKEYMODULE_OK;
}

/* ARMGET key index [index ...] */
static int ArMget_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    for (int i = 2; i < argc; i++) {
        uint64_t idx;
        if (parseIndex(ctx, argv[i], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, argc - 2);
    for (int i = 2; i < argc; i++) {
        unsigned long long v;
        ValkeyModule_StringToULongLong(argv[i], &v);
        replyValue(ctx, a ? arrayGet(a, v) : NULL);
    }
    return VALKEYMODULE_OK;
}

/* ARLEN key / ARCOUNT key */
static int ArLen_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    return replyIndex(ctx, a ? a->len : 0);
}

static int ArCount_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    return ValkeyModule_ReplyWithLongLong(ctx, a ? (long long)a->count : 0);
}

/* ARDEL key index [index ...] */
static int ArDel_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    for (int i = 2; i < argc; i++) {
        uint64_t idx;
        if (parseIndex(ctx, argv[i], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    long long n = 0;
    for (int i = 2; i < argc; i++) {
        unsigned long long v;
        ValkeyModule_StringToULongLong(argv[i], &v);
        n += arrayDelRaw(a, v);
    }
    if (n) {
        arrayRecomputeLen(a);
        afterWrite(ctx, k, a, "ardel", argv[1]);
    }
    return ValkeyModule_ReplyWithLongLong(ctx, n);
}

/* Delete set slots in [lo, hi]; returns how many. */
static long long arrayDelRange(array *a, uint64_t lo, uint64_t hi) {
    unsigned char k[8];
    keyEnc(k, lo);
    long long n = 0;
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, ">=", k, 8);
    unsigned char *key;
    size_t klen;
    uint64_t *idxs = NULL;
    size_t cap = 0, cnt = 0;
    while ((key = ValkeyModule_DictNextC(it, &klen, NULL)) != NULL) {
        uint64_t idx = keyDec(key);
        if (idx > hi) break;
        if (cnt == cap) {
            cap = cap ? cap * 2 : 64;
            idxs = ValkeyModule_Realloc(idxs, cap * sizeof(uint64_t));
        }
        idxs[cnt++] = idx;
    }
    ValkeyModule_DictIteratorStop(it);
    for (size_t i = 0; i < cnt; i++) n += arrayDelRaw(a, idxs[i]);
    ValkeyModule_Free(idxs);
    return n;
}

/* ARDELRANGE key start end [start end ...] */
static int ArDelRange_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4 || (argc - 2) % 2) return ValkeyModule_WrongArity(ctx);
    for (int i = 2; i < argc; i++) {
        uint64_t idx;
        if (parseIndex(ctx, argv[i], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    long long n = 0;
    for (int i = 2; i < argc && a->count; i += 2) {
        unsigned long long s, e;
        ValkeyModule_StringToULongLong(argv[i], &s);
        ValkeyModule_StringToULongLong(argv[i + 1], &e);
        if (s > e) {
            unsigned long long t = s;
            s = e;
            e = t;
        }
        n += arrayDelRange(a, s, e);
    }
    if (n) {
        arrayRecomputeLen(a);
        afterWrite(ctx, k, a, "ardelrange", argv[1]);
    }
    return ValkeyModule_ReplyWithLongLong(ctx, n);
}

/* ARGETRANGE key start end */
static int ArGetRange_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4) return ValkeyModule_WrongArity(ctx);
    uint64_t s, e;
    if (parseIndex(ctx, argv[2], &s) != VALKEYMODULE_OK || parseIndex(ctx, argv[3], &e) != VALKEYMODULE_OK)
        return VALKEYMODULE_OK;
    uint64_t lo = s < e ? s : e, hi = s < e ? e : s;
    if (hi - lo >= AR_REPLY_CAP) return ValkeyModule_ReplyWithError(ctx, "ERR range exceeds the 1000000 element reply limit");
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    uint64_t n = hi - lo + 1;
    ValkeyModule_ReplyWithArray(ctx, (long)n);
    for (uint64_t i = 0; i < n; i++) {
        uint64_t idx = s <= e ? lo + i : hi - i;
        replyValue(ctx, a ? arrayGet(a, idx) : NULL);
    }
    return VALKEYMODULE_OK;
}

/* ARINSERT key value [value ...] */
static int ArInsert_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 3) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (a && (a->exhausted || (uint64_t)(argc - 2) - 1 > UINT64_MAX - a->cursor))
        return ValkeyModule_ReplyWithError(ctx, "ERR the insert cursor is exhausted");
    if (!a) a = createIn(k);
    uint64_t last = 0;
    for (int i = 2; i < argc; i++) {
        size_t len;
        const char *p = ValkeyModule_StringPtrLen(argv[i], &len);
        last = a->cursor;
        arraySet(a, last, p, len);
        if (a->cursor == UINT64_MAX)
            a->exhausted = 1;
        else
            a->cursor++;
    }
    afterWrite(ctx, k, a, "arinsert", argv[1]);
    return replyIndex(ctx, last);
}

/* ARRING key size value [value ...] */
static int ArRing_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 4) return ValkeyModule_WrongArity(ctx);
    long long size;
    if (ValkeyModule_StringToLongLong(argv[2], &size) != VALKEYMODULE_OK || size <= 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR size must be a positive integer");
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) a = createIn(k);
    /* Shrinking the ring drops everything outside [0, size). */
    if (a->len > (uint64_t)size) {
        arrayDelRange(a, (uint64_t)size, UINT64_MAX);
        arrayRecomputeLen(a);
    }
    uint64_t last = 0;
    for (int i = 3; i < argc; i++) {
        size_t len;
        const char *p = ValkeyModule_StringPtrLen(argv[i], &len);
        last = a->cursor % (uint64_t)size;
        arraySet(a, last, p, len);
        a->cursor = last + 1;
        a->exhausted = 0;
    }
    afterWrite(ctx, k, a, "arring", argv[1]);
    return replyIndex(ctx, last);
}

/* ARNEXT key */
static int ArNext_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2) return ValkeyModule_WrongArity(ctx);
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    if (a->exhausted) return ValkeyModule_ReplyWithNull(ctx);
    return replyIndex(ctx, a->cursor);
}

/* ARSEEK key index */
static int ArSeek_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3) return ValkeyModule_WrongArity(ctx);
    uint64_t idx;
    if (parseIndex(ctx, argv[2], &idx) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_WRITE, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) return ValkeyModule_ReplyWithLongLong(ctx, 0);
    a->cursor = idx;
    a->exhausted = 0;
    ValkeyModule_ReplicateVerbatim(ctx);
    return ValkeyModule_ReplyWithLongLong(ctx, 1);
}

/* Iterate set slots between s and e (either order). cb returns 0 to stop. */
typedef int (*arVisit)(uint64_t idx, arValue *v, void *priv);
static void arrayWalk(array *a, uint64_t s, uint64_t e, arVisit cb, void *priv) {
    int rev = s > e;
    uint64_t lo = rev ? e : s, hi = rev ? s : e;
    unsigned char k[8];
    keyEnc(k, rev ? hi : lo);
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, rev ? "<=" : ">=", k, 8);
    unsigned char *key;
    size_t klen;
    void *v;
    while ((key = rev ? ValkeyModule_DictPrevC(it, &klen, &v) : ValkeyModule_DictNextC(it, &klen, &v)) != NULL) {
        uint64_t idx = keyDec(key);
        if (rev ? idx < lo : idx > hi) break;
        if (!cb(idx, v, priv)) break;
    }
    ValkeyModule_DictIteratorStop(it);
}

typedef struct {
    ValkeyModuleCtx *ctx;
    long long limit, n;
    int withvalues;
} scanCtx;

static int scanVisit(uint64_t idx, arValue *v, void *priv) {
    scanCtx *sc = priv;
    if (sc->limit && sc->n >= sc->limit) return 0;
    ValkeyModule_ReplyWithArray(sc->ctx, 2);
    replyIndex(sc->ctx, idx);
    ValkeyModule_ReplyWithStringBuffer(sc->ctx, v->buf, v->len);
    sc->n++;
    return 1;
}

/* ARSCAN key start end [LIMIT n] */
static int ArScan_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 4 && argc != 6) return ValkeyModule_WrongArity(ctx);
    uint64_t s, e;
    if (parseIndex(ctx, argv[2], &s) != VALKEYMODULE_OK || parseIndex(ctx, argv[3], &e) != VALKEYMODULE_OK)
        return VALKEYMODULE_OK;
    long long limit = 0;
    if (argc == 6) {
        if (strcasecmp(ValkeyModule_StringPtrLen(argv[4], NULL), "LIMIT"))
            return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        if (ValkeyModule_StringToLongLong(argv[5], &limit) != VALKEYMODULE_OK || limit <= 0)
            return ValkeyModule_ReplyWithError(ctx, "ERR LIMIT must be a positive integer");
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    ValkeyModule_ReplyWithArray(ctx, VALKEYMODULE_POSTPONED_LEN);
    scanCtx sc = {ctx, limit, 0, 1};
    if (a) arrayWalk(a, s, e, scanVisit, &sc);
    ValkeyModule_ReplySetArrayLength(ctx, sc.n);
    return VALKEYMODULE_OK;
}

/* ---- ARGREP ---- */
#define GREP_EXACT 0
#define GREP_MATCH 1
#define GREP_GLOB 2
#define GREP_RE 3

typedef struct {
    int kind;
    const char *pat;
    size_t patlen;
    regex_t re;
    int re_ok;
} grepPred;

typedef struct {
    ValkeyModuleCtx *ctx;
    grepPred *preds;
    int npreds, and_mode, nocase, withvalues;
    long long limit, n;
} grepCtx;

static int memcasestr(const char *h, size_t hl, const char *n, size_t nl, int nocase) {
    if (nl == 0) return 1;
    for (size_t i = 0; i + nl <= hl; i++) {
        if (nocase ? strncasecmp(h + i, n, nl) == 0 : memcmp(h + i, n, nl) == 0) return 1;
    }
    return 0;
}

static int predMatch(grepPred *p, arValue *v, int nocase) {
    switch (p->kind) {
    case GREP_EXACT:
        return v->len == p->patlen && (nocase ? strncasecmp(v->buf, p->pat, v->len) == 0 : memcmp(v->buf, p->pat, v->len) == 0);
    case GREP_MATCH: return memcasestr(v->buf, v->len, p->pat, p->patlen, nocase);
    default: {
        char *z = ValkeyModule_Alloc(v->len + 1);
        memcpy(z, v->buf, v->len);
        z[v->len] = '\0';
        int ok = p->kind == GREP_GLOB ? fnmatch(p->pat, z, nocase ? FNM_CASEFOLD : 0) == 0
                                      : (p->re_ok && regexec(&p->re, z, 0, NULL, 0) == 0);
        ValkeyModule_Free(z);
        return ok;
    }
    }
}

static int grepVisit(uint64_t idx, arValue *v, void *priv) {
    grepCtx *g = priv;
    if (g->limit && g->n >= g->limit) return 0;
    int hit = g->and_mode;
    for (int i = 0; i < g->npreds; i++) {
        int m = predMatch(&g->preds[i], v, g->nocase);
        if (g->and_mode && !m) {
            hit = 0;
            break;
        }
        if (!g->and_mode && m) {
            hit = 1;
            break;
        }
    }
    if (!hit) return 1;
    if (g->withvalues) {
        ValkeyModule_ReplyWithArray(g->ctx, 2);
        replyIndex(g->ctx, idx);
        ValkeyModule_ReplyWithStringBuffer(g->ctx, v->buf, v->len);
    } else {
        replyIndex(g->ctx, idx);
    }
    g->n++;
    return 1;
}

static int parseBound(ValkeyModuleString *s, uint64_t dflt, uint64_t *out) {
    size_t l;
    const char *p = ValkeyModule_StringPtrLen(s, &l);
    if (l == 1 && (p[0] == '-' || p[0] == '+')) {
        *out = dflt;
        return VALKEYMODULE_OK;
    }
    unsigned long long v;
    if (ValkeyModule_StringToULongLong(s, &v) != VALKEYMODULE_OK) return VALKEYMODULE_ERR;
    *out = v;
    return VALKEYMODULE_OK;
}

/* ARGREP key start end <EXACT s | MATCH s | GLOB p | RE p> ... [AND | OR] [LIMIT n] [WITHVALUES] [NOCASE] */
static int ArGrep_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc < 6) return ValkeyModule_WrongArity(ctx);
    size_t l2;
    const char *b2 = ValkeyModule_StringPtrLen(argv[2], &l2);
    uint64_t s, e;
    if (parseBound(argv[2], 0, &s) != VALKEYMODULE_OK || parseBound(argv[3], UINT64_MAX, &e) != VALKEYMODULE_OK)
        return ValkeyModule_ReplyWithError(ctx, "ERR start and end must be indexes, - or +");
    if (l2 == 1 && b2[0] == '+') s = UINT64_MAX;
    size_t l3;
    const char *b3 = ValkeyModule_StringPtrLen(argv[3], &l3);
    if (l3 == 1 && b3[0] == '-') e = 0;

    grepCtx g = {ctx, NULL, 0, 0, 0, 0, 0, 0};
    g.preds = ValkeyModule_Calloc(argc, sizeof(grepPred));
    int ret = VALKEYMODULE_OK;
    for (int i = 4; i < argc; i++) {
        const char *o = ValkeyModule_StringPtrLen(argv[i], NULL);
        int kind = !strcasecmp(o, "EXACT") ? GREP_EXACT : !strcasecmp(o, "MATCH") ? GREP_MATCH
                                                         : !strcasecmp(o, "GLOB")  ? GREP_GLOB
                                                         : !strcasecmp(o, "RE")    ? GREP_RE
                                                                                   : -1;
        if (kind >= 0 && i + 1 < argc) {
            grepPred *p = &g.preds[g.npreds++];
            p->kind = kind;
            p->pat = ValkeyModule_StringPtrLen(argv[++i], &p->patlen);
        } else if (!strcasecmp(o, "AND")) {
            g.and_mode = 1;
        } else if (!strcasecmp(o, "OR")) {
            g.and_mode = 0;
        } else if (!strcasecmp(o, "WITHVALUES")) {
            g.withvalues = 1;
        } else if (!strcasecmp(o, "NOCASE")) {
            g.nocase = 1;
        } else if (!strcasecmp(o, "LIMIT") && i + 1 < argc) {
            if (ValkeyModule_StringToLongLong(argv[++i], &g.limit) != VALKEYMODULE_OK || g.limit <= 0) {
                ValkeyModule_ReplyWithError(ctx, "ERR LIMIT must be a positive integer");
                goto done;
            }
        } else {
            ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
            goto done;
        }
    }
    if (g.npreds == 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR at least one of EXACT, MATCH, GLOB or RE is required");
        goto done;
    }
    for (int i = 0; i < g.npreds; i++) {
        if (g.preds[i].kind != GREP_RE) continue;
        if (regcomp(&g.preds[i].re, g.preds[i].pat, REG_EXTENDED | REG_NOSUB | (g.nocase ? REG_ICASE : 0)) != 0) {
            ValkeyModule_ReplyWithError(ctx, "ERR invalid regular expression");
            goto done;
        }
        g.preds[i].re_ok = 1;
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) goto done;
    ValkeyModule_ReplyWithArray(ctx, VALKEYMODULE_POSTPONED_LEN);
    if (a) arrayWalk(a, s, e, grepVisit, &g);
    ValkeyModule_ReplySetArrayLength(ctx, g.n);
done:
    for (int i = 0; i < g.npreds; i++)
        if (g.preds[i].re_ok) regfree(&g.preds[i].re);
    ValkeyModule_Free(g.preds);
    return ret;
}

/* ---- AROP ---- */
typedef struct {
    int op;
    const char *match;
    size_t matchlen;
    long double sum;
    double min, max;
    long long iacc, numeric, count;
} opCtx;

enum { OP_SUM, OP_MIN, OP_MAX, OP_AND, OP_OR, OP_XOR, OP_MATCH, OP_USED };

static int parseNumber(arValue *v, double *out) {
    if (v->len == 0 || v->len > 64) return 0;
    char buf[65];
    memcpy(buf, v->buf, v->len);
    buf[v->len] = '\0';
    char *end;
    errno = 0;
    double d = strtod(buf, &end);
    if (*end != '\0' || errno == ERANGE || isnan(d) || isspace((unsigned char)buf[0])) return 0;
    *out = d;
    return 1;
}

static int opVisit(uint64_t idx, arValue *v, void *priv) {
    (void)idx;
    opCtx *o = priv;
    o->count++;
    if (o->op == OP_MATCH) {
        if (v->len == o->matchlen && memcmp(v->buf, o->match, v->len) == 0) o->numeric++;
        return 1;
    }
    if (o->op == OP_USED) return 1;
    double d;
    if (!parseNumber(v, &d)) return 1;
    if (o->op == OP_SUM) {
        o->sum += d;
    } else if (o->op == OP_MIN) {
        if (!o->numeric || d < o->min) o->min = d;
    } else if (o->op == OP_MAX) {
        if (!o->numeric || d > o->max) o->max = d;
    } else {
        long long iv = (long long)d; /* truncate toward zero */
        if (!o->numeric)
            o->iacc = iv;
        else if (o->op == OP_AND)
            o->iacc &= iv;
        else if (o->op == OP_OR)
            o->iacc |= iv;
        else
            o->iacc ^= iv;
    }
    o->numeric++;
    return 1;
}

static void replyDoubleBulk(ValkeyModuleCtx *ctx, double d) {
    char buf[64];
    int n;
    if (d == (long long)d && fabs(d) < 1e17)
        n = snprintf(buf, sizeof(buf), "%lld", (long long)d);
    else
        n = snprintf(buf, sizeof(buf), "%.17g", d);
    ValkeyModule_ReplyWithStringBuffer(ctx, buf, (size_t)n);
}

/* AROP key start end <SUM | MIN | MAX | AND | OR | XOR | MATCH value | USED> */
static int ArOp_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 5 && argc != 6) return ValkeyModule_WrongArity(ctx);
    uint64_t s, e;
    if (parseIndex(ctx, argv[2], &s) != VALKEYMODULE_OK || parseIndex(ctx, argv[3], &e) != VALKEYMODULE_OK)
        return VALKEYMODULE_OK;
    if (s > e) {
        uint64_t t = s;
        s = e;
        e = t;
    }
    const char *o = ValkeyModule_StringPtrLen(argv[4], NULL);
    opCtx oc;
    memset(&oc, 0, sizeof(oc));
    if (!strcasecmp(o, "SUM")) oc.op = OP_SUM;
    else if (!strcasecmp(o, "MIN")) oc.op = OP_MIN;
    else if (!strcasecmp(o, "MAX")) oc.op = OP_MAX;
    else if (!strcasecmp(o, "AND")) oc.op = OP_AND;
    else if (!strcasecmp(o, "OR")) oc.op = OP_OR;
    else if (!strcasecmp(o, "XOR")) oc.op = OP_XOR;
    else if (!strcasecmp(o, "USED")) oc.op = OP_USED;
    else if (!strcasecmp(o, "MATCH") && argc == 6) {
        oc.op = OP_MATCH;
        oc.match = ValkeyModule_StringPtrLen(argv[5], &oc.matchlen);
    } else
        return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    if (oc.op != OP_MATCH && argc == 6) return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (a) arrayWalk(a, s, e, opVisit, &oc);
    switch (oc.op) {
    case OP_USED: return ValkeyModule_ReplyWithLongLong(ctx, oc.count);
    case OP_MATCH: return ValkeyModule_ReplyWithLongLong(ctx, oc.numeric);
    case OP_SUM:
    case OP_MIN:
    case OP_MAX:
        if (!oc.numeric) return ValkeyModule_ReplyWithNull(ctx);
        replyDoubleBulk(ctx, oc.op == OP_SUM ? (double)oc.sum : oc.op == OP_MIN ? oc.min : oc.max);
        return VALKEYMODULE_OK;
    default:
        if (!oc.numeric) return ValkeyModule_ReplyWithNull(ctx);
        return ValkeyModule_ReplyWithLongLong(ctx, oc.iacc);
    }
}

/* ARINFO key [FULL] */
static int ArInfo_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 2 && argc != 3) return ValkeyModule_WrongArity(ctx);
    int full = argc == 3;
    if (full && strcasecmp(ValkeyModule_StringPtrLen(argv[2], NULL), "FULL"))
        return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a) return ValkeyModule_ReplyWithNull(ctx);
    /* Count slices that hold at least one element. */
    uint64_t slices = 0, last_slice = UINT64_MAX;
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "^", NULL, 0);
    unsigned char *key;
    size_t klen;
    while ((key = ValkeyModule_DictNextC(it, &klen, NULL)) != NULL) {
        uint64_t sl = keyDec(key) / AR_SLICE_SIZE;
        if (sl != last_slice) {
            slices++;
            last_slice = sl;
        }
    }
    ValkeyModule_DictIteratorStop(it);
    ValkeyModule_ReplyWithMap(ctx, full ? 9 : 7);
    ValkeyModule_ReplyWithSimpleString(ctx, "count");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)a->count);
    ValkeyModule_ReplyWithSimpleString(ctx, "len");
    replyIndex(ctx, a->len);
    ValkeyModule_ReplyWithSimpleString(ctx, "next-insert-index");
    if (a->exhausted)
        ValkeyModule_ReplyWithNull(ctx);
    else
        replyIndex(ctx, a->cursor);
    ValkeyModule_ReplyWithSimpleString(ctx, "slices");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)slices);
    ValkeyModule_ReplyWithSimpleString(ctx, "directory-size");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)((a->len + AR_SLICE_SIZE - 1) / AR_SLICE_SIZE));
    ValkeyModule_ReplyWithSimpleString(ctx, "super-dir-entries");
    ValkeyModule_ReplyWithLongLong(ctx, 0);
    ValkeyModule_ReplyWithSimpleString(ctx, "slice-size");
    ValkeyModule_ReplyWithLongLong(ctx, (long long)AR_SLICE_SIZE);
    if (full) {
        ValkeyModule_ReplyWithSimpleString(ctx, "sparse-slices");
        ValkeyModule_ReplyWithLongLong(ctx, (long long)slices);
        ValkeyModule_ReplyWithSimpleString(ctx, "avg-slice-fill");
        ValkeyModule_ReplyWithDouble(ctx, slices ? (double)a->count / (double)slices : 0);
    }
    return VALKEYMODULE_OK;
}

/* ARLASTITEMS key count [REV] */
static int ArLastItems_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (argc != 3 && argc != 4) return ValkeyModule_WrongArity(ctx);
    long long count;
    if (ValkeyModule_StringToLongLong(argv[2], &count) != VALKEYMODULE_OK || count < 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR count must be a non-negative integer");
    int rev = 0;
    if (argc == 4) {
        if (strcasecmp(ValkeyModule_StringPtrLen(argv[3], NULL), "REV")) return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        rev = 1;
    }
    ValkeyModuleKey *k;
    array *a;
    if (openArray(ctx, argv[1], VALKEYMODULE_READ, &k, &a) != VALKEYMODULE_OK) return VALKEYMODULE_OK;
    if (!a || count == 0) return ValkeyModule_ReplyWithEmptyArray(ctx);
    /* Anchor at the last inserted element, or the tail when the cursor is
     * unset or past the end. */
    uint64_t anchor = (a->cursor > 0 && a->cursor <= a->len && !a->exhausted) ? a->cursor - 1 : a->len - 1;
    uint64_t n = (uint64_t)count < a->len ? (uint64_t)count : a->len;
    if (n > anchor + 1) n = anchor + 1;
    if (n > AR_REPLY_CAP) return ValkeyModule_ReplyWithError(ctx, "ERR count exceeds the 1000000 element reply limit");
    ValkeyModule_ReplyWithArray(ctx, (long)n);
    for (uint64_t i = 0; i < n; i++) {
        uint64_t idx = rev ? anchor - i : anchor - (n - 1) + i;
        replyValue(ctx, arrayGet(a, idx));
    }
    return VALKEYMODULE_OK;
}

/* ------------------------------------------------------------------ */
/* Type methods */

static void *ArRdbLoad(ValkeyModuleIO *io, int encver) {
    if (encver != AR_ENC_VER) return NULL;
    array *a = arrayNew();
    a->cursor = ValkeyModule_LoadUnsigned(io);
    a->exhausted = (int)ValkeyModule_LoadUnsigned(io);
    uint64_t n = ValkeyModule_LoadUnsigned(io);
    for (uint64_t i = 0; i < n; i++) {
        uint64_t idx = ValkeyModule_LoadUnsigned(io);
        size_t len;
        char *buf = ValkeyModule_LoadStringBuffer(io, &len);
        arraySet(a, idx, buf, len);
        ValkeyModule_Free(buf);
    }
    return a;
}

static void ArRdbSave(ValkeyModuleIO *io, void *value) {
    array *a = value;
    ValkeyModule_SaveUnsigned(io, a->cursor);
    ValkeyModule_SaveUnsigned(io, (uint64_t)a->exhausted);
    ValkeyModule_SaveUnsigned(io, a->count);
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "^", NULL, 0);
    unsigned char *key;
    size_t klen;
    void *v;
    while ((key = ValkeyModule_DictNextC(it, &klen, &v)) != NULL) {
        arValue *av = v;
        ValkeyModule_SaveUnsigned(io, keyDec(key));
        ValkeyModule_SaveStringBuffer(io, av->buf, av->len);
    }
    ValkeyModule_DictIteratorStop(it);
}

static void ArAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *keyname, void *value) {
    array *a = value;
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "^", NULL, 0);
    unsigned char *key;
    size_t klen;
    void *v;
    while ((key = ValkeyModule_DictNextC(it, &klen, &v)) != NULL) {
        arValue *av = v;
        char idx[32];
        snprintf(idx, sizeof(idx), "%llu", (unsigned long long)keyDec(key));
        ValkeyModule_EmitAOF(aof, "ARSET", "scb", keyname, idx, av->buf, av->len);
    }
    ValkeyModule_DictIteratorStop(it);
    if (!a->exhausted) {
        char cur[32];
        snprintf(cur, sizeof(cur), "%llu", (unsigned long long)a->cursor);
        ValkeyModule_EmitAOF(aof, "ARSEEK", "sc", keyname, cur);
    }
}

static size_t ArMemUsage(const void *value) {
    const array *a = value;
    size_t sz = sizeof(*a);
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "^", NULL, 0);
    void *v;
    while (ValkeyModule_DictNextC(it, NULL, &v)) sz += sizeof(arValue) + ((arValue *)v)->len + 16;
    ValkeyModule_DictIteratorStop(it);
    return sz;
}

static void ArDigest(ValkeyModuleDigest *md, void *value) {
    array *a = value;
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(a->d, "^", NULL, 0);
    unsigned char *key;
    size_t klen;
    void *v;
    while ((key = ValkeyModule_DictNextC(it, &klen, &v)) != NULL) {
        arValue *av = v;
        ValkeyModule_DigestAddStringBuffer(md, (const char *)key, 8);
        ValkeyModule_DigestAddStringBuffer(md, av->buf, av->len);
        ValkeyModule_DigestEndSequence(md);
    }
    ValkeyModule_DictIteratorStop(it);
}

static void *ArCopy(ValkeyModuleString *fromkey, ValkeyModuleString *tokey, const void *value) {
    (void)fromkey;
    (void)tokey;
    const array *src = value;
    array *a = arrayNew();
    a->cursor = src->cursor;
    a->exhausted = src->exhausted;
    ValkeyModuleDictIter *it = ValkeyModule_DictIteratorStartC(src->d, "^", NULL, 0);
    unsigned char *key;
    size_t klen;
    void *v;
    while ((key = ValkeyModule_DictNextC(it, &klen, &v)) != NULL) {
        arValue *av = v;
        arraySet(a, keyDec(key), av->buf, av->len);
    }
    ValkeyModule_DictIteratorStop(it);
    return a;
}

/* ------------------------------------------------------------------ */

static int reg(ValkeyModuleCtx *ctx, const char *name, ValkeyModuleCmdFunc fn, const char *flags, const char *acl) {
    if (ValkeyModule_CreateCommand(ctx, name, fn, flags, 1, 1, 1) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    ValkeyModuleCommand *cmd = ValkeyModule_GetCommand(ctx, name);
    if (cmd && ValkeyModule_SetCommandACLCategories) ValkeyModule_SetCommandACLCategories(cmd, acl);
    return VALKEYMODULE_OK;
}

int ValkeyModule_OnLoad(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    VALKEYMODULE_NOT_USED(argv);
    VALKEYMODULE_NOT_USED(argc);
    if (ValkeyModule_Init(ctx, "array", 1, VALKEYMODULE_APIVER_1) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;

    ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                  .rdb_load = ArRdbLoad,
                                  .rdb_save = ArRdbSave,
                                  .aof_rewrite = ArAofRewrite,
                                  .mem_usage = ArMemUsage,
                                  .free = arrayFree,
                                  .digest = ArDigest,
                                  .copy = ArCopy};
    ArType = ValkeyModule_CreateDataType(ctx, AR_TYPE_NAME, AR_ENC_VER, &tm);
    if (ArType == NULL) return VALKEYMODULE_ERR;

    struct {
        const char *name;
        ValkeyModuleCmdFunc fn;
        const char *flags, *acl;
    } cmds[] = {
        {"arset", ArSet_Command, "write deny-oom fast", "write fast"},
        {"arget", ArGet_Command, "readonly fast", "read fast"},
        {"armset", ArMset_Command, "write deny-oom fast", "write fast"},
        {"armget", ArMget_Command, "readonly fast", "read fast"},
        {"arlen", ArLen_Command, "readonly fast", "read fast"},
        {"arcount", ArCount_Command, "readonly fast", "read fast"},
        {"ardel", ArDel_Command, "write fast", "write fast"},
        {"ardelrange", ArDelRange_Command, "write", "write slow"},
        {"argetrange", ArGetRange_Command, "readonly", "read slow"},
        {"arinsert", ArInsert_Command, "write deny-oom fast", "write fast"},
        {"arring", ArRing_Command, "write deny-oom", "write slow"},
        {"arnext", ArNext_Command, "readonly fast", "read fast"},
        {"arseek", ArSeek_Command, "write fast", "write fast"},
        {"arscan", ArScan_Command, "readonly", "read slow"},
        {"argrep", ArGrep_Command, "readonly", "read slow"},
        {"arop", ArOp_Command, "readonly", "read slow"},
        {"arinfo", ArInfo_Command, "readonly", "read slow"},
        {"arlastitems", ArLastItems_Command, "readonly", "read slow"},
    };
    for (size_t i = 0; i < sizeof(cmds) / sizeof(cmds[0]); i++)
        if (reg(ctx, cmds[i].name, cmds[i].fn, cmds[i].flags, cmds[i].acl) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
