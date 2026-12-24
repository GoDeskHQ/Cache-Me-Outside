/*
 * Idempotent stream producers (IDMP).
 *
 * XADD key ... IDMP pid iid ... *   adds the entry once per (pid, iid); while
 * the pair is remembered a repeated XADD adds nothing and replies with the ID
 * of the original entry. IDMPAUTO pid derives iid from the field/value pairs.
 *
 * Per stream: a duration (seconds an iid is remembered) and a maximum number
 * of iids per producer; when it is reached the oldest iid of that producer is
 * forgotten. Defaults come from stream-idmp-duration / stream-idmp-maxsize and
 * can be changed per stream with XCFGSET, which also clears what is
 * remembered. XIDMPRECORD re-creates a remembered pair (AOF replay).
 *
 * Persistence: RDB files carry the state of every stream that has it in one
 * auxiliary field ("cmo-idmp") written after the keys and ignored by readers
 * that do not know it; AOF rewrite emits XCFGSET + XIDMPRECORD after the
 * stream. Remembered pairs restart their duration when loaded.
 */

#include "server.h"
#include "stream.h"
#include "cmo_digest.h"

typedef struct idmpRecord {
    sds iid;
    streamID id;
    mstime_t added;
} idmpRecord;

typedef struct idmpProducer {
    list *records; /* idmpRecord *, oldest first */
    rax *byiid;    /* iid -> listNode * in records */
} idmpProducer;

typedef struct streamIdmp {
    long long duration; /* seconds */
    long long maxsize;  /* iids per producer */
    rax *producers;     /* pid -> idmpProducer * */
    unsigned long long iids_tracked;
    unsigned long long iids_added;
    unsigned long long iids_duplicates;
} streamIdmp;

static void idmpRecordFree(void *p) {
    idmpRecord *r = p;
    sdsfree(r->iid);
    zfree(r);
}

static void idmpProducerFree(void *p) {
    idmpProducer *pr = p;
    listRelease(pr->records);
    raxFree(pr->byiid);
    zfree(pr);
}

static void idmpClearProducers(streamIdmp *st) {
    raxFreeWithCallback(st->producers, idmpProducerFree);
    st->producers = raxNew();
    st->iids_tracked = 0;
}

void streamIdmpFree(stream *s) {
    if (!s->idmp) return;
    raxFreeWithCallback(s->idmp->producers, idmpProducerFree);
    zfree(s->idmp);
    s->idmp = NULL;
}

static streamIdmp *idmpGetOrCreate(stream *s) {
    if (!s->idmp) {
        s->idmp = zcalloc(sizeof(streamIdmp));
        s->idmp->duration = server.stream_idmp_duration;
        s->idmp->maxsize = server.stream_idmp_maxsize;
        s->idmp->producers = raxNew();
    }
    return s->idmp;
}

static idmpProducer *idmpProducerGet(streamIdmp *st, sds pid, int create) {
    void *p;
    if (raxFind(st->producers, (unsigned char *)pid, sdslen(pid), &p)) return p;
    if (!create) return NULL;
    idmpProducer *pr = zmalloc(sizeof(*pr));
    pr->records = listCreate();
    listSetFreeMethod(pr->records, idmpRecordFree);
    pr->byiid = raxNew();
    raxInsert(st->producers, (unsigned char *)pid, sdslen(pid), pr, NULL);
    return pr;
}

static void idmpDropOldest(streamIdmp *st, idmpProducer *pr) {
    listNode *ln = listFirst(pr->records);
    idmpRecord *r = listNodeValue(ln);
    raxRemove(pr->byiid, (unsigned char *)r->iid, sdslen(r->iid), NULL);
    listDelNode(pr->records, ln);
    st->iids_tracked--;
}

/* Forget iids older than the duration (records are in insertion order). */
static void idmpExpire(streamIdmp *st, idmpProducer *pr, mstime_t now) {
    while (listLength(pr->records)) {
        idmpRecord *r = listNodeValue(listFirst(pr->records));
        if (r->added + st->duration * 1000 > now) break;
        idmpDropOldest(st, pr);
    }
}

/* If (pid, iid) is remembered, store its entry ID in *id and return 1. */
int streamIdmpLookup(stream *s, sds pid, sds iid, streamID *id) {
    if (!s->idmp) return 0;
    idmpProducer *pr = idmpProducerGet(s->idmp, pid, 0);
    if (!pr) return 0;
    idmpExpire(s->idmp, pr, commandTimeSnapshot());
    void *ln;
    if (!raxFind(pr->byiid, (unsigned char *)iid, sdslen(iid), &ln)) return 0;
    *id = ((idmpRecord *)listNodeValue((listNode *)ln))->id;
    return 1;
}

