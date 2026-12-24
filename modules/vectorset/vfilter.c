/*
 * FILTER expressions for VSIM.
 *
 * Grammar (lowest to highest precedence):
 *   or      := and (("or" | "||") and)*
 *   and     := not (("and" | "&&") not)*
 *   not     := ("not" | "!") not | cmp
 *   cmp     := sum (("==" | "!=" | ">" | "<" | ">=" | "<=" | "in") sum)?
 *   sum     := prod (("+" | "-") prod)*
 *   prod    := pow (("*" | "/" | "%") pow)*
 *   pow     := unary ("**" pow)?
 *   unary   := "-" unary | atom
 *   atom    := number | "string" | true | false | null | .field | [list] | ( or )
 *
 * `.field` reads a top-level attribute of the element's JSON object. Booleans
 * count as 1/0. A missing field or a type error makes the element not match.
 */
#include "vfilter.h"

#include "../../src/valkeymodule.h"

#include <ctype.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

/* ---- values ---- */

typedef enum { V_ERR, V_NUM, V_STR, V_NULL, V_LIST } vtype;

typedef struct vval {
    vtype t;
    double n;
    const char *s; /* points into source text or JSON; not NUL-terminated */
    size_t slen;
    int s_escaped; /* JSON string with escapes: compare after decoding */
    struct vval *items;
    int nitems;
} vval;

/* ---- AST ---- */

typedef enum { N_NUM, N_STR, N_NULL, N_FIELD, N_LIST, N_NOT, N_NEG, N_BIN } ntype;

typedef struct vnode {
    ntype t;
    int op; /* for N_BIN */
    double num;
    const char *s;
    size_t slen;
    struct vnode *a, *b;
    struct vnode **items;
    int nitems;
} vnode;

struct vfExpr {
    vnode *root;
};

enum { OP_OR = 1, OP_AND, OP_EQ, OP_NE, OP_GT, OP_LT, OP_GE, OP_LE, OP_IN, OP_ADD, OP_SUB, OP_MUL, OP_DIV, OP_MOD, OP_POW };

typedef struct {
    const char *p, *end;
    char *err;
    size_t errlen;
    int failed;
} parser;

static void pfail(parser *ps, const char *msg) {
    if (!ps->failed) snprintf(ps->err, ps->errlen, "%s", msg);
    ps->failed = 1;
}

static void skipws(parser *ps) {
    while (ps->p < ps->end && isspace((unsigned char)*ps->p)) ps->p++;
}

static int peekword(parser *ps, const char *w) {
    skipws(ps);
    size_t l = strlen(w);
    if ((size_t)(ps->end - ps->p) < l || strncmp(ps->p, w, l)) return 0;
    if (isalpha((unsigned char)w[0])) {
        const char *after = ps->p + l;
        if (after < ps->end && (isalnum((unsigned char)*after) || *after == '_')) return 0;
    }
    return 1;
}

static int accept(parser *ps, const char *w) {
    if (!peekword(ps, w)) return 0;
    ps->p += strlen(w);
    return 1;
}

static vnode *mk(ntype t) {
    vnode *n = ValkeyModule_Calloc(1, sizeof(*n));
    n->t = t;
    return n;
}

static vnode *mkbin(int op, vnode *a, vnode *b) {
    vnode *n = mk(N_BIN);
    n->op = op;
    n->a = a;
    n->b = b;
    return n;
}

static void nfree(vnode *n) {
    if (!n) return;
    nfree(n->a);
    nfree(n->b);
    for (int i = 0; i < n->nitems; i++) nfree(n->items[i]);
    if (n->items) ValkeyModule_Free(n->items);
    ValkeyModule_Free(n);
}

static vnode *parseOr(parser *ps);

