# Vector sets (V* commands) from the vectorset module.

set ::vs_root [file normalize [file join [file dirname [info script]] .. ..]]
exec make -C [file join $::vs_root modules/vectorset]
set ::vs_module [file normalize [file join $::vs_root modules/vectorset/vectorset.so]]

start_server [list tags {"cmo vectorset"} overrides [list loadmodule $::vs_module]] {
    test {VADD / VCARD / VDIM / VISMEMBER / VINFO} {
        r del v
        assert_equal 1 [r vadd v VALUES 3 1 0 0 a]
        assert_equal 1 [r vadd v VALUES 3 0 1 0 b]
        assert_equal 0 [r vadd v VALUES 3 0 1 0.1 b]
        assert_equal 2 [r vcard v]
        assert_equal 3 [r vdim v]
        assert_equal {1 0} [list [r vismember v a] [r vismember v zz]]
        set info [r vinfo v]
        assert_equal int8 [dict get $info quant-type]
        assert_equal 3 [dict get $info vector-dim]
        assert_equal 2 [dict get $info size]
        assert_equal 12 [llength $info]
        assert_equal 0 [r vcard missing]
        assert_error {*} {r vdim missing}
        assert_equal {} [r vinfo missing]
        assert_error {*dimension mismatch*} {r vadd v VALUES 2 1 1 c}
        assert_error {*quantization*} {r vadd v VALUES 3 1 1 1 c NOQUANT}
    }

    test {VSIM by vector and by element, WITHSCORES, COUNT, EPSILON} {
        r del v
        r vadd v VALUES 2 1 0 east NOQUANT
        r vadd v VALUES 2 0 1 north
        r vadd v VALUES 2 -1 0 west
        r vadd v VALUES 2 0.9 0.1 eastish
        assert_equal {east eastish north west} [r vsim v VALUES 2 1 0]
        set ws [r vsim v VALUES 2 1 0 WITHSCORES COUNT 2]
        assert_equal east [lindex $ws 0]
        assert {abs([lindex $ws 1] - 1.0) < 1e-6}
        assert_equal eastish [lindex $ws 2]
        assert_equal {east eastish} [r vsim v ELE east COUNT 2]
        set w [r vsim v VALUES 2 -1 0 WITHSCORES COUNT 1]
        assert_equal west [lindex $w 0]
        assert_equal {east eastish} [r vsim v VALUES 2 1 0 EPSILON 0.1]
        assert_equal {} [r vsim missing VALUES 2 1 0]
        assert_error {*not found*} {r vsim v ELE nobody}
        set blob [binary format f2 {0 1}]
        assert_equal north [lindex [r vsim v FP32 $blob] 0]
    }

    test {quantization types keep ordering} {
        foreach q {NOQUANT Q8 BIN} {
            r del q
            r vadd q VALUES 4 1 1 1 1 a $q
            r vadd q VALUES 4 1 1 1 -1 b $q
            r vadd q VALUES 4 -1 -1 -1 -1 c $q
            assert_equal {a b c} [r vsim q VALUES 4 1 1 1 1]
        }
        assert_equal bin [dict get [r vinfo q] quant-type]
    }

    test {VEMB, VEMB RAW, VREM and key deletion} {
        r del v
        r vadd v VALUES 3 1 2 3 a NOQUANT
        set e [r vemb v a]
        assert_equal 3 [llength $e]
        assert {abs([lindex $e 2] - 3) < 1e-6}
        set raw [r vemb v a RAW]
        assert_equal f32 [lindex $raw 0]
        assert_equal 12 [string length [lindex $raw 1]]
        assert_equal {} [r vemb v nope]
        assert_equal 1 [r vrem v a]
        assert_equal 0 [r vrem v a]
        assert_equal 0 [r exists v]
    }

    test {attributes and FILTER expressions} {
        r del m
        r vadd m VALUES 2 1 0 jaws SETATTR {{"year": 1975, "genre": "thriller", "rating": 8.1}}
        r vadd m VALUES 2 0.9 0.1 alien SETATTR {{"year": 1979, "genre": "scifi", "rating": 8.5}}
        r vadd m VALUES 2 0.8 0.2 et SETATTR {{"year": 1982, "genre": "scifi", "rating": 7.9}}
        r vadd m VALUES 2 0.7 0.3 noattr
        assert_equal {{"year": 1975, "genre": "thriller", "rating": 8.1}} [r vgetattr m jaws]
        assert_equal {} [r vgetattr m noattr]
        assert_equal {alien et} [r vsim m VALUES 2 1 0 FILTER {.genre == "scifi"}]
        assert_equal {alien} [r vsim m VALUES 2 1 0 FILTER {.genre == "scifi" and .rating > 8}]
        assert_equal {jaws et} [r vsim m VALUES 2 1 0 FILTER {.year < 1978 || .year >= 1982}]
        assert_equal {jaws alien} [r vsim m VALUES 2 1 0 FILTER {.year in [1975, 1979]}]
        assert_equal {alien et} [r vsim m VALUES 2 1 0 FILTER {not (.genre == "thriller")}]
        assert_equal {et} [r vsim m VALUES 2 1 0 FILTER {(.year - 1900) * 2 == 164}]
        assert_equal {} [r vsim m VALUES 2 1 0 FILTER {.missing == 1}]
        assert_error {*FILTER*} {r vsim m VALUES 2 1 0 FILTER {.year ==}}
        set wa [r vsim m VALUES 2 1 0 WITHATTRIBS COUNT 1]
        assert_equal jaws [lindex $wa 0]
        assert_match {*1975*} [lindex $wa 1]
        assert_equal 1 [r vsetattr m jaws {}]
        assert_equal {} [r vgetattr m jaws]
        assert_equal 0 [r vsetattr m nobody {{"a":1}}]
        assert_equal 1 [r vsetattr m noattr {not json}]
        assert_equal {} [r vsim m VALUES 2 1 0 FILTER {.a == 1}]
    }

    test {VLINKS, VRANDMEMBER, VRANGE} {
        r del v
        foreach {n x y} {a 1 0 b 0.9 0.1 c 0 1 d -1 0} { r vadd v VALUES 2 $x $y $n M 4 }
        set l [r vlinks v a]
        assert_equal 1 [llength $l]
        assert_equal b [lindex [lindex $l 0] 0]
        assert_equal 6 [llength [lindex [r vlinks v a WITHSCORES] 0]]
        assert_equal {} [r vlinks v nope]
        assert {[lsearch {a b c d} [r vrandmember v]] >= 0}
        assert_equal 4 [llength [r vrandmember v 10]]
        assert_equal 7 [llength [r vrandmember v -7]]
        assert_equal {} [r vrandmember missing 3]
        assert_equal {} [r vrandmember missing]
        assert_equal {a b c d} [r vrange v - +]
        assert_equal {b c} [r vrange v {[b} {[c}]
        assert_equal {c} [r vrange v {(b} {(d}]
        assert_equal {a b} [r vrange v - + 2]
    }

    test {REDUCE projects to a smaller dimension} {
        r del r
        r vadd r REDUCE 4 VALUES 16 1 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 a
        r vadd r VALUES 16 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 1 b
        assert_equal 4 [r vdim r]
        assert_equal a [lindex [r vsim r VALUES 16 1 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0] 0]
    }

    test {DEBUG RELOAD, AOF rewrite and COPY keep vector sets} {
        r flushall
        r vadd v VALUES 3 1 2 3 a SETATTR {{"k":1}}
        r vadd v VALUES 3 3 2 1 b
        r vadd p VALUES 3 1 0 0 x BIN
        set d [r debug digest]
        r debug reload
        assert_equal $d [r debug digest]
        r config set appendonly yes
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal $d [r debug digest]
        r config set appendonly no
        assert_equal {{"k":1}} [r vgetattr v a]
        r copy v v2
        assert_equal [r debug digest-value v] [r debug digest-value v2]
    } {} {needs:debug}

    test {vector set writes replicate} {
        start_server {} {
            set replica [srv 0 client]
            $replica module load $::vs_module
            $replica replicaof [srv -1 host] [srv -1 port]
            wait_for_sync $replica
            r -1 vadd rv VALUES 3 1 0 0 a
            r -1 vadd rv VALUES 3 0 1 0 b SETATTR {{"x":2}}
            r -1 vadd rr REDUCE 2 VALUES 8 1 2 3 4 5 6 7 8 p
            r -1 vadd rr VALUES 8 8 7 6 5 4 3 2 1 q
            r -1 vrem rv a
            wait_for_ofs_sync [srv -1 client] $replica
            assert_equal [r -1 debug digest-value rv] [$replica debug digest-value rv]
            assert_equal [r -1 debug digest-value rr] [$replica debug digest-value rr]
        }
    } {} {external:skip needs:debug}
}
