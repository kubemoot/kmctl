package install

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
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
	expectContains(t, text, "Downloading the model, about 2 GB", "[##########] 100%", "0:51")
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
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Ask: testQuestion})
	expect(t, err == nil, "install: %v", err)
	out := rig.out.String()
	expect(t, strings.Count(out[strings.Index(out, "\u2500\u2500 Installing "):], "\u25c7  ") == 9, "nine finished steps:\n%s", out)
	expectAbsent(t, out, "CloudNativePG", "CNPG", "kubemoot-vectors", "NATS JetStream")
	no := newRig(t, "ollama-local", depsOpts{})
	_ = no.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, strings.Count(no.out.String()[strings.Index(no.out.String(), "\u2500\u2500 Installing "):], "\u25c7  ") == 8, "eight finished steps:\n%s", no.out)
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

func fitState(total int, reading *Measure) *stepState {
	return &stepState{n: 3, total: total, label: "Installing the document store and a small model server", reading: reading}
}

func TestFitFrameNeverExceedsTheWidth(t *testing.T) {
	bar := progress.New(progress.WithWidth(barWidth*2), progress.WithoutPercentage())
	readings := map[string]*Measure{
		"none":  nil,
		"bytes": {Done: 2_700_000_000, Total: 5_200_000_000, Bytes: true},
		"count": {Done: 3, Total: 5, Noun: "pods ready"},
	}
	for _, width := range []int{40, 80, 120, 200} {
		for name, m := range readings {
			for _, total := range []int{0, 7} {
				line := fitFrame(width, "⠋", fitState(total, m), 83*time.Second, bar, "…")
				expect(t, ansi.StringWidth(line) <= width-1, "width %d %s total %d: %d cells: %q", width, name, total, ansi.StringWidth(line), line)
				expect(t, !strings.ContainsAny(line, "\r\n"), "width %d %s: a line break in %q", width, name, line)
				checkKept(t, line, total, m)
			}
		}
	}
}

func TestFitFrameDropsWordsFirstThenTheBar(t *testing.T) {
	bar := progress.New(progress.WithWidth(barWidth*2), progress.WithoutPercentage())
	m := &Measure{Done: 1_000_000, Total: 2_000_000, Bytes: true}
	wide := fitFrame(200, "⠋", fitState(7, m), time.Second, bar, "…")
	expectContains(t, wide, "Installing the document store and a small model server", "MB/s")
	mid := fitFrame(80, "⠋", fitState(7, m), time.Second, bar, "…")
	expectContains(t, mid, "…", "50%")
	expect(t, strings.Contains(mid, "█") || strings.Contains(mid, "░") || strings.Contains(mid, "━") || strings.Contains(mid, "["), "no bar at 80: %q", mid)
	narrow := fitFrame(40, "⠋", fitState(7, m), time.Second, bar, "…")
	expectContains(t, narrow, "50%", "Step 3")
	expectAbsent(t, narrow, "█", "░")
	tiny := fitFrame(12, "⠋", fitState(7, m), time.Second, bar, "…")
	expect(t, ansi.StringWidth(tiny) <= 11, "tiny: %q", tiny)
}

func TestFrameFollowsTheTerminalWidth(t *testing.T) {
	u := &UI{width: 60}
	bar := progress.New(progress.WithWidth(barWidth*2), progress.WithoutPercentage())
	st := fitState(7, &Measure{Done: 1, Total: 2, Bytes: true})
	st.start = u.now()
	expect(t, ansi.StringWidth(u.frame(st, "⠋", bar)) <= 59, "60 columns")
	u.width = 0 // no width known: 80
	expect(t, ansi.StringWidth(u.frame(st, "⠋", bar)) <= fallbackWidth-1, "fallback")
}

// checkKept holds a fitted line to the parts that must stay: the elapsed time, the step counter and the percent.
func checkKept(t *testing.T, line string, total int, m *Measure) {
	t.Helper()
	expectContains(t, line, "1:23")
	if total > 0 {
		expectContains(t, line, "Step 3 of 7")
	}
	if m != nil && m.Bytes {
		expectContains(t, line, "51%")
	}
	if m != nil && !m.Bytes {
		expectContains(t, line, "3 of 5")
	}
}

// On a console that cannot draw Unicode, a text cut for a narrow terminal ends in "...", never the ellipsis mark.
func TestASCIIModeCutsWithThreeDotsOnANarrowTerminal(t *testing.T) {
	long := "Downloading the model server and waiting for every image to arrive"
	for ascii, want := range map[bool]string{true: "...", false: "…"} {
		u := &UI{ASCII: ascii, width: 40}
		line := u.trailLine(u.glyphs().done, long, "0:01")
		expect(t, strings.Contains(line, want), "ascii=%v: %q", ascii, line)
		expect(t, ascii == !strings.Contains(line, "…"), "ascii=%v: no unicode ellipsis in ASCII: %q", ascii, line)
		st := &stepState{n: 1, total: 3, label: long, start: time.Unix(0, 0)}
		frame := fitFrame(60, "|", st, time.Second, progress.New(), u.glyphs().ellipsis)
		expect(t, !ascii || !strings.Contains(frame, "…"), "frame in ASCII: %q", frame)
	}
}
