package telemetry

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestTelemetry_Summary(t *testing.T) {
	observedTime := time.Date(2026, 11, 9, 9, 3, 32, 0, time.UTC)
	telem := Snapshot{
		ObservedAt:        observedTime,
		DiskTotalBytes:    40 * 1024 * 1024 * 1024,
		DiskFreeBytes:     12 * 1024 * 1024 * 1024,
		DiskUsedBytes:     28 * 1024 * 1024 * 1024,
		DiskUsedPercent:   70.0,
		DiskPath:          "/opt/cuan",
		MemoryTotalBytes:  8 * 1024 * 1024 * 1024,
		MemoryAvailBytes:  3 * 1024 * 1024 * 1024,
		MemoryUsedBytes:   5 * 1024 * 1024 * 1024,
		MemoryUsedPercent: 62.5,
		DatabaseStatus:    "connected",
		DatabaseLatencyMs: 2,
		UptimeSeconds:     90000,
		LoadAverages:      [3]float64{0.15, 0.25, 0.30},
	}

	summary := telem.Summary()
	if !strings.Contains(summary, "Server Infrastructure & Host Telemetry:") ||
		!strings.Contains(summary, "- Observed At: 2026-11-09T09:03:32Z") ||
		!strings.Contains(summary, "- Host Disk: 12.0 GiB free of 40.0 GiB (70.0% used, path: /opt/cuan) [HEALTHY]") {
		t.Fatalf("unexpected summary: %s", summary)
	}
	marshaled, err := json.Marshal(telem)
	if err != nil {
		t.Fatal(err)
	}
	var unmarshaled map[string]any
	if err := json.Unmarshal(marshaled, &unmarshaled); err != nil {
		t.Fatal(err)
	}
	if unmarshaled["observed_at"] != "2026-11-09T09:03:32Z" {
		t.Fatalf("unexpected observed_at: %v", unmarshaled["observed_at"])
	}
	telem.DiskUsedPercent = 85.5
	telem.DiskFreeBytes = 5 * 1024 * 1024 * 1024
	telem.DiskWarning = true
	if !strings.Contains(telem.Summary(), "[HIGH USAGE]") {
		t.Fatalf("expected high usage: %s", telem.Summary())
	}
	telem.DiskFreeBytes = 1 * 1024 * 1024 * 1024
	telem.DiskCritical = true
	if !strings.Contains(telem.Summary(), "[CRITICAL / LOW SPACE]") {
		t.Fatalf("expected critical: %s", telem.Summary())
	}
}

func TestClassifyDiskCapacity(t *testing.T) {
	for _, tt := range []struct {
		used     float64
		free     uint64
		warning  bool
		critical bool
	}{
		{70, 10 << 30, false, false},
		{90.7, 7 << 30, true, false},
		{55, (2 << 30) - 1, true, true},
	} {
		w, c := ClassifyDiskCapacity(tt.used, tt.free)
		if w != tt.warning || c != tt.critical {
			t.Fatalf("(%v,%d) got (%v,%v) want (%v,%v)", tt.used, tt.free, w, c, tt.warning, tt.critical)
		}
	}
}

func TestCollectDatabaseStatus(t *testing.T) {
	ctx := context.Background()
	if got := Collect(ctx, nil, "/"); got.DatabaseStatus != "disconnected" {
		t.Fatalf("nil db got %q", got.DatabaseStatus)
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if got := Collect(ctx, db, "/"); got.DatabaseStatus != "connected" {
		t.Fatalf("open db got %q", got.DatabaseStatus)
	}
	_ = db.Close()
	if got := Collect(ctx, db, "/"); !strings.HasPrefix(got.DatabaseStatus, "disconnected: ") {
		t.Fatalf("closed db got %q", got.DatabaseStatus)
	}
}

func TestFormatHelpers(t *testing.T) {
	if FormatBytes(500) != "500 B" || FormatBytes(1024*5) != "5.0 KiB" || FormatBytes(1024*1024*50) != "50.0 MiB" || FormatBytes(1024*1024*1024*12) != "12.0 GiB" {
		t.Fatal("FormatBytes mismatch")
	}
	if FormatUptime(45) != "0m" || FormatUptime(120) != "2m" || FormatUptime(7200) != "2h 0m" || FormatUptime(90000) != "1d 1h" {
		t.Fatal("FormatUptime mismatch")
	}
}
