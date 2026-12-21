/*
 * Copyright (c) GoDesk / Cache Me Outside Contributors
 * All rights reserved.
 * SPDX-License-Identifier: BSD-3-Clause
 */

#include "server.h"
#include "cmo_disk.h"
#include "rdb_forkless.h"

#include <dirent.h>
#include <errno.h>
#include <stdio.h>
#include <string.h>
#include <sys/stat.h>
#include <sys/statvfs.h>
#include <unistd.h>

static cmoDiskStats cached_stats;
static time_t last_stats_refresh = 0;
static time_t last_aof_block_log = 0;
static time_t last_prune_run = 0;

static void cmoDiskSetGuard(int active, const char *reason) {
    server.cmo_disk_guard_active = active ? 1 : 0;
    if (active && reason && reason[0] != '\0') {
        snprintf(server.cmo_disk_guard_reason, sizeof(server.cmo_disk_guard_reason), "%s", reason);
    } else if (!active) {
        snprintf(server.cmo_disk_guard_reason, sizeof(server.cmo_disk_guard_reason), "none");
    }
}

static int cmoIsTempPersistName(const char *name) {
    if (strncmp(name, "temp-", 5) != 0) return 0;
    size_t len = strlen(name);
    if (len > 4 && strcmp(name + len - 4, ".rdb") == 0) return 1;
    if (strncmp(name, "temp-rewriteaof-", 16) == 0 && len > 4 && strcmp(name + len - 4, ".aof") == 0) return 1;
    return 0;
}

static int cmoTempNameBelongsToActiveJob(const char *name) {
    char buf[128];
    if (server.child_pid > 0) {
        snprintf(buf, sizeof(buf), "temp-%d.rdb", (int)server.child_pid);
        if (strcmp(name, buf) == 0) return 1;
        snprintf(buf, sizeof(buf), "temp-rewriteaof-bg-%d.aof", (int)server.child_pid);
        if (strcmp(name, buf) == 0) return 1;
        snprintf(buf, sizeof(buf), "temp-rewriteaof-%d.aof", (int)server.child_pid);
        if (strcmp(name, buf) == 0) return 1;
    }
    snprintf(buf, sizeof(buf), "temp-%d.rdb", (int)getpid());
    if (strcmp(name, buf) == 0 && isSaveInProgress()) return 1;
    if (snapshotForklessInProgress() && strncmp(name, "temp-forkless-", 14) == 0) return 1;
    return 0;
}

static uint64_t cmoDirBytes(const char *dirpath, uint64_t *temp_out) {
    DIR *dir = opendir(dirpath);
    if (!dir) return 0;
    uint64_t total = 0;
    struct dirent *ent;
    char path[MAXPATHLEN];
    struct stat st;

    while ((ent = readdir(dir)) != NULL) {
        if (ent->d_name[0] == '.' &&
            (ent->d_name[1] == '\0' || (ent->d_name[1] == '.' && ent->d_name[2] == '\0'))) {
            continue;
        }
        int n = snprintf(path, sizeof(path), "%s/%s", dirpath, ent->d_name);
        if (n < 0 || (size_t)n >= sizeof(path)) continue;
        if (stat(path, &st) == 0 && S_ISREG(st.st_mode)) {
            uint64_t sz = st.st_size > 0 ? (uint64_t)st.st_size : 0;
            total += sz;
            if (temp_out && cmoIsTempPersistName(ent->d_name)) {
                *temp_out += sz;
            }
        }
    }
    closedir(dir);
    return total;
}

