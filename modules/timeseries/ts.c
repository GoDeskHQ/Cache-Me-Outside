/* TS.* time-series type.
 *
 * Command names follow the usual TS.* client API. Storage, compression,
 * and query execution are implemented in this module. See chunk.h.
 *
 * Copyright (c) 2026, Cache Me Outside contributors.
 * Licensed under the BSD 3-Clause License, the same terms as the server.
 * SPDX-License-Identifier: BSD-3-Clause
 */
#include "chunk.h"

#include "../src/valkeymodule.h"

#include <ctype.h>
#include <errno.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <strings.h>

static ValkeyModuleType *TsType;

int tsReplySamples(ValkeyModuleCtx *ctx, const tsSeries *s, int64_t from,
                   int64_t to, int reverse, int agg, int64_t bucket,
                   long long max_count, int filter_value, double vmin,
                   double vmax);

static char *dup_cstr(const char *p, size_t len) {
  char *s = malloc(len + 1);
  if (!s)
    return NULL;
  memcpy(s, p, len);
  s[len] = '\0';
  return s;
}

static int string_to_ll(const char *p, long long *out) {
  char *end;
  errno = 0;
  long long v = strtoll(p, &end, 10);
  if (errno || end == p || *end)
    return -1;
  *out = v;
  return 0;
}

static tsSeries *series_create(size_t chunk_size, int64_t retention,
                               int dup_policy) {
  tsSeries *s = calloc(1, sizeof(*s));
  if (!s)
    return NULL;
  if (chunk_size < TS_CHUNK_MIN_BYTES)
    chunk_size = TS_CHUNK_MIN_BYTES;
  if (chunk_size > TS_CHUNK_MAX_BYTES)
    chunk_size = TS_CHUNK_MAX_BYTES;
  s->chunk_size = chunk_size;
  s->retention_ms = retention;
  s->dup_policy = dup_policy;
  return s;
}

static void series_clear_chunks(tsSeries *s) {
  tsChunk *c = s->head;
  while (c) {
    tsChunk *next = c->next;
    tsChunkFree(c);
    c = next;
  }
  s->head = s->tail = NULL;
  s->total_samples = 0;
  s->has_sample = 0;
}

static void series_free(tsSeries *s) {
  if (!s)
    return;
  series_clear_chunks(s);
  for (int i = 0; i < s->nlabels; i++) {
    free(s->labels[i].key);
    free(s->labels[i].val);
  }
  free(s->labels);
  for (int i = 0; i < s->nrules; i++)
    free(s->rules[i].dest);
  free(s->rules);
  free(s->src_key);
  free(s->key);
  free(s);
}

static void series_set_key(tsSeries *s, const char *key, size_t len) {
  char *copy = dup_cstr(key, len);
  if (!copy)
    return;
  free(s->key);
  s->key = copy;
  s->key_len = len;
}

static int series_set_label(tsSeries *s, const char *key, const char *val) {
  for (int i = 0; i < s->nlabels; i++) {
    if (strcmp(s->labels[i].key, key) == 0) {
      char *copy = strdup(val);
      if (!copy)
        return -1;
      free(s->labels[i].val);
      s->labels[i].val = copy;
      return 0;
    }
  }
  tsLabel *grown =
      realloc(s->labels, sizeof(tsLabel) * (size_t)(s->nlabels + 1));
  if (!grown)
    return -1;
  s->labels = grown;
  s->labels[s->nlabels].key = strdup(key);
  s->labels[s->nlabels].val = strdup(val);
  if (!s->labels[s->nlabels].key || !s->labels[s->nlabels].val)
    return -1;
  s->nlabels++;
  return 0;
}

static int chunk_push_sample(tsSeries *s, int64_t ts, double value) {
  if (!s->tail) {
    s->head = s->tail = tsChunkCreate(s->chunk_size);
    if (!s->tail)
      return -1;
  }
  int rc = tsChunkAppend(s->tail, ts, value);
  if (rc == 1) {
    tsChunk *n = tsChunkCreate(s->chunk_size);
    if (!n)
      return -1;
    s->tail->next = n;
    s->tail = n;
    rc = tsChunkAppend(s->tail, ts, value);
  }
  if (rc != 0)
    return -1;
  s->total_samples++;
  s->last_ts = ts;
  s->last_value = value;
  s->has_sample = 1;
  return 0;
}

static int rebuild_from_samples(tsSeries *s, const tsSample *samples,
                                size_t n) {
  series_clear_chunks(s);
  for (size_t i = 0; i < n; i++) {
    if (chunk_push_sample(s, samples[i].ts, samples[i].value) != 0)
      return -1;
  }
  return 0;
}

typedef struct gather_state {
  tsSample *samples;
  size_t n;
  size_t cap;
  int error;
} gather_state;

static int gather_all(const tsSample *sample, void *ud) {
  gather_state *st = ud;
  if (st->n == st->cap) {
    size_t ncap = st->cap ? st->cap * 2 : 64;
    tsSample *grown = realloc(st->samples, sizeof(tsSample) * ncap);
    if (!grown) {
      st->error = 1;
      return -1;
    }
    st->samples = grown;
    st->cap = ncap;
  }
  st->samples[st->n++] = *sample;
  return 0;
}

static int load_all_samples(const tsSeries *s, tsSample **out, size_t *n) {
  gather_state st;
  memset(&st, 0, sizeof(st));
  if (tsSeriesVisit(s, gather_all, &st) != 0 || st.error) {
    free(st.samples);
    return -1;
  }
  *out = st.samples;
  *n = st.n;
  return 0;
}

static int trim_retention(tsSeries *s) {
  if (s->retention_ms <= 0 || !s->has_sample)
    return 0;
  int64_t cutoff = s->last_ts - s->retention_ms;
  int dropped_whole = 0;
  while (s->head && s->head->last_ts < cutoff) {
    tsChunk *dead = s->head;
    s->head = dead->next;
    if (s->total_samples >= dead->count)
      s->total_samples -= dead->count;
    else
      s->total_samples = 0;
    tsChunkFree(dead);
    dropped_whole = 1;
  }
  if (!s->head) {
    s->tail = NULL;
    s->has_sample = 0;
    s->total_samples = 0;
    return 0;
  }
  if (dropped_whole && s->head) {
    /* tail pointer is unchanged unless we dropped everything. */
  }
  if (s->head->first_ts < cutoff) {
    tsSample *samples = NULL;
    uint32_t n = 0;
    if (tsChunkDecode(s->head, &samples, &n) != 0)
      return -1;
    uint32_t keep = 0;
    for (uint32_t i = 0; i < n; i++) {
      if (samples[i].ts >= cutoff)
        samples[keep++] = samples[i];
    }
    uint32_t removed = n - keep;
    if (s->total_samples >= removed)
      s->total_samples -= removed;
    else
      s->total_samples = 0;
    if (tsChunkRecompress(s->head, samples, keep) != 0) {
      free(samples);
      return -1;
    }
    free(samples);
  }
  if (s->total_samples == 0)
    s->has_sample = 0;
  return 0;
}

static int rewrite_last_sample(tsSeries *s, double value) {
  if (!s->tail || s->tail->count == 0)
    return -1;
  tsSample *samples = NULL;
  uint32_t n = 0;
  if (tsChunkDecode(s->tail, &samples, &n) != 0 || n == 0) {
    free(samples);
    return -1;
  }
  samples[n - 1].value = value;
  int rc = tsChunkRecompress(s->tail, samples, n);
  free(samples);
  if (rc != 0)
    return -1;
  s->last_value = value;
  return 0;
}

/* 0 stored, 1 duplicate ignored (FIRST / IGNORE), 2 last sample updated,
 * -1 block, -2 older, -3 oom. */
static int series_add(tsSeries *s, int64_t ts, double value) {
  if (s->has_sample && ts < s->last_ts)
    return -2;
  if (s->has_sample && s->dup_policy == TS_DUP_LAST && !s->src_key &&
      (s->ignore_max_time > 0 || s->ignore_max_val > 0) &&
      ts - s->last_ts <= s->ignore_max_time &&
      fabs(value - s->last_value) <= s->ignore_max_val && !isnan(value) &&
      !isnan(s->last_value))
    return 1;
  if (s->has_sample && ts == s->last_ts) {
    double updated = value;
    if (s->dup_policy == TS_DUP_BLOCK)
      return -1;
    if (s->dup_policy == TS_DUP_FIRST)
      return 1;
    if (s->dup_policy == TS_DUP_MIN)
      updated = value < s->last_value ? value : s->last_value;
    else if (s->dup_policy == TS_DUP_MAX)
      updated = value > s->last_value ? value : s->last_value;
    else if (s->dup_policy == TS_DUP_SUM)
      updated = s->last_value + value;
    if (rewrite_last_sample(s, updated) != 0)
      return -3;
    return 2;
  }
  if (chunk_push_sample(s, ts, value) != 0)
    return -3;
  if (trim_retention(s) != 0)
    return -3;
  return 0;
}

static int series_delete_range(tsSeries *s, int64_t from, int64_t to,
                               long long *removed) {
  tsSample *samples = NULL;
  size_t n = 0;
  if (load_all_samples(s, &samples, &n) != 0)
    return -1;
  size_t keep = 0;
  long long gone = 0;
  for (size_t i = 0; i < n; i++) {
    if (samples[i].ts >= from && samples[i].ts <= to) {
      gone++;
      continue;
    }
    samples[keep++] = samples[i];
  }
  if (rebuild_from_samples(s, samples, keep) != 0) {
    free(samples);
    return -1;
  }
  free(samples);
  *removed = gone;
  return 0;
}

/* A label matcher. `val` holds one value, or a list "(a,b,...)" split into
 * vals[]. An empty value means "label absent" (=) or "label present" (!=). */
typedef struct tsFilter {
  char *expr;
  char *key;
  char *val;
  int negate;
  int nvals;
  char **vals;
} tsFilter;

static char *unquote(const char *p, size_t len) {
  if (len >= 2 && (p[0] == '"' || p[0] == '\'') && p[len - 1] == p[0])
    return dup_cstr(p + 1, len - 2);
  return dup_cstr(p, len);
}

static void free_filter(tsFilter *f) {
  free(f->key);
  free(f->val);
  for (int i = 0; i < f->nvals; i++)
    free(f->vals[i]);
  free(f->vals);
  memset(f, 0, sizeof(*f));
}

static int parse_filter(const char *expr, tsFilter *f) {
  memset(f, 0, sizeof(*f));
  const char *neq = strstr(expr, "!=");
  const char *eq = strchr(expr, '=');
  const char *v;
  if (neq && (!eq || neq < eq)) {
    f->negate = 1;
    f->key = dup_cstr(expr, (size_t)(neq - expr));
    v = neq + 2;
  } else if (eq && eq != expr) {
    f->key = dup_cstr(expr, (size_t)(eq - expr));
    v = eq + 1;
  } else {
    return -1;
  }
  size_t vl = strlen(v);
  if (vl >= 2 && v[0] == '(' && v[vl - 1] == ')') {
    const char *p = v + 1, *end = v + vl - 1;
    while (p <= end) {
      const char *comma = p;
      while (comma < end && *comma != ',')
        comma++;
      char **grown = realloc(f->vals, sizeof(char *) * (size_t)(f->nvals + 1));
      if (!grown) {
        free_filter(f);
        return -1;
      }
      f->vals = grown;
      f->vals[f->nvals++] = unquote(p, (size_t)(comma - p));
      p = comma + 1;
    }
    f->val = strdup("");
  } else {
    f->val = unquote(v, vl);
  }
  if (!f->key || !f->val || f->key[0] == '\0') {
    free_filter(f);
    return -1;
  }
  return 0;
}