static vnode *parseAtom(parser *ps) {
    skipws(ps);
    if (ps->p >= ps->end) {
        pfail(ps, "unexpected end of expression");
        return NULL;
    }
    char c = *ps->p;
    if (c == '(') {
        ps->p++;
        vnode *n = parseOr(ps);
        if (!accept(ps, ")")) pfail(ps, "missing ')'");
        return n;
    }
    if (c == '[') {
        ps->p++;
        vnode *n = mk(N_LIST);
        skipws(ps);
        if (!accept(ps, "]")) {
            do {
                vnode *it = parseOr(ps);
                if (!it) break;
                n->items = ValkeyModule_Realloc(n->items, sizeof(vnode *) * (n->nitems + 1));
                n->items[n->nitems++] = it;
            } while (accept(ps, ","));
            if (!accept(ps, "]")) pfail(ps, "missing ']'");
        }
        return n;
    }
    if (c == '"' || c == '\'') {
        const char *start = ++ps->p;
        while (ps->p < ps->end && *ps->p != c) {
            if (*ps->p == '\\' && ps->p + 1 < ps->end) ps->p++;
            ps->p++;
        }
        if (ps->p >= ps->end) {
            pfail(ps, "unterminated string");
            return NULL;
        }
        vnode *n = mk(N_STR);
        n->s = start;
        n->slen = (size_t)(ps->p - start);
        ps->p++;
        return n;
    }
    if (c == '.') {
        const char *start = ++ps->p;
        while (ps->p < ps->end && (isalnum((unsigned char)*ps->p) || *ps->p == '_' || *ps->p == '-')) ps->p++;
        if (ps->p == start) {
            pfail(ps, "empty field name");
            return NULL;
        }
        vnode *n = mk(N_FIELD);
        n->s = start;
        n->slen = (size_t)(ps->p - start);
        return n;
    }
    if (isdigit((unsigned char)c)) {
        char *endp;
        char buf[64];
        size_t l = (size_t)(ps->end - ps->p) < sizeof(buf) - 1 ? (size_t)(ps->end - ps->p) : sizeof(buf) - 1;
        memcpy(buf, ps->p, l);
        buf[l] = '\0';
        double d = strtod(buf, &endp);
        ps->p += endp - buf;
        vnode *n = mk(N_NUM);
        n->num = d;
        return n;
    }
    if (accept(ps, "true")) {
        vnode *n = mk(N_NUM);
        n->num = 1;
        return n;
    }
    if (accept(ps, "false")) return mk(N_NUM);
    if (accept(ps, "null")) return mk(N_NULL);
    pfail(ps, "unexpected token");
    return NULL;
}

static vnode *parseUnary(parser *ps) {
    skipws(ps);
    if (ps->p < ps->end && *ps->p == '-' && !(ps->p + 1 < ps->end && ps->p[1] == '-')) {
        ps->p++;
        vnode *n = mk(N_NEG);
        n->a = parseUnary(ps);
        return n;
    }
    return parseAtom(ps);
}

static vnode *parsePow(parser *ps) {
    vnode *a = parseUnary(ps);
    if (accept(ps, "**")) return mkbin(OP_POW, a, parsePow(ps));
    return a;
}

static vnode *parseProd(parser *ps) {
    vnode *a = parsePow(ps);
    for (;;) {
        skipws(ps);
        if (peekword(ps, "**")) break;
        if (accept(ps, "*")) a = mkbin(OP_MUL, a, parsePow(ps));
        else if (accept(ps, "/")) a = mkbin(OP_DIV, a, parsePow(ps));
        else if (accept(ps, "%")) a = mkbin(OP_MOD, a, parsePow(ps));
        else break;
    }
    return a;
}

static vnode *parseSum(parser *ps) {
    vnode *a = parseProd(ps);
    for (;;) {
        if (accept(ps, "+")) a = mkbin(OP_ADD, a, parseProd(ps));
        else if (accept(ps, "-")) a = mkbin(OP_SUB, a, parseProd(ps));
        else break;
    }
    return a;
}

static vnode *parseCmp(parser *ps) {
    vnode *a = parseSum(ps);
    static const struct {
        const char *t;
        int op;
    } ops[] = {{"==", OP_EQ}, {"!=", OP_NE}, {">=", OP_GE}, {"<=", OP_LE}, {">", OP_GT}, {"<", OP_LT}, {"in", OP_IN}};
    for (size_t i = 0; i < sizeof(ops) / sizeof(ops[0]); i++)
        if (accept(ps, ops[i].t)) return mkbin(ops[i].op, a, parseSum(ps));
    return a;
}