int cmoDiskCollectStats(cmoDiskStats *out) {
    memset(out, 0, sizeof(*out));
    struct statvfs vfs;
    if (statvfs(".", &vfs) != 0) {
        return C_ERR;
    }

    uint64_t frsize = vfs.f_frsize ? (uint64_t)vfs.f_frsize : (uint64_t)vfs.f_bsize;
    out->fs_total_bytes = (uint64_t)vfs.f_blocks * frsize;
    out->fs_free_bytes = (uint64_t)vfs.f_bavail * frsize;

    if (server.cmo_disk_test_free_bytes >= 0) {
        uint64_t fake_free = (uint64_t)server.cmo_disk_test_free_bytes;
        if (out->fs_total_bytes == 0 || fake_free > out->fs_total_bytes) {
            out->fs_total_bytes = fake_free + (1024ULL * 1024ULL * 1024ULL);
        }
        out->fs_free_bytes = fake_free;
    }

    if (out->fs_total_bytes > 0) {
        uint64_t used = out->fs_total_bytes > out->fs_free_bytes
                            ? (out->fs_total_bytes - out->fs_free_bytes)
                            : 0;
        out->fs_used_pct = ((double)used * 100.0) / (double)out->fs_total_bytes;
    }

    struct stat st;
    if (server.rdb_filename && server.rdb_filename[0] != '\0' && stat(server.rdb_filename, &st) == 0 &&
        S_ISREG(st.st_mode) && st.st_size > 0) {
        out->rdb_bytes = (uint64_t)st.st_size;
    }

    if (server.aof_dirname && server.aof_dirname[0] != '\0') {
        out->aof_bytes = cmoDirBytes(server.aof_dirname, &out->temp_bytes);
    }

    /* Count temp persistence files in the current data directory. */
    DIR *dir = opendir(".");
    if (dir) {
        struct dirent *ent;
        while ((ent = readdir(dir)) != NULL) {
            if (!cmoIsTempPersistName(ent->d_name)) continue;
            if (stat(ent->d_name, &st) == 0 && S_ISREG(st.st_mode) && st.st_size > 0) {
                out->temp_bytes += (uint64_t)st.st_size;
            }
        }
        closedir(dir);
    }

    uint64_t warm_bytes = 0;
    if (server.cmo_warm_enabled && server.cmo_warm_file && server.cmo_warm_file[0] != '\0' &&
        stat(server.cmo_warm_file, &st) == 0 && S_ISREG(st.st_mode) && st.st_size > 0) {
        warm_bytes = (uint64_t)st.st_size;
    }

    out->persist_total_bytes = out->rdb_bytes + out->aof_bytes + out->temp_bytes + warm_bytes;
    out->valid = 1;
    cached_stats = *out;
    last_stats_refresh = server.unixtime;
    return C_OK;
}

static int cmoPruneDirTemps(const char *dirpath, int startup, int aggressive, time_t now) {
    DIR *dir = opendir(dirpath);
    if (!dir) return 0;
    int removed = 0;
    struct dirent *ent;
    char path[MAXPATHLEN];
    struct stat st;

    while ((ent = readdir(dir)) != NULL) {
        if (!cmoIsTempPersistName(ent->d_name)) continue;
        if (server.rdb_filename && strcmp(ent->d_name, server.rdb_filename) == 0) continue;
        if (!startup && cmoTempNameBelongsToActiveJob(ent->d_name)) continue;

        int n = snprintf(path, sizeof(path), "%s/%s", dirpath, ent->d_name);
        if (n < 0 || (size_t)n >= sizeof(path)) continue;
        if (stat(path, &st) != 0 || !S_ISREG(st.st_mode)) continue;

        /* Outside startup/aggressive mode, only prune temp files idle for >= 60s. */
        if (!startup && !aggressive && (now - st.st_mtime) < 60) continue;

        uint64_t sz = st.st_size > 0 ? (uint64_t)st.st_size : 0;
        if (unlink(path) == 0) {
            removed++;
            server.stat_cmo_disk_pruned_files++;
            server.stat_cmo_disk_pruned_bytes += sz;
            serverLog(LL_NOTICE, "Disk safety pruned stale temp persistence file %s (%llu bytes)",
                      path, (unsigned long long)sz);
        }
    }
    closedir(dir);
    return removed;
}

int cmoDiskPruneStaleFiles(int startup, int aggressive) {
    time_t now = time(NULL);
    int removed = cmoPruneDirTemps(".", startup, aggressive, now);
    if (server.aof_dirname && server.aof_dirname[0] != '\0') {
        removed += cmoPruneDirTemps(server.aof_dirname, startup, aggressive, now);
    }
    if (!startup && server.aof_manifest != NULL && server.aof_state == AOF_ON) {
        aofDelHistoryFiles();
    }
    last_prune_run = now;
    return removed;
}

