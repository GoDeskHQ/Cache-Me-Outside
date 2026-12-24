/*
 * Set-member expiry.
 *
 *   SEXPIRE | SPEXPIRE | SEXPIREAT | SPEXPIREAT key time [NX|XX|GT|LT] MEMBERS n member...
 *   STTL | SPTTL | SEXPIRETIME | SPEXPIRETIME key MEMBERS n member...
 *   SPERSIST key MEMBERS n member...
 *   SADDEX key [MNX|MXX] [EX s|PX ms|EXAT s|PXAT ms|KEEPTTL] MEMBERS n member...
 *
 * Each database keeps a side table, db->set_member_expires: set key name ->
 * (member -> unix time in ms). The set itself is unchanged, so every existing
 * set command, encoding and the RDB value format keep working.
 *
 * Reclaim: on a primary, any lookup of a set with member deadlines first
 * removes its expired members (lookupKey), and a cron pass walks a few keys per
 * call. Removed members are propagated as SREM (the key as DEL when it becomes
 * empty), so replicas and the AOF never expire members on their own; until the
 * SREM arrives a replica still shows them. Writes are propagated with absolute
 * times (SPEXPIREAT / SADDEX PXAT).
 *
 * Lifecycle: deadlines are dropped with the key (DEL, expiry, overwrite,
 * FLUSHDB/FLUSHALL), move with SWAPDB, follow the member through SMOVE, and are
 * cleared when a member is removed and added again. RENAME, MOVE, COPY,
 * DUMP/RESTORE and the *STORE commands do not carry member deadlines.
 *
 * Persistence: an RDB auxiliary field per database ("cmo-sexpire-<db>",
 * ignored by readers that do not know it) and SPEXPIREAT commands in AOF
 * rewrite.
 */

#include "server.h"

#define SME_AUX_PREFIX "cmo-sexpire-"
#define SME_PROP_BATCH 1024
#define SME_CRON_KEYS 20

typedef struct smeKey {
    dict *members; /* sds member -> int64 ms (v.s64) */
} smeKey;

static void smeMemberEntryFree(void *entry) {
    dictEntry *de = entry;
    sdsfree(dictGetKey(de));
    zfree(de);
}

static void smeKeyEntryFree(void *entry) {
    dictEntry *de = entry;
    smeKey *k = dictGetVal(de);
    sdsfree(dictGetKey(de));
    dictRelease(k->members);
    zfree(k);
    zfree(de);
}

static uint64_t smeHash(const void *key) {
    return dictGenHashFunction(key, sdslen((sds)key));
}

static int smeCompare(const void *a, const void *b) {
    return sdslen((sds)a) == sdslen((sds)b) && memcmp(a, b, sdslen((sds)a)) == 0;
}

static dictType smeMembersType = {.entryGetKey = dictEntryGetKey, .hashFunction = smeHash, .keyCompare = smeCompare, .entryDestructor = smeMemberEntryFree};
static dictType smeKeysType = {.entryGetKey = dictEntryGetKey, .hashFunction = smeHash, .keyCompare = smeCompare, .entryDestructor = smeKeyEntryFree};

static smeKey *smeFind(serverDb *db, const_sds key) {
    if (!db || !db->set_member_expires || dictSize(db->set_member_expires) == 0) return NULL;
    return dictFetchValue(db->set_member_expires, key);
}

static smeKey *smeFindOrCreate(serverDb *db, const_sds key) {
    if (!db->set_member_expires) db->set_member_expires = dictCreate(&smeKeysType);
    smeKey *k = dictFetchValue(db->set_member_expires, key);
    if (!k) {
        k = zmalloc(sizeof(*k));
        k->members = dictCreate(&smeMembersType);
        dictAdd(db->set_member_expires, sdsdup((sds)key), k);
    }
    return k;
}

/* -1 when the member has no deadline. */
static long long smeGet(serverDb *db, const_sds key, const_sds member) {
    smeKey *k = smeFind(db, key);
    if (!k) return -1;
    dictEntry *de = dictFind(k->members, member);
    return de ? dictGetSignedIntegerVal(de) : -1;
}

