package install

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kubemoot/kmoot/internal/selfcmd"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/kubemoot/kmoot/internal/clierr"
	"golang.org/x/term"
)

// UI is how the install talks to a person. On a terminal the questions are arrow-key menus and the
// slow steps carry a spinner; with Plain (or no terminal) the same questions are plain line-by-line
// prompts read from In, and a step is a heading. Colour appears only when Styled.
type UI struct {
	In     io.Reader
	Out    io.Writer
	Plain  bool // plain prompts and headings, no screen drawing
	Styled bool // colour and borders: a terminal and NO_COLOR unset
	// Environ is the environment the output's colour profile is read from (os.Environ()).
	Environ []string
	// ASCII draws the rules and the trail with ASCII marks, for a console that cannot show Unicode.
	ASCII bool
	// Command is what to say can be run in a terminal ("kubectl kmoot install").
	Command string

	// LogPath, when set, says where the full output of failed commands was written ("" before any failed).
	LogPath func() string
	// Resume, once the cluster exists and the install recorded it, is the command that goes on into it.
	Resume string
	// Remove is the command that removes what the install made in that cluster.
	Remove string

	// Now is the clock the elapsed times read (time.Now when nil).
	Now func() time.Time

	// width, when set, is the terminal width to draw to (tests; otherwise it is read from the output).
	width int

	// AllowBack says the next question may go back to the one before: Esc in a menu, b at a plain prompt.
	AllowBack bool
	asks      int // forms shown so far

	lines         *lineReader
	done, stopped string            // the words of the trail's closer; "" for the install's
	softNext      bool              // the next step is a soft one (StepSoft)
	decisions     map[string]string // how each decision nobody was asked about was made, by label
	notices       []Row             // notes and warnings the plan shows as rows
	mu            sync.Mutex
	cur           *stepState
}

// ErrCancelled is returned when the person declines the confirmation: nothing was changed.
var ErrCancelled = errors.New("cancelled")

// ErrInterrupted is returned when the person ends a question with Ctrl-C: nothing was changed, and the
// command exits 130 as a program stopped by a signal does.
var ErrInterrupted = errors.New("interrupted")

// ErrStopped is a step ended by Ctrl-C or SIGTERM: the install stopped where it was and left what it made.
var ErrStopped = errors.New("stopped by a signal")

// Question is one thing the install can ask. Answered says whether a flag already answered it, so
// the form leaves it out; Hint names the flag that answers it when it cannot be asked.
type Question struct {
	ID       string
	Hint     string
	Answered func() bool
	Field    func() huh.Field
	// Default is the 1-based number a bare Enter chooses in a numbered plain prompt; 0 means none to show.
	Default int
	// Note is the line or lines under the title. The plain prompt, which draws no descriptions, prints it
	// before the question.
	Note string
}

// Ask shows one form with every question that no flag answered. With nothing to ask it shows nothing.
func (u *UI) Ask(questions []Question) error {
	pending := unanswered(questions)
	if len(pending) == 0 {
		return nil
	}
	u.asks++
	groups := make([]*huh.Group, len(pending))
	for i, q := range pending {
		groups[i] = huh.NewGroup(q.Field())
	}
	if !u.Plain {
		return u.askForm(groups)
	}
	return u.askPlain(groups, pending)
}

// unanswered are the questions no flag answered.
func unanswered(questions []Question) []Question {
	var out []Question
	for _, q := range questions {
		if !q.Answered() {
			out = append(out, q)
		}
	}
	return out
}

// askPlain asks the questions as numbered lines. A bare Enter takes the default; b goes back when it may.
func (u *UI) askPlain(groups []*huh.Group, pending []Question) error { // One reader for the whole run: a second question must find the lines the first left unread.
	if u.lines == nil {
		u.lines = &lineReader{r: bufio.NewReader(u.In)}
	}
	u.lines.empty, u.lines.back, u.lines.allowBack = false, false, u.AllowBack
	for i, g := range groups {
		if pending[i].Note != "" {
			u.Printf("%s\n", pending[i].Note)
		}
		if u.AllowBack {
			u.Printf("Type %s to go back.\n", plainBack)
		}
		out := &defaultWriter{w: u.writer(), def: pending[i].Default}
		form := huh.NewForm(g).WithAccessible(true).WithInput(u.lines).WithOutput(out)
		if err := u.finish(u.runPlain(form)); err != nil {
			return err
		}
		if u.lines.back {
			return ErrBack
		}
		if u.lines.empty {
			return u.missingAnswers(pending[i:])
		}
	}
	return nil
}

// runPlain runs a plain form. When the input ends after a wrong answer, huh's select reads an empty answer it has
// no index for and panics; that is the same "input ended" as any other question, so it is recovered here, for every
// select, and the caller refuses it with missingAnswers.
func (u *UI) runPlain(form *huh.Form) error { return u.recoverEndedInput(form.Run) }

