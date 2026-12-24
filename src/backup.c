/*
 * BACKUP: consistent on-disk backups built from the multi-part AOF.
 *
 *   BACKUP START     take a new BASE (AOF rewrite) and start a backup
 *   BACKUP STATUS    state, error, start_time, end_time
 *   BACKUP SEAL      make the backup complete and restorable
 *   BACKUP LIST      absolute paths of the backup's files
 *   BACKUP ABORT     give up on a running backup (state "failed")
 *   BACKUP CLEANUP   delete a sealed or failed backup's files (back to "idle")
 *   BACKUP HELP
 *
 * States: idle -> pending -> snapshotting -> incrementing -> sealed, and
 * failed from pending/snapshotting/incrementing (error or ABORT).
 *
 * Files live in <dir>/<backupdirname> and are hard links to the AOF files, so
 * taking a backup copies no data:
 *  - START needs appendonly yes and an empty (or missing) backup directory. It
 *    starts an AOF rewrite (or waits for a running child); when the new BASE
 *    exists it is linked into the backup directory: state "incrementing".
 *  - SEAL flushes and fsyncs the AOF, links every INCR file that follows the
 *    BASE, then rotates to a new INCR file so the linked ones never change
 *    again, and writes a standalone manifest next to them.
 *  - Another AOF rewrite while incrementing replaces the BASE the backup is
 *    built on, so it fails the backup ("AOF rewrite during backup").
 *  - backup-sealed-ttl > 0 deletes a sealed backup that many seconds after
 *    SEAL. A restart forgets the state (the files stay on disk).
 *
 * Restore: point preload-file at aof:<backupdir>/<manifest>, or copy the
 * backup directory over the AOF directory.
 */

#include "server.h"

#include <dirent.h>
#include <sys/stat.h>
#include <unistd.h>

int openNewIncrAofForAppend(void);

typedef enum {
    BACKUP_IDLE = 0,
    BACKUP_PENDING,
    BACKUP_SNAPSHOTTING,
    BACKUP_INCREMENTING,
    BACKUP_SEALED,
    BACKUP_FAILED
} backupState;

static const char *backupStateName[] = {"idle", "pending", "snapshotting", "incrementing", "sealed", "failed"};

static struct {
    backupState state;
    sds error;
    long long start_time, end_time; /* unix seconds; 0 when unset */
    sds start_base;                 /* BASE file name when START ran */
    sds base;                       /* linked BASE file name */
    long long base_seq;
    list *incr;                     /* aofInfo* of linked INCR files (after SEAL) */
    sds manifest;                   /* manifest file name (after SEAL) */
} bk = {BACKUP_IDLE, NULL, 0, 0, NULL, NULL, 0, NULL, NULL};

static void aofInfoListFree(void *p) {
    aofInfo *ai = p;
    sdsfree(ai->file_name);
    zfree(ai);
}

int backupInProgress(void) {
    return bk.state == BACKUP_PENDING || bk.state == BACKUP_SNAPSHOTTING || bk.state == BACKUP_INCREMENTING;
}

static sds currentBaseName(void) {
    if (!server.aof_manifest || !server.aof_manifest->base_aof_info) return NULL;
    return server.aof_manifest->base_aof_info->file_name;
}

static void backupResetFiles(void) {
    sdsfree(bk.start_base);
    sdsfree(bk.base);
    sdsfree(bk.manifest);
    bk.start_base = bk.base = bk.manifest = NULL;
    if (bk.incr) listRelease(bk.incr);
    bk.incr = NULL;
}

static void backupFail(const char *fmt, ...) {
    va_list ap;
    va_start(ap, fmt);
    sdsfree(bk.error);
    bk.error = sdscatvprintf(sdsempty(), fmt, ap);
    va_end(ap);
    bk.state = BACKUP_FAILED;
    bk.end_time = time(NULL);
    serverLog(LL_WARNING, "BACKUP failed: %s", bk.error);
}

static sds backupPath(const char *name) {
    return sdscatfmt(sdsempty(), "%s/%s", server.backupdirname, name);
}

static sds backupAbsPath(const char *name) {
    char cwd[PATH_MAX];
    if (getcwd(cwd, sizeof(cwd)) == NULL) cwd[0] = '\0';
    return sdscatfmt(sdsempty(), "%s/%s/%s", cwd, server.backupdirname, name);
}