static void smeSet(serverDb *db, const_sds key, const_sds member, long long when) {
    smeKey *k = smeFindOrCreate(db, key);
    dictEntry *de = dictFind(k->members, member);
    if (!de) de = dictAddRaw(k->members, sdsdup((sds)member), NULL);
    dictSetSignedIntegerVal(de, when);
}

/* Returns 1 if the member had a deadline. */
static int smeDel(serverDb *db, const_sds key, const_sds member) {
    smeKey *k = smeFind(db, key);
    if (!k) return 0;
    int removed = dictDelete(k->members, member) == DICT_OK;
    if (dictSize(k->members) == 0) dictDelete(db->set_member_expires, key);
    return removed;
}

/* Forget a member's deadline (SREM, SPOP, member re-added by SADD). */
void setMemberExpireForget(serverDb *db, robj *key, sds member) {
    if (smeFind(db, objectGetVal(key))) smeDel(db, objectGetVal(key), member);
}

int setMemberExpireKeyHasAny(serverDb *db, robj *key) {
    return smeFind(db, objectGetVal(key)) != NULL;
}

unsigned long long setMemberExpireCount(void) {
    unsigned long long n = 0;
    for (int i = 0; i < server.dbnum; i++) {
        serverDb *db = server.db[i];
        if (!db || !db->set_member_expires) continue;
        dictIterator *it = dictGetIterator(db->set_member_expires);
        dictEntry *de;
        while ((de = dictNext(it)) != NULL) n += dictSize(((smeKey *)dictGetVal(de))->members);
        dictReleaseIterator(it);
    }
    return n;
}

void setMemberExpireOnKeyDeleted(serverDb *db, robj *key) {
    if (db->set_member_expires && dictSize(db->set_member_expires)) dictDelete(db->set_member_expires, objectGetVal(key));
}

void setMemberExpireEmptyDb(serverDb *db) {
    if (db && db->set_member_expires) dictEmpty(db->set_member_expires, NULL);
}

void setMemberExpireFreeDb(serverDb *db) {
    if (db && db->set_member_expires) {
        dictRelease(db->set_member_expires);
        db->set_member_expires = NULL;
    }
}

/* Move a member's deadline to another set (SMOVE). */
void setMemberExpireMove(serverDb *db, robj *src, robj *dst, sds member) {
    long long when = smeGet(db, objectGetVal(src), member);
    smeDel(db, objectGetVal(dst), member);
    if (when < 0) return;
    smeDel(db, objectGetVal(src), member);
    smeSet(db, objectGetVal(dst), member, when);
}

/* ---- Reclaim ---- */

static int smeMayReclaim(void) {
    return server.primary_host == NULL && !server.loading && !isPausedActionsWithUpdate(PAUSE_ACTION_EXPIRE);
}

static void smePropagateSrem(serverDb *db, robj *key, robj **members, int n) {
    if (n == 0) return;
    robj **argv = zmalloc(sizeof(robj *) * (n + 2));
    argv[0] = shared.srem;
    argv[1] = key;
    for (int i = 0; i < n; i++) argv[i + 2] = members[i];
    int prev = server.replication_allowed;
    server.replication_allowed = 1;
    alsoPropagate(db->id, argv, n + 2, PROPAGATE_AOF | PROPAGATE_REPL, getKVStoreIndexForKey(objectGetVal(key)));
    server.replication_allowed = prev;
    zfree(argv);
}

/* Remove the expired members of `set`. Returns the value to keep using: NULL
 * when the set became empty and the key was deleted. Entries whose member is
 * gone (removed by SREM/SPOP) are dropped on the way. */
