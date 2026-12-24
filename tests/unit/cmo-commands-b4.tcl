# Argument-level parity (B4): SET / DELEX digest conditions, DELEX without a
# condition, ZUNION / ZINTER AGGREGATE COUNT, XADD / XTRIM KEEPREF | DELREF |
# ACKED, and XREAD / XREADGROUP MAXCOUNT.

start_server {tags {"cmo cmo-commands-b4 external:skip"}} {

    test {SET IFDEQ and IFDNE compare the value digest} {
        r del k
        r set k v1
        set d [r digest k]
        assert_equal OK [r set k v2 IFDEQ $d]
        assert_equal v2 [r get k]
        assert_equal {} [r set k v3 IFDEQ $d]
        assert_equal v2 [r get k]
        assert_equal OK [r set k v3 IFDEQ [string toupper [r digest k]]]
        assert_equal {} [r set k v4 IFDNE [r digest k]]
        assert_equal OK [r set k v4 IFDNE $d]
        # Missing key: IFDEQ never creates, IFDNE does.
        r del k
        assert_equal {} [r set k v IFDEQ $d]
        assert_equal 0 [r exists k]
        assert_equal OK [r set k v IFDNE $d]
        assert_equal v [r get k]
        assert_error {*syntax*} {r set k v NX IFDEQ $d}
        r lpush lst a
        assert_error {WRONGTYPE*} {r set lst v IFDEQ $d}
    }

    test {DELEX IFDEQ, IFDNE and the unconditional form} {
        r set k v
        set d [r digest k]
        assert_equal 0 [r delex k IFDNE $d]
        assert_equal 1 [r delex k IFDEQ $d]
        assert_equal 0 [r exists k]
        r set k v
        assert_equal 1 [r delex k IFDNE 0000000000000000]
        r lpush lst a
        assert_error {WRONGTYPE*} {r delex lst IFDEQ $d}
        assert_equal 1 [r delex lst]
        assert_equal 0 [r delex nosuch]
    }

    test {ZUNION and ZINTER AGGREGATE COUNT} {
        r del z1 z2 z3 dst
        r zadd z1 1 a 2 b
        r zadd z2 5 b 6 c
        r zadd z3 9 b
        assert_equal {a 1 c 1 b 3} [r zunion 3 z1 z2 z3 AGGREGATE COUNT WITHSCORES]
        assert_equal {a 2 c 3 b 6} [r zunion 3 z1 z2 z3 WEIGHTS 2 3 1 AGGREGATE COUNT WITHSCORES]
        assert_equal {b 3} [r zinter 3 z1 z2 z3 AGGREGATE COUNT WITHSCORES]
        assert_equal 1 [r zinterstore dst 2 z1 z2 AGGREGATE COUNT]
        assert_equal {b 2} [r zrange dst 0 -1 WITHSCORES]
        assert_equal 3 [r zunionstore dst 2 z1 z2 AGGREGATE COUNT]
        assert_error {*syntax*} {r zunion 1 z1 AGGREGATE AVG}
    }

    test {XTRIM DELREF removes PEL references, KEEPREF keeps them} {
        r del s
        foreach i {1 2 3 4} { r xadd s $i-0 f v }
        r xgroup create s g 0
        r xreadgroup GROUP g c COUNT 4 STREAMS s >
        assert_equal 1 [r xtrim s MAXLEN 3 KEEPREF]
        assert_equal 4 [lindex [r xpending s g] 0]
        assert_equal 1 [r xtrim s MAXLEN 2 DELREF]
        # Entries 1 and 2 are gone; their references too.
        assert_equal 2 [lindex [r xpending s g] 0]
        assert_equal {3-0} [lindex [r xpending s g] 1]
    }

    test {XTRIM ACKED trims only entries every group delivered and acknowledged} {
        r del s
        foreach i {1 2 3 4 5} { r xadd s $i-0 f v }
        # No groups: nothing is acknowledged, nothing is trimmed.
        assert_equal 0 [r xtrim s MAXLEN 1 ACKED]
        r xgroup create s g1 0
        r xgroup create s g2 0
        r xreadgroup GROUP g1 c COUNT 5 STREAMS s >
        r xreadgroup GROUP g2 c COUNT 2 STREAMS s >
        r xack s g1 1-0 2-0 3-0 4-0 5-0
        # g2 still has 1-0 pending.
        assert_equal 0 [r xtrim s MAXLEN 1 ACKED]
        r xack s g2 1-0 2-0
        # g2 never received 3-0, so only 1-0 and 2-0 can go.
        assert_equal 2 [r xtrim s MAXLEN 1 ACKED]
        assert_equal 3 [r xlen s]
        assert_equal {3-0} [lindex [lindex [r xrange s - + COUNT 1] 0] 0]
    }

    test {XADD with a trim clause honours the reference policy} {
        r del s
        r xadd s 1-0 f v
        r xgroup create s g 0
        r xreadgroup GROUP g c COUNT 1 STREAMS s >
        r xadd s MAXLEN 0 ACKED 2-0 f v
        assert_equal 2 [r xlen s]
        r xadd s DELREF MAXLEN 1 3-0 f v
        assert_equal 1 [r xlen s]
        assert_equal 0 [lindex [r xpending s g] 0]
    }

    test {XREAD and XREADGROUP MAXCOUNT cap entries across streams} {
        r del s1 s2
        foreach i {1 2 3} { r xadd s1 $i-0 f v; r xadd s2 $i-0 f v }
        set reply [r xread COUNT 2 MAXCOUNT 3 STREAMS s1 s2 0 0]
        assert_equal 2 [llength $reply]
        assert_equal 2 [llength [lindex [lindex $reply 0] 1]]
        assert_equal 1 [llength [lindex [lindex $reply 1] 1]]
        set reply [r xread MAXCOUNT 2 STREAMS s1 s2 0 0]
        assert_equal 1 [llength $reply]
        assert_equal 2 [llength [lindex [lindex $reply 0] 1]]
        assert_error {*greater than or equal to COUNT*} {r xread COUNT 5 MAXCOUNT 2 STREAMS s1 0}
        assert_error {*positive*} {r xread MAXCOUNT 0 STREAMS s1 0}
        r xgroup create s1 g 0
        r xgroup create s2 g 0
        set reply [r xreadgroup GROUP g c MAXCOUNT 4 STREAMS s1 s2 > >]
        assert_equal 3 [llength [lindex [lindex $reply 0] 1]]
        assert_equal 1 [llength [lindex [lindex $reply 1] 1]]
    }
}
