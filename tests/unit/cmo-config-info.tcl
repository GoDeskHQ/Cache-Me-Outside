# Config and INFO parity (B1): new options, their defaults, bounds and
# rewrite, and the presence, type and behaviour of the new INFO fields.

proc cmo_info_field {section field} {
    set info [r info $section]
    if {[regexp "\r\n$field:(\[^\r\n\]*)\r\n" "\r\n$info" -> value]} {
        return $value
    }
    return {}
}

start_server {tags {"cmo cmo-config-info external:skip"}} {
    set defaults {
        tls-groups {}
        tls-expected-peer-name {}
        slowlog-entry-max-argc 32
        slowlog-entry-max-string-len 128
        io-threads-client-types all
        hash-min-template-entries 0
        hash-max-template-entries 0
        hash-rdb-load-min-template-entries 0
        hash-rdb-load-max-template-entries 0
        hash-rdb-load-template-disassembly-threshold 0
        array-slice-size 4096
        array-sparse-kmax 10
        array-sparse-kmin 5
        backup-sealed-ttl 0
        backupdirname backupdir
        bitmap-default-roaring no
        config-rewrite-source-aware no
        key-memory-histograms no
        lazyexpire-nested-arbitrary-keys yes
        lookahead 16
        off-cpu-tracking yes
        preload-file {}
        stream-idmp-duration 100
        stream-idmp-maxsize 100
        stream-stats no
        aof-load-corrupt-tail-max-size 0
        repl-compression-max-latency 100
        repl-rdb-channel no
        replica-full-sync-buffer-limit 0
        cluster-bus-port-protected-mode no
        cluster-compatibility-sample-ratio 0
        cluster-slot-migration-handoff-max-lag-bytes 1048576
        cluster-slot-migration-max-archived-tasks 32
        cluster-slot-migration-sync-buffer-drain-timeout 60000
        cluster-slot-migration-write-pause-timeout 10000
        maxmemory-eval-scripts 0
    }

    test {New config options report their documented defaults} {
        dict for {name value} $defaults {
            set got [lindex [r config get $name] 1]
            assert_equal $value $got "default of $name"
        }
    }

    test {Aliases share state with the existing options} {
        r config set repl-rdb-channel yes
        assert_equal yes [lindex [r config get dual-channel-replication-enabled] 1]
        r config set repl-rdb-channel no
        r config set maxmemory-eval-scripts 1mb
        assert_equal 1048576 [lindex [r config get maxmemory-scripts] 1]
        r config set maxmemory-eval-scripts 0
    }

    test {Numeric bounds and validators are enforced} {
        assert_error {*} {r config set slowlog-entry-max-argc 1}
        assert_error {*} {r config set slowlog-entry-max-string-len 0}
        assert_error {*power of two*} {r config set array-slice-size 300}
        assert_error {*} {r config set array-slice-size 128}
        assert_error {*} {r config set array-slice-size 131072}
        assert_equal OK [r config set array-slice-size 1024]
        assert_error {*} {r config set stream-idmp-duration 0}
        assert_error {*} {r config set stream-idmp-duration 86401}
        assert_error {*} {r config set stream-idmp-maxsize 10001}
        assert_error {*} {r config set cluster-compatibility-sample-ratio 101}
        assert_error {*} {r config set io-threads-client-types bogus}
        assert_equal OK [r config set io-threads-client-types "normal replica"]
        assert_equal {normal replica} [lindex [r config get io-threads-client-types] 1]
        r config set io-threads-client-types all
        r config set array-slice-size 4096
    }

    test {tls-expected-peer-name accepts DNS names and refuses IP addresses} {
        assert_error {*DNS names only*} {r config set tls-expected-peer-name 10.0.0.1}
        assert_error {*DNS names only*} {r config set tls-expected-peer-name ::1}
        assert_error {*DNS names*} {r config set tls-expected-peer-name "bad_name!"}
        assert_equal OK [r config set tls-expected-peer-name "node1.example.com .cluster.local"]
        assert_equal {node1.example.com .cluster.local} [lindex [r config get tls-expected-peer-name] 1]
        r config set tls-expected-peer-name ""
    }

    test {Startup-only options cannot be changed at runtime} {
        assert_error {*} {r config set backupdirname other}
        assert_error {*} {r config set preload-file rdb:/tmp/x.rdb}
        assert_error {*} {r config set cluster-bus-port-protected-mode yes}
    }

    test {CONFIG REWRITE keeps the new options} {
        r config set slowlog-entry-max-argc 8
        r config set lookahead 32
        r config set stream-idmp-duration 600
        r config set bitmap-default-roaring yes
        r config set io-threads-client-types "normal primary"
        r config rewrite
        restart_server 0 true false
        assert_equal 8 [lindex [r config get slowlog-entry-max-argc] 1]
        assert_equal 32 [lindex [r config get lookahead] 1]
        assert_equal 600 [lindex [r config get stream-idmp-duration] 1]
        assert_equal yes [lindex [r config get bitmap-default-roaring] 1]
        assert_equal {normal primary} [lindex [r config get io-threads-client-types] 1]
        r config set slowlog-entry-max-argc 32
        r config set lookahead 16
        r config set stream-idmp-duration 100
        r config set bitmap-default-roaring no
        r config set io-threads-client-types all
        r config rewrite
    }

    test {slowlog-entry-max-argc and slowlog-entry-max-string-len trim entries} {
        r config set slowlog-log-slower-than 0
        r slowlog reset
        r config set slowlog-entry-max-argc 4
        r config set slowlog-entry-max-string-len 5
        r sadd myset a b c d e f g h
        set entry [lindex [r slowlog get 10] 0]
        foreach e [r slowlog get 10] {
            if {[lindex [lindex $e 3] 0] eq "sadd"} { set entry $e }
        }
        set args [lindex $entry 3]
        assert_equal 4 [llength $args]
        assert_match {*more arguments*} [lindex $args 3]
        r slowlog reset
        r set k [string repeat x 20]
        foreach e [r slowlog get 10] {
            if {[lindex [lindex $e 3] 0] eq "set"} { set entry $e }
        }
        assert_match {xxxxx... (15 more bytes)} [lindex [lindex $entry 3] 2]
        r config set slowlog-entry-max-argc 32
        r config set slowlog-entry-max-string-len 128
        r config set slowlog-log-slower-than 10000
        r slowlog reset
    }

    test {INFO slowlog counters track logged commands} {
        r config resetstat
        r config set slowlog-log-slower-than 0
        r ping
        r debug sleep 0.02
        set count [s slowlog_commands_count]
        assert {$count >= 2}
        assert {[s slowlog_commands_time_ms_max] >= 20}
        assert {[s slowlog_commands_time_ms_sum] >= 20}
        r config set slowlog-log-slower-than 10000
    }

    test {INFO server, clients and memory expose the new fields} {
        assert_equal standalone [cmo_info_field server server_mode]
        assert_equal {} [cmo_info_field server redis_mode]
        r config set extended-redis-compatibility yes
        assert_equal standalone [cmo_info_field server redis_mode]
        r config set extended-redis-compatibility no
        assert_equal c11-builtin [cmo_info_field server atomicvar_api]
        assert {[s active_clients] >= 1}
        set peak_time [s used_memory_peak_time]
        assert {$peak_time > 0 && $peak_time <= [clock seconds] + 1}
        foreach f {used_memory_scripts_eval_lru used_memory_hash_templates mem_clients_normal_shared
                   mem_clients_normal_unshared mem_replica_full_sync_buffer
                   mem_cluster_slot_migration_input_buffer mem_cluster_slot_migration_input_buffer_peak
                   mem_cluster_slot_migration_output_buffer} {
            assert_match {[0-9]*} [cmo_info_field memory $f]
        }
        foreach f {rdb_saves_consecutive_failures aof_cmd_duration backup_in_progress} {
            assert_match {[0-9]*} [cmo_info_field persistence $f]
        }
        assert_equal 0 [s backup_in_progress]
    }

    test {used_memory_scripts_eval_lru follows the EVAL script cache} {
        r script flush
        assert_equal 0 [s used_memory_scripts_eval_lru]
        r eval {return 1} 0
        assert {[s used_memory_scripts_eval_lru] > 0}
        r script flush
    }

    test {INFO stats expose the new fields} {
        foreach f {expired_keys_active expired_subkeys expired_subkeys_active slowlog_commands_count
                   slowlog_commands_time_ms_sum slowlog_commands_time_ms_max total_client_processing_events
                   eventloop_cycles_with_clients_processing avg_pipeline_length_sum avg_pipeline_length_cnt
                   eventloop_off_cpu_events slow_command_off_cpu_events total_net_repl_uncompressed_bytes
                   total_net_repl_decompressed_bytes blessed_keys hash_templates hash_template_keys} {
            assert_match {[0-9]*} [cmo_info_field stats $f]
        }
        assert_match {[0-9]*.[0-9][0-9]} [s avg_pipeline_length]
        # Only shown when sampling is on.
        assert_equal {} [cmo_info_field stats cluster_incompatible_ops]
    }

    test {INFO debug exposes Lua allocator fields} {
        set info [r info debug]
        foreach f {allocator_allocated_lua allocator_active_lua allocator_resident_lua allocator_frag_bytes_lua} {
            assert_match "*$f:*" $info
        }
    }

    test {Pipelined commands raise avg_pipeline_length} {
        r config resetstat
        set rd [valkey_deferring_client]
        set cmds {}
        for {set i 0} {$i < 50} {incr i} { append cmds "*1\r\n\$4\r\nPING\r\n" }
        $rd write $cmds
        $rd flush
        for {set i 0} {$i < 50} {incr i} { $rd read }
        $rd close
        assert {[s avg_pipeline_length_sum] >= 50}
        assert {[s total_client_processing_events] >= 1}
        assert {[s eventloop_cycles_with_clients_processing] >= 1}
        assert {[s avg_pipeline_length] > 1}
    }

    test {Active expiry is counted in expired_keys_active} {
        r config resetstat
        r debug set-active-expire 1
        r set ek v px 1
        wait_for_condition 100 50 {
            [s expired_keys_active] >= 1
        } else {
            fail "active expire did not count"
        }
        assert {[s expired_keys] >= [s expired_keys_active]}
    }

    test {Hash field expiry is reported as expired_subkeys} {
        r config resetstat
        r hset h f1 v1 f2 v2
        r hpexpire h 1 FIELDS 1 f1
        wait_for_condition 100 50 {
            [s expired_subkeys] >= 1 && [s expired_subkeys_active] >= 1
        } else {
            fail "hash field expiry not counted"
        }
        assert_equal [s expired_fields] [s expired_subkeys]
    }

    test {Off-CPU time is counted for event loop cycles and slow commands} {
        r config resetstat
        r config set slowlog-log-slower-than 0
        # DEBUG SLEEP blocks in the kernel, so the cycle is off the CPU.
        r debug sleep 0.05
        r ping
        assert {[s eventloop_off_cpu_events] >= 1}
        assert {[s slow_command_off_cpu_events] >= 1}
        r config set off-cpu-tracking no
        r config resetstat
        r debug sleep 0.05
        r ping
        assert_equal 0 [s eventloop_off_cpu_events]
        r config set off-cpu-tracking yes
        r config set slowlog-log-slower-than 10000
    }

    test {cluster-compatibility-sample-ratio counts cross-slot commands} {
        r config resetstat
        r config set cluster-compatibility-sample-ratio 100
        r mset "{tag}a" 1 "{tag}b" 2
        assert_equal 0 [s cluster_incompatible_ops]
        r mset a 1 b 2 c 3
        assert_equal 1 [s cluster_incompatible_ops]
        r config set cluster-compatibility-sample-ratio 0
    }

    test {rdb_saves_consecutive_failures counts failed saves and resets on success} {
        set dir [lindex [r config get dir] 1]
        # A directory whose name collides with the RDB file makes the final
        # rename fail, so every save fails, also when the tests run as root
        # (CI containers), where a read-only directory is still writable.
        set rdb_path [file join $dir [lindex [r config get dbfilename] 1]]
        file delete -force $rdb_path
        file mkdir $rdb_path
        catch {r save}
        catch {r save}
        set failures [s rdb_saves_consecutive_failures]
        file delete -force $rdb_path
        assert {$failures >= 2}
        r save
        assert_equal 0 [s rdb_saves_consecutive_failures]
    } {} {needs:save}

    test {aof_cmd_duration grows with writes and resets after rewrite} {
        r config set appendonly yes
        waitForBgrewriteaof r
        for {set i 0} {$i < 2000} {incr i} { r incr aofcounter }
        assert {[s aof_cmd_duration] > 0}
        r bgrewriteaof
        waitForBgrewriteaof r
        assert_equal 0 [s aof_cmd_duration]
        r config set appendonly no
    } {OK} {needs:save}
}