static robj *smeReclaim(serverDb *db, robj *key, robj *set) {
    smeKey *k = smeFind(db, objectGetVal(key));
    if (!k) return set;
    if (objectGetType(set) != OBJ_SET) {
        dictDelete(db->set_member_expires, objectGetVal(key));
        return set;
    }
    mstime_t now = commandTimeSnapshot();
    int may_remove = smeMayReclaim();
    robj **expired = NULL;
    int nexp = 0, cap = 0;
    list *stale = listCreate();
    dictIterator *it = dictGetIterator(k->members);
    dictEntry *de;
    while ((de = dictNext(it)) != NULL) {
        sds m = dictGetKey(de);
        if (!setTypeIsMember(set, m)) {
            listAddNodeTail(stale, m);
        } else if (may_remove && dictGetSignedIntegerVal(de) <= now) {
            if (nexp == cap) {
                cap = cap ? cap * 2 : 16;
                expired = zrealloc(expired, sizeof(robj *) * cap);
            }
            expired[nexp++] = createStringObject(m, sdslen(m));
        }
    }
    dictReleaseIterator(it);
    listIter li;
    listNode *ln;
    listRewind(stale, &li);
    while ((ln = listNext(&li)) != NULL) dictDelete(k->members, (sds)listNodeValue(ln));
    listRelease(stale);
    /* k may be freed by smeDel below; do not touch it after this point. */
    int key_gone = 0;
    if (nexp) {
        for (int i = 0; i < nexp; i++) {
            setTypeRemove(set, objectGetVal(expired[i]));
            smeDel(db, objectGetVal(key), objectGetVal(expired[i]));
        }
        incrRefCount(key);
        for (int i = 0; i < nexp; i += SME_PROP_BATCH)
            smePropagateSrem(db, key, expired + i, nexp - i > SME_PROP_BATCH ? SME_PROP_BATCH : nexp - i);
        notifyKeyspaceEvent(NOTIFY_SET, "sexpired", key, db->id);
        if (setTypeSize(set) == 0) {
            dbDelete(db, key);
            notifyKeyspaceEvent(NOTIFY_GENERIC, "del", key, db->id);
            key_gone = 1;
        }
        signalModifiedKey(NULL, db, key);
        server.dirty += nexp;
        decrRefCount(key);
        for (int i = 0; i < nexp; i++) decrRefCount(expired[i]);
    } else if (dictSize(k->members) == 0) {
        dictDelete(db->set_member_expires, objectGetVal(key));
    }
    zfree(expired);
    return key_gone ? NULL : set;
}

/* Hook from lookupKey(). */
robj *setMemberExpireOnLookup(serverDb *db, robj *key, robj *val) {
    if (!db->set_member_expires || dictSize(db->set_member_expires) == 0) return val;
    return smeReclaim(db, key, val);
}

/* Active reclaim from serverCron: a few keys per database per call. */
void setMemberExpireCron(void) {
    if (!smeMayReclaim()) return;
    int touched = 0;
    for (int i = 0; i < server.dbnum; i++) {
        serverDb *db = server.db[i];
        if (!db || !db->set_member_expires || dictSize(db->set_member_expires) == 0) continue;
        robj *keys[SME_CRON_KEYS];
        int n = 0;
        for (int tries = 0; tries < SME_CRON_KEYS && n < SME_CRON_KEYS; tries++) {
            dictEntry *de = dictGetRandomKey(db->set_member_expires);
            if (!de) break;
            sds name = dictGetKey(de);
            int dup = 0;
            for (int j = 0; j < n; j++)
                if (!sdscmp(objectGetVal(keys[j]), name)) dup = 1;
            if (!dup) keys[n++] = createStringObject(name, sdslen(name));
        }
        for (int j = 0; j < n; j++) {
            robj *val = dbFind(db, objectGetVal(keys[j]));
            if (val == NULL) {
                dictDelete(db->set_member_expires, objectGetVal(keys[j]));
            } else {
                smeReclaim(db, keys[j], val);
                touched = 1;
            }
            decrRefCount(keys[j]);
        }
    }
    if (touched) postExecutionUnitOperations();
}

/* ---- Commands ---- */