static void idmpRemember(stream *s, sds pid, sds iid, streamID *id, mstime_t now) {
    streamIdmp *st = idmpGetOrCreate(s);
    idmpProducer *pr = idmpProducerGet(st, pid, 1);
    idmpExpire(st, pr, now);
    while ((long long)listLength(pr->records) >= st->maxsize) idmpDropOldest(st, pr);
    idmpRecord *r = zmalloc(sizeof(*r));
    r->iid = sdsdup(iid);
    r->id = *id;
    r->added = now;
    listAddNodeTail(pr->records, r);
    raxInsert(pr->byiid, (unsigned char *)r->iid, sdslen(r->iid), listLast(pr->records), NULL);
    st->iids_tracked++;
}

void streamIdmpRecordAdded(stream *s, sds pid, sds iid, streamID *id) {
    idmpRemember(s, pid, iid, id, commandTimeSnapshot());
    s->idmp->iids_added++;
}

void streamIdmpNoteDuplicate(stream *s) {
    if (s->idmp) s->idmp->iids_duplicates++;
}

/* iid for IDMPAUTO: digest of the field/value pairs (length-prefixed so the
 * split between arguments is part of the content). */
sds streamIdmpAutoIid(robj **argv, int argc) {
    sds buf = sdsempty();
    for (int i = 0; i < argc; i++) {
        robj *o = getDecodedObject(argv[i]);
        sds v = objectGetVal(o);
        uint64_t len = sdslen(v);
        buf = sdscatlen(buf, &len, sizeof(len));
        buf = sdscatlen(buf, v, sdslen(v));
        decrRefCount(o);
    }
    char hex[CMO_DIGEST_HEX_LEN + 1];
    cmoDigestHex(buf, sdslen(buf), hex);
    sdsfree(buf);
    return sdsnew(hex);
}

/* Extra XINFO STREAM fields; returns how many pairs were added (0 or 6). */
int streamIdmpInfoFieldCount(stream *s) {
    return s->idmp ? 6 : 0;
}

void streamIdmpReplyInfo(client *c, stream *s) {
    if (!s->idmp) return;
    addReplyBulkCString(c, "idmp-duration");
    addReplyLongLong(c, s->idmp->duration);
    addReplyBulkCString(c, "idmp-maxsize");
    addReplyLongLong(c, s->idmp->maxsize);
    addReplyBulkCString(c, "pids-tracked");
    addReplyLongLong(c, (long long)raxSize(s->idmp->producers));
    addReplyBulkCString(c, "iids-tracked");
    addReplyLongLong(c, (long long)s->idmp->iids_tracked);
    addReplyBulkCString(c, "iids-added");
    addReplyLongLong(c, (long long)s->idmp->iids_added);
    addReplyBulkCString(c, "iids-duplicates");
    addReplyLongLong(c, (long long)s->idmp->iids_duplicates);
}

/* XCFGSET key [IDMP-DURATION seconds] [IDMP-MAXSIZE count] */
void xcfgsetCommand(client *c) {
    long long duration = -1, maxsize = -1;
    for (int j = 2; j < c->argc; j++) {
        char *opt = objectGetVal(c->argv[j]);
        if (!strcasecmp(opt, "IDMP-DURATION") && j + 1 < c->argc) {
            if (getLongLongFromObject(c->argv[++j], &duration) != C_OK || duration < 1 || duration > 86400) {
                addReplyError(c, "invalid duration");
                return;
            }
        } else if (!strcasecmp(opt, "IDMP-MAXSIZE") && j + 1 < c->argc) {
            if (getLongLongFromObject(c->argv[++j], &maxsize) != C_OK || maxsize < 1 || maxsize > 10000) {
                addReplyError(c, "invalid maxsize");
                return;
            }
        } else {
            addReplyErrorObject(c, shared.syntaxerr);
            return;
        }
    }
    if (duration == -1 && maxsize == -1) {
        addReplyErrorObject(c, shared.syntaxerr);
        return;
    }
    robj *o = lookupKeyWrite(c->db, c->argv[1]);
    if (o == NULL) {
        addReplyError(c, "no such key");
        return;
    }
    if (checkType(c, o, OBJ_STREAM)) return;
    stream *s = objectGetVal(o);
    streamIdmp *st = idmpGetOrCreate(s);
    if (duration != -1) st->duration = duration;
    if (maxsize != -1) st->maxsize = maxsize;
    idmpClearProducers(st);
    signalModifiedKey(c, c->db, c->argv[1]);
    server.dirty++;
    addReply(c, shared.ok);
}

/* XIDMPRECORD key pid iid stream-id
 * Remember that (pid, iid) produced the existing entry stream-id. Used when
 * the AOF is replayed. */
