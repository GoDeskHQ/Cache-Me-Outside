//go:build !windows

package agent

import "syscall"

// DiskReport summarises filesystem headroom on a node's persistence/state path.
type DiskReport struct {
	Path       string  `json:"path"`
	TotalBytes int64   `json:"total_bytes"`
	FreeBytes  int64   `json:"free_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

// StatDisk reads filesystem capacity and available headroom for path.
func StatDisk(path string) *DiskReport {
	if path == "" {
		path = "/"
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return nil
	}
	total := int64(st.Blocks) * int64(st.Bsize)
	free := int64(st.Bavail) * int64(st.Bsize)
	var pct float64
	if total > 0 {
		used := total - free
		if used < 0 {
			used = 0
		}
		pct = float64(used) * 100 / float64(total)
	}
	return &DiskReport{Path: path, TotalBytes: total, FreeBytes: free, UsedPct: pct}
}