/* Parse "MEMBERS n m..." starting at argv[pos]; it must end the command. */
static int smeParseMembers(client *c, int pos, int *first, int *count) {
    if (pos >= c->argc || strcasecmp(objectGetVal(c->argv[pos]), "MEMBERS")) {
        addReplyError(c, "mandatory argument MEMBERS is missing or not at the right position");
        return C_ERR;
    }
    long n;
    if (pos + 1 >= c->argc ||
        getRangeLongFromObjectOrReply(c, c->argv[pos + 1], 1, INT_MAX, &n, "Parameter `numMembers` should be greater than 0") != C_OK)
        return C_ERR;
    if (n != c->argc - pos - 2) {
        addReplyError(c, "The `numMembers` parameter must match the number of arguments");
        return C_ERR;
    }
    *first = pos + 2;
    *count = (int)n;
    return C_OK;
}

#define SME_COND_NONE 0
#define SME_COND_NX 1
#define SME_COND_XX 2
#define SME_COND_GT 3
#define SME_COND_LT 4

static void smeExpireGeneric(client *c, long long basetime, int unit) {
    long long when;
    if (getLongLongFromObjectOrReply(c, c->argv[2], &when, NULL) != C_OK) return;
    if (when < 0) {
        addReplyError(c, "invalid expire time, must be >= 0");
        return;
    }
    if (unit == UNIT_SECONDS) {
        if (when > LLONG_MAX / 1000) {
            addReplyErrorExpireTime(c);
            return;
        }
        when *= 1000;
    }
    if (when > LLONG_MAX - basetime) {
        addReplyErrorExpireTime(c);
        return;
    }
    when += basetime;

    int pos = 3, cond = SME_COND_NONE;
    if (pos < c->argc && strcasecmp(objectGetVal(c->argv[pos]), "MEMBERS")) {
        char *o = objectGetVal(c->argv[pos]);
        cond = !strcasecmp(o, "NX") ? SME_COND_NX : !strcasecmp(o, "XX") ? SME_COND_XX
                                                : !strcasecmp(o, "GT")   ? SME_COND_GT
                                                : !strcasecmp(o, "LT")   ? SME_COND_LT
                                                                         : -1;
        if (cond < 0) {
            addReplyErrorObject(c, shared.syntaxerr);
            return;
        }
        pos++;
    }
    int first, count;
    if (smeParseMembers(c, pos, &first, &count) != C_OK) return;

    robj *set = lookupKeyWrite(c->db, c->argv[1]);
    if (checkType(c, set, OBJ_SET)) return;
    robj *key = c->argv[1];
    addReplyArrayLen(c, count);
    if (set == NULL) {
        for (int i = 0; i < count; i++) addReplyLongLong(c, -2);
        return;
    }

    /* Replicas and AOF loading apply the primary's decision as-is. */
    int obey = mustObeyClient(c);
    int past = !obey && when <= commandTimeSnapshot();
    robj **setv = zmalloc(sizeof(robj *) * count), **remv = zmalloc(sizeof(robj *) * count);
    int nset = 0, nrem = 0;
    for (int i = 0; i < count; i++) {
        robj *m = c->argv[first + i];
        sds ms = objectGetVal(m);
        if (!setTypeIsMember(set, ms)) {
            addReplyLongLong(c, -2);
            continue;
        }
        long long cur = smeGet(c->db, objectGetVal(key), ms);
        int ok = cond == SME_COND_NONE || (cond == SME_COND_NX && cur < 0) || (cond == SME_COND_XX && cur >= 0) ||
                 (cond == SME_COND_GT && cur >= 0 && when > cur) || (cond == SME_COND_LT && (cur < 0 || when < cur));
        if (!ok) {
            addReplyLongLong(c, 0);
            continue;
        }
        if (past) {
            setTypeRemove(set, ms);
            smeDel(c->db, objectGetVal(key), ms);
            remv[nrem++] = m;
            addReplyLongLong(c, 2);
        } else {
            smeSet(c->db, objectGetVal(key), ms, when);
            setv[nset++] = m;
            addReplyLongLong(c, 1);
        }
    }

    if (nset || nrem) {
        int didx = getKVStoreIndexForKey(objectGetVal(key));
        if (nset) {
            robj **argv = zmalloc(sizeof(robj *) * (nset + 5));
            argv[0] = createStringObject("SPEXPIREAT", 10);
            argv[1] = key;
            argv[2] = createStringObjectFromLongLong(when);
            argv[3] = createStringObject("MEMBERS", 7);
            argv[4] = createStringObjectFromLongLong(nset);
            for (int i = 0; i < nset; i++) argv[i + 5] = setv[i];
            alsoPropagate(c->db->id, argv, nset + 5, PROPAGATE_AOF | PROPAGATE_REPL, didx);
            decrRefCount(argv[0]);
            decrRefCount(argv[2]);
            decrRefCount(argv[3]);
            decrRefCount(argv[4]);
            zfree(argv);
            notifyKeyspaceEvent(NOTIFY_SET, "sexpire", key, c->db->id);
        }
        if (nrem) {
            smePropagateSrem(c->db, key, remv, nrem);
            notifyKeyspaceEvent(NOTIFY_SET, "sexpired", key, c->db->id);
        }
        if (setTypeSize(set) == 0) {
            dbDelete(c->db, key);
            notifyKeyspaceEvent(NOTIFY_GENERIC, "del", key, c->db->id);
        }
        signalModifiedKey(c, c->db, key);
        server.dirty += nset + nrem;
    }
    preventCommandPropagation(c);
    zfree(setv);
    zfree(remv);
}