start_server {tags {"cmo cmo-config-info repl external:skip"}} {
    start_server {} {
        set primary [srv -1 client]
        set primary_host [srv -1 host]
        set primary_port [srv -1 port]
        set replica [srv 0 client]

        test {Replica INFO reports sync attempts, link uptime and disconnect time} {
            $replica replicaof $primary_host $primary_port
            wait_for_condition 100 100 {
                [string match {*master_link_status:up*} [$replica info replication]]
            } else {
                fail "replication did not start"
            }
            set info [$replica info replication]
            assert {[getInfoProperty $info master_total_sync_attempts] >= 1}
            assert {[getInfoProperty $info master_current_sync_attempts] >= 1}
            assert_match {[0-9]*} [getInfoProperty $info master_link_up_since_seconds]
            assert_match {[0-9]*} [getInfoProperty $info total_disconnect_time_sec]
            assert_match {[0-9]*} [getInfoProperty $info replica_full_sync_buffer_size]
            assert_match {[0-9]*} [getInfoProperty $info replica_full_sync_buffer_peak]
            assert_match {[0-9]*} [getInfoProperty $info master_client_io_thread]

            set before [getInfoProperty $info master_total_sync_attempts]
            $replica client kill type master
            wait_for_condition 100 100 {
                [string match {*master_link_status:up*} [$replica info replication]] &&
                [getInfoProperty [$replica info replication] master_total_sync_attempts] > $before
            } else {
                fail "replica did not reconnect"
            }
            $replica replicaof no one
        }
    }
}