size_t cmoDiskEstimateSnapshotBytes(void) {
    /* Use current RDB size if present, else a conservative fraction of dataset
     * memory so empty/small DBs are not blocked by allocator overhead. */
    cmoDiskStats st;
    if (cmoDiskCollectStats(&st) == C_OK && st.rdb_bytes > 0) {
        return (size_t)st.rdb_bytes;
    }
    size_t used = zmalloc_used_memory();
    size_t overhead = server.initial_memory_usage;
    size_t dataset = used > overhead ? (used - overhead) : 0;
    return dataset > 4096 ? dataset : 4096;
}

static int cmoHeadroomViolated(const cmoDiskStats *st, size_t projected_bytes, char *reason, size_t rlen) {
    if (!st->valid) return 0;

    if (server.cmo_disk_min_free > 0) {
        uint64_t after = st->fs_free_bytes > (uint64_t)projected_bytes
                             ? (st->fs_free_bytes - (uint64_t)projected_bytes)
                             : 0;
        if (st->fs_free_bytes < (uint64_t)server.cmo_disk_min_free ||
            after < (uint64_t)server.cmo_disk_min_free) {
            snprintf(reason, rlen,
                     "free disk headroom %llu bytes (projected after write %llu) below cmo-disk-min-free %zu bytes",
                     (unsigned long long)st->fs_free_bytes, (unsigned long long)after, server.cmo_disk_min_free);
            return 1;
        }
    }

    if (server.cmo_disk_max_pct > 0 && st->fs_used_pct >= (double)server.cmo_disk_max_pct) {
        snprintf(reason, rlen, "filesystem usage %.1f%% meets or exceeds cmo-disk-max-pct %d%%",
                 st->fs_used_pct, server.cmo_disk_max_pct);
        return 1;
    }

    return 0;
}

int cmoDiskCheckRdbSave(size_t projected_bytes, char *errbuf, size_t errlen) {
    cmoDiskStats st;
    if (cmoDiskCollectStats(&st) != C_OK) {
        return C_OK;
    }

    char reason[CMO_DISK_REASON_LEN];
    reason[0] = '\0';

    int blocked = cmoHeadroomViolated(&st, projected_bytes, reason, sizeof(reason));
    if (!blocked && server.cmo_rdb_max_bytes > 0 && projected_bytes > server.cmo_rdb_max_bytes) {
        snprintf(reason, sizeof(reason), "projected RDB size %zu exceeds cmo-rdb-max-bytes %zu",
                 projected_bytes, server.cmo_rdb_max_bytes);
        blocked = 1;
    }
    if (!blocked && server.cmo_persist_max_bytes > 0 &&
        (st.persist_total_bytes + (uint64_t)projected_bytes) > (uint64_t)server.cmo_persist_max_bytes) {
        snprintf(reason, sizeof(reason),
                 "projected persistence total %llu exceeds cmo-persist-max-bytes %zu",
                 (unsigned long long)(st.persist_total_bytes + (uint64_t)projected_bytes),
                 server.cmo_persist_max_bytes);
        blocked = 1;
    }

    /* Try automatic pruning once before refusing the save. */
    if (blocked && server.cmo_disk_auto_prune) {
        if (cmoDiskPruneStaleFiles(0, 1) > 0 && cmoDiskCollectStats(&st) == C_OK) {
            reason[0] = '\0';
            blocked = cmoHeadroomViolated(&st, projected_bytes, reason, sizeof(reason));
            if (!blocked && server.cmo_rdb_max_bytes > 0 && projected_bytes > server.cmo_rdb_max_bytes) {
                snprintf(reason, sizeof(reason), "projected RDB size %zu exceeds cmo-rdb-max-bytes %zu",
                         projected_bytes, server.cmo_rdb_max_bytes);
                blocked = 1;
            }
            if (!blocked && server.cmo_persist_max_bytes > 0 &&
                (st.persist_total_bytes + (uint64_t)projected_bytes) > (uint64_t)server.cmo_persist_max_bytes) {
                snprintf(reason, sizeof(reason),
                         "projected persistence total %llu exceeds cmo-persist-max-bytes %zu",
                         (unsigned long long)(st.persist_total_bytes + (uint64_t)projected_bytes),
                         server.cmo_persist_max_bytes);
                blocked = 1;
            }
        }
    }

    if (blocked) {
        server.stat_cmo_disk_guard_trips++;
        server.stat_cmo_disk_rdb_blocked++;
        cmoDiskSetGuard(1, reason);
        serverLog(LL_WARNING, "Disk safety guard skipped RDB save: %s", reason);
        if (errbuf && errlen > 0) {
            snprintf(errbuf, errlen, "Persistence disk safety guard active: %s", reason);
        }
        return C_ERR;
    }

    cmoDiskSetGuard(0, NULL);
    return C_OK;
}