void sexpireCommand(client *c) {
    smeExpireGeneric(c, commandTimeSnapshot(), UNIT_SECONDS);
}
void spexpireCommand(client *c) {
    smeExpireGeneric(c, commandTimeSnapshot(), UNIT_MILLISECONDS);
}
void sexpireatCommand(client *c) {
    smeExpireGeneric(c, 0, UNIT_SECONDS);
}
void spexpireatCommand(client *c) {
    smeExpireGeneric(c, 0, UNIT_MILLISECONDS);
}

#define SME_TTL 0
#define SME_EXPIRETIME 1

static void smeTtlGeneric(client *c, int what, int unit) {
    int first, count;
    if (smeParseMembers(c, 2, &first, &count) != C_OK) return;
    robj *set = lookupKeyRead(c->db, c->argv[1]);
    if (checkType(c, set, OBJ_SET)) return;
    mstime_t now = commandTimeSnapshot();
    addReplyArrayLen(c, count);
    for (int i = 0; i < count; i++) {
        sds ms = objectGetVal(c->argv[first + i]);
        if (!set || !setTypeIsMember(set, ms)) {
            addReplyLongLong(c, -2);
            continue;
        }
        long long when = smeGet(c->db, objectGetVal(c->argv[1]), ms);
        if (when < 0) {
            addReplyLongLong(c, -1);
            continue;
        }
        long long v = what == SME_TTL ? (when > now ? when - now : 0) : when;
        if (unit == UNIT_SECONDS) v = what == SME_TTL ? (v + 500) / 1000 : v / 1000;
        addReplyLongLong(c, v);
    }
}

void sttlCommand(client *c) {
    smeTtlGeneric(c, SME_TTL, UNIT_SECONDS);
}
void spttlCommand(client *c) {
    smeTtlGeneric(c, SME_TTL, UNIT_MILLISECONDS);
}
void sexpiretimeCommand(client *c) {
    smeTtlGeneric(c, SME_EXPIRETIME, UNIT_SECONDS);
}
void spexpiretimeCommand(client *c) {
    smeTtlGeneric(c, SME_EXPIRETIME, UNIT_MILLISECONDS);
}

void spersistCommand(client *c) {
    int first, count;
    if (smeParseMembers(c, 2, &first, &count) != C_OK) return;
    robj *set = lookupKeyWrite(c->db, c->argv[1]);
    if (checkType(c, set, OBJ_SET)) return;
    int changed = 0;
    addReplyArrayLen(c, count);
    for (int i = 0; i < count; i++) {
        sds ms = objectGetVal(c->argv[first + i]);
        if (!set || !setTypeIsMember(set, ms)) {
            addReplyLongLong(c, -2);
        } else if (smeDel(c->db, objectGetVal(c->argv[1]), ms)) {
            addReplyLongLong(c, 1);
            changed++;
        } else {
            addReplyLongLong(c, -1);
        }
    }
    if (changed) {
        notifyKeyspaceEvent(NOTIFY_SET, "spersist", c->argv[1], c->db->id);
        signalModifiedKey(c, c->db, c->argv[1]);
        server.dirty += changed;
    } else {
        preventCommandPropagation(c);
    }
}