static const char *label_get(const tsSeries *s, const char *key) {
  for (int i = 0; i < s->nlabels; i++)
    if (strcmp(s->labels[i].key, key) == 0)
      return s->labels[i].val;
  return NULL;
}

static int filter_hit(const tsSeries *s, const tsFilter *f) {
  const char *have = label_get(s, f->key);
  int match;
  if (f->nvals) {
    match = 0;
    for (int i = 0; have && i < f->nvals && !match; i++)
      match = strcmp(have, f->vals[i]) == 0;
  } else if (f->val[0] == '\0') {
    /* "l=" -> absent; "l!=" -> present (negated below). */
    match = have == NULL;
    return f->negate ? !match : match;
  } else {
    match = have && strcmp(have, f->val) == 0;
  }
  return f->negate ? !match : match;
}

static int filters_match(const tsSeries *s, const tsFilter *filters,
                         int nfilters) {
  for (int i = 0; i < nfilters; i++)
    if (!filter_hit(s, &filters[i]))
      return 0;
  return 1;
}

static void reply_labels(ValkeyModuleCtx *ctx, const tsSeries *s) {
  ValkeyModule_ReplyWithArray(ctx, s->nlabels);
  for (int i = 0; i < s->nlabels; i++) {
    ValkeyModule_ReplyWithArray(ctx, 2);
    ValkeyModule_ReplyWithCString(ctx, s->labels[i].key);
    ValkeyModule_ReplyWithCString(ctx, s->labels[i].val);
  }
}

static int parse_timestamp(ValkeyModuleCtx *ctx, ValkeyModuleString *arg,
                           int64_t *out, int allow_star) {
  size_t len = 0;
  const char *p = ValkeyModule_StringPtrLen(arg, &len);
  if (allow_star && len == 1 && p[0] == '*') {
    *out = (int64_t)ValkeyModule_Milliseconds();
    return 0;
  }
  if (len == 1 && p[0] == '-') {
    *out = INT64_MIN;
    return 0;
  }
  if (len == 1 && p[0] == '+') {
    *out = INT64_MAX;
    return 0;
  }
  long long v;
  if (ValkeyModule_StringToLongLong(arg, &v) != VALKEYMODULE_OK || v < 0) {
    ValkeyModule_ReplyWithError(ctx, "ERR invalid timestamp");
    return -1;
  }
  *out = (int64_t)v;
  return 0;
}

static int open_series(ValkeyModuleCtx *ctx, ValkeyModuleString *keyname,
                       tsSeries **out, ValkeyModuleKey **kout, int create,
                       int64_t retention, int dup_policy, size_t chunk_size) {
  ValkeyModuleKey *key = ValkeyModule_OpenKey(
      ctx, keyname, VALKEYMODULE_READ | VALKEYMODULE_WRITE);
  int type = ValkeyModule_KeyType(key);
  if (type != VALKEYMODULE_KEYTYPE_EMPTY &&
      ValkeyModule_ModuleTypeGetType(key) != TsType) {
    ValkeyModule_ReplyWithError(ctx, VALKEYMODULE_ERRORMSG_WRONGTYPE);
    return -1;
  }
  tsSeries *s = NULL;
  if (type == VALKEYMODULE_KEYTYPE_EMPTY) {
    if (!create) {
      *out = NULL;
      *kout = key;
      return 0;
    }
    s = series_create(chunk_size, retention, dup_policy);
    if (!s) {
      ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
      return -1;
    }
    size_t klen = 0;
    const char *k = ValkeyModule_StringPtrLen(keyname, &klen);
    series_set_key(s, k, klen);
    ValkeyModule_ModuleTypeSetValue(key, TsType, s);
  } else {
    s = ValkeyModule_ModuleTypeGetValue(key);
  }
  *out = s;
  *kout = key;
  return 0;
}

static int parse_create_options(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                                int argc, int start, int64_t *retention,
                                int *dup_policy, size_t *chunk_size,
                                int *labels_at) {
  *labels_at = -1;
  for (int i = start; i < argc; i++) {
    size_t len = 0;
    const char *tok = ValkeyModule_StringPtrLen(argv[i], &len);
    if (!strcasecmp(tok, "RETENTION")) {
      long long v;
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &v) != VALKEYMODULE_OK ||
          v < 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR invalid RETENTION");
        return -1;
      }
      *retention = (int64_t)v;
    } else if (!strcasecmp(tok, "DUPLICATE_POLICY") ||
               !strcasecmp(tok, "ON_DUPLICATE")) {
      if (i + 1 >= argc) {
        ValkeyModule_ReplyWithError(ctx, "ERR missing duplicate policy");
        return -1;
      }
      size_t plen = 0;
      const char *pol = ValkeyModule_StringPtrLen(argv[++i], &plen);
      int parsed = tsDupPolicyFromName(pol);
      if (parsed < 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR invalid duplicate policy");
        return -1;
      }
      *dup_policy = parsed;
    } else if (!strcasecmp(tok, "CHUNK_SIZE")) {
      long long v;
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &v) != VALKEYMODULE_OK ||
          v <= 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR invalid CHUNK_SIZE");
        return -1;
      }
      *chunk_size = (size_t)v;
    } else if (!strcasecmp(tok, "ENCODING")) {
      if (i + 1 >= argc) {
        ValkeyModule_ReplyWithError(ctx, "ERR missing ENCODING");
        return -1;
      }
      i++; /* Accepted for clients. Samples are always stored compressed. */
    } else if (!strcasecmp(tok, "LABELS")) {
      *labels_at = i + 1;
      if (((argc - *labels_at) % 2) != 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR LABELS requires key value pairs");
        return -1;
      }
      return 0;
    } else {
      ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
      return -1;
    }
  }
  return 0;
}

static int apply_labels(ValkeyModuleCtx *ctx, tsSeries *s,
                        ValkeyModuleString **argv, int begin, int end) {
  for (int i = begin; i + 1 < end; i += 2) {
    size_t klen = 0, vlen = 0;
    const char *k = ValkeyModule_StringPtrLen(argv[i], &klen);
    const char *v = ValkeyModule_StringPtrLen(argv[i + 1], &vlen);
    char *ks = dup_cstr(k, klen);
    char *vs = dup_cstr(v, vlen);
    if (!ks || !vs || series_set_label(s, ks, vs) != 0) {
      free(ks);
      free(vs);
      ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
      return -1;
    }
    free(ks);
    free(vs);
  }
  return 0;
}

/* ---- compaction rules ----
 * The open bucket of each rule accumulates samples; when a sample lands in a
 * later bucket the finished one is written to the destination (bucket start
 * timestamp). The open bucket is never written. */

static int64_t bucket_start(int64_t ts, int64_t bucket, int64_t align) {
  int64_t off = ts - align;
  int64_t q = off / bucket;
  if (off < 0 && off % bucket)
    q--;
  return align + q * bucket;
}

static tsSeries *open_existing(ValkeyModuleCtx *ctx, const char *name,
                               size_t len) {
  ValkeyModuleString *ks = ValkeyModule_CreateString(ctx, name, len);
  ValkeyModuleKey *k =
      ValkeyModule_OpenKey(ctx, ks, VALKEYMODULE_READ | VALKEYMODULE_WRITE);
  ValkeyModule_FreeString(ctx, ks);
  if (ValkeyModule_KeyType(k) != VALKEYMODULE_KEYTYPE_MODULE ||
      ValkeyModule_ModuleTypeGetType(k) != TsType) {
    ValkeyModule_CloseKey(k);
    return NULL;
  }
  tsSeries *s = ValkeyModule_ModuleTypeGetValue(k);
  ValkeyModule_CloseKey(k);
  return s;
}

/* Write (or overwrite) the compacted sample at ts in dest. */
static void dest_upsert(tsSeries *d, int64_t ts, double v) {
  if (d->has_sample && ts == d->last_ts) {
    rewrite_last_sample(d, v);
  } else if (!d->has_sample || ts > d->last_ts) {
    chunk_push_sample(d, ts, v);
    trim_retention(d);
  }
}

/* Recompute a rule's open bucket from the raw samples of the source. */
static void rule_rebuild(tsSeries *s, tsRule *r) {
  tsAccReset(&r->acc);
  tsSample *samples = NULL;
  size_t n = 0;
  if (load_all_samples(s, &samples, &n) != 0)
    return;
  for (size_t i = 0; i < n; i++)
    if (samples[i].ts >= r->cur && samples[i].ts < r->cur + r->bucket)
      tsAccAdd(&r->acc, samples[i].ts, samples[i].value);
  free(samples);
}

/* Called after a sample (ts, v) was stored in s. `updated` is set when the
 * last sample was changed in place (duplicate policy / INCRBY). */
static void apply_rules(ValkeyModuleCtx *ctx, tsSeries *s, int64_t ts,
                        double v, int updated) {
  for (int i = 0; i < s->nrules; i++) {
    tsRule *r = &s->rules[i];
    tsSeries *d = open_existing(ctx, r->dest, r->dest_len);
    if (!d) {
      /* Destination is gone: the rule goes with it. */
      free(r->dest);
      memmove(r, r + 1, sizeof(tsRule) * (size_t)(s->nrules - i - 1));
      s->nrules--;
      i--;
      continue;
    }
    int64_t b = bucket_start(ts, r->bucket, r->align);
    if (r->open && b > r->cur) {
      if (r->acc.count)
        dest_upsert(d, r->cur, tsAccValue(&r->acc, r->agg));
      tsAccReset(&r->acc);
      r->open = 0;
    }
    if (!r->open) {
      r->open = 1;
      r->cur = b;
      tsAccReset(&r->acc);
    }
    if (updated)
      rule_rebuild(s, r);
    else
      tsAccAdd(&r->acc, ts, v);
  }
}

static int TsCreate_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                            int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 2)
    return ValkeyModule_WrongArity(ctx);
  int64_t retention = 0;
  int dup_policy = TS_DUP_BLOCK;
  size_t chunk_size = TS_CHUNK_DEFAULT_BYTES;
  int labels_at = -1;
  if (parse_create_options(ctx, argv, argc, 2, &retention, &dup_policy,
                           &chunk_size, &labels_at) != 0)
    return VALKEYMODULE_OK;

  ValkeyModuleKey *key = ValkeyModule_OpenKey(
      ctx, argv[1], VALKEYMODULE_READ | VALKEYMODULE_WRITE);
  if (ValkeyModule_KeyType(key) != VALKEYMODULE_KEYTYPE_EMPTY) {
    return ValkeyModule_ReplyWithError(ctx, "ERR key already exists");
  }
  tsSeries *s = series_create(chunk_size, retention, dup_policy);
  if (!s)
    return ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
  size_t klen = 0;
  const char *k = ValkeyModule_StringPtrLen(argv[1], &klen);
  series_set_key(s, k, klen);
  if (labels_at >= 0 && apply_labels(ctx, s, argv, labels_at, argc) != 0) {
    series_free(s);
    return VALKEYMODULE_OK;
  }
  ValkeyModule_ModuleTypeSetValue(key, TsType, s);
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int add_one(ValkeyModuleCtx *ctx, ValkeyModuleString *keyname,
                   int64_t ts, double value, int create, int64_t retention,
                   int dup_policy, size_t chunk_size, int64_t *stored_ts) {
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, keyname, &s, &key, create, retention, dup_policy,
                  chunk_size) != 0)
    return -1;
  if (!s) {
    ValkeyModule_ReplyWithError(ctx, "ERR key does not exist");
    return -1;
  }
  /* Creation options on TS.ADD apply only when this command created the key.
   * An existing series keeps the policy it was created with. */
  int rc = series_add(s, ts, value);
  if (rc == -1) {
    ValkeyModule_ReplyWithError(ctx, "ERR duplicate sample");
    return -1;
  }
  if (rc == -2) {
    ValkeyModule_ReplyWithError(
        ctx, "ERR timestamp is older than the latest sample");
    return -1;
  }
  if (rc == -3) {
    ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
    return -1;
  }
  if (rc == 1) {
    /* Ignored: report the latest timestamp. */
    *stored_ts = s->last_ts;
    return 0;
  }
  apply_rules(ctx, s, ts, value, rc == 2);
  *stored_ts = ts;
  return 0;
}

