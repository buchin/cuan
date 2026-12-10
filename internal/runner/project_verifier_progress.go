package runner

import (
	"os"
	"runtime"
	"strconv"
	"strings"
)

// A project verifier can be legitimately silent for minutes while it works:
// `go test` prints nothing until a package finishes compiling and running,
// and a large test binary under host contention easily exceeds the 5m
// output-idle watchdog (observed in production: internal/server checks
// killed mid-compile while every earlier package had passed). Output bytes
// are therefore only half of "progress". The other half is CPU consumed by
// the verifier's process tree: a compiling process burns CPU while silent,
// a hung one does not. The watchdog credits a tree that has consumed at
// least projectVerifierCPUProgressTicks (0.1s of CPU at USER_HZ=100) since
// the last credit, which a sleeping script never accumulates but even a
// heavily contended compiler passes within one poll interval.
const projectVerifierCPUProgressTicks = 10

type procStatEntry struct {
	pid      int
	ppid     int
	cpuTicks uint64
}

// parseProcStatLine parses one /proc/<pid>/stat line. The comm field is
// parenthesised and may contain spaces or parens, so fields are anchored on
// the last ')'. Post-comm layout: state ppid pgrp ... utime(14) stime(15).
func parseProcStatLine(line string) (procStatEntry, bool) {
	end := strings.LastIndex(line, ") ")
	if end < 0 {
		return procStatEntry{}, false
	}
	head := strings.Fields(line[:end])
	fields := strings.Fields(line[end+2:])
	if len(head) < 1 || len(fields) < 13 {
		return procStatEntry{}, false
	}
	pid, err := strconv.Atoi(head[0])
	if err != nil {
		return procStatEntry{}, false
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil {
		return procStatEntry{}, false
	}
	utime, err := strconv.ParseUint(fields[11], 10, 64)
	if err != nil {
		return procStatEntry{}, false
	}
	stime, err := strconv.ParseUint(fields[12], 10, 64)
	if err != nil {
		return procStatEntry{}, false
	}
	return procStatEntry{pid: pid, ppid: ppid, cpuTicks: utime + stime}, true
}

// sumProcessTreeCPU sums utime+stime over rootPID and every descendant found
// in entries. Descendants are followed through ppid links, so helpers in
// their own process groups (test binaries, compilers, code generators)
// count too. ok is false when the root itself is absent.
func sumProcessTreeCPU(entries []procStatEntry, rootPID int) (uint64, bool) {
	byID := make(map[int]procStatEntry, len(entries))
	children := make(map[int][]int)
	for _, e := range entries {
		byID[e.pid] = e
		children[e.ppid] = append(children[e.ppid], e.pid)
	}
	if _, ok := byID[rootPID]; !ok {
		return 0, false
	}
	var total uint64
	seen := map[int]bool{rootPID: true}
	queue := []int{rootPID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		total += byID[id].cpuTicks
		for _, child := range children[id] {
			if !seen[child] {
				seen[child] = true
				queue = append(queue, child)
			}
		}
	}
	return total, true
}

// processTreeCPU samples the live process tree rooted at rootPID. It is
// Linux-only (/proc); elsewhere it reports unavailable and the watchdog
// falls back to output activity alone, which is the previous behaviour.
func processTreeCPU(rootPID int) (uint64, bool) {
	if runtime.GOOS != "linux" || rootPID <= 0 {
		return 0, false
	}
	procEntries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, false
	}
	var entries []procStatEntry
	for _, item := range procEntries {
		if _, err := strconv.Atoi(item.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile("/proc/" + item.Name() + "/stat")
		if err != nil {
			continue
		}
		if entry, ok := parseProcStatLine(string(raw)); ok {
			entries = append(entries, entry)
		}
	}
	return sumProcessTreeCPU(entries, rootPID)
}