/* SADDEX key [MNX|MXX] [EX s|PX ms|EXAT s|PXAT ms|KEEPTTL] MEMBERS n member... */
void saddexCommand(client *c) {
    int pos = 2, mcond = 0, keepttl = 0, has_when = 0;
    long long when = 0;
    while (pos < c->argc && strcasecmp(objectGetVal(c->argv[pos]), "MEMBERS")) {
        char *o = objectGetVal(c->argv[pos]);
        if (!strcasecmp(o, "MNX") && !mcond) {
            mcond = 1;
            pos++;
        } else if (!strcasecmp(o, "MXX") && !mcond) {
            mcond = 2;
            pos++;
        } else if (!strcasecmp(o, "KEEPTTL") && !keepttl && !has_when) {
            keepttl = 1;
            pos++;
        } else if ((!strcasecmp(o, "EX") || !strcasecmp(o, "PX") || !strcasecmp(o, "EXAT") || !strcasecmp(o, "PXAT")) &&
                   !keepttl && !has_when && pos + 1 < c->argc) {
            long long t;
            if (getLongLongFromObjectOrReply(c, c->argv[pos + 1], &t, NULL) != C_OK) return;
            int secs = o[0] == 'E' || o[0] == 'e';
            int abs = strlen(o) == 4;
            if (t <= 0 && !abs) {
                addReplyErrorExpireTime(c);
                return;
            }
            if (t < 0 || (secs && t > LLONG_MAX / 1000)) {
                addReplyErrorExpireTime(c);
                return;
            }
            if (secs) t *= 1000;
            if (!abs) {
                if (t > LLONG_MAX - commandTimeSnapshot()) {
                    addReplyErrorExpireTime(c);
                    return;
                }
                t += commandTimeSnapshot();
            }
            when = t;
            has_when = 1;
            pos += 2;
        } else {
            addReplyErrorObject(c, shared.syntaxerr);
            return;
        }
    }
    int first, count;
    if (smeParseMembers(c, pos, &first, &count) != C_OK) return;

    robj *key = c->argv[1];
    robj *set = lookupKeyWrite(c->db, key);
    if (checkType(c, set, OBJ_SET)) return;
    if (mcond) {
        for (int i = 0; i < count; i++) {
            int is = set && setTypeIsMember(set, objectGetVal(c->argv[first + i]));
            if ((mcond == 1 && is) || (mcond == 2 && !is)) {
                addReply(c, shared.czero);
                return;
            }
        }
    }

    int obey = mustObeyClient(c);
    int past = has_when && !obey && when <= commandTimeSnapshot();
    int changed = 0;
    if (past) {
        /* A deadline in the past removes the members instead. */
        robj **remv = zmalloc(sizeof(robj *) * count);
        int nrem = 0;
        for (int i = 0; set && i < count; i++) {
            sds ms = objectGetVal(c->argv[first + i]);
            if (setTypeRemove(set, ms)) {
                smeDel(c->db, objectGetVal(key), ms);
                remv[nrem++] = c->argv[first + i];
            }
        }
        if (nrem) {
            smePropagateSrem(c->db, key, remv, nrem);
            notifyKeyspaceEvent(NOTIFY_SET, "sexpired", key, c->db->id);
            if (setTypeSize(set) == 0) {
                dbDelete(c->db, key);
                notifyKeyspaceEvent(NOTIFY_GENERIC, "del", key, c->db->id);
            }
            signalModifiedKey(c, c->db, key);
            server.dirty += nrem;
            changed = 1;
        }
        zfree(remv);
        preventCommandPropagation(c);
        addReply(c, changed ? shared.cone : shared.czero);
        return;
    }

    if (set == NULL) {
        set = setTypeCreate(objectGetVal(c->argv[first]), count);
        dbAdd(c->db, key, &set);
    } else {
        setTypeMaybeConvert(set, count);
    }
    int added = 0;
    for (int i = 0; i < count; i++) {
        sds ms = objectGetVal(c->argv[first + i]);
        if (setTypeAdd(set, ms)) {
            added++;
            changed = 1;
            smeDel(c->db, objectGetVal(key), ms); /* stale deadline of a removed member */
        }
        long long cur = smeGet(c->db, objectGetVal(key), ms);
        if (has_when) {
            if (cur != when) changed = 1;
            smeSet(c->db, objectGetVal(key), ms, when);
        } else if (!keepttl && cur >= 0) {
            smeDel(c->db, objectGetVal(key), ms);
            changed = 1;
        }
    }
    if (added) notifyKeyspaceEvent(NOTIFY_SET, "sadd", key, c->db->id);
    if (has_when) notifyKeyspaceEvent(NOTIFY_SET, "sexpire", key, c->db->id);
    if (changed) {
        signalModifiedKey(c, c->db, key);
        server.dirty++;
        /* Replicate with the deadline made absolute and the member condition
         * dropped (it held here, and the replica has the same state). */
        robj **argv = zmalloc(sizeof(robj *) * (count + 6));
        int argc = 0;
        argv[argc++] = createStringObject("SADDEX", 6);
        argv[argc++] = key;
        incrRefCount(key);
        if (has_when) {
            argv[argc++] = createStringObject("PXAT", 4);
            argv[argc++] = createStringObjectFromLongLong(when);
        } else if (keepttl) {
            argv[argc++] = createStringObject("KEEPTTL", 7);
        }
        argv[argc++] = createStringObject("MEMBERS", 7);
        argv[argc++] = createStringObjectFromLongLong(count);
        for (int i = 0; i < count; i++) {
            argv[argc++] = c->argv[first + i];
            incrRefCount(c->argv[first + i]);
        }
        replaceClientCommandVector(c, argc, argv);
    } else {
        preventCommandPropagation(c);
    }
    addReply(c, changed ? shared.cone : shared.czero);
}

