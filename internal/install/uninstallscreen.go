package install

import (
	"context"
	"fmt"
	"strings"

	"github.com/kubemoot/kmctl/internal/selfcmd"
	"github.com/kubemoot/kmctl/internal/version"
)

// The uninstall speaks in the install's layout: a title rule, "What the uninstall will do" with a row for each kind
// of thing removed, "Removing" as a trail of steps, and "Next steps". The plan's action names stay in the code and
// the tests; none is printed.

const (
	groupCrew          = "crew"
	groupModels        = "models"
	groupNamespaces    = "namespaces"
	groupKubemoot      = "kubemoot"
	wordDelete         = "delete"
	verbKeepFile       = "keep-file"
	verbDeleteCrew     = "delete-crew"
	verbDeleteModel    = "delete-model"
	verbDeleteServer   = "delete-modelserver"
	verbUninstallRel   = "uninstall-release"
	verbDeleteManifest = "delete-manifest"
	verbDeleteSecret   = "delete-secret"
	verbDeleteCRDs     = "delete-crds"
	verbDeleteNS       = "delete-namespace"
)

// uninstallTitle opens the screen: the title rule and what the uninstall does, for the context.
func (u *Uninstaller) title(contextName string) {
	u.UI.Title("Kubemoot Uninstaller", "kmoot "+version.Version, "Removes what kubectl kmoot install added to "+contextName+".")
}

// releaseWords are the plain names of the Helm releases the install makes: short, and long.
var releaseWords = map[string][2]string{
	"kubemoot-operator": {"Kubemoot", "the operator"},
	"nats":              {"the message bus", "the message bus (NATS)"},
	"cnpg":              {"the document store", "the document store (CloudNativePG)"},
}

// releaseNames are the plain names of the releases in the plan; wordsIndex 0 is the short form, 1 the long one.
func releaseNames(plan []Action, wordsIndex int) []string {
	var out []string
	for _, a := range plan {
		if a.Verb != verbUninstallRel {
			continue
		}
		if w, ok := releaseWords[a.Args[0]]; ok {
			out = append(out, w[wordsIndex])
		} else {
			out = append(out, a.Args[0])
		}
	}
	return out
}

