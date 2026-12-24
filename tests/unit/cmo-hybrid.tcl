start_server {tags {"cmo" "external:skip"} overrides {save "" appendonly no cmo-hybrid-enabled yes cmo-hybrid-file cmo-hybrid.dat cmo-hybrid-min-value 64}} {
    proc hybrid_field {name} {
        set info [r info cmo_hybrid]
        return [getInfoProperty $info $name]
    }

    test {Small strings stay in DRAM} {
        r set small hello
        assert_equal hello [r get small]
        assert_equal 0 [hybrid_field cmo_hybrid_spilled_keys]
    }

    test {Large strings spill to flash and promote on read} {
        set payload [string repeat a 80]
        r set big $payload
        assert_equal 1 [hybrid_field cmo_hybrid_spilled_keys]
        assert_equal 1 [hybrid_field cmo_hybrid_spills]
        assert_equal $payload [r get big]
        assert_equal 0 [hybrid_field cmo_hybrid_spilled_keys]
        assert_equal 1 [hybrid_field cmo_hybrid_promotions]
    }

    test {Deleting a spilled key drops the flash record} {
        r set big [string repeat b 80]
        assert_equal 1 [hybrid_field cmo_hybrid_spilled_keys]
        r del big
        assert_equal 0 [hybrid_field cmo_hybrid_spilled_keys]
        assert_equal {} [r get big]
    }

    test {A snapshot stores the real value, not the flash locator} {
        set payload [string repeat c 96]
        r set snap $payload
        assert_equal 1 [hybrid_field cmo_hybrid_spilled_keys]
        r save
        restart_server 0 true false
        assert_equal $payload [r get snap]
    }
}

# The background-thread save (bgsave-default-method forkless) must not run
# while hybrid storage or tiering is on: those features read flash stores and
# swap database entries from the main thread while the save thread iterates.
start_server {tags {"cmo" "external:skip"} overrides {save "" appendonly no forkless-infrastructure-enabled yes bgsave-default-method forkless}} {
    test {Background forkless save is used when hybrid storage and tiering are off} {
        r set k v
        r bgsave
        waitForBgsave r
        assert_equal forkless [s rdb_last_bgsave_type]
    }

    test {Tiering makes a forkless BGSAVE fall back to fork} {
        r config set tiering-enabled yes
        set loglines [count_log_lines 0]
        r bgsave
        waitForBgsave r
        r config set tiering-enabled no
        assert_equal fork [s rdb_last_bgsave_type]
        verify_log_message 0 "*Falling back to fork-based save*tiering*" $loglines
    }
}

start_server {tags {"cmo" "external:skip"} overrides {save "" appendonly no forkless-infrastructure-enabled yes bgsave-default-method forkless cmo-hybrid-enabled yes cmo-hybrid-file cmo-hybrid.dat cmo-hybrid-min-value 64}} {
    test {Hybrid storage makes a forkless BGSAVE fall back to fork} {
        set payload [string repeat h 200]
        for {set i 0} {$i < 50} {incr i} {
            r set big$i $payload
        }
        set loglines [count_log_lines 0]
        r bgsave
        waitForBgsave r
        assert_equal fork [s rdb_last_bgsave_type]
        verify_log_message 0 "*Falling back to fork-based save*hybrid*" $loglines
        r debug reload
        assert_equal $payload [r get big7]
    }
}
