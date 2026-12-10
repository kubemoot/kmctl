package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmctl/internal/accel"
)

// copyManifests copies the fixtures to dir, leaving out the files named in skip.
func copyManifests(t *testing.T, dir string, skip ...string) {
	t.Helper()
	for _, f := range installerFiles {
		if slices.Contains(skip, f) {
			continue
		}
		data, err := os.ReadFile(filepath.Join("testdata", "manifests", filepath.FromSlash(f)))
		if err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Item 1: manifests of an older release name the version asked for, the version found and the way out.
func TestOlderManifestsNameTheVersionsAndTheWayOut(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kubemoot-0.97.0", "quickstart")
	copyManifests(t, dir, "crew/moot.yaml")
	_, err := installWith(t, nil, nil, Options{Manifests: dir})
	expectContains(t, message(err), "version 0.97.0", "lacks crew/moot.yaml", "a current release", "Leave out --manifests to download the matching ones")
	_, err = installWith(t, nil, nil, Options{Manifests: dir, Source: "oci://harbor.test/kubemoot", Version: "0.98.0-rc.1"})
	expectContains(t, message(err), "manifests of release 0.98.0-rc.1")
	other := filepath.Join(t.TempDir(), "checkout")
	copyManifests(t, other, "crew/moot.yaml")
	_, err = installWith(t, nil, nil, Options{Manifests: other})
	expectContains(t, message(err), "not stated by the directory's name")
}

// Item 2: the summary names what will run.
func TestSummaryNamesTheKubemootAndTheKindNode(t *testing.T) {
	abs, _ := filepath.Abs("testdata/manifests")
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kind" && len(c.Args) > 0 && c.Args[0] == "version" {
			return "kind v0.32.0-alpha+008f8dfe458ec1 go1.25.5 linux/amd64\n", nil
		}
		return "", nil
	}})
	expect(t, rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, Manifests: abs, DryRun: true}) == nil, "dry run failed\n%s", rig.out)
	out := rig.out.String()
	expectContains(t, out, "Installs:      Kubemoot from "+abs, "Kind node:     kindest/node:v1.35.0")
	expectAbsent(t, out, "(none)")
}

func TestKindNodeImageByKindRelease(t *testing.T) {
	for out, want := range map[string]string{
		"kind v0.32.1 go1.25 linux/amd64": "kindest/node:v1.35.0",
		"kind v0.99.0 go1.40 linux/amd64": "kind's default node image (kindest/node) for kind 0.99",
		"unexpected":                      "kind's default node image (kindest/node)",
		"":                                "kind's default node image (kindest/node)",
	} {
		rig := newRig(t, "ollama-local", depsOpts{respond: func(call) (string, error) { return out, nil }})
		got := rig.KindNodeImage(context.Background())
		expect(t, got == want, "%q: got %q want %q", out, got, want)
	}
}

// Items 3 and 5 and 12: the flags are checked before anything is read.
func TestFlagsAreValidatedUpFront(t *testing.T) {
	for name, tc := range map[string]struct {
		o    Options
		want string
	}{
		"empty model":        {Options{ModelSet: true, Model: ""}, "--model was given with no model name"},
		"blank model":        {Options{ModelSet: true, Model: "  "}, "--model was given with no model name"},
		"space in the name":  {Options{ModelSet: true, Model: "qwen3 8b"}, "is not a model name"},
		"bad character":      {Options{ModelSet: true, Model: "qwen3:8b!"}, "is not a model name"},
		"negative memory":    {Options{AcceleratorMemorySet: true, AcceleratorMemory: -4}, "--accelerator-memory -4 is not a memory size"},
		"version+manifests":  {Options{Version: "0.98.0", Manifests: "/x"}, "exclude each other"},
		"unset memory is ok": {Options{AcceleratorMemory: -4}, ""},
	} {
		err := tc.o.validate()
		if tc.want == "" {
			expect(t, err == nil, "%s: %v", name, err)
			continue
		}
		expectContains(t, message(err), tc.want)
	}
	for _, ok := range []string{"qwen3:8b", "llama3", "hf.co/org/repo:Q4_K_M", "Qwen/Qwen3-14B-AWQ", "a/b/c:1.5b-instruct_q4"} {
		expect(t, validModelName(ok), "%q should be a name", ok)
	}
	for _, bad := range []string{"", "a b", ":tag", "/x", "x:", "x:y:z", strings.Repeat("a", 256)} {
		expect(t, !validModelName(bad), "%q should not be a name", bad)
	}
	expect(t, Options{Version: "0.98.0-rc.1", Manifests: "/x", Source: "oci://h/p"}.validate() == nil, "a release candidate takes both with --source")
}

