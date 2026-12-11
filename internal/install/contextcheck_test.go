package install

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// hangingCluster never answers: a version read blocks until the test ends.
type hangingCluster struct {
	Cluster
	release chan struct{}
}

func (h hangingCluster) ServerGitVersion(context.Context) (string, error) { return "", nil }

func (h hangingCluster) ServerVersion(context.Context) (int, int, error) {
	<-h.release
	return 0, 0, errors.New("released")
}

// mixedRig has four contexts: ok (usable), noMem (too little memory), has (Kubemoot already there) and
// gone (no cluster behind it); dead hangs.
func mixedRig(t *testing.T) *installRig {
	t.Helper()
	old := contextCheckTimeout
	contextCheckTimeout = 300 * time.Millisecond
	t.Cleanup(func() { contextCheckTimeout = old })
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"gone", "has", "noMem", "ok", "dead"}})
	rig.kube.clusters = map[string]Cluster{
		"ok":    newTestCluster(t, clusterOpts{}),
		"noMem": newTestCluster(t, clusterOpts{memGiB: 1}),
		"has":   newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}}),
	}
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	rig.kube.clusters["dead"] = hangingCluster{release: release}
	return rig
}

func TestCheckContextLabels(t *testing.T) {
	rig := mixedRig(t)
	ctx := context.Background()
	for name, want := range map[string]string{
		"ok":    "",
		"gone":  "not reachable",
		"has":   "already has Kubemoot",
		"noMem": "too little memory (1.0 GiB free, 3.0 GiB needed)",
	} {
		if got := rig.checkContext(ctx, name); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
}

func TestCheckContextTimeoutSaysItDidNotAnswer(t *testing.T) {
	rig := mixedRig(t)
	start := time.Now()
	got := rig.checkContext(context.Background(), "dead")
	expect(t, got == "did not answer in 300ms", "got %q", got)
	expect(t, time.Since(start) < contextCheckTimeout+time.Second, "took %s", time.Since(start))
}

func TestContextNoteForOtherRefusals(t *testing.T) {
	expect(t, contextNote(nil) == "", "no refusal")
	expect(t, contextNote(clierr.New("x", "", errMissingFeatures)) == "missing what the install needs", "missing")
	expect(t, contextNote(clierr.New("x", "", nil)) == "could not be checked", "unknown")
}

func TestWhereMenuLabelsAndSortsContexts(t *testing.T) {
	rig := mixedRig(t)
	rig.kube.current = "has"
	// the checks run before the menu: usable first, then the labelled ones in kubeconfig order; plain shows the same labels
	_ = rig.install("1\ny\n", Options{ModelServer: "cpu"})
	out := rig.out.String()
	expectContains(t, out, "2. Install into the existing context ok\n",
		"Install into the existing context has (your current kubectl context) - already has Kubemoot",
		"Install into the existing context noMem - too little memory (1.0 GiB free, 3.0 GiB needed)")
	// a context that did not answer is named by the checks above the menu and left out of the menu: nobody can install into it
	expectAbsent(t, out, "Install into the existing context gone", "Install into the existing context dead")
	expect(t, strings.Index(out, "context ok\n") < strings.Index(out, "context has"), "usable first:\n%s", out)
	expect(t, strings.Index(out, "A new kind cluster") < strings.Index(out, "context ok"), "kind first")
}

func TestLabelledContextsAreStillRefusedOnPick(t *testing.T) {
	for name, want := range map[string]string{"has": "already installed", "noMem": "Not enough memory"} {
		rig := mixedRig(t)
		var pick int
		for i, n := range sortUsableFirst(rig.kube.names, map[string]string{"gone": "not reachable", "has": "x", "noMem": "x", "dead": "did not answer in 300ms"}) {
			if n == name {
				pick = i + 2 // the kind entry is 1
			}
		}
		for _, left := range []string{"gone", "dead"} { // not in the menu: they take no number
			if slices.Index(sortUsableFirst(rig.kube.names, map[string]string{"gone": "not reachable", "has": "x", "noMem": "x", "dead": "did not answer in 300ms"}), left) < pick-2 {
				pick--
			}
		}
		err := rig.install(string(rune('0'+pick))+"\ny\n", Options{ModelServer: "cpu"})
		ce, ok := clierr.As(err)
		expect(t, ok && strings.Contains(ce.Message, want), "%s: err = %v", name, err)
		expect(t, !rig.runner.has("kind create") && !rig.runner.has("helm upgrade"), "%s: changed something", name)
	}
}

// --context names a context the menu leaves out, and the install still refuses it by its own words.
func TestAnUnreachableContextIsRefusedByFlag(t *testing.T) {
	rig := mixedRig(t)
	err := rig.install("", Options{Context: "gone", ModelServer: "cpu", Yes: true})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "unreachable"), "err = %v", err)
}

func TestEveryContextUnusableStillOffersKind(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{"a", "b"}})
	rig.kube.clusters = map[string]Cluster{}
	err := rig.install("1\ny\n", Options{ModelServer: "cpu"})
	out := rig.out.String()
	expectContains(t, out, "1. A new kind cluster named kubemoot")
	expectAbsent(t, out, "Install into the existing context a", "Install into the existing context b") // unreachable: left out of the menu
	expect(t, err == nil && rig.runner.has("kind create cluster"), "kind must still install: %v\n%s", err, out)
}

func TestNoChecksWithAContextFlagOrNoContexts(t *testing.T) {
	rig := mixedRig(t)
	_ = rig.install("", Options{Context: "ok", ModelServer: "cpu", Yes: true})
	expectAbsent(t, rig.out.String(), "Checking your clusters")
	none := newRig(t, "ollama-local", depsOpts{contexts: []string{}})
	none.kube.names = nil
	_ = none.install("", Options{ModelServer: "cpu", Yes: true})
	expectAbsent(t, none.out.String(), "Checking your clusters")
}

func TestTimeoutWordingNamesTheBudget(t *testing.T) {
	old := contextCheckTimeout
	defer func() { contextCheckTimeout = old }()
	contextCheckTimeout = 3 * time.Second
	expect(t, timedOutNote() == "did not answer in 3 s", "note %q", timedOutNote())
	// a refused connection and a deadline inside Preflight read differently
	expect(t, contextNote(clierr.New("x", "", errUnreachable)) == "not reachable", "refused")
	expect(t, contextNote(clierr.New("x", "", fmt.Errorf("%w: %w", errUnreachable, context.DeadlineExceeded))) == "did not answer in 3 s", "deadline")
}