static vnode *parseNot(parser *ps) {
    skipws(ps);
    if (peekword(ps, "!=")) return parseCmp(ps);
    if (accept(ps, "not") || accept(ps, "!")) {
        vnode *n = mk(N_NOT);
        n->a = parseNot(ps);
        return n;
    }
    return parseCmp(ps);
}

static vnode *parseAnd(parser *ps) {
    vnode *a = parseNot(ps);
    while (accept(ps, "and") || accept(ps, "&&")) a = mkbin(OP_AND, a, parseNot(ps));
    return a;
}

static vnode *parseOr(parser *ps) {
    vnode *a = parseAnd(ps);
    while (accept(ps, "or") || accept(ps, "||")) a = mkbin(OP_OR, a, parseAnd(ps));
    return a;
}

vfExpr *vfCompile(const char *src, size_t len, char *err, size_t errlen) {
    parser ps = {src, src + len, err, errlen, 0};
    vnode *root = parseOr(&ps);
    skipws(&ps);
    if (!ps.failed && ps.p != ps.end) pfail(&ps, "unexpected trailing input");
    if (ps.failed) {
        nfree(root);
        return NULL;
    }
    vfExpr *e = ValkeyModule_Alloc(sizeof(*e));
    e->root = root;
    return e;
}

void vfFree(vfExpr *e) {
    if (!e) return;
    nfree(e->root);
    ValkeyModule_Free(e);
}

/* ---- minimal JSON reader: find a top-level field ---- */

static const char *jws(const char *p, const char *e) {
    while (p < e && isspace((unsigned char)*p)) p++;
    return p;
}

/* Skip one JSON value; NULL on error. */
static const char *jskip(const char *p, const char *e, int depth) {
    p = jws(p, e);
    if (p >= e || depth > 64) return NULL;
    if (*p == '"') {
        for (p++; p < e; p++) {
            if (*p == '\\') p++;
            else if (*p == '"') return p + 1;
        }
        return NULL;
    }
    if (*p == '{' || *p == '[') {
        char close = *p == '{' ? '}' : ']';
        int obj = *p == '{';
        p = jws(p + 1, e);
        if (p < e && *p == close) return p + 1;
        for (;;) {
            if (obj) {
                p = jskip(p, e, depth + 1); /* key */
                if (!p) return NULL;
                p = jws(p, e);
                if (p >= e || *p != ':') return NULL;
                p++;
            }
            p = jskip(p, e, depth + 1);
            if (!p) return NULL;
            p = jws(p, e);
            if (p < e && *p == ',') {
                p++;
                continue;
            }
            if (p < e && *p == close) return p + 1;
            return NULL;
        }
    }
    const char *s = p;
    while (p < e && (isalnum((unsigned char)*p) || *p == '-' || *p == '+' || *p == '.')) p++;
    return p > s ? p : NULL;
}

int vfJsonIsObject(const char *json, size_t len) {
    const char *p = jws(json, json + len);
    if (p >= json + len || *p != '{') return 0;
    p = jskip(p, json + len, 0);
    return p && jws(p, json + len) == json + len;
}

/* Turn the JSON value at p into a vval (strings point into the JSON). */
static const char *jvalue(const char *p, const char *e, vval *out) {
    p = jws(p, e);
    memset(out, 0, sizeof(*out));
    out->t = V_ERR;
    if (p >= e) return NULL;
    if (*p == '"') {
        const char *s = p + 1, *q = jskip(p, e, 0);
        if (!q) return NULL;
        out->t = V_STR;
        out->s = s;
        out->slen = (size_t)(q - 1 - s);
        out->s_escaped = memchr(s, '\\', out->slen) != NULL;
        return q;
    }
    if (*p == '[') {
        out->t = V_LIST;
        p = jws(p + 1, e);
        if (p < e && *p == ']') return p + 1;
        for (;;) {
            vval it;
            p = jvalue(p, e, &it);
            if (!p) return NULL;
            out->items = ValkeyModule_Realloc(out->items, sizeof(vval) * (out->nitems + 1));
            out->items[out->nitems++] = it;
            p = jws(p, e);
            if (p < e && *p == ',') {
                p++;
                continue;
            }
            if (p < e && *p == ']') return p + 1;
            return NULL;
        }
    }
    if (*p == '{') {
        const char *q = jskip(p, e, 0);
        out->t = V_ERR; /* nested objects are not comparable */
        return q;
    }
    if (!strncmp(p, "true", 4)) {
        out->t = V_NUM;
        out->n = 1;
        return p + 4;
    }
    if (!strncmp(p, "false", 5)) {
        out->t = V_NUM;
        out->n = 0;
        return p + 5;
    }
    if (!strncmp(p, "null", 4)) {
        out->t = V_NULL;
        return p + 4;
    }
    char buf[64];
    size_t l = (size_t)(e - p) < sizeof(buf) - 1 ? (size_t)(e - p) : sizeof(buf) - 1;
    memcpy(buf, p, l);
    buf[l] = '\0';
    char *endp;
    double d = strtod(buf, &endp);
    if (endp == buf) return NULL;
    out->t = V_NUM;
    out->n = d;
    return p + (endp - buf);
}