static int TsAdd_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                         int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 4)
    return ValkeyModule_WrongArity(ctx);
  int64_t ts;
  if (parse_timestamp(ctx, argv[2], &ts, 1) != 0)
    return VALKEYMODULE_OK;
  if (ts < 0)
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid timestamp");
  double value;
  if (ValkeyModule_StringToDouble(argv[3], &value) != VALKEYMODULE_OK) {
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid value");
  }
  int64_t retention = 0;
  int dup_policy = TS_DUP_BLOCK;
  size_t chunk_size = TS_CHUNK_DEFAULT_BYTES;
  int labels_at = -1;
  if (argc > 4 &&
      parse_create_options(ctx, argv, argc, 4, &retention, &dup_policy,
                           &chunk_size, &labels_at) != 0)
    return VALKEYMODULE_OK;

  int64_t stored = 0;
  if (add_one(ctx, argv[1], ts, value, 1, retention, dup_policy, chunk_size,
              &stored) != 0)
    return VALKEYMODULE_OK;
  tsSeries *s = NULL;
  ValkeyModuleKey *key = ValkeyModule_OpenKey(
      ctx, argv[1], VALKEYMODULE_READ | VALKEYMODULE_WRITE);
  s = ValkeyModule_ModuleTypeGetValue(key);
  if (s && labels_at >= 0 && s->total_samples <= 1 &&
      apply_labels(ctx, s, argv, labels_at, argc) != 0)
    return VALKEYMODULE_OK;
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithLongLong(ctx, (long long)stored);
}

static int TsMadd_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                          int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 4 || ((argc - 1) % 3) != 0)
    return ValkeyModule_WrongArity(ctx);
  int n = (argc - 1) / 3;
  ValkeyModule_ReplyWithArray(ctx, n);
  for (int i = 0; i < n; i++) {
    int base = 1 + i * 3;
    int64_t ts = 0;
    size_t len = 0;
    const char *p = ValkeyModule_StringPtrLen(argv[base + 1], &len);
    int ts_ok = 1;
    if (len == 1 && p[0] == '*')
      ts = (int64_t)ValkeyModule_Milliseconds();
    else {
      long long v;
      if (ValkeyModule_StringToLongLong(argv[base + 1], &v) !=
              VALKEYMODULE_OK ||
          v < 0)
        ts_ok = 0;
      else
        ts = (int64_t)v;
    }
    double value;
    int val_ok =
        ValkeyModule_StringToDouble(argv[base + 2], &value) == VALKEYMODULE_OK;
    if (!ts_ok || !val_ok) {
      ValkeyModule_ReplyWithError(ctx, "ERR invalid timestamp or value");
      continue;
    }
    /* ReplyWithError inside an array element is not how the module API
     * reports a per-item error. Use a bulk error string instead. */
    ValkeyModuleKey *key = ValkeyModule_OpenKey(
        ctx, argv[base], VALKEYMODULE_READ | VALKEYMODULE_WRITE);
    int type = ValkeyModule_KeyType(key);
    if (type != VALKEYMODULE_KEYTYPE_EMPTY &&
        ValkeyModule_ModuleTypeGetType(key) != TsType) {
      ValkeyModule_ReplyWithSimpleString(ctx, "ERR wrong type");
      continue;
    }
    tsSeries *s = NULL;
    if (type == VALKEYMODULE_KEYTYPE_EMPTY) {
      s = series_create(TS_CHUNK_DEFAULT_BYTES, 0, TS_DUP_BLOCK);
      if (!s) {
        ValkeyModule_ReplyWithSimpleString(ctx, "ERR out of memory");
        continue;
      }
      size_t klen = 0;
      const char *k = ValkeyModule_StringPtrLen(argv[base], &klen);
      series_set_key(s, k, klen);
      ValkeyModule_ModuleTypeSetValue(key, TsType, s);
    } else {
      s = ValkeyModule_ModuleTypeGetValue(key);
    }
    int rc = series_add(s, ts, value);
    if (rc == 0 || rc == 2)
      apply_rules(ctx, s, ts, value, rc == 2);
    if (rc < 0) {
      const char *msg = rc == -2
                            ? "ERR timestamp is older than the latest sample"
                        : rc == -1 ? "ERR duplicate sample"
                                   : "ERR out of memory";
      ValkeyModule_ReplyWithSimpleString(ctx, msg);
      continue;
    }
    ValkeyModule_ReplyWithLongLong(ctx, (long long)ts);
  }
  ValkeyModule_ReplicateVerbatim(ctx);
  return VALKEYMODULE_OK;
}

static int TsGet_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                         int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 2)
    return ValkeyModule_WrongArity(ctx);
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, argv[1], &s, &key, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!s || !s->has_sample)
    return ValkeyModule_ReplyWithArray(ctx, 0);
  ValkeyModule_ReplyWithArray(ctx, 2);
  ValkeyModule_ReplyWithLongLong(ctx, (long long)s->last_ts);
  ValkeyModule_ReplyWithDouble(ctx, s->last_value);
  return VALKEYMODULE_OK;
}

static int parse_range_suffix(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                              int argc, int start, int *agg, int64_t *bucket,
                              long long *count, int *filter_value, double *vmin,
                              double *vmax) {
  *agg = TS_AGG_NONE;
  *bucket = 0;
  *count = -1;
  *filter_value = 0;
  for (int i = start; i < argc; i++) {
    const char *tok = ValkeyModule_StringPtrLen(argv[i], NULL);
    if (!strcasecmp(tok, "AGGREGATION")) {
      if (i + 2 >= argc) {
        ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        return -1;
      }
      *agg = tsAggFromName(ValkeyModule_StringPtrLen(argv[++i], NULL));
      long long b;
      if (*agg < 0 ||
          ValkeyModule_StringToLongLong(argv[++i], &b) != VALKEYMODULE_OK ||
          b <= 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR invalid AGGREGATION");
        return -1;
      }
      *bucket = (int64_t)b;
    } else if (!strcasecmp(tok, "COUNT")) {
      long long c;
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &c) != VALKEYMODULE_OK ||
          c < 0) {
        ValkeyModule_ReplyWithError(ctx, "ERR invalid COUNT");
        return -1;
      }
      *count = c;
    } else if (!strcasecmp(tok, "FILTER_BY_VALUE")) {
      if (i + 2 >= argc ||
          ValkeyModule_StringToDouble(argv[i + 1], vmin) != VALKEYMODULE_OK ||
          ValkeyModule_StringToDouble(argv[i + 2], vmax) != VALKEYMODULE_OK) {
        ValkeyModule_ReplyWithError(ctx, "ERR invalid FILTER_BY_VALUE");
        return -1;
      }
      i += 2;
      *filter_value = 1;
    } else {
      ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
      return -1;
    }
  }
  return 0;
}

static int range_command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                         int argc, int reverse) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 4)
    return ValkeyModule_WrongArity(ctx);
  int64_t from, to;
  if (parse_timestamp(ctx, argv[2], &from, 0) != 0)
    return VALKEYMODULE_OK;
  if (parse_timestamp(ctx, argv[3], &to, 0) != 0)
    return VALKEYMODULE_OK;
  if (from == INT64_MIN)
    from = 0;
  int agg, filter_value;
  int64_t bucket;
  long long count;
  double vmin, vmax;
  if (parse_range_suffix(ctx, argv, argc, 4, &agg, &bucket, &count,
                         &filter_value, &vmin, &vmax) != 0)
    return VALKEYMODULE_OK;
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, argv[1], &s, &key, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (tsReplySamples(ctx, s, from, to, reverse, agg, bucket, count,
                     filter_value, vmin, vmax) != 0) {
    return ValkeyModule_ReplyWithError(ctx, "ERR query failed");
  }
  return VALKEYMODULE_OK;
}

static int TsRange_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                           int argc) {
  return range_command(ctx, argv, argc, 0);
}

static int TsRevRange_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                              int argc) {
  return range_command(ctx, argv, argc, 1);
}

typedef struct mrange_hit {
  tsSeries *series;
  char *key;
} mrange_hit;

typedef struct mrange_scan {
  tsFilter *filters;
  int nfilters;
  mrange_hit *hits;
  int n;
  int cap;
} mrange_scan;

/* Called by ValkeyModule_Scan. The key object is owned by the scan when it
 * is passed in. A missing key is opened for this call only; AutoMemory on
 * the command context releases that handle. */
static void mrange_on_key(ValkeyModuleCtx *ctx, ValkeyModuleString *keyname,
                          ValkeyModuleKey *key, void *privdata) {
  mrange_scan *st = privdata;
  if (!key)
    key = ValkeyModule_OpenKey(ctx, keyname, VALKEYMODULE_READ);
  if (!key)
    return;
  if (ValkeyModule_KeyType(key) != VALKEYMODULE_KEYTYPE_MODULE ||
      ValkeyModule_ModuleTypeGetType(key) != TsType)
    return;
  tsSeries *s = ValkeyModule_ModuleTypeGetValue(key);
  if (!s || !filters_match(s, st->filters, st->nfilters))
    return;
  if (st->n == st->cap) {
    int ncap = st->cap ? st->cap * 2 : 8;
    mrange_hit *grown = realloc(st->hits, sizeof(*grown) * (size_t)ncap);
    if (!grown)
      return;
    st->hits = grown;
    st->cap = ncap;
  }
  size_t klen = 0;
  const char *k = ValkeyModule_StringPtrLen(keyname, &klen);
  st->hits[st->n].series = s;
  st->hits[st->n].key = dup_cstr(k, klen);
  st->n++;
}