func TestEmptyModelFlagStopsTheInstall(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	err := rig.install("", withOpts(hostYes, func(o *Options) { o.ModelSet = true }))
	expectContains(t, message(err), "--model was given with no model name")
	expect(t, !rig.runner.has("helm") && !rig.runner.has("kind create"), "changed something: %v", rig.runner.ran())
}

// Item 4: one wording in the menu and after the pick; a pick that will not fit asks "Download anyway?".
func TestTooBigWordingIsTheSameInMenuAndQuestion(t *testing.T) {
	k, _ := findKnown(KnownModels(), "qwen3:32b")
	note := k.FitNote(8)
	expect(t, note == "needs about 24.8 GB at a 16k context, your accelerator has 8 GB", "note %q", note)
	expect(t, k.FitNote(0) == "needs about 24.8 GB at a 16k context, you have no accelerator", "no accelerator: %q", k.FitNote(0))
	for _, e := range Menu(KnownModels(), 8, nil) {
		if !e.Fits {
			expectContains(t, e.Label(false), e.Model.Ollama+"  "+e.Model.FitNote(8))
		}
	}
	rig := modelRig(t, &ollamaFake{}, smi5070)
	in := &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, "n\n"), O: Options{}, models: KnownModels()}
	acc := accel.Override(8)
	pick := ModelPick{Names: []string{"qwen3:32b"}, Known: &k, Pull: true}
	ok, err := in.acceptFit(pick, acc)
	expect(t, err == nil && !ok, "n declines: %v %v", ok, err)
	expectContains(t, rig.out.String(), "qwen3:32b needs about 24.8 GB at a 16k context, your accelerator has 8 GB. Download anyway? [y/N]")
	in.UI = plainUI(rig.testDeps, "\n")
	ok, _ = in.acceptFit(pick, acc)
	expect(t, !ok, "Enter is No")
	in.UI = plainUI(rig.testDeps, "y\n")
	ok, _ = in.acceptFit(pick, acc)
	expect(t, ok, "y accepts")
	pick.Pull = false
	in.UI = plainUI(rig.testDeps, "n\n")
	_, _ = in.acceptFit(pick, acc)
	expectContains(t, rig.out.String(), "Use it anyway?")
	small, _ := findKnown(KnownModels(), "qwen3:8b")
	ok, err = in.acceptFit(ModelPick{Names: []string{"qwen3:8b"}, Known: &small}, acc)
	expect(t, ok && err == nil, "a model that fits is not asked about")
}

func TestPickingATooBigModelFromTheMenuAsksAgain(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	// the 8 GB laptop: qwen3:8b recommended (1), then too-big entries smallest first: 14b (3), 32b (4) after 1.5b (2)
	err := rig.install("4\nn\n1\ny\n", Options{NewKind: true, ModelServer: "host"})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	out := rig.out.String()
	expectContains(t, out, "qwen3:32b needs about 24.8 GB at a 16k context, your accelerator has 8 GB. Download anyway?")
	expect(t, strings.Count(out, "Which model should the crew use?") == 2, "the menu comes back after No:\n%s", out)
	expect(t, strings.Contains(rig.modelFile(t), "model: qwen3:8b-kubemoot\n"), "file:\n%s", rig.modelFile(t))
}