// joinWords is "a, b and c".
func joinWords(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// countOf is "the model", "the 2 models".
func countOf(n int, noun string) string {
	if n == 1 {
		return "the " + noun
	}
	return fmt.Sprintf("the %d %ss", n, noun)
}

// planFacts are what the plan removes, gathered by kind.
type planFacts struct {
	cluster                                  string
	moots, models, servers, copies           []string
	namespaces, definitions, ollamaInCluster bool
	keepFile                                 string
}

// gather says how each verb of the plan adds to the facts.
var gather = map[string]func(f *planFacts, a Action){
	verbDeleteKindCluster: func(f *planFacts, a Action) { f.cluster = a.Args[0] },
	verbDeleteMoot:        func(f *planFacts, a Action) { f.moots = append(f.moots, a.Args[0]) },
	verbDeleteModel:       func(f *planFacts, a Action) { f.models = append(f.models, a.Args[0]) },
	verbDeleteServer:      func(f *planFacts, a Action) { f.servers = append(f.servers, a.Args[0]) },
	verbDeleteOllama:      func(f *planFacts, a Action) { f.copies = append(f.copies, a.Args[0]) },
	verbDeleteNS:          func(f *planFacts, _ Action) { f.namespaces = true },
	verbDeleteCRDs:        func(f *planFacts, _ Action) { f.definitions = true },
	verbDeleteManifest:    func(f *planFacts, _ Action) { f.ollamaInCluster = true },
	verbKeepFile:          func(f *planFacts, a Action) { f.keepFile = a.Args[0] },
}

// factsOf gathers the plan's actions.
func factsOf(plan []Action) planFacts {
	var f planFacts
	for _, a := range plan {
		if add, ok := gather[a.Verb]; ok {
			add(&f, a)
		}
	}
	return f
}

// textIf is text when there is something to say, else "".
func textIf(ok bool, text string) string {
	if ok {
		return text
	}
	return ""
}

// planRows turn the plan into rows of plain words, one for each kind of thing, in the order it is removed. The record
// decides what is kept: a part the install did not make is not in it, so it is not in the plan, and a Keeps row says so.
func planRows(plan []Action, rec *Record) []Row {
	f := factsOf(plan)
	names := releaseNames(plan, 1)
	candidates := []Row{
		{"Cluster", textIf(f.cluster != "", warnMark+"delete the kind cluster "+f.cluster+", and everything in it, including anything added since the install")},
		{"Crew", textIf(len(f.moots) > 0, "the starter crew "+joinWords(f.moots)+" and its Moot")},
		{"Models", textIf(len(f.models)+len(f.servers) > 0, modelsText(f.models, f.servers))},
	}
	for _, c := range f.copies {
		candidates = append(candidates, Row{"Ollama", "remove " + c + "; the model it was made from stays"})
	}
	candidates = append(candidates,
		Row{"Kubemoot", textIf(len(names) > 0 || f.namespaces || f.definitions, kubemootText(names, f.definitions, f.namespaces))},
		Row{"Model server", textIf(f.ollamaInCluster, "remove Ollama from the cluster")},
		Row{"Keeps", textIf(f.cluster == "", keptParts(rec))},
		Row{"Model file", textIf(f.keepFile != "", "keep "+f.keepFile+" (yours to delete)")},
		Row{"Record", "forget the install record"})
	rows := candidates[:0]
	for _, r := range candidates {
		if r.Value != "" {
			rows = append(rows, r)
		}
	}
	return rows
}

// modelsText is "the 2 models and the model server from your model file".
func modelsText(models, servers []string) string {
	var parts []string
	if len(models) > 0 {
		parts = append(parts, countOf(len(models), "model"))
	}
	if len(servers) > 0 {
		parts = append(parts, "the model server")
	}
	return joinWords(parts) + " from your model file"
}

// kubemootText is "the operator, the message bus (NATS) and the document store (CloudNativePG), with their
// definitions and namespaces".
func kubemootText(names []string, definitions, namespaces bool) string {
	var with []string
	if definitions {
		with = append(with, "definitions")
	}
	if namespaces {
		with = append(with, groupNamespaces)
	}
	text := joinWords(names)
	if len(with) == 0 {
		return text
	}
	if text == "" {
		return "the " + joinWords(with) + " the install made"
	}
	return text + ", with their " + joinWords(with)
}

// keptParts names the parts of Kubemoot's stack that the plan does not remove because the record does not hold them:
// the install did not make them, so it leaves them alone. A plan that deletes the whole cluster keeps nothing.
func keptParts(rec *Record) string {
	if rec == nil || rec.Get(keyClusterCreated) == recordTrue {
		return ""
	}
	var kept []string
	for _, rel := range []string{"kubemoot-operator/" + operatorNS, "nats/" + natsNS, "cnpg/" + cnpgNS} {
		if !rec.Has(keyRelease, rel) {
			name, _, _ := strings.Cut(rel, "/")
			kept = append(kept, releaseWords[name][1])
		}
	}
	if len(kept) == 0 {
		return ""
	}
	return joinWords(kept) + ": the install did not make it, so it stays"
}

// removeWords say what a line of the plan does while it runs, in a few plain words.
var removeWords = map[string]func(a Action) string{
	verbDeleteKindCluster: func(a Action) string { return "Deleting the kind cluster " + a.Args[0] },
	verbDeleteCrew:        func(a Action) string { return "Removing the crew in " + a.Args[0] },
	verbDeleteMoot:        func(a Action) string { return "Removing the Moot " + a.Args[0] },
	verbDeleteModel:       func(a Action) string { return "Removing the model " + a.Args[0] },
	verbDeleteServer:      func(a Action) string { return "Removing the model server " + a.Args[0] },
	verbDeleteOllama:      func(a Action) string { return "Removing " + a.Args[0] + " from Ollama" },
	verbUninstallRel:      func(a Action) string { return "Uninstalling " + a.Args[0] },
	verbDeleteManifest:    func(Action) string { return "Removing Ollama from the cluster" },
	verbDeleteSecret:      func(a Action) string { return "Removing the secret " + a.Args[1] },
	verbDeleteCRDs:        func(a Action) string { return "Removing the " + a.Args[0] + " custom resource definitions" },
	verbDeleteNS:          func(a Action) string { return "Deleting the namespace " + a.Args[0] },
	verbForgetRecord:      func(Action) string { return "Forgetting the install record" },
}

// stepLabel is the words of one step of the trail.
func stepLabel(a Action) string {
	if words, ok := removeWords[a.Verb]; ok {
		return words(a)
	}
	return a.Verb
}

// stepGroup is one line of the trail: a group of the plan's actions that read as one thing to the person.
type stepGroup struct {
	label   string
	actions []Action
}

// groupOf names the group an action belongs to: "" for an action that is its own step.
func groupOf(a Action) string {
	switch a.Verb {
	case verbDeleteCrew, verbDeleteMoot:
		return groupCrew
	case verbDeleteModel, verbDeleteServer:
		return groupModels
	case verbUninstallRel, verbDeleteManifest, verbDeleteSecret, verbDeleteCRDs:
		return groupKubemoot
	case verbDeleteNS:
		return groupNamespaces
	}
	return ""
}

// groupLabels are the words of the grouped steps.
var groupLabels = map[string]string{
	groupCrew:       "Removing the starter crew and its Moot",
	groupModels:     "Removing the models and the model server",
	groupNamespaces: "Deleting Kubemoot's namespaces",
}

// stepGroups gather the plan's actions into the steps of the trail, in order. The model file is kept, so it is no step.
func stepGroups(plan []Action) []stepGroup {
	var groups []stepGroup
	index := map[string]int{}
	for _, a := range plan {
		if a.Verb == verbKeepFile {
			continue
		}
		name := groupOf(a)
		if name == "" {
			groups = append(groups, stepGroup{label: stepLabel(a), actions: []Action{a}})
			continue
		}
		i, ok := index[name]
		if !ok {
			label := groupLabels[name]
			if name == groupKubemoot {
				label = "Uninstalling " + cmpOr(joinWords(releaseNames(plan, 0)), "Kubemoot's parts")
			}
			groups = append(groups, stepGroup{label: label})
			i = len(groups) - 1
			index[name] = i
		}
		groups[i].actions = append(groups[i].actions, a)
	}
	return groups
}

// removing runs the plan as a trail of steps, then says what to do next. The live detail names the object being
// removed; a failure names the object that failed.
func (u *Uninstaller) removing(ctx context.Context, r Runner, rec *Record, plan []Action) error {
	groups := stepGroups(plan)
	u.UI.Words("Removed", "Uninstall stopped")
	start := u.D.Now()
	u.UI.heading("Removing")
	u.UI.TrailOpen("Kubemoot from " + rec.Get(keyContext))
	for i, g := range groups {
		if err := u.UI.Step(ctx, i+1, len(groups), g.label, func(ctx context.Context) error { return u.removeGroup(ctx, r, rec, g) }); err != nil {
			return fmt.Errorf("%s: %w", g.label, err)
		}
	}
	u.UI.TrailClose(u.D.Now().Sub(start))
	if u.hookNote != "" {
		u.UI.Section("Cleanup hook", Row{"Note", u.hookNote})
	}
	u.nextSteps(plan)
	return nil
}

// removeGroup runs the actions of one step, with the object being removed as the live detail.
func (u *Uninstaller) removeGroup(ctx context.Context, r Runner, rec *Record, g stepGroup) error {
	for _, a := range g.actions {
		label := stepLabel(a)
		u.UI.Detail(strings.ToLower(label[:1]) + label[1:])
		if err := u.apply(ctx, r, rec, a); err != nil {
			return fmt.Errorf("%s: %w%s", label, err, u.timeoutHint(err))
		}
	}
	return nil
}

// cmpOr is the first of two strings that is not empty.
func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// nextSteps say how to install again and how to delete what the uninstall left, as commands for this shell. They
// are printed, never run.
func (u *Uninstaller) nextSteps(plan []Action) {
	u.UI.heading("Next steps")
	n := 1
	u.UI.NextStep(n, "Install again.", u.D.Self()+" install")
	for _, a := range plan {
		if a.Verb == verbKeepFile {
			n++
			u.UI.NextStep(n, "Delete the model file when you no longer need it.", removeFileCommand(u.D.GOOS, a.Args[0]))
		}
	}
	for _, c := range u.copies {
		n++
		u.UI.NextStep(n, "Ollama did not remove "+c+": remove it yourself.", "ollama rm "+c)
	}
}

// removeFileCommand is the command that deletes a file in the shell of the OS: PowerShell on Windows.
func removeFileCommand(goos, path string) string {
	if goos == goosWindows {
		return "Remove-Item " + selfcmd.Quote(path, goos)
	}
	return "rm " + selfcmd.Quote(path, goos)
}
