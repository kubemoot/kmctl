package install

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmoot/internal/accel"
)

// ModelPick is the model the crew uses, chosen on top of the model server.
type ModelPick struct {
	// Names lists the models to register. The first is the one chosen; the others are models the host
	// server already has, which stay in the cluster's catalog as they always did.
	Names []string
	// Known is the entry of the list the first name matched, nil for a name that was typed.
	Known *KnownModel
	// Unchecked is true for a typed name that is not in the list: kmoot has not checked it for fit.
	Unchecked bool
	// Pull is true when the host Ollama lacks the base model and the install downloads it.
	Pull bool
	// Base is the model Ollama is asked to download and copy; the first of Names is the copy of it that has
	// Context set. Both are empty for a server that is not Ollama on this machine.
	Base string
	// Context is the context window, in tokens, the copy gets (num_ctx) and the Model declares.
	Context int
	// CopyCreate is true when the install creates the copy; false when it exists with the same window.
	CopyCreate bool
	// CopyExisted is true when a copy of that name was there before this install.
	CopyExisted bool
}

// copySuffix names the copy of a model that Kubemoot's context window is set on.
const copySuffix = "-kubemoot"

// The context windows the install gives a model. Kubemoot reaches Ollama through its OpenAI-compatible API,
// which cannot set the window, so Ollama would serve its short default: the install makes a copy with one set.
const (
	contextNoAccelerator = 8192
	contextHalf          = 16384
	contextFull          = 32768
	// contextFullFromGiB is the accelerator memory from which a model with no figures (a typed name) gets the full window.
	contextFullFromGiB = 12
)

// contextWindow is the one rule for the window: none of the accelerator (fitGiB 0) gets 8192; otherwise the
// full window when fits says it fits, else the half window when it does, else 0 (it does not fit). fits says,
// for a window, whether the model runs at it: the figures decide for a listed model, the memory tier for a typed one.
func contextWindow(fitGiB int, fits func(window int) bool) int {
	if fitGiB <= 0 {
		return contextNoAccelerator
	}
	for _, w := range []int{contextFull, contextHalf} {
		if fits(w) {
			return w
		}
	}
	return 0
}

// contextForMemory is the window for a model with no figures, by the accelerator's memory alone.
func contextForMemory(fitGiB int) int {
	return contextWindow(fitGiB, func(w int) bool { return w != contextFull || fitGiB >= contextFullFromGiB })
}

// copyVerb is "configure" (ollama create registers a named variant that holds num_ctx: it adds no weights and
// downloads nothing), or "reconfigure" when a variant of that name exists with another window; ing makes it
// "Configuring" or "Reconfiguring".
func (p ModelPick) copyVerb(ing bool) string {
	switch {
	case p.CopyExisted && ing:
		return "Reconfiguring"
	case p.CopyExisted:
		return "reconfigure"
	case ing:
		return "Configuring"
	}
	return "configure"
}

// PullName is the model the install downloads: the base of the copy, or the model itself.
func (p ModelPick) PullName() string {
	if p.Base != "" {
		return p.Base
	}
	return p.Primary()
}

// Primary is the model the crew uses.
func (p ModelPick) Primary() string {
	if len(p.Names) == 0 {
		return ""
	}
	return p.Names[0]
}

// ContextLength is the context window declared for a model: the list's, else none (the server's own).
func (p ModelPick) contextLength(name string) int {
	if p.Context > 0 && name == p.Primary() {
		return p.Context
	}
	if p.Known != nil && name == p.Primary() {
		return p.Known.ContextLength
	}
	return 0
}

// DownloadText is how big the download is, for the summary.
func (p ModelPick) DownloadText() string {
	switch {
	case !p.Pull:
		return "no download"
	case p.Known != nil:
		return fmt.Sprintf("download about %s GB", trimFloat(p.Known.SizeGB))
	}
	return "download size unknown until it starts"
}

const (
	pickOther  = "other"
	pickKnown  = "known:"
	pickServer = "server:"
)

// moreServersNote is said wherever the model file is named.
const moreServersNote = "More model servers can be added there, and Kubemoot picks one per call."

// modelDescription is the text under the model question: the accelerator once, then the suggestion and the model file.
func (in *Installer) modelDescription(acc accel.Result) string {
	return acc.Line() + "\n" + in.modelFileHint()
}

// modelFileHint is the line under the model menu.
func (in *Installer) modelFileHint() string {
	return "This is a suggestion. You can change the model later in " + in.D.ModelFilePath() + ". " + moreServersNote
}

