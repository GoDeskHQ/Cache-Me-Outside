# Batch 2 of the parity commands: idempotent stream producers (XADD IDMP /
# IDMPAUTO, XCFGSET, XIDMPRECORD), XNACK, HOTKEYS START/STOP, and the
# standalone behaviour of TRIMSLOTS, SFLUSH and CLUSTER MIGRATION.

proc xinfo_field {key field} {
    set info [r xinfo stream $key]
    set i [lsearch -exact $info $field]
    if {$i < 0} { return {} }
    return [lindex $info [expr {$i + 1}]]
}

start_server {tags {"cmo cmo-commands-b3 external:skip"}} {

    test {XADD IDMP adds once and replies with the original ID for duplicates} {
        r del s
        set id1 [r xadd s IDMP p1 i1 * f v]
        assert_equal $id1 [r xadd s IDMP p1 i1 * f other]
        assert_equal 1 [r xlen s]
        # Producers are independent.
        set id2 [r xadd s IDMP p2 i1 * f v]
        assert {$id2 ne $id1}
        assert_equal 2 [r xlen s]
        assert_equal 2 [xinfo_field s pids-tracked]
        assert_equal 2 [xinfo_field s iids-tracked]
        assert_equal 2 [xinfo_field s iids-added]
        assert_equal 1 [xinfo_field s iids-duplicates]
        assert_equal 100 [xinfo_field s idmp-duration]
        assert_equal 100 [xinfo_field s idmp-maxsize]
    }

    test {XADD IDMPAUTO derives the iid from the content} {
        r del s
        set id1 [r xadd s IDMPAUTO p * a 1 b 2]
        assert_equal $id1 [r xadd s IDMPAUTO p * a 1 b 2]
        set id2 [r xadd s IDMPAUTO p * a 1 b 3]
        assert {$id2 ne $id1}
        assert_equal 2 [r xlen s]
    }

    test {XADD IDMP argument errors} {
        r del s
        assert_error {*automatic ID*} {r xadd s IDMP p i 5-1 f v}
        assert_error {*must not be empty*} {r xadd s IDMP "" i * f v}
        assert_equal {} [r xadd nosuch NOMKSTREAM IDMP p i * f v]
        assert_equal 0 [r exists nosuch]
        # Streams without IDMP report no IDMP fields.
        r xadd plain * f v
        assert_equal {} [xinfo_field plain idmp-duration]
    }

    test {XCFGSET sets limits, clears remembered ids and validates input} {
        r del s
        set id1 [r xadd s IDMP p i * f v]
        assert_equal OK [r xcfgset s IDMP-DURATION 50 IDMP-MAXSIZE 3]
        assert_equal 50 [xinfo_field s idmp-duration]
        assert_equal 3 [xinfo_field s idmp-maxsize]
        assert_equal 0 [xinfo_field s iids-tracked]
        assert {[r xadd s IDMP p i * f v] ne $id1}
        assert_error {*syntax*} {r xcfgset s}
        assert_error {*invalid duration*} {r xcfgset s IDMP-DURATION 0}
        assert_error {*invalid duration*} {r xcfgset s IDMP-DURATION 86401}
        assert_error {*invalid maxsize*} {r xcfgset s IDMP-MAXSIZE 10001}
        assert_error {*no such key*} {r xcfgset nosuch IDMP-MAXSIZE 5}
        r set str x
        assert_error {WRONGTYPE*} {r xcfgset str IDMP-MAXSIZE 5}
    }

    test {IDMP-MAXSIZE evicts the oldest iid of a producer} {
        r del s
        r xadd s * f v
        r xcfgset s IDMP-MAXSIZE 2
        set a [r xadd s IDMP p a * f v]
        r xadd s IDMP p b * f v
        r xadd s IDMP p c * f v
        # 'a' was evicted, so it is added again.
        assert {[r xadd s IDMP p a * f v] ne $a}
        assert_equal 2 [xinfo_field s iids-tracked]
    }

    test {IDMP-DURATION forgets old iids} {
        r del s
        r xadd s * f v
        r xcfgset s IDMP-DURATION 1
        set a [r xadd s IDMP p a * f v]
        after 1100
        assert {[r xadd s IDMP p a * f v] ne $a}
    }

    test {XIDMPRECORD records pairs and rejects conflicts} {
        r del s
        set e1 [r xadd s * f v]
        set e2 [r xadd s * f v]
        assert_equal OK [r xidmprecord s p i $e1]
        assert_equal OK [r xidmprecord s p i $e1]
        assert_equal $e1 [r xadd s IDMP p i * f v]
        assert_error {*another entry*} {r xidmprecord s p i $e2}
        assert_error {*does not exist*} {r xidmprecord s p j 999999999999-0}
        assert_error {*must not be empty*} {r xidmprecord s "" j $e1}
        assert_error {*no such key*} {r xidmprecord nosuch p i $e1}
    }

    test {IDMP state survives DEBUG RELOAD and AOF rewrite + reload} {
        r del s
        set id [r xadd s IDMP p i * f v]
        r xcfgset s IDMP-MAXSIZE 7
        set id [r xadd s IDMP p i * f v]
        r debug reload
        assert_equal $id [r xadd s IDMP p i * f other]
        assert_equal 7 [xinfo_field s idmp-maxsize]
        r config set appendonly yes
        r config set aof-use-rdb-preamble no
        waitForBgrewriteaof r
        r bgrewriteaof
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal $id [r xadd s IDMP p i * f other]
        assert_equal 7 [xinfo_field s idmp-maxsize]
        assert_equal 2 [r xlen s]
        r config set appendonly no
        r config set aof-use-rdb-preamble yes
    } {OK} {needs:debug needs:save}

    test {XNACK makes pending entries claimable at once and adjusts delivery counts} {
        r del s
        set e1 [r xadd s * f 1]
        set e2 [r xadd s * f 2]
        set e3 [r xadd s * f 3]
        r xgroup create s g 0
        r xreadgroup GROUP g c1 COUNT 3 STREAMS s >
        r xclaim s g c1 0 $e1
        # e1 delivered twice (read + claim), e2 and e3 once.
        assert_equal 2 [r xnack s g SILENT IDS 3 $e1 $e2 999-0]
        assert_equal 1 [r xnack s g FATAL IDS 1 $e3]
        set pend [r xpending s g - + 10]
        assert_equal 1 [lindex [lindex $pend 0] 3]
        assert_equal 0 [lindex [lindex $pend 1] 3]
        assert_equal 9223372036854775807 [lindex [lindex $pend 2] 3]
        # Claimable even with a large min-idle-time.
        assert_equal [list $e1 $e2] [r xclaim s g c2 3600000 $e1 $e2 JUSTID]
        assert_equal 1 [r xnack s g FAIL IDS 1 $e1 RETRYCOUNT 5]
        assert_equal 5 [lindex [lindex [r xpending s g - + 10] 0] 3]
    }

    test {XNACK errors and missing key or group} {
        assert_equal 0 [r xnack nosuch g FAIL IDS 1 1-0]
        assert_equal 0 [r xnack s nogroup FAIL IDS 1 1-0]
        assert_error {*syntax*} {r xnack s g MAYBE IDS 1 1-0}
        assert_error {*greater than 0*} {r xnack s g FAIL IDS 0 1-0}
        assert_error {*can't be greater*} {r xnack s g FAIL IDS 3 1-0}
        assert_error {*not supported*} {r xnack s g FAIL IDS 1 1-0 FORCE}
        assert_error {*Invalid stream ID*} {r xnack s g FAIL IDS 1 nope}
    }

    test {XADD IDMPAUTO and XCFGSET replicate} {
        set repl [attach_to_replication_stream]
        r del rs
        r xadd rs IDMPAUTO p * a 1
        r xcfgset rs IDMP-MAXSIZE 9
        assert_replication_stream $repl {
            {select *}
            {xadd rs IDMPAUTO p * a 1}
            {xcfgset rs IDMP-MAXSIZE 9}
        }
        close_replication_stream $repl
    } {} {needs:repl}

    test {HOTKEYS START and STOP sessions} {
        r hotkeys reset
        assert_equal OK [r hotkeys start METRICS 2 CPU NET COUNT 5 SAMPLE 1]
        assert_error {*already active*} {r hotkeys start METRICS 1 CPU}
        for {set i 0} {$i < 200} {incr i} { r get hot }
        assert_equal OK [r hotkeys stop]
        assert_error {*not active*} {r hotkeys stop}
        assert_equal 5 [lindex [r config get hotkeys-top-k] 1]
        assert_equal OK [r hotkeys reset]
        assert_error {*} {r hotkeys start COUNT 5}
        assert_error {*CPU and NET*} {r hotkeys start METRICS 1 DISK}
        assert_error {*cluster mode*} {r hotkeys start METRICS 1 CPU SLOTS 1 0}
        assert_error {*between 1 and 1000*} {r hotkeys start METRICS 1 CPU COUNT 0}
        r config set hotkeys-top-k 0
    }

    test {HOTKEYS START DURATION stops the session by itself} {
        assert_equal OK [r hotkeys start METRICS 1 CPU DURATION 1]
        wait_for_condition 50 100 {
            ![catch {r hotkeys start METRICS 1 CPU}]
        } else {
            fail "session did not stop after DURATION"
        }
        r hotkeys stop
        r config set hotkeys-top-k 0
        r hotkeys reset
    }

    test {Slot commands need cluster mode} {
        assert_error {*cluster support disabled*} {r trimslots RANGES 1 0 10}
        assert_error {*cluster support disabled*} {r sflush 0 16383}
    }
}
