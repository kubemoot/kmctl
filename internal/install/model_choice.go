package install

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"charm.land/huh/v2"
	"github.com/kubemoot/kmctl/internal/accel"
)

// ModelPick is the model the crew uses, chosen on top of the model server.
type ModelPick struct {
	// Names lists the models to register. The first is the one chosen; the others are models the host
	// server already has, which stay in the cluster's catalog as they always did.
	Names []string
	// Known is the entry of the list the first name matched, nil for a name that was typed.
	Known *KnownModel
	// Unchecked is true for a typed name that is not in the list: kmctl has not checked it for fit.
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

// The context window of the copy, by accelerator memory: Kubemoot reaches Ollama through its
// OpenAI-compatible API, which cannot set the window, so Ollama would serve its short default.
const (
	contextNoAccelerator = 8192
	contextSmall         = 16384
	contextLarge         = 32768
	contextLargeFromGiB  = 12
)

// contextForMemory is the context window for an accelerator of fitGiB; 0 is CPU only.
func contextForMemory(fitGiB int) int {
	switch {
	case fitGiB <= 0:
		return contextNoAccelerator
	case fitGiB < contextLargeFromGiB:
		return contextSmall
	}
	return contextLarge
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

// modelFileHint is the line under the model menu.
func (in *Installer) modelFileHint() string {
	return "This is a suggestion. You can change the model later in " + in.D.ModelFilePath() + "."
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
	if name := in.O.Model; name != "" && name != CPUModel {
		return ModelPick{}, stop(fmt.Sprintf("--model %s needs a model server on this machine: the small model server in the cluster runs only %s. Nothing was changed.", name, CPUModel),
			"Install Ollama (https://ollama.com/download) and run kmctl install again, or leave out --model.")
	}
	known, _ := findKnown(KnownModels(), CPUModel)
	return ModelPick{Names: []string{CPUModel}, Known: &known}, nil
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

// ollamaPick is the model question for a host Ollama.
func (in *Installer) ollamaPick(h *HostServer, acc accel.Result) (ModelPick, error) {
	entries, extras := in.menu(h, acc)
	if name := in.O.Model; name != "" {
		return in.resolveName(h, name, acc, true), nil
	}
	rec := recommended(entries, extras)
	if in.O.Yes {
		in.printMenu(h, entries, extras, rec)
		return in.pickFromChoice(h, rec, acc)
	}
	choice := rec
	q := Question{
		ID: "model", Hint: "--model NAME",
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewSelect[string]().Title("Which model should the crew use?").Description(in.modelFileHint()).
				Options(menuOptions(h, entries, extras, rec)...).Value(&choice)
		},
	}
	if err := in.UI.Ask([]Question{q}); err != nil {
		return ModelPick{}, err
	}
	if choice == pickOther {
		typed, err := in.askTypedName()
		if err != nil {
			return ModelPick{}, err
		}
		return in.resolveName(h, typed, acc, true), nil
	}
	return in.pickFromChoice(h, choice, acc)
}

func (in *Installer) askTypedName() (string, error) {
	var typed string
	q := Question{
		ID: "model-name", Hint: "--model NAME",
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewInput().Title("Which model? Type its Ollama name, for example qwen3:14b").Value(&typed).
				Validate(func(s string) error {
					if strings.TrimSpace(s) == "" {
						return fmt.Errorf("type a model name")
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
	known := KnownModels()
	entries := Menu(known, acc.FitGiB(), h.Models)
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
	notes := []string{"already on your server", "not checked with a Kubemoot crew"}
	if recommended {
		notes = append([]string{"recommended"}, notes...)
	}
	if !h.CanCallTools(tag) {
		notes = append(notes, "cannot call tools")
	}
	return tag + "  " + strings.Join(notes, ", ")
}

// printMenu shows the choices when nobody is asked (--yes or --plain), so the log says what was picked.
func (in *Installer) printMenu(h *HostServer, entries []MenuEntry, extras []string, rec string) {
	in.UI.Printf("Which model should the crew use?\n")
	for _, o := range menuOptions(h, entries, extras, rec) {
		mark := "  "
		if o.Value == rec {
			mark = "> "
		}
		in.UI.Printf("  %s%s\n", mark, o.Key)
	}
	in.UI.Printf("%s Choose another with --model NAME.\n", in.modelFileHint())
}

// pickFromChoice turns a menu value into a pick.
func (in *Installer) pickFromChoice(h *HostServer, choice string, acc accel.Result) (ModelPick, error) {
	entries, _ := in.menu(h, acc)
	switch {
	case strings.HasPrefix(choice, pickServer):
		return in.resolveName(h, strings.TrimPrefix(choice, pickServer), acc, false), nil
	case strings.HasPrefix(choice, pickKnown):
		var i int
		if _, err := fmt.Sscanf(strings.TrimPrefix(choice, pickKnown), "%d", &i); err == nil && i >= 0 && i < len(entries) {
			return in.resolveName(h, entries[i].Model.Ollama, acc, true), nil
		}
	}
	return ModelPick{}, stop("That model choice is not one of the choices. Nothing was changed.", "Choose again, or pass --model NAME.")
}

// resolveName is the pick for a name given by flag, menu or typing. A name in the list gets its context
// length and size; any other name is accepted as it is, with a word that kmctl has not checked its fit.
func (in *Installer) resolveName(h *HostServer, name string, acc accel.Result, announce bool) ModelPick {
	name = strings.TrimSpace(name)
	pick := ModelPick{Names: []string{name}}
	if known, ok := findKnown(KnownModels(), name); ok {
		pick.Names[0] = known.Ollama
		pick.Known = &known
		if announce && !known.Fits(acc.FitGiB()) {
			in.UI.Printf("Note: %s needs %d GB and the accelerator memory is %d GB, so it may not fit.\n", known.Ollama, known.MinGiB, acc.FitGiB())
		}
	} else {
		pick.Unchecked = announce
		if announce {
			in.UI.Printf("%s is not in the list of models checked for fit, so kmctl has not checked that it fits your accelerator.\n", name)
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

// detectAccelerator says what accelerator this machine has, or uses the memory --accelerator-memory gives.
func (in *Installer) detectAccelerator(ctx context.Context) accel.Result {
	if in.O.AcceleratorMemorySet {
		res := accel.Override(in.O.AcceleratorMemory)
		if res.FitGiB() == 0 {
			in.UI.Printf("Using CPU only, as --accelerator-memory 0 asks.\n")
		} else {
			in.UI.Printf("Using %d GB of accelerator memory, as --accelerator-memory asks.\n", res.FitGiB())
		}
		return res
	}
	res := accel.Detect(ctx, in.D.Accel, in.D.GOOS)
	in.UI.Printf("%s\n", res.Describe())
	return res
}
