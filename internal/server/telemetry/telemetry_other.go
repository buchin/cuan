//go:build !linux

package telemetry

import "time"

// GetSystemResources returns development defaults on non-Linux hosts.
func GetSystemResources(checkPath string) Snapshot {
	return Snapshot{
		ObservedAt:        time.Now().UTC(),
		DiskPath:          checkPath,
		DiskTotalBytes:    100 * 1024 * 1024 * 1024,
		DiskFreeBytes:     50 * 1024 * 1024 * 1024,
		DiskUsedBytes:     50 * 1024 * 1024 * 1024,
		DiskUsedPercent:   50.0,
		MemoryTotalBytes:  16 * 1024 * 1024 * 1024,
		MemoryAvailBytes:  8 * 1024 * 1024 * 1024,
		MemoryUsedBytes:   8 * 1024 * 1024 * 1024,
		MemoryUsedPercent: 50.0,
		UptimeSeconds:     3600,
	}
}
