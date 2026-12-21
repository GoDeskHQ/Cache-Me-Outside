/*
 * Copyright (c) GoDesk / Cache Me Outside Contributors
 * All rights reserved.
 * SPDX-License-Identifier: BSD-3-Clause
 */

/* Persistence disk safety: headroom guard, strict RDB/AOF/total size caps,
 * and automatic pruning of stale temporary and history persistence files. */

#ifndef CMO_DISK_H
#define CMO_DISK_H

#include <stddef.h>
#include <stdint.h>
#include "sds.h"

#define CMO_DISK_GUARD_SKIP_SAVE 0
#define CMO_DISK_GUARD_STOP_WRITES 1

#define CMO_DISK_REASON_LEN 160

typedef struct cmoDiskStats {
    uint64_t fs_total_bytes;
    uint64_t fs_free_bytes;
    double fs_used_pct;
    uint64_t rdb_bytes;
    uint64_t aof_bytes;
    uint64_t temp_bytes;
    uint64_t persist_total_bytes;
    int valid;
} cmoDiskStats;

/* Collect filesystem headroom and persistence directory usage stats. */
int cmoDiskCollectStats(cmoDiskStats *out);

/* Refresh cached disk telemetry (called from serverCron once per second). */
void cmoDiskCronTick(void);

/* Prune orphaned persistence temp files and stale AOF history files.
 * Never deletes the active RDB, active AOF base/incr/manifest, or temp files
 * belonging to an active child process or forkless snapshot.
 * Returns number of files removed. */
int cmoDiskPruneStaleFiles(int startup, int aggressive);

/* Estimate projected bytes needed for an RDB or AOF rewrite temp file. */
size_t cmoDiskEstimateSnapshotBytes(void);

/* Pre-flight headroom and cap check before starting SAVE / BGSAVE / forkless.
 * Returns C_OK if safe to proceed, C_ERR if blocked by guard/cap. */
int cmoDiskCheckRdbSave(size_t projected_bytes, char *errbuf, size_t errlen);

/* Post-write cap check on the temporary RDB file before atomic rename.
 * Returns C_OK if within caps, C_ERR if over cap (caller must unlink tmpfile). */
int cmoDiskCheckRdbPostSave(const char *tmpfile);

/* Pre-flight headroom and cap check before starting AOF rewrite.
 * Returns C_OK if safe to proceed, C_ERR if blocked by guard/cap. */
int cmoDiskCheckAofRewrite(size_t projected_bytes, char *errbuf, size_t errlen);

/* Fast headroom and cap check before appending append_bytes to AOF.
 * Returns C_OK if safe to write, C_ERR if blocked by guard/cap. */
int cmoDiskCheckAofAppend(size_t append_bytes);

/* Returns 1 if client writes should be refused because disk safety guard is
 * active and cmo-disk-guard-action is stop-writes. */
int cmoDiskWritesDenied(void);

/* Append persistence disk safety telemetry fields to INFO persistence. */
sds cmoDiskCatInfo(sds info);

#endif /* CMO_DISK_H */