// Item 6: --yes draws no menu and prints one line per decision.
func TestYesPrintsOneLinePerDecision(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	err := rig.install("", Options{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	out := rig.out.String()
	expectContains(t, out,
		"Where: a new kind cluster named kubemoot (context kind-kubemoot) (suggested; set with --context or --new-kind)",
		"Model server: Ollama", "(suggested; set with --model-server)",
		"Model: qwen3:8b (suggested; set with --model)",
		"Proceed: yes (set by --yes)", "Kubemoot version: 0.99.0 (the newest release; set with --version)")
	expectAbsent(t, out, "Where should Kubemoot be installed?", "Which model", "Which model server", "Enter a number")
}

func TestFlagsPrintTheirDecisionToo(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	err := rig.install("", Options{NewKind: true, ModelServer: "host", Model: "qwen3:8b", Yes: true, Version: "0.99.0"})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expectContains(t, rig.out.String(), "Where: a new kind cluster named kubemoot (context kind-kubemoot) (set by --new-kind)",
		"(set by --model-server)", "Model: qwen3:8b (set by --model)", "Kubemoot version: 0.99.0 (set by --version)")
}

// Item 7: --model-server cpu looks for no server and shows no box.
func TestModelServerCPUShowsNoFoundBox(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	expectAbsent(t, rig.out.String(), "Found a model server", "cannot use the accelerator it found")
	expectContains(t, rig.out.String(), "Not using the accelerator: --model-server cpu runs the model on the CPU.")
}

// Item 8: plain words, and the opt-ins said in words.
func TestOptInsAreSaidInWords(t *testing.T) {
	expect(t, Options{}.optInText() == "", "none")
	got := Options{Manifests: "m", AllowUnsigned: true, Source: "s", InsecureRegistry: true}.optInText()
	expectContains(t, got, "you passed --manifests: unsigned manifests", "you passed --allow-unsigned", "you passed --source", "you passed --insecure-registry")
	rig := newRig(t, "ollama-local", depsOpts{})
	abs, _ := filepath.Abs("testdata/manifests")
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Manifests: abs, DryRun: true}) == nil, "dry run failed")
	expectAbsent(t, rig.out.String(), "Opt-ins:", "manifests-dir")
	plain := newRig(t, "ollama-local", depsOpts{})
	expect(t, plain.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true}) == nil, "dry run failed")
	expectAbsent(t, plain.out.String(), "Opt-ins:", "Not verified:", "(none)")
}

func TestMenuWordsAreNotJargon(t *testing.T) {
	for _, e := range Menu(KnownModels(), 12, nil) {
		expectAbsent(t, e.Label(false), "checked with a crew")
	}
}

// Item 9: Ctrl-C is an interruption, not a decline.
func TestCtrlCIsInterruptedNotCancelled(t *testing.T) {
	u := &UI{}
	expect(t, errors.Is(u.finish(huh.ErrUserAborted), ErrInterrupted), "Ctrl-C")
	expect(t, !errors.Is(u.finish(huh.ErrUserAborted), ErrCancelled), "not the decline")
	expect(t, u.finish(nil) == nil, "no error")
}

// Item 10: a numbered plain prompt shows the answer a bare Enter gives.
func TestPlainPromptsShowTheDefault(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("\ny\n", Options{ModelServer: "cpu"}) == nil, "install failed\n%s", rig.out)
	expect(t, regexp.MustCompile(`Enter a number between 1 and \d+ \[1\]: `).MatchString(rig.out.String()), "no default shown:\n%s", rig.out)
	w := &defaultWriter{w: &strings.Builder{}, def: 0}
	_, _ = w.Write([]byte("Enter a number between 1 and 3: "))
	expect(t, w.w.(*strings.Builder).String() == "Enter a number between 1 and 3: ", "no default means no change")
	opts := []huh.Option[string]{huh.NewOption("a", "a"), huh.NewOption("b", "b")}
	expect(t, optionIndex(opts, "b") == 2 && optionIndex(opts, "z") == 0, "optionIndex")
}