static int TsMrange_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                            int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 4)
    return ValkeyModule_WrongArity(ctx);
  int64_t from, to;
  if (parse_timestamp(ctx, argv[1], &from, 0) != 0)
    return VALKEYMODULE_OK;
  if (parse_timestamp(ctx, argv[2], &to, 0) != 0)
    return VALKEYMODULE_OK;
  if (from < 0)
    from = 0;
  int withlabels = 0;
  int filter_at = -1;
  int agg = TS_AGG_NONE;
  int64_t bucket = 0;
  long long count = -1;
  for (int i = 3; i < argc; i++) {
    const char *tok = ValkeyModule_StringPtrLen(argv[i], NULL);
    if (!strcasecmp(tok, "WITHLABELS")) {
      withlabels = 1;
    } else if (!strcasecmp(tok, "FILTER")) {
      filter_at = i + 1;
      break;
    } else if (!strcasecmp(tok, "AGGREGATION")) {
      if (i + 2 >= argc)
        return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
      agg = tsAggFromName(ValkeyModule_StringPtrLen(argv[++i], NULL));
      long long b;
      if (agg < 0 ||
          ValkeyModule_StringToLongLong(argv[++i], &b) != VALKEYMODULE_OK ||
          b <= 0) {
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid AGGREGATION");
      }
      bucket = (int64_t)b;
    } else if (!strcasecmp(tok, "COUNT")) {
      long long c;
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &c) != VALKEYMODULE_OK ||
          c < 0) {
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid COUNT");
      }
      count = c;
    } else {
      return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    }
  }
  if (filter_at < 0 || filter_at >= argc)
    return ValkeyModule_ReplyWithError(ctx, "ERR FILTER is required");
  int nfilters = argc - filter_at;
  tsFilter *filters = calloc((size_t)nfilters, sizeof(tsFilter));
  if (!filters)
    return ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
  for (int i = 0; i < nfilters; i++) {
    if (parse_filter(ValkeyModule_StringPtrLen(argv[filter_at + i], NULL),
                     &filters[i]) != 0) {
      ValkeyModule_ReplyWithError(ctx, "ERR invalid filter");
      for (int j = 0; j < i; j++)
        free_filter(&filters[j]);
      free(filters);
      return VALKEYMODULE_OK;
    }
  }

  /* Scan the live keyspace. A side index would still point at values that
   * FLUSH / DEBUG RELOAD has unlinked but not freed yet (lazy free runs off
   * the main thread). */
  mrange_scan scan;
  memset(&scan, 0, sizeof(scan));
  scan.filters = filters;
  scan.nfilters = nfilters;
  ValkeyModuleScanCursor *cursor = ValkeyModule_ScanCursorCreate();
  while (ValkeyModule_Scan(ctx, cursor, mrange_on_key, &scan)) {
  }
  ValkeyModule_ScanCursorDestroy(cursor);

  ValkeyModule_ReplyWithArray(ctx, scan.n);
  for (int i = 0; i < scan.n; i++) {
    tsSeries *s = scan.hits[i].series;
    ValkeyModule_ReplyWithArray(ctx, 3);
    ValkeyModule_ReplyWithCString(ctx,
                                  scan.hits[i].key ? scan.hits[i].key : "");
    if (withlabels)
      reply_labels(ctx, s);
    else
      ValkeyModule_ReplyWithArray(ctx, 0);
    if (tsReplySamples(ctx, s, from, to, 0, agg, bucket, count, 0, 0, 0) != 0) {
      ValkeyModule_ReplyWithArray(ctx, 0);
    }
    free(scan.hits[i].key);
  }
  free(scan.hits);
  for (int i = 0; i < nfilters; i++)
    free_filter(&filters[i]);
  free(filters);
  return VALKEYMODULE_OK;
}

static int TsDel_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                         int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 4)
    return ValkeyModule_WrongArity(ctx);
  int64_t from, to;
  if (parse_timestamp(ctx, argv[2], &from, 0) != 0)
    return VALKEYMODULE_OK;
  if (parse_timestamp(ctx, argv[3], &to, 0) != 0)
    return VALKEYMODULE_OK;
  if (from < 0)
    from = 0;
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, argv[1], &s, &key, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!s)
    return ValkeyModule_ReplyWithLongLong(ctx, 0);
  long long removed = 0;
  if (series_delete_range(s, from, to, &removed) != 0)
    return ValkeyModule_ReplyWithError(ctx, "ERR delete failed");
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithLongLong(ctx, removed);
}

static int TsLabel_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                           int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 4)
    return ValkeyModule_WrongArity(ctx);
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, argv[1], &s, &key, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!s)
    return ValkeyModule_ReplyWithError(ctx, "ERR key does not exist");
  if (apply_labels(ctx, s, argv, 2, 4) != 0)
    return VALKEYMODULE_OK;
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

/* ---- TS.INCRBY / TS.DECRBY ---- */
static int incr_command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                        int argc, int sign) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 3)
    return ValkeyModule_WrongArity(ctx);
  double by;
  if (ValkeyModule_StringToDouble(argv[2], &by) != VALKEYMODULE_OK || isnan(by))
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid value");
  int64_t ts = (int64_t)ValkeyModule_Milliseconds();
  int has_ts = 0;
  /* Pull TIMESTAMP out; the rest are creation options. */
  ValkeyModuleString **opts = ValkeyModule_PoolAlloc(ctx, sizeof(*opts) * (size_t)argc);
  int nopts = 0;
  for (int i = 3; i < argc; i++) {
    const char *t = ValkeyModule_StringPtrLen(argv[i], NULL);
    if (!strcasecmp(t, "TIMESTAMP") && i + 1 < argc) {
      if (parse_timestamp(ctx, argv[++i], &ts, 1) != 0)
        return VALKEYMODULE_OK;
      has_ts = 1;
    } else if (!strcasecmp(t, "UNCOMPRESSED")) {
      continue;
    } else {
      opts[nopts++] = argv[i];
    }
  }
  (void)has_ts;
  int64_t retention = 0;
  int dup_policy = TS_DUP_BLOCK;
  size_t chunk_size = TS_CHUNK_DEFAULT_BYTES;
  int labels_at = -1;
  ValkeyModuleString **full = ValkeyModule_PoolAlloc(ctx, sizeof(*full) * (size_t)(nopts + 1));
  full[0] = argv[0];
  for (int i = 0; i < nopts; i++)
    full[i + 1] = opts[i];
  if (nopts && parse_create_options(ctx, full, nopts + 1, 1, &retention,
                                    &dup_policy, &chunk_size, &labels_at) != 0)
    return VALKEYMODULE_OK;
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  int existed = ValkeyModule_KeyType(ValkeyModule_OpenKey(ctx, argv[1], VALKEYMODULE_READ)) != VALKEYMODULE_KEYTYPE_EMPTY;
  if (open_series(ctx, argv[1], &s, &key, 1, retention, dup_policy,
                  chunk_size) != 0)
    return VALKEYMODULE_OK;
  if (!existed && labels_at >= 0 &&
      apply_labels(ctx, s, full, labels_at, nopts + 1) != 0)
    return VALKEYMODULE_OK;
  if (s->has_sample && ts < s->last_ts)
    return ValkeyModule_ReplyWithError(
        ctx, "TSDB: timestamp must be equal to or higher than the maximum "
             "existing timestamp");
  if (s->has_sample && isnan(s->last_value))
    return ValkeyModule_ReplyWithError(ctx, "ERR the last value is NaN");
  double base = s->has_sample ? s->last_value : 0;
  double nv = base + sign * by;
  int updated = 0;
  if (s->has_sample && ts == s->last_ts) {
    if (rewrite_last_sample(s, nv) != 0)
      return ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
    updated = 1;
  } else {
    if (chunk_push_sample(s, ts, nv) != 0 || trim_retention(s) != 0)
      return ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
  }
  apply_rules(ctx, s, ts, nv, updated);
  /* Replicate with the timestamp fixed so replicas store the same sample. */
  char tsbuf[32];
  snprintf(tsbuf, sizeof(tsbuf), "%lld", (long long)ts);
  ValkeyModuleString **rep = ValkeyModule_PoolAlloc(ctx, sizeof(*rep) * (size_t)(nopts + 5));
  int nrep = 0;
  rep[nrep++] = argv[1];
  rep[nrep++] = argv[2];
  rep[nrep++] = ValkeyModule_CreateString(ctx, "TIMESTAMP", 9);
  rep[nrep++] = ValkeyModule_CreateString(ctx, tsbuf, strlen(tsbuf));
  for (int i = 0; i < nopts; i++)
    rep[nrep++] = opts[i];
  ValkeyModule_Replicate(ctx, sign > 0 ? "TS.INCRBY" : "TS.DECRBY", "v", rep,
                         (size_t)nrep);
  return ValkeyModule_ReplyWithLongLong(ctx, (long long)ts);
}

static int TsIncrBy_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                            int argc) {
  return incr_command(ctx, argv, argc, 1);
}

static int TsDecrBy_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                            int argc) {
  return incr_command(ctx, argv, argc, -1);
}

static void clear_labels(tsSeries *s) {
  for (int i = 0; i < s->nlabels; i++) {
    free(s->labels[i].key);
    free(s->labels[i].val);
  }
  free(s->labels);
  s->labels = NULL;
  s->nlabels = 0;
}

/* Parse "IGNORE maxTimeDiff maxValDiff" at argv[i]; returns 0 ok. */
static int parse_ignore(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                        int argc, int i, int64_t *t, double *v) {
  long long tl;
  if (i + 2 >= argc ||
      ValkeyModule_StringToLongLong(argv[i + 1], &tl) != VALKEYMODULE_OK ||
      tl < 0 ||
      ValkeyModule_StringToDouble(argv[i + 2], v) != VALKEYMODULE_OK ||
      *v < 0) {
    ValkeyModule_ReplyWithError(ctx, "ERR invalid IGNORE");
    return -1;
  }
  *t = (int64_t)tl;
  return 0;
}

/* ---- TS.ALTER key [RETENTION] [CHUNK_SIZE] [DUPLICATE_POLICY] [IGNORE t v] [LABELS ...] ---- */
static int TsAlter_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                           int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 2)
    return ValkeyModule_WrongArity(ctx);
  int64_t retention = -1, ig_t = -1;
  double ig_v = 0;
  int dup = -1, labels_at = -1;
  long long chunk = -1;
  for (int i = 2; i < argc; i++) {
    const char *t = ValkeyModule_StringPtrLen(argv[i], NULL);
    if (!strcasecmp(t, "RETENTION")) {
      long long v;
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &v) != VALKEYMODULE_OK ||
          v < 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid RETENTION");
      retention = v;
    } else if (!strcasecmp(t, "CHUNK_SIZE")) {
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &chunk) != VALKEYMODULE_OK ||
          chunk <= 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid CHUNK_SIZE");
    } else if (!strcasecmp(t, "DUPLICATE_POLICY")) {
      if (i + 1 >= argc ||
          (dup = tsDupPolicyFromName(
               ValkeyModule_StringPtrLen(argv[++i], NULL))) < 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid duplicate policy");
    } else if (!strcasecmp(t, "IGNORE")) {
      if (parse_ignore(ctx, argv, argc, i, &ig_t, &ig_v) != 0)
        return VALKEYMODULE_OK;
      i += 2;
    } else if (!strcasecmp(t, "LABELS")) {
      labels_at = i + 1;
      if ((argc - labels_at) % 2)
        return ValkeyModule_ReplyWithError(ctx,
                                           "ERR LABELS requires key value pairs");
      break;
    } else {
      return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    }
  }
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, argv[1], &s, &key, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!s)
    return ValkeyModule_ReplyWithError(ctx, "ERR key does not exist");
  if (retention >= 0) {
    s->retention_ms = retention;
    trim_retention(s);
  }
  if (chunk > 0) {
    size_t c = (size_t)chunk;
    s->chunk_size = c < TS_CHUNK_MIN_BYTES   ? TS_CHUNK_MIN_BYTES
                    : c > TS_CHUNK_MAX_BYTES ? TS_CHUNK_MAX_BYTES
                                             : c;
  }
  if (dup >= 0)
    s->dup_policy = dup;
  if (ig_t >= 0) {
    s->ignore_max_time = ig_t;
    s->ignore_max_val = ig_v;
  }
  if (labels_at >= 0) {
    clear_labels(s);
    if (apply_labels(ctx, s, argv, labels_at, argc) != 0)
      return VALKEYMODULE_OK;
  }
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

