package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/conversation"
	"github.com/kubemoot/kmctl/internal/discussion"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

// newConversationCommand groups the conversation subcommands. The crew's
// discussion gateway is reached through a port-forward to its pod, so it uses the
// active kubeconfig credentials (no direct NATS).
func newConversationCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "conversation",
		Aliases: []string{"conv"},
		Short:   "Ask a crew a question and watch the discussion",
		Long: `Start a turn with a crew and stream the moot's deliberation, or watch an
in-flight conversation. Every namespace with a crew has a Moot, and the Moot has one door
that serves every crew in it: kmoot reaches it at the address the Moot reports
(status.doorAddress) through a port-forward to its pod, as kubectl port-forward does, using
your kubeconfig credentials, and names the crew in each call; that works under any network
policy. The operator creates the Moot when a crew appears in a namespace that declares none;
until it exists kmoot says "the Moot is being created" and sends nothing.

Pass the crew's namespace with -n (the crew and the namespace's Moot live there, e.g.
-n crew-homelab-pilot). You need get on moots.kubemoot.ai there, to find the door.

A namespace whose Moot verifies OIDC sign-ins (spec.door.access.oidc) is asked as the
person who ran "kubectl kmoot login": the saved ID token goes to the door in place of
your kubeconfig's token, and never to Kubernetes. With no saved sign-in kmoot says
to run kubectl kmoot login; it keeps the kubeconfig's token only for a door that also takes
Kubernetes tokens. The order is --token-service-account, then the saved sign-in,
then the kubeconfig's token.

Your kubeconfig's bearer token goes with every request otherwise. The Moot's
spec.door.access says who may ask and keeps each conversation for the caller that
started it; a Moot that does not allow anonymous callers refuses a caller with no verified identity, and a
Moot with allowAnonymous true accepts the call and uses the token only to name the
owner. A crew may narrow who may ask it (spec.discussion.restrictTo) and never widen it.
kubectl kmoot never prints the token.

A kubeconfig that signs in with a client certificate has no bearer token. Name a
ServiceAccount you may create tokens for with --token-service-account
NAMESPACE/NAME and kmoot mints a ten-minute token for it (the Kubernetes audit log
records who asked). An operator reads another caller's conversations with the
get or list permission on crews/conversations and a --reason, which the gateway
audits.

A conversation ID can be shortened to any unique prefix, as with git hashes, when
the door lists conversations ("kubectl kmoot conversation list").`,
		Args: cobra.NoArgs,
	}
	registerCallerFlags(cmd, f)
	cmd.AddCommand(newAskCommand(f), newWatchCommand(f), newConversationListCommand(f), newConversationGetCommand(f), newConversationPlacementsCommand(f), newConversationWorkspaceCommand(f), newConversationArtifactAliasCommand(f), newConversationExportCommand(f), newConversationDeleteCommand(f))
	cmd.AddCommand(newConversationControlCommands(f)...)
	return cmd
}

// registerCallerFlags adds the flags that say who kmoot is at the gateway, to every
// conversation command.
func registerCallerFlags(cmd *cobra.Command, f *client.Factory) {
	pf := cmd.PersistentFlags()
	pf.StringVar(&f.Caller.ServiceAccount, "token-service-account", "",
		"NAMESPACE/NAME of a ServiceAccount to mint a ten-minute token for, when your kubeconfig has no bearer token (client certificate)")
	pf.StringSliceVar(&f.Caller.Audiences, "token-audience", nil,
		"Audience of the minted token, when the namespace Moot declares spec.door.access.tokenAudiences")
	pf.StringVar(&f.Caller.Reason, "reason", "",
		"Why you read another caller's conversation (sent as "+client.HeaderAccessReason+", audited; 1 to 200 characters)")
	registerOIDCFlags(cmd, f)
}