void xidmprecordCommand(client *c) {
    robj *o = lookupKeyWrite(c->db, c->argv[1]);
    if (o == NULL) {
        addReplyError(c, "no such key");
        return;
    }
    if (checkType(c, o, OBJ_STREAM)) return;
    sds pid = objectGetVal(c->argv[2]), iid = objectGetVal(c->argv[3]);
    if (sdslen(pid) == 0 || sdslen(iid) == 0) {
        addReplyError(c, "pid and iid must not be empty");
        return;
    }
    streamID id;
    if (streamParseStrictIDOrReply(c, c->argv[4], &id, 0, NULL) != C_OK) return;
    stream *s = objectGetVal(o);
    streamID found;
    int64_t numfields;
    streamIterator si;
    streamIteratorStart(&si, s, &id, &id, 0);
    int exists = streamIteratorGetID(&si, &found, &numfields);
    streamIteratorStop(&si);
    if (!exists) {
        addReplyError(c, "the entry does not exist in the stream");
        return;
    }
    streamID prev;
    if (streamIdmpLookup(s, pid, iid, &prev)) {
        if (streamCompareID(&prev, &id) == 0) {
            addReply(c, shared.ok);
        } else {
            addReplyError(c, "the pid and iid already refer to another entry");
        }
        return;
    }
    idmpRemember(s, pid, iid, &id, commandTimeSnapshot());
    server.dirty++;
    addReply(c, shared.ok);
}

/* ---- AOF rewrite ---- */
int streamIdmpRewrite(rio *r, robj *key, stream *s) {
    if (!s->idmp) return 1;
    sds k = objectGetVal(key);
    char dbuf[32], mbuf[32];
    int dlen = ll2string(dbuf, sizeof(dbuf), s->idmp->duration);
    int mlen = ll2string(mbuf, sizeof(mbuf), s->idmp->maxsize);
    if (!rioWriteBulkCount(r, '*', 6) || !rioWriteBulkString(r, "XCFGSET", 7) ||
        !rioWriteBulkString(r, k, sdslen(k)) || !rioWriteBulkString(r, "IDMP-DURATION", 13) ||
        !rioWriteBulkString(r, dbuf, dlen) || !rioWriteBulkString(r, "IDMP-MAXSIZE", 12) ||
        !rioWriteBulkString(r, mbuf, mlen))
        return 0;
    raxIterator ri;
    raxStart(&ri, s->idmp->producers);
    raxSeek(&ri, "^", NULL, 0);
    int ok = 1;
    while (ok && raxNext(&ri)) {
        idmpProducer *pr = ri.data;
        listIter li;
        listNode *ln;
        listRewind(pr->records, &li);
        while (ok && (ln = listNext(&li)) != NULL) {
            idmpRecord *rec = listNodeValue(ln);
            char idbuf[64];
            int idlen = snprintf(idbuf, sizeof(idbuf), "%" PRIu64 "-%" PRIu64, rec->id.ms, rec->id.seq);
            ok = rioWriteBulkCount(r, '*', 5) && rioWriteBulkString(r, "XIDMPRECORD", 11) &&
                 rioWriteBulkString(r, k, sdslen(k)) && rioWriteBulkString(r, (char *)ri.key, ri.key_len) &&
                 rioWriteBulkString(r, rec->iid, sdslen(rec->iid)) && rioWriteBulkString(r, idbuf, idlen);
        }
    }
    raxStop(&ri);
    return ok;
}

/* ---- RDB ----
 * While a snapshot is written, streams with IDMP state append a record to a
 * buffer: u32 dbid, u32 keylen, key, then the state. The buffer is written as
 * one auxiliary field in the footer. */

static sds idmp_rdb_buf = NULL;

static sds idmpCatU64(sds b, uint64_t v) {
    return sdscatlen(b, &v, sizeof(v));
}
static sds idmpCatU32(sds b, uint32_t v) {
    return sdscatlen(b, &v, sizeof(v));
}
static sds idmpCatStr(sds b, const char *p, size_t len) {
    b = idmpCatU32(b, (uint32_t)len);
    return sdscatlen(b, p, len);
}

void streamIdmpRdbBegin(void) {
    sdsfree(idmp_rdb_buf);
    idmp_rdb_buf = NULL;
}

