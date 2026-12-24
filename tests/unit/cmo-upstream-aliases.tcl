start_server {tags {"cmo upstream-aliases"}} {
    test {forkless-policy is an alias of bgsave-default-method} {
        assert_equal fork [lindex [r config get forkless-policy] 1]
        assert_equal OK [r config set forkless-policy require-fork]
        assert_equal fork [lindex [r config get bgsave-default-method] 1]
        assert_equal OK [r config set bgsave-default-method require-fork]
        assert_error {*} {r config set forkless-policy bogus}
        # prefer-forkless still needs forkless-infrastructure-enabled.
        if {[lindex [r config get forkless-infrastructure-enabled] 1] eq "no"} {
            assert_error {*} {r config set forkless-policy prefer-forkless}
        }
    }

    test {PHPATHEXISTS / PHPATHCOUNT} {
        r del ph
        r phset ph /a FIELDS 1 f 1
        r phset ph /a/b FIELDS 1 f 1
        r phset ph /a/c FIELDS 1 f 1
        r phset ph /ab FIELDS 1 f 1
        assert_equal 1 [r phpathexists ph /a/b]
        assert_equal 0 [r phpathexists ph /zz]
        assert_equal [r phexists ph /a] [r phpathexists ph /a]
        assert_equal 4 [r phpathcount ph]
        assert_equal [r phcard ph] [r phpathcount ph]
        assert_equal 2 [r phpathcount ph PREFIX /a/]
        assert_equal 4 [r phpathcount ph PREFIX /a]
        assert_equal 0 [r phpathcount missing]
        assert_error {*syntax*} {r phpathcount ph BOGUS x}
    }

    test {PHPATHDEL with and without WITHSUBPATHS} {
        r del ph
        foreach p {/a /a/b /a/b/c /ab /x} { r phset ph $p FIELDS 1 f 1 }
        assert_equal 1 [r phpathdel ph /x]
        assert_equal 0 [r phpathdel ph /x]
        assert_equal 3 [r phpathdel ph /a WITHSUBPATHS]
        assert_equal 1 [r phpathexists ph /ab]
        assert_equal 1 [r phpathcount ph]
        assert_equal 0 [r phpathdel missing /a]
        assert_error {*syntax*} {r phpathdel ph /ab BOGUS}
    }
}