static void vvalFree(vval *v) {
    for (int i = 0; i < v->nitems; i++) vvalFree(&v->items[i]);
    if (v->items) ValkeyModule_Free(v->items);
    v->items = NULL;
    v->nitems = 0;
}

static int jfield(const char *json, size_t len, const char *name, size_t nlen, vval *out) {
    const char *p = jws(json, json + len), *e = json + len;
    if (p >= e || *p != '{') return 0;
    p = jws(p + 1, e);
    if (p < e && *p == '}') return 0;
    for (;;) {
        p = jws(p, e);
        if (p >= e || *p != '"') return 0;
        const char *ks = p + 1, *kend = jskip(p, e, 0);
        if (!kend) return 0;
        size_t klen = (size_t)(kend - 1 - ks);
        p = jws(kend, e);
        if (p >= e || *p != ':') return 0;
        p++;
        if (klen == nlen && !memcmp(ks, name, nlen)) return jvalue(p, e, out) != NULL;
        p = jskip(p, e, 0);
        if (!p) return 0;
        p = jws(p, e);
        if (p < e && *p == ',') {
            p++;
            continue;
        }
        return 0;
    }
}

/* ---- evaluation ---- */

/* Decode escapes for comparison (only \" \\ \/ \n \t \r handled; others kept). */
static size_t unescape(const char *s, size_t l, char *out) {
    size_t o = 0;
    for (size_t i = 0; i < l; i++) {
        if (s[i] == '\\' && i + 1 < l) {
            char c = s[++i];
            out[o++] = c == 'n' ? '\n' : c == 't' ? '\t' : c == 'r' ? '\r' : c;
        } else {
            out[o++] = s[i];
        }
    }
    return o;
}

static int strEq(const vval *a, const vval *b) {
    char *x = ValkeyModule_Alloc(a->slen + 1), *y = ValkeyModule_Alloc(b->slen + 1);
    size_t xl = a->s_escaped ? unescape(a->s, a->slen, x) : (memcpy(x, a->s, a->slen), a->slen);
    size_t yl = b->s_escaped ? unescape(b->s, b->slen, y) : (memcpy(y, b->s, b->slen), b->slen);
    int r = xl == yl && !memcmp(x, y, xl);
    ValkeyModule_Free(x);
    ValkeyModule_Free(y);
    return r;
}

static int strCmp(const vval *a, const vval *b) {
    size_t l = a->slen < b->slen ? a->slen : b->slen;
    int c = memcmp(a->s, b->s, l);
    return c ? c : (a->slen < b->slen ? -1 : a->slen > b->slen);
}

static int valEq(const vval *a, const vval *b) {
    if (a->t != b->t) return 0;
    if (a->t == V_NUM) return a->n == b->n;
    if (a->t == V_STR) return strEq(a, b);
    if (a->t == V_NULL) return 1;
    return 0;
}

static vval eval(vnode *n, const char *json, size_t jlen);

static int truthy(const vval *v) {
    return (v->t == V_NUM && v->n != 0) || (v->t == V_STR && v->slen > 0) || (v->t == V_LIST && v->nitems > 0);
}

static vval num(double d) {
    vval v;
    memset(&v, 0, sizeof(v));
    v.t = V_NUM;
    v.n = d;
    return v;
}

