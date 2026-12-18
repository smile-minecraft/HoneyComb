//go:build linux

package swarm

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// defaultMemoryProbe reads MemAvailable from /proc/meminfo, which is the kernel
// estimate of the memory that a new workload can claim without swapping.
func defaultMemoryProbe() (uint64, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, fmt.Errorf("swarm: read /proc/meminfo: %w", err)
	}
	defer func() { _ = file.Close() }()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "MemAvailable:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "MemAvailable:"))
		if len(fields) == 0 {
			return 0, fmt.Errorf("swarm: /proc/meminfo MemAvailable is empty")
		}
		kilobytes, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("swarm: parse /proc/meminfo MemAvailable: %w", err)
		}
		return kilobytes * 1024, nil
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("swarm: scan /proc/meminfo: %w", err)
	}
	return 0, fmt.Errorf("swarm: /proc/meminfo has no MemAvailable field")
}