/* ---- Persistence ----
 * RDB aux "cmo-sexpire-<db>": repeated (u32 keylen, key, u32 n, n x (u32 len,
 * member, i64 ms)), little-endian. */

ssize_t rdbSaveAuxField(rio *rdb, void *key, size_t keylen, void *val, size_t vallen);

static sds smeAppendU32(sds s, uint32_t v) {
    unsigned char b[4] = {v & 0xff, (v >> 8) & 0xff, (v >> 16) & 0xff, (v >> 24) & 0xff};
    return sdscatlen(s, b, 4);
}

static sds smeAppendI64(sds s, long long v) {
    uint64_t u = (uint64_t)v;
    unsigned char b[8];
    for (int i = 0; i < 8; i++) b[i] = (u >> (8 * i)) & 0xff;
    return sdscatlen(s, b, 8);
}

int setMemberExpireRdbSave(rio *rdb) {
    for (int i = 0; i < server.dbnum; i++) {
        serverDb *db = server.db[i];
        if (!db || !db->set_member_expires || dictSize(db->set_member_expires) == 0) continue;
        sds val = sdsempty();
        dictIterator *it = dictGetIterator(db->set_member_expires);
        dictEntry *de;
        while ((de = dictNext(it)) != NULL) {
            sds k = dictGetKey(de);
            smeKey *sk = dictGetVal(de);
            val = smeAppendU32(val, (uint32_t)sdslen(k));
            val = sdscatlen(val, k, sdslen(k));
            val = smeAppendU32(val, (uint32_t)dictSize(sk->members));
            dictIterator *mi = dictGetIterator(sk->members);
            dictEntry *me;
            while ((me = dictNext(mi)) != NULL) {
                sds m = dictGetKey(me);
                val = smeAppendU32(val, (uint32_t)sdslen(m));
                val = sdscatlen(val, m, sdslen(m));
                val = smeAppendI64(val, dictGetSignedIntegerVal(me));
            }
            dictReleaseIterator(mi);
        }
        dictReleaseIterator(it);
        char name[64];
        int namelen = snprintf(name, sizeof(name), "%s%d", SME_AUX_PREFIX, i);
        ssize_t w = rdbSaveAuxField(rdb, name, namelen, val, sdslen(val));
        sdsfree(val);
        if (w == -1) return C_ERR;
    }
    return C_OK;
}