int cmoDiskCheckRdbPostSave(const char *tmpfile) {
    if (server.cmo_rdb_max_bytes == 0 && server.cmo_persist_max_bytes == 0) {
        return C_OK;
    }
    struct stat st;
    if (stat(tmpfile, &st) != 0 || st.st_size < 0) {
        return C_OK;
    }
    uint64_t sz = (uint64_t)st.st_size;
    char reason[CMO_DISK_REASON_LEN];
    reason[0] = '\0';

    if (server.cmo_rdb_max_bytes > 0 && sz > (uint64_t)server.cmo_rdb_max_bytes) {
        snprintf(reason, sizeof(reason), "RDB temp file %llu bytes exceeds cmo-rdb-max-bytes %zu",
                 (unsigned long long)sz, server.cmo_rdb_max_bytes);
    } else if (server.cmo_persist_max_bytes > 0) {
        cmoDiskStats ds;
        if (cmoDiskCollectStats(&ds) == C_OK) {
            /* After rename, tmpfile replaces rdb_bytes. */
            uint64_t after = (ds.persist_total_bytes >= ds.rdb_bytes ? ds.persist_total_bytes - ds.rdb_bytes : 0);
            if (after > (uint64_t)server.cmo_persist_max_bytes) {
                snprintf(reason, sizeof(reason),
                         "persistence total %llu bytes exceeds cmo-persist-max-bytes %zu",
                         (unsigned long long)after, server.cmo_persist_max_bytes);
            }
        }
    }

    if (reason[0] != '\0') {
        server.stat_cmo_disk_guard_trips++;
        server.stat_cmo_disk_rdb_blocked++;
        cmoDiskSetGuard(1, reason);
        serverLog(LL_WARNING, "Disk safety guard rejected RDB snapshot before rename: %s", reason);
        return C_ERR;
    }
    return C_OK;
}

int cmoDiskCheckAofRewrite(size_t projected_bytes, char *errbuf, size_t errlen) {
    cmoDiskStats st;
    if (cmoDiskCollectStats(&st) != C_OK) {
        return C_OK;
    }

    char reason[CMO_DISK_REASON_LEN];
    reason[0] = '\0';

    int blocked = cmoHeadroomViolated(&st, projected_bytes, reason, sizeof(reason));
    if (!blocked && server.cmo_aof_max_bytes > 0 && projected_bytes > server.cmo_aof_max_bytes) {
        snprintf(reason, sizeof(reason), "projected AOF rewrite %zu bytes exceeds cmo-aof-max-bytes %zu",
                 projected_bytes, server.cmo_aof_max_bytes);
        blocked = 1;
    }
    if (!blocked && server.cmo_persist_max_bytes > 0 &&
        (st.persist_total_bytes + (uint64_t)projected_bytes) > (uint64_t)server.cmo_persist_max_bytes) {
        snprintf(reason, sizeof(reason),
                 "projected persistence total %llu exceeds cmo-persist-max-bytes %zu",
                 (unsigned long long)(st.persist_total_bytes + (uint64_t)projected_bytes),
                 server.cmo_persist_max_bytes);
        blocked = 1;
    }

    if (blocked && server.cmo_disk_auto_prune) {
        if (cmoDiskPruneStaleFiles(0, 1) > 0 && cmoDiskCollectStats(&st) == C_OK) {
            reason[0] = '\0';
            blocked = cmoHeadroomViolated(&st, projected_bytes, reason, sizeof(reason));
            if (!blocked && server.cmo_aof_max_bytes > 0 && projected_bytes > server.cmo_aof_max_bytes) {
                snprintf(reason, sizeof(reason), "projected AOF rewrite %zu bytes exceeds cmo-aof-max-bytes %zu",
                         projected_bytes, server.cmo_aof_max_bytes);
                blocked = 1;
            }
            if (!blocked && server.cmo_persist_max_bytes > 0 &&
                (st.persist_total_bytes + (uint64_t)projected_bytes) > (uint64_t)server.cmo_persist_max_bytes) {
                snprintf(reason, sizeof(reason),
                         "projected persistence total %llu exceeds cmo-persist-max-bytes %zu",
                         (unsigned long long)(st.persist_total_bytes + (uint64_t)projected_bytes),
                         server.cmo_persist_max_bytes);
                blocked = 1;
            }
        }
    }

    if (blocked) {
        server.stat_cmo_disk_guard_trips++;
        server.stat_cmo_disk_aof_blocked++;
        cmoDiskSetGuard(1, reason);
        serverLog(LL_WARNING, "Disk safety guard skipped AOF rewrite: %s", reason);
        if (errbuf && errlen > 0) {
            snprintf(errbuf, errlen, "Persistence disk safety guard active: %s", reason);
        }
        return C_ERR;
    }

    cmoDiskSetGuard(0, NULL);
    return C_OK;
}