// chooseModelName picks the model for the chosen server: the CPU model for the in-cluster server, one of
// the models a host OpenAI-compatible server serves, or, for a host Ollama, from the list, the flag or
// a typed name.
func (in *Installer) chooseModelName(ctx context.Context, m ModelChoice, acc accel.Result) (ModelPick, error) {
	switch {
	case m.Host == nil:
		return in.cpuPick()
	case m.Host.Engine == EngineOpenAI:
		return in.servedPick(m.Host)
	}
	pick, err := in.ollamaPick(m.Host, acc)
	if err != nil {
		return pick, err
	}
	return in.withContextCopy(ctx, m.Host, pick, acc), nil
}

// withContextCopy makes the pick the copy of its model that has the context window set, and says whether
// the copy has to be created: it does not when it is there already with the same window.
func (in *Installer) withContextCopy(ctx context.Context, h *HostServer, pick ModelPick, acc accel.Result) ModelPick {
	base := pick.Names[0]
	name := base + copySuffix
	pick.Base, pick.Context = base, contextForMemory(acc.FitGiB())
	if pick.Known != nil {
		// the window this model fits; a listed model that does not fit gets 16k
		pick.Context = cmp.Or(pick.Known.ContextFor(acc.FitGiB()), pick.Known.capWindow(contextHalf))
	}
	if pick.Known != nil {
		var spills bool
		pick.Context, spills = windowForFree(*pick.Known, pick.Context, freeOf(acc))
		if spills {
			in.UI.Notice("Warning", fmt.Sprintf("%s needs about %s GB at the smallest context window (%dk) and %s GB of accelerator memory is free now, so Ollama will spill layers to the CPU (slower). Using it, as you chose.",
				pick.Primary(), trimFloat(pick.Known.Estimate(pick.Context)), pick.Context/1024, trimFloat(freeOf(acc)*gbPerGiB)))
		}
	}
	have, exists := in.D.ollamaNumCtx(ctx, h.URL, name)
	pick.CopyExisted, pick.CopyCreate = exists, !exists || have != pick.Context
	names := []string{name}
	for _, other := range pick.Names[1:] {
		if withTag(other) != withTag(name) {
			names = append(names, other)
		}
	}
	pick.Names = names
	return pick
}

// cpuPick is the model of the CPU server in the cluster: its one model. --model cannot change it.
func (in *Installer) cpuPick() (ModelPick, error) {
	name := in.cpu.Model
	if want := in.O.Model; want != "" && withTag(want) != withTag(name) {
		known, ok := findKnown(in.models, want)
		if !ok || !in.cpu.cpuCapable(known) {
			return ModelPick{}, stop(fmt.Sprintf("--model %s is not a model the small model server in the cluster can run. It runs %s. Nothing was changed.", want, in.cpuModelNames()),
				"Choose one of those, or install Ollama (https://ollama.com/download) and run kubectl kmoot install again to use a larger model.")
		}
		name = known.Ollama
	}
	// the in-cluster Ollama is made with this window (ollamaWithContext), so the Model declares the same one
	known, ok := findKnown(in.models, name)
	if !ok {
		// the release names a CPU model its list has no entry for: no figures, so no estimate, and no empty entry sent
		return ModelPick{Names: []string{name}, Context: contextNoAccelerator}, nil
	}
	return ModelPick{Names: []string{name}, Known: &known, Context: contextNoAccelerator}, nil
}

// cpuModelNames lists the models of the list the CPU server can run, the default first.
func (in *Installer) cpuModelNames() string {
	names := []string{in.cpu.Model}
	for _, m := range in.models {
		if !m.CPU && in.cpu.cpuCapable(m) {
			names = append(names, m.Ollama)
		}
	}
	return strings.Join(names, ", ")
}

// servedPick is the choice on a host OpenAI-compatible server (vLLM): it serves what it was started with,
// so the models are the ones it serves, or only the one --model names.
func (in *Installer) servedPick(h *HostServer) (ModelPick, error) {
	name := in.O.Model
	if name == "" {
		return ModelPick{Names: h.Models}, nil
	}
	for _, served := range h.Models {
		if served == name {
			return ModelPick{Names: []string{name}}, nil
		}
	}
	return ModelPick{}, stop(fmt.Sprintf("--model %s is not served by %s. It serves: %s. Nothing was changed.", name, h.Describe(), strings.Join(h.Models, ", ")),
		"Start the server with that model, or use one it serves.")
}

// ollamaPick is the model question for a host Ollama. A model that will not fit the accelerator is allowed
// when it was named by a flag (with a note), and needs a yes to "Download anyway?" when it was picked.
func (in *Installer) ollamaPick(h *HostServer, acc accel.Result) (ModelPick, error) {
	entries, extras := in.menu(h, acc)
	if name := in.O.Model; name != "" {
		pick := in.resolveName(h, name, true)
		in.noteTooBig(pick, acc)
		in.UI.Decided("Model", pick.Primary(), "set by --model")
		return pick, nil
	}
	rec := recommended(entries, extras)
	if in.O.Yes {
		pick, err := in.pickFromChoice(h, rec, acc)
		if err == nil {
			in.UI.Decided("Model", pick.Primary(), "suggested; set with --model")
		}
		return pick, err
	}
	pick, err := in.askModel(h, entries, extras, rec, acc)
	if err == nil {
		in.noteTooBig(pick, acc)
	}
	return pick, err
}