func newAskCommand(f *client.Factory) *cobra.Command {
	var conversationID string
	var sf streamFlags
	cmd := &cobra.Command{
		Use:         "ask CREW MESSAGE",
		Annotations: changesState(),
		Short:       "Start a turn with a crew and stream the discussion",
		Long: `Start a turn with a crew and stream the discussion until the crew answers.

Output modes (-o):
  full   live view: one row per agent with a spinner, its step, the accelerator it
         runs on, and its step durations; then the answer rendered as markdown
  plain  one line per event with the time since the turn began; the answer as raw
         markdown
  json   newline-delimited JSON: a conversation line, one line per event, and a
         final result line with the answer and the summary
  quiet  only the answer (-q is the same as -o quiet)

Exit codes: 0 when the crew answered, 1 for a failure, 2 for a mistake in the command line, and 3
when the answer is a failure because every agent failed (the answer is still printed). A stopped
turn exits 1.

full is the default and falls back to plain when stdout is not a terminal or
NO_COLOR is set. Every mode ends with a summary of how the answer was made and,
as the last line, the command that asks a follow-up in the same conversation.
` + waitingHelp,
		Example: `  kubectl kmoot conversation ask homelab-pilot "what is failing?" -n crew-homelab-pilot
  kubectl kmoot conv ask homelab-pilot "summarize gpu usage" --quiet
  kubectl kmoot conv ask homelab-pilot "list the nodes" -o json --timeout 15m
  kubectl kmoot conv ask homelab-pilot "list the nodes" -o json | jq -c 'select(.type == "result")'
  kubectl kmoot conv ask homelab-pilot "and their memory?" --conversation-id 6733c361-aa0c-4bde-85c6-e143af23b251
  kubectl kmoot conv ask homelab-pilot "and their disks?" --conversation-id 6733c`,
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeCrewArg(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, message := args[0], args[1]
			opts, err := sf.options(cmd, f, crew)
			if err != nil {
				return err
			}
			ctx, cancel := sf.overall(cmd.Context())
			defer cancel()
			noteIfCannotAnswer(ctx, f, cmd.ErrOrStderr(), crew, opts.Namespace)
			rc, stop, err := openGateway(ctx, f, crew, opts.Namespace)
			if err != nil {
				return err
			}
			defer stop()
			conversationID, err = resolveConversation(ctx, rc, crew, conversationID)
			if err != nil {
				return explainGateway(ctx, f, err, crew, opts.Namespace)
			}
			opts.ConversationID, err = discussion.Ask(ctx, rc, crew, message, conversationID)
			if err != nil {
				return explainGateway(ctx, f, err, crew, opts.Namespace)
			}
			opts.Announce = true
			return followStream(ctx, cmd, rc, opts, sf, f)
		},
	}
	cmd.Flags().StringVar(&conversationID, "conversation-id", "", "Continue an existing conversation (its ID or a unique prefix)")
	_ = cmd.RegisterFlagCompletionFunc("conversation-id", func(cmd *cobra.Command, args []string, toComplete string) ([]cobra.Completion, cobra.ShellCompDirective) {
		crew := ""
		if len(args) > 0 {
			crew = args[0]
		}
		return completeConversationIDs(f, cmd, crew, toComplete)
	})
	sf.register(cmd)
	return cmd
}

func newWatchCommand(f *client.Factory) *cobra.Command {
	var sf streamFlags
	cmd := &cobra.Command{
		Use:   "watch CREW CONVERSATION_ID",
		Short: "Live-tail an in-flight conversation",
		Long: `Follow the discussion of a conversation's current turn until the crew answers.
The output modes (-o full|plain|json) are the same as for "kubectl kmoot conversation ask".
` + waitingHelp,
		Example: `  kubectl kmoot conversation watch homelab-pilot 6733c361-aa0c-4bde-85c6-e143af23b251 -n crew-homelab-pilot
  kubectl kmoot conv watch homelab-pilot 6733c -o plain`,
		Args:              cobra.ExactArgs(2),
		ValidArgsFunction: completeCrewThenConversation(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			crew, id := args[0], args[1]
			opts, err := sf.options(cmd, f, crew)
			if err != nil {
				return err
			}
			ctx, cancel := sf.overall(cmd.Context())
			defer cancel()
			rc, stop, err := openGateway(ctx, f, crew, opts.Namespace)
			if err != nil {
				return err
			}
			defer stop()
			opts.ConversationID, err = resolveConversation(ctx, rc, crew, id)
			if err != nil {
				return explainGateway(ctx, f, err, crew, opts.Namespace)
			}
			return followStream(ctx, cmd, rc, opts, sf, f)
		},
	}
	sf.register(cmd)
	return cmd
}