int cmoDiskCheckAofAppend(size_t append_bytes) {
    if (server.cmo_disk_min_free == 0 && server.cmo_disk_max_pct == 0 &&
        server.cmo_aof_max_bytes == 0 && server.cmo_persist_max_bytes == 0) {
        return C_OK;
    }

    if (!cached_stats.valid || (server.unixtime - last_stats_refresh) >= 1) {
        cmoDiskStats fresh;
        cmoDiskCollectStats(&fresh);
    }

    char reason[CMO_DISK_REASON_LEN];
    reason[0] = '\0';

    int blocked = cmoHeadroomViolated(&cached_stats, append_bytes, reason, sizeof(reason));
    uint64_t aof_after = (uint64_t)(server.aof_current_size > 0 ? server.aof_current_size : 0) + (uint64_t)append_bytes;
    if (!blocked && server.cmo_aof_max_bytes > 0 && aof_after > (uint64_t)server.cmo_aof_max_bytes) {
        snprintf(reason, sizeof(reason), "AOF size %llu bytes exceeds cmo-aof-max-bytes %zu",
                 (unsigned long long)aof_after, server.cmo_aof_max_bytes);
        blocked = 1;
    }
    if (!blocked && server.cmo_persist_max_bytes > 0 &&
        (cached_stats.persist_total_bytes + (uint64_t)append_bytes) > (uint64_t)server.cmo_persist_max_bytes) {
        snprintf(reason, sizeof(reason), "persistence total %llu bytes exceeds cmo-persist-max-bytes %zu",
                 (unsigned long long)(cached_stats.persist_total_bytes + (uint64_t)append_bytes),
                 server.cmo_persist_max_bytes);
        blocked = 1;
    }

    if (blocked) {
        server.stat_cmo_disk_guard_trips++;
        server.stat_cmo_disk_aof_blocked++;
        cmoDiskSetGuard(1, reason);
        if ((server.unixtime - last_aof_block_log) >= 5) {
            last_aof_block_log = server.unixtime;
            serverLog(LL_WARNING, "Disk safety guard paused AOF append: %s", reason);
        }
        return C_ERR;
    }

    /* Space/cap recovered. */
    if (server.cmo_disk_guard_active) {
        cmoDiskSetGuard(0, NULL);
    }
    return C_OK;
}

int cmoDiskWritesDenied(void) {
    return server.cmo_disk_guard_active && server.cmo_disk_guard_action == CMO_DISK_GUARD_STOP_WRITES;
}