/* ---- TS.INFO key [DEBUG] ---- */
static int TsInfo_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                          int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 2 && argc != 3)
    return ValkeyModule_WrongArity(ctx);
  int debug = argc == 3;
  if (debug && strcasecmp(ValkeyModule_StringPtrLen(argv[2], NULL), "DEBUG"))
    return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
  tsSeries *s = NULL;
  ValkeyModuleKey *key = NULL;
  if (open_series(ctx, argv[1], &s, &key, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!s)
    return ValkeyModule_ReplyWithError(ctx, "ERR key does not exist");
  long long chunks = 0;
  for (tsChunk *c = s->head; c; c = c->next)
    chunks++;
  ValkeyModule_ReplyWithMap(ctx, debug ? 16 : 14);
  ValkeyModule_ReplyWithSimpleString(ctx, "totalSamples");
  ValkeyModule_ReplyWithLongLong(ctx, (long long)s->total_samples);
  ValkeyModule_ReplyWithSimpleString(ctx, "memoryUsage");
  ValkeyModule_ReplyWithLongLong(ctx, (long long)tsSeriesStorageBytes(s));
  ValkeyModule_ReplyWithSimpleString(ctx, "firstTimestamp");
  ValkeyModule_ReplyWithLongLong(ctx, s->has_sample && s->head ? (long long)s->head->first_ts : 0);
  ValkeyModule_ReplyWithSimpleString(ctx, "lastTimestamp");
  ValkeyModule_ReplyWithLongLong(ctx, s->has_sample ? (long long)s->last_ts : 0);
  ValkeyModule_ReplyWithSimpleString(ctx, "retentionTime");
  ValkeyModule_ReplyWithLongLong(ctx, (long long)s->retention_ms);
  ValkeyModule_ReplyWithSimpleString(ctx, "chunkCount");
  ValkeyModule_ReplyWithLongLong(ctx, chunks);
  ValkeyModule_ReplyWithSimpleString(ctx, "chunkSize");
  ValkeyModule_ReplyWithLongLong(ctx, (long long)s->chunk_size);
  ValkeyModule_ReplyWithSimpleString(ctx, "chunkType");
  ValkeyModule_ReplyWithSimpleString(ctx, "compressed");
  ValkeyModule_ReplyWithSimpleString(ctx, "duplicatePolicy");
  char pol[16];
  snprintf(pol, sizeof(pol), "%s", tsDupPolicyName(s->dup_policy));
  for (char *p = pol; *p; p++)
    *p = (char)tolower((unsigned char)*p);
  ValkeyModule_ReplyWithSimpleString(ctx, pol);
  ValkeyModule_ReplyWithSimpleString(ctx, "labels");
  reply_labels(ctx, s);
  ValkeyModule_ReplyWithSimpleString(ctx, "sourceKey");
  if (s->src_key)
    ValkeyModule_ReplyWithStringBuffer(ctx, s->src_key, s->src_len);
  else
    ValkeyModule_ReplyWithNull(ctx);
  ValkeyModule_ReplyWithSimpleString(ctx, "rules");
  ValkeyModule_ReplyWithArray(ctx, s->nrules);
  for (int i = 0; i < s->nrules; i++) {
    char agg[16];
    snprintf(agg, sizeof(agg), "%s", tsAggName(s->rules[i].agg));
    for (char *p = agg; *p; p++)
      *p = (char)toupper((unsigned char)*p);
    ValkeyModule_ReplyWithArray(ctx, 4);
    ValkeyModule_ReplyWithStringBuffer(ctx, s->rules[i].dest, s->rules[i].dest_len);
    ValkeyModule_ReplyWithLongLong(ctx, (long long)s->rules[i].bucket);
    ValkeyModule_ReplyWithSimpleString(ctx, agg);
    ValkeyModule_ReplyWithLongLong(ctx, (long long)s->rules[i].align);
  }
  ValkeyModule_ReplyWithSimpleString(ctx, "ignoreMaxTimeDiff");
  ValkeyModule_ReplyWithLongLong(ctx, (long long)s->ignore_max_time);
  ValkeyModule_ReplyWithSimpleString(ctx, "ignoreMaxValDiff");
  ValkeyModule_ReplyWithDouble(ctx, s->ignore_max_val);
  if (debug) {
    ValkeyModule_ReplyWithSimpleString(ctx, "keySelfName");
    ValkeyModule_ReplyWithString(ctx, argv[1]);
    ValkeyModule_ReplyWithSimpleString(ctx, "Chunks");
    ValkeyModule_ReplyWithArray(ctx, chunks);
    for (tsChunk *c = s->head; c; c = c->next) {
      ValkeyModule_ReplyWithMap(ctx, 5);
      ValkeyModule_ReplyWithSimpleString(ctx, "startTimestamp");
      ValkeyModule_ReplyWithLongLong(ctx, c->count ? (long long)c->first_ts : -1);
      ValkeyModule_ReplyWithSimpleString(ctx, "endTimestamp");
      ValkeyModule_ReplyWithLongLong(ctx, c->count ? (long long)c->last_ts : -1);
      ValkeyModule_ReplyWithSimpleString(ctx, "samples");
      ValkeyModule_ReplyWithLongLong(ctx, c->count);
      ValkeyModule_ReplyWithSimpleString(ctx, "size");
      ValkeyModule_ReplyWithLongLong(ctx, (long long)tsChunkBytes(c));
      ValkeyModule_ReplyWithSimpleString(ctx, "bytesPerSample");
      ValkeyModule_ReplyWithDouble(ctx, c->count ? (double)tsChunkBytes(c) / c->count : INFINITY);
    }
  }
  return VALKEYMODULE_OK;
}

/* ---- TS.CREATERULE / TS.DELETERULE ---- */
static int TsCreateRule_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                                int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 6 && argc != 7)
    return ValkeyModule_WrongArity(ctx);
  if (strcasecmp(ValkeyModule_StringPtrLen(argv[3], NULL), "AGGREGATION"))
    return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
  int agg = tsAggFromName(ValkeyModule_StringPtrLen(argv[4], NULL));
  long long bucket, align = 0;
  if (agg <= 0 ||
      ValkeyModule_StringToLongLong(argv[5], &bucket) != VALKEYMODULE_OK ||
      bucket <= 0)
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid AGGREGATION");
  if (argc == 7 &&
      ValkeyModule_StringToLongLong(argv[6], &align) != VALKEYMODULE_OK)
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid alignTimestamp");
  size_t sl, dl;
  const char *sn = ValkeyModule_StringPtrLen(argv[1], &sl);
  const char *dn = ValkeyModule_StringPtrLen(argv[2], &dl);
  if (sl == dl && !memcmp(sn, dn, sl))
    return ValkeyModule_ReplyWithError(
        ctx, "TSDB: the source key and destination key should be different");
  tsSeries *src = NULL, *dst = NULL;
  ValkeyModuleKey *k1 = NULL, *k2 = NULL;
  if (open_series(ctx, argv[1], &src, &k1, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (open_series(ctx, argv[2], &dst, &k2, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!src || !dst)
    return ValkeyModule_ReplyWithError(ctx, "TSDB: the key does not exist");
  if (src->src_key)
    return ValkeyModule_ReplyWithError(
        ctx, "TSDB: the source key is already a destination of a compaction rule");
  if (dst->src_key || dst->nrules)
    return ValkeyModule_ReplyWithError(
        ctx, "TSDB: the destination key already has a src rule or is a source of rules");
  tsRule *grown = realloc(src->rules, sizeof(tsRule) * (size_t)(src->nrules + 1));
  if (!grown)
    return ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
  src->rules = grown;
  tsRule *r = &src->rules[src->nrules++];
  memset(r, 0, sizeof(*r));
  r->dest = dup_cstr(dn, dl);
  r->dest_len = dl;
  r->agg = agg;
  r->bucket = bucket;
  r->align = align;
  free(dst->src_key);
  dst->src_key = dup_cstr(sn, sl);
  dst->src_len = sl;
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int TsDeleteRule_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                                int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 3)
    return ValkeyModule_WrongArity(ctx);
  tsSeries *src = NULL;
  ValkeyModuleKey *k1 = NULL;
  if (open_series(ctx, argv[1], &src, &k1, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  size_t dl;
  const char *dn = ValkeyModule_StringPtrLen(argv[2], &dl);
  for (int i = 0; src && i < src->nrules; i++) {
    if (src->rules[i].dest_len == dl && !memcmp(src->rules[i].dest, dn, dl)) {
      free(src->rules[i].dest);
      memmove(&src->rules[i], &src->rules[i + 1],
              sizeof(tsRule) * (size_t)(src->nrules - i - 1));
      src->nrules--;
      tsSeries *dst = open_existing(ctx, dn, dl);
      if (dst) {
        free(dst->src_key);
        dst->src_key = NULL;
        dst->src_len = 0;
      }
      ValkeyModule_ReplicateVerbatim(ctx);
      return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
    }
  }
  return ValkeyModule_ReplyWithError(ctx, "TSDB: compaction rule does not exist");
}

/* ---- multi-series queries ---- */

static int compile_filters(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                           int from, int to, tsFilter **out) {
  int n = to - from;
  if (n <= 0) {
    ValkeyModule_ReplyWithError(ctx, "ERR FILTER is required");
    return -1;
  }
  tsFilter *f = calloc((size_t)n, sizeof(tsFilter));
  if (!f) {
    ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
    return -1;
  }
  for (int i = 0; i < n; i++) {
    if (parse_filter(ValkeyModule_StringPtrLen(argv[from + i], NULL), &f[i]) != 0) {
      for (int j = 0; j < i; j++)
        free_filter(&f[j]);
      free(f);
      ValkeyModule_ReplyWithError(ctx, "ERR invalid filter");
      return -1;
    }
  }
  *out = f;
  return n;
}

static void free_filters(tsFilter *f, int n) {
  for (int i = 0; i < n; i++)
    free_filter(&f[i]);
  free(f);
}

static int cmp_hit_key(const void *a, const void *b) {
  const mrange_hit *x = a, *y = b;
  return strcmp(x->key ? x->key : "", y->key ? y->key : "");
}

static void scan_matches(ValkeyModuleCtx *ctx, tsFilter *f, int nf,
                         mrange_scan *scan) {
  memset(scan, 0, sizeof(*scan));
  scan->filters = f;
  scan->nfilters = nf;
  ValkeyModuleScanCursor *cursor = ValkeyModule_ScanCursorCreate();
  while (ValkeyModule_Scan(ctx, cursor, mrange_on_key, scan)) {
  }
  ValkeyModule_ScanCursorDestroy(cursor);
  qsort(scan->hits, (size_t)scan->n, sizeof(mrange_hit), cmp_hit_key);
}

static void free_scan(mrange_scan *scan) {
  for (int i = 0; i < scan->n; i++)
    free(scan->hits[i].key);
  free(scan->hits);
}

/* Labels reply: none, all (WITHLABELS) or selected (nil when missing). */
static void reply_labels_sel(ValkeyModuleCtx *ctx, const tsSeries *s,
                             int withlabels, ValkeyModuleString **sel,
                             int nsel) {
  if (withlabels) {
    reply_labels(ctx, s);
  } else if (nsel) {
    ValkeyModule_ReplyWithArray(ctx, nsel);
    for (int i = 0; i < nsel; i++) {
      const char *name = ValkeyModule_StringPtrLen(sel[i], NULL);
      const char *v = label_get(s, name);
      ValkeyModule_ReplyWithArray(ctx, 2);
      ValkeyModule_ReplyWithString(ctx, sel[i]);
      if (v)
        ValkeyModule_ReplyWithCString(ctx, v);
      else
        ValkeyModule_ReplyWithNull(ctx);
    }
  } else {
    ValkeyModule_ReplyWithArray(ctx, 0);
  }
}

/* TS.QUERYINDEX filter... */
static int TsQueryIndex_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                                int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 2)
    return ValkeyModule_WrongArity(ctx);
  tsFilter *f;
  int nf = compile_filters(ctx, argv, 1, argc, &f);
  if (nf < 0)
    return VALKEYMODULE_OK;
  mrange_scan scan;
  scan_matches(ctx, f, nf, &scan);
  ValkeyModule_ReplyWithArray(ctx, scan.n);
  for (int i = 0; i < scan.n; i++)
    ValkeyModule_ReplyWithCString(ctx, scan.hits[i].key ? scan.hits[i].key : "");
  free_scan(&scan);
  free_filters(f, nf);
  return VALKEYMODULE_OK;
}

/* TS.MGET [LATEST] [WITHLABELS | SELECTED_LABELS l...] FILTER expr... */
static int TsMget_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                          int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 3)
    return ValkeyModule_WrongArity(ctx);
  int withlabels = 0, sel_at = -1, nsel = 0, filter_at = -1;
  for (int i = 1; i < argc; i++) {
    const char *t = ValkeyModule_StringPtrLen(argv[i], NULL);
    if (!strcasecmp(t, "LATEST")) {
      continue;
    } else if (!strcasecmp(t, "WITHLABELS")) {
      withlabels = 1;
    } else if (!strcasecmp(t, "SELECTED_LABELS")) {
      sel_at = i + 1;
      while (i + 1 < argc &&
             strcasecmp(ValkeyModule_StringPtrLen(argv[i + 1], NULL), "FILTER")) {
        i++;
        nsel++;
      }
    } else if (!strcasecmp(t, "FILTER")) {
      filter_at = i + 1;
      break;
    } else {
      return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    }
  }
  if (withlabels && nsel)
    return ValkeyModule_ReplyWithError(
        ctx, "ERR WITHLABELS and SELECTED_LABELS are mutually exclusive");
  if (filter_at < 0)
    return ValkeyModule_ReplyWithError(ctx, "ERR FILTER is required");
  tsFilter *f;
  int nf = compile_filters(ctx, argv, filter_at, argc, &f);
  if (nf < 0)
    return VALKEYMODULE_OK;
  mrange_scan scan;
  scan_matches(ctx, f, nf, &scan);
  ValkeyModule_ReplyWithArray(ctx, scan.n);
  for (int i = 0; i < scan.n; i++) {
    tsSeries *s = scan.hits[i].series;
    ValkeyModule_ReplyWithArray(ctx, 3);
    ValkeyModule_ReplyWithCString(ctx, scan.hits[i].key ? scan.hits[i].key : "");
    reply_labels_sel(ctx, s, withlabels, sel_at >= 0 ? &argv[sel_at] : NULL, nsel);
    if (s->has_sample) {
      ValkeyModule_ReplyWithArray(ctx, 2);
      ValkeyModule_ReplyWithLongLong(ctx, (long long)s->last_ts);
      ValkeyModule_ReplyWithDouble(ctx, s->last_value);
    } else {
      ValkeyModule_ReplyWithArray(ctx, 0);
    }
  }
  free_scan(&scan);
  free_filters(f, nf);
  return VALKEYMODULE_OK;
}