func TestModelPromptDefaultIsTheRecommendedEntry(t *testing.T) {
	rig := modelRig(t, &ollamaFake{}, smi5070)
	expect(t, rig.install("\ny\n", Options{NewKind: true, ModelServer: "host"}) == nil, "install failed\n%s", rig.out)
	expectContains(t, rig.out.String(), "Enter a number between 1 and 5 [1]: ")
}

// Item 11: wrapping on word boundaries, the continuation indented, boxes at one width.
func TestWrapHangBreaksOnWordsAndIndents(t *testing.T) {
	lines := wrapHang("Model:        qwen3:8b is a good choice for an accelerator of this size, so it is the suggestion here", 40)
	expect(t, len(lines) > 2, "wrapped: %q", lines)
	for i, l := range lines {
		expect(t, utf8.RuneCountInString(l) <= 40, "line %d is %d wide: %q", i, utf8.RuneCountInString(l), l)
		if i > 0 {
			expect(t, strings.HasPrefix(l, strings.Repeat(" ", 14)) && !strings.HasPrefix(l, strings.Repeat(" ", 15)), "continuation indent: %q", l)
		}
	}
	expect(t, strings.Join(strings.Fields(strings.Join(lines, " ")), " ") == strings.Join(strings.Fields("Model: qwen3:8b is a good choice for an accelerator of this size, so it is the suggestion here"), " "), "no word was lost or split: %q", lines)
	warn := wrapHang("WARNING: --manifests /some/dir: the manifests were not checked against a Kubemoot release (no checksum, no signature).", 50, "  ")
	for _, l := range warn {
		expectAbsent(t, l, "chec ", "chec\n")
	}
	expect(t, len(warn) == 3 && strings.HasPrefix(warn[1], "  ") && strings.Contains(strings.Join(warn, " "), "checked"), "warning: %q", warn)
	long := wrapHang("Where:   "+strings.Repeat("x", 60)+" end", 30)
	expect(t, strings.Contains(long[0]+long[1], strings.Repeat("x", 60)), "a long word stays whole: %q", long)
	expect(t, len(wrapHang("short", 40)) == 1, "short lines are untouched")
}

func TestPrintfWrapsOnATerminalAndBoxesShareOneWidth(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	u := &UI{Out: rig.out, width: 60}
	u.Printf("WARNING: --manifests /some/directory: the manifests were not checked against a Kubemoot release (no checksum, no signature).\n")
	for _, l := range strings.Split(strings.TrimSpace(rig.out.String()), "\n") {
		expect(t, utf8.RuneCountInString(l) <= 59, "too wide: %q", l)
	}
	expectContains(t, rig.out.String(), "checked")
	rig.out.Reset()
	u.Box("One", "Where:  short")
	u.Box("Two", "Installs:  "+strings.Repeat("word ", 40))
	widths := map[int]bool{}
	for _, l := range strings.Split(strings.TrimSpace(rig.out.String()), "\n") {
		widths[utf8.RuneCountInString(l)] = true
	}
	expect(t, len(widths) == 1, "every box line has one width: %v\n%s", widths, rig.out)
	rig.out.Reset()
	(&UI{Out: rig.out, width: 300}).Box("Wide", "x")
	first := strings.Split(rig.out.String(), "\n")[0]
	expect(t, utf8.RuneCountInString(first) == boxMaxWidth, "capped at %d: %d", boxMaxWidth, utf8.RuneCountInString(first))
}

