# Hybrid SSD tiering of cold collections (hash, list, set, zset, stream).

start_server {tags {"cmo" "external:skip"} overrides {save "" appendonly no cmo-hybrid-enabled yes cmo-hybrid-file cmo-hybrid.dat cmo-hybrid-min-value 64 cmo-hybrid-cold-seconds 1}} {
    proc hfield {name} {
        getInfoProperty [r info cmo_hybrid] $name
    }

    proc fill_collections {} {
        r flushall
        for {set i 0} {$i < 50} {incr i} {
            r hset h f$i [string repeat v 10]$i
            r rpush l item$i
            r sadd s member$i
            r zadd z $i m$i
            r xadd x * f $i
        }
        r set tiny x
    }

    proc wait_spilled {n} {
        wait_for_condition 100 100 {
            [hfield cmo_hybrid_spilled_keys] >= $n
        } else {
            fail "collections were not spilled: [r info cmo_hybrid]"
        }
    }

    test {cold collections spill and promote on access with their contents} {
        fill_collections
        set h [lsort [r hgetall h]]
        set z [r zrange z 0 -1 WITHSCORES]
        set x [r xrange x - +]
        wait_spilled 5
        assert {[hfield cmo_hybrid_object_spills] >= 5}
        assert_equal hash [r type h]
        assert_equal $h [lsort [r hgetall h]]
        assert_equal 50 [r llen l]
        assert_equal item0 [r lindex l 0]
        assert_equal 50 [r scard s]
        assert_equal $z [r zrange z 0 -1 WITHSCORES]
        assert_equal $x [r xrange x - +]
        assert {[hfield cmo_hybrid_object_promotions] >= 5}
        assert_equal x [r get tiny]
    }

    test {SCAN TYPE sees the real type of spilled collections} {
        fill_collections
        wait_spilled 5
        assert_equal {h} [lindex [r scan 0 TYPE hash COUNT 1000] 1]
        assert_equal {z} [lindex [r scan 0 TYPE zset COUNT 1000] 1]
        assert_equal {x} [lindex [r scan 0 TYPE stream COUNT 1000] 1]
        assert_equal {} [lindex [r scan 0 TYPE string MATCH h COUNT 1000] 1]
    }

    test {writes to a spilled collection promote it first} {
        fill_collections
        wait_spilled 5
        r hset h extra 1
        assert_equal 51 [r hlen h]
        r rpush l last
        assert_equal last [r lindex l -1]
        r zincrby z 100 m0
        assert_equal 100 [r zscore z m0]
    }

    test {DEBUG RELOAD and AOF rewrite write the real collections} {
        fill_collections
        set h [lsort [r hgetall h]]
        wait_spilled 5
        r debug reload
        assert_equal $h [lsort [r hgetall h]]
        assert_equal 50 [r zcard z]
        fill_collections
        wait_spilled 5
        r config set appendonly yes
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal $h [lsort [r hgetall h]]
        assert_equal 50 [r xlen x]
        r config set appendonly no
    } {OK} {needs:debug}

    test {expired keys and deletes drop flash records} {
        fill_collections
        wait_spilled 5
        r del h l s
        r pexpire z 1
        r pexpire x 1
        after 50
        assert_equal 0 [r exists z x]
        wait_for_condition 50 100 {
            [hfield cmo_hybrid_spilled_keys] == 0
        } else {
            fail "flash records left behind"
        }
    }

    test {cold-seconds 0 keeps collections in DRAM} {
        r config set cmo-hybrid-cold-seconds 0
        fill_collections
        after 2500
        assert_equal 0 [hfield cmo_hybrid_spilled_keys]
        r config set cmo-hybrid-cold-seconds 1
    }

    test {full sync while collections are spilled} {
        fill_collections
        set h [lsort [r hgetall h]]
        wait_spilled 5
        start_server {} {
            set replica [srv 0 client]
            $replica replicaof [srv -1 host] [srv -1 port]
            wait_for_sync $replica
            assert_equal $h [lsort [$replica hgetall h]]
            assert_equal 50 [$replica scard s]
            assert_equal 50 [$replica xlen x]
        }
    }
}

start_server {tags {"cmo" "external:skip"} overrides {save "" appendonly no cmo-hybrid-enabled yes cmo-hybrid-file cmo-hybrid2.dat cmo-hybrid-min-value 64 cmo-hybrid-compact-ratio 10}} {
    test {cron compaction reclaims dead log space} {
        set payload [string repeat z 200000]
        for {set i 0} {$i < 20} {incr i} { r set big$i $payload }
        wait_for_condition 50 100 {
            [getInfoProperty [r info cmo_hybrid] cmo_hybrid_spilled_keys] == 20
        } else {
            fail "strings did not spill"
        }
        for {set i 0} {$i < 15} {incr i} { r del big$i }
        wait_for_condition 50 100 {
            [getInfoProperty [r info cmo_hybrid] cmo_hybrid_cron_compactions] >= 1
        } else {
            fail "cron compaction did not run: [r info cmo_hybrid]"
        }
        assert_equal $payload [r get big19]
    }
}