// recoverEndedInput runs a plain form's run and turns huh's empty-select panic into a nil error when the input
// has ended; any other panic, or that panic while input remains, is raised again.
func (u *UI) recoverEndedInput(run func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if !u.lines.empty || !isEmptySelectPanic(r) {
				panic(r)
			}
			err = nil // lines.empty says the input ended
		}
	}()
	return run()
}

// isEmptySelectPanic is true only for the panic huh's plain select raises when it reads an empty answer:
// a runtime index error at -1. Every other panic is a real bug and is raised again.
func isEmptySelectPanic(r any) bool {
	re, ok := r.(runtime.Error)
	return ok && strings.Contains(re.Error(), "index out of range [-1]")
}

// askForm shows the groups as one menu form. Esc goes back when the question may (and clears a filter first); the
// form shows one line of keys of its own.
func (u *UI) askForm(groups []*huh.Group) error {
	back := false
	form := huh.NewForm(groups...).WithInput(u.In).WithOutput(u.formOutput()).WithShowHelp(false).WithTheme(huh.ThemeFunc(accentTheme))
	form.WithProgramOptions(tea.WithFilter(backFilter(form.GetFocusedField, u.AllowBack, &back)))
	form.WithViewHook(func(v tea.View) tea.View {
		v.SetContent(v.Content + "\n" + helpLine(u.AllowBack))
		return v
	})
	err := u.finish(form.Run())
	if err == nil && back {
		return ErrBack
	}
	return err
}

// finish maps the end of a form onto the install's errors: Ctrl-C is an interruption.
func (u *UI) finish(err error) error {
	if errors.Is(err, huh.ErrUserAborted) {
		return ErrInterrupted
	}
	return err
}

// defaultWriter shows the default of a numbered plain prompt: huh asks "Enter a number between 1 and 3: "
// and takes a bare Enter as the default without saying which.
type defaultWriter struct {
	w   io.Writer
	def int
}

var numberPrompt = regexp.MustCompile(`(Enter a number between \d+ and \d+)(: ?)`)

func (d *defaultWriter) Write(p []byte) (int, error) {
	if d.def > 0 && numberPrompt.Match(p) {
		q := numberPrompt.ReplaceAll(p, []byte(fmt.Sprintf("${1} [%d]${2}", d.def)))
		if _, err := d.w.Write(q); err != nil {
			return 0, err
		}
		return len(p), nil
	}
	return d.w.Write(p)
}

// missingAnswers is the refusal when a plain run ran out of input: it names the flag of each question
// it could not ask, so the person (or the CI job) can answer it up front.
func (u *UI) missingAnswers(pending []Question) error {
	hints := make([]string, 0, len(pending))
	for _, q := range pending {
		hints = append(hints, "  "+q.ID+": "+q.Hint)
	}
	return clierr.New("A question needs an answer and none was given (no terminal, or the input ended). Nothing was changed.",
		"Answer it with a flag:\n"+strings.Join(hints, "\n")+"\nor run "+cmp.Or(u.Command, selfcmd.Program+" install")+" in a terminal.", nil)
}

// formOutput is where a form draws. The screen-drawing form must get the terminal itself: wrapped, it does
// not see a terminal, never learns its size and draws nothing until a key arrives. Plain prompts go through
// the colour-stripping writer.
func (u *UI) formOutput() io.Writer {
	if !u.Plain {
		return u.Out
	}
	return u.writer()
}

// writer is the output with colour removed when the profile says the output cannot show it, so a pipe
// never receives an escape code and NO_COLOR is respected.
func (u *UI) writer() io.Writer {
	return colorprofile.NewWriter(u.Out, u.Environ)
}

// Printf writes a line of progress or result to the output. On a terminal each line wraps on word
// boundaries to the terminal's width, the continuation lines indented.
func (u *UI) Printf(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if w := u.termWidth(); w > 0 {
		text = wrapLines(text, w-1, continuationIndent)
	}
	_, _ = fmt.Fprint(u.Out, text)
}

// Decided keeps how a decision nobody was asked about was made ("set by --model"); the plan names it in the
// row of that label.
func (u *UI) Decided(label, _, how string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.decisions == nil {
		u.decisions = map[string]string{}
	}
	u.decisions[label] = how
}

// Notice keeps a note or a warning for the plan, which shows it as a row of its own: nothing is printed outside the
// layout while the questions are asked. An identical row is kept once.
func (u *UI) Notice(label, text string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	row := Row{label, text}
	for _, r := range u.notices {
		if r == row {
			return
		}
	}
	u.notices = append(u.notices, row)
}

// noticeRows are the notes and warnings kept for the plan.
func (u *UI) noticeRows() []Row {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]Row(nil), u.notices...)
}

// how says how the decision of a label was made, or "".
func (u *UI) how(label string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.decisions[label]
}

// continuationIndent is how far the continuation lines of a wrapped message are indented.
const continuationIndent = "  "

// boxMaxWidth is the widest a box is drawn.
const boxMaxWidth = 100