static int backupLink(const char *aofname) {
    sds src = makePath(server.aof_dirname, (char *)aofname);
    sds dst = backupPath(aofname);
    int ret = link(src, dst);
    if (ret == -1 && errno == EEXIST) ret = 0;
    if (ret == -1) backupFail("can't link %s into %s: %s", src, server.backupdirname, strerror(errno));
    sdsfree(src);
    sdsfree(dst);
    return ret;
}

/* Remove every regular file in the backup directory, then the directory. */
static int backupRemoveDir(void) {
    DIR *d = opendir(server.backupdirname);
    if (!d) return errno == ENOENT ? 0 : -1;
    struct dirent *de;
    int ok = 0;
    while ((de = readdir(d)) != NULL) {
        if (!strcmp(de->d_name, ".") || !strcmp(de->d_name, "..")) continue;
        sds p = backupPath(de->d_name);
        if (unlink(p) == -1) ok = -1;
        sdsfree(p);
    }
    closedir(d);
    if (rmdir(server.backupdirname) == -1 && errno != ENOENT) ok = -1;
    return ok;
}

/* 1 when the directory is missing or empty. */
static int backupDirIsEmpty(void) {
    DIR *d = opendir(server.backupdirname);
    if (!d) return errno == ENOENT;
    struct dirent *de;
    int empty = 1;
    while ((de = readdir(d)) != NULL) {
        if (strcmp(de->d_name, ".") && strcmp(de->d_name, "..")) {
            empty = 0;
            break;
        }
    }
    closedir(d);
    return empty;
}

/* Called from serverCron. Drives pending -> snapshotting -> incrementing,
 * watches for a competing rewrite, and expires sealed backups. */
void backupCron(void) {
    if (bk.state == BACKUP_SEALED && server.backup_sealed_ttl > 0 && time(NULL) - bk.end_time >= server.backup_sealed_ttl) {
        serverLog(LL_NOTICE, "BACKUP: removing sealed backup after backup-sealed-ttl");
        backupRemoveDir();
        backupResetFiles();
        bk.state = BACKUP_IDLE;
        return;
    }
    if (!backupInProgress()) return;
    if (server.aof_state != AOF_ON) {
        backupFail("appendonly was turned off");
        return;
    }
    sds base = currentBaseName();
    if (bk.state == BACKUP_PENDING || bk.state == BACKUP_SNAPSHOTTING) {
        if (base && (!bk.start_base || strcmp(base, bk.start_base))) {
            /* A new BASE: link it, from now on INCR files accumulate. */
            if (backupLink(base) == -1) return;
            bk.base = sdsdup(base);
            bk.base_seq = server.aof_manifest->base_aof_info->file_seq;
            bk.state = BACKUP_INCREMENTING;
            serverLog(LL_NOTICE, "BACKUP: base %s linked, incrementing", base);
            return;
        }
        int aof_child = server.child_type == CHILD_TYPE_AOF;
        if (bk.state == BACKUP_PENDING && aof_child) bk.state = BACKUP_SNAPSHOTTING;
        if (bk.state == BACKUP_SNAPSHOTTING && !aof_child && !server.aof_rewrite_scheduled)
            backupFail("AOF rewrite for the backup base failed");
        if (bk.state == BACKUP_PENDING && !aof_child && !server.aof_rewrite_scheduled && !hasActiveChildProcess()) {
            if (rewriteAppendOnlyFileBackground() == C_OK)
                bk.state = BACKUP_SNAPSHOTTING;
            else
                backupFail("can't start the AOF rewrite for the backup base");
        }
        return;
    }
    if (bk.state == BACKUP_INCREMENTING && (!base || strcmp(base, bk.base))) backupFail("AOF rewrite during backup");
}

static void backupStart(client *c) {
    if (backupInProgress() || bk.state == BACKUP_SEALED || bk.state == BACKUP_FAILED) {
        addReplyErrorFormat(c, "a backup is %s; use BACKUP CLEANUP first", backupStateName[bk.state]);
        return;
    }
    if (server.aof_state != AOF_ON) {
        addReplyError(c, "BACKUP requires appendonly yes");
        return;
    }
    if (!backupDirIsEmpty()) {
        addReplyErrorFormat(c, "backup directory %s is not empty", server.backupdirname);
        return;
    }
    if (dirCreateIfMissing(server.backupdirname) == -1) {
        addReplyErrorFormat(c, "can't create backup directory %s: %s", server.backupdirname, strerror(errno));
        return;
    }
    backupResetFiles();
    sdsfree(bk.error);
    bk.error = NULL;
    bk.start_time = time(NULL);
    bk.end_time = 0;
    sds base = currentBaseName();
    bk.start_base = base ? sdsdup(base) : NULL;
    if (server.child_type == CHILD_TYPE_AOF) {
        /* A rewrite is already running; its BASE serves the backup. */
        bk.state = BACKUP_SNAPSHOTTING;
    } else if (hasActiveChildProcess()) {
        bk.state = BACKUP_PENDING;
        server.aof_rewrite_scheduled = 1;
    } else if (rewriteAppendOnlyFileBackground() == C_OK) {
        bk.state = BACKUP_SNAPSHOTTING;
    } else {
        backupFail("can't start the AOF rewrite for the backup base");
        addReplyError(c, "can't start the AOF rewrite for the backup base");
        return;
    }
    serverLog(LL_NOTICE, "BACKUP started into %s", server.backupdirname);
    addReply(c, shared.ok);
}

