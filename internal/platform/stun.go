package platform

import (
	"sync"
	"time"
)

// StunGuard notices when this machine stopped running for a while: a live
// migration's final copy (vMotion, Hyper-V Live Migration, XenMotion, Proxmox
// or AHV migration), a VM pause or snapshot stun, or a badly oversubscribed
// host. It ticks every Interval; a gap far longer than the interval is a stun.
// Callers use Settling() to hold back alarms and failover until the node has
// been stable for Grace again.
type StunGuard struct {
	Interval  time.Duration
	Threshold time.Duration // gap that counts as a stun (default 3s)
	Grace     time.Duration // how long to stay settling afterwards (default 60s)
	Now       func() time.Time

	mu       sync.Mutex
	last     time.Time
	lastStun time.Duration
	at       time.Time
	count    int
}

func (g *StunGuard) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Tick records one tick and reports a stun if the gap since the last tick
// was over the threshold.
func (g *StunGuard) Tick() (time.Duration, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t := g.now()
	th := g.Threshold
	if th == 0 {
		th = 3 * time.Second
	}
	if g.last.IsZero() {
		g.last = t
		return 0, false
	}
	gap := t.Sub(g.last) - g.Interval
	g.last = t
	if gap > th {
		g.lastStun, g.at = gap, t
		g.count++
		return gap, true
	}
	return 0, false
}

// Settling is true within Grace of the last stun.
func (g *StunGuard) Settling() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	gr := g.Grace
	if gr == 0 {
		gr = time.Minute
	}
	return !g.at.IsZero() && g.now().Sub(g.at) < gr
}

// Last returns the latest stun length, when it ended, and how many were seen.
func (g *StunGuard) Last() (time.Duration, time.Time, int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastStun, g.at, g.count
}

// Run ticks until stop is closed.
func (g *StunGuard) Run(stop <-chan struct{}, onStun func(time.Duration)) {
	if g.Interval == 0 {
		g.Interval = time.Second
	}
	t := time.NewTicker(g.Interval)
	defer t.Stop()
	g.Tick()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			if d, ok := g.Tick(); ok && onStun != nil {
				onStun(d)
			}
		}
	}
}
