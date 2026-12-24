/*
 * HIMPORT: build hashes from per-connection field-name lists ("fieldsets").
 *
 *   HIMPORT PREPARE name field [field ...]   define or replace a fieldset
 *   HIMPORT SET key name value [value ...]   overwrite key with a hash whose
 *                                            fields are the fieldset, in order
 *   HIMPORT DISCARD name                     drop one fieldset (1 / 0)
 *   HIMPORT DISCARDALL                       drop all, reply with the count
 *
 * Fieldsets belong to the connection: other clients cannot see them, and they
 * are dropped on RESET and when the connection closes. Hashes written by
 * HIMPORT SET are ordinary hashes; there is no shared field-name storage yet.
 * Because a replica or the AOF has no fieldsets, HIMPORT SET is propagated as
 * DEL key + HSET key field value ... .
 */

#include "server.h"

typedef struct himportFieldset {
    sds name;
    int numfields;
    sds *fields;
} himportFieldset;

static void himportFieldsetFree(void *ptr) {
    himportFieldset *fs = ptr;
    sdsfree(fs->name);
    for (int i = 0; i < fs->numfields; i++) sdsfree(fs->fields[i]);
    zfree(fs->fields);
    zfree(fs);
}

static listNode *himportFind(client *c, sds name) {
    if (!c->himport_fieldsets) return NULL;
    listIter li;
    listNode *ln;
    listRewind(c->himport_fieldsets, &li);
    while ((ln = listNext(&li)) != NULL) {
        himportFieldset *fs = listNodeValue(ln);
        if (!sdscmp(fs->name, name)) return ln;
    }
    return NULL;
}

/* Called on RESET and when the client is freed. */
void himportFreeClientState(client *c) {
    if (c->himport_fieldsets) {
        listRelease(c->himport_fieldsets);
        c->himport_fieldsets = NULL;
    }
}

static void himportPrepare(client *c) {
    sds name = objectGetVal(c->argv[2]);
    int numfields = c->argc - 3;

    for (int i = 3; i < c->argc; i++) {
        for (int j = i + 1; j < c->argc; j++) {
            if (!sdscmp(objectGetVal(c->argv[i]), objectGetVal(c->argv[j]))) {
                addReplyError(c, "duplicate field in fieldset");
                return;
            }
        }
    }

    himportFieldset *fs = zmalloc(sizeof(*fs));
    fs->name = sdsdup(name);
    fs->numfields = numfields;
    fs->fields = zmalloc(sizeof(sds) * numfields);
    for (int i = 0; i < numfields; i++) fs->fields[i] = sdsdup(objectGetVal(c->argv[3 + i]));

    if (!c->himport_fieldsets) {
        c->himport_fieldsets = listCreate();
        listSetFreeMethod(c->himport_fieldsets, himportFieldsetFree);
    }
    listNode *old = himportFind(c, name);
    if (old) listDelNode(c->himport_fieldsets, old);
    listAddNodeTail(c->himport_fieldsets, fs);
    addReply(c, shared.ok);
}

static void himportSet(client *c) {
    robj *key = c->argv[2];
    listNode *ln = himportFind(c, objectGetVal(c->argv[3]));
    if (!ln) {
        addReplyError(c, "no such fieldset");
        return;
    }
    himportFieldset *fs = listNodeValue(ln);
    int numvalues = c->argc - 4;
    if (numvalues != fs->numfields) {
        addReplyError(c, "number of values does not match the number of fields in the fieldset");
        return;
    }

    /* Build field/value pairs as objects so the usual size-based encoding
     * choice applies, then store the new hash over whatever was there. */
    int argc = 2 + 2 * numvalues;
    robj **argv = zmalloc(sizeof(robj *) * argc);
    argv[0] = createStringObject("HSET", 4);
    argv[1] = key;
    incrRefCount(key);
    for (int i = 0; i < numvalues; i++) {
        argv[2 + 2 * i] = createRawStringObject(fs->fields[i], sdslen(fs->fields[i]));
        argv[3 + 2 * i] = c->argv[4 + i];
        incrRefCount(c->argv[4 + i]);
    }

    robj *o = createHashObject();
    hashTypeTryConversion(o, argv, 2, argc - 1);
    for (int j = 2; j < argc; j += 2) {
        hashTypeSet(o, objectGetVal(argv[j]), objectGetVal(argv[j + 1]), EXPIRY_NONE, HASH_SET_COPY, NULL);
    }
    setKey(c, c->db, key, &o, 0);
    notifyKeyspaceEvent(NOTIFY_HASH, "hset", key, c->db->id);
    server.dirty++;

    /* Replicas and the AOF have no fieldsets: send DEL + HSET instead. */
    robj *delargv[2] = {shared.del, key};
    alsoPropagate(c->db->id, delargv, 2, PROPAGATE_AOF | PROPAGATE_REPL, c->slot);
    alsoPropagate(c->db->id, argv, argc, PROPAGATE_AOF | PROPAGATE_REPL, c->slot);
    preventCommandPropagation(c);

    for (int i = 0; i < argc; i++) decrRefCount(argv[i]);
    zfree(argv);
    addReply(c, shared.ok);
}

static void himportDiscard(client *c) {
    listNode *ln = himportFind(c, objectGetVal(c->argv[2]));
    if (ln) listDelNode(c->himport_fieldsets, ln);
    addReply(c, ln ? shared.cone : shared.czero);
}

static void himportDiscardAll(client *c) {
    long long n = c->himport_fieldsets ? (long long)listLength(c->himport_fieldsets) : 0;
    himportFreeClientState(c);
    addReplyLongLong(c, n);
}

void himportCommand(client *c) {
    char *sub = objectGetVal(c->argv[1]);
    if (!strcasecmp(sub, "PREPARE") && c->argc >= 4) {
        himportPrepare(c);
    } else if (!strcasecmp(sub, "SET") && c->argc >= 5) {
        himportSet(c);
    } else if (!strcasecmp(sub, "DISCARD") && c->argc == 3) {
        himportDiscard(c);
    } else if (!strcasecmp(sub, "DISCARDALL") && c->argc == 2) {
        himportDiscardAll(c);
    } else {
        addReplySubcommandSyntaxError(c);
    }
}
