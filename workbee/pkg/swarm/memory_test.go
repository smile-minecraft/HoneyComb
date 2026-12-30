//go:build darwin

package swarm

import (
	"errors"
	"testing"
	"time"
)

// vmStatAppleSilicon is a real vm_stat transcript from a 16 KiB page host.
const vmStatAppleSilicon = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                                    63140.
Pages active:                                 417081.
Pages inactive:                               438219.
Pages speculative:                              4100.
Pages throttled:                                   0.
Pages wired down:                             310919.
Pages purgeable:                                2194.
"Translation faults":                     2401183729.
Pages copy-on-write:                      1545541794.
Pages zero filled:                        7504939728.
File-backed pages:                            273283.
`

// vmStatIntel is a vm_stat transcript from a 4 KiB page host.
const vmStatIntel = `Mach Virtual Memory Statistics: (page size of 4096 bytes)
Pages free:                               1000000.
Pages active:                             9000000.
Pages inactive:                            500000.
Pages speculative:                          20000.
Pages wired down:                         1500000.
`

func TestDefaultMemoryProbeReportsFreeMemory(t *testing.T) {
	freeBytes, err := DefaultMemoryProbe()()
	if err != nil {
		t.Fatalf("DefaultMemoryProbe()() error = %v, want nil", err)
	}
	if freeBytes == 0 {
		t.Fatal("DefaultMemoryProbe()() = 0, want a positive free byte count")
	}
}

func TestParseVMStatAvailableBytes(t *testing.T) {
	tests := []struct {
		name    string
		output  string
		want    uint64
		wantErr bool
	}{
		{
			name:   "apple silicon 16384 byte pages",
			output: vmStatAppleSilicon,
			// 63140 free + 438219 inactive + 4100 speculative pages.
			want: (63140 + 438219 + 4100) * 16384,
		},
		{
			name:   "intel 4096 byte pages",
			output: vmStatIntel,
			// 1000000 free + 500000 inactive + 20000 speculative pages.
			want: (1000000 + 500000 + 20000) * 4096,
		},
		{
			name: "counters without trailing period",
			output: "Mach Virtual Memory Statistics: (page size of 4096 bytes)\n" +
				"Pages free: 100\n" +
				"Pages inactive: 20\n" +
				"Pages speculative: 3\n",
			want: (100 + 20 + 3) * 4096,
		},
		{
			name: "counters interleaved with unknown lines",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"\n" +
				"Pages speculative: 10.\n" +
				"Pages wired down: 999999.\n" +
				"Pages free: 1.\n" +
				"Pages inactive: 2.\n",
			want: (10 + 1 + 2) * 16384,
		},
		{
			name: "all counters zero",
			output: "Mach Virtual Memory Statistics: (page size of 4096 bytes)\n" +
				"Pages free: 0.\n" +
				"Pages inactive: 0.\n" +
				"Pages speculative: 0.\n",
			want: 0,
		},
		{
			name:    "empty output",
			output:  "",
			wantErr: true,
		},
		{
			name: "missing page size header",
			output: "Pages free: 10.\n" +
				"Pages inactive: 20.\n" +
				"Pages speculative: 30.\n",
			wantErr: true,
		},
		{
			name:    "non-numeric page size",
			output:  "Mach Virtual Memory Statistics: (page size of many bytes)\n",
			wantErr: true,
		},
		{
			name:    "page size without unit",
			output:  "Mach Virtual Memory Statistics: (page size of 16384)\n",
			wantErr: true,
		},
		{
			name:    "zero page size",
			output:  "Mach Virtual Memory Statistics: (page size of 0 bytes)\n",
			wantErr: true,
		},
		{
			name: "missing speculative counter",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"Pages free: 10.\n" +
				"Pages inactive: 20.\n",
			wantErr: true,
		},
		{
			name: "missing free counter",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"Pages inactive: 20.\n" +
				"Pages speculative: 30.\n",
			wantErr: true,
		},
		{
			name: "non-numeric counter",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"Pages free: plenty.\n" +
				"Pages inactive: 20.\n" +
				"Pages speculative: 30.\n",
			wantErr: true,
		},
		{
			name: "empty counter",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"Pages free: .\n" +
				"Pages inactive: 20.\n" +
				"Pages speculative: 30.\n",
			wantErr: true,
		},
		{
			name: "counter sum overflows",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"Pages free: 18446744073709551615.\n" +
				"Pages inactive: 1.\n" +
				"Pages speculative: 1.\n",
			wantErr: true,
		},
		{
			name: "byte total overflows",
			output: "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
				"Pages free: 18446744073709551615.\n" +
				"Pages inactive: 0.\n" +
				"Pages speculative: 0.\n",
			wantErr: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseVMStatAvailableBytes(test.output)
			if test.wantErr {
				if err == nil {
					t.Fatalf("parseVMStatAvailableBytes() = %d, want an error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseVMStatAvailableBytes() error = %v, want nil", err)
			}
			if got != test.want {
				t.Fatalf("parseVMStatAvailableBytes() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestVMStatProbeCachesReadingWithinTTL(t *testing.T) {
	now := time.Unix(1700000000, 0)
	reads := 0
	probe := &vmStatProbe{
		ttl: vmStatCacheTTL,
		now: func() time.Time { return now },
		read: func() (uint64, error) {
			reads++
			return uint64(reads) * 1024, nil
		},
	}

	first, err := probe.probe()
	if err != nil {
		t.Fatalf("probe() error = %v, want nil", err)
	}
	if reads != 1 {
		t.Fatalf("reads = %d, want 1 after the first observation", reads)
	}

	now = now.Add(vmStatCacheTTL / 2)
	cached, err := probe.probe()
	if err != nil {
		t.Fatalf("cached probe() error = %v, want nil", err)
	}
	if reads != 1 {
		t.Fatalf("reads = %d, want 1 while the reading is still fresh", reads)
	}
	if cached != first {
		t.Fatalf("cached probe() = %d, want the cached %d", cached, first)
	}

	now = now.Add(vmStatCacheTTL)
	refreshed, err := probe.probe()
	if err != nil {
		t.Fatalf("refreshed probe() error = %v, want nil", err)
	}
	if reads != 2 {
		t.Fatalf("reads = %d, want 2 once the reading expired", reads)
	}
	if refreshed == first {
		t.Fatalf("refreshed probe() = %d, want a fresh reading", refreshed)
	}
}

func TestVMStatProbeDoesNotCacheFailures(t *testing.T) {
	now := time.Unix(1700000000, 0)
	reads := 0
	probe := &vmStatProbe{
		ttl: vmStatCacheTTL,
		now: func() time.Time { return now },
		read: func() (uint64, error) {
			reads++
			if reads == 1 {
				return 0, errors.New("vm_stat exploded")
			}
			return 4096, nil
		},
	}

	if _, err := probe.probe(); err == nil {
		t.Fatal("probe() error = nil, want the read failure")
	}
	got, err := probe.probe()
	if err != nil {
		t.Fatalf("probe() error = %v, want nil on retry", err)
	}
	if reads != 2 {
		t.Fatalf("reads = %d, want 2 because failures are not cached", reads)
	}
	if got != 4096 {
		t.Fatalf("probe() = %d, want 4096", got)
	}
}
