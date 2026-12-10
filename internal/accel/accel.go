// Package accel finds the accelerator on this machine (an NVIDIA GPU, or the unified memory of Apple
// Silicon) so the install can suggest a model that fits. Detection is a suggestion, never a gate: a
// command that is missing, fails, times out or prints something unreadable means "not detected".
package accel

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Runner runs one command and returns what it printed. A test fakes it.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// Kind says what was found.
type Kind string

// The kinds of accelerator the install knows.
const (
	None   Kind = "none"
	NVIDIA Kind = "nvidia"
	Apple  Kind = "apple"
)

// AppleUsableShare is the part of an Apple Silicon machine's RAM a model may use: the memory is
// unified, shared with the system.
const AppleUsableShare = 0.7

// detectTimeout bounds each command, so a hung driver never hangs the install.
const detectTimeout = 5 * time.Second

// Device is one accelerator.
type Device struct {
	Name      string
	MemoryGiB float64 // usable by a model
	// FreeGiB is the memory free now; 0 when the reading does not say (Apple, or an older nvidia-smi).
	FreeGiB float64
}

// FitGiB is the memory as the model list compares it: rounded to the nearest whole GiB, because a card
// sold as 12 GB reports 11.99 GiB.
func (d Device) FitGiB() int { return int(math.Round(d.MemoryGiB)) }

// Result is what Detect found.
type Result struct {
	Kind    Kind
	Devices []Device // every accelerator found, largest memory first
}

// Best is the device with the most memory, and false when none was found.
func (r Result) Best() (Device, bool) {
	if len(r.Devices) == 0 {
		return Device{}, false
	}
	return r.Devices[0], true
}

// FitGiB is the memory the model suggestion uses: the best device's, or 0 for CPU only.
func (r Result) FitGiB() int {
	if d, ok := r.Best(); ok {
		return d.FitGiB()
	}
	return 0
}

// Override is a Result for a memory the person gave with --accelerator-memory; 0 is CPU only.
func Override(gib float64) Result {
	if gib <= 0 {
		return Result{Kind: None}
	}
	return Result{Kind: NVIDIA, Devices: []Device{{Name: "an accelerator", MemoryGiB: gib}}}
}

// Describe is the plain sentence for what was found, naming the device because it states what was found.
func (r Result) Describe() string {
	best, ok := r.Best()
	if !ok {
		return "No accelerator found: models would run on the CPU."
	}
	if r.Kind == Apple {
		return fmt.Sprintf("Found %s with %s of unified memory; about %d%% (%s) is usable for a model.",
			best.Name, gibText(best.MemoryGiB/AppleUsableShare), int(AppleUsableShare*100), gibText(best.MemoryGiB))
	}
	if len(r.Devices) == 1 {
		return fmt.Sprintf("Found %s with %s.", article(best.Name), memoryText(best))
	}
	parts := make([]string, 0, len(r.Devices))
	for _, d := range r.Devices {
		parts = append(parts, fmt.Sprintf("%s with %s", d.Name, memoryText(d)))
	}
	return fmt.Sprintf("Found %d accelerators: %s. The suggestion uses the one with the most memory (%s).",
		len(r.Devices), strings.Join(parts, "; "), gibText(best.MemoryGiB))
}

// Field is the accelerator as a field of the plan: "NVIDIA GeForce RTX 5070 Laptop GPU, 8 GB (7.0 GB free)", or
// "none: models run on the CPU".
func (r Result) Field() string {
	best, ok := r.Best()
	if !ok {
		return "none: models run on the CPU"
	}
	return best.Name + ", " + memoryText(best)
}

// Line is the one-line statement of the accelerator for a menu: "Accelerator: NVIDIA GeForce RTX 5070 Laptop GPU, 8 GB (7.0 GB free)",
// or "No accelerator: models run on the CPU". With several it names the one the suggestion uses.
func (r Result) Line() string {
	if _, ok := r.Best(); !ok {
		return "No accelerator: models run on the CPU"
	}
	return "Accelerator: " + r.Field()
}

// article puts "a" or "an" before a device name, by how it is said: NVIDIA starts with a vowel sound.
func article(name string) string {
	if strings.HasPrefix(name, "an accelerator") {
		return name
	}
	if strings.HasPrefix(name, "NVIDIA") || strings.ContainsRune("AEIOUaeiou", rune(name[0])) {
		return "an " + name
	}
	return "a " + name
}

