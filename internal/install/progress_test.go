package install

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func plainStepUI() (*UI, *bytes.Buffer, *fakeClock) {
	var out bytes.Buffer
	clock := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	return &UI{Out: &out, Plain: true, Now: clock.now}, &out, clock
}

func TestBarLineFormats(t *testing.T) {
	cases := []struct {
		m       Measure
		elapsed time.Duration
		want    string
	}{
		{Measure{Done: 1_100_000_000, Total: 2_100_000_000, Bytes: true}, 61 * time.Second, "[#####.....] 52% 1.1 GB/2.1 GB 18 MB/s 1:01"},
		{Measure{Done: 3, Total: 5, Noun: "pods ready"}, 42 * time.Second, "[######....] 3 of 5 pods ready 0:42"},
		{Measure{Done: 0, Total: 5, Noun: "pods ready"}, 0, "[..........] 0 of 5 pods ready 0:00"},
		{Measure{Done: 9, Total: 5, Noun: "pods ready"}, 3700 * time.Second, "[##########] 9 of 5 pods ready 1:01:40"},
	}
	for _, c := range cases {
		expect(t, barLine(c.m, c.elapsed) == c.want, "got %q want %q", barLine(c.m, c.elapsed), c.want)
	}
}

// Plain output prints a bar line at most every 10 percent or every 15 seconds, with no escape codes.
func TestPlainBarLinesFromAProgressStream(t *testing.T) {
	ui, out, clock := plainStepUI()
	err := ui.Step(context.Background(), 5, 7, "Downloading the model, about 2 GB", func(context.Context) error {
		for pct := int64(0); pct <= 100; pct += 2 { // a reading every 2 percent, a second apart
			clock.advance(time.Second)
			ui.Report(Measure{Done: pct * 21_000_000, Total: 2_100_000_000, Bytes: true})
		}
		return nil
	})
	expect(t, err == nil, "step: %v", err)
	text := out.String()
	bars := strings.Count(text, "[")
	expect(t, bars >= 10 && bars <= 12, "%d bar lines for 51 readings:\n%s", bars, text)
	expectContains(t, text, "Step 5 of 7: Downloading the model, about 2 GB", "[##########] 100%", "Step 5 of 7 done in 0:51")
	expect(t, !strings.ContainsRune(text, 0x1b) && !strings.Contains(text, "\r"), "escape codes in plain output: %q", text)

	// A stalled reading still reports every 15 seconds.
	ui, out, clock = plainStepUI()
	_ = ui.Step(context.Background(), 1, 1, "x", func(context.Context) error {
		for i := 0; i < 5; i++ {
			clock.advance(10 * time.Second)
			ui.Report(Measure{Done: 1, Total: 100, Bytes: true})
		}
		return nil
	})
	expect(t, strings.Count(out.String(), "[") == 3, "stalled bars:\n%s", out)
}

func TestReportOutsideAStepAndWithoutATotalIsIgnored(t *testing.T) {
	ui, out, _ := plainStepUI()
	ui.Report(Measure{Done: 1, Total: 2})
	_ = ui.Step(context.Background(), 1, 1, "x", func(context.Context) error { ui.Report(Measure{Done: 1}); return nil })
	expect(t, !strings.Contains(out.String(), "["), "printed a bar: %s", out)
}

func TestStepCounterCountsEveryStepAndTheQuestion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	out := rig.out.String()
	for n := 1; n <= 7; n++ {
		expectContains(t, out, "Step "+string(rune('0'+n))+" of 7:")
	}
	expectAbsent(t, out, "CloudNativePG", "CNPG", "kubemoot-vectors", "NATS JetStream")
	no := newRig(t, "ollama-local", depsOpts{})
	_ = no.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true})
	expectContains(t, no.out.String(), "Step 6 of 6:")
}

// The model's download shows as a bar, from the status the operator keeps.
func TestModelDownloadShowsABar(t *testing.T) {
	objs := readyObjects("ollama-local")
	for _, o := range objs {
		if u, ok := o.(*unstructured.Unstructured); ok && u.GetKind() == "Model" {
			_ = unstructured.SetNestedField(u.Object, int64(500_000_000), "status", "pull", "completedBytes")
			_ = unstructured.SetNestedField(u.Object, int64(1_000_000_000), "status", "pull", "totalBytes")
		}
	}
	cluster := newTestCluster(t, clusterOpts{objects: objs})
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	r := &run{in: &Installer{D: rig.Deps, UI: &UI{Out: rig.out, Plain: true}}, cluster: cluster}
	m, ok := r.modelPull(context.Background())
	expect(t, ok && m.Done == 500_000_000 && m.Total == 1_000_000_000 && m.Bytes, "reading: %+v %v", m, ok)
}

// The version choice in the form: the last few finals, the newest first and preselected.
func TestVersionChoiceFormKeyPresses(t *testing.T) {
	all := []Release{{Version: "0.99.0"}, {Version: "0.98.0"}, {Version: "0.97.1"}, {Version: "0.97.0"}, {Version: "0.96.2"}, {Version: "0.96.1"}}
	choice := all[0].Version
	q := versionQuestion(all, &choice)
	view := formView(t, q.Field())
	expectContains(t, view, "Which Kubemoot version?", "Kubemoot 0.99.0 (newest)", "Kubemoot 0.96.2")
	expectAbsent(t, view, "0.96.1")
	expect(t, choice == "0.99.0", "Enter must accept the newest, got %s", choice)
	formView(t, q.Field(), tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyDown})
	expect(t, choice == "0.97.1", "two Downs pick the third, got %s", choice)
}

// With --plain, or --yes, the version is the flag or the default and nothing is asked.
func TestPlainDoesNotPromptForAVersion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	in := &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{}, models: KnownModels()}
	rel, _, err := in.pickRelease(context.Background())
	expect(t, err == nil && rel.Version == "0.99.0", "release %+v err %v", rel, err)
}
