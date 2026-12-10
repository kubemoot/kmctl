package accel

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

// fake answers by command name; a name missing from the table is "not found".
type fake struct {
	answers map[string]string
	errs    map[string]error
	ran     []string
}

func (f *fake) Run(_ context.Context, name string, args ...string) (string, error) {
	f.ran = append(f.ran, name+" "+strings.Join(args, " "))
	if err := f.errs[name]; err != nil {
		return "", err
	}
	out, ok := f.answers[name]
	if !ok {
		return "", errors.New("not found")
	}
	return out, nil
}

func TestDetectNVIDIAOne(t *testing.T) {
	f := &fake{answers: map[string]string{"nvidia-smi": "NVIDIA GeForce RTX 5070 Laptop GPU, 8151\n"}}
	r := Detect(context.Background(), f, "linux")
	if r.Kind != NVIDIA || len(r.Devices) != 1 || r.FitGiB() != 8 {
		t.Fatalf("result: %+v", r)
	}
	want := "Found an NVIDIA GeForce RTX 5070 Laptop GPU with 8 GB."
	if got := r.Describe(); got != want {
		t.Errorf("describe = %q, want %q", got, want)
	}
}

func TestDetectWSLPathFallback(t *testing.T) {
	f := &fake{answers: map[string]string{"/usr/lib/wsl/lib/nvidia-smi": "NVIDIA GeForce RTX 3080, 10240\n"}}
	r := Detect(context.Background(), f, "linux")
	if r.Kind != NVIDIA || r.FitGiB() != 10 {
		t.Fatalf("result: %+v (ran %v)", r, f.ran)
	}
}

func TestDetectWindowsTriesExe(t *testing.T) {
	f := &fake{answers: map[string]string{"nvidia-smi.exe": "NVIDIA GeForce RTX 3060, 12288\n"}}
	if r := Detect(context.Background(), f, "windows"); r.FitGiB() != 12 {
		t.Fatalf("result: %+v", r)
	}
}

func TestDetectTwoGPUsUsesTheLargest(t *testing.T) {
	f := &fake{answers: map[string]string{"nvidia-smi": "NVIDIA GeForce GTX 1650, 4096\nNVIDIA GeForce RTX 3090, 24576\n"}}
	r := Detect(context.Background(), f, "linux")
	best, _ := r.Best()
	if len(r.Devices) != 2 || best.Name != "NVIDIA GeForce RTX 3090" || r.FitGiB() != 24 {
		t.Fatalf("result: %+v", r)
	}
	text := r.Describe()
	for _, want := range []string{"Found 2 accelerators", "GTX 1650 with 4 GB", "RTX 3090 with 24 GB", "most memory (24 GB)"} {
		if !strings.Contains(text, want) {
			t.Errorf("describe lacks %q: %s", want, text)
		}
	}
}

func TestDetectNothingOrBrokenIsCPUOnly(t *testing.T) {
	cases := map[string]*fake{
		"no tool":      {},
		"failing tool": {errs: map[string]error{"nvidia-smi": errors.New("NVIDIA-SMI has failed")}},
		"garbage":      {answers: map[string]string{"nvidia-smi": "Failed to initialize NVML\n"}},
		"bad memory":   {answers: map[string]string{"nvidia-smi": "RTX, lots\n"}},
		"empty":        {answers: map[string]string{"nvidia-smi": ""}},
		"zero memory":  {answers: map[string]string{"nvidia-smi": "RTX, 0\n"}},
		"timeout":      {errs: map[string]error{"nvidia-smi": context.DeadlineExceeded}},
	}
	for name, f := range cases {
		r := Detect(context.Background(), f, "linux")
		if r.Kind != None || r.FitGiB() != 0 {
			t.Errorf("%s: %+v", name, r)
		}
		if !strings.Contains(r.Describe(), "No accelerator found") {
			t.Errorf("%s describe: %s", name, r.Describe())
		}
	}
}

func TestDetectFailingFirstCommandFallsBack(t *testing.T) {
	f := &fake{
		errs:    map[string]error{"nvidia-smi": errors.New("broken")},
		answers: map[string]string{"/usr/lib/wsl/lib/nvidia-smi": "NVIDIA GeForce RTX 4070, 12282\n"},
	}
	if r := Detect(context.Background(), f, "linux"); r.FitGiB() != 12 {
		t.Fatalf("a card sold as 12 GB reads 11.99 GiB and must count as 12: %+v", r)
	}
}

func TestDetectSkipsUnreadableLines(t *testing.T) {
	devices := ParseNVIDIA("junk line\nNVIDIA RTX A2000, 6144\n, 100\nNAME, abc\n")
	if len(devices) != 1 || devices[0].Name != "NVIDIA RTX A2000" {
		t.Fatalf("devices: %+v", devices)
	}
}

