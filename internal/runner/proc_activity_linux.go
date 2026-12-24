//go:build linux

package runner

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// isActiveCommandComm reports whether a descendant process command name
// represents a foreground/remote I/O command (SSH, DNS/TLS, DB dump, download,
// package manager, archive, git) rather than a persistent idle MCP/IDE helper.
func isActiveCommandComm(comm string) bool {
	switch strings.ToLower(strings.TrimSpace(comm)) {
	case "ssh", "scp", "sftp", "rsync", "curl", "wget", "certbot", "acme.sh",
		"mysqldump", "mariadb-dump", "pg_dump", "gzip", "bzip2", "xz", "tar",
		"git", "apt", "apt-get", "dpkg", "pip", "pip3", "npm", "npx", "pnpm",
		"yarn", "bun", "docker", "composer", "php":
		return true
	}
	return false
}

// descendantCPUTicks returns the total user+system CPU clock ticks across all
// living descendant processes of rootPID, along with the count of descendants.
func descendantCPUTicks(rootPID int) (uint64, int) {
	cpu, count, _ := descendantActivity(rootPID)
	return cpu, count
}

// descendantActivity inspects living descendants of rootPID and returns total
// CPU ticks, descendant count, and whether any descendant is actively running,
// in uninterruptible I/O wait (state D), or executing a known I/O/network
// command (even at 0 CPU, such as SSH or certbot DNS-01 propagation).
func descendantActivity(rootPID int) (uint64, int, bool) {
	if rootPID <= 0 {
		return 0, 0, false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, 0, false
	}

	type procStat struct {
		ppid   int
		cpu    uint64
		state  string
		comm   string
		active bool
	}
	stats := make(map[int]procStat, len(entries))
	children := make(map[int][]int)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		line := string(raw)
		lparen := strings.IndexByte(line, '(')
		rparen := strings.LastIndexByte(line, ')')
		if lparen < 0 || rparen <= lparen || rparen+2 >= len(line) {
			continue
		}
		comm := line[lparen+1 : rparen]
		fields := strings.Fields(line[rparen+2:])
		// fields[0]=state, fields[1]=ppid, fields[11]=utime, fields[12]=stime
		if len(fields) < 13 {
			continue
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			continue
		}
		utime, _ := strconv.ParseUint(fields[11], 10, 64)
		stime, _ := strconv.ParseUint(fields[12], 10, 64)
		state := fields[0]
		active := state == "D" || state == "R" || isActiveCommandComm(comm)
		stats[pid] = procStat{ppid: ppid, cpu: utime + stime, state: state, comm: comm, active: active}
		children[ppid] = append(children[ppid], pid)
	}

	queue := append([]int(nil), children[rootPID]...)
	visited := make(map[int]bool)
	var totalCPU uint64
	count := 0
	activeIO := false
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if visited[pid] {
			continue
		}
		visited[pid] = true
		if st, ok := stats[pid]; ok {
			totalCPU += st.cpu
			count++
			if st.active {
				activeIO = true
			}
		}
		queue = append(queue, children[pid]...)
	}
	return totalCPU, count, activeIO
}
