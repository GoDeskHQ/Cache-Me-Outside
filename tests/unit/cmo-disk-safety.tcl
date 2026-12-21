start_server {tags {"cmo-disk-safety"}} {
    test {INFO persistence exposes CMO disk safety telemetry} {
        set info [r info persistence]
        assert_match {*cmo_disk_guard_active:0*} $info
        assert_match {*cmo_disk_guard_action:skip-save*} $info
        assert_match {*cmo_disk_fs_total_bytes:*} $info
        assert_match {*cmo_disk_fs_free_bytes:*} $info
        assert_match {*cmo_disk_persist_bytes:*} $info
        assert_match {*cmo_disk_pruned_files:*} $info
    }

    test {Disk headroom guard blocks SAVE and BGSAVE when free space below cmo-disk-min-free} {
        r set key1 value1
        assert_equal {OK} [r save]
        set dir [lindex [r config get dir] 1]
        set rdbfile [file join $dir [lindex [r config get dbfilename] 1]]
        assert {[file exists $rdbfile]}
        set orig_size [file size $rdbfile]

        # Simulate low free disk space (1024 bytes) with 10MB min-free requirement.
        r config set cmo-disk-min-free 10485760
        r config set cmo-disk-test-free-bytes 1024
        r set key2 value2

        # SAVE must be refused cleanly by the disk safety guard, keeping existing RDB intact.
        catch {r save} err
        assert_match {*Persistence disk safety guard active*} $err
        assert_equal $orig_size [file size $rdbfile]

        set info [r info persistence]
        assert_match {*cmo_disk_guard_active:1*} $info
        assert {[s cmo_disk_guard_trips] >= 1}
        assert {[s cmo_disk_rdb_blocked] >= 1}

        # BGSAVE must also be refused while headroom is short.
        catch {r bgsave} bgerr
        assert_match {*ERR*} $bgerr

        # In default skip-save mode, client writes are still allowed.
        assert_equal {OK} [r set key3 value3]

        # Switch to stop-writes mode: writes must be rejected with MISCONF.
        r config set cmo-disk-guard-action stop-writes
        catch {r set key4 value4} werr
        assert_match {*MISCONF*Persistence disk safety guard active*} $werr

        # Restore free space and wait for cron tick recovery.
        r config set cmo-disk-test-free-bytes -1
        r config set cmo-disk-min-free 0
        wait_for_condition 50 100 {
            [s cmo_disk_guard_active] eq "0"
        } else {
            fail "disk guard did not clear after headroom recovered"
        }
        assert_equal {OK} [r set key4 value4]
        assert_equal {OK} [r save]
        r config set cmo-disk-guard-action skip-save
    }

    test {Strict RDB size cap rejects oversized snapshot without corrupting existing RDB} {
        r set smallkey smallval
        assert_equal {OK} [r save]
        set dir [lindex [r config get dir] 1]
        set rdbfile [file join $dir [lindex [r config get dbfilename] 1]]
        set before_mtime [file mtime $rdbfile]

        # Set a tiny RDB cap (16 bytes) and attempt SAVE.
        r config set cmo-rdb-max-bytes 16
        r set bigkey [string repeat "A" 4096]
        catch {r save} err
        assert_match {*Persistence disk safety guard active*} $err
        assert_equal $before_mtime [file mtime $rdbfile]

        # Remove cap and verify SAVE succeeds again.
        r config set cmo-rdb-max-bytes 0
        assert_equal {OK} [r save]
    }

    test {Strict AOF size cap halts AOF growth on write burst} {
        r config set appendonly yes
        wait_for_condition 50 100 {
            [s aof_enabled] eq "1" && [s aof_rewrite_in_progress] eq "0"
        } else {
            fail "AOF did not enable"
        }

        r config set cmo-aof-max-bytes 1024
        set blocked_before [s cmo_disk_aof_blocked]
        for {set i 0} {$i < 20} {incr i} {
            r set "aofk:$i" [string repeat "X" 512]
        }
        wait_for_condition 50 100 {
            [s cmo_disk_aof_blocked] > $blocked_before
        } else {
            fail "AOF cap did not block AOF growth"
        }

        # Clean up AOF cap and restore default.
        r config set cmo-aof-max-bytes 0
        r config set appendonly no
        wait_for_condition 50 100 {
            [s aof_enabled] eq "0"
        } else {
            fail "AOF did not disable"
        }
    }

    test {Automatic pruning removes stale temp RDB files without deleting live dump.rdb} {
        set dir [lindex [r config get dir] 1]
        set rdbfile [file join $dir [lindex [r config get dbfilename] 1]]
        set stale_tmp [file join $dir "temp-999999.rdb"]
        set fh [open $stale_tmp w]
        puts -nonewline $fh [string repeat "Z" 8192]
        close $fh
        assert {[file exists $stale_tmp]}
        assert {[file exists $rdbfile]}

        # Force aggressive prune by setting a tight persist cap that trips pre-save auto-prune.
        set pruned_before [s cmo_disk_pruned_files]
        r config set cmo-disk-auto-prune yes
        r config set cmo-persist-max-bytes 4096
        catch {r save} _
        assert {![file exists $stale_tmp]}
        assert {[file exists $rdbfile]}
        assert {[s cmo_disk_pruned_files] > $pruned_before}

        r config set cmo-persist-max-bytes 0
    }
}