// Item 13: the memory figures say which memory limits the install.
func TestMemoryLineSaysWhatLimits(t *testing.T) {
	cpu := ModelChoice{}
	host := ModelChoice{Host: &HostServer{}}
	cluster := memoryLine(host, MemoryReading{FreeMiB: 22 * 1024, Source: "cluster", Nodes: 3})
	expectContains(t, cluster, "3.0 GiB needed", "the cluster's 3 nodes have 22.0 GiB allocatable")
	expectAbsent(t, cluster, "this machine")
	one := memoryLine(host, MemoryReading{FreeMiB: 8 * 1024, Source: "cluster", Nodes: 1})
	expectContains(t, one, "1 node have 8.0 GiB")
	limited := memoryLine(cpu, MemoryReading{FreeMiB: 8 * 1024, Source: "linux", HostMiB: 12 * 1024, DockerMiB: 8 * 1024})
	expectContains(t, limited, "9.0 GiB needed", "this machine has 12.0 GiB free and Docker may use 8.0 GiB, so Docker limits the install")
	machine := memoryLine(host, MemoryReading{FreeMiB: 6 * 1024, Source: "linux", HostMiB: 6 * 1024, DockerMiB: 16 * 1024})
	expectContains(t, machine, "so this machine limits the install")
	unknown := memoryLine(host, MemoryReading{FreeMiB: 6 * 1024, Source: "linux", HostMiB: 6 * 1024})
	expectContains(t, unknown, "Docker did not say how much it may use")
}

func TestHostMemoryReadingKeepsBothFigures(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "docker" {
			return "8589934592\n", nil // 8 GiB
		}
		return "", nil
	}, meminfo: "MemAvailable:   16777216 kB\n"})
	reading, err := rig.CheckHostMemory(context.Background(), BaseMemoryMiB)
	expect(t, err == nil, "%v", err)
	expect(t, reading.HostMiB == 16384 && reading.DockerMiB == 8192 && reading.FreeMiB == 8192 && reading.DockerLimits(), "reading %+v", reading)
}

// Item 14: what fits first, then what does not, the smallest first.
func TestMenuOrderFitsFirstThenTheSmallestTooBig(t *testing.T) {
	var got []string
	for _, e := range Menu(KnownModels(), 8, nil) {
		got = append(got, e.Model.Ollama)
	}
	expect(t, strings.Join(got, " ") == "qwen3:8b qwen2.5:1.5b qwen3:14b qwen3:32b", "order: %v", got)
	got = nil
	for _, e := range Menu(KnownModels(), 0, nil) {
		got = append(got, e.Model.Ollama)
	}
	expect(t, strings.Join(got, " ") == "qwen2.5:1.5b qwen3:8b qwen3:14b qwen3:32b", "CPU only: %v", got)
}

// Item 15: the ending names the context and the next command.
func TestEndingNamesTheContextAndTheNextCommand(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true}) == nil, "install failed")
	out := rig.out.String()
	expectContains(t, out, "kubectl context: kind-kubemoot (your current context is unchanged; use kmctl --context kind-kubemoot or kubectl --context kind-kubemoot)",
		"Next, ask the crew a question of your own:", "kmctl --context kind-kubemoot conversation ask hello")
	expect(t, strings.HasPrefix(out, "Installing Kubemoot 0.99.0 with kmctl "), "the banner names both versions:\n%s", out)
}

// With no terminal a box wraps at 100 columns instead of growing to its longest line.
func TestBoxWrapsAtOneHundredWithoutATerminal(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	u := &UI{Out: rig.out}
	u.Box("Long", "Installs:  "+strings.Repeat("word ", 60))
	for _, l := range strings.Split(strings.TrimSpace(rig.out.String()), "\n") {
		expect(t, utf8.RuneCountInString(l) <= boxMaxWidth, "line is %d wide: %q", utf8.RuneCountInString(l), l)
	}
}

// The dry-run box is the title, what it would do, and the command for real.
func TestDryRunBoxIsShortAndNamesTheRealCommand(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	expect(t, rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, DryRun: true, RealCommand: "kmctl install --new-kind --yes"}) == nil, "dry run failed")
	out := rig.out.String()
	box := out[strings.Index(out, "Dry run: nothing was changed"):]
	expectContains(t, box, "It would create:", "It would write the model file", "To install for real, run: kmctl install --new-kind --yes")
	expectAbsent(t, box, "Cluster:", "Model server:", "Kubemoot:", "Manifests:", "Not verified")
}