static int smeReadU32(const unsigned char *p, size_t len, size_t *pos, uint32_t *out) {
    if (len - *pos < 4) return 0;
    const unsigned char *b = p + *pos;
    *out = (uint32_t)b[0] | ((uint32_t)b[1] << 8) | ((uint32_t)b[2] << 16) | ((uint32_t)b[3] << 24);
    *pos += 4;
    return 1;
}

/* Returns 1 when the aux field was ours. */
int setMemberExpireRdbLoadAux(serverDb **dbarray, robj *auxkey, robj *auxval) {
    sds name = objectGetVal(auxkey);
    size_t plen = strlen(SME_AUX_PREFIX);
    if (sdslen(name) <= plen || strncmp(name, SME_AUX_PREFIX, plen)) return 0;
    long long dbid;
    if (!string2ll(name + plen, sdslen(name) - plen, &dbid) || dbid < 0 || dbid >= server.dbnum) return 1;
    serverDb *db = dbarray[dbid];
    if (!db) return 1;
    const unsigned char *v = (const unsigned char *)objectGetVal(auxval);
    size_t pos = 0, len = sdslen(objectGetVal(auxval));
    uint32_t klen, n, mlen;
    while (smeReadU32(v, len, &pos, &klen) && klen <= len - pos) {
        sds k = sdsnewlen(v + pos, klen);
        pos += klen;
        if (!smeReadU32(v, len, &pos, &n)) {
            sdsfree(k);
            break;
        }
        robj *set = dbFind(db, k);
        int ok = 1;
        for (uint32_t i = 0; i < n; i++) {
            if (!smeReadU32(v, len, &pos, &mlen) || mlen > len - pos || len - pos - mlen < 8) {
                ok = 0;
                break;
            }
            sds m = sdsnewlen(v + pos, mlen);
            pos += mlen;
            uint64_t u = 0;
            for (int b = 0; b < 8; b++) u |= (uint64_t)v[pos + b] << (8 * b);
            pos += 8;
            /* Only members that were actually loaded keep their deadline. */
            if (set && objectGetType(set) == OBJ_SET && setTypeIsMember(set, m)) smeSet(db, k, m, (long long)u);
            sdsfree(m);
        }
        sdsfree(k);
        if (!ok) break;
    }
    return 1;
}

/* AOF rewrite: SPEXPIREAT per member after the keys of the current DB. */
int setMemberExpireRewriteAppendOnlyFile(rio *aof, serverDb *db) {
    if (!db->set_member_expires || dictSize(db->set_member_expires) == 0) return 1;
    int ok = 1;
    dictIterator *it = dictGetIterator(db->set_member_expires);
    dictEntry *de;
    while (ok && (de = dictNext(it)) != NULL) {
        sds k = dictGetKey(de);
        smeKey *sk = dictGetVal(de);
        dictIterator *mi = dictGetIterator(sk->members);
        dictEntry *me;
        while (ok && (me = dictNext(mi)) != NULL) {
            sds m = dictGetKey(me);
            ok = rioWriteBulkCount(aof, '*', 6) && rioWriteBulkString(aof, "SPEXPIREAT", 10) &&
                 rioWriteBulkString(aof, k, sdslen(k)) && rioWriteBulkLongLong(aof, dictGetSignedIntegerVal(me)) &&
                 rioWriteBulkString(aof, "MEMBERS", 7) && rioWriteBulkLongLong(aof, 1) &&
                 rioWriteBulkString(aof, m, sdslen(m));
        }
        dictReleaseIterator(mi);
    }
    dictReleaseIterator(it);
    return ok;
}
