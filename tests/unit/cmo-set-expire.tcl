start_server {tags {"cmo set-expire"}} {
    test {SEXPIRE family reply codes and conditions} {
        r del s
        r sadd s a b c
        assert_equal {1 1 -2} [r sexpire s 100 MEMBERS 3 a b nope]
        assert_equal {0} [r sexpire s 200 NX MEMBERS 1 a]
        assert_equal {1} [r sexpire s 200 XX MEMBERS 1 a]
        assert_equal {0} [r sexpire s 50 GT MEMBERS 1 a]
        assert_equal {1} [r sexpire s 50 LT MEMBERS 1 a]
        assert_equal {0} [r sexpire s 50 GT MEMBERS 1 c]
        assert_equal {1} [r sexpire s 50 LT MEMBERS 1 c]
        assert_equal {-2 -2} [r sexpire missing 10 MEMBERS 2 a b]
        assert_error {*numMembers*} {r sexpire s 10 MEMBERS 2 a}
        assert_error {*MEMBERS*} {r sexpire s 10 NX FIELDS 1 a}
        assert_error {*syntax*} {r sexpire s 10 ZZ MEMBERS 1 a}
        r set str x
        assert_error {WRONGTYPE*} {r sexpire str 10 MEMBERS 1 a}
    }

    test {STTL SPTTL SEXPIRETIME SPEXPIRETIME SPERSIST} {
        r del s
        r sadd s a b
        r spexpireat s 4102444800000 MEMBERS 1 a
        assert_equal {4102444800 -1 -2} [r sexpiretime s MEMBERS 3 a b x]
        assert_equal {4102444800000} [r spexpiretime s MEMBERS 1 a]
        r spexpire s 100000 MEMBERS 1 b
        set ttl [lindex [r spttl s MEMBERS 1 b] 0]
        assert_range $ttl 90000 100000
        assert_equal 100 [lindex [r sttl s MEMBERS 1 b] 0]
        assert_equal {1 1 -2} [r spersist s MEMBERS 3 a b x]
        assert_equal {-1 -1} [r sttl s MEMBERS 2 a b]
        assert_equal {-2} [r sttl missing MEMBERS 1 a]
    }

    test {a time in the past removes the member, and the key when empty} {
        r del s
        r sadd s a b
        assert_equal {2} [r sexpire s 0 MEMBERS 1 a]
        assert_equal {b} [r smembers s]
        assert_equal {2} [r spexpireat s 1 MEMBERS 1 b]
        assert_equal 0 [r exists s]
    }

    test {expired members disappear on access} {
        r del s
        r sadd s a b c
        r spexpire s 50 MEMBERS 2 a b
        after 120
        assert_equal {c} [r smembers s]
        assert_equal 1 [r scard s]
        assert_equal 0 [r sismember s a]
        r spexpire s 50 MEMBERS 1 c
        after 120
        assert_equal 0 [r exists s]
    }

    test {active reclaim removes members of untouched keys} {
        r flushall
        r sadd s a
        r spexpire s 10 MEMBERS 1 a
        # DBSIZE does not look the key up, so only the cron pass can empty it.
        wait_for_condition 50 100 {
            [r dbsize] == 0
        } else {
            fail "active reclaim did not remove the expired member"
        }
    }

    test {SADDEX expiry options, KEEPTTL, discard and MNX/MXX} {
        r del s
        assert_equal 1 [r saddex s EX 100 MEMBERS 2 a b]
        assert_equal {100 100} [r sttl s MEMBERS 2 a b]
        assert_equal 1 [r saddex s KEEPTTL MEMBERS 2 a c]
        assert_equal {100 -1} [r sttl s MEMBERS 2 a c]
        assert_equal 1 [r saddex s MEMBERS 1 a]
        assert_equal {-1} [r sttl s MEMBERS 1 a]
        assert_equal 0 [r saddex s MEMBERS 1 a]
        assert_equal 0 [r saddex s MNX PX 1000 MEMBERS 2 a z]
        assert_equal 0 [r sismember s z]
    }

    test {SADDEX MNX/MXX all-or-nothing and past times} {
        r del s
        r sadd s a b
        assert_equal 0 [r saddex s MNX MEMBERS 2 a z]
        assert_equal 0 [r sismember s z]
        assert_equal 1 [r saddex s MNX MEMBERS 2 y z]
        assert_equal 0 [r saddex s MXX EX 10 MEMBERS 2 a q]
        assert_equal 1 [r saddex s MXX EX 10 MEMBERS 2 a b]
        assert_equal {10 10} [r sttl s MEMBERS 2 a b]
        assert_equal 1 [r saddex s PXAT 1 MEMBERS 2 a nope]
        assert_equal 0 [r sismember s a]
        assert_equal 0 [r saddex s PXAT 1 MEMBERS 1 nope]
        assert_error {*syntax*} {r saddex s EX 10 KEEPTTL MEMBERS 1 a}
        assert_error {*invalid expire*} {r saddex s EX 0 MEMBERS 1 a}
    }

    test {SREM, re-add and SMOVE handle deadlines} {
        r del s d
        r sadd s a b
        r sexpire s 100 MEMBERS 2 a b
        r srem s a
        r sadd s a
        assert_equal {-1} [r sttl s MEMBERS 1 a]
        assert_equal 1 [r smove s d b]
        assert_equal {100} [r sttl d MEMBERS 1 b]
        assert_equal {-2} [r sttl s MEMBERS 1 b]
        r del d
        r sadd d b
        assert_equal {-1} [r sttl d MEMBERS 1 b]
    }

    test {overwrite and FLUSHALL drop deadlines} {
        r del s
        r sadd s a
        r sexpire s 100 MEMBERS 1 a
        r set s str
        r del s
        r sadd s a
        assert_equal {-1} [r sttl s MEMBERS 1 a]
        r sexpire s 100 MEMBERS 1 a
        r flushall
        r sadd s a
        assert_equal {-1} [r sttl s MEMBERS 1 a]
    }

    test {DEBUG RELOAD and AOF rewrite keep deadlines} {
        r flushall
        r sadd s a b
        r spexpireat s 4102444800000 MEMBERS 1 a
        r debug reload
        assert_equal {4102444800000 -1} [r spexpiretime s MEMBERS 2 a b]
        r config set appendonly yes
        waitForBgrewriteaof r
        r debug loadaof
        assert_equal {4102444800000 -1} [r spexpiretime s MEMBERS 2 a b]
        r config set appendonly no
    } {OK} {needs:debug}

    test {keyspace events for member expiry} {
        r config set notify-keyspace-events KEs
        set rd [valkey_deferring_client]
        $rd psubscribe __keyevent@*__:sexpire* __keyevent@*__:spersist
        $rd read
        $rd read
        r del s
        r sadd s a
        r sexpire s 100 MEMBERS 1 a
        r spersist s MEMBERS 1 a
        r sexpire s 0 MEMBERS 1 a
        assert_equal sexpire [lindex [split [lindex [$rd read] 2] :] 1]
        assert_equal spersist [lindex [split [lindex [$rd read] 2] :] 1]
        assert_equal sexpired [lindex [split [lindex [$rd read] 2] :] 1]
        $rd close
        r config set notify-keyspace-events ""
    }
}

start_server {tags {"cmo set-expire repl external:skip"}} {
    start_server {} {
        set primary [srv -1 client]
        set replica [srv 0 client]
        $replica replicaof [srv -1 host] [srv -1 port]
        wait_for_sync $replica

        test {member deadlines and reclaim replicate} {
            $primary sadd s a b c
            $primary spexpire s 100000 MEMBERS 1 a
            $primary saddex s PX 100000 MEMBERS 1 d
            wait_for_ofs_sync $primary $replica
            assert_equal 1 [expr {[lindex [$replica spexpiretime s MEMBERS 1 a] 0] > 0}]
            assert_equal [$primary spexpiretime s MEMBERS 2 a d] [$replica spexpiretime s MEMBERS 2 a d]
            $primary spexpire s 50 MEMBERS 1 b
            after 150
            assert_equal 0 [$primary sismember s b]
            wait_for_ofs_sync $primary $replica
            assert_equal 0 [$replica sismember s b]
            assert_equal [lsort [$primary smembers s]] [lsort [$replica smembers s]]
        }
    }
}
