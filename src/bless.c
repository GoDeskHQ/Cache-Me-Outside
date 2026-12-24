/*
 * BLESS: per-key protection from eviction.
 *
 *   BLESS SET key NO-EVICT        protect an existing key (1 added, 0 already)
 *   BLESS CLEAR key NO-EVICT      remove protection (1 removed, 0 not set)
 *   BLESS GET key                 flags of the key, e.g. ["NO-EVICT"]
 *   BLESS SCAN cursor NO-EVICT [COUNT n]   iterate protected keys of this DB
 *
 * Each database keeps the names of its protected keys in db->blessed (created
 * on first use). Eviction never picks a protected key. When protection is what
 * stops eviction from getting back under maxmemory, writes are still allowed
 * until used memory passes 1.25 x maxmemory, then the usual OOM error applies.
 *
 * Lifecycle: protection follows the key name. It is dropped when the key is
 * deleted (DEL, expiry, eviction cannot happen, RENAME source, MOVE source)
 * and kept when the value is overwritten in place. RESTORE ... REPLACE keeps
 * the protection of the replaced key. FLUSHDB/FLUSHALL clear it, SWAPDB moves
 * it with the data. It is saved in RDB files (auxiliary field per database,
 * ignored by readers that do not know it), re-created by AOF rewrite as
 * BLESS SET commands, and replicated like any other write.
 */

#include "server.h"

#define BLESS_FLAG_NAME "NO-EVICT"

static hashtable *blessTable(serverDb *db, int create) {
    if (!db->blessed && create) db->blessed = hashtableCreate(&setHashtableType);
    return db->blessed;
}

int blessIsBlessed(serverDb *db, const_sds key) {
    void *found;
    return db && db->blessed && hashtableSize(db->blessed) && hashtableFind(db->blessed, key, &found);
}

unsigned long long blessTotalKeys(void) {
    unsigned long long n = 0;
    for (int i = 0; i < server.dbnum; i++)
        if (server.db[i] && server.db[i]->blessed) n += hashtableSize(server.db[i]->blessed);
    return n;
}

/* Add or remove protection without replying; used by load paths. */
int blessSetFlag(serverDb *db, const_sds key, int on) {
    if (on) {
        hashtable *t = blessTable(db, 1);
        void *found;
        if (hashtableFind(t, key, &found)) return 0;
        hashtableAdd(t, sdsdup(key));
        return 1;
    }
    if (!db->blessed) return 0;
    return hashtableDelete(db->blessed, key);
}

/* Called whenever a key is removed from a database. */
void blessOnKeyDeleted(serverDb *db, robj *key) {
    if (db->blessed && hashtableSize(db->blessed)) hashtableDelete(db->blessed, objectGetVal(key));
}

/* FLUSHDB / FLUSHALL. */
void blessEmptyDb(serverDb *db) {
    if (db && db->blessed) hashtableEmpty(db->blessed, NULL);
}

void blessFreeDb(serverDb *db) {
    if (db && db->blessed) {
        hashtableRelease(db->blessed);
        db->blessed = NULL;
    }
}

static int blessCheckFlagArg(client *c, int idx) {
    if (strcasecmp(objectGetVal(c->argv[idx]), BLESS_FLAG_NAME)) {
        addReplyError(c, "unsupported flag, only NO-EVICT is supported");
        return C_ERR;
    }
    return C_OK;
}

static int blessKeyExistsOrReply(client *c, robj *key) {
    if (lookupKeyReadWithFlags(c->db, key, LOOKUP_NOTOUCH | LOOKUP_NONOTIFY) == NULL) {
        addReplyError(c, "no such key");
        return 0;
    }
    return 1;
}

static void blessSetOrClear(client *c, int on) {
    if (blessCheckFlagArg(c, 3) != C_OK) return;
    robj *key = c->argv[2];
    if (!blessKeyExistsOrReply(c, key)) return;
    int changed = blessSetFlag(c->db, objectGetVal(key), on);
    if (changed) {
        notifyKeyspaceEvent(NOTIFY_GENERIC, on ? "bless" : "unbless", key, c->db->id);
        server.dirty++;
    }
    addReply(c, changed ? shared.cone : shared.czero);
}

static void blessGet(client *c) {
    robj *key = c->argv[2];
    if (!blessKeyExistsOrReply(c, key)) return;
    if (blessIsBlessed(c->db, objectGetVal(key))) {
        addReplyArrayLen(c, 1);
        addReplyBulkCString(c, BLESS_FLAG_NAME);
    } else {
        addReply(c, shared.emptyarray);
    }
}

static void blessScanCallback(void *privdata, void *entry) {
    list *keys = privdata;
    listAddNodeTail(keys, entry);
}

