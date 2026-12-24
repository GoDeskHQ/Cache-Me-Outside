/* Shared helpers for the probabilistic module (CF, CMS, TOPK, TDIGEST). */
#ifndef CMO_PROB_H
#define CMO_PROB_H

#include "../../src/valkeymodule.h"

#include <stdint.h>
#include <stddef.h>

#define XXH_INLINE_ALL
#include "../../deps/xxhash/xxhash.h"

static inline uint64_t probHash(const char *p, size_t len, uint64_t seed) {
    return XXH3_64bits_withSeed(p, len, seed);
}

/* Open `name`; *v is NULL when missing. Replies WRONGTYPE and returns ERR. */
int probOpen(ValkeyModuleCtx *ctx, ValkeyModuleString *name, int mode, ValkeyModuleType *type, ValkeyModuleKey **kp, void **v);

/* Bulk-string double the way the module family prints it ("nan", "inf", "-inf", %.17g). */
void probReplyDouble(ValkeyModuleCtx *ctx, double d);

/* Answer a keys-position request for "cmd dest numkeys src ..."; returns 1 if it was one. */
int probMergeKeys(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc);

int probRegister(ValkeyModuleCtx *ctx, const char *name, ValkeyModuleCmdFunc fn, const char *flags, const char *acl, int first, int last, int step);

int CF_Init(ValkeyModuleCtx *ctx);
int CMS_Init(ValkeyModuleCtx *ctx);
int TOPK_Init(ValkeyModuleCtx *ctx);
int TDIGEST_Init(ValkeyModuleCtx *ctx);

#endif