// waitingHelp says how long the streaming commands wait.
const waitingHelp = `
kubectl kmoot waits as long as the crew is working. While anyone on the crew is busy (an
agent triaging or evaluating, waiting for an accelerator, a model loading, the
coordinator synthesizing) the gateway sends activity events; plain shows them as
"busy:" lines, json as type "activity", and full in the header. kmoot stops only
when the crew shows no activity for --idle-timeout (default 5m), or when --timeout
passes, if you set one. It then prints the conversation and thread IDs and the
"kubectl kmoot conversation watch" command that reattaches; the crew may still answer.

If the stream drops before the crew answers (the gateway restarted, a port-forward
broke), kmoot reopens it after the last event it received. When it cannot, it exits
with an error and the same reattach command; it never prints an empty answer.`

// defaultIdleTimeout is how long the crew may show no activity before kmoot stops
// waiting. A gateway that reports activity sends it every 15 seconds while anyone
// works, so the limit is reached only when the crew has stopped. An older gateway
// sends nothing between an agent's signals; the limit covers a cold model load
// followed by a long evaluation there.
const defaultIdleTimeout = 5 * time.Minute

// streamFlags are the flags shared by the commands that stream a discussion.
type streamFlags struct {
	output      string
	quiet       bool
	timeout     time.Duration
	idleTimeout time.Duration
	// after is the idle clock's timer; nil means the wall clock.
	after conversation.AfterFunc
}

func (sf *streamFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&sf.output, "output", "o", string(conversation.ModeFull), conversation.ModeHelp())
	cmd.Flags().BoolVarP(&sf.quiet, "quiet", "q", false, "Print only the final answer (the same as -o quiet)")
	sf.registerWaiting(cmd)
	_ = cmd.RegisterFlagCompletionFunc("output", func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return conversation.ModeNames(), cobra.ShellCompDirectiveNoFileComp
	})
}

// registerWaiting adds the flags that say how long to wait for the crew.
func (sf *streamFlags) registerWaiting(cmd *cobra.Command) {
	cmd.Flags().DurationVar(&sf.idleTimeout, "idle-timeout", defaultIdleTimeout,
		"Stop waiting when the crew shows no activity for this long (0 waits while the stream is open)")
	cmd.Flags().DurationVar(&sf.timeout, "timeout", 0,
		"Overall cap on the wait, for scripts (0, the default, means no cap)")
}

// options resolves the output mode for this command's stdout and starts the
// turn's clock.
func (sf *streamFlags) options(cmd *cobra.Command, f *client.Factory, crew string) (conversation.Options, error) {
	requested, err := sf.requestedOutput(cmd)
	if err != nil {
		return conversation.Options{}, err
	}
	mode, err := conversation.Resolve(requested, conversation.IsTerminal(cmd.OutOrStdout()), os.Getenv)
	if err != nil {
		return conversation.Options{}, err
	}
	return conversation.Options{
		Mode: mode, Crew: crew, Namespace: f.Namespace(), Flags: globalFlags(f), Start: time.Now(),
	}, nil
}

// requestedOutput is the output mode asked for: -q means -o quiet, and -q with
// a different -o is an error rather than a silent choice.
func (sf *streamFlags) requestedOutput(cmd *cobra.Command) (string, error) {
	if !sf.quiet {
		return sf.output, nil
	}
	if cmd.Flags().Changed("output") && !strings.EqualFold(strings.TrimSpace(sf.output), string(conversation.ModeQuiet)) {
		return "", fmt.Errorf("-q is the same as -o quiet and cannot be combined with -o %s", sf.output)
	}
	return string(conversation.ModeQuiet), nil
}

