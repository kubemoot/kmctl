package install

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmoot/internal/accel"
	"github.com/kubemoot/kmoot/internal/clierr"
)

// Options are the install's answers given up front (flags). A question a flag answers is not asked.
type Options struct {
	Context       string // --context: install into this existing context
	NewKind       bool   // --new-kind: make a new kind cluster
	KindName      string // --kind-name
	ModelServer   string // --model-server host|cpu
	ModelEndpoint string // --model-endpoint: where this machine reaches the host model server
	// OllamaHost is the OLLAMA_HOST environment variable: the address Ollama itself is told to use, looked at
	// after --model-endpoint.
	OllamaHost string
	Rerun      bool   // --rerun: go on into an install kmoot recorded
	Yes        bool   // --yes: do not ask for confirmation
	Ask        string // --ask: a question to put to the crew at the end (CI); none by default
	Chart      string // --chart: a chart path or OCI reference
	// Version is the Kubemoot release: the chart and its installer manifests together (--version).
	Version string
	// DryRun runs every check, prints the plan and changes nothing (--dry-run).
	DryRun bool
	// Sets and ValuesFiles go to the Kubemoot charts: --set key=value, -f FILE, overlaid left to right.
	Sets        []string
	ValuesFiles []string
	// Manifests is a local manifests directory used in place of the download (--manifests).
	Manifests string
	// The opt-ins, off unless asked and never inferred: where the charts and images live (--source), plain
	// HTTP or an unverified registry (--insecure-registry), and unchecked signatures (--allow-unsigned).
	Source           string
	InsecureRegistry bool
	// RegistryAuth is a Docker config.json holding the credentials of the --source registry (--registry-auth).
	RegistryAuth  string
	AllowUnsigned bool
	// The timeouts, each a flag; zero means its default.
	ReadinessTimeout time.Duration
	DownloadTimeout  time.Duration
	AskTimeout       time.Duration
	// RealCommand is the command line without --dry-run, which a dry run prints as the way to run it for real.
	RealCommand string
	// Mode is the install mode (--mode): demo or production; empty means demo. ModeSet is true when --mode was given.
	Mode    string
	ModeSet bool
	// Model is the model the crew uses (--model); empty means ask, or take the recommended one.
	Model string
	// ModelSet is true when --model was given, even empty: an empty name is a mistake, not "unset".
	ModelSet bool
	// AcceleratorMemory is the accelerator memory in GiB to use instead of detecting it (--accelerator-memory);
	// 0 means CPU only. It counts only when AcceleratorMemorySet.
	AcceleratorMemory    float64
	AcceleratorMemorySet bool
}

