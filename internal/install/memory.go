package install

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// The memory the install needs, named in one place. BaseMemoryMiB is the cluster without a model server
// (the kind node, the operator, placement service, dashboard, NATS, CloudNativePG and the starter crew):
// the number for a host Ollama or vLLM. CPUModelMemoryMiB is what the in-cluster CPU Ollama adds for installer files that do not
// declare it (a release states it in operator-values.yaml, and the install reads it there). Measured by the shell installer (kubemoot quickstart/target.sh
// QS_BASE_MEMORY_MIB and QS_CPU_MODEL_MIB); change them together.
const (
	BaseMemoryMiB     = 3072
	CPUModelMemoryMiB = 6144
)

// memoryNeedMiB is the memory the install needs for a model choice: Kubemoot's own base, and for the CPU server the
// memory its release declares for it (operator-values.yaml, the number the quickstart's node requirement is built from).
func (in *Installer) memoryNeedMiB(cpuModel bool) int64 {
	if cpuModel {
		return BaseMemoryMiB + in.cpu.MemoryMiB
	}
	return BaseMemoryMiB
}

// MemoryNeedMiB is the memory the install needs for a model choice.
func MemoryNeedMiB(cpuModel bool) int64 {
	if cpuModel {
		return BaseMemoryMiB + CPUModelMemoryMiB
	}
	return BaseMemoryMiB
}

// MemoryReading is how much memory is free and where the number came from.
type MemoryReading struct {
	// FreeMiB is the memory the install can use: for a new kind cluster the smaller of the machine's free
	// memory and what Docker may use, for an existing context the nodes' allocatable memory.
	FreeMiB int64
	Source  string // "linux", "wsl", "macos", "docker" or memorySourceCluster
	// HostMiB and DockerMiB are the two figures a new kind cluster is held to (DockerMiB is 0 when docker
	// does not say); Nodes is the number of nodes behind an existing context's figure.
	HostMiB, DockerMiB int64
	Nodes              int
}

// DockerLimits is true when Docker may use less memory than the machine has free: Docker limits a kind node.
func (m MemoryReading) DockerLimits() bool { return m.DockerMiB > 0 && m.DockerMiB < m.HostMiB }

// ErrMemoryUnknown means the free memory cannot be read on this system.
var ErrMemoryUnknown = errors.New("cannot read the free memory on this system")

// ParseMeminfo reads MemAvailable (kB) from the text of /proc/meminfo.
func ParseMeminfo(text string) (int64, error) {
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		rest, ok := strings.CutPrefix(sc.Text(), "MemAvailable:")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			break
		}
		kb, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			return 0, fmt.Errorf("MemAvailable %q: %w", fields[0], err)
		}
		return kb / 1024, nil
	}
	return 0, fmt.Errorf("%w: no MemAvailable line", ErrMemoryUnknown)
}

// ParseVMStat reads the output of macOS vm_stat: pages free, inactive and speculative are memory the
// system hands out without swapping.
func ParseVMStat(text string) (int64, error) {
	pageSize := int64(0)
	var pages int64
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "page size of") {
			pageSize = firstNumber(line)
			continue
		}
		for _, label := range []string{"Pages free:", "Pages inactive:", "Pages speculative:"} {
			if strings.HasPrefix(line, label) {
				pages += firstNumber(strings.TrimPrefix(line, label))
			}
		}
	}
	if pageSize == 0 || pages == 0 {
		return 0, fmt.Errorf("%w: unexpected vm_stat output", ErrMemoryUnknown)
	}
	return pages * pageSize / (1024 * 1024), nil
}

// firstNumber is the first run of digits in s, or 0.
func firstNumber(s string) int64 {
	var digits strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case digits.Len() > 0:
			n, _ := strconv.ParseInt(digits.String(), 10, 64)
			return n
		}
	}
	n, _ := strconv.ParseInt(digits.String(), 10, 64)
	return n
}

// HostMemory reads the machine's free memory. On Linux and WSL it is MemAvailable (inside WSL that is
// the WSL virtual machine's, which is what kind can use); on macOS it is vm_stat.
func (d *Deps) HostMemory(ctx context.Context) (MemoryReading, error) {
	switch d.GOOS {
	case goosLinux:
		data, err := d.ReadFile("/proc/meminfo")
		if err != nil {
			return MemoryReading{}, fmt.Errorf(memoryUnknownFormat, ErrMemoryUnknown, err)
		}
		mib, err := ParseMeminfo(string(data))
		return MemoryReading{FreeMiB: mib, Source: d.linuxSource()}, err
	case goosDarwin:
		out, err := d.Run.Run(ctx, "", "vm_stat")
		if err != nil {
			return MemoryReading{}, fmt.Errorf(memoryUnknownFormat, ErrMemoryUnknown, err)
		}
		mib, err := ParseVMStat(out)
		return MemoryReading{FreeMiB: mib, Source: "macos"}, err
	case goosWindows:
		return d.windowsMemory()
	}
	return MemoryReading{}, fmt.Errorf("%w: kubectl kmoot install runs on Linux, macOS and Windows", ErrMemoryUnknown)
}

