package agent

import "testing"

func TestFromInfoDiskSafety(t *testing.T) {
	info := map[string]string{
		"used_memory":                "1024",
		"maxmemory":                  "4096",
		"connected_clients":          "3",
		"cmo_disk_fs_free_bytes":     "500000",
		"cmo_disk_fs_total_bytes":    "1000000",
		"cmo_disk_persist_bytes":     "250000",
		"cmo_disk_persist_max_bytes": "300000",
		"cmo_disk_guard_active":      "1",
		"cmo_disk_guard_reason":      "free disk headroom below cmo-disk-min-free",
		"cmo_disk_guard_trips":       "7",
		"cmo_disk_pruned_files":      "2",
	}
	o := FromInfo(info)
	if !o.DiskGuardActive || o.DiskGuardReason == "" {
		t.Fatalf("expected active disk guard, got %+v", o)
	}
	if o.DiskFreeBytes != 500000 || o.DiskTotalBytes != 1000000 || o.PersistBytes != 250000 || o.PersistMaxBytes != 300000 {
		t.Fatalf("unexpected disk bytes: %+v", o)
	}
	if o.DiskGuardTrips != 7 || o.DiskPrunedFiles != 2 {
		t.Fatalf("unexpected counters: %+v", o)
	}
}

func TestStatDisk(t *testing.T) {
	d := StatDisk(t.TempDir())
	if d == nil || d.TotalBytes <= 0 || d.UsedPct < 0 || d.UsedPct > 100 {
		t.Fatalf("unexpected StatDisk result: %+v", d)
	}
}
