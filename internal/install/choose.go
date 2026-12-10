package install

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmctl/internal/accel"
	"github.com/kubemoot/kmctl/internal/clierr"
)

// Options are the install's answers given up front (flags). A question a flag answers is not asked.
type Options struct {
	Context       string // --context: install into this existing context
	NewKind       bool   // --new-kind: make a new kind cluster
	KindName      string // --kind-name
	ModelServer   string // --model-server host|cpu
	ModelEndpoint string // --model-endpoint: where this machine reaches the host model server
	Rerun         bool   // --rerun: go on into an install kmctl recorded
	Yes           bool   // --yes: do not ask for confirmation
	NoAsk         bool   // --no-ask: do not ask the crew a question at the end
	Chart         string // --chart: a chart path or OCI reference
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
	AllowUnsigned    bool
	// The timeouts, each a flag; zero means its default.
	ReadinessTimeout time.Duration
	DownloadTimeout  time.Duration
	AskTimeout       time.Duration
	// Model is the model the crew uses (--model); empty means ask, or take the recommended one.
	Model string
	// AcceleratorMemory is the accelerator memory in GiB to use instead of detecting it (--accelerator-memory);
	// 0 means CPU only. It counts only when AcceleratorMemorySet.
	AcceleratorMemory    float64
	AcceleratorMemorySet bool
}

// Answers of the two question phases.
const (
	choiceKind = "kind"
	choiceCPU  = "cpu"
	prefixCtx  = "ctx:"
	prefixHost = "host:"
)