static void backupSeal(client *c) {
    if (bk.state != BACKUP_INCREMENTING) {
        addReplyErrorFormat(c, "can't seal a backup in state %s", backupStateName[bk.state]);
        return;
    }
    sds base = currentBaseName();
    if (!base || strcmp(base, bk.base)) {
        backupFail("AOF rewrite during backup");
        addReplyError(c, "AOF rewrite during backup; the backup failed");
        return;
    }
    flushAppendOnlyFile(1);
    if (server.aof_fd != -1 && valkey_fsync(server.aof_fd) == -1) {
        backupFail("fsync of the INCR file failed: %s", strerror(errno));
        addReplyError(c, "fsync of the INCR file failed");
        return;
    }
    /* Link every INCR file that follows the BASE. */
    bk.incr = listCreate();
    listSetFreeMethod(bk.incr, aofInfoListFree);
    listIter li;
    listNode *ln;
    listRewind(server.aof_manifest->incr_aof_list, &li);
    while ((ln = listNext(&li)) != NULL) {
        aofInfo *ai = ln->value;
        if (backupLink(ai->file_name) == -1) {
            addReplyErrorFormat(c, "%s", bk.error);
            return;
        }
        aofInfo *copy = zmalloc(sizeof(*copy));
        copy->file_name = sdsdup(ai->file_name);
        copy->file_seq = ai->file_seq;
        copy->file_type = ai->file_type;
        listAddNodeTail(bk.incr, copy);
    }
    /* Freeze the linked INCR files: new writes go to a fresh one. */
    if (openNewIncrAofForAppend() != C_OK) {
        backupFail("can't rotate the INCR file");
        addReplyError(c, "can't rotate the INCR file; the backup failed");
        return;
    }
    /* Standalone manifest: BASE + the linked INCR files. */
    sds m = sdscatprintf(sdsempty(), "file %s seq %lld type b\n", bk.base, bk.base_seq);
    listRewind(bk.incr, &li);
    while ((ln = listNext(&li)) != NULL) {
        aofInfo *ai = ln->value;
        m = sdscatprintf(m, "file %s seq %lld type i\n", ai->file_name, ai->file_seq);
    }
    bk.manifest = sdscatfmt(sdsempty(), "%s.manifest", server.aof_filename);
    sds mpath = backupPath(bk.manifest);
    FILE *fp = fopen(mpath, "w");
    int ok = fp && fwrite(m, 1, sdslen(m), fp) == sdslen(m) && fflush(fp) == 0 && valkey_fsync(fileno(fp)) == 0;
    if (fp) fclose(fp);
    if (ok) fsyncFileDir(mpath);
    sdsfree(m);
    sdsfree(mpath);
    if (!ok) {
        backupFail("can't write the backup manifest: %s", strerror(errno));
        addReplyError(c, "can't write the backup manifest; the backup failed");
        return;
    }
    bk.state = BACKUP_SEALED;
    bk.end_time = time(NULL);
    serverLog(LL_NOTICE, "BACKUP sealed in %s", server.backupdirname);
    addReply(c, shared.ok);
}

static void backupList(client *c) {
    if (bk.state == BACKUP_IDLE) {
        addReply(c, shared.emptyarray);
        return;
    }
    list *names = listCreate();
    if (bk.base) listAddNodeTail(names, bk.base);
    if (bk.state == BACKUP_SEALED) {
        listIter li;
        listNode *ln;
        listRewind(bk.incr, &li);
        while ((ln = listNext(&li)) != NULL) listAddNodeTail(names, ((aofInfo *)ln->value)->file_name);
        listAddNodeTail(names, bk.manifest);
    }
    addReplyArrayLen(c, listLength(names));
    listIter li;
    listNode *ln;
    listRewind(names, &li);
    while ((ln = listNext(&li)) != NULL) {
        sds p = backupAbsPath(ln->value);
        addReplyBulkSds(c, p);
    }
    listRelease(names);
}