// modelNameRe is Ollama's model name syntax: path-like parts of letters, digits, dot, dash and underscore,
// and an optional :tag. It has no spaces.
var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*){0,3}(:[A-Za-z0-9_][A-Za-z0-9._-]*)?$`)

// maxModelName is the longest model name Ollama takes.
const maxModelName = 255

// validModelName says whether name is a model name Ollama would take.
func validModelName(name string) bool {
	return len(name) <= maxModelName && modelNameRe.MatchString(name)
}

// validate refuses a flag that is wrong on its own or that contradicts another, before anything is read.
func (o Options) validate() error {
	if err := o.validateModel(); err != nil {
		return err
	}
	if err := o.validateMode(); err != nil {
		return err
	}
	switch {
	case o.AcceleratorMemorySet && (o.AcceleratorMemory < 0 || math.IsNaN(o.AcceleratorMemory)):
		return stop(fmt.Sprintf("--accelerator-memory %v is not a memory size. Nothing was changed.", o.AcceleratorMemory), "Give the accelerator memory in GiB, such as 12, or 0 for CPU only.")
	case o.Version != "" && o.Manifests != "" && o.Source == "":
		return stop("--version and --manifests exclude each other: the version names a release to download, the manifests directory replaces the download. Nothing was changed.",
			"Use --version to install a release, or --manifests DIR to install from a directory (a release candidate takes both with --source).")
	}
	return nil
}

// validateModel refuses an empty --model, which is a mistake and not "unset", and a name Ollama would not take.
func (o Options) validateModel() error {
	switch {
	case o.ModelServer != "" && o.ModelServer != "host" && o.ModelServer != flagCPU:
		return stop(fmt.Sprintf("--model-server %q is not host or cpu", o.ModelServer), "Use --model-server host or --model-server cpu.")
	case o.ModelEndpoint != "":
		if _, err := ParseServerAddress(o.ModelEndpoint); err != nil {
			return stop("--model-endpoint "+err.Error()+". Nothing was changed.", "Give the address as http://HOST:PORT, or HOST:PORT.")
		}
	}
	return o.validateModelName()
}

// validateModelName refuses an empty --model, which is a mistake and not "unset", and a name Ollama would not take.
func (o Options) validateModelName() error {
	switch {
	case o.ModelSet && strings.TrimSpace(o.Model) == "":
		return stop("--model was given with no model name. Nothing was changed.", "Give a model name such as qwen3:8b, or leave out --model to choose from a list.")
	case o.Model != "" && !validModelName(o.Model):
		return stop(fmt.Sprintf("--model %q is not a model name: a name is letters, digits, . _ - and / with an optional :tag, and has no spaces. Nothing was changed.", o.Model),
			"Use a name such as qwen3:8b (see ollama list).")
	}
	return nil
}

// choicesTitle is the section of the questions: the form of each, or the answer a flag gave.
const choicesTitle = "Your choices"

// Answers of the two question phases.
const (
	choiceKind  = "kind"
	choiceCPU   = "cpu"
	choiceOther = "other"
	prefixCtx   = "ctx:"
	prefixHost  = "host:"
)

// chooseTarget decides where to install: from the flags, or by asking. A kubeconfig with no contexts
// has nothing to choose, so it is a new kind cluster.
func (in *Installer) chooseTarget(_ context.Context) (Target, error) {
	names, current, err := in.D.ContextNames()
	if err != nil {
		return Target{}, clierr.New("cannot read your kubeconfig", "Check KUBECONFIG, or pass --new-kind to make a kind cluster.", err)
	}
	choice, known, err := in.targetFromFlags(names)
	if err != nil {
		return Target{}, err
	}
	how := in.targetHow(names, known)
	if !known && in.O.Yes {
		known = true // --yes takes the suggestion: no menu
	}
	var notes map[string]string
	if !known && len(names) > 0 {
		notes = in.checked.notes
	}
	choice = in.recall("where", choice)
	q := Question{
		ID: "where", Hint: "--context NAME (an existing context) or --new-kind", Note: targetNote(current),
		Default:  cmp.Or(optionIndex(targetOptions(in.O.KindName, names, current, notes), choice), 1),
		Answered: func() bool { return known },
		Field: func() huh.Field {
			return targetSelect(in.O.KindName, names, current, notes, !in.UI.Plain, &choice)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return Target{}, err
	}
	in.remember("where", choice)
	t := Target{New: true, KindName: in.O.KindName, Context: "kind-" + in.O.KindName}
	if ctxName, ok := strings.CutPrefix(choice, prefixCtx); ok {
		t = Target{Context: ctxName}
	}
	if how != "" {
		in.UI.Decided("Where", t.Where(), how)
	}
	return t, nil
}

// Where says in words where the install goes.
func (t Target) Where() string {
	if t.New {
		return "a new kind cluster named " + t.KindName + " (context " + t.Context + ")"
	}
	return "the existing context " + t.Context
}

// targetHow says how the target was decided when nobody was asked, for the line that names the decision;
// it is empty when the person answered the menu (or the kubeconfig has no contexts, which says so itself).
func (in *Installer) targetHow(names []string, known bool) string {
	switch {
	case in.O.Context != "":
		return "set by --context"
	case in.O.NewKind:
		return "set by --new-kind"
	case !known && in.O.Yes && len(names) > 0:
		return "suggested; set with --context or --new-kind"
	}
	return ""
}

// targetFromFlags is the answer the flags give (known), or the default the question starts on.
func (in *Installer) targetFromFlags(names []string) (choice string, known bool, err error) {
	o := in.O
	switch {
	case o.Context != "" && o.NewKind:
		return "", false, stop("--context and --new-kind exclude each other", "Choose one.")
	case o.Context != "" && !hasContext(names, o.Context):
		return "", false, RefuseUnknownContext(o.Context)
	case o.Context != "":
		return prefixCtx + o.Context, true, nil
	case o.NewKind:
		return choiceKind, true, nil
	case len(names) == 0:
		in.UI.Decided("Where", "", "no kube contexts found")
		return choiceKind, true, nil
	}
	return choiceKind, false, nil
}

// manyContexts is the number of contexts from which the menu opens already filtering, so typing narrows
// the list at once; with fewer, "/" starts the filter.
const manyContexts = 8

// targetSelect is the "where" menu: the new kind cluster first (the default), then the contexts that
// can take the install, then those with a note saying why not, with fuzzy filtering of the list (on a
// terminal; the plain prompt numbers the entries).
func targetSelect(kindName string, names []string, current string, notes map[string]string, tui bool, choice *string) huh.Field {
	return huh.NewSelect[string]().Title("Where should Kubemoot be installed?").
		Description(targetNote(current)).
		Options(targetOptions(kindName, names, current, notes)...).
		Filtering(tui && len(names) > manyContexts).Value(choice)
}

// targetNote is the text under the "where" menu: the current context, and that every install can be removed.
func targetNote(current string) string {
	return "Your current kubectl context: " + orNone(current)
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// targetOptions lists the new kind cluster first (the default), then each context by name, with the note of each context after its name, the usable ones first.
// A context that did not answer is left out: the checks above the menu already named it, and nobody can install
// into it. A context with another note stays selectable: picking it gets the install's refusal.
func targetOptions(kindName string, names []string, current string, notes map[string]string) []huh.Option[string] {
	opts := []huh.Option[string]{huh.NewOption(fmt.Sprintf("A new kind cluster named %s (the default)", kindName), choiceKind)}
	for _, n := range sortUsableFirst(names, notes) {
		if noAnswer(notes[n]) {
			continue
		}
		label := "Install into the existing context " + n
		if n == current {
			label += " (your current kubectl context)"
		}
		if note := notes[n]; note != "" {
			label += " - " + note
		}
		opts = append(opts, huh.NewOption(label, prefixCtx+n))
	}
	return opts
}

// ModelChoice is where the models come from: a server found on this machine, or the CPU server the
// install runs in the cluster.
type ModelChoice struct {
	Host *HostServer // nil for the CPU model
	Pick ModelPick   // the model, chosen once the server is
}

// chooseModelServer decides the model server from --model-server, the --yes default, or by asking. A
// decision nobody was asked about is printed as one line.
func (in *Installer) chooseModelServer(ctx context.Context, found []HostServer, mem MemoryReading) (ModelChoice, error) {
	cpuFits := mem.FreeMiB >= in.memoryNeedMiB(true)
	asking := !in.O.Yes && in.O.ModelServer == ""
	if !asking {
		in.noteUnusedAccelerator(found)
		if !cpuFits && cpuOnlyOption(in.O.ModelServer, found) {
			return ModelChoice{}, noRoomForCPU(mem, in.cpu.Model, in.memoryNeedMiB(true))
		}
	}
	if choice, decided, err := in.serverWithoutAsking(found); decided || err != nil {
		return choice, err
	}
	return in.askServer(ctx, found, cpuFits)
}

// serverWithoutAsking is the choice --model-server or --yes (or no room for the CPU model) gives, printed
// as one decision line; decided is false when the person has to be asked.
func (in *Installer) serverWithoutAsking(found []HostServer) (choice ModelChoice, decided bool, err error) {
	if choice, decided, err = in.modelFromFlag(found); decided || err != nil {
		if decided {
			in.UI.Decided("Model server", serverLine(choice), "set by --model-server")
		}
		return choice, decided, err
	}
	if in.O.Yes {
		choice = in.modelFor(defaultPick(found), found)
		in.UI.Decided("Model server", serverLine(choice), "suggested; set with --model-server")
		return choice, true, nil
	}
	return ModelChoice{}, false, nil
}

// noteUnusedAccelerator says so when an accelerator was found and the model will not use it: no model
// server is there, or --model-server cpu asked for the CPU.
func (in *Installer) noteUnusedAccelerator(found []HostServer) {
	switch {
	case in.acc.Kind == accel.None:
	case in.O.ModelServer == flagCPU: // the plan's Accelerator row says it is not used
	case len(found) == 0:
		in.UI.Notice("Note", "No model server (Ollama or an OpenAI-compatible server) answered on this machine, so Kubemoot cannot use the accelerator it found. A server on another port is passed with --model-endpoint, for example http://localhost:11435.")
	}
}

// defaultPick is the first host server found, else the CPU model.
func defaultPick(found []HostServer) string {
	if len(found) > 0 {
		return prefixHost + "0"
	}
	return choiceCPU
}

// cpuOnlyOption is true when the CPU model is the only way forward: asked for, or no host server found.
func cpuOnlyOption(flag string, found []HostServer) bool { return flag == flagCPU || len(found) == 0 }

// modelFromFlag is the choice --model-server gives, when it gives one.
func (in *Installer) modelFromFlag(found []HostServer) (choice ModelChoice, decided bool, err error) {
	switch in.O.ModelServer {
	case "":
		return ModelChoice{}, false, nil
	case flagCPU:
		return ModelChoice{}, true, nil
	case "host":
		if len(found) == 0 {
			return ModelChoice{}, false, stop("--model-server host was given but no Ollama or OpenAI-compatible server answered on this machine.",
				"Start one (ollama serve) or give its address with --model-endpoint URL, or use --model-server cpu.")
		}
		return ModelChoice{Host: &found[0]}, true, nil
	}
	return ModelChoice{}, false, stop(fmt.Sprintf("--model-server %q is not host or cpu", in.O.ModelServer), "Use --model-server host or --model-server cpu.")
}

// modelServerNote is the text under the "which model server" menu: this prompt picks a server, not a model.
const modelServerNote = "Next you choose the model it runs."

// noServerNote is the text under the menu when nothing answered: it says so, and what the choices are.
const noServerNote = "No Ollama or OpenAI-compatible server answered on this machine, at the default addresses or at OLLAMA_HOST. " +
	"If one runs on another machine, choose the address option. Without a server, Kubemoot cannot use an accelerator."

// serverMenuText is the title and the note under the menu; with no server found the note says so.
func serverMenuText(found []HostServer) (title, note string) {
	if len(found) == 0 {
		return "What should the crew's models run on?", noServerNote
	}
	return "Which model server should the crew use?", modelServerNote
}

// modelSelect is the "which model server" menu.
func modelSelect(found []HostServer, cpuFits bool, pick *string) huh.Field {
	title, note := serverMenuText(found)
	return huh.NewSelect[string]().Title(title).Description(note).Options(modelOptions(found, cpuFits)...).Value(pick)
}

// modelOptions are the servers found, then (when none was) the stop to install Ollama, the CPU model when
// it fits, and always the model server at another address.
func modelOptions(found []HostServer, cpuFits bool) []huh.Option[string] {
	var opts []huh.Option[string]
	for i, h := range found {
		opts = append(opts, huh.NewOption(upperFirst(h.Where()), prefixHost+strconv.Itoa(i)))
	}
	if len(found) == 0 {
		opts = append(opts, huh.NewOption("Install Ollama from https://ollama.com/download, then run kubectl kmoot install again (nothing is changed now)", choiceOllama))
	}
	if cpuFits {
		opts = append(opts, huh.NewOption(upperFirst(cpuServerLine), choiceCPU))
	}
	return append(opts, huh.NewOption(otherServerLine, choiceOther))
}

func (in *Installer) modelFor(pick string, found []HostServer) ModelChoice {
	idx, ok := strings.CutPrefix(pick, prefixHost)
	if !ok {
		return ModelChoice{}
	}
	i, _ := strconv.Atoi(idx)
	return ModelChoice{Host: &found[i]}
}

// confirm asks once, before anything changes, unless --yes.
func (in *Installer) confirm(t Target, m ModelChoice) error {
	if in.O.Yes {
		in.UI.Decided("Proceed", "yes", "set by --yes")
		in.UI.Text(sectionIndent, "Confirmed with --yes")
		return nil
	}
	where := "the existing context " + t.Context
	if t.New {
		where = "a new kind cluster named " + t.KindName
	}
	what := "a CPU model"
	if m.Host != nil {
		what = m.Host.Name() + " " + m.Host.Place()
	}
	in.UI.blank()
	ok, err := in.UI.Confirm("proceed", "--yes", "Install Kubemoot into "+where+", with "+what+"?", func() bool { return in.O.Yes }, true)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	in.UI.Text(sectionIndent, "Confirmed: install Kubemoot into "+where)
	return nil
}

// detect looks for a host server, and says what it found.
func (in *Installer) detect(ctx context.Context) []HostServer {
	if in.O.ModelServer == flagCPU {
		return nil // the CPU model was asked for: no server to look for
	}
	found := in.D.DetectHostServers(ctx, in.O.ModelEndpoint, in.O.OllamaHost)
	if len(found) == 0 {
		return nil
	}
	var usable []HostServer
	in.noModels = nil
	for _, h := range found {
		if len(h.Models) == 0 && h.Engine != EngineOllama {
			in.noModels = append(in.noModels, h.Describe())
			continue // a fresh Ollama is fine: the install downloads the model that is chosen
		}
		usable = append(usable, h)
	}
	return usable
}

// noRoomForCPU is the stop when the CPU model does not fit and no host server was found: it says how
// much is free and needed, and points to Ollama on the host as the way in.
func noRoomForCPU(mem MemoryReading, cpuModel string, need int64) error {
	short := shortfall(mem, need).(*clierr.Error)
	return clierr.New(fmt.Sprintf("%s The CPU model needs %s; with a model server on this machine the install needs only %s, and none was found. Nothing was changed.",
		strings.TrimSuffix(short.Message, " Nothing was changed."), gib(need), gib(BaseMemoryMiB)),
		"Install Ollama on this machine (https://ollama.com/download), pull a model (ollama pull "+cpuModel+"), and run kubectl kmoot install again: it finds and uses it. "+short.Hint, nil)
}

// noAnswer is true for the note of a context whose API server did not answer the check.
func noAnswer(note string) bool {
	return note == "not reachable" || strings.HasPrefix(note, "did not answer")
}