// chooseTarget decides where to install: from the flags, or by asking. A kubeconfig with no contexts
// has nothing to choose, so it is a new kind cluster.
func (in *Installer) chooseTarget(ctx context.Context) (Target, error) {
	names, current, err := in.D.ContextNames()
	if err != nil {
		return Target{}, clierr.New("cannot read your kubeconfig", "Check KUBECONFIG, or pass --new-kind to make a kind cluster.", err)
	}
	choice, known, err := in.targetFromFlags(names)
	if err != nil {
		return Target{}, err
	}
	var notes map[string]string
	if !known && len(names) > 0 {
		notes = in.checkContexts(ctx, names)
	}
	q := Question{
		ID: "where", Hint: "--context NAME (an existing context) or --new-kind",
		Answered: func() bool { return known },
		Field: func() huh.Field {
			return targetSelect(in.O.KindName, names, current, notes, !in.UI.Plain, &choice)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return Target{}, err
	}
	if ctxName, ok := strings.CutPrefix(choice, prefixCtx); ok {
		return Target{Context: ctxName}, nil
	}
	return Target{New: true, KindName: in.O.KindName, Context: "kind-" + in.O.KindName}, nil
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
		in.UI.Printf("No kube contexts found: using a new kind cluster named %s.\n", o.KindName)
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
		Description("Current context: " + orNone(current)).
		Options(targetOptions(kindName, names, current, notes)...).
		Filtering(tui && len(names) > manyContexts).Value(choice)
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// targetOptions lists the new kind cluster first (the default), then each context by name, with the note of each context after its name, the usable ones first.
// A context with a note stays selectable: picking it gets the install's refusal.
func targetOptions(kindName string, names []string, current string, notes map[string]string) []huh.Option[string] {
	opts := []huh.Option[string]{huh.NewOption(fmt.Sprintf("A new kind cluster named %s (the default; deleted again by kmctl uninstall)", kindName), choiceKind)}
	for _, n := range sortUsableFirst(names, notes) {
		label := "Install into the existing context " + n
		if n == current {
			label += " (current)"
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

// chooseModelServer decides the model server from --model-server, the --yes default, or by asking.
func (in *Installer) chooseModelServer(found []HostServer, mem MemoryReading) (ModelChoice, error) {
	cpuFits := mem.FreeMiB >= MemoryNeedMiB(true)
	in.noteUnusedAccelerator(found)
	if !cpuFits && cpuOnlyOption(in.O.ModelServer, found) {
		return ModelChoice{}, noRoomForCPU(mem)
	}
	if choice, decided, err := in.modelFromFlag(found); decided || err != nil {
		return choice, err
	}
	if in.O.Yes || (!cpuFits && len(found) == 1) {
		return in.modelFor(defaultPick(found), found), nil
	}
	if len(found) == 0 {
		return in.askNoServer()
	}
	pick := defaultPick(found)
	q := Question{
		ID: "model-server", Hint: "--model-server host|cpu",
		Answered: func() bool { return false },
		Field:    func() huh.Field { return modelSelect(found, cpuFits, &pick) },
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return ModelChoice{}, err
	}
	return in.modelFor(pick, found), nil
}

// noteUnusedAccelerator says so when an accelerator was found and no model server is there to use it.
func (in *Installer) noteUnusedAccelerator(found []HostServer) {
	if len(found) == 0 && in.acc.Kind != accel.None {
		in.UI.Printf("No model server (Ollama or an OpenAI-compatible server) answered on this machine, so Kubemoot cannot use the accelerator it found.\n")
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
func cpuOnlyOption(flag string, found []HostServer) bool { return flag == "cpu" || len(found) == 0 }

// modelFromFlag is the choice --model-server gives, when it gives one.
func (in *Installer) modelFromFlag(found []HostServer) (choice ModelChoice, decided bool, err error) {
	switch in.O.ModelServer {
	case "":
		return ModelChoice{}, false, nil
	case "cpu":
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

// modelSelect is the "which model server" menu.
func modelSelect(found []HostServer, cpuFits bool, pick *string) huh.Field {
	return huh.NewSelect[string]().Title("Which model server should the crew use?").
		Options(modelOptions(found, cpuFits)...).Value(pick)
}

func modelOptions(found []HostServer, cpuFits bool) []huh.Option[string] {
	var opts []huh.Option[string]
	for i, h := range found {
		opts = append(opts, huh.NewOption("Use "+h.Describe()+" on this machine", prefixHost+strconv.Itoa(i)))
	}
	if !cpuFits {
		return opts
	}
	return append(opts, huh.NewOption("Run a small model on the CPU in the cluster (answers will be slow)", choiceCPU))
}

// askNoServer is the question when no server was found. With an accelerator on the machine the choice is to
// install Ollama first or to run the CPU model; with none it is the CPU model alone.
func (in *Installer) askNoServer() (ModelChoice, error) {
	if in.acc.Kind == accel.None {
		return in.askCPUOnly()
	}
	pick := "ollama"
	q := Question{
		ID: "model-server", Hint: "--model-server cpu (or --yes)",
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewSelect[string]().Title("What should the crew's models run on?").Options(
				huh.NewOption("Install Ollama from https://ollama.com/download, then run kmctl install again (nothing is changed now)", "ollama"),
				huh.NewOption("Run a small model on the CPU in the cluster (slow: the accelerator is not used)", choiceCPU),
			).Value(&pick)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return ModelChoice{}, err
	}
	if pick == "ollama" {
		return ModelChoice{}, stop("Nothing was changed. Install Ollama, then run kmctl install again.",
			"Download Ollama from https://ollama.com/download, start it, and run kmctl install again: it finds Ollama and uses your accelerator.")
	}
	return ModelChoice{}, nil
}

// askCPUOnly is the question when no server was found: the CPU model, with a warning.
func (in *Installer) askCPUOnly() (ModelChoice, error) {
	use := true
	q := Question{
		ID: "model-server", Hint: "--model-server cpu (or --yes)",
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewConfirm().
				Title("No Ollama or OpenAI-compatible server was found on this machine. Run a small model on the CPU in the cluster instead? Answers will be slow.").
				Value(&use)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return ModelChoice{}, err
	}
	if !use {
		return ModelChoice{}, stop("Nothing was changed: there is no model server to use.",
			"Start Ollama (ollama serve) or a vLLM server and run kmctl install again, or use --model-server cpu.")
	}
	return ModelChoice{}, nil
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
	where := "the existing context " + t.Context
	if t.New {
		where = "a new kind cluster named " + t.KindName
	}
	what := "a CPU model"
	if m.Host != nil {
		what = m.Host.Label + " on this machine"
	}
	ok, err := in.UI.Confirm("proceed", "--yes", "Install Kubemoot into "+where+", with "+what+"?", func() bool { return in.O.Yes }, true)
	if err != nil {
		return err
	}
	if !ok {
		return ErrCancelled
	}
	return nil
}

// detect looks for a host server, and says what it found.
func (in *Installer) detect(ctx context.Context) []HostServer {
	found := in.D.DetectHostServers(ctx, in.O.ModelEndpoint)
	if len(found) == 0 {
		return nil
	}
	var usable []HostServer
	lines := make([]string, 0, len(found))
	for _, h := range found {
		if len(h.Models) == 0 && h.Engine == EngineOllama {
			// a fresh Ollama is fine: the install downloads the model that is chosen
			usable = append(usable, h)
			lines = append(lines, h.Describe(), "  no models yet: the install downloads the one you choose")
			continue
		}
		if len(h.Models) == 0 {
			in.UI.Printf("Found %s, but it serves no models: start it with one first.\n", h.Describe())
			continue
		}
		usable = append(usable, h)
		lines = append(lines, h.Describe(), "  models: "+strings.Join(h.Models, ", "))
	}
	if len(usable) > 0 {
		in.UI.Box("Found a model server on this machine", lines...)
	}
	return usable
}

// noRoomForCPU is the stop when the CPU model does not fit and no host server was found: it says how
// much is free and needed, and points to Ollama on the host as the way in.
func noRoomForCPU(mem MemoryReading) error {
	need := MemoryNeedMiB(true)
	short := shortfall(mem, need).(*clierr.Error)
	return clierr.New(fmt.Sprintf("%s The CPU model needs %s; with a model server on this machine the install needs only %s, and none was found. Nothing was changed.",
		strings.TrimSuffix(short.Message, " Nothing was changed."), gib(need), gib(BaseMemoryMiB)),
		"Install Ollama on this machine (https://ollama.com/download), pull a model (ollama pull qwen2.5:1.5b), and run kmctl install again: it finds and uses it. "+short.Hint, nil)
}
