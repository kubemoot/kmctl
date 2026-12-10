package install

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

const vmstatText = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               100000.
Pages active:                             200000.
Pages inactive:                           150000.
Pages speculative:                         10000.
`

func TestParsers(t *testing.T) {
	if mib, err := ParseMeminfo(meminfo16G); err != nil || mib != 16384 {
		t.Errorf("meminfo = %d, %v", mib, err)
	}
	for _, bad := range []string{"", "MemTotal: 5 kB\n", "MemAvailable:\n", "MemAvailable: lots kB\n"} {
		if _, err := ParseMeminfo(bad); err == nil {
			t.Errorf("ParseMeminfo(%q) accepted bad input", bad)
		}
	}
	// (100000+150000+10000) pages of 16 KiB
	if mib, err := ParseVMStat(vmstatText); err != nil || mib != 260000*16384/(1024*1024) {
		t.Errorf("vm_stat = %d, %v", mib, err)
	}
	if _, err := ParseVMStat("nothing useful"); !errors.Is(err, ErrMemoryUnknown) {
		t.Errorf("garbage vm_stat error = %v", err)
	}
}

func TestHostMemoryByPlatform(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		o       depsOpts
		source  string
		minMiB  int64
		wantErr bool
	}{
		{"linux", depsOpts{meminfo: meminfo16G}, "linux", 16384, false},
		{"wsl", depsOpts{meminfo: "WSL\n" + meminfo16G}, "wsl", 16384, false},
		{"macos", depsOpts{goos: "darwin", vmstat: vmstatText}, "macos", 4000, false},
		{"an unsupported platform", depsOpts{goos: "plan9"}, "", 0, true},
	} {
		d := newTestDeps(t, tc.o)
		got, err := d.HostMemory(ctx)
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: err = %v", tc.name, err)
		}
		if got.Source != tc.source || got.FreeMiB < tc.minMiB {
			t.Errorf("%s: got %+v", tc.name, got)
		}
	}
}

// The free-memory check is the first thing that runs, and it stops with how much is free, how much is
// needed and what to do, per platform.
func TestCheckHostMemory(t *testing.T) {
	dockerSays := func(bytes string) func(call) (string, error) {
		return func(c call) (string, error) {
			if c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "info" {
				return bytes, nil
			}
			return "", errors.New("no")
		}
	}
	for _, tc := range []struct {
		name     string
		o        depsOpts
		wantStop string // text in the hint, "" for enough memory
	}{
		{"linux enough", depsOpts{meminfo: meminfo16G}, ""},
		{"linux short", depsOpts{meminfo: meminfo2G}, "Close other programs"},
		{"wsl short", depsOpts{meminfo: "WSL\n" + meminfo2G}, ".wslconfig"},
		{"macos short", depsOpts{goos: "darwin", vmstat: "page size of 4096 bytes\nPages free: 100000.\n"}, "Docker Desktop"},
		{"macos enough", depsOpts{goos: "darwin", vmstat: "page size of 16384 bytes\nPages free: 900000.\n"}, ""},
		{"docker engine smaller than the host", depsOpts{meminfo: meminfo16G, respond: dockerSays("2147483648")}, "Docker Desktop"},
		{"docker engine big enough", depsOpts{meminfo: meminfo16G, respond: dockerSays("17179869184")}, ""},
	} {
		checkMemoryCase(t, tc.name, tc.o, tc.wantStop)
	}
}

func checkMemoryCase(t *testing.T, name string, o depsOpts, wantStop string) {
	t.Helper()
	_, err := newTestDeps(t, o).CheckHostMemory(context.Background(), BaseMemoryMiB)
	if wantStop == "" {
		expect(t, err == nil, "%s: unexpected %v", name, err)
		return
	}
	ce, ok := clierr.As(err)
	expect(t, ok, "%s: err = %#v", name, err)
	if !ok {
		return
	}
	expectContains(t, ce.Hint, wantStop)
	expectContains(t, ce.Message, "free", "needed", "Nothing was changed")
	var short *MemoryShortfall
	expect(t, errors.As(err, &short) && short.Needed == BaseMemoryMiB, "%s: no shortfall cause in %v", name, err)
}

func TestCheckClusterMemory(t *testing.T) {
	ctx := context.Background()
	if _, err := CheckClusterMemory(ctx, newTestCluster(t, clusterOpts{memGiB: 16}), BaseMemoryMiB); err != nil {
		t.Errorf("16 GiB cluster refused: %v", err)
	}
	_, err := CheckClusterMemory(ctx, newTestCluster(t, clusterOpts{memGiB: 2}), BaseMemoryMiB)
	ce, ok := clierr.As(err)
	if !ok || !contains(ce.Message, "in the cluster") || !contains(ce.Message, "2.0 GiB free") || !contains(ce.Hint, "--context") {
		t.Errorf("4 GiB cluster: %#v", err)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