test {cluster-bus-port-protected-mode refuses to start a cluster node without TLS on the bus} {
    set dir [tmpdir protected-bus]
    set port [find_available_port $::baseport $::portcount]
    catch {
        exec $::VALKEY_SERVER_BIN --port $port --dir $dir --cluster-enabled yes \
            --cluster-config-file nodes-protected.conf --cluster-bus-port-protected-mode yes
    } out
    assert_match {*cluster-bus-port-protected-mode is enabled but tls-cluster is off*} $out
} {} {external:skip}

if {$::tls} {
    start_server {tags {"cmo cmo-config-info tls external:skip"}} {
        test {tls-groups applies to the TLS context and refuses unknown groups} {
            assert_equal OK [r config set tls-groups "X25519:P-256"]
            assert_equal {X25519:P-256} [lindex [r config get tls-groups] 1]
            assert_error {*} {r config set tls-groups "no-such-group"}
            # The server keeps serving TLS clients with the last good context.
            set c [valkey_client]
            assert_equal PONG [$c ping]
            $c close
            r config set tls-groups ""
        }
    }

    start_server {tags {"cmo cmo-config-info tls repl external:skip"}} {
        start_server {} {
            set primary_host [srv -1 host]
            set primary_port [srv -1 port]
            set replica [srv 0 client]

            test {tls-expected-peer-name rejects a primary whose certificate does not match} {
                $replica config set tls-expected-peer-name wrong.example.com
                $replica replicaof $primary_host $primary_port
                after 2000
                assert_match {*master_link_status:down*} [$replica info replication]
            }

            test {tls-expected-peer-name accepts a primary whose certificate matches} {
                $replica config set tls-expected-peer-name "nomatch.example.com localhost"
                wait_for_condition 100 100 {
                    [string match {*master_link_status:up*} [$replica info replication]]
                } else {
                    fail "replica did not connect with a matching peer name"
                }
                $replica replicaof no one
                $replica config set tls-expected-peer-name ""
            }
        }
    }
}
