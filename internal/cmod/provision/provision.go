// Package provision applies instance state. Ledger records the desired state
// in the database only. The node agent (cmd/cmo-agent, internal/agent) pulls
// that state from GET /api/nodes/desired, reconciles it on its host and posts
// live state to POST /api/nodes/report. Instance metrics come from those
// reports; Ledger.Metrics is the fallback when no recent report exists. A
// push-style provisioner can still plug in behind the same interface.
package provision

import (
	"context"

	"github.com/GoDeskHQ/Cache-Me-Outside/internal/cmod/store"
)

type Metrics struct {
	Source           string  `json:"source"`
	UsedMemoryBytes  int64   `json:"used_memory_bytes"`
	MaxMemoryBytes   int64   `json:"max_memory_bytes"`
	Keys             int64   `json:"keys"`
	OpsPerSec        float64 `json:"ops_per_sec"`
	HitRatio         float64 `json:"hit_ratio"`
	ConnectedClients int64   `json:"connected_clients"`
}

type Provisioner interface {
	Create(ctx context.Context, i *store.Instance) error
	Start(ctx context.Context, i *store.Instance) error
	Stop(ctx context.Context, i *store.Instance) error
	Delete(ctx context.Context, i *store.Instance) error
	Apply(ctx context.Context, i *store.Instance) error
	Metrics(ctx context.Context, i *store.Instance) (Metrics, error)
}

type Ledger struct{}

func (Ledger) Create(context.Context, *store.Instance) error { return nil }
func (Ledger) Start(context.Context, *store.Instance) error  { return nil }
func (Ledger) Stop(context.Context, *store.Instance) error   { return nil }
func (Ledger) Delete(context.Context, *store.Instance) error { return nil }
func (Ledger) Apply(context.Context, *store.Instance) error  { return nil }
func (Ledger) Metrics(_ context.Context, i *store.Instance) (Metrics, error) {
	return Metrics{Source: "ledger", MaxMemoryBytes: int64(i.MemoryMB) << 20}, nil
}