static void backupStatus(client *c) {
    addReplyMapLen(c, 4);
    addReplyBulkCString(c, "state");
    addReplyBulkCString(c, backupStateName[bk.state]);
    addReplyBulkCString(c, "error");
    if (bk.error)
        addReplyBulkCBuffer(c, bk.error, sdslen(bk.error));
    else
        addReplyNull(c);
    addReplyBulkCString(c, "start_time");
    addReplyLongLong(c, bk.start_time);
    addReplyBulkCString(c, "end_time");
    addReplyLongLong(c, bk.end_time);
}

void backupCommand(client *c) {
    char *sub = objectGetVal(c->argv[1]);
    if (c->argc == 2 && !strcasecmp(sub, "HELP")) {
        const char *help[] = {
            "START", "    Start a backup: a new AOF base, then incremental files.",
            "STATUS", "    Return state, error, start_time and end_time.",
            "SEAL", "    Complete the running backup and write its manifest.",
            "LIST", "    Return the absolute paths of the backup files.",
            "ABORT", "    Stop the running backup; its state becomes failed.",
            "CLEANUP", "    Delete the files of a sealed or failed backup.",
            NULL};
        addReplyHelp(c, help);
    } else if (!strcasecmp(sub, "START")) {
        backupStart(c);
    } else if (!strcasecmp(sub, "STATUS")) {
        backupStatus(c);
    } else if (!strcasecmp(sub, "SEAL")) {
        backupSeal(c);
    } else if (!strcasecmp(sub, "LIST")) {
        backupList(c);
    } else if (!strcasecmp(sub, "ABORT")) {
        if (!backupInProgress()) {
            addReplyErrorFormat(c, "no backup in progress (state %s)", backupStateName[bk.state]);
            return;
        }
        backupFail("aborted");
        addReply(c, shared.ok);
    } else if (!strcasecmp(sub, "CLEANUP")) {
        if (bk.state != BACKUP_SEALED && bk.state != BACKUP_FAILED) {
            addReplyErrorFormat(c, "can't clean up a backup in state %s", backupStateName[bk.state]);
            return;
        }
        if (backupRemoveDir() == -1) {
            addReplyErrorFormat(c, "can't remove %s: %s", server.backupdirname, strerror(errno));
            return;
        }
        backupResetFiles();
        sdsfree(bk.error);
        bk.error = NULL;
        bk.state = BACKUP_IDLE;
        bk.start_time = bk.end_time = 0;
        addReply(c, shared.ok);
    } else {
        addReplySubcommandSyntaxError(c);
    }
}

/* preload-file: load only this RDB file or AOF manifest at startup, instead of
 * the usual dataset. Any failure aborts startup. With appendonly yes an AOF
 * rewrite is scheduled so the server's own AOF holds the preloaded data. */
int backupPreload(void) {
    const char *v = server.preload_file;
    const char *path = v + 4;
    int ok;
    if (!strncasecmp(v, "rdb:", 4)) {
        rdbSaveInfo rsi = RDB_SAVE_INFO_INIT;
        errno = 0;
        ok = rdbLoad((char *)path, &rsi, RDBFLAGS_NONE) == RDB_OK;
    } else {
        sds mpath = sdsnew(path);
        char *slash = strrchr(mpath, '/');
        sds dir = slash ? sdsnewlen(mpath, slash - mpath) : sdsnew(".");
        aofManifest *am = aofLoadManifestFromFile(mpath);
        char *saved = server.aof_dirname;
        server.aof_dirname = dir;
        int ret = am ? loadAppendOnlyFiles(am) : AOF_FAILED;
        server.aof_dirname = saved;
        if (am) aofManifestFree(am);
        sdsfree(dir);
        sdsfree(mpath);
        ok = ret == AOF_OK || ret == AOF_EMPTY || ret == AOF_TRUNCATED;
    }
    if (!ok) {
        serverLog(LL_WARNING, "preload-file %s could not be loaded, aborting", v);
        return C_ERR;
    }
    serverLog(LL_NOTICE, "Dataset preloaded from %s", v);
    if (server.aof_state == AOF_ON) server.aof_rewrite_scheduled = 1;
    return C_OK;
}