// memoryText is the total memory, with what is free now when the reading says: "8 GB (7.4 GB free)".
func memoryText(d Device) string {
	if d.FreeGiB <= 0 {
		return gibText(d.MemoryGiB)
	}
	return fmt.Sprintf("%s (%.1f GB free)", gibText(d.MemoryGiB), d.FreeGiB)
}

func gibText(gib float64) string { return fmt.Sprintf("%d GB", int(math.Round(gib))) }

// Detect looks for an accelerator on a machine of the given GOOS. It never fails: nothing found is CPU only.
func Detect(ctx context.Context, run Runner, goos string) Result {
	if run == nil {
		return Result{Kind: None}
	}
	if goos == "darwin" {
		if r, ok := detectApple(ctx, run); ok {
			return r
		}
		return Result{Kind: None}
	}
	for _, bin := range nvidiaCommands(goos) {
		if r, ok := detectNVIDIA(ctx, run, bin); ok {
			return r
		}
	}
	return Result{Kind: None}
}

// nvidiaCommands are the places nvidia-smi lives: on the PATH, and on WSL under /usr/lib/wsl/lib, where
// it is often not on the PATH; on Windows it is nvidia-smi.exe.
func nvidiaCommands(goos string) []string {
	if goos == "windows" {
		return []string{"nvidia-smi.exe", "nvidia-smi"}
	}
	return []string{"nvidia-smi", "/usr/lib/wsl/lib/nvidia-smi"}
}

func detectNVIDIA(ctx context.Context, run Runner, bin string) (Result, bool) {
	cctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	out, err := run.Run(cctx, bin, "--query-gpu=name,memory.total,memory.free", "--format=csv,noheader,nounits")
	if err != nil {
		return Result{}, false
	}
	devices := ParseNVIDIA(out)
	if len(devices) == 0 {
		return Result{}, false
	}
	return Result{Kind: NVIDIA, Devices: devices}, true
}

// ParseNVIDIA reads the csv nvidia-smi prints, "NAME, MiB total, MiB free" a line (the free column may be
// absent), and returns the devices with the most memory first. A line it cannot read is skipped; garbage
// gives no devices.
func ParseNVIDIA(out string) []Device {
	var devices []Device
	for _, line := range strings.Split(out, "\n") {
		if d, ok := parseNVIDIALine(line); ok {
			devices = append(devices, d)
		}
	}
	sortLargestFirst(devices)
	return devices
}

func parseNVIDIALine(line string) (Device, bool) {
	parts := strings.Split(strings.TrimSpace(line), ",")
	last := len(parts) - 1
	if last < 1 {
		return Device{}, false
	}
	// "name, total, free" when the last two columns both read as numbers, else "name, total"
	name, total, free := parts[:last], 0.0, 0.0
	if t, err := parseMiB(parts[last]); err == nil {
		total = t
	}
	if last >= 2 {
		t, errT := parseMiB(parts[last-1])
		f, errF := parseMiB(parts[last])
		if errT == nil && errF == nil {
			name, total, free = parts[:last-1], t, f
		}
	}
	n := strings.TrimSpace(strings.Join(name, ","))
	if total <= 0 || n == "" {
		return Device{}, false
	}
	d := Device{Name: n, MemoryGiB: total / 1024}
	if free > 0 && free <= total {
		d.FreeGiB = free / 1024
	}
	return d, true
}

func parseMiB(s string) (float64, error) { return strconv.ParseFloat(strings.TrimSpace(s), 64) }

func sortLargestFirst(devices []Device) {
	for i := 1; i < len(devices); i++ {
		for j := i; j > 0 && devices[j].MemoryGiB > devices[j-1].MemoryGiB; j-- {
			devices[j], devices[j-1] = devices[j-1], devices[j]
		}
	}
}

func detectApple(ctx context.Context, run Runner) (Result, bool) {
	cctx, cancel := context.WithTimeout(ctx, detectTimeout)
	defer cancel()
	brand, err := run.Run(cctx, "sysctl", "-n", "machdep.cpu.brand_string")
	brand = strings.TrimSpace(brand)
	if err != nil || !strings.HasPrefix(brand, "Apple") {
		return Result{}, false
	}
	mem, err := run.Run(cctx, "sysctl", "-n", "hw.memsize")
	if err != nil {
		return Result{}, false
	}
	bytes, err := strconv.ParseFloat(strings.TrimSpace(mem), 64)
	if err != nil || bytes <= 0 {
		return Result{}, false
	}
	gib := bytes / (1 << 30)
	return Result{Kind: Apple, Devices: []Device{{Name: brand, MemoryGiB: gib * AppleUsableShare}}}, true
}
