start_server {tags {"cmo" "external:skip"}} {
    test {READONLY and READWRITE error outside cluster mode when extended-redis-compatibility is yes} {
        r config set extended-redis-compatibility yes
        assert_error {*cluster support disabled*} {r readonly}
        assert_error {*cluster support disabled*} {r readwrite}
        r config set extended-redis-compatibility no
        assert_equal OK [r readonly]
        assert_equal OK [r readwrite]
    }

    test {LOLWUT emits a space after ver. across default and versioned modes} {
        r config set extended-redis-compatibility yes
        assert_match {*Redis ver. *} [r lolwut]
        assert_match {*Redis ver. *} [r lolwut version 5]
        assert_match {*Redis ver. *} [r lolwut version 6]
        assert_match {*Redis ver. *} [r lolwut version 9]

        r config set extended-redis-compatibility no
        assert_match {*Valkey ver. *} [r lolwut]
        assert_match {*Valkey ver. *} [r lolwut version 5]
        assert_match {*Valkey ver. *} [r lolwut version 6]
        assert_match {*Valkey ver. *} [r lolwut version 9]
    }

    test {RESP2 rejects non-pubsub commands after SSUBSCRIBE and restores after SUNSUBSCRIBE} {
        set rd [valkey_deferring_client]
        $rd ssubscribe cmo:shard:1
        assert_equal {ssubscribe cmo:shard:1 1} [$rd read]

        # Non-pubsub commands must be rejected while in RESP2 pubsub mode.
        $rd get cmo:blocked:key
        assert_error {*Can't execute 'get': only (P|S)SUBSCRIBE*} {$rd read}

        $rd set cmo:blocked:key val
        assert_error {*Can't execute 'set': only (P|S)SUBSCRIBE*} {$rd read}

        # PING remains allowed in RESP2 pubsub mode.
        $rd ping
        assert_equal {pong {}} [$rd read]

        # SUNSUBSCRIBE exits pubsub mode and restores normal commands.
        $rd sunsubscribe cmo:shard:1
        assert_equal {sunsubscribe cmo:shard:1 0} [$rd read]

        $rd set cmo:after:unsub ok
        assert_equal OK [$rd read]
        assert_equal ok [r get cmo:after:unsub]
        $rd close
    }

    test {XGROUP CREATE supports MKSTREAM and ENTRIESREAD and reports entries-read in XINFO GROUPS} {
        r del cmo:stream:compat
        assert_equal OK [r xgroup create cmo:stream:compat grp0 $ mkstream entriesread 0]
        assert_equal OK [r xgroup create cmo:stream:compat grp3 $ entriesread 3]
        assert_equal OK [r xgroup create cmo:stream:compat grpneg $ entriesread -1]
        assert_error {*value for ENTRIESREAD must be positive or -1*} {
            r xgroup create cmo:stream:compat grpbad $ entriesread -3
        }

        set groups [r xinfo groups cmo:stream:compat]
        assert_equal 3 [llength $groups]
        set seen0 0
        set seen3 0
        foreach g $groups {
            set d [dict create {*}$g]
            if {[dict get $d name] eq "grp0"} {
                assert_equal 0 [dict get $d entries-read]
                set seen0 1
            } elseif {[dict get $d name] eq "grp3"} {
                assert_equal 3 [dict get $d entries-read]
                set seen3 1
            }
        }
        assert_equal 1 $seen0
        assert_equal 1 $seen3
    }

    test {ACL SETUSER and ACL GETUSER return consistent structured fields} {
        assert_equal OK [r acl setuser cmo_compat_u on >compat-pass-1234 ~app:* &chan:* +get +set]
        set info [r acl getuser cmo_compat_u]
        set d [dict create {*}$info]
        assert {[lsearch -exact [dict get $d flags] "on"] >= 0}
        assert_equal 1 [llength [dict get $d passwords]]
        assert_match {*+get*} [dict get $d commands]
        assert_match {*+set*} [dict get $d commands]
        assert_match {*app:*} [dict get $d keys]
        assert_match {*chan:*} [dict get $d channels]
        assert_equal 1 [r acl deluser cmo_compat_u]
    }
}
