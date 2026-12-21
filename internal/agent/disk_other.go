//go:build windows

package agent

// DiskReport summarises filesystem headroom on a node's persistence/state path.
type DiskReport struct {
	Path       string  `json:"path"`
	TotalBytes int64   `json:"total_bytes"`
	FreeBytes  int64   `json:"free_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

// StatDisk returns nil on platforms without Statfs.
func StatDisk(path string) *DiskReport { return nil }
