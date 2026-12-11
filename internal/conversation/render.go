package conversation

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/kubemoot/kmctl/internal/discussion"
)

// Options says how to show one conversation's discussion stream.
type Options struct {
	Mode           Mode
	Crew           string
	Namespace      string
	ConversationID string
	// Flags are the global flags the person passed (" --context X --kubeconfig Y"), repeated in every command printed.
	Flags string
	// Announce prints the conversation ID first, for a turn kmctl just started.
	Announce bool
	// Start is when the turn began; zero means when rendering starts.
	Start time.Time
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Queue, when set, holds where the question waits in the crew's queue; the live view shows it.
	Queue *QueueStatus
	// OnEvent, when set, sees every event as it arrives, before it is shown.
	OnEvent func(discussion.Event)
}

func (o Options) seen(e discussion.Event) {
	if o.OnEvent != nil {
		o.OnEvent(e)
	}
}

func (o Options) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

func (o Options) start() time.Time {
	if o.Start.IsZero() {
		return o.now()
	}
	return o.Start
}

// since is when the turn's clock started: at the ask, or when kmctl attached.
func (o Options) since() string {
	if o.Announce {
		return SinceAsk
	}
	return SinceWatch
}

// summarize is the summary of what t saw, with the commands that fetch its workspace objects.
func (o Options) summarize(t *Tracker) Summary {
	return t.Summarize(o.since()).WithFetchCommands(o.Crew, o.Namespace, o.Flags)
}

// sink writes one output mode: a start, one call per event, and an end.
type sink interface {
	begin() error
	event(t *Tracker, e discussion.Event, c Change, at time.Time) error
	finish(t *Tracker) error
}

// Render reads the discussion stream until a terminal event or its end and writes
// it to w in the mode o asks for.
func Render(w io.Writer, stream io.Reader, o Options) error {
	switch o.Mode {
	case ModeQuiet:
		return runSink(stream, o, quietSink{w: w})
	case ModeJSON:
		return runSink(stream, o, newJSONSink(w, o))
	case ModeFull:
		return runFull(w, stream, o)
	default:
		return runSink(stream, o, &plainSink{w: w, o: o})
	}
}

// StoppedNote is how a turn the person stopped is shown where an answer would be.
const StoppedNote = "Stopped by you. The crew did not answer this turn."

// ErrStopped ends a render whose turn the person stopped: the turn has no answer, so the
// command that showed it does not succeed.
var ErrStopped = errors.New("the turn was stopped before the crew answered")

// ErrAllFailed ends a render whose answer is a failure: every agent that took part reported a
// failure, so the crew has nothing to stand behind. The answer was printed; the command that
// showed it does not succeed (exit code 3).
var ErrAllFailed = errors.New("every agent failed: the answer is a failure, not an answer")

// stoppedErr is the error a finished turn ends with: ErrStopped for a turn the person stopped,
// ErrAllFailed when every agent failed, else nil. An answer with any other signal is a plain
// answer.
func stoppedErr(t *Tracker) error {
	switch {
	case t.Stopped:
		return ErrStopped
	case t.AllFailed():
		return ErrAllFailed
	}
	return nil
}

// quietSink prints only the answer, as soon as it arrives.
type quietSink struct{ w io.Writer }

func (quietSink) begin() error { return nil }

func (q quietSink) event(_ *Tracker, e discussion.Event, _ Change, _ time.Time) error {
	if e.Type != eventSynthesis || e.Stopped() {
		return nil
	}
	_, err := fmt.Fprintln(q.w, e.Content)
	return err
}

func (quietSink) finish(t *Tracker) error { return stoppedErr(t) }

// runSink feeds each event to s as it arrives and finishes once the stream ends.
func runSink(stream io.Reader, o Options, s sink) error {
	t := NewTracker(o.start())
	if err := s.begin(); err != nil {
		return err
	}
	var writeErr error
	parseErr := discussion.ParseSSE(stream, func(e discussion.Event) bool {
		o.seen(e)
		at := o.now()
		writeErr = s.event(t, e, t.Apply(e, at), at)
		return writeErr != nil || discussion.Terminal(e)
	})
	if writeErr != nil {
		return writeErr
	}
	if parseErr != nil {
		return parseErr
	}
	return s.finish(t)
}