// overall is the command's context, capped by --timeout when it is set.
func (sf *streamFlags) overall(parent context.Context) (context.Context, context.CancelFunc) {
	if sf.timeout > 0 {
		return context.WithTimeout(parent, sf.timeout)
	}
	return context.WithCancel(parent)
}

// followStream opens the conversation's discussion stream and renders it. The idle
// clock ends the stream when the crew shows no activity for --idle-timeout.
func followStream(ctx context.Context, cmd *cobra.Command, rc rest.Interface, opts conversation.Options, sf streamFlags, f *client.Factory) error {
	var polling sync.WaitGroup
	defer polling.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := discussion.StreamResuming(ctx, rc, opts.Crew, opts.ConversationID)
	if err != nil {
		return explainGateway(ctx, f, err, opts.Crew, opts.Namespace)
	}
	defer func() { _ = stream.Close() }()
	w := newStreamWatch(conversation.NewIdleClock(sf.idleTimeout, sf.after, cancel))
	defer w.idle.Stop()
	opts.OnEvent = w.seen
	opts.Queue = &conversation.QueueStatus{}
	polling.Add(1)
	go func() {
		defer polling.Done()
		pollQueue(ctx, rc, opts, w.started, queueNotes(cmd, opts))
	}()
	end := w.endErr(ctx, conversation.Render(cmd.OutOrStdout(), stream, opts), sf.timeout, opts)
	return explainRefusedResume(ctx, f, end, opts)
}

// explainRefusedResume explains an end caused by the gateway refusing to reopen the
// stream (HTTP 401, 403, 404), the way a refusal when the stream first opens is explained.
func explainRefusedResume(ctx context.Context, f *client.Factory, end error, o conversation.Options) error {
	var se *apierrors.StatusError
	if f == nil || !errors.As(end, &se) {
		return end
	}
	return explainGateway(ctx, f, se, o.Crew, o.Namespace)
}

// streamWatch follows a stream's events: it restarts the idle clock and keeps the
// thread ID for the message kmoot prints when it stops waiting.
type streamWatch struct {
	idle *conversation.IdleClock

	// started is closed when the crew first shows activity: the question has left the queue.
	started     chan struct{}
	startedOnce sync.Once

	mu       sync.Mutex
	threadID string
}

func newStreamWatch(idle *conversation.IdleClock) *streamWatch {
	return &streamWatch{idle: idle, started: make(chan struct{})}
}

func (w *streamWatch) seen(e discussion.Event) {
	w.idle.Seen(e)
	if discussion.ShowsCrewActivity(e) {
		w.startedOnce.Do(func() { close(w.started) })
	}
	if e.Type == "thread_found" {
		w.mu.Lock()
		w.threadID = e.ThreadID
		w.mu.Unlock()
	}
}

// endErr explains why kmoot stopped waiting: the crew showed no activity for the
// idle limit, or --timeout passed. Either way the discussion may still finish, so
// the message names the conversation and thread and how to reattach.
func (w *streamWatch) endErr(ctx context.Context, err error, timeout time.Duration, o conversation.Options) error {
	if err == nil || errors.Is(err, conversation.ErrStopped) || errors.Is(err, conversation.ErrAllFailed) {
		return err
	}
	var why string
	switch {
	case w.idle.Fired() && errors.Is(ctx.Err(), context.Canceled):
		why = fmt.Sprintf("the crew showed no activity for %s", w.idle.Limit())
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		why = fmt.Sprintf("stopped waiting after --timeout %s", timeout)
	default:
		return streamCut(err, o)
	}
	w.mu.Lock()
	thread := w.threadID
	w.mu.Unlock()
	return fmt.Errorf("%s; the discussion may still finish.\n%s\nReattach: %s",
		why, idsText(o.ConversationID, thread), conversation.Reattach(o.Crew, o.Namespace, o.ConversationID, o.Flags))
}

// idsText names the conversation and, once known, its thread.
func idsText(conversationID, threadID string) string {
	if threadID == "" {
		return "Conversation " + conversationID
	}
	return "Conversation " + conversationID + ", thread " + threadID
}
