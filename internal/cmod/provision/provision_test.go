package provision

import (
	"context"
	"testing"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

func TestLedgerRecordsOnlyAndReportsConfiguredMemory(t *testing.T) {
	var p Provisioner = Ledger{}
	i := &store.Instance{MemoryMB: 256}
	ctx := context.Background()
	for name, f := range map[string]func(context.Context, *store.Instance) error{
		"Create": p.Create, "Start": p.Start, "Stop": p.Stop, "Delete": p.Delete, "Apply": p.Apply,
	} {
		if err := f(ctx, i); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	m, err := p.Metrics(ctx, i)
	if err != nil {
		t.Fatal(err)
	}
	if m.Source != "ledger" || m.MaxMemoryBytes != 256<<20 || m.UsedMemoryBytes != 0 {
		t.Fatalf("Metrics = %+v", m)
	}
}
