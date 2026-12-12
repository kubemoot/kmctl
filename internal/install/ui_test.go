package install

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"github.com/charmbracelet/x/ansi"
)

// formView drives a huh form the way the terminal does (its Init, a window size, key presses) and
// returns the screen it draws, with the colour taken out so the snapshot is the same everywhere.
func formView(t *testing.T, field huh.Field, keys ...tea.Msg) string {
	t.Helper()
	form := huh.NewForm(huh.NewGroup(field)).WithWidth(100).WithHeight(24)
	var model huh.Model = form
	if cmd := form.Init(); cmd != nil {
		_ = cmd()
	}
	model, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	for _, k := range keys {
		var cmd tea.Cmd
		model, cmd = model.Update(k)
		model = settle(model, cmd)
	}
	return ansi.Strip(model.View())
}

// settle runs the commands an update returned and feeds their messages back, as the program loop does,
// dropping the ones that wait (a blinking cursor) rather than answer.
func settle(model huh.Model, cmd tea.Cmd) huh.Model {
	if cmd == nil {
		return model
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case msg := <-done:
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				model = settle(model, c)
			}
			return model
		}
		var next tea.Cmd
		model, next = model.Update(msg)
		return settle(model, next)
	case <-time.After(40 * time.Millisecond):
		return model
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := "testdata/" + name + ".golden"
	got = strings.TrimRight(got, " \n") + "\n"
	if os.Getenv("UPDATE_GOLDEN") != "" {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (UPDATE_GOLDEN=1 go test writes it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file:\n--- got\n%s--- want\n%s", name, got, want)
	}
}

func trimLines(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " ")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func TestTargetMenuSnapshot(t *testing.T) {
	choice := choiceKind
	field := targetSelect("kubemoot", []string{"prod", "staging"}, "prod", nil, true, &choice)
	golden(t, "target-menu", trimLines(formView(t, field)))
}

// Arrow keys move through the menu, and the answer lands in the variable the field is bound to.
func TestTargetMenuArrowKeysBindTheAnswer(t *testing.T) {
	choice := choiceKind
	field := targetSelect("kubemoot", []string{"prod", "staging"}, "prod", nil, true, &choice)
	view := formView(t, field, tea.KeyPressMsg{Code: tea.KeyDown}, tea.KeyPressMsg{Code: tea.KeyDown})
	if choice != prefixCtx+"staging" {
		t.Errorf("choice = %q after two Down presses\n%s", choice, view)
	}
}

// Typing "/" opens the fuzzy filter of the contexts.
func TestTargetMenuFiltersContexts(t *testing.T) {
	choice := choiceKind
	field := targetSelect("kubemoot", []string{"prod", "staging", "dev-laptop"}, "", nil, true, &choice)
	view := formView(t, field, tea.KeyPressMsg{Code: '/', Text: "/"},
		tea.KeyPressMsg{Code: 's', Text: "s"}, tea.KeyPressMsg{Code: 't', Text: "t"}, tea.KeyPressMsg{Code: 'a', Text: "a"})
	// "/" opens the filter prompt and the typed text lands in it; the library narrows the list.
	if !strings.Contains(view, "/sta") || !strings.Contains(view, "esc set filter") {
		t.Errorf("the filter prompt did not open:\n%s", view)
	}
}

func TestModelMenuSnapshot(t *testing.T) {
	pick := prefixHost + "0"
	found := []HostServer{{Engine: EngineOllama, Label: "Ollama", URL: "http://localhost:11434", Models: []string{"qwen2.5:7b"}}}
	golden(t, "model-menu", trimLines(formView(t, modelSelect(found, true, &pick))))
}

func TestBoxSnapshots(t *testing.T) {
	var plain bytes.Buffer
	(&UI{Out: &plain}).Box("Kubemoot is installed", "Context: kind-kubemoot", "Model server: Ollama")
	golden(t, "box-plain", plain.String())
	if strings.ContainsRune(plain.String(), 0x1b) {
		t.Error("an unstyled box has escape codes")
	}
	var styled bytes.Buffer
	ui := &UI{Out: &styled, Styled: true, Environ: []string{"TERM=xterm-256color", "COLORTERM=truecolor"}}
	ui.Box("Kubemoot is installed", "Context: kind-kubemoot")
	// Styled output on a writer that is not a terminal is stripped by the colour profile.
	if strings.ContainsRune(styled.String(), 0x1b) || !strings.Contains(styled.String(), "Kubemoot is installed") {
		t.Errorf("styled box to a pipe: %q", styled.String())
	}
	if !strings.Contains(styled.String(), "╭") { // rounded border
		t.Errorf("styled box lacks its rounded border: %q", styled.String())
	}
}

