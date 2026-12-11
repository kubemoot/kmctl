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
	u.UI.Title("Kubemoot Uninstaller", "kmctl "+version.Version, "Removes what kmctl install added to "+contextName+".")
}

// planEntry is how one line of the plan reads in a row: the row's label, the words before its items, one item, and
// whether it is a warning.
type planEntry struct {
	label, lead, item string
	warn              bool
}

// planWords says each verb of the plan in plain words.
var planWords = map[string]func(a Action) planEntry{
	verbDeleteKindCluster: func(a Action) planEntry {
		return planEntry{"Cluster", "delete the kind cluster " + a.Args[0] + ", and everything in it, including anything added since the install", "", true}
	},
	verbDeleteCrew:   func(a Action) planEntry { return planEntry{"Crew", "remove the starter crew in", a.Args[0], false} },
	verbDeleteMoot:   func(a Action) planEntry { return planEntry{"Moot", "remove", a.Args[0], false} },
	verbDeleteModel:  modelsEntry,
	verbDeleteServer: modelsEntry,
	verbDeleteOllama: func(a Action) planEntry {
		return planEntry{"Ollama", "remove", a.Args[0] + "; the model it was made from stays", false}
	},
	verbUninstallRel:   func(a Action) planEntry { return planEntry{"Releases", "uninstall", a.Args[0], false} },
	verbDeleteManifest: func(Action) planEntry { return planEntry{rowServer, "remove Ollama from the cluster", "", false} },
	verbDeleteSecret:   func(a Action) planEntry { return planEntry{"Secrets", wordDelete, a.Args[0] + "/" + a.Args[1], false} },
	verbDeleteCRDs: func(a Action) planEntry {
		return planEntry{"Definitions", "remove the custom resource definitions of", a.Args[0], false}
	},
	verbDeleteNS: func(a Action) planEntry { return planEntry{"Namespaces", wordDelete, a.Args[0], false} },
	verbKeepFile: func(a Action) planEntry {
		return planEntry{"Model file", "keep " + a.Args[0] + " (yours to delete)", "", false}
	},
	verbForgetRecord: func(Action) planEntry { return planEntry{"Record", "forget the install record", "", false} },
}

func modelsEntry(a Action) planEntry {
	return planEntry{"Models", "remove the model objects of the model file:", a.Args[0], false}
}

// planRows turn the plan into rows of plain words, one row for each kind of thing, in the order it is removed.
func planRows(plan []Action) []Row {
	type group struct {
		planEntry
		items []string
	}
	var order []*group
	byLabel := map[string]*group{}
	for _, a := range plan {
		words, ok := planWords[a.Verb]
		if !ok {
			continue
		}
		e := words(a)
		g := byLabel[e.label]
		if g == nil {
			g = &group{planEntry: e}
			byLabel[e.label], order = g, append(order, g)
		}
		if e.item != "" {
			g.items = append(g.items, e.item)
		}
	}
	rows := make([]Row, 0, len(order))
	for _, g := range order {
		text := strings.TrimSpace(g.lead + " " + strings.Join(g.items, ", "))
		if g.warn {
			text = warnMark + text
		}
		rows = append(rows, Row{g.label, text})
	}
	return rows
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

// removing runs the plan as a trail of steps, then says what to do next. The model file is kept, so it is not a step.
func (u *Uninstaller) removing(ctx context.Context, r Runner, rec *Record, plan []Action) error {
	var steps []Action
	for _, a := range plan {
		if a.Verb != verbKeepFile {
			steps = append(steps, a)
		}
	}
	u.UI.Words("Removed", "Uninstall stopped")
	start := u.D.Now()
	u.UI.heading("Removing")
	u.UI.TrailOpen("Kubemoot from " + rec.Get(keyContext))
	for i, a := range steps {
		if err := u.UI.Step(ctx, i+1, len(steps), stepLabel(a), func(ctx context.Context) error { return u.apply(ctx, r, rec, a) }); err != nil {
			return fmt.Errorf("%s: %w%s", stepLabel(a), err, u.timeoutHint(err))
		}
	}
	u.UI.TrailClose(u.D.Now().Sub(start))
	u.nextSteps(plan)
	return nil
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
	if goos == "windows" {
		return "Remove-Item " + selfcmd.Quote(path, goos)
	}
	return "rm " + selfcmd.Quote(path, goos)
}