void streamIdmpRdbNoteKey(int dbid, robj *key, robj *val) {
    if (val->type != OBJ_STREAM) return;
    stream *s = objectGetVal(val);
    if (!s->idmp) return;
    if (!idmp_rdb_buf) idmp_rdb_buf = sdsempty();
    sds b = idmp_rdb_buf;
    sds k = objectGetVal(key);
    b = idmpCatU32(b, (uint32_t)dbid);
    b = idmpCatStr(b, k, sdslen(k));
    b = idmpCatU64(b, (uint64_t)s->idmp->duration);
    b = idmpCatU64(b, (uint64_t)s->idmp->maxsize);
    b = idmpCatU64(b, s->idmp->iids_added);
    b = idmpCatU64(b, s->idmp->iids_duplicates);
    b = idmpCatU32(b, (uint32_t)raxSize(s->idmp->producers));
    raxIterator ri;
    raxStart(&ri, s->idmp->producers);
    raxSeek(&ri, "^", NULL, 0);
    while (raxNext(&ri)) {
        idmpProducer *pr = ri.data;
        b = idmpCatStr(b, (char *)ri.key, ri.key_len);
        b = idmpCatU32(b, (uint32_t)listLength(pr->records));
        listIter li;
        listNode *ln;
        listRewind(pr->records, &li);
        while ((ln = listNext(&li)) != NULL) {
            idmpRecord *rec = listNodeValue(ln);
            b = idmpCatStr(b, rec->iid, sdslen(rec->iid));
            b = idmpCatU64(b, rec->id.ms);
            b = idmpCatU64(b, rec->id.seq);
        }
    }
    raxStop(&ri);
    idmp_rdb_buf = b;
}

ssize_t rdbSaveAuxField(rio *rdb, void *key, size_t keylen, void *val, size_t vallen);

int streamIdmpRdbSave(rio *rdb) {
    int ret = C_OK;
    if (idmp_rdb_buf && sdslen(idmp_rdb_buf)) {
        if (rdbSaveAuxField(rdb, "cmo-idmp", 8, idmp_rdb_buf, sdslen(idmp_rdb_buf)) == -1) ret = C_ERR;
    }
    streamIdmpRdbBegin();
    return ret;
}

typedef struct {
    const unsigned char *p;
    size_t left;
    int bad;
} idmpReader;

static uint64_t idmpReadU64(idmpReader *r) {
    uint64_t v = 0;
    if (r->left < sizeof(v)) {
        r->bad = 1;
        return 0;
    }
    memcpy(&v, r->p, sizeof(v));
    r->p += sizeof(v);
    r->left -= sizeof(v);
    return v;
}
static uint32_t idmpReadU32(idmpReader *r) {
    uint32_t v = 0;
    if (r->left < sizeof(v)) {
        r->bad = 1;
        return 0;
    }
    memcpy(&v, r->p, sizeof(v));
    r->p += sizeof(v);
    r->left -= sizeof(v);
    return v;
}
static sds idmpReadStr(idmpReader *r) {
    uint32_t len = idmpReadU32(r);
    if (r->bad || r->left < len) {
        r->bad = 1;
        return NULL;
    }
    sds s = sdsnewlen(r->p, len);
    r->p += len;
    r->left -= len;
    return s;
}

/* Returns 1 when the aux field was ours. */
int streamIdmpRdbLoadAux(serverDb **dbarray, robj *auxkey, robj *auxval) {
    if (strcmp(objectGetVal(auxkey), "cmo-idmp")) return 0;
    sds v = objectGetVal(auxval);
    idmpReader r = {(const unsigned char *)v, sdslen(v), 0};
    mstime_t now = mstime();
    while (r.left && !r.bad) {
        uint32_t dbid = idmpReadU32(&r);
        sds key = idmpReadStr(&r);
        long long duration = (long long)idmpReadU64(&r);
        long long maxsize = (long long)idmpReadU64(&r);
        uint64_t added = idmpReadU64(&r), dups = idmpReadU64(&r);
        uint32_t nprod = idmpReadU32(&r);
        if (r.bad) {
            sdsfree(key);
            break;
        }
        robj *o = (dbid < (uint32_t)server.dbnum && dbarray[dbid]) ? dbFind(dbarray[dbid], key) : NULL;
        stream *s = (o && o->type == OBJ_STREAM) ? objectGetVal(o) : NULL;
        if (s) {
            streamIdmp *st = idmpGetOrCreate(s);
            st->duration = duration;
            st->maxsize = maxsize;
            st->iids_added = added;
            st->iids_duplicates = dups;
        }
        for (uint32_t i = 0; i < nprod && !r.bad; i++) {
            sds pid = idmpReadStr(&r);
            uint32_t nrec = idmpReadU32(&r);
            for (uint32_t j = 0; j < nrec && !r.bad; j++) {
                sds iid = idmpReadStr(&r);
                streamID id;
                id.ms = idmpReadU64(&r);
                id.seq = idmpReadU64(&r);
                if (!r.bad && s && pid) idmpRemember(s, pid, iid, &id, now);
                sdsfree(iid);
            }
            sdsfree(pid);
        }
        sdsfree(key);
    }
    if (r.bad) serverLog(LL_WARNING, "Ignoring a truncated stream idempotency record in the RDB file");
    return 1;
}
