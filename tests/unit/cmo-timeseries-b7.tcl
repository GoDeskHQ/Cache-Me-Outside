# Time-series completeness: rules/compaction, INCRBY/DECRBY, ALTER, INFO,
# MGET, MREVRANGE, QUERYINDEX, richer filters and MRANGE options.

set ::ts7_root [file normalize [file join [file dirname [info script]] .. ..]]
exec make -C [file join $::ts7_root modules/timeseries]
set ::ts7_module [file normalize [file join $::ts7_root modules/timeseries/timeseries.so]]

proc ts7_info {key field} {
    dict get [r ts.info $key] $field
}

start_server [list tags {"cmo timeseries"} overrides [list loadmodule $::ts7_module]] {
    test {TS.CREATERULE compacts closed buckets only} {
        r flushall
        r ts.create src
        r ts.create dst
        assert_equal OK [r ts.createrule src dst AGGREGATION min 3]
        r ts.add src 0 100
        r ts.add src 1 75
        r ts.add src 2 80
        assert_equal {} [r ts.range dst - +]
        r ts.add src 3 9
        assert_equal {{0 75}} [r ts.range dst - +]
        r ts.add src 7 1
        assert_equal {{0 75} {3 9}} [r ts.range dst - +]
        set rules [ts7_info src rules]
        assert_equal {{dst 3 MIN 0}} $rules
        assert_equal src [ts7_info dst sourceKey]
    }

    test {TS.CREATERULE errors} {
        r flushall
        r ts.create a
        r ts.create b
        r ts.create c
        assert_error {*different*} {r ts.createrule a a AGGREGATION avg 10}
        assert_error {*not exist*} {r ts.createrule a nope AGGREGATION avg 10}
        assert_error {*AGGREGATION*} {r ts.createrule a b AGGREGATION bogus 10}
        r ts.createrule a b AGGREGATION avg 10
        assert_error {*destination*} {r ts.createrule b c AGGREGATION avg 10}
        assert_error {*destination*} {r ts.createrule c b AGGREGATION avg 10}
        assert_error {*does not exist*} {r ts.deleterule a c}
        assert_equal OK [r ts.deleterule a b]
        assert_equal {} [ts7_info a rules]
        assert_equal {} [ts7_info b sourceKey]
    }

    test {compaction aggregators and alignment} {
        r flushall
        r ts.create s
        foreach {agg} {avg sum max range count first last std.p var.s twa} {
            r ts.create d_$agg
            r ts.createrule s d_$agg AGGREGATION $agg 10 5
        }
        foreach {t v} {5 1 7 3 9 5 15 100} { r ts.add s $t $v }
        assert_equal {{5 3}} [r ts.range d_avg - +]
        assert_equal {{5 9}} [r ts.range d_sum - +]
        assert_equal {{5 5}} [r ts.range d_max - +]
        assert_equal {{5 4}} [r ts.range d_range - +]
        assert_equal {{5 3}} [r ts.range d_count - +]
        assert_equal {{5 1}} [r ts.range d_first - +]
        assert_equal {{5 5}} [r ts.range d_last - +]
        set sp [lindex [lindex [r ts.range d_std.p - +] 0] 1]
        assert {abs($sp - sqrt(8.0/3)) < 1e-9}
        assert_equal {{5 4}} [r ts.range d_var.s - +]
        assert_equal {{5 3}} [r ts.range d_twa - +]
    }

    test {deleting the destination drops the rule} {
        r flushall
        r ts.create s
        r ts.create d
        r ts.createrule s d AGGREGATION sum 10
        r del d
        r ts.add s 1 1
        r ts.add s 20 1
        assert_equal {} [ts7_info s rules]
    }

    test {TS.INCRBY / TS.DECRBY} {
        r flushall
        assert_equal 10 [r ts.incrby c 5 TIMESTAMP 10]
        assert_equal 10 [r ts.incrby c 2 TIMESTAMP 10]
        assert_equal {10 7} [r ts.get c]
        assert_equal 20 [r ts.decrby c 3 TIMESTAMP 20]
        assert_equal {20 4} [r ts.get c]
        assert_error {*equal to or higher*} {r ts.incrby c 1 TIMESTAMP 5}
        set now [r ts.incrby auto 1 LABELS kind counter]
        assert {$now > 1700000000000}
        assert_equal {{kind counter}} [ts7_info auto labels]
        assert_error {*invalid value*} {r ts.incrby c abc}
    }

    test {TS.ALTER replaces labels and updates settings} {
        r flushall
        r ts.create s RETENTION 100 LABELS a 1 b 2
        assert_equal OK [r ts.alter s RETENTION 500 DUPLICATE_POLICY last LABELS c 3]
        assert_equal 500 [ts7_info s retentionTime]
        assert_equal last [ts7_info s duplicatePolicy]
        assert_equal {{c 3}} [ts7_info s labels]
        assert_equal OK [r ts.alter s LABELS]
        assert_equal {} [ts7_info s labels]
        assert_error {*does not exist*} {r ts.alter nope RETENTION 1}
        assert_equal OK [r ts.alter s IGNORE 10 0.5]
        r ts.add s 100 1
        assert_equal 100 [r ts.add s 105 1.2]
        assert_equal {100 1} [r ts.get s]
        assert_equal 120 [r ts.add s 120 1.2]
    }

    test {TS.INFO fields and DEBUG} {
        r flushall
        r ts.create s CHUNK_SIZE 256 LABELS x y
        r ts.add s 1 1
        r ts.add s 2 2
        set info [r ts.info s]
        foreach f {totalSamples memoryUsage firstTimestamp lastTimestamp retentionTime chunkCount chunkSize chunkType duplicatePolicy labels sourceKey rules ignoreMaxTimeDiff ignoreMaxValDiff} {
            assert {[dict exists $info $f]}
        }
        assert_equal 28 [llength $info]
        assert_equal 2 [dict get $info totalSamples]
        assert_equal 1 [dict get $info firstTimestamp]
        assert_equal 2 [dict get $info lastTimestamp]
        assert_equal compressed [dict get $info chunkType]
        assert_equal block [dict get $info duplicatePolicy]
        set dbg [r ts.info s DEBUG]
        assert_equal s [dict get $dbg keySelfName]
        assert_equal 1 [llength [dict get $dbg Chunks]]
        assert_error {*does not exist*} {r ts.info nope}
    }

    test {filters: =, !=, absent, present, lists, quotes} {
        r flushall
        r ts.create k1 LABELS room kitchen floor 1
        r ts.create k2 LABELS room bath floor 2
        r ts.create k3 LABELS room hall
        r ts.create k4 LABELS room "living room"
        assert_equal {k1 k2} [r ts.queryindex floor!=]
        assert_equal {k3} [r ts.queryindex room=hall floor=]
        assert_equal {k1 k2} [r ts.queryindex room=(kitchen,bath)]
        assert_equal {k3 k4} [r ts.queryindex room!=(kitchen,bath)]
        assert_equal {k4} [r ts.queryindex {room="living room"}]
        assert_equal {k2 k3 k4} [r ts.queryindex room!=kitchen]
        assert_error {*FILTER*} {r ts.mget WITHLABELS LATEST}
    }

    test {TS.MGET with WITHLABELS and SELECTED_LABELS} {
        r flushall
        r ts.create a LABELS t x color red
        r ts.create b LABELS t x
        r ts.add a 1 10
        set res [r ts.mget FILTER t=x]
        assert_equal {{a {} {1 10}} {b {} {}}} $res
        set res [r ts.mget WITHLABELS FILTER t=x]
        assert_equal {{t x} {color red}} [lindex [lindex $res 0] 1]
        set res [r ts.mget SELECTED_LABELS color FILTER t=x]
        assert_equal {{color red}} [lindex [lindex $res 0] 1]
        assert_equal {{color {}}} [lindex [lindex $res 1] 1]
        assert_error {*mutually exclusive*} {r ts.mget WITHLABELS SELECTED_LABELS color FILTER t=x}
    }

    test {TS.MREVRANGE, FILTER_BY_TS, FILTER_BY_VALUE, COUNT} {
        r flushall
        r ts.create a LABELS g 1
        foreach {t v} {1 10 2 20 3 30 4 40} { r ts.add a $t $v }
        assert_equal {{a {} {{4 40} {3 30} {2 20} {1 10}}}} [r ts.mrevrange - + FILTER g=1]
        assert_equal {{a {} {{4 40} {3 30}}}} [r ts.mrevrange - + COUNT 2 FILTER g=1]
        assert_equal {{a {} {{2 20} {4 40}}}} [r ts.mrange - + FILTER_BY_TS 2 4 9 FILTER g=1]
        assert_equal {{a {} {{2 20} {3 30}}}} [r ts.mrange - + FILTER_BY_VALUE 15 35 FILTER g=1]
    }

    test {MRANGE AGGREGATION with ALIGN, BUCKETTIMESTAMP and EMPTY} {
        r flushall
        r ts.create a LABELS g 1
        foreach {t v} {1 1 2 2 11 5 31 7} { r ts.add a $t $v }
        assert_equal {{a {} {{0 3} {10 5} {30 7}}}} [r ts.mrange - + AGGREGATION sum 10 FILTER g=1]
        assert_equal {{a {} {{1 3} {11 5} {31 7}}}} [r ts.mrange - + ALIGN 1 AGGREGATION sum 10 FILTER g=1]
        assert_equal {{a {} {{10 3} {20 5} {40 7}}}} [r ts.mrange - + AGGREGATION sum 10 BUCKETTIMESTAMP + FILTER g=1]
        assert_equal {{a {} {{0 3} {10 5} {20 0} {30 7}}}} [r ts.mrange - + AGGREGATION sum 10 EMPTY FILTER g=1]
    }

    test {MRANGE GROUPBY / REDUCE} {
        r flushall
        r ts.create a LABELS g x host h1
        r ts.create b LABELS g x host h2
        r ts.create c LABELS g y host h3
        r ts.add a 1 10
        r ts.add b 1 5
        r ts.add c 1 7
        set res [r ts.mrange - + FILTER host!= GROUPBY g REDUCE sum]
        assert_equal {{g=x {} {{1 15}}} {g=y {} {{1 7}}}} $res
        set res [r ts.mrange - + WITHLABELS FILTER g=x GROUPBY g REDUCE max]
        set labels [lindex [lindex $res 0] 1]
        assert_equal {{g x} {__reducer__ max} {__source__ a,b}} $labels
        assert_equal {{1 10}} [lindex [lindex $res 0] 2]
        assert_error {*reducer*} {r ts.mrange - + FILTER g=x GROUPBY g REDUCE bogus}
    }

    test {DEBUG RELOAD and AOF rewrite keep rules, source, open bucket and IGNORE} {
        r flushall
        r ts.create s
        r ts.create d
        r ts.alter s IGNORE 5 0.1
        r ts.createrule s d AGGREGATION sum 10
        r ts.add s 1 1
        r ts.add s 2 2
        r debug reload
        assert_equal {{d 10 SUM 0}} [ts7_info s rules]
        assert_equal s [ts7_info d sourceKey]
        assert_equal 5 [ts7_info s ignoreMaxTimeDiff]
        r ts.add s 12 1
        assert_equal {{0 3}} [r ts.range d - +]
        r config set appendonly yes
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal {{d 10 SUM 0}} [ts7_info s rules]
        r ts.add s 25 1
        assert_equal {{0 3} {10 1}} [r ts.range d - +]
        r config set appendonly no
    } {OK} {needs:debug}

    test {compaction replicates} {
        start_server {} {
            set replica [srv 0 client]
            $replica module load $::ts7_module
            $replica replicaof [srv -1 host] [srv -1 port]
            wait_for_sync $replica
            r -1 flushall
            r -1 ts.create rs
            r -1 ts.create rd
            r -1 ts.createrule rs rd AGGREGATION max 10
            foreach t {1 5 11 22} { r -1 ts.add rs $t $t }
            r -1 ts.incrby rc 1
            wait_for_ofs_sync [srv -1 client] $replica
            assert_equal [r -1 ts.range rd - +] [$replica ts.range rd - +]
            assert_equal [r -1 ts.get rc] [$replica ts.get rc]
        }
    } {} {external:skip}
}