static void blessScan(client *c) {
    unsigned long long cursor;
    long count = 1024;
    if (parseScanCursorOrReply(c, objectGetVal(c->argv[2]), &cursor) != C_OK) return;
    if (blessCheckFlagArg(c, 3) != C_OK) return;
    for (int j = 4; j < c->argc; j++) {
        if (!strcasecmp(objectGetVal(c->argv[j]), "COUNT") && j + 1 < c->argc) {
            if (getRangeLongFromObjectOrReply(c, c->argv[++j], 1, LONG_MAX, &count, NULL) != C_OK) return;
        } else {
            addReplyErrorObject(c, shared.syntaxerr);
            return;
        }
    }

    list *keys = listCreate();
    hashtable *t = c->db->blessed;
    if (t && hashtableSize(t)) {
        long maxiterations = count * 10;
        do {
            cursor = hashtableScan(t, cursor, blessScanCallback, keys);
        } while (cursor && maxiterations-- && listLength(keys) < (unsigned long)count);
    } else {
        cursor = 0;
    }

    addReplyArrayLen(c, 2);
    addReplyBulkLongLong(c, (long long)cursor);
    addReplyArrayLen(c, listLength(keys));
    listIter li;
    listNode *ln;
    listRewind(keys, &li);
    while ((ln = listNext(&li)) != NULL) {
        sds k = listNodeValue(ln);
        addReplyBulkCBuffer(c, k, sdslen(k));
    }
    listRelease(keys);
}

void blessCommand(client *c) {
    char *sub = objectGetVal(c->argv[1]);
    if (!strcasecmp(sub, "SET") && c->argc == 4) {
        blessSetOrClear(c, 1);
    } else if (!strcasecmp(sub, "CLEAR") && c->argc == 4) {
        blessSetOrClear(c, 0);
    } else if (!strcasecmp(sub, "GET") && c->argc == 3) {
        blessGet(c);
    } else if (!strcasecmp(sub, "SCAN") && c->argc >= 4) {
        blessScan(c);
    } else {
        addReplySubcommandSyntaxError(c);
    }
}

/* ---- Persistence ----
 * RDB: one auxiliary field per database with protected keys, written after
 * the keys: name "cmo-blessed-<dbid>", value = repeated (u32 length, bytes).
 * Readers that do not know the field skip it. */

#define BLESS_AUX_PREFIX "cmo-blessed-"

ssize_t rdbSaveAuxField(rio *rdb, void *key, size_t keylen, void *val, size_t vallen);

int blessRdbSave(rio *rdb) {
    for (int i = 0; i < server.dbnum; i++) {
        serverDb *db = server.db[i];
        if (!db || !db->blessed || hashtableSize(db->blessed) == 0) continue;
        sds val = sdsempty();
        hashtableIterator it;
        void *entry;
        hashtableInitIterator(&it, db->blessed, 0);
        while (hashtableNext(&it, &entry)) {
            sds k = entry;
            uint32_t len = (uint32_t)sdslen(k);
            unsigned char lenbuf[4] = {len & 0xff, (len >> 8) & 0xff, (len >> 16) & 0xff, (len >> 24) & 0xff};
            val = sdscatlen(val, lenbuf, 4);
            val = sdscatlen(val, k, sdslen(k));
        }
        hashtableCleanupIterator(&it);
        char name[64];
        int namelen = snprintf(name, sizeof(name), "%s%d", BLESS_AUX_PREFIX, i);
        ssize_t w = rdbSaveAuxField(rdb, name, namelen, val, sdslen(val));
        sdsfree(val);
        if (w == -1) return C_ERR;
    }
    return C_OK;
}

/* Returns 1 when the aux field was ours (and applied), 0 otherwise. */
int blessRdbLoadAux(serverDb **dbarray, robj *auxkey, robj *auxval) {
    sds name = objectGetVal(auxkey);
    size_t plen = strlen(BLESS_AUX_PREFIX);
    if (sdslen(name) <= plen || strncmp(name, BLESS_AUX_PREFIX, plen)) return 0;
    long long dbid;
    if (!string2ll(name + plen, sdslen(name) - plen, &dbid) || dbid < 0 || dbid >= server.dbnum) return 1;
    serverDb *db = dbarray[dbid];
    if (!db) return 1;
    sds v = objectGetVal(auxval);
    size_t pos = 0, len = sdslen(v);
    while (pos + 4 <= len) {
        unsigned char *b = (unsigned char *)v + pos;
        uint32_t klen = (uint32_t)b[0] | ((uint32_t)b[1] << 8) | ((uint32_t)b[2] << 16) | ((uint32_t)b[3] << 24);
        pos += 4;
        if (klen > len - pos) break;
        sds k = sdsnewlen(v + pos, klen);
        pos += klen;
        /* Only keys that were actually loaded keep their protection. */
        if (dbFind(db, k) != NULL) blessSetFlag(db, k, 1);
        sdsfree(k);
    }
    return 1;
}

/* AOF rewrite: re-create protection after the keys of the current DB. */
int blessRewriteAppendOnlyFile(rio *aof, serverDb *db) {
    if (!db->blessed || hashtableSize(db->blessed) == 0) return 1;
    hashtableIterator it;
    void *entry;
    int ok = 1;
    hashtableInitIterator(&it, db->blessed, 0);
    while (ok && hashtableNext(&it, &entry)) {
        sds k = entry;
        ok = rioWriteBulkCount(aof, '*', 4) && rioWriteBulkString(aof, "BLESS", 5) &&
             rioWriteBulkString(aof, "SET", 3) && rioWriteBulkString(aof, k, sdslen(k)) &&
             rioWriteBulkString(aof, BLESS_FLAG_NAME, strlen(BLESS_FLAG_NAME));
    }
    hashtableCleanupIterator(&it);
    return ok;
}
