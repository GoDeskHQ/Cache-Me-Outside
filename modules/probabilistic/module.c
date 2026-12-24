/*
 * Probabilistic data types: Cuckoo filter (CF.*), Count-Min Sketch (CMS.*),
 * Top-K (TOPK.*) and t-digest (TDIGEST.*). Built from the public command
 * documentation; see docs/cache-me-outside/probabilistic.md.
 *
 * All writes replicate verbatim and every structure is deterministic given the
 * same command stream (Top-K decay uses a hash, not a random generator), so
 * replicas and AOF replays build identical values.
 */
#include "prob.h"

#include <math.h>
#include <stdio.h>
#include <string.h>

int probOpen(ValkeyModuleCtx *ctx, ValkeyModuleString *name, int mode, ValkeyModuleType *type, ValkeyModuleKey **kp, void **v) {
    ValkeyModuleKey *k = ValkeyModule_OpenKey(ctx, name, mode);
    int t = ValkeyModule_KeyType(k);
    *kp = k;
    *v = NULL;
    if (t == VALKEYMODULE_KEYTYPE_EMPTY) return VALKEYMODULE_OK;
    if (t != VALKEYMODULE_KEYTYPE_MODULE || ValkeyModule_ModuleTypeGetType(k) != type) {
        ValkeyModule_ReplyWithError(ctx, VALKEYMODULE_ERRORMSG_WRONGTYPE);
        return VALKEYMODULE_ERR;
    }
    *v = ValkeyModule_ModuleTypeGetValue(k);
    return VALKEYMODULE_OK;
}

void probReplyDouble(ValkeyModuleCtx *ctx, double d) {
    char buf[64];
    int n;
    if (isnan(d))
        n = snprintf(buf, sizeof(buf), "nan");
    else if (isinf(d))
        n = snprintf(buf, sizeof(buf), d > 0 ? "inf" : "-inf");
    else
        n = snprintf(buf, sizeof(buf), "%.17g", d);
    ValkeyModule_ReplyWithStringBuffer(ctx, buf, (size_t)n);
}

int probRegister(ValkeyModuleCtx *ctx, const char *name, ValkeyModuleCmdFunc fn, const char *flags, const char *acl, int first, int last, int step) {
    if (ValkeyModule_CreateCommand(ctx, name, fn, flags, first, last, step) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    ValkeyModuleCommand *cmd = ValkeyModule_GetCommand(ctx, name);
    if (cmd && ValkeyModule_SetCommandACLCategories) ValkeyModule_SetCommandACLCategories(cmd, acl);
    return VALKEYMODULE_OK;
}

int probMergeKeys(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    if (!ValkeyModule_IsKeysPositionRequest(ctx)) return 0;
    ValkeyModule_KeyAtPos(ctx, 1);
    long long n;
    if (argc > 2 && ValkeyModule_StringToLongLong(argv[2], &n) == VALKEYMODULE_OK)
        for (long long i = 0; i < n && 3 + i < argc; i++) ValkeyModule_KeyAtPos(ctx, (int)(3 + i));
    return 1;
}

int ValkeyModule_OnLoad(ValkeyModuleCtx *ctx, ValkeyModuleString **argv, int argc) {
    VALKEYMODULE_NOT_USED(argv);
    VALKEYMODULE_NOT_USED(argc);
    if (ValkeyModule_Init(ctx, "probabilistic", 1, VALKEYMODULE_APIVER_1) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    if (CF_Init(ctx) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    if (CMS_Init(ctx) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    if (TOPK_Init(ctx) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    if (TDIGEST_Init(ctx) == VALKEYMODULE_ERR) return VALKEYMODULE_ERR;
    return VALKEYMODULE_OK;
}
