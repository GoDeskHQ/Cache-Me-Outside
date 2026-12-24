# Batch 1 of the parity commands: ZMOVE, BZMOVE, ZMOVEMEMBER, LMOVEM, BLMOVEM,
# SDIFFCARD, SUNIONCARD, BITRANGEINTARRAY, BITCONVERT, BITROAROP, BITOP DIFF/
# DIFF1/ANDOR/ONE, DIGEST, HIMPORT and BLESS.

start_server {tags {"cmo cmo-commands-b2 external:skip"}} {

    # ---------------- sorted set moves ----------------

    test {ZMOVE MIN and MAX move members with their scores} {
        r del src dst
        r zadd src 1 a 2 b 3 c 4 d
        assert_equal {{a 1} {b 2}} [r zmove src dst MIN COUNT 2]
        assert_equal {{d 4}} [r zmove src dst MAX]
        assert_equal {c 3} [r zrange src 0 -1 withscores]
        assert_equal {a 1 b 2 d 4} [r zrange dst 0 -1 withscores]
    }

    test {ZMOVE BYSCORE honours inclusive and exclusive bounds and COUNT} {
        r del src dst
        r zadd src 1 a 2 b 3 c 4 d 5 e
        assert_equal {{b 2} {c 3}} [r zmove src dst BYSCORE (1 3]
        assert_equal {{a 1}} [r zmove src dst BYSCORE -inf +inf COUNT 1]
        assert_equal {d 4 e 5} [r zrange src 0 -1 withscores]
    }

    test {ZMOVE overwrites destination scores and deletes an emptied source} {
        r del src dst
        r zadd src 10 a
        r zadd dst 1 a 2 z
        r expire dst 1000
        assert_equal {{a 10}} [r zmove src dst MIN]
        assert_equal 0 [r exists src]
        assert_equal {z 2 a 10} [r zrange dst 0 -1 withscores]
        assert_morethan [r ttl dst] 0
    }

    test {ZMOVE nil cases, errors and same key} {
        r del src dst str
        assert_equal {} [r zmove src dst MIN]
        r zadd src 1 a
        assert_equal {} [r zmove src src MIN]
        assert_equal {} [r zmove src dst BYSCORE 5 6]
        assert_error {*count should be greater than 0*} {r zmove src dst MIN COUNT 0}
        assert_error {*syntax*} {r zmove src dst FOO}
        assert_error {*not a float*} {r zmove src dst BYSCORE x 1}
        r set str x
        assert_error {WRONGTYPE*} {r zmove src str MIN}
        assert_equal {a 1} [r zrange src 0 -1 withscores]
        assert_error {*wrong number of arguments*} {r zmove src dst}
    }

    test {ZMOVE RESP3 reply uses doubles} {
        r del src dst
        r zadd src 1.5 a
        r hello 3
        set reply [r zmove src dst MIN]
        r hello 2
        assert_equal {{a 1.5}} $reply
    }

    test {ZMOVEMEMBER default, NX, XX, duplicates and literal names} {
        r del src dst
        r zadd src 1 a 2 b 3 c 4 NX
        r zadd dst 9 b
        assert_equal {{a 1} {NX 4}} [r zmovemember src dst NX MEMBERS 3 a b NX]
        assert_equal {{b 2}} [r zmovemember src dst MEMBERS 2 b b XX]
        assert_equal {{c 3}} [r zmovemember src dst MEMBERS 2 c missing]
        assert_equal 0 [r exists src]
        assert_equal {} [r zmovemember src dst MEMBERS 1 a]
        assert_error {*not compatible*} {r zmovemember dst src NX XX MEMBERS 1 a}
        assert_error {*should be greater than 0*} {r zmovemember dst src MEMBERS 0 a}
        assert_error {*can't be greater*} {r zmovemember dst src MEMBERS 5 a}
    }

    test {BZMOVE serves immediately when the source has members} {
        r del src dst
        r zadd src 1 a 2 b
        assert_equal {{b 2}} [r bzmove src dst MAX 1]
    }

    test {BZMOVE blocks until members arrive and moves up to COUNT} {
        r del src dst
        set rd [valkey_deferring_client]
        $rd bzmove src dst MIN 0 COUNT 10
        wait_for_blocked_clients_count 1
        r zadd src 5 x
        assert_equal {{x 5}} [$rd read]
        $rd close
        assert_equal {x 5} [r zrange dst 0 -1 withscores]
    }

    test {BZMOVE times out with nil, and does not block inside MULTI} {
        r del src dst
        assert_equal {} [r bzmove src dst MIN 0.05]
        r multi
        r bzmove src dst MIN 0
        assert_equal {{}} [r exec]
        assert_equal {} [r bzmove src src MIN 0]
    }

    # ---------------- list moves ----------------

    test {LMOVEM without options behaves like LMOVE with an array reply} {
        r del l1 l2
        r rpush l1 a b c
        assert_equal {a} [r lmovem l1 l2 LEFT RIGHT]
        assert_equal {b c} [r lrange l1 0 -1]
        assert_equal {} [r lmovem nosuch l2 LEFT LEFT]
    }

    test {LMOVEM OBO and BULK orderings} {
        r del l1 l2 l3
        r rpush l1 a b c d
        # OBO to the head: a then b pushed, so b is first.
        assert_equal {b a} [r lmovem l1 l2 LEFT LEFT COUNT 2 OBO]
        assert_equal {b a} [r lrange l2 0 -1]
        # BULK keeps the source order (c d) at the destination tail.
        assert_equal {c d} [r lmovem l1 l3 LEFT RIGHT COUNT 5 BULK]
        assert_equal 0 [r exists l1]
        r rpush l1 1 2 3
        # BULK popped from the right, pushed to the head keeps 2 3.
        assert_equal {2 3} [r lmovem l1 l3 RIGHT LEFT COUNT 2 BULK]
        assert_equal {2 3 c d} [r lrange l3 0 -1]
    }

    test {LMOVEM EXACTLY moves only when enough elements exist} {
        r del l1 l2
        r rpush l1 a b c
        assert_equal {} [r lmovem l1 l2 LEFT LEFT EXACTLY 4 OBO]
        assert_equal 3 [r llen l1]
        assert_equal {a b c} [r lmovem l1 l2 LEFT RIGHT EXACTLY 3 BULK]
    }

    test {LMOVEM on the same key: BULK same side is a no-op, OBO reverses the run} {
        r del l1
        r rpush l1 a b c
        r lmovem l1 l1 LEFT LEFT COUNT 2 BULK
        assert_equal {a b c} [r lrange l1 0 -1]
        assert_equal {b a} [r lmovem l1 l1 LEFT LEFT EXACTLY 2 OBO]
        assert_equal {b a c} [r lrange l1 0 -1]
    }

    test {LMOVEM argument errors} {
        r del l1 str
        r rpush l1 a
        assert_error {*syntax*} {r lmovem l1 l2 UP LEFT}
        assert_error {*syntax*} {r lmovem l1 l2 LEFT LEFT COUNT 2}
        assert_error {*greater than 0*} {r lmovem l1 l2 LEFT LEFT COUNT 0 OBO}
        assert_error {*syntax*} {r lmovem l1 l2 LEFT LEFT COUNT 2 SIDEWAYS}
        r set str x
        assert_error {WRONGTYPE*} {r lmovem l1 str LEFT LEFT}
        assert_equal {a} [r lrange l1 0 -1]
    }

    test {BLMOVEM with EXACTLY waits until the list is long enough} {
        r del l1 l2
        set rd [valkey_deferring_client]
        $rd blmovem l1 l2 LEFT RIGHT 0 EXACTLY 2 BULK
        wait_for_blocked_clients_count 1
        r rpush l1 x
        after 100
        assert_equal 1 [s blocked_clients]
        r rpush l1 y
        assert_equal {x y} [$rd read]
        $rd close
        assert_equal {x y} [r lrange l2 0 -1]
    }

    test {BLMOVEM times out with nil} {
        r del l1 l2
        assert_equal {} [r blmovem l1 l2 LEFT LEFT 0.05]
    }

    # ---------------- set cardinality ----------------

    test {SDIFFCARD and SUNIONCARD} {
        r del k1 k2 k3
        r sadd k1 a b c
        r sadd k2 c d e
        assert_equal 2 [r sdiffcard 2 k1 k2]
        assert_equal 1 [r sdiffcard 2 k1 k2 LIMIT 1]
        assert_equal 3 [r sdiffcard 2 k1 nosuch]
        assert_equal 0 [r sdiffcard 2 k1 k1]
        assert_equal 0 [r sdiffcard 1 nosuch]
        assert_equal 5 [r sunioncard 2 k1 k2]
        assert_equal 5 [r sunioncard 3 k1 k2 k1]
        assert_equal 3 [r sunioncard 2 k1 k2 LIMIT 3]
        assert_equal 5 [r sunioncard 2 k1 k2 APPROX]
        r sadd k3 1 2 3
        assert_equal 6 [r sunioncard 2 k1 k3]
        assert_error {*numkeys*} {r sdiffcard 0 k1}
        assert_error {*can't be greater*} {r sunioncard 3 k1}
        assert_error {*syntax*} {r sdiffcard 1 k1 APPROX}
        assert_error {*can't be negative*} {r sunioncard 1 k1 LIMIT -1}
        r set str x
        assert_error {WRONGTYPE*} {r sunioncard 2 k1 str}
    }

    # ---------------- bitmaps ----------------

    test {BITRANGEINTARRAY returns set and clear bit offsets} {
        r del bm
        r setbit bm 1 1
        r setbit bm 9 1
        r setbit bm 10 1
        assert_equal {1 9 10} [r bitrangeintarray bm 0 -1]
        assert_equal {9 10} [r bitrangeintarray bm 1 1]
        assert_equal {9 10} [r bitrangeintarray bm 2 15 BIT]
        assert_equal {0 2 3 4 5 6 7} [r bitrangeintarray bm 0 0 ZEROS]
        assert_equal {} [r bitrangeintarray nosuch 0 -1]
        assert_equal {} [r bitrangeintarray bm 5 1]
    }

    test {BITRANGEINTARRAY LIMIT completes the byte in BYTE units} {
        r del bm
        r set bm "\xff\x01"
        assert_equal {0 1} [r bitrangeintarray bm 0 -1 BIT LIMIT 2]
        assert_equal {0 1 2 3 4 5 6 7} [r bitrangeintarray bm 0 -1 LIMIT 2]
        assert_equal {} [r bitrangeintarray bm 0 -1 LIMIT 0]
        assert_error {*can't be negative*} {r bitrangeintarray bm 0 -1 LIMIT -1}
        assert_error {*syntax*} {r bitrangeintarray bm 0 -1 BOGUS}
        assert_error {*not an integer*} {r bitrangeintarray bm x 1}
        r lpush lst a
        assert_error {WRONGTYPE*} {r bitrangeintarray lst 0 -1}
    }

    test {BITOP DIFF, DIFF1, ANDOR and ONE} {
        r del x y1 y2 d
        r set x "\xf0"
        r set y1 "\xcc"
        r set y2 "\x0f"
        r bitop DIFF d x y1 y2
        assert_equal "\x30" [r get d]
        r bitop DIFF1 d x y1 y2
        assert_equal "\x0f" [r get d]
        r bitop ANDOR d x y1 y2
        assert_equal "\xc0" [r get d]
        r bitop ONE d x y1 y2
        assert_equal "\x33" [r get d]
    }

    test {BITROAROP applies BITOP semantics, BITCONVERT keeps strings} {
        r del x y d
        r set x "\xf0"
        r set y "\x3c"
        assert_equal 1 [r bitroarop AND d x y]
        assert_equal "\x30" [r get d]
        assert_error {*at least two source keys*} {r bitroarop DIFF d x}
        assert_equal OK [r bitconvert x]
        assert_equal "\xf0" [r get x]
        assert_equal OK [r bitconvert nosuch]
        assert_equal 0 [r exists nosuch]
        r lpush lst a
        assert_error {WRONGTYPE*} {r bitconvert lst}
    }

    # ---------------- DIGEST ----------------

    test {DIGEST returns the XXH3 hex digest} {
        r set key1 "Hello world"
        assert_equal b6acb9d84a38ff74 [r digest key1]
        r set n 12345
        assert_equal [string length [r digest n]] 16
        assert_equal {} [r digest nosuch]
        r lpush lst a
        assert_error {WRONGTYPE*} {r digest lst}
    }

    # ---------------- HIMPORT ----------------

    test {HIMPORT builds hashes from a connection fieldset} {
        r del h
        assert_equal OK [r himport prepare fs name age city]
        r set h old
        assert_equal OK [r himport set h fs alice 30 paris]
        assert_equal {name alice age 30 city paris} [r hgetall h]
        assert_equal OK [r himport prepare fs only]
        assert_equal OK [r himport set h fs one]
        assert_equal {only one} [r hgetall h]
        assert_error {*number of values*} {r himport set h fs a b}
        assert_error {*no such fieldset*} {r himport set h nofs a}
        assert_error {*duplicate field*} {r himport prepare dup a a}
        assert_equal 1 [r himport discard fs]
        assert_equal 0 [r himport discard fs]
        r himport prepare a f
        r himport prepare b g
        assert_equal 2 [r himport discardall]
        assert_equal 0 [r himport discardall]
    }

    test {HIMPORT fieldsets are private to the connection and dropped on RESET} {
        r himport prepare mine f
        set other [valkey_client]
        assert_error {*no such fieldset*} {$other himport set h mine v}
        $other close
        r reset
        assert_error {*no such fieldset*} {r himport set h mine v}
    }

    # ---------------- BLESS ----------------

    test {BLESS SET, GET, CLEAR and SCAN} {
        r flushall
        r set k1 v
        r set k2 v
        assert_equal 1 [r bless set k1 NO-EVICT]
        assert_equal 0 [r bless set k1 NO-EVICT]
        assert_equal {NO-EVICT} [r bless get k1]
        assert_equal {} [r bless get k2]
        assert_equal {0 k1} [r bless scan 0 NO-EVICT]
        assert_equal 1 [s blessed_keys]
        assert_equal 1 [r bless clear k1 NO-EVICT]
        assert_equal 0 [r bless clear k1 NO-EVICT]
        assert_equal 0 [s blessed_keys]
        assert_error {*no such key*} {r bless set nosuch NO-EVICT}
        assert_error {*no such key*} {r bless get nosuch}
        assert_error {*only NO-EVICT*} {r bless set k1 FOREVER}
        assert_error {*} {r bless frob}
    }

    test {BLESS protection follows key deletion, overwrite, RENAME, FLUSHDB and SWAPDB} {
        r flushall
        r set k v
        r bless set k NO-EVICT
        r set k v2
        assert_equal {NO-EVICT} [r bless get k]
        r rename k k2
        assert_equal {} [r bless get k2]
        r bless set k2 NO-EVICT
        r del k2
        assert_equal 0 [s blessed_keys]
        r set k v
        r bless set k NO-EVICT
        r swapdb 0 9
        assert_equal {0 {}} [r bless scan 0 NO-EVICT]
        r select 9
        assert_equal {NO-EVICT} [r bless get k]
        r flushdb
        assert_equal 0 [s blessed_keys]
        r select 0
    }

    test {BLESS keyspace notifications} {
        r flushall
        r config set notify-keyspace-events KEg
        set rd [valkey_deferring_client]
        $rd psubscribe __keyevent@*__:*bless
        $rd read
        r set k v
        r bless set k NO-EVICT
        r bless clear k NO-EVICT
        assert_equal {pmessage __keyevent@*__:*bless __keyevent@0__:bless k} [$rd read]
        assert_equal {pmessage __keyevent@*__:*bless __keyevent@0__:unbless k} [$rd read]
        $rd close
        r config set notify-keyspace-events ""
    }

    test {BLESS survives DEBUG RELOAD and AOF rewrite + reload} {
        r flushall
        r set a 1
        r set b 2
        r bless set a NO-EVICT
        r debug reload
        assert_equal {NO-EVICT} [r bless get a]
        assert_equal {} [r bless get b]
        r config set appendonly yes
        r config set aof-use-rdb-preamble no
        waitForBgrewriteaof r
        r bgrewriteaof
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal {NO-EVICT} [r bless get a]
        assert_equal 1 [s blessed_keys]
        r config set appendonly no
        r config set aof-use-rdb-preamble yes
    } {OK} {needs:debug needs:save}

    test {RESTORE REPLACE keeps protection, DUMP does not carry it} {
        r flushall
        r set a 1
        r bless set a NO-EVICT
        set payload [r dump a]
        r restore a 0 $payload REPLACE
        assert_equal {NO-EVICT} [r bless get a]
        r restore c 0 $payload
        assert_equal {} [r bless get c]
    }

    test {Eviction never removes protected keys} {
        r flushall
        r config set maxmemory-policy allkeys-lru
        set used [s used_memory]
        r set keep [string repeat x 1000]
        r bless set keep NO-EVICT
        for {set i 0} {$i < 200} {incr i} { r set k$i [string repeat y 1000] }
        r config set maxmemory [expr {[s used_memory] - 50000}]
        for {set i 200} {$i < 400} {incr i} { catch {r set k$i [string repeat y 1000]} }
        assert_equal 1 [r exists keep]
        assert_morethan [s evicted_keys] 0
        r config set maxmemory 0
        r config set maxmemory-policy noeviction
    }

    test {Writes continue up to 1.25 x maxmemory when only protected keys remain} {
        r flushall
        r config set maxmemory-policy allkeys-random
        for {set i 0} {$i < 50} {incr i} {
            r set p$i [string repeat z 2000]
            r bless set p$i NO-EVICT
        }
        set used [s used_memory]
        # Slightly below current usage: eviction finds only protected keys.
        r config set maxmemory [expr {$used - 4096}]
        assert_equal OK [r set extra 1]
        # Far below: more than 25% over, so writes are refused.
        r config set maxmemory [expr {$used / 2}]
        assert_error {OOM*} {r set extra2 [string repeat q 100]}
        assert_equal 50 [s blessed_keys]
        r config set maxmemory 0
        r config set maxmemory-policy noeviction
    }
}

start_server {tags {"cmo cmo-commands-b2 repl external:skip"}} {
    start_server {} {
        set primary [srv -1 client]
        set replica [srv 0 client]
        $replica replicaof [srv -1 host] [srv -1 port]
        wait_for_sync $replica

        test {Blocking moves replicate as their non-blocking forms} {
            set repl [attach_to_replication_stream_on_connection -1]
            set rd [valkey_deferring_client -1]
            $rd bzmove zs zd MIN 0 COUNT 3
            wait_for_blocked_clients_count 1 100 10 -1
            $primary zadd zs 1 a
            assert_equal {{a 1}} [$rd read]
            $rd blmovem ls ld LEFT RIGHT 0 EXACTLY 2 OBO
            wait_for_blocked_clients_count 1 100 10 -1
            $primary rpush ls x y
            assert_equal {x y} [$rd read]
            $rd close
            assert_replication_stream $repl {
                {select *}
                {zadd zs 1 a}
                {zmove zs zd MIN COUNT 3}
                {rpush ls x y}
                {lmovem ls ld LEFT RIGHT EXACTLY 2 OBO}
            }
            close_replication_stream $repl
        }

        test {HIMPORT SET replicates as DEL + HSET, BLESS replicates as is} {
            $primary himport prepare fs f1 f2
            $primary himport set hh fs v1 v2
            $primary bless set hh NO-EVICT
            wait_for_ofs_sync $primary $replica
            assert_equal {f1 v1 f2 v2} [$replica hgetall hh]
            assert_equal {NO-EVICT} [$replica bless get hh]
        }

        test {Replica receives protection through a full sync} {
            $primary set full 1
            $primary bless set full NO-EVICT
            $replica replicaof no one
            $replica flushall
            $replica replicaof [srv -1 host] [srv -1 port]
            wait_for_sync $replica
            wait_for_ofs_sync $primary $replica
            assert_equal {NO-EVICT} [$replica bless get full]
        }
    }
}
