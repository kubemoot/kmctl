package install

import (
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

func TestInstallAsksTheCrewAndShowsTheAnswer(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("create --raw /api/v1/namespaces/hello/services/moot-door:80/proxy/api/v1/discussions/hello"), "the question was not put: %v", rig.runner.ran())
	expect(t, rig.runner.has("get --raw", "/c1/stream"), "the stream was not read")
	expectContains(t, rig.out.String(), "Asking the crew a question", "The crew answered", "Paris.", "Kubemoot is installed")
	for _, c := range *rig.runner.calls {
		if strings.Contains(c.String(), "create --raw") {
			expectContains(t, c.Stdin, firstQuestion)
		}
	}
}

func TestInstallNoAskSkipsTheQuestion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true})
	expect(t, err == nil && !rig.runner.has("--raw"), "err=%v ran %v", err, rig.runner.ran())
}

// When the crew does not answer the install is done but says so, and the summary is still shown.
func TestInstallCrewThatDoesNotAnswer(t *testing.T) {
	for name, stream := range map[string]string{
		"no synthesis": "data: {\"type\":\"phase\"}\n",
		"an error":     "data: {\"type\":\"error\",\"error\":\"model unreachable\"}\n",
		"not started":  "data: {\"type\":\"synthesis\",\"content\":\"The discussion could not be started: x\"}\n",
	} {
		rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
			if c.Name == "kubectl" && c.Args[0] == "get" && len(c.Args) > 1 && c.Args[1] == "--raw" {
				return stream, nil
			}
			return "", nil
		}})
		err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
		expect(t, err != nil && strings.Contains(err.Error(), "the crew did not answer"), "%s: err = %v", name, err)
		expectContains(t, rig.out.String(), "Kubemoot is installed")
	}
}

func TestInstallDoorThatNeverStartsTheDiscussion(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "kubectl" && c.Args[0] == "create" && len(c.Args) > 1 && c.Args[1] == "--raw" {
			return "", clierr.New("503", "", nil)
		}
		return "", nil
	}})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err != nil && strings.Contains(err.Error(), "could not start the discussion"), "err = %v", err)
}

// Uninstall with no record builds the plan from labelled objects only, never touches CRDs or the
// cluster, and always asks.
func TestUninstallWithNoRecord(t *testing.T) {
	labelled := func(c call) (string, error) {
		line := c.String()
		switch {
		case strings.Contains(line, "get namespace") && strings.Contains(line, "created-by"):
			return "namespace/nats\nnamespace/hello\n", nil
		case strings.Contains(line, "get secrets -n nats") && strings.Contains(line, "name=nats"):
			return "secret/sh.helm.release.v1.nats.v1\n", nil
		case strings.Contains(line, "get moots") && strings.Contains(line, "created-by"):
			return "moot.kubemoot.ai/hello\n", nil
		}
		return "", nil
	}
	t.Run("only labelled objects", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{respond: labelled, helmInstalled: true})
		err := rig.uninstall("y\n", UninstallOptions{Yes: true, Context: "prod"})
		expect(t, err == nil, "%v\n%s", err, rig.out)
		out := rig.out.String()
		expectContains(t, out, "delete-crew hello", "uninstall-release nats nats", "delete-namespace nats", "delete-namespace hello")
		expectAbsent(t, out, "delete-crds", "delete-kind-cluster", "kubemoot-operator", "cnpg", "ollama")
		expect(t, rig.runner.has("delete namespace nats"), "namespace not deleted: %v", rig.runner.ran())
	})
	t.Run("--yes does not answer the question", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{respond: labelled})
		err := rig.uninstall("", UninstallOptions{Yes: true, Context: "prod"})
		expect(t, err != nil, "went ahead on --yes alone")
		expect(t, !rig.runner.has("delete namespace"), "deleted")
	})
	t.Run("unlabelled namesakes are left alone", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{})
		err := rig.uninstall("", UninstallOptions{Yes: true, Context: "prod"})
		expect(t, err == nil && strings.Contains(rig.out.String(), "nothing to delete"), "err=%v\n%s", err, rig.out)
		expect(t, !rig.runner.has("delete"), "deleted: %v", rig.runner.ran())
	})
	t.Run("an unknown context", func(t *testing.T) {
		rig := newRig(t, "x", depsOpts{})
		expect(t, rig.uninstall("", UninstallOptions{Yes: true, Context: "nope"}) != nil, "unknown context accepted")
	})
}

// A CRD group that was there before the install is not the install's, so the uninstall never removes it.
func TestPreexistingCNPGCRDsAreNotRecordedOrRemoved(t *testing.T) {
	cluster := newTestCluster(t, clusterOpts{crds: []string{"clusters.postgresql.cnpg.io"}, objects: readyObjects("ollama-local")})
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true})
	expect(t, err == nil, "install: %v", err)
	rec := rig.record(t, "prod")
	expect(t, rec.Has("crd_group", "kubemoot.ai") && !rec.Has("crd_group", "cnpg.io"), "record: %v", rec.lines)
	plan, _ := rec.Plan(UninstallOptions{}, nil)
	expectAbsent(t, planText(plan), "cnpg.io")
	fresh := newRig(t, "ollama-local", depsOpts{})
	expect(t, fresh.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true}) == nil, "fresh install failed")
	expect(t, fresh.record(t, "prod").Has("crd_group", "cnpg.io"), "a CRD group the install creates must be recorded")
}

func TestUninstallTimeout(t *testing.T) {
	rig := newRig(t, "x", depsOpts{helmInstalled: true})
	writeRecord(t, rig, "prod", existingInstall...)
	err := rig.uninstall("", UninstallOptions{Yes: true, Timeout: 90 * 1e9})
	expect(t, err == nil, "%v", err)
	expect(t, rig.runner.has("delete namespace nats", "--timeout=90s") && rig.runner.has("helm uninstall nats", "--timeout 90s"), "%v", rig.runner.ran())
	def := newRig(t, "x", depsOpts{helmInstalled: true})
	writeRecord(t, def, "prod", existingInstall...)
	_ = def.uninstall("", UninstallOptions{Yes: true})
	expect(t, def.runner.has("delete namespace nats", "--timeout=600s"), "default is the shell's 600s")
}