/* Options shared by TS.MRANGE / TS.MREVRANGE. */
typedef struct mq_opts {
  int64_t from, to;
  int reverse;
  int withlabels;
  ValkeyModuleString **sel;
  int nsel;
  long long count;
  int filter_value;
  double vmin, vmax;
  int64_t *ts_filter;
  int nts;
  int agg;
  int64_t bucket, align;
  int bucket_ts; /* 0 start, 1 end, 2 mid */
  int empty;
  int groupby;
  const char *group_label;
  int reducer;
} mq_opts;

static int cmp_i64(const void *a, const void *b) {
  int64_t x = *(const int64_t *)a, y = *(const int64_t *)b;
  return x < y ? -1 : x > y;
}

/* Samples of one series after filtering and aggregation (oldest first). */
static tsSample *mq_samples(const tsSeries *s, const mq_opts *o, size_t *n) {
  tsSample *all = NULL;
  size_t na = 0;
  *n = 0;
  if (load_all_samples(s, &all, &na) != 0)
    return NULL;
  size_t k = 0;
  for (size_t i = 0; i < na; i++) {
    tsSample x = all[i];
    if (x.ts < o->from || x.ts > o->to)
      continue;
    if (o->filter_value && (x.value < o->vmin || x.value > o->vmax))
      continue;
    if (o->nts && !bsearch(&x.ts, o->ts_filter, (size_t)o->nts, sizeof(int64_t), cmp_i64))
      continue;
    all[k++] = x;
  }
  if (o->agg == TS_AGG_NONE) {
    *n = k;
    return all;
  }
  /* Aggregate with alignment by shifting timestamps. */
  for (size_t i = 0; i < k; i++)
    all[i].ts -= o->align;
  tsSample *agg = NULL;
  size_t ng = 0;
  if (tsAggregate(all, k, o->agg, o->bucket, &agg, &ng) != 0) {
    free(all);
    return NULL;
  }
  free(all);
  /* EMPTY: fill missing buckets between the first and last bucket. */
  if (o->empty && ng > 1) {
    size_t span = (size_t)((agg[ng - 1].ts - agg[0].ts) / o->bucket) + 1;
    tsSample *full = malloc(sizeof(tsSample) * span);
    if (full) {
      size_t j = 0;
      double last = NAN;
      for (size_t b = 0; b < span; b++) {
        int64_t t = agg[0].ts + (int64_t)b * o->bucket;
        if (j < ng && agg[j].ts == t) {
          full[b] = agg[j++];
          last = full[b].value;
        } else {
          full[b].ts = t;
          full[b].value = (o->agg == TS_AGG_SUM || o->agg == TS_AGG_COUNT) ? 0
                          : o->agg == TS_AGG_LAST                        ? last
                                                                         : NAN;
        }
      }
      free(agg);
      agg = full;
      ng = span;
    }
  }
  for (size_t i = 0; i < ng; i++) {
    agg[i].ts += o->align;
    if (o->bucket_ts == 1)
      agg[i].ts += o->bucket;
    else if (o->bucket_ts == 2)
      agg[i].ts += o->bucket / 2;
  }
  *n = ng;
  return agg;
}

static void mq_reply_samples(ValkeyModuleCtx *ctx, tsSample *v, size_t n,
                             const mq_opts *o) {
  size_t m = n;
  if (o->count >= 0 && (size_t)o->count < m)
    m = (size_t)o->count;
  ValkeyModule_ReplyWithArray(ctx, (long)m);
  for (size_t i = 0; i < m; i++) {
    tsSample *x = o->reverse ? &v[n - 1 - i] : &v[i];
    ValkeyModule_ReplyWithArray(ctx, 2);
    ValkeyModule_ReplyWithLongLong(ctx, (long long)x->ts);
    ValkeyModule_ReplyWithDouble(ctx, x->value);
  }
}

/* Combine aligned samples of several series with a reducer. */
static tsSample *mq_reduce(tsSample **sets, size_t *ns, int nsets, int reducer,
                           size_t *out_n) {
  size_t total = 0;
  for (int i = 0; i < nsets; i++)
    total += ns[i];
  tsSample *all = malloc(sizeof(tsSample) * (total ? total : 1));
  size_t k = 0;
  for (int i = 0; i < nsets; i++)
    for (size_t j = 0; j < ns[i]; j++)
      all[k++] = sets[i][j];
  /* sort by timestamp (stable enough for reduction) */
  for (size_t i = 1; i < k; i++) {
    tsSample x = all[i];
    size_t j = i;
    while (j > 0 && all[j - 1].ts > x.ts) {
      all[j] = all[j - 1];
      j--;
    }
    all[j] = x;
  }
  tsSample *out = malloc(sizeof(tsSample) * (k ? k : 1));
  size_t m = 0;
  for (size_t i = 0; i < k;) {
    tsAcc a;
    tsAccReset(&a);
    size_t j = i;
    while (j < k && all[j].ts == all[i].ts) {
      tsAccAdd(&a, all[i].ts, all[j].value);
      j++;
    }
    out[m].ts = all[i].ts;
    out[m].value = tsAccValue(&a, reducer);
    m++;
    i = j;
  }
  free(all);
  *out_n = m;
  return out;
}

