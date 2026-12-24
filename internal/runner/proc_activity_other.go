//go:build !linux

package runner

func descendantCPUTicks(_ int) (uint64, int) {
	return 0, 0
}

func descendantActivity(_ int) (uint64, int, bool) {
	return 0, 0, false
}

func isActiveCommandComm(_ string) bool {
	return false
}
