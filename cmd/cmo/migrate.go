package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/migrate"
)

const migrateUsage = "usage: cmo migrate --from redis://SOURCE --to rediss://TARGET [--dry-run] [--pattern '*'] [--batch 100] [--replace] [--include-streams=true] [--json]"

// cmdMigrate live-imports keys from another RESP-compatible server. Put
// passwords in CMO_MIGRATE_FROM_PASSWORD and CMO_PASSWORD (target) rather
// than in the URLs, so they stay out of shell history.
func cmdMigrate(ctx context.Context, args []string, e env) error {
	fs := flags("migrate", e)
	from := fs.String("from", "", "source redis:// or rediss:// URL")
	to := fs.String("to", "", "target redis:// or rediss:// URL (your instance's connection string)")
	dry := fs.Bool("dry-run", false, "count keys by type without writing")
	pattern := fs.String("pattern", "*", "SCAN MATCH pattern")
	batch := fs.Int("batch", 100, "SCAN COUNT per round trip")
	replace := fs.Bool("replace", false, "overwrite keys that already exist on the target")
	includeStreams := fs.Bool("include-streams", true, "copy stream keys via XRANGE/XADD preserving entry IDs")
	asJSON := fs.Bool("json", false, "JSON summary")
	if _, err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if *from == "" || (*to == "" && !*dry) {
		return errors.New(migrateUsage)
	}
	src, err := migrate.ParseURL(*from, e.getenv("CMO_MIGRATE_FROM_PASSWORD"))
	if err != nil {
		return fmt.Errorf("--from: %w", err)
	}
	var dst migrate.Endpoint
	if !*dry {
		if dst, err = migrate.ParseURL(*to, e.getenv("CMO_PASSWORD")); err != nil {
			return fmt.Errorf("--to: %w", err)
		}
	}
	progress := func(s migrate.Summary) {
		if !*asJSON {
			fmt.Fprintf(e.err, "\rscanned %d  copied %d  existing %d  skipped %d", s.Scanned, s.Copied, s.Existing, s.Skipped)
		}
	}
	sum, err := migrate.Run(ctx, src, dst, migrate.Options{
		Pattern:     *pattern,
		Batch:       *batch,
		DryRun:      *dry,
		Replace:     *replace,
		SkipStreams: !*includeStreams,
		Progress:    progress,
	})
	if !*asJSON {
		fmt.Fprintln(e.err)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(e.out, sum)
	}
	mode := "copied"
	if *dry {
		mode = "would copy (dry run)"
	}
	fmt.Fprintf(e.out, "scanned %d keys; %s %d; already on target %d; skipped %d; expired during copy %d\n", sum.Scanned, mode, sum.Scanned-sum.Skipped-sum.Expired-sum.Existing, sum.Existing, sum.Skipped, sum.Expired)
	for t, n := range sum.ByType {
		fmt.Fprintf(e.out, "  %-7s %d\n", t, n)
	}
	for _, m := range sum.Errors {
		fmt.Fprintln(e.out, "  error:", m)
	}
	if len(sum.Errors) > 0 {
		return fmt.Errorf("%d keys failed", len(sum.Errors))
	}
	return nil
}
