package install

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/kubemoot/kmctl/internal/clierr"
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
	// Command is what to say can be run in a terminal ("kmctl install").
	Command string

	// Now is the clock the elapsed times read (time.Now when nil).
	Now func() time.Time

	lines *lineReader
	mu    sync.Mutex
	cur   *stepState
}

// ErrCancelled is returned when the person ends a question without answering it.
var ErrCancelled = errors.New("cancelled")

// Question is one thing the install can ask. Answered says whether a flag already answered it, so
// the form leaves it out; Hint names the flag that answers it when it cannot be asked.
type Question struct {
	ID       string
	Hint     string
	Answered func() bool
	Field    func() huh.Field
}

// Ask shows one form with every question that no flag answered. With nothing to ask it shows nothing.
func (u *UI) Ask(questions []Question) error {
	var groups []*huh.Group
	var pending []Question
	for _, q := range questions {
		if q.Answered() {
			continue
		}
		pending = append(pending, q)
		groups = append(groups, huh.NewGroup(q.Field()))
	}
	if len(groups) == 0 {
		return nil
	}
	in := u.In
	var lines *lineReader
	if u.Plain {
		// One reader for the whole run: a second question must find the lines the first left unread.
		if u.lines == nil {
			u.lines = &lineReader{r: bufio.NewReader(u.In)}
		}
		lines = u.lines
		lines.empty = false
		in = lines
	}
	form := huh.NewForm(groups...).WithAccessible(u.Plain).WithInput(in).WithOutput(u.formOutput())
	err := form.Run()
	switch {
	case errors.Is(err, huh.ErrUserAborted):
		return ErrCancelled
	case err != nil:
		return err
	case lines != nil && lines.empty:
		return u.missingAnswers(pending)
	}
	return nil
}

// missingAnswers is the refusal when a plain run ran out of input: it names the flag of each question
// it could not ask, so the person (or the CI job) can answer it up front.
func (u *UI) missingAnswers(pending []Question) error {
	hints := make([]string, 0, len(pending))
	for _, q := range pending {
		hints = append(hints, "  "+q.ID+": "+q.Hint)
	}
	return clierr.New("A question needs an answer and none was given (no terminal, or the input ended). Nothing was changed.",
		"Answer it with a flag:\n"+strings.Join(hints, "\n")+"\nor run "+cmp.Or(u.Command, "kmctl install")+" in a terminal.", nil)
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

// Printf writes a line of progress or result to the output.
func (u *UI) Printf(format string, args ...any) {
	_, _ = fmt.Fprintf(u.Out, format, args...)
}

// Box prints a titled box: rounded and coloured on a terminal, plain ASCII otherwise.
func (u *UI) Box(title string, lines ...string) {
	style := lipgloss.NewStyle().Padding(0, 1)
	heading := title
	if u.Styled {
		style = style.Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("63"))
		heading = lipgloss.NewStyle().Bold(true).Render(title)
	} else {
		style = style.Border(lipgloss.ASCIIBorder())
	}
	if w := u.termWidth(); w > 0 {
		style = style.Width(w) // the box wraps to the terminal instead of spilling over its edge
	}
	body := strings.Join(append([]string{heading, ""}, lines...), "\n")
	_, _ = fmt.Fprintln(u.writer(), style.Render(body))
}

// termWidth is the width of the terminal the output is, or 0 when it is not one.
func (u *UI) termWidth() int {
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
	r     *bufio.Reader
	empty bool
	rest  string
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