// askModel shows the model menu and turns the answer into a pick.
func (in *Installer) askModel(h *HostServer, entries []MenuEntry, extras []string, rec string, acc accel.Result) (ModelPick, error) {
	opts := menuOptions(h, entries, extras, rec)
	choice := in.recall(questionModel, rec)
	if optionIndex(opts, choice) == 0 {
		choice = rec // the server changed: its models are not the ones answered before
	}
	q := Question{
		ID: questionModel, Hint: "--model NAME", Default: optionIndex(opts, choice), Note: in.modelDescription(acc),
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewSelect[string]().Title("Which model should the crew use?").Description(in.modelDescription(acc)).
				Options(opts...).Value(&choice)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return ModelPick{}, err
	}
	in.remember(questionModel, choice)
	if choice != pickOther {
		return in.pickFromChoice(h, choice, acc)
	}
	typed, err := in.askTypedName()
	if errors.Is(err, ErrBack) {
		return in.askModel(h, entries, extras, rec, acc) // back from the typed name is the menu again, on "Other"
	}
	if err != nil {
		return ModelPick{}, err
	}
	return in.resolveName(h, typed, true), nil
}

// optionIndex is the 1-based position of the option with value, or 0.
func optionIndex(opts []huh.Option[string], value string) int {
	for i, o := range opts {
		if o.Value == value {
			return i + 1
		}
	}
	return 0
}

// tooBig is the note on a pick from the list that will not fit the accelerator, and whether it is one.
func (p ModelPick) tooBig(acc accel.Result) (string, bool) {
	if p.Known == nil || p.Known.Fits(acc.FitGiB()) {
		return "", false
	}
	return p.Known.FitNote(acc.FitGiB()), true
}

// noteTooBig prints the one warning line for a listed model that will not fit the accelerator, however it was
// chosen (the menu, a typed name or --model): it is allowed, and the install goes on.
func (in *Installer) noteTooBig(p ModelPick, acc accel.Result) {
	if note, big := p.tooBig(acc); big {
		in.UI.Notice("Warning", fmt.Sprintf("%s %s, so Ollama will run part of it on the CPU (slower); `ollama ps` shows the split. "+
			"If detection reads your card's memory wrong (a modded card), declare it with --accelerator-memory GiB. Using it, as you chose.", p.Primary(), note))
	}
}

func (in *Installer) askTypedName() (string, error) {
	var typed string
	defer func(was bool) { in.UI.AllowBack = was }(in.UI.AllowBack)
	in.UI.AllowBack = true // the model menu is always before it
	q := Question{
		ID: "model-name", Hint: "--model NAME",
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewInput().Title("Which model? Type its Ollama name, for example qwen3:14b").Value(&typed).
				Validate(func(s string) error {
					if strings.TrimSpace(s) == "" {
						return fmt.Errorf("type a model name")
					}
					if !validModelName(strings.TrimSpace(s)) {
						return fmt.Errorf("%q is not a model name: use letters, digits, . _ - and / with an optional :tag, and no spaces", strings.TrimSpace(s))
					}
					return nil
				})
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return "", err
	}
	return strings.TrimSpace(typed), nil
}

// menu is the known models in order for the accelerator, and the models the host server has that the list
// does not know.
func (in *Installer) menu(h *HostServer, acc accel.Result) ([]MenuEntry, []string) {
	known := in.models
	entries := MenuFor(known, budgetOf(acc), h.Models)
	var extras []string
	for _, tag := range h.Models {
		if h.Chat(tag) && !strings.HasSuffix(tag, copySuffix) && !slicesContainsTag(known, tag) {
			extras = append(extras, tag)
		}
	}
	// models that can call tools first: a crew's agents use tools
	slices.SortStableFunc(extras, func(a, b string) int { return toolRank(h, a) - toolRank(h, b) })
	return entries, extras
}

func toolRank(h *HostServer, tag string) int {
	if h.CanCallTools(tag) {
		return 0
	}
	return 1
}

func slicesContainsTag(known []KnownModel, tag string) bool {
	for _, k := range known {
		if withTag(k.Ollama) == withTag(tag) {
			return true
		}
	}
	return false
}

// budgetOf is the accelerator memory the menu is matched to: the best device's total and free memory.
func budgetOf(acc accel.Result) Budget {
	b := Budget{TotalGiB: acc.FitGiB()}
	if d, ok := acc.Best(); ok {
		b.FreeGiB = d.FreeGiB
	}
	return b
}