// windowsMemory is the free physical memory of a native Windows machine; Deps.NativeMemory stands in for the
// system call in tests.
func (d *Deps) windowsMemory() (MemoryReading, error) {
	read := nativeMemory
	if d.NativeMemory != nil {
		read = d.NativeMemory
	}
	free, _, err := read()
	if err != nil {
		return MemoryReading{}, fmt.Errorf(memoryUnknownFormat, ErrMemoryUnknown, err)
	}
	return MemoryReading{FreeMiB: free, Source: "windows"}, nil
}

// linuxSource is "wsl" inside Windows Subsystem for Linux, else "linux".
func (d *Deps) linuxSource() string {
	data, err := d.ReadFile("/proc/sys/kernel/osrelease")
	if err == nil && strings.Contains(strings.ToLower(string(data)), "microsoft") {
		return "wsl"
	}
	return "linux"
}

// DockerMemory is the memory the container engine may use (docker info MemTotal), the ceiling for
// a kind node on Docker Desktop, where containers run in a virtual machine of their own. ok is false
// when docker does not say.
func (d *Deps) DockerMemory(ctx context.Context) (mib int64, ok bool) {
	out, err := d.Run.Run(ctx, "", toolDocker, "info", "--format", "{{.MemTotal}}")
	if err != nil {
		return 0, false
	}
	bytes, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil || bytes <= 0 {
		return 0, false
	}
	return bytes / (1024 * 1024), true
}

// MemoryShortfall is the error text for a machine or cluster with too little memory.
type MemoryShortfall struct {
	Reading MemoryReading
	Needed  int64 // MiB
}

func (m *MemoryShortfall) Error() string {
	return fmt.Sprintf("not enough free memory: %s free, %s needed (%s)", gib(m.Reading.FreeMiB), gib(m.Needed), m.Reading.Source)
}

// Advice says what to do about the shortfall, by where the memory is short.
func (m *MemoryShortfall) Advice() string {
	switch m.Reading.Source {
	case "wsl":
		return "Raise the memory WSL may use: set memory=" + fmt.Sprintf("%dGB", gibCeil(m.Needed+2048)) +
			" under [wsl2] in %UserProfile%\\.wslconfig, run `wsl --shutdown`, and start again. Or close other programs, or install into a bigger cluster with --context."
	case "macos", memorySourceDocker:
		return "Raise the memory Docker may use (Docker Desktop: Settings, Resources, Memory), or close other programs, or install into a bigger cluster with --context."
	case memorySourceCluster:
		return "Add nodes or memory to the cluster, or choose another context (--context), or let kmoot make a small kind cluster (--new-kind)."
	}
	return "Close other programs to free memory, or install into a bigger cluster with --context."
}

// shortfall is the refusal for a reading below the minimum: it says how much is free, how much is
// needed and what to do, and carries the numbers as its cause.
func shortfall(r MemoryReading, need int64) error {
	m := &MemoryShortfall{Reading: r, Needed: need}
	where := "on this machine"
	switch r.Source {
	case memorySourceCluster:
		where = "in the cluster (allocatable memory)"
	case memorySourceDocker:
		where = "for Docker"
	}
	return clierr.New(fmt.Sprintf("Not enough memory %s: %s free, %s needed. Nothing was changed.", where, gib(r.FreeMiB), gib(need)), m.Advice(), m)
}

func gib(mib int64) string { return fmt.Sprintf("%.1f GiB", float64(mib)/1024) }

func gibCeil(mib int64) int64 { return (mib + 1023) / 1024 }

// CheckHostMemory is the free-memory check for a new kind cluster. It runs before anything changes.
func (d *Deps) CheckHostMemory(ctx context.Context, need int64) (MemoryReading, error) {
	reading, err := d.HostMemory(ctx)
	if err != nil {
		return reading, err
	}
	reading.HostMiB = reading.FreeMiB
	if reading.FreeMiB < need {
		return reading, shortfall(reading, need)
	}
	if engine, ok := d.DockerMemory(ctx); ok {
		if engine < need {
			return reading, shortfall(MemoryReading{FreeMiB: engine, Source: memorySourceDocker}, need)
		}
		reading.DockerMiB = engine
		reading.FreeMiB = min(reading.HostMiB, engine)
	}
	return reading, nil
}

// CheckClusterMemory is the check for an existing context: the cluster's allocatable memory, summed
// over its nodes.
func CheckClusterMemory(ctx context.Context, c Cluster, need int64) (MemoryReading, error) {
	nodes, err := c.Nodes(ctx)
	if err != nil {
		return MemoryReading{}, err
	}
	var total int64
	for _, n := range nodes {
		total += n.AllocatableMemoryMiB
	}
	reading := MemoryReading{FreeMiB: total, Source: memorySourceCluster, Nodes: len(nodes)}
	if total < need {
		return reading, shortfall(reading, need)
	}
	return reading, nil
}

// memoryUnknownFormat wraps the reason a memory reading could not be taken.
const memoryUnknownFormat = "%w: %v"
