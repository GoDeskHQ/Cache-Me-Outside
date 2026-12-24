# AR* array type module. Sourced from tests/unit/cmo-array.tcl so `make test` runs it.

set ::ar_root [file normalize [file join [file dirname [info script]] .. ..]]
exec make -C [file join $::ar_root modules/array]
set ::ar_module [file normalize [file join $::ar_root modules/array/array.so]]

start_server [list overrides [list loadmodule $::ar_module]] {
    test {ARSET ARGET ARLEN ARCOUNT on a sparse array} {
        r del a
        assert_equal 3 [r arset a 10 x y z]
        assert_equal 0 [r arset a 11 Y]
        assert_equal Y [r arget a 11]
        assert_equal {} [r arget a 5]
        assert_equal 13 [r arlen a]
        assert_equal 3 [r arcount a]
        assert_equal 1 [r arset a 1000000000000 far]
        assert_equal 1000000000001 [r arlen a]
        assert_equal 4 [r arcount a]
        assert_equal {} [r arget missing 0]
        assert_equal 0 [r arlen missing]
        assert_equal 0 [r arcount missing]
    }

    test {ARMSET ARMGET} {
        r del m
        assert_equal 2 [r armset m 0 a 5 b]
        assert_equal 1 [r armset m 5 B 7 c]
        assert_equal {a {} B {} c} [r armget m 0 1 5 6 7]
        assert_error {*wrong number*} {r armset m 1 a 2}
    }

    test {index bounds and errors} {
        r del b
        assert_equal 1 [r arset b 18446744073709551615 top]
        assert_equal top [r arget b 18446744073709551615]
        assert_error {*out of range*} {r arset b 18446744073709551615 x y}
        assert_error {*unsigned*} {r arget b -1}
        assert_error {*unsigned*} {r arget b abc}
        r set str v
        assert_error {WRONGTYPE*} {r arget str 0}
        assert_error {WRONGTYPE*} {r arset str 0 v}
        assert_equal cmo-array [r type b]
    }

    test {ARDEL ARDELRANGE and key removal when empty} {
        r del d
        r arset d 0 a b c d e f
        assert_equal 2 [r ardel d 1 3 99]
        assert_equal 4 [r arcount d]
        assert_equal 2 [r ardelrange d 5 4]
        assert_equal 3 [r arlen d]
        assert_equal 1 [r ardelrange d 0 0]
        assert_equal 1 [r arcount d]
        assert_equal 1 [r ardel d 2]
        assert_equal 0 [r exists d]
    }

    test {ARGETRANGE forward, reverse and reply limit} {
        r del g
        r arset g 0 a b
        r arset g 3 d
        assert_equal {a b {} d} [r argetrange g 0 3]
        assert_equal {d {} b a} [r argetrange g 3 0]
        assert_equal {{} {}} [r argetrange missing 0 1]
        assert_error {*1000000*} {r argetrange g 0 1000000}
    }

    test {ARINSERT ARNEXT ARSEEK} {
        r del i
        assert_equal 0 [r arnext i]
        assert_equal 0 [r arseek i 5]
        assert_equal 0 [r arinsert i a]
        assert_equal 2 [r arinsert i b c]
        assert_equal 3 [r arnext i]
        assert_equal 1 [r arseek i 100]
        assert_equal 100 [r arinsert i z]
        assert_equal 101 [r arnext i]
        assert_equal 101 [r arlen i]
        r arseek i 18446744073709551615
        assert_equal 18446744073709551615 [r arinsert i last]
        assert_equal {} [r arnext i]
        assert_error {*exhausted*} {r arinsert i more}
    }

    test {ARRING wraps at size and truncates} {
        r del ring
        assert_equal 2 [r arring ring 3 a b c]
        assert_equal 0 [r arring ring 3 d]
        assert_equal {d b c} [r argetrange ring 0 2]
        assert_equal 1 [r arnext ring]
        r arset ring 10 x
        assert_equal 1 [r arring ring 2 e]
        assert_equal 2 [r arlen ring]
        assert_equal {d e} [r argetrange ring 0 1]
        assert_error {*positive*} {r arring ring 0 v}
    }

    test {ARSCAN existing elements only, with LIMIT and reverse} {
        r del s
        r armset s 1 a 5 b 9 c
        assert_equal {{1 a} {5 b} {9 c}} [r arscan s 0 100]
        assert_equal {{9 c} {5 b}} [r arscan s 100 0 LIMIT 2]
        assert_equal {{5 b}} [r arscan s 2 8]
        assert_equal {} [r arscan missing 0 10]
    }

    test {ARGREP predicates, AND/OR, NOCASE, WITHVALUES, bounds} {
        r del gr
        r armset gr 0 apple 1 Banana 2 cherry 3 apricot 4 grape
        assert_equal {0 3} [r argrep gr - + GLOB ap*]
        assert_equal {4} [r argrep gr - + MATCH ap EXACT grape AND]
        assert_equal {0 3 4} [r argrep gr - + MATCH ap]
        assert_equal {1} [r argrep gr - + EXACT banana NOCASE]
        assert_equal {{2 cherry}} [r argrep gr 0 4 RE {^ch.*y$} WITHVALUES]
        assert_equal {4 3} [r argrep gr + - MATCH ap LIMIT 2]
        assert_error {*required*} {r argrep gr - + LIMIT 1 NOCASE}
        assert_error {*regular expression*} {r argrep gr - + RE {(}}
    }

    test {AROP aggregates} {
        r del n
        r armset n 0 1 1 2.5 2 x 3 4 10 -3
        assert_equal 7.5 [r arop n 0 9 SUM]
        assert_equal 1 [r arop n 0 9 MIN]
        assert_equal -3 [r arop n 0 10 MIN]
        assert_equal 4 [r arop n 0 9 MAX]
        assert_equal 4 [r arop n 0 9 USED]
        assert_equal 1 [r arop n 0 9 MATCH x]
        assert_equal 7 [r arop n 0 3 OR]
        assert_equal 0 [r arop n 0 3 AND]
        assert_equal {} [r arop n 20 30 SUM]
        assert_equal {} [r arop n 2 2 XOR]
        assert_error {*syntax*} {r arop n 0 1 BOGUS}
    }

    test {ARINFO and ARLASTITEMS} {
        r del inf
        r arinsert inf a b c d
        set info [r arinfo inf]
        assert_equal 4 [dict get $info count]
        assert_equal 4 [dict get $info len]
        assert_equal 4 [dict get $info next-insert-index]
        assert_equal 1 [dict get $info slices]
        assert_equal 4096 [dict get $info slice-size]
        assert_equal 9 [expr {[llength [r arinfo inf FULL]] / 2}]
        assert_equal {} [r arinfo missing]
        assert_equal {c d} [r arlastitems inf 2]
        assert_equal {d c} [r arlastitems inf 2 REV]
        r arseek inf 2
        assert_equal {a b} [r arlastitems inf 5]
        assert_equal {} [r arlastitems missing 3]
    }

    test {DEBUG RELOAD, COPY, DIGEST and AOF rewrite keep arrays} {
        r flushall
        r armset p 0 zero 7 seven 99999 far
        r arseek p 50
        set d1 [r debug digest]
        r debug reload
        assert_equal $d1 [r debug digest]
        assert_equal 50 [r arnext p]
        assert_equal {{0 zero} {7 seven} {99999 far}} [r arscan p 0 100000]
        r copy p p2
        assert_equal [r debug digest-value p] [r debug digest-value p2]
        r arset p2 1 one
        assert_equal 3 [r arcount p]
        r config set appendonly yes
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal {{0 zero} {7 seven} {99999 far}} [r arscan p 0 100000]
        assert_equal 50 [r arnext p]
        r config set appendonly no
    } {OK} {needs:debug}

    test {array writes replicate} {
        start_server {} {
            set replica [srv 0 client]
            $replica module load $::ar_module
            $replica replicaof [srv -1 host] [srv -1 port]
            wait_for_sync $replica
            r -1 arinsert rep a b
            r -1 arset rep 9 z
            r -1 ardel rep 0
            wait_for_ofs_sync [srv -1 client] $replica
            assert_equal {{1 b} {9 z}} [$replica arscan rep 0 100]
            assert_equal 2 [$replica arnext rep]
        }
    } {} {external:skip}
}