// Piped output has no escape codes, in the questions or the steps.
func TestPlainOutputHasNoEscapeCodes(t *testing.T) {
	var out bytes.Buffer
	ui := &UI{In: strings.NewReader("2\n"), Out: &out, Plain: true, Styled: false, Environ: []string{"TERM=xterm-256color", "COLORTERM=truecolor"}}
	choice := choiceKind
	q := Question{ID: "where", Hint: "--context", Answered: func() bool { return false },
		Field: func() huh.Field { return targetSelect("kubemoot", []string{"prod"}, "prod", nil, false, &choice) }}
	if err := ui.Ask([]Question{q}); err != nil {
		t.Fatal(err)
	}
	if err := ui.Step(context.Background(), 2, 7, "NATS", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if strings.ContainsRune(out.String(), 0x1b) {
		t.Errorf("escape code in piped output: %q", out.String())
	}
	if choice != prefixCtx+"prod" || !strings.Contains(out.String(), "NATS") {
		t.Errorf("choice %q, output %q", choice, out.String())
	}
}

func TestNoColorIsRespected(t *testing.T) {
	var out bytes.Buffer
	ui := &UI{Out: &out, Environ: []string{"NO_COLOR=1", "TERM=xterm"}}
	ui.Box("t", "x")
	if strings.Contains(out.String(), "\x1b[3") || strings.Contains(out.String(), "\x1b[9") {
		t.Errorf("colour with NO_COLOR: %q", out.String())
	}
}

func TestStepFailureIsReturned(t *testing.T) {
	ui := &UI{Out: io.Discard, Plain: true}
	boom := errors.New("boom")
	if err := ui.Step(context.Background(), 1, 1, "x", func(context.Context) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

// Answers piped in one line per question each reach their own question, and an unterminated last line
// still counts.
func TestLineReader(t *testing.T) {
	lr := &lineReader{r: bufioReader("a\nb")}
	buf := make([]byte, 64)
	n, _ := lr.Read(buf)
	if string(buf[:n]) != "a\n" {
		t.Errorf("first read %q", buf[:n])
	}
	n, _ = lr.Read(buf)
	if string(buf[:n]) != "b\n" || lr.empty {
		t.Errorf("second read %q empty=%v", buf[:n], lr.empty)
	}
	if _, err := lr.Read(buf); err != io.EOF || !lr.empty {
		t.Errorf("third read err=%v empty=%v", err, lr.empty)
	}
	small := make([]byte, 1)
	lr = &lineReader{r: bufioReader("xyz\n")}
	var got []byte
	for i := 0; i < 4; i++ {
		n, _ := lr.Read(small)
		got = append(got, small[:n]...)
	}
	if string(got) != "xyz\n" {
		t.Errorf("one-byte reads gave %q", got)
	}
}

// The screen-drawing form must be given the terminal itself: wrapped in the colour writer it does not see a
// terminal, never learns its size and draws nothing until a key arrives (the first Enter shows nothing).
func TestFormsDrawOnTheTerminalItselfAndPlainPromptsThroughTheColourWriter(t *testing.T) {
	var out bytes.Buffer
	tui := &UI{Out: &out}
	expect(t, tui.formOutput() == io.Writer(&out), "a screen-drawing form got a wrapped writer")
	plain := &UI{Out: &out, Plain: true}
	expect(t, plain.formOutput() != io.Writer(&out), "plain prompts must go through the colour-stripping writer")
}

func TestBannerNamesTheReleaseOrTheManifestsDirectory(t *testing.T) {
	in := &Installer{}
	expectContains(t, in.banner(Resolved{Version: "0.97.0"}), "Installing Kubemoot 0.97.0")
	in.O.Manifests = "/m"
	expectAbsent(t, in.banner(Resolved{Version: "0.97.0"}), "/m")
	expectContains(t, (&Installer{}).banner(Resolved{}), "Installing Kubemoot")
}

func TestTheBannerIsTheFirstLine(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	_ = rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true})
	expect(t, strings.Contains(rig.out.String(), "\n\u2500\u2500 Checking this machine "), "the first section is the checks:\n%s", rig.out)
	expectContains(t, rig.out.String(), "\n  \u250c  Installing Kubemoot ")
	expectAbsent(t, rig.out.String(), "needed with a model server on this machine", "downloading and verifying")
	expectContains(t, flatten(rig.out.String()), "Cluster memory ")
}

// emptySelectPanic is huh's plain-select panic: a real runtime index error at -1.
func emptySelectPanic() error {
	var answers []string
	at := -1
	_ = answers[at] // panics with runtime error: index out of range [-1]
	return nil
}

func TestRecoverEndedInputOnlyForTheEmptySelectPanic(t *testing.T) {
	ended := &UI{lines: &lineReader{empty: true}}
	open := &UI{lines: &lineReader{}}
	other := func() error { panic("some other bug") }
	otherRuntime := func() error {
		answers := []string{"a"}
		at := 3
		_ = answers[at] // index out of range [3]: a runtime error that is not the select panic
		return nil
	}
	cases := []struct {
		name      string
		ui        *UI
		run       func() error
		wantPanic bool
	}{
		{"the select panic once input ended is recovered", ended, emptySelectPanic, false},
		{"the select panic while input remains is raised", open, emptySelectPanic, true},
		{"another panic once input ended is raised", ended, other, true},
		{"another runtime error once input ended is raised", ended, otherRuntime, true},
		{"no panic returns the run's error", ended, func() error { return io.EOF }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				if r := recover(); (r != nil) != c.wantPanic {
					t.Fatalf("panic = %v, want panic %v", r, c.wantPanic)
				}
			}()
			_ = c.ui.recoverEndedInput(c.run)
		})
	}
}
