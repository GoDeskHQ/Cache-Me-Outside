start_server {tags {"cmo backup external:skip"} overrides {appendonly yes}} {
    set dir [lindex [r config get dir] 1]
    set bdir [file join $dir backupdir]

    proc backup_state {} {
        dict get [r backup status] state
    }

    test {BACKUP STATUS starts idle, LIST is empty} {
        assert_equal idle [backup_state]
        assert_equal {} [r backup list]
        assert_equal 0 [s backup_in_progress]
        assert_match {*START*} [r backup help]
    }

    test {BACKUP START needs appendonly and refuses a busy state} {
        r config set appendonly no
        assert_error {*appendonly yes*} {r backup start}
        r config set appendonly yes
        waitForBgrewriteaof r
        assert_error {*no backup in progress*} {r backup abort}
        assert_error {*can't seal*} {r backup seal}
        assert_error {*can't clean up*} {r backup cleanup}
    }

    test {BACKUP START, incrementing, SEAL, LIST and restore through preload-file} {
        r flushall
        r set before 1
        r sadd s a b
        assert_equal OK [r backup start]
        wait_for_condition 100 50 {
            [backup_state] eq "incrementing"
        } else {
            fail "backup did not reach incrementing: [r backup status]"
        }
        assert_equal 1 [s backup_in_progress]
        set files [r backup list]
        assert_equal 1 [llength $files]
        assert_match "$bdir/*.base.rdb" [lindex $files 0]
        assert_error {*incrementing*} {r backup start}

        r set after 2
        r incr after
        assert_equal OK [r backup seal]
        assert_equal sealed [backup_state]
        assert_equal 0 [s backup_in_progress]
        set files [r backup list]
        assert {[llength $files] >= 3}
        assert_match "*.manifest" [lindex $files end]
        foreach f $files { assert {[file exists $f]} }

        # Writes after SEAL must not reach the sealed files.
        r set later 3
        set manifest [lindex $files end]

        start_server [list overrides [list preload-file "aof:$manifest"]] {
            assert_equal 1 [r get before]
            assert_equal 3 [r get after]
            assert_equal {} [r get later]
            assert_equal {a b} [lsort [r smembers s]]
        }
    }

    test {BACKUP CLEANUP removes the files, then a new backup can start} {
        set files [r backup list]
        assert_equal OK [r backup cleanup]
        assert_equal idle [backup_state]
        foreach f $files { assert {![file exists $f]} }
        assert {![file exists $bdir]}
    }

    test {BACKUP ABORT fails the backup, START refuses a non-empty directory} {
        assert_equal OK [r backup start]
        assert_equal OK [r backup abort]
        set st [r backup status]
        assert_equal failed [dict get $st state]
        assert_equal aborted [dict get $st error]
        assert {[dict get $st end_time] > 0}
        assert_equal OK [r backup cleanup]
        waitForBgrewriteaof r
        file mkdir $bdir
        set fd [open [file join $bdir junk] w]
        close $fd
        assert_error {*not empty*} {r backup start}
        file delete -force $bdir
    }

    test {a rewrite during the backup fails it} {
        assert_equal OK [r backup start]
        wait_for_condition 100 50 {
            [backup_state] eq "incrementing"
        } else {
            fail "backup did not reach incrementing"
        }
        r bgrewriteaof
        waitForBgrewriteaof r
        wait_for_condition 50 50 {
            [backup_state] eq "failed"
        } else {
            fail "backup was not failed by the rewrite"
        }
        assert_match {*rewrite*} [dict get [r backup status] error]
        r backup cleanup
    }

    test {backup-sealed-ttl removes a sealed backup} {
        r config set backup-sealed-ttl 1
        assert_equal OK [r backup start]
        wait_for_condition 100 50 {
            [backup_state] eq "incrementing"
        } else {
            fail "backup did not reach incrementing"
        }
        r backup seal
        wait_for_condition 50 100 {
            [backup_state] eq "idle"
        } else {
            fail "sealed backup was not removed"
        }
        assert {![file exists $bdir]}
        r config set backup-sealed-ttl 0
    }
}

start_server {tags {"cmo backup external:skip"}} {
    test {preload-file rdb:<path> loads that file only} {
        r set k v
        r save
        set rdb [file join [lindex [r config get dir] 1] [lindex [r config get dbfilename] 1]]
        file copy -force $rdb $rdb.preload
        r flushall
        start_server [list overrides [list preload-file "rdb:$rdb.preload"]] {
            assert_equal v [r get k]
        }
        file delete $rdb.preload
    }
}