static int mrange_generic(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                          int argc, int reverse) {
  ValkeyModule_AutoMemory(ctx);
  if (argc < 4)
    return ValkeyModule_WrongArity(ctx);
  mq_opts o;
  memset(&o, 0, sizeof(o));
  o.reverse = reverse;
  o.count = -1;
  if (parse_timestamp(ctx, argv[1], &o.from, 0) != 0 ||
      parse_timestamp(ctx, argv[2], &o.to, 0) != 0)
    return VALKEYMODULE_OK;
  if (o.from < 0)
    o.from = 0;
  int filter_at = -1, filter_end = argc;
  const char *align_tok = NULL;
  for (int i = 3; i < argc; i++) {
    const char *t = ValkeyModule_StringPtrLen(argv[i], NULL);
    if (!strcasecmp(t, "LATEST")) {
      continue;
    } else if (!strcasecmp(t, "WITHLABELS")) {
      o.withlabels = 1;
    } else if (!strcasecmp(t, "SELECTED_LABELS")) {
      o.sel = &argv[i + 1];
      while (i + 1 < argc) {
        const char *n = ValkeyModule_StringPtrLen(argv[i + 1], NULL);
        if (!strcasecmp(n, "FILTER") || !strcasecmp(n, "COUNT") ||
            !strcasecmp(n, "AGGREGATION") || !strcasecmp(n, "ALIGN") ||
            !strcasecmp(n, "FILTER_BY_TS") || !strcasecmp(n, "FILTER_BY_VALUE"))
          break;
        i++;
        o.nsel++;
      }
    } else if (!strcasecmp(t, "COUNT")) {
      if (i + 1 >= argc ||
          ValkeyModule_StringToLongLong(argv[++i], &o.count) != VALKEYMODULE_OK ||
          o.count < 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid COUNT");
    } else if (!strcasecmp(t, "FILTER_BY_VALUE")) {
      if (i + 2 >= argc ||
          ValkeyModule_StringToDouble(argv[i + 1], &o.vmin) != VALKEYMODULE_OK ||
          ValkeyModule_StringToDouble(argv[i + 2], &o.vmax) != VALKEYMODULE_OK)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid FILTER_BY_VALUE");
      o.filter_value = 1;
      i += 2;
    } else if (!strcasecmp(t, "FILTER_BY_TS")) {
      o.ts_filter = ValkeyModule_PoolAlloc(ctx, sizeof(int64_t) * (size_t)argc);
      while (i + 1 < argc) {
        long long v;
        if (ValkeyModule_StringToLongLong(argv[i + 1], &v) != VALKEYMODULE_OK)
          break;
        o.ts_filter[o.nts++] = v;
        i++;
      }
      if (!o.nts)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid FILTER_BY_TS");
      qsort(o.ts_filter, (size_t)o.nts, sizeof(int64_t), cmp_i64);
    } else if (!strcasecmp(t, "ALIGN")) {
      if (i + 1 >= argc)
        return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
      align_tok = ValkeyModule_StringPtrLen(argv[++i], NULL);
    } else if (!strcasecmp(t, "AGGREGATION")) {
      if (i + 2 >= argc)
        return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
      o.agg = tsAggFromName(ValkeyModule_StringPtrLen(argv[++i], NULL));
      long long b;
      if (o.agg <= 0 ||
          ValkeyModule_StringToLongLong(argv[++i], &b) != VALKEYMODULE_OK ||
          b <= 0)
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid AGGREGATION");
      o.bucket = b;
    } else if (!strcasecmp(t, "BUCKETTIMESTAMP")) {
      if (i + 1 >= argc)
        return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
      const char *bt = ValkeyModule_StringPtrLen(argv[++i], NULL);
      if (!strcmp(bt, "-") || !strcasecmp(bt, "start"))
        o.bucket_ts = 0;
      else if (!strcmp(bt, "+") || !strcasecmp(bt, "end"))
        o.bucket_ts = 1;
      else if (!strcmp(bt, "~") || !strcasecmp(bt, "mid"))
        o.bucket_ts = 2;
      else
        return ValkeyModule_ReplyWithError(ctx, "ERR invalid BUCKETTIMESTAMP");
    } else if (!strcasecmp(t, "EMPTY")) {
      o.empty = 1;
    } else if (!strcasecmp(t, "FILTER")) {
      filter_at = i + 1;
      for (int j = filter_at; j < argc; j++)
        if (!strcasecmp(ValkeyModule_StringPtrLen(argv[j], NULL), "GROUPBY")) {
          filter_end = j;
          break;
        }
      if (filter_end < argc) {
        if (filter_end + 3 >= argc + 0 && filter_end + 3 != argc)
          return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        if (filter_end + 4 != argc ||
            strcasecmp(ValkeyModule_StringPtrLen(argv[filter_end + 2], NULL), "REDUCE"))
          return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
        o.groupby = 1;
        o.group_label = ValkeyModule_StringPtrLen(argv[filter_end + 1], NULL);
        o.reducer = tsAggFromName(ValkeyModule_StringPtrLen(argv[filter_end + 3], NULL));
        if (o.reducer <= 0 || o.reducer == TS_AGG_FIRST ||
            o.reducer == TS_AGG_LAST || o.reducer == TS_AGG_TWA)
          return ValkeyModule_ReplyWithError(ctx, "ERR invalid reducer");
      }
      break;
    } else {
      return ValkeyModule_ReplyWithError(ctx, "ERR syntax error");
    }
  }
  if (o.withlabels && o.nsel)
    return ValkeyModule_ReplyWithError(
        ctx, "ERR WITHLABELS and SELECTED_LABELS are mutually exclusive");
  if (align_tok) {
    if (!o.agg)
      return ValkeyModule_ReplyWithError(ctx, "ERR ALIGN requires AGGREGATION");
    long long a;
    if (!strcmp(align_tok, "-") || !strcasecmp(align_tok, "start"))
      a = o.from;
    else if (!strcmp(align_tok, "+") || !strcasecmp(align_tok, "end"))
      a = o.to;
    else if (string_to_ll(align_tok, &a) != 0)
      return ValkeyModule_ReplyWithError(ctx, "ERR invalid ALIGN");
    o.align = o.bucket ? ((a % o.bucket) + o.bucket) % o.bucket : 0;
  }
  if (filter_at < 0)
    return ValkeyModule_ReplyWithError(ctx, "ERR FILTER is required");
  tsFilter *f;
  int nf = compile_filters(ctx, argv, filter_at, filter_end, &f);
  if (nf < 0)
    return VALKEYMODULE_OK;
  mrange_scan scan;
  scan_matches(ctx, f, nf, &scan);

  if (!o.groupby) {
    ValkeyModule_ReplyWithArray(ctx, scan.n);
    for (int i = 0; i < scan.n; i++) {
      tsSeries *s = scan.hits[i].series;
      ValkeyModule_ReplyWithArray(ctx, 3);
      ValkeyModule_ReplyWithCString(ctx, scan.hits[i].key ? scan.hits[i].key : "");
      reply_labels_sel(ctx, s, o.withlabels, o.sel, o.nsel);
      size_t n = 0;
      tsSample *v = mq_samples(s, &o, &n);
      mq_reply_samples(ctx, v, n, &o);
      free(v);
    }
  } else {
    /* Groups in order of first appearance of each label value. */
    int ng = 0;
    const char **gval = malloc(sizeof(char *) * (size_t)(scan.n ? scan.n : 1));
    for (int i = 0; i < scan.n; i++) {
      const char *v = label_get(scan.hits[i].series, o.group_label);
      if (!v)
        continue;
      int seen = 0;
      for (int g = 0; g < ng && !seen; g++)
        seen = !strcmp(gval[g], v);
      if (!seen)
        gval[ng++] = v;
    }
    ValkeyModule_ReplyWithArray(ctx, ng);
    for (int g = 0; g < ng; g++) {
      tsSample **sets = malloc(sizeof(tsSample *) * (size_t)scan.n);
      size_t *ns = malloc(sizeof(size_t) * (size_t)scan.n);
      int nsets = 0;
      size_t srclen = 0;
      for (int i = 0; i < scan.n; i++) {
        const char *v = label_get(scan.hits[i].series, o.group_label);
        if (!v || strcmp(v, gval[g]))
          continue;
        sets[nsets] = mq_samples(scan.hits[i].series, &o, &ns[nsets]);
        nsets++;
        srclen += strlen(scan.hits[i].key ? scan.hits[i].key : "") + 1;
      }
      size_t nr = 0;
      tsSample *red = mq_reduce(sets, ns, nsets, o.reducer, &nr);
      char *name = malloc(strlen(o.group_label) + strlen(gval[g]) + 2);
      sprintf(name, "%s=%s", o.group_label, gval[g]);
      ValkeyModule_ReplyWithArray(ctx, 3);
      ValkeyModule_ReplyWithCString(ctx, name);
      if (o.withlabels) {
        char *src = malloc(srclen + 1);
        src[0] = '\0';
        for (int i = 0; i < scan.n; i++) {
          const char *v = label_get(scan.hits[i].series, o.group_label);
          if (!v || strcmp(v, gval[g]))
            continue;
          if (src[0])
            strcat(src, ",");
          strcat(src, scan.hits[i].key ? scan.hits[i].key : "");
        }
        ValkeyModule_ReplyWithArray(ctx, 3);
        ValkeyModule_ReplyWithArray(ctx, 2);
        ValkeyModule_ReplyWithCString(ctx, o.group_label);
        ValkeyModule_ReplyWithCString(ctx, gval[g]);
        ValkeyModule_ReplyWithArray(ctx, 2);
        ValkeyModule_ReplyWithCString(ctx, "__reducer__");
        ValkeyModule_ReplyWithCString(ctx, tsAggName(o.reducer));
        ValkeyModule_ReplyWithArray(ctx, 2);
        ValkeyModule_ReplyWithCString(ctx, "__source__");
        ValkeyModule_ReplyWithCString(ctx, src);
        free(src);
      } else {
        ValkeyModule_ReplyWithArray(ctx, 0);
      }
      mq_reply_samples(ctx, red, nr, &o);
      free(red);
      free(name);
      for (int i = 0; i < nsets; i++)
        free(sets[i]);
      free(sets);
      free(ns);
    }
    free(gval);
  }
  free_scan(&scan);
  free_filters(f, nf);
  return VALKEYMODULE_OK;
}

static int TsMrangeFull_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                                int argc) {
  return mrange_generic(ctx, argv, argc, 0);
}

static int TsMrevrange_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                               int argc) {
  return mrange_generic(ctx, argv, argc, 1);
}

/* ---- AOF helpers for rules (internal) ----
 * TS._RULE src dest agg bucket align open cur acc-blob
 * TS._SOURCE dest src */