static vval err(void) {
    vval v;
    memset(&v, 0, sizeof(v));
    v.t = V_ERR;
    return v;
}

static vval eval(vnode *n, const char *json, size_t jlen) {
    vval r;
    memset(&r, 0, sizeof(r));
    switch (n->t) {
    case N_NUM: return num(n->num);
    case N_NULL: r.t = V_NULL; return r;
    case N_STR:
        r.t = V_STR;
        r.s = n->s;
        r.slen = n->slen;
        r.s_escaped = memchr(n->s, '\\', n->slen) != NULL;
        return r;
    case N_FIELD:
        if (!json || !jfield(json, jlen, n->s, n->slen, &r)) return err();
        return r;
    case N_LIST:
        r.t = V_LIST;
        for (int i = 0; i < n->nitems; i++) {
            vval it = eval(n->items[i], json, jlen);
            if (it.t == V_ERR) {
                vvalFree(&r);
                return err();
            }
            r.items = ValkeyModule_Realloc(r.items, sizeof(vval) * (r.nitems + 1));
            r.items[r.nitems++] = it;
        }
        return r;
    case N_NOT: {
        vval a = eval(n->a, json, jlen);
        if (a.t == V_ERR) return a;
        int t = truthy(&a);
        vvalFree(&a);
        return num(!t);
    }
    case N_NEG: {
        vval a = eval(n->a, json, jlen);
        if (a.t != V_NUM) {
            vvalFree(&a);
            return err();
        }
        return num(-a.n);
    }
    case N_BIN: break;
    }
    if (n->op == OP_AND || n->op == OP_OR) {
        vval a = eval(n->a, json, jlen);
        if (a.t == V_ERR) return a;
        int ta = truthy(&a);
        vvalFree(&a);
        if (n->op == OP_AND && !ta) return num(0);
        if (n->op == OP_OR && ta) return num(1);
        vval b = eval(n->b, json, jlen);
        if (b.t == V_ERR) return b;
        int tb = truthy(&b);
        vvalFree(&b);
        return num(tb);
    }
    vval a = eval(n->a, json, jlen), b = eval(n->b, json, jlen);
    vval res = err();
    if (a.t == V_ERR || b.t == V_ERR) goto out;
    switch (n->op) {
    case OP_EQ: res = num(valEq(&a, &b)); break;
    case OP_NE: res = num(!valEq(&a, &b)); break;
    case OP_IN:
        if (b.t == V_LIST) {
            int found = 0;
            for (int i = 0; i < b.nitems && !found; i++) found = valEq(&a, &b.items[i]);
            res = num(found);
        } else if (a.t == V_STR && b.t == V_STR) {
            /* substring test */
            int found = 0;
            for (size_t i = 0; a.slen <= b.slen && i + a.slen <= b.slen && !found; i++) found = !memcmp(b.s + i, a.s, a.slen);
            res = num(found);
        }
        break;
    case OP_GT:
    case OP_LT:
    case OP_GE:
    case OP_LE: {
        int c;
        if (a.t == V_NUM && b.t == V_NUM) c = a.n < b.n ? -1 : a.n > b.n;
        else if (a.t == V_STR && b.t == V_STR) c = strCmp(&a, &b);
        else break;
        res = num(n->op == OP_GT ? c > 0 : n->op == OP_LT ? c < 0 : n->op == OP_GE ? c >= 0 : c <= 0);
        break;
    }
    default:
        if (a.t != V_NUM || b.t != V_NUM) break;
        switch (n->op) {
        case OP_ADD: res = num(a.n + b.n); break;
        case OP_SUB: res = num(a.n - b.n); break;
        case OP_MUL: res = num(a.n * b.n); break;
        case OP_DIV: res = b.n == 0 ? err() : num(a.n / b.n); break;
        case OP_MOD: res = b.n == 0 ? err() : num(fmod(a.n, b.n)); break;
        case OP_POW: res = num(pow(a.n, b.n)); break;
        }
    }
out:
    vvalFree(&a);
    vvalFree(&b);
    return res;
}

int vfMatch(vfExpr *e, const char *json, size_t len) {
    vval r = eval(e->root, json, len);
    int ok = r.t != V_ERR && truthy(&r);
    vvalFree(&r);
    return ok;
}