void cmoDiskCronTick(void) {
    cmoDiskStats st;
    if (cmoDiskCollectStats(&st) != C_OK) return;

    /* Periodic stale temp-file pruning every 60 seconds when enabled. */
    if (server.cmo_disk_auto_prune && (server.unixtime - last_prune_run) >= 60) {
        cmoDiskPruneStaleFiles(0, 0);
        cmoDiskCollectStats(&st);
    }

    /* Re-evaluate guard state so recovery clears stop-writes automatically
     * once disk headroom or caps are back within limits. */
    char reason[CMO_DISK_REASON_LEN];
    reason[0] = '\0';
    int violated = cmoHeadroomViolated(&st, 0, reason, sizeof(reason));
    if (!violated && server.cmo_persist_max_bytes > 0 &&
        st.persist_total_bytes > (uint64_t)server.cmo_persist_max_bytes) {
        snprintf(reason, sizeof(reason), "persistence total %llu bytes exceeds cmo-persist-max-bytes %zu",
                 (unsigned long long)st.persist_total_bytes, server.cmo_persist_max_bytes);
        violated = 1;
    }
    if (!violated && server.cmo_aof_max_bytes > 0 &&
        st.aof_bytes > (uint64_t)server.cmo_aof_max_bytes) {
        snprintf(reason, sizeof(reason), "AOF size %llu bytes exceeds cmo-aof-max-bytes %zu",
                 (unsigned long long)st.aof_bytes, server.cmo_aof_max_bytes);
        violated = 1;
    }

    if (violated) {
        cmoDiskSetGuard(1, reason);
    } else if (server.cmo_disk_guard_active) {
        cmoDiskSetGuard(0, NULL);
    }
}

sds cmoDiskCatInfo(sds info) {
    cmoDiskStats st;
    if (cmoDiskCollectStats(&st) != C_OK) {
        st = cached_stats;
    }
    const char *action = server.cmo_disk_guard_action == CMO_DISK_GUARD_STOP_WRITES
                             ? "stop-writes"
                             : "skip-save";
    const char *reason = server.cmo_disk_guard_reason[0] != '\0'
                             ? server.cmo_disk_guard_reason
                             : "none";

    return sdscatprintf(
        info,
        "cmo_disk_guard_active:%d\r\n"
        "cmo_disk_guard_action:%s\r\n"
        "cmo_disk_guard_reason:%s\r\n"
        "cmo_disk_guard_trips:%llu\r\n"
        "cmo_disk_rdb_blocked:%llu\r\n"
        "cmo_disk_aof_blocked:%llu\r\n"
        "cmo_disk_fs_total_bytes:%llu\r\n"
        "cmo_disk_fs_free_bytes:%llu\r\n"
        "cmo_disk_fs_used_pct:%.2f\r\n"
        "cmo_disk_persist_bytes:%llu\r\n"
        "cmo_disk_rdb_bytes:%llu\r\n"
        "cmo_disk_aof_bytes:%llu\r\n"
        "cmo_disk_temp_bytes:%llu\r\n"
        "cmo_disk_min_free_bytes:%zu\r\n"
        "cmo_disk_max_pct:%d\r\n"
        "cmo_disk_persist_max_bytes:%zu\r\n"
        "cmo_disk_rdb_max_bytes:%zu\r\n"
        "cmo_disk_aof_max_bytes:%zu\r\n"
        "cmo_disk_pruned_files:%llu\r\n"
        "cmo_disk_pruned_bytes:%llu\r\n",
        server.cmo_disk_guard_active,
        action,
        reason,
        (unsigned long long)server.stat_cmo_disk_guard_trips,
        (unsigned long long)server.stat_cmo_disk_rdb_blocked,
        (unsigned long long)server.stat_cmo_disk_aof_blocked,
        (unsigned long long)st.fs_total_bytes,
        (unsigned long long)st.fs_free_bytes,
        st.fs_used_pct,
        (unsigned long long)st.persist_total_bytes,
        (unsigned long long)st.rdb_bytes,
        (unsigned long long)st.aof_bytes,
        (unsigned long long)st.temp_bytes,
        server.cmo_disk_min_free,
        server.cmo_disk_max_pct,
        server.cmo_persist_max_bytes,
        server.cmo_rdb_max_bytes,
        server.cmo_aof_max_bytes,
        (unsigned long long)server.stat_cmo_disk_pruned_files,
        (unsigned long long)server.stat_cmo_disk_pruned_bytes);
}
