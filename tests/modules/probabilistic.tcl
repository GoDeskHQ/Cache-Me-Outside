# Probabilistic module (CF, CMS, TOPK, TDIGEST). Sourced from
# tests/unit/cmo-probabilistic.tcl so `make test` runs it.

set ::pr_root [file normalize [file join [file dirname [info script]] .. ..]]
exec make -C [file join $::pr_root modules/probabilistic]
set ::pr_module [file normalize [file join $::pr_root modules/probabilistic/probabilistic.so]]

proc pr_info {reply field} {
    dict get $reply $field
}

start_server [list overrides [list loadmodule $::pr_module]] {
    # ---- Cuckoo filter ----
    test {CF.RESERVE and CF.INFO} {
        r del cf
        assert_equal OK [r cf.reserve cf 8]
        assert_error {*item exists*} {r cf.reserve cf 8}
        set info [r cf.info cf]
        assert_equal 4 [pr_info $info {Number of buckets}]
        assert_equal 1 [pr_info $info {Number of filters}]
        assert_equal 2 [pr_info $info {Bucket size}]
        assert_equal 1 [pr_info $info {Expansion rate}]
        assert_equal 20 [pr_info $info {Max iterations}]
        assert_equal 16 [llength $info]
        assert_error {*Bad bucket size*} {r cf.reserve cf2 8 BUCKETSIZE 0}
        assert_error {*Bad maxIterations*} {r cf.reserve cf2 8 MAXITERATIONS 70000}
        assert_error {*Bad expansion*} {r cf.reserve cf2 8 EXPANSION 40000}
        assert_error {*not found*} {r cf.info nope}
    }

    test {CF.ADD auto-creates with 1024 capacity; duplicates, COUNT, DEL} {
        r del c
        assert_equal 1 [r cf.add c a]
        assert_equal 512 [pr_info [r cf.info c] {Number of buckets}]
        assert_equal 1 [r cf.add c a]
        assert_equal 2 [r cf.count c a]
        assert_equal 1 [r cf.exists c a]
        assert_equal 0 [r cf.exists c b]
        assert_equal {1 0} [r cf.mexists c a b]
        assert_equal 1 [r cf.del c a]
        assert_equal 1 [r cf.del c a]
        assert_equal 0 [r cf.del c a]
        assert_equal 0 [r cf.count c a]
        assert_equal 2 [pr_info [r cf.info c] {Number of items deleted}]
        assert_equal 0 [r cf.exists missing a]
        assert_equal {0 0} [r cf.mexists missing a b]
        assert_equal 0 [r cf.count missing a]
        r set str x
        assert_equal 0 [r cf.exists str a]
    }

    test {CF.ADDNX, CF.INSERT and CF.INSERTNX} {
        r del c
        assert_equal 1 [r cf.addnx c x]
        assert_equal 0 [r cf.addnx c x]
        assert_equal {1 1} [r cf.insert c ITEMS y z]
        assert_equal {0 0 1} [r cf.insertnx c ITEMS x y w]
        assert_error {*not found*} {r cf.insert missing NOCREATE ITEMS a}
        assert_equal {1} [r cf.insert newcap CAPACITY 100 ITEMS a]
        assert_equal 64 [pr_info [r cf.info newcap] {Number of buckets}]
    }

    test {CF expansion 0 reports full; expansion grows sub-filters} {
        r del full grow
        r cf.reserve full 4 EXPANSION 0
        set res {}
        for {set i 0} {$i < 50} {incr i} { lappend res {*}[r cf.insert full ITEMS item$i] }
        assert {[lsearch $res -1] >= 0}
        assert_error {*full*} {
            for {set i 100} {$i < 200} {incr i} { r cf.add full item$i }
        }
        r cf.reserve grow 4 EXPANSION 2
        for {set i 0} {$i < 200} {incr i} { r cf.add grow item$i }
        assert {[pr_info [r cf.info grow] {Number of filters}] > 1}
        for {set i 0} {$i < 200} {incr i} { assert_equal 1 [r cf.exists grow item$i] }
    }

    test {CF.SCANDUMP / CF.LOADCHUNK round trip} {
        r del src dst
        r cf.reserve src 64 EXPANSION 2
        for {set i 0} {$i < 300} {incr i} { r cf.add src k$i }
        set it 0
        set chunks {}
        while 1 {
            lassign [r cf.scandump src $it] it data
            if {$it == 0} break
            lappend chunks $it $data
        }
        foreach {i d} $chunks { assert_equal OK [r cf.loadchunk dst $i $d] }
        for {set i 0} {$i < 300} {incr i} { assert_equal 1 [r cf.exists dst k$i] }
        assert_equal [r cf.info src] [r cf.info dst]
        assert_error {*bad data*} {r cf.loadchunk dst 1 garbage}
    }

    # ---- Count-Min Sketch ----
    test {CMS.INITBYDIM / INITBYPROB / INFO} {
        r del s p
        assert_equal OK [r cms.initbydim s 2000 5]
        assert_error {*exists*} {r cms.initbydim s 10 10}
        assert_equal {width 2000 depth 5 count 0 {cell size} 4} [r cms.info s]
        assert_equal OK [r cms.initbyprob p 0.001 0.002]
        assert_equal 2000 [pr_info [r cms.info p] width]
        assert_equal 9 [pr_info [r cms.info p] depth]
        r del p
        r cms.initbyprob p 0.001 0.01
        assert_equal 7 [pr_info [r cms.info p] depth]
        assert_error {*CELL_SIZE*} {r cms.initbydim q 10 10 CELL_SIZE 3}
        assert_error {*does not exist*} {r cms.info nope}
    }

    test {CMS.INCRBY / QUERY / overflow} {
        r del s
        r cms.initbydim s 2000 5
        assert_equal {10 42} [r cms.incrby s foo 10 bar 42]
        assert_equal {15} [r cms.incrby s foo 5]
        assert_equal {15 42 0} [r cms.query s foo bar never]
        assert_equal 57 [pr_info [r cms.info s] count]
        assert_error {*does not exist*} {r cms.incrby nope a 1}
        assert_error {*does not exist*} {r cms.query nope a}
        r cms.initbydim tiny 10 2 CELL_SIZE 1
        r cms.incrby tiny a 250
        assert_error {*overflow*} {r cms.incrby tiny a 10}
        assert_equal {250} [r cms.query tiny a]
    }

    test {CMS.MERGE with and without WEIGHTS} {
        r del a b d e
        foreach k {a b d} { r cms.initbydim $k 100 4 }
        r cms.incrby a x 3
        r cms.incrby b x 4 y 1
        assert_equal OK [r cms.merge d 2 a b]
        assert_equal {7 1} [r cms.query d x y]
        assert_equal OK [r cms.merge d 2 a b WEIGHTS 2 3]
        assert_equal {18 3} [r cms.query d x y]
        assert_equal 21 [pr_info [r cms.info d] count]
        r cms.initbydim e 50 4
        assert_error {*not equal*} {r cms.merge d 2 a e}
        assert_error {*does not exist*} {r cms.merge nope 1 a}
    }

    # ---- Top-K ----
    test {TOPK.RESERVE / INFO / ADD expels items} {
        r del t
        assert_equal OK [r topk.reserve t 5]
        assert_equal {k 5 width 8 depth 7 decay 0.9} [r topk.info t]
        assert_error {*exists*} {r topk.reserve t 5}
        assert_error {*decay*} {r topk.reserve t2 5 8 7 1.5}
        assert_error {*wrong number*} {r topk.reserve t2 5 8}
        r topk.reserve big 3 50 5 0.9
        foreach i {1 2 3 4 5 6 7 8 9 10} { r topk.incrby big hot 10 }
        foreach i {1 2 3} { r topk.add big warm }
        set res [r topk.add big a b c d]
        assert_equal 4 [llength $res]
        assert_equal {1 1} [r topk.query big hot warm]
        assert_equal hot [lindex [r topk.list big] 0]
        set wc [r topk.list big WITHCOUNT]
        assert_equal hot [lindex $wc 0]
        assert_equal 100 [lindex $wc 1]
        assert_equal {100} [r topk.count big hot]
        assert_error {*does not exist*} {r topk.add nope a}
        assert_error {*between 0 and 100000*} {r topk.incrby big a 100001}
    }

    test {TOPK.ADD reports the expelled item} {
        r del t
        r topk.reserve t 2 50 5 0.9
        r topk.incrby t a 5 b 3
        set out [r topk.incrby t c 10]
        assert_equal {b} $out
        assert_equal {0 1 1} [r topk.query t b a c]
    }

    # ---- t-digest ----
    test {TDIGEST.CREATE / ADD / INFO / errors} {
        r del td
        assert_equal OK [r tdigest.create td]
        assert_error {*exists*} {r tdigest.create td}
        assert_equal OK [r tdigest.add td 1 2 3 4 5]
        set info [r tdigest.info td]
        assert_equal 100 [pr_info $info Compression]
        assert_equal 610 [pr_info $info Capacity]
        assert_equal 5 [pr_info $info {Unmerged nodes}]
        assert_equal 5 [pr_info $info Observations]
        assert_equal 18 [llength $info]
        assert_error {*error parsing val parameter*} {r tdigest.add td abc}
        assert_error {*does not exist*} {r tdigest.add nope 1}
        assert_error {*quantile*} {r tdigest.quantile td 1.5}
    }

    test {TDIGEST empty sketch replies} {
        r del e
        r tdigest.create e
        assert_equal {nan} [r tdigest.quantile e 0.5]
        assert_equal {nan} [r tdigest.cdf e 1]
        assert_equal nan [r tdigest.min e]
        assert_equal nan [r tdigest.max e]
        assert_equal {-2} [r tdigest.rank e 1]
        assert_equal {-2} [r tdigest.revrank e 1]
        assert_equal {nan} [r tdigest.byrank e 0]
        assert_equal nan [r tdigest.trimmed_mean e 0 1]
    }

    test {TDIGEST documented examples: QUANTILE CDF BYRANK BYREVRANK} {
        r del td
        r tdigest.create td COMPRESSION 1000
        r tdigest.add td 1 2 2 3 3 3 4 4 4 4 5 5 5 5 5
        assert_equal {1 2 3 3 4 4 4 5 5 5 5} [r tdigest.quantile td 0 0.1 0.2 0.3 0.4 0.5 0.6 0.7 0.8 0.9 1]
        set cdf [r tdigest.cdf td 0 1 2 3 4 5 6]
        set expect {0 0.033333333333333333 0.13333333333333333 0.29999999999999999 0.53333333333333333 0.83333333333333337 1}
        foreach got $cdf want $expect { assert {abs($got - $want) < 1e-12} }
        assert_equal {1 2 2 3 3 3 4 4 4 4 5 5 5 5 5 inf} [r tdigest.byrank td 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15]
        assert_equal {5 5 5 5 5 4 4 4 4 3 3 3 2 2 1 -inf} [r tdigest.byrevrank td 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15]
        assert_equal 1 [r tdigest.min td]
        assert_equal 5 [r tdigest.max td]
    }

    test {TDIGEST documented examples: RANK REVRANK TRIMMED_MEAN MERGE} {
        r del a b m t1 t2
        r tdigest.create a COMPRESSION 1000
        r tdigest.add a 10 20 30 40 50 60
        assert_equal {-1 0 1 2 3 4 5 6} [r tdigest.rank a 0 10 20 30 40 50 60 70]
        assert_equal {6 5 4 3 2 1 0 -1} [r tdigest.revrank a 0 10 20 30 40 50 60 70]
        r tdigest.create b COMPRESSION 1000
        r tdigest.add b 10 10 10 10 20 20
        assert_equal {2 5} [r tdigest.rank b 10 20]
        assert_equal {4 1} [r tdigest.revrank b 10 20]
        r tdigest.create t1 COMPRESSION 1000
        r tdigest.add t1 1 2 3 4 5 6 7 8 9 10
        assert_equal 4 [r tdigest.trimmed_mean t1 0.1 0.6]
        assert_equal 6.5 [r tdigest.trimmed_mean t1 0.3 0.9]
        assert_equal 5.5 [r tdigest.trimmed_mean t1 0 1]
        assert_error {*low*} {r tdigest.trimmed_mean t1 0.6 0.1}
        r del a b
        r tdigest.create a COMPRESSION 1000
        r tdigest.create b COMPRESSION 1000
        r tdigest.add a 10 20
        r tdigest.add b 30 40
        assert_equal OK [r tdigest.merge m 2 a b]
        assert_equal {10 20 30 40 inf} [r tdigest.byrank m 0 1 2 3 4]
        assert_equal 1000 [pr_info [r tdigest.info m] Compression]
        assert_equal OK [r tdigest.merge m 1 a]
        assert_equal 6 [pr_info [r tdigest.info m] Observations]
        assert_equal OK [r tdigest.merge m 1 a COMPRESSION 50 OVERRIDE]
        assert_equal 2 [pr_info [r tdigest.info m] Observations]
        assert_equal 50 [pr_info [r tdigest.info m] Compression]
        assert_equal OK [r tdigest.reset m]
        assert_equal 0 [pr_info [r tdigest.info m] Observations]
    }

    test {TDIGEST accuracy on 100k uniform values} {
        r del big
        r tdigest.create big
        for {set i 0} {$i < 100} {incr i} {
            set vals {}
            for {set j 0} {$j < 1000} {incr j} { lappend vals [expr {$i * 1000 + $j}] }
            r tdigest.add big {*}$vals
        }
        lassign [r tdigest.quantile big 0.01 0.5 0.99] q1 q50 q99
        assert {abs($q1 - 1000) < 200}
        assert {abs($q50 - 50000) < 1000}
        assert {abs($q99 - 99000) < 200}
        assert {[pr_info [r tdigest.info big] {Total compressions}] > 0}
    }

    # ---- persistence and replication ----
    test {DEBUG RELOAD, AOF rewrite and COPY keep all four types} {
        r flushall
        r cf.add cf a
        r cms.initbydim cms 100 4
        r cms.incrby cms x 7
        r topk.reserve tk 3
        r topk.add tk a b a
        r tdigest.create td
        r tdigest.add td 1 2 3
        set d1 [r debug digest]
        r debug reload
        assert_equal $d1 [r debug digest]
        r config set appendonly yes
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal $d1 [r debug digest]
        r config set appendonly no
        assert_equal 1 [r cf.exists cf a]
        assert_equal {7} [r cms.query cms x]
        assert_equal {a} [lindex [r topk.list tk] 0]
        assert_equal 2 [r tdigest.quantile td 0.5]
        foreach k {cf cms tk td} {
            r copy $k ${k}2
            assert_equal [r debug digest-value $k] [r debug digest-value ${k}2]
        }
    } {} {needs:debug}

    test {writes replicate identically} {
        start_server {} {
            set replica [srv 0 client]
            $replica module load $::pr_module
            $replica replicaof [srv -1 host] [srv -1 port]
            wait_for_sync $replica
            r -1 cf.add rcf a
            r -1 cms.initbydim rcms 50 3
            r -1 cms.incrby rcms a 3
            r -1 topk.reserve rtk 2 20 4 0.9
            for {set i 0} {$i < 200} {incr i} { r -1 topk.add rtk [expr {$i % 7}] [expr {$i % 3}] }
            r -1 tdigest.create rtd COMPRESSION 50
            for {set i 0} {$i < 2000} {incr i} { r -1 tdigest.add rtd $i }
            wait_for_ofs_sync [srv -1 client] $replica
            foreach k {rcf rcms rtk rtd} {
                assert_equal [r -1 debug digest-value $k] [$replica debug digest-value $k]
            }
        }
    } {} {external:skip needs:debug}
}