static int TsRuleLoad_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                              int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 9)
    return ValkeyModule_WrongArity(ctx);
  tsSeries *s = NULL;
  ValkeyModuleKey *k = NULL;
  if (open_series(ctx, argv[1], &s, &k, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  long long agg, bucket, align, open, cur;
  size_t blen, dl;
  const char *blob = ValkeyModule_StringPtrLen(argv[8], &blen);
  const char *dn = ValkeyModule_StringPtrLen(argv[2], &dl);
  if (!s || ValkeyModule_StringToLongLong(argv[3], &agg) != VALKEYMODULE_OK ||
      ValkeyModule_StringToLongLong(argv[4], &bucket) != VALKEYMODULE_OK ||
      ValkeyModule_StringToLongLong(argv[5], &align) != VALKEYMODULE_OK ||
      ValkeyModule_StringToLongLong(argv[6], &open) != VALKEYMODULE_OK ||
      ValkeyModule_StringToLongLong(argv[7], &cur) != VALKEYMODULE_OK ||
      blen != sizeof(tsAcc) || bucket <= 0)
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid payload");
  tsRule *grown = realloc(s->rules, sizeof(tsRule) * (size_t)(s->nrules + 1));
  if (!grown)
    return ValkeyModule_ReplyWithError(ctx, "ERR out of memory");
  s->rules = grown;
  tsRule *r = &s->rules[s->nrules++];
  memset(r, 0, sizeof(*r));
  r->dest = dup_cstr(dn, dl);
  r->dest_len = dl;
  r->agg = (int)agg;
  r->bucket = bucket;
  r->align = align;
  r->open = (int)open;
  r->cur = cur;
  memcpy(&r->acc, blob, sizeof(tsAcc));
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static int TsSourceLoad_Command(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                                int argc) {
  ValkeyModule_AutoMemory(ctx);
  if (argc != 3)
    return ValkeyModule_WrongArity(ctx);
  tsSeries *s = NULL;
  ValkeyModuleKey *k = NULL;
  if (open_series(ctx, argv[1], &s, &k, 0, 0, TS_DUP_BLOCK,
                  TS_CHUNK_DEFAULT_BYTES) != 0)
    return VALKEYMODULE_OK;
  if (!s)
    return ValkeyModule_ReplyWithError(ctx, "ERR invalid payload");
  size_t l;
  const char *src = ValkeyModule_StringPtrLen(argv[2], &l);
  free(s->src_key);
  s->src_key = dup_cstr(src, l);
  s->src_len = l;
  ValkeyModule_ReplicateVerbatim(ctx);
  return ValkeyModule_ReplyWithSimpleString(ctx, "OK");
}

static void *TsRdbLoad(ValkeyModuleIO *rdb, int encver) {
  if (encver != 1 && encver != 2)
    return NULL;
  int64_t retention = (int64_t)ValkeyModule_LoadSigned(rdb);
  int dup_policy = (int)ValkeyModule_LoadUnsigned(rdb);
  uint64_t chunk_size = ValkeyModule_LoadUnsigned(rdb);
  uint64_t nlabels = ValkeyModule_LoadUnsigned(rdb);
  tsSeries *s = series_create((size_t)chunk_size, retention, dup_policy);
  if (!s)
    return NULL;
  for (uint64_t i = 0; i < nlabels; i++) {
    size_t klen = 0, vlen = 0;
    char *k = ValkeyModule_LoadStringBuffer(rdb, &klen);
    char *v = ValkeyModule_LoadStringBuffer(rdb, &vlen);
    if (!k || !v) {
      if (k)
        ValkeyModule_Free(k);
      if (v)
        ValkeyModule_Free(v);
      series_free(s);
      return NULL;
    }
    char *ks = dup_cstr(k, klen);
    char *vs = dup_cstr(v, vlen);
    ValkeyModule_Free(k);
    ValkeyModule_Free(v);
    if (!ks || !vs || series_set_label(s, ks, vs) != 0) {
      free(ks);
      free(vs);
      series_free(s);
      return NULL;
    }
    free(ks);
    free(vs);
  }
  uint64_t nsamples = ValkeyModule_LoadUnsigned(rdb);
  for (uint64_t i = 0; i < nsamples; i++) {
    int64_t ts = (int64_t)ValkeyModule_LoadSigned(rdb);
    double value = ValkeyModule_LoadDouble(rdb);
    if (chunk_push_sample(s, ts, value) != 0) {
      series_free(s);
      return NULL;
    }
  }
  if (encver >= 2) {
    s->ignore_max_time = (int64_t)ValkeyModule_LoadSigned(rdb);
    s->ignore_max_val = ValkeyModule_LoadDouble(rdb);
    size_t sl = 0;
    char *src = ValkeyModule_LoadStringBuffer(rdb, &sl);
    if (src && sl) {
      s->src_key = dup_cstr(src, sl);
      s->src_len = sl;
    }
    if (src)
      ValkeyModule_Free(src);
    uint64_t nr = ValkeyModule_LoadUnsigned(rdb);
    for (uint64_t i = 0; i < nr && !ValkeyModule_IsIOError(rdb); i++) {
      tsRule r;
      memset(&r, 0, sizeof(r));
      size_t dl = 0, al = 0;
      char *d = ValkeyModule_LoadStringBuffer(rdb, &dl);
      r.agg = (int)ValkeyModule_LoadUnsigned(rdb);
      r.bucket = (int64_t)ValkeyModule_LoadSigned(rdb);
      r.align = (int64_t)ValkeyModule_LoadSigned(rdb);
      r.open = (int)ValkeyModule_LoadUnsigned(rdb);
      r.cur = (int64_t)ValkeyModule_LoadSigned(rdb);
      char *acc = ValkeyModule_LoadStringBuffer(rdb, &al);
      if (acc && al == sizeof(tsAcc))
        memcpy(&r.acc, acc, sizeof(tsAcc));
      if (acc)
        ValkeyModule_Free(acc);
      if (!d)
        continue;
      r.dest = dup_cstr(d, dl);
      r.dest_len = dl;
      ValkeyModule_Free(d);
      tsRule *grown = realloc(s->rules, sizeof(tsRule) * (size_t)(s->nrules + 1));
      if (!grown) {
        free(r.dest);
        continue;
      }
      s->rules = grown;
      s->rules[s->nrules++] = r;
    }
  }
  const ValkeyModuleString *keyname = ValkeyModule_GetKeyNameFromIO(rdb);
  if (keyname) {
    size_t klen = 0;
    const char *k = ValkeyModule_StringPtrLen(keyname, &klen);
    series_set_key(s, k, klen);
  }
  if (ValkeyModule_IsIOError(rdb)) {
    series_free(s);
    return NULL;
  }
  return s;
}

static void TsRdbSave(ValkeyModuleIO *rdb, void *value) {
  tsSeries *s = value;
  ValkeyModule_SaveSigned(rdb, s->retention_ms);
  ValkeyModule_SaveUnsigned(rdb, (uint64_t)s->dup_policy);
  ValkeyModule_SaveUnsigned(rdb, (uint64_t)s->chunk_size);
  ValkeyModule_SaveUnsigned(rdb, (uint64_t)s->nlabels);
  for (int i = 0; i < s->nlabels; i++) {
    ValkeyModule_SaveStringBuffer(rdb, s->labels[i].key,
                                  strlen(s->labels[i].key));
    ValkeyModule_SaveStringBuffer(rdb, s->labels[i].val,
                                  strlen(s->labels[i].val));
  }
  tsSample *samples = NULL;
  size_t n = 0;
  if (load_all_samples(s, &samples, &n) != 0) {
    samples = NULL;
    n = 0;
  }
  ValkeyModule_SaveUnsigned(rdb, (uint64_t)n);
  for (size_t i = 0; i < n; i++) {
    ValkeyModule_SaveSigned(rdb, samples[i].ts);
    ValkeyModule_SaveDouble(rdb, samples[i].value);
  }
  free(samples);
  ValkeyModule_SaveSigned(rdb, s->ignore_max_time);
  ValkeyModule_SaveDouble(rdb, s->ignore_max_val);
  ValkeyModule_SaveStringBuffer(rdb, s->src_key ? s->src_key : "", s->src_len);
  ValkeyModule_SaveUnsigned(rdb, (uint64_t)s->nrules);
  for (int i = 0; i < s->nrules; i++) {
    tsRule *r = &s->rules[i];
    ValkeyModule_SaveStringBuffer(rdb, r->dest, r->dest_len);
    ValkeyModule_SaveUnsigned(rdb, (uint64_t)r->agg);
    ValkeyModule_SaveSigned(rdb, r->bucket);
    ValkeyModule_SaveSigned(rdb, r->align);
    ValkeyModule_SaveUnsigned(rdb, (uint64_t)r->open);
    ValkeyModule_SaveSigned(rdb, r->cur);
    ValkeyModule_SaveStringBuffer(rdb, (const char *)&r->acc, sizeof(tsAcc));
  }
}

static void TsAofRewrite(ValkeyModuleIO *aof, ValkeyModuleString *key,
                         void *value) {
  tsSeries *s = value;
  ValkeyModule_EmitAOF(aof, "TS.CREATE", "sclcccl", key, "RETENTION",
                       (long long)s->retention_ms, "DUPLICATE_POLICY",
                       tsDupPolicyName(s->dup_policy), "CHUNK_SIZE",
                       (long long)s->chunk_size);
  if (s->ignore_max_time > 0 || s->ignore_max_val > 0) {
    char v[64];
    snprintf(v, sizeof(v), "%.17g", s->ignore_max_val);
    ValkeyModule_EmitAOF(aof, "TS.ALTER", "sclc", key, "IGNORE",
                         (long long)s->ignore_max_time, v);
  }
  if (s->src_key)
    ValkeyModule_EmitAOF(aof, "TS._SOURCE", "sb", key, s->src_key, s->src_len);
  for (int i = 0; i < s->nlabels; i++) {
    ValkeyModule_EmitAOF(aof, "TS.LABEL", "scc", key, s->labels[i].key,
                         s->labels[i].val);
  }
  tsSample *samples = NULL;
  size_t n = 0;
  if (load_all_samples(s, &samples, &n) != 0)
    return;
  for (size_t i = 0; i < n; i++) {
    char buf[64];
    snprintf(buf, sizeof(buf), "%.17g", samples[i].value);
    ValkeyModule_EmitAOF(aof, "TS.ADD", "slc", key, (long long)samples[i].ts,
                         buf);
  }
  free(samples);
  /* Rules last, so replaying the samples above does not compact twice. */
  for (int i = 0; i < s->nrules; i++) {
    tsRule *r = &s->rules[i];
    ValkeyModule_EmitAOF(aof, "TS._RULE", "sbllllb", key, r->dest, r->dest_len,
                         (long long)r->agg, (long long)r->bucket,
                         (long long)r->align, (long long)r->open,
                         (long long)r->cur, (const char *)&r->acc,
                         sizeof(tsAcc));
  }
}

static size_t TsMemUsage(const void *value) {
  return tsSeriesStorageBytes(value);
}

static void TsFree(void *value) { series_free(value); }

static void TsDigest(ValkeyModuleDigest *md, void *value) {
  tsSeries *s = value;
  tsSample *samples = NULL;
  size_t n = 0;
  if (load_all_samples(s, &samples, &n) != 0)
    return;
  for (size_t i = 0; i < n; i++) {
    ValkeyModule_DigestAddLongLong(md, samples[i].ts);
    uint64_t bits;
    memcpy(&bits, &samples[i].value, sizeof(bits));
    ValkeyModule_DigestAddStringBuffer(md, (char *)&bits, sizeof(bits));
  }
  free(samples);
  ValkeyModule_DigestEndSequence(md);
}

int ValkeyModule_OnLoad(ValkeyModuleCtx *ctx, ValkeyModuleString **argv,
                        int argc) {
  VALKEYMODULE_NOT_USED(argv);
  VALKEYMODULE_NOT_USED(argc);
  if (ValkeyModule_Init(ctx, "timeseries", 1, VALKEYMODULE_APIVER_1) ==
      VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;

  ValkeyModuleTypeMethods tm = {.version = VALKEYMODULE_TYPE_METHOD_VERSION,
                                .rdb_load = TsRdbLoad,
                                .rdb_save = TsRdbSave,
                                .aof_rewrite = TsAofRewrite,
                                .mem_usage = TsMemUsage,
                                .free = TsFree,
                                .digest = TsDigest};
  TsType = ValkeyModule_CreateDataType(ctx, "cmo-ts-v1", 2, &tm);
  if (TsType == NULL)
    return VALKEYMODULE_ERR;

  if (ValkeyModule_CreateCommand(ctx, "ts.create", TsCreate_Command,
                                 "write deny-oom", 1, 1, 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.add", TsAdd_Command, "write deny-oom",
                                 1, 1, 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.madd", TsMadd_Command,
                                 "write deny-oom", 1, -3,
                                 3) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.get", TsGet_Command, "readonly", 1, 1,
                                 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.range", TsRange_Command, "readonly",
                                 1, 1, 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.revrange", TsRevRange_Command,
                                 "readonly", 1, 1, 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.mrange", TsMrangeFull_Command,
                                 "readonly", 0, 0, 0) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  (void)TsMrange_Command;
  struct {
    const char *name;
    ValkeyModuleCmdFunc fn;
    const char *flags;
    int first, last, step;
  } extra[] = {
      {"ts.mrevrange", TsMrevrange_Command, "readonly", 0, 0, 0},
      {"ts.mget", TsMget_Command, "readonly", 0, 0, 0},
      {"ts.queryindex", TsQueryIndex_Command, "readonly", 0, 0, 0},
      {"ts.info", TsInfo_Command, "readonly", 1, 1, 1},
      {"ts.alter", TsAlter_Command, "write deny-oom", 1, 1, 1},
      {"ts.incrby", TsIncrBy_Command, "write deny-oom", 1, 1, 1},
      {"ts.decrby", TsDecrBy_Command, "write deny-oom", 1, 1, 1},
      {"ts.createrule", TsCreateRule_Command, "write deny-oom", 1, 2, 1},
      {"ts.deleterule", TsDeleteRule_Command, "write", 1, 2, 1},
      {"ts._rule", TsRuleLoad_Command, "write deny-oom", 1, 1, 1},
      {"ts._source", TsSourceLoad_Command, "write deny-oom", 1, 1, 1},
  };
  for (size_t i = 0; i < sizeof(extra) / sizeof(extra[0]); i++)
    if (ValkeyModule_CreateCommand(ctx, extra[i].name, extra[i].fn,
                                   extra[i].flags, extra[i].first,
                                   extra[i].last,
                                   extra[i].step) == VALKEYMODULE_ERR)
      return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.del", TsDel_Command, "write", 1, 1,
                                 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  if (ValkeyModule_CreateCommand(ctx, "ts.label", TsLabel_Command,
                                 "write deny-oom", 1, 1, 1) == VALKEYMODULE_ERR)
    return VALKEYMODULE_ERR;
  return VALKEYMODULE_OK;
}
