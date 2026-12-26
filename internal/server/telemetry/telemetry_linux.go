//go:build linux

package telemetry

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// GetSystemResources samples disk, memory, uptime, and load average on Linux.
func GetSystemResources(checkPath string) Snapshot {
	var t Snapshot
	t.ObservedAt = time.Now().UTC()
	t.CPUCount = runtime.NumCPU()
	t.OS = runtime.GOOS
	t.Arch = runtime.GOARCH

	diskTarget := checkPath
	if diskTarget == "" {
		diskTarget = "/"
	}
	var stat syscall.Statfs_t
	err := syscall.Statfs(diskTarget, &stat)
	if err != nil && diskTarget != "/" {
		diskTarget = "/"
		err = syscall.Statfs(diskTarget, &stat)
	}
	if err == nil {
		t.DiskPath = diskTarget
		t.DiskTotalBytes = stat.Blocks * uint64(stat.Bsize)
		t.DiskFreeBytes = stat.Bavail * uint64(stat.Bsize)
		if t.DiskTotalBytes > t.DiskFreeBytes {
			t.DiskUsedBytes = t.DiskTotalBytes - t.DiskFreeBytes
		}
		if t.DiskTotalBytes > 0 {
			t.DiskUsedPercent = float64(t.DiskUsedBytes) / float64(t.DiskTotalBytes) * 100.0
		}
		t.DiskWarning, t.DiskCritical = ClassifyDiskCapacity(t.DiskUsedPercent, t.DiskFreeBytes)
	}

	readMemInfo(&t)

	var si syscall.Sysinfo_t
	if err := syscall.Sysinfo(&si); err == nil {
		t.UptimeSeconds = uint64(si.Uptime)
		t.LoadAverages[0] = float64(si.Loads[0]) / 65536.0
		t.LoadAverages[1] = float64(si.Loads[1]) / 65536.0
		t.LoadAverages[2] = float64(si.Loads[2]) / 65536.0
		if t.MemoryTotalBytes == 0 {
			unit := uint64(si.Unit)
			if unit == 0 {
				unit = 1
			}
			t.MemoryTotalBytes = uint64(si.Totalram) * unit
			t.MemoryAvailBytes = uint64(si.Freeram) * unit
			if t.MemoryTotalBytes > t.MemoryAvailBytes {
				t.MemoryUsedBytes = t.MemoryTotalBytes - t.MemoryAvailBytes
			}
			if t.MemoryTotalBytes > 0 {
				t.MemoryUsedPercent = float64(t.MemoryUsedBytes) / float64(t.MemoryTotalBytes) * 100.0
			}
		}
	}
	return t
}

func readMemInfo(t *Snapshot) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	var memTotal, memAvailable, memFree, buffers, cached uint64
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		parts := strings.Fields(scanner.Text())
		if len(parts) < 2 {
			continue
		}
		key := strings.TrimSuffix(parts[0], ":")
		val, _ := strconv.ParseUint(parts[1], 10, 64)
		switch key {
		case "MemTotal":
			memTotal = val * 1024
		case "MemAvailable":
			memAvailable = val * 1024
		case "MemFree":
			memFree = val * 1024
		case "Buffers":
			buffers = val * 1024
		case "Cached":
			cached = val * 1024
		}
	}
	if memTotal > 0 {
		t.MemoryTotalBytes = memTotal
		if memAvailable > 0 {
			t.MemoryAvailBytes = memAvailable
		} else {
			t.MemoryAvailBytes = memFree + buffers + cached
		}
		if t.MemoryTotalBytes > t.MemoryAvailBytes {
			t.MemoryUsedBytes = t.MemoryTotalBytes - t.MemoryAvailBytes
		}
		t.MemoryUsedPercent = float64(t.MemoryUsedBytes) / float64(t.MemoryTotalBytes) * 100.0
	}
}