func TestDetectApple(t *testing.T) {
	f := &fake{answers: map[string]string{"sysctl": "Apple M2 Pro\n"}}
	// the fake answers both sysctl calls alike, so memsize is unreadable: not detected
	if r := Detect(context.Background(), f, "darwin"); r.Kind != None {
		t.Fatalf("unreadable memsize: %+v", r)
	}
	g := &appleFake{brand: "Apple M2 Pro\n", mem: "17179869184\n"}
	r := Detect(context.Background(), g, "darwin")
	if r.Kind != Apple || r.FitGiB() != 11 {
		t.Fatalf("16 GiB at 70%% is about 11: %+v", r)
	}
	text := r.Describe()
	for _, want := range []string{"Apple M2 Pro", "16 GB of unified memory", "70%", "11 GB"} {
		if !strings.Contains(text, want) {
			t.Errorf("describe lacks %q: %s", want, text)
		}
	}
}

func TestDetectAppleIntelMacIsCPUOnly(t *testing.T) {
	g := &appleFake{brand: "Intel(R) Core(TM) i7\n", mem: "17179869184\n"}
	if r := Detect(context.Background(), g, "darwin"); r.Kind != None {
		t.Fatalf("%+v", r)
	}
}

type appleFake struct{ brand, mem string }

func (a *appleFake) Run(_ context.Context, _ string, args ...string) (string, error) {
	switch args[len(args)-1] {
	case "machdep.cpu.brand_string":
		return a.brand, nil
	case "hw.memsize":
		return a.mem, nil
	}
	return "", errors.New("unknown")
}

func TestOverride(t *testing.T) {
	if r := Override(0); r.Kind != None || r.FitGiB() != 0 {
		t.Errorf("0 is CPU only: %+v", r)
	}
	if r := Override(-3); r.Kind != None {
		t.Errorf("negative is CPU only: %+v", r)
	}
	r := Override(12)
	if r.FitGiB() != 12 || !strings.Contains(r.Describe(), "an accelerator with 12 GB") {
		t.Errorf("override: %+v %s", r, r.Describe())
	}
}

func TestExecRunnerMissingCommand(t *testing.T) {
	if _, err := (ExecRunner{}).Run(context.Background(), "kmctl-no-such-command-xyz"); err == nil {
		t.Error("expected an error")
	}
}

func TestDetectWithNoRunnerIsCPUOnly(t *testing.T) {
	if r := Detect(context.Background(), nil, "linux"); r.Kind != None {
		t.Errorf("%+v", r)
	}
}

func nvidiaByName(out string) map[string]Device {
	byName := map[string]Device{}
	for _, d := range ParseNVIDIA(out) {
		byName[d.Name] = d
	}
	return byName
}

func TestParseNVIDIAReadsFreeMemory(t *testing.T) {
	by := nvidiaByName("NVIDIA GeForce RTX 5070 Laptop GPU, 8151, 7578\nOld Card, 4096\nComma, Name, 8192, 1024\nOver, 4096, 9000\nBad Free, 8192, lots\n")
	for _, w := range []struct {
		name        string
		total, free float64
	}{
		{"NVIDIA GeForce RTX 5070 Laptop GPU", 7.96, 7.40}, // total and free
		{"Old Card", 4, 0},    // two columns: no free reading
		{"Comma, Name", 8, 1}, // a comma in the name
		{"Over", 4, 0},        // free above total is dropped, the device stays
	} {
		d, ok := by[w.name]
		if !ok || math.Abs(d.MemoryGiB-w.total) > 0.01 || math.Abs(d.FreeGiB-w.free) > 0.01 {
			t.Errorf("%s: %+v", w.name, d)
		}
	}
	if _, ok := by["Bad Free"]; ok || len(by) != 4 {
		t.Errorf("an unreadable line was kept: %+v", by)
	}
}

func TestDescribeNamesFreeMemoryWhenRead(t *testing.T) {
	r := Result{Kind: NVIDIA, Devices: []Device{{Name: "NVIDIA GeForce RTX 5070 Laptop GPU", MemoryGiB: 7.96, FreeGiB: 7.4}}}
	if got, want := r.Describe(), "Found an NVIDIA GeForce RTX 5070 Laptop GPU with 8 GB (7.4 GB free)."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	r.Devices[0].FreeGiB = 0
	if got := r.Describe(); got != "Found an NVIDIA GeForce RTX 5070 Laptop GPU with 8 GB." {
		t.Errorf("no free reading: %q", got)
	}
	apple := Result{Kind: Apple, Devices: []Device{{Name: "Apple M3", MemoryGiB: 11.2}}}
	if strings.Contains(apple.Describe(), "free") {
		t.Errorf("apple: %q", apple.Describe())
	}
}
