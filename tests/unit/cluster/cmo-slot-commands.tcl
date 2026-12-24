# SFLUSH, TRIMSLOTS and CLUSTER MIGRATION in cluster mode.

start_cluster 1 1 {tags {cmo external:skip cluster}} {
    set primary [srv 0 client]
    set replica [srv -1 client]

    test {SFLUSH deletes the keys of served slots and replies with the flushed ranges} {
        # {a} and {b} hash to different slots.
        set sa [$primary cluster keyslot "{a}"]
        set sb [$primary cluster keyslot "{b}"]
        $primary set "{a}1" x
        $primary set "{a}2" x
        $primary set "{b}1" x
        assert_equal [list [list $sa $sa]] [$primary sflush $sa $sa]
        assert_equal 0 [$primary exists "{a}1" "{a}2"]
        assert_equal 1 [$primary exists "{b}1"]
        wait_for_ofs_sync $primary $replica
        $replica readonly
        assert_equal 0 [$replica exists "{a}1"]
        assert_equal 1 [$replica exists "{b}1"]
        assert_equal [list [list 0 16383]] [$primary sflush 0 16383 ASYNC]
        assert_equal 0 [$primary dbsize]
    }

    test {SFLUSH validates its ranges} {
        assert_error {*greater than end*} {$primary sflush 10 5}
        assert_error {*multiple times*} {$primary sflush 0 10 5 20}
        assert_error {*} {$primary sflush 0 16384}
        assert_error {*wrong number of arguments*} {$primary sflush 0}
        assert_error {*syntax*} {$primary sflush 0 1 2}
    }

    test {TRIMSLOTS deletes keys of the given slots and replicates} {
        set sa [$primary cluster keyslot "{a}"]
        $primary set "{a}1" x
        $primary set "{b}1" x
        assert_equal OK [$primary trimslots RANGES 1 $sa $sa]
        assert_equal 0 [$primary exists "{a}1"]
        assert_equal 1 [$primary exists "{b}1"]
        wait_for_ofs_sync $primary $replica
        assert_equal 0 [$replica exists "{a}1"]
        assert_error {*syntax*} {$primary trimslots RANGES 2 0 1}
        assert_error {*syntax*} {$primary trimslots BOGUS 1 0 1}
    }

    test {CLUSTER MIGRATION STATUS, CANCEL and IMPORT} {
        assert_equal {} [$primary cluster migration status]
        assert_equal {} [$primary cluster migration status ALL]
        assert_equal {} [$primary cluster migration status ID [string repeat a 40]]
        assert_equal 0 [$primary cluster migration cancel ALL]
        assert_equal 0 [$primary cluster migration cancel ID [string repeat a 40]]
        assert_error {*CLUSTER MIGRATESLOTS*} {$primary cluster migration import 0 100}
        assert_error {*syntax*} {$primary cluster migration cancel}
    }
}