// recommended is the choice that starts selected: the largest model that fits. When only the CPU model
// fits, is not on the server yet, and the server has a model of its own, that one, so nothing is downloaded
// for nothing.
func recommended(entries []MenuEntry, extras []string) string {
	for i, e := range entries {
		if !e.Recommended {
			continue
		}
		if e.Model.CPUOnly() && !e.OnServer && len(extras) > 0 {
			return pickServer + extras[0]
		}
		return pickKnown + fmt.Sprint(i)
	}
	return pickOther
}

func menuOptions(h *HostServer, entries []MenuEntry, extras []string, rec string) []huh.Option[string] {
	var opts []huh.Option[string]
	for i, e := range entries {
		opts = append(opts, huh.NewOption(e.Label(pickKnown+fmt.Sprint(i) == rec), pickKnown+fmt.Sprint(i)))
	}
	for _, tag := range extras {
		opts = append(opts, huh.NewOption(serverLabel(h, tag, pickServer+tag == rec), pickServer+tag))
	}
	return append(opts, huh.NewOption("Other: type a model name", pickOther))
}

// serverLabel is the line for a model the server has that the list does not know.
func serverLabel(h *HostServer, tag string, recommended bool) string {
	notes := []string{"already on your server", "not tested with Kubemoot"}
	if recommended {
		notes = append([]string{"recommended"}, notes...)
	}
	if !h.CanCallTools(tag) {
		notes = append(notes, "cannot call tools")
	}
	return tag + "  " + strings.Join(notes, ", ")
}

// pickFromChoice turns a menu value into a pick.
func (in *Installer) pickFromChoice(h *HostServer, choice string, acc accel.Result) (ModelPick, error) {
	entries, _ := in.menu(h, acc)
	switch {
	case strings.HasPrefix(choice, pickServer):
		return in.resolveName(h, strings.TrimPrefix(choice, pickServer), false), nil
	case strings.HasPrefix(choice, pickKnown):
		var i int
		if _, err := fmt.Sscanf(strings.TrimPrefix(choice, pickKnown), "%d", &i); err == nil && i >= 0 && i < len(entries) {
			return in.resolveName(h, entries[i].Model.Ollama, true), nil
		}
	}
	return ModelPick{}, stop("That model choice is not one of the choices. Nothing was changed.", "Choose again, or pass --model NAME.")
}

// resolveName is the pick for a name given by flag, menu or typing. A name in the list gets its context
// length and size; any other name is accepted as it is, with a word that kmoot has not checked its fit.
func (in *Installer) resolveName(h *HostServer, name string, announce bool) ModelPick {
	name = strings.TrimSpace(name)
	pick := ModelPick{Names: []string{name}}
	if known, ok := findKnown(in.models, name); ok {
		pick.Names[0] = known.Ollama
		pick.Known = &known
	} else {
		pick.Unchecked = announce
		if announce {
			in.UI.Notice("Note", name+" is not in the list of models checked for fit, so kmoot has not checked that it fits your accelerator.")
		}
	}
	pick.Pull = !hasTag(h.Models, pick.Names[0])
	for _, tag := range h.Models {
		if withTag(tag) != withTag(pick.Names[0]) && !strings.HasSuffix(tag, copySuffix) {
			pick.Names = append(pick.Names, tag)
		}
	}
	return pick
}

// detectAccelerator finds the accelerator this machine has (the plan names it), or uses the memory --accelerator-memory gives.
func (in *Installer) detectAccelerator(ctx context.Context) accel.Result {
	if in.O.AcceleratorMemorySet {
		return accel.Override(in.O.AcceleratorMemory)
	}
	return accel.Detect(ctx, in.D.Accel, in.D.GOOS)
}

// freeOf is the accelerator memory free now in GiB, or 0 when it is not known.
func freeOf(acc accel.Result) float64 { return budgetOf(acc).FreeGiB }

// windowForFree lowers the context window chosen against the card's total so the model's estimate fits the
// memory free now: the window if it fits, else 16k, else 8k. It never blocks: when even 8k does not fit it
// returns 8k and spills is true, and Ollama runs part of the model on the CPU. With no free reading
// (freeGiB 0) or for the CPU model the window stays.
func windowForFree(m KnownModel, window int, freeGiB float64) (chosen int, spills bool) {
	if freeGiB <= 0 || m.CPUOnly() || window <= 0 {
		return window, false
	}
	free := freeGiB * gbPerGiB
	for _, w := range []int{window, contextHalf, contextNoAccelerator} {
		if w <= window && m.Estimate(w) <= free {
			return w, false
		}
	}
	return min(window, contextNoAccelerator), true
}