// boxWidth is the one width every box of a run is drawn at: the terminal's, up to boxMaxWidth. Where the
// output is not a terminal (a log) it is 0: each box is as wide as its text, which wraps at boxMaxWidth.
func (u *UI) boxWidth() int {
	return min(u.termWidth(), boxMaxWidth)
}

// Box prints a titled box: rounded and coloured on a terminal, plain ASCII otherwise. Every box of a run
// has the same width, and its lines wrap on word boundaries with the continuation lines indented under
// the text.
func (u *UI) Box(title string, lines ...string) {
	style := lipgloss.NewStyle().Padding(0, 1)
	heading := title
	if u.Styled {
		style = style.Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("63"))
		heading = lipgloss.NewStyle().Bold(true).Render(title)
	} else {
		style = style.Border(lipgloss.ASCIIBorder())
	}
	body := []string{heading, ""}
	if width := u.boxWidth(); width > 0 {
		style = style.Width(width)
		inner := width - style.GetHorizontalFrameSize()
		for _, l := range lines {
			body = append(body, wrapHang(l, inner)...)
		}
	} else {
		for _, l := range lines {
			body = append(body, wrapHang(l, boxMaxWidth-style.GetHorizontalFrameSize())...)
		}
	}
	_, _ = fmt.Fprintln(u.writer(), style.Render(strings.Join(body, "\n")))
}

// wrapLines wraps every line of text to width, the continuation lines starting with extra.
func wrapLines(text string, width int, extra string) string {
	trailing := strings.HasSuffix(text, "\n")
	var out []string
	for _, l := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		out = append(out, wrapHang(l, width, extra)...)
	}
	res := strings.Join(out, "\n")
	if trailing {
		res += "\n"
	}
	return res
}

// wrapHang wraps one line on word boundaries to width. The continuation lines are indented to where the
// line's text starts (after its leading spaces, or after a "Label:" and the spaces that follow it), plus
// extra if given. A word longer than the width stays whole.
func wrapHang(line string, width int, extra ...string) []string {
	if utf8.RuneCountInString(line) <= width || width < 10 {
		return []string{line}
	}
	prefix := hangPrefix(line)
	hang := strings.Repeat(" ", utf8.RuneCountInString(prefix)) + strings.Join(extra, "")
	var out []string
	cur := prefix
	empty := true
	for _, w := range strings.Fields(line[len(prefix):]) {
		if !empty && utf8.RuneCountInString(cur)+1+utf8.RuneCountInString(w) > width {
			out = append(out, cur)
			cur, empty = hang, true
		}
		if !empty {
			cur += " "
		}
		cur += w
		empty = false
	}
	return append(out, cur)
}

// hangPrefix is the start of a line that its continuation lines line up under: its indent, and for a
// "Label:   text" line the label and the spaces after it.
func hangPrefix(line string) string {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	rest := line[indent:]
	if i := strings.Index(rest, ":"); i > 0 && i < 20 {
		j := i + 1
		for j < len(rest) && rest[j] == ' ' {
			j++
		}
		if j >= i+3 { // aligned with two or more spaces, as the summary rows are
			return line[:indent+j]
		}
	}
	return line[:indent]
}

// termWidth is the width of the terminal the output is, or 0 when it is not one.
func (u *UI) termWidth() int {
	if u.width > 0 {
		return u.width
	}
	f, ok := u.Out.(*os.File)
	if !ok {
		return 0
	}
	w, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return 0
	}
	return w
}

// lineReader hands out one line per Read. huh's plain prompts each wrap the input in a buffered
// scanner that reads ahead, so with piped answers the first question would swallow the second's. A
// line at a time keeps each answer for its own question. It also ends an unterminated last line, and
// notes when a Read found no input left.
type lineReader struct {
	r         *bufio.Reader
	empty     bool
	rest      string
	allowBack bool // a line "b" means go back
	back      bool // it was typed
}

func (l *lineReader) Read(p []byte) (int, error) {
	if l.rest == "" {
		line, err := l.r.ReadString('\n')
		if line == "" && err != nil {
			l.empty = true
			return 0, err
		}
		if !strings.HasSuffix(line, "\n") {
			line += "\n"
		}
		if l.allowBack && strings.TrimSpace(line) == plainBack {
			l.back, line = true, "\n" // a bare Enter ends the prompt; the flow then goes back
		}
		l.rest = line
	}
	n := copy(p, l.rest)
	l.rest = l.rest[n:]
	return n, nil
}

// Confirm asks one yes or no question, unless answered says a flag already did. def is what a bare Enter
// means: an uninstall defaults to no. It reports false when the person declines.
func (u *UI) Confirm(id, hint, title string, answered func() bool, def bool) (bool, error) {
	ok := def
	q := Question{ID: id, Hint: hint, Answered: answered,
		Field: func() huh.Field { return huh.NewConfirm().Title(title).Value(&ok) }}
	if err := u.Ask([]Question{q}); err != nil {
		return false, err
	}
	if q.Answered() {
		return true, nil
	}
	return ok, nil
}
