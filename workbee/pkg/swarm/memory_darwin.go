//go:build darwin

package swarm

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// vmStatPath is the host memory statistics tool shipped with macOS.
	vmStatPath = "/usr/bin/vm_stat"

	// vmStatExecTimeout bounds the vm_stat process so a stalled host cannot
	// block the broker's low watermark check.
	vmStatExecTimeout = 2 * time.Second

	// vmStatCacheTTL bounds how often the probe spawns vm_stat. The broker
	// evaluates the watermark on every dispatch, so a reading is reused for a
	// short window instead of paying a process spawn per observation.
	vmStatCacheTTL = time.Second

	// vmStatPageSizeMarker introduces the page size in the vm_stat header, for
	// example "(page size of 16384 bytes)".
	vmStatPageSizeMarker = "page size of "

	// vmStatPageSizeUnit terminates the page size in the vm_stat header.
	vmStatPageSizeUnit = " bytes"

	// vmStatMaxUint64 guards the page arithmetic against overflow.
	vmStatMaxUint64 = ^uint64(0)
)

// vmStatAvailableKeys are the vm_stat counters that describe memory a new
// workload can claim without swapping: idle pages, reclaimable inactive pages
// and speculative read-ahead pages.
var vmStatAvailableKeys = []string{"Pages free", "Pages inactive", "Pages speculative"}

// vmStatProbe caches the last successful vm_stat reading for its TTL.
type vmStatProbe struct {
	ttl  time.Duration
	now  func() time.Time
	read func() (uint64, error)

	mu        sync.Mutex
	checkedAt time.Time
	freeBytes uint64
	valid     bool
}

// probe returns the cached free memory while it is fresh and re-reads vm_stat
// otherwise. A failed read is never cached, so the next observation retries.
func (p *vmStatProbe) probe() (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	if p.valid && now.Sub(p.checkedAt) < p.ttl {
		return p.freeBytes, nil
	}
	freeBytes, err := p.read()
	if err != nil {
		return 0, err
	}
	p.checkedAt = now
	p.freeBytes = freeBytes
	p.valid = true
	return freeBytes, nil
}

var defaultVMStatProbe = &vmStatProbe{ttl: vmStatCacheTTL, now: time.Now, read: readVMStatFreeBytes}

// defaultMemoryProbe reads the memory that macOS can hand to a new workload
// without swapping. It parses vm_stat because host_statistics64 and the
// sysctl free-page counters are not reachable from the standard library
// without cgo.
func defaultMemoryProbe() (uint64, error) { return defaultVMStatProbe.probe() }

// readVMStatFreeBytes runs vm_stat and converts its output into available
// bytes.
func readVMStatFreeBytes() (uint64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), vmStatExecTimeout)
	defer cancel()

	output, err := exec.CommandContext(ctx, vmStatPath).Output()
	if err != nil {
		return 0, fmt.Errorf("swarm: run %s: %w", vmStatPath, err)
	}
	return parseVMStatAvailableBytes(string(output))
}

// parseVMStatAvailableBytes converts the text output of vm_stat into the bytes
// a new workload can claim: the free, inactive and speculative page counters
// scaled by the page size the header reports.
func parseVMStatAvailableBytes(output string) (uint64, error) {
	var (
		pageSize     uint64
		havePageSize bool
		counts       = make(map[string]uint64, len(vmStatAvailableKeys))
	)

	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !havePageSize {
			if marker := strings.Index(line, vmStatPageSizeMarker); marker >= 0 {
				size, err := parseVMStatPageSize(line[marker+len(vmStatPageSizeMarker):])
				if err != nil {
					return 0, err
				}
				pageSize, havePageSize = size, true
				continue
			}
		}
		key, rawValue, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if !slices.Contains(vmStatAvailableKeys, key) {
			continue
		}
		pages, err := parseVMStatCount(rawValue)
		if err != nil {
			return 0, fmt.Errorf("swarm: parse vm_stat %s: %w", key, err)
		}
		counts[key] = pages
	}

	if !havePageSize {
		return 0, errors.New("swarm: vm_stat output has no page size header")
	}

	var availablePages uint64
	for _, key := range vmStatAvailableKeys {
		pages, ok := counts[key]
		if !ok {
			return 0, fmt.Errorf("swarm: vm_stat output has no %q line", key)
		}
		if availablePages > vmStatMaxUint64-pages {
			return 0, fmt.Errorf("swarm: vm_stat available pages overflow at %q", key)
		}
		availablePages += pages
	}
	if availablePages > vmStatMaxUint64/pageSize {
		return 0, fmt.Errorf("swarm: vm_stat available memory overflow: %d pages of %d bytes", availablePages, pageSize)
	}
	return availablePages * pageSize, nil
}

// parseVMStatPageSize reads the page size that follows the header marker, for
// example "16384 bytes)".
func parseVMStatPageSize(raw string) (uint64, error) {
	value, _, found := strings.Cut(raw, vmStatPageSizeUnit)
	if !found {
		return 0, fmt.Errorf("swarm: parse vm_stat page size %q: missing %q", strings.TrimSpace(raw), strings.TrimSpace(vmStatPageSizeUnit))
	}
	size, err := strconv.ParseUint(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("swarm: parse vm_stat page size: %w", err)
	}
	if size == 0 {
		return 0, errors.New("swarm: vm_stat page size is zero")
	}
	return size, nil
}

// parseVMStatCount reads one vm_stat page counter, which the tool terminates
// with a period, for example "63140.".
func parseVMStatCount(raw string) (uint64, error) {
	value := strings.TrimSuffix(strings.TrimSpace(raw), ".")
	if value == "" {
		return 0, errors.New("empty page count")
	}
	pages, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse page count %q: %w", value, err)
	}
	return pages, nil
}
