package install

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
)

// podManifest decodes the bus-init pod manifest and returns its one container and its spec.
func podManifest(t *testing.T, manifest string) (container, spec map[string]any) {
	t.Helper()
	var doc struct {
		Kind string         `json:"kind"`
		Spec map[string]any `json:"spec"`
	}
	if err := json.Unmarshal([]byte(manifest), &doc); err != nil {
		t.Fatalf("the pod manifest is not JSON: %v", err)
	}
	expect(t, doc.Kind == "Pod", "kind %q", doc.Kind)
	containers, _ := doc.Spec["containers"].([]any)
	expect(t, len(containers) == 1, "want one container: %v", containers)
	c, _ := containers[0].(map[string]any)
	return c, doc.Spec
}

func stringList(v any) []string {
	var out []string
	items, _ := v.([]any)
	for _, i := range items {
		s, _ := i.(string)
		out = append(out, s)
	}
	return out
}

func TestBusInitPodCarriesTheWholeCommand(t *testing.T) {
	fresh, err := busInitPod("img:1", "bus-init-1", false, false)
	expect(t, err == nil, "fresh: %v", err)
	c, spec := podManifest(t, fresh)
	expect(t, slices.Equal(stringList(c["args"]), []string{"bus-init", "--namespace", "kubemoot"}), "fresh args: %v", c["args"])
	expect(t, spec["restartPolicy"] == "Never" && spec["volumes"] == nil && spec["imagePullSecrets"] == nil, "fresh spec: %v", spec)

	existing, err := busInitPod("img:1", "bus-init-1", true, true)
	expect(t, err == nil, "existing: %v", err)
	c, spec = podManifest(t, existing)
	expect(t, slices.Equal(stringList(c["args"]), []string{"bus-init", "--namespace", "kubemoot",
		"--operator-seed-file", "/trust/operator.nk", "--system-seed-file", "/trust/system.nk"}), "existing args: %v", c["args"])
	expect(t, spec["volumes"] != nil && c["volumeMounts"] != nil, "the trust Secret is not mounted: %v", spec)
	expect(t, spec["imagePullSecrets"] != nil, "pull secret missing")
}

// busStep names a kubectl call that touches the bus-init pod, or "" for any other.
func busStep(c call) string {
	if c.Name != "kubectl" || len(c.Args) < 2 {
		return ""
	}
	switch c.Args[0] {
	case "apply":
		if strings.Contains(c.Stdin, `"kind":"Pod"`) {
			return "apply pod"
		}
	case "get":
		if c.Args[1] == "pod" {
			return "get phase"
		}
	case "logs":
		return "logs"
	case "delete":
		if strings.HasPrefix(c.Args[2], "bus-init-") {
			return "delete pod"
		}
	}
	return ""
}

// kubectlSequence is the kubectl commands of the install that touch the bus-init pod, in order.
func kubectlSequence(rig *installRig) []string {
	var seq []string
	for _, c := range *rig.runner.calls {
		if step := busStep(c); step != "" {
			seq = append(seq, step)
		}
	}
	return seq
}

func TestBusInitIsApplyWaitLogsDelete(t *testing.T) {
	rig, err := installWith(t, nil, nil, Options{})
	expect(t, err == nil, "install: %v", err)
	expect(t, slices.Equal(kubectlSequence(rig), []string{"apply pod", "get phase", "logs", "delete pod"}), "sequence: %v", kubectlSequence(rig))
}

func TestBusInitFailedPhaseReturnsTheLogsAndDeletesThePod(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{busPhase: "Failed", busLogs: "bus-init: unknown command", busLogsSet: true})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expectContains(t, message(err), "bus-init failed", "bus-init: unknown command", "predate bus-init")
	expect(t, slices.Equal(kubectlSequence(rig), []string{"apply pod", "get phase", "logs", "delete pod"}), "sequence: %v", kubectlSequence(rig))
}

func TestBusInitOutputIsCheckedBeforeItIsApplied(t *testing.T) {
	rows := map[string]string{
		"empty":           "",
		"no marker":       "kind: Secret\ndata: {}\n",
		"no Secret":       "just words\n" + natsValuesMarker + "\nconfig: {}\n",
		"marker, no kind": "apiVersion: v1\n" + natsValuesMarker + "\n",
	}
	for name, logs := range rows {
		rig := newRig(t, "ollama-local", depsOpts{busLogs: logs, busLogsSet: true})
		err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
		expectContains(t, message(err), "bus-init printed no Secret", "bytes of output", "marker found")
		expectAbsent(t, message(err), "apiVersion", "just words")
		expect(t, !rig.runner.has("label secret kubemoot-nats-trust"), "%s: went on to apply: %v", name, rig.runner.ran())
		expect(t, kubectlSequence(rig)[len(kubectlSequence(rig))-1] == "delete pod", "%s: pod not deleted", name)
	}
	expect(t, checkBusInitOutput("x\n"+natsValuesMarker+"\n", true) == nil, "an existing trust needs no Secret")
	expect(t, checkBusInitOutput("x", true) != nil, "an existing trust still needs the marker")
}

func TestEveryWaitingCommandCarriesTheReadinessTimeout(t *testing.T) {
	for _, tc := range []struct {
		o    Options
		want string
	}{{Options{}, "300s"}, {Options{ReadinessTimeout: 9 * time.Minute}, "540s"}} {
		rig, err := installWith(t, nil, nil, tc.o)
		expect(t, err == nil, "install: %v", err)
		checked := 0
		for _, c := range *rig.runner.calls {
			line := c.String()
			switch {
			case c.Name == "helm" && slices.Contains(c.Args, "--wait"):
				// a wait watched for download progress carries the far safety net; the readiness timeout is enforced by
				// withDetail on time without progress (TestWaitGoesOnWhileBytesKeepArriving and its stall twin)
				expect(t, strings.Contains(line, "--timeout "+outerTimeout) || strings.Contains(line, "--timeout "+tc.want), "helm --wait lacks a --timeout: %s", line)
				checked++
			case c.Name == "kubectl" && len(c.Args) > 0 && c.Args[0] == "rollout":
				expect(t, strings.Contains(line, "--timeout="+outerTimeout) || strings.Contains(line, "--timeout="+tc.want), "rollout lacks a --timeout: %s", line)
				checked++
			}
		}
		expect(t, checked >= 3, "only %d waiting commands found: %v", checked, rig.runner.ran())
	}
}

func pendingPod(ns, name, image, reason string, created time.Time) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": name, "namespace": ns, "creationTimestamp": created.UTC().Format(time.RFC3339)},
		"status": map[string]any{"phase": "Pending", "containerStatuses": []any{map[string]any{
			"name": "c", "image": image, "state": map[string]any{"waiting": map[string]any{"reason": reason}}}}},
	}}
}

func TestPullingNoteNamesThePodImageAndTime(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{
		pendingPod("cnpg-system", "cnpg-1", "ghcr.io/cloudnative-pg/cloudnative-pg:1.2", "ContainerCreating", now.Add(-4*time.Minute-10*time.Second)),
		pendingPod("kubemoot", "op-1", "harbor/op:1", "ContainerCreating", now.Add(-2*time.Minute)),
		pendingPod("kubemoot", "waiting-on-quota", "x:1", "CrashLoopBackOff", now.Add(-time.Hour)),
	}})
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.Now = func() time.Time { return now }
	r := &run{in: &Installer{D: rig.Deps, O: Options{}}, cluster: cluster}
	note := r.pullingNote(t.Context())
	expectContains(t, note, "ghcr.io/cloudnative-pg/cloudnative-pg:1.2 is still downloading after 4:10",
		"harbor/op:1 is still downloading after 2:00", "Check your network, or rerun with a longer --readiness-timeout")
	expectAbsent(t, note, "waiting-on-quota")
	expect(t, (&run{in: r.in, cluster: newTestCluster(t, clusterOpts{})}).pullingNote(t.Context()) == "", "no pulling pod, no note")
	expect(t, (&run{in: r.in}).pullingNote(t.Context()) == "", "no cluster, no note")
}

func TestAWaitThatTimesOutWhilePullingSaysSo(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{pendingPod("cnpg-system", "cnpg-1", "img:1", "ErrImagePull", now.Add(-6*time.Minute))}})
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.Now = func() time.Time { return now }
	r := &run{in: &Installer{D: rig.Deps, O: Options{}}, cluster: cluster, target: Target{Context: "prod"}}
	err := r.timedOut(t.Context(), wait{what: "The thing", timeout: time.Minute, flag: "--readiness-timeout"}, true, nil)
	expectContains(t, err.Error(), "did not become ready within 1m0s", "Can't download images from the registry. Check access to the registry and the --registry-auth credentials")
}

func TestHelmFailureWhilePullingNamesThePod(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{pendingPod("cnpg-system", "cnpg-1", "img:1", "ContainerCreating", now.Add(-5*time.Minute))}})
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.Name == "helm" {
			return "", errors.New("context deadline exceeded")
		}
		return "", nil
	}})
	rig.Now = func() time.Time { return now }
	r := &run{in: &Installer{D: rig.Deps, O: Options{}}, cluster: cluster, kubectl: rig.Run}
	err := r.helm(t.Context(), "upgrade", "--install", "cnpg")
	expectContains(t, err.Error(), "context deadline exceeded", "img:1 is still downloading after 5:00", "--readiness-timeout")
}

func TestBusInitFailureHints(t *testing.T) {
	r := &run{in: &Installer{D: newRig(t, "ollama-local", depsOpts{}).Deps, O: Options{}}, version: "1.0.0"}
	expectContains(t, message(r.busInitError(errors.New("the bus-init pod failed: x"))), "predate bus-init")
	timed := message(r.busInitError(errors.New("the NATS trust pod p did not become ready within 5m0s")))
	expectContains(t, timed, "slow network", "--readiness-timeout")
	expectAbsent(t, timed, "predate")
}

func TestBusInitWaitTimeoutNamesThePullingPod(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{pendingPod("kubemoot", "bus-init-1", "harbor/op:1", "ContainerCreating", now.Add(-6*time.Minute))}})
	rig := newRig(t, "ollama-local", depsOpts{busPhase: "Pending"})
	rig.Now = func() time.Time { return now }
	rig.Sleep = func(time.Duration) { now = now.Add(time.Minute) }
	r := &run{in: &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), O: Options{ReadinessTimeout: 2 * time.Minute}}, cluster: cluster, kubectl: rig.Run, target: Target{Context: "prod"}}
	_, err := r.waitBusInit(t.Context(), "bus-init-1")
	expectContains(t, err.Error(), "did not become ready", "harbor/op:1 is still downloading after", "--readiness-timeout")
}

// An image that cannot be downloaded shows at once and, once the back-off repeats, stops the wait: no full
// readiness timeout. On Docker Desktop the action is docker login.
func TestBusInitStopsWhenTheImageCannotBeDownloadedTwice(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	image := "harbor-homelab.dijure.com/kubemoot/kubemoot-operator:0.98.0"
	for _, ctxName := range []string{"prod", contextDockerDesktop} {
		cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{pendingPod("kubemoot", "bus-init-1", image, "ImagePullBackOff", now.Add(-time.Minute))}})
		rig := newRig(t, "ollama-local", depsOpts{busPhase: "Pending"})
		rig.Now = func() time.Time { return now }
		sleeps := 0
		rig.Sleep = func(time.Duration) { sleeps++; now = now.Add(5 * time.Second) }
		r := &run{in: &Installer{D: rig.Deps, O: Options{ReadinessTimeout: 30 * time.Minute, Source: "oci+http://harbor-homelab.dijure.com/kubemoot", RegistryAuth: "/x/auth.json"}}, cluster: cluster, kubectl: rig.Run, target: Target{Context: ctxName}}
		r.in.UI = plainUI(rig.testDeps, "")
		_, err := r.waitBusInit(t.Context(), "bus-init-1")
		var stuck *pullStuck
		expect(t, errors.As(err, &stuck), "%s: want the pull error, got %v", ctxName, err)
		expect(t, sleeps >= 12 && sleeps <= 14, "%s: stopped after %d polls: about a minute of back-off, not the readiness timeout", ctxName, sleeps)
		expectContains(t, err.Error(), "Can't download images from harbor-homelab.dijure.com.")
		if ctxName == contextDockerDesktop {
			expectContains(t, err.Error(), "Install into a new kind cluster instead")
		} else {
			expectContains(t, err.Error(), "--registry-auth")
		}
		expectAbsent(t, r.busInitError(err).Error(), "bus-init failed")
		expect(t, r.podDetail(t.Context(), "kubemoot") == "Can't download images from harbor-homelab.dijure.com", "the live line is the cause only: %q", r.podDetail(t.Context(), "kubemoot"))
	}
}

// Docker Desktop's Kubernetes cannot pull from a private --source: the note says so and points at kind. A public
// registry (verified TLS, no credentials) needs nothing.
func TestDockerDesktopRegistryNoteIsOnlyForARegistryThatNeedsIt(t *testing.T) {
	expect(t, (Options{}).dockerDesktopNote() == "", "no --source, no note")
	expect(t, (Options{Source: "oci://harbor.test/kubemoot"}).dockerDesktopNote() == "", "a verified registry with no credentials needs nothing")
	for name, o := range map[string]Options{
		"credentials": {Source: "oci://harbor.test/kubemoot", RegistryAuth: "/x/auth.json"},
		"plain http":  {Source: "oci+http://harbor.test/kubemoot", InsecureRegistry: true},
		"both":        {Source: "oci+http://harbor.test/kubemoot", InsecureRegistry: true, RegistryAuth: "/x/auth.json"},
	} {
		note := o.dockerDesktopNote()
		expectContains(t, note, "Docker Desktop's Kubernetes cannot download images from harbor.test", "Install into a new kind cluster instead.")
		expect(t, o.privateSource(), "%s: a private source", name)
	}
	expect(t, !(Options{Source: "oci://harbor.test/kubemoot"}).privateSource() && !(Options{RegistryAuth: "/x"}).privateSource(), "private needs a --source with credentials or plain HTTP")
}

// A note made during a step goes on a bar line under that step, indented, never at column 0.
func TestANoteDuringAStepSitsUnderItOnABarLine(t *testing.T) {
	ui, out, _ := plainStepUI()
	err := ui.Step(t.Context(), 1, 3, "Preparing the cluster", func(context.Context) error {
		ui.Note("Docker Desktop's nodes pull through its registry mirror: run docker login harbor.test.")
		return nil
	})
	expect(t, err == nil, "step: %v", err)
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	expect(t, len(lines) == 2 && strings.HasPrefix(lines[0], "  ◇  Preparing the cluster") && strings.HasPrefix(lines[1], "  │  Docker Desktop's nodes"), "lines: %q", lines)
	for _, l := range lines {
		expect(t, strings.HasPrefix(l, "  "), "a loose line at column 0: %q", l)
	}
}

// A CRD an earlier uninstall is still deleting is waited out before the chart, on the cluster's state.
func TestInstallWaitsForTheCRDsOfAnEarlierUninstall(t *testing.T) {
	polls := 0
	rig := newRig(t, "x", depsOpts{respond: func(c call) (string, error) {
		if isCRDList(c) {
			polls++
			if polls < 3 {
				return "mootarchetypes.kubemoot.ai 2026-12-10T04:44:00Z\ncertificates.cert-manager.io 2026-12-10T04:44:00Z\ncrews.kubemoot.ai \n", nil
			}
			return "crews.kubemoot.ai \n", nil
		}
		return "", nil
	}})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time { return now }
	sleeps := 0
	rig.Sleep = func(time.Duration) { sleeps++; now = now.Add(time.Second) }
	var out strings.Builder
	r := &run{in: &Installer{D: rig.Deps, UI: &UI{Plain: true, Out: &out}, O: Options{}}, kubectl: rig.Run}
	err := r.waitPreviousUninstall(t.Context())
	expect(t, err == nil && polls == 3 && sleeps == 2, "err=%v polls=%d sleeps=%d", err, polls, sleeps)
	expect(t, rig.runner.has("jsonpath"), "asked the cluster")
	r.in.O.ReadinessTimeout = 3 * time.Second
	polls = -100
	err = r.waitPreviousUninstall(t.Context())
	expect(t, err != nil && strings.Contains(err.Error(), "mootarchetypes.kubemoot.ai") && !strings.Contains(err.Error(), "cert-manager"), "a CRD that never goes: %v", err)
}

// The uninstall returns only when the CRDs it deleted are gone from the cluster. Asking for a CRD by name that is
// no longer there is NotFound, and kubectl refuses several type/name arguments: the poll reads the list instead, so
// neither can keep it waiting.
func TestUninstallWaitsUntilTheDefinitionsAreGone(t *testing.T) {
	lists := 0
	rig := newRig(t, "x", depsOpts{respond: func(c call) (string, error) {
		switch {
		case isCRDList(c):
			lists++
			if lists <= 2 { // the plan's own look, then one poll with the CRD still there
				return crewsCRD, nil
			}
			return "", nil
		case c.Name == "kubectl" && len(c.Args) > 2 && c.Args[0] == "get" && c.Args[1] == "crd":
			return "", errors.New(`Error from server (NotFound): customresourcedefinitions.apiextensions.k8s.io "crews.kubemoot.ai" not found`)
		}
		return "", nil
	}})
	u := &Uninstaller{D: rig.Deps}
	err := u.deleteCRDs(t.Context(), rig.Run, "kubemoot.ai", "30s")
	expect(t, err == nil && lists == 3, "err=%v lists=%d: it looked until the CRD was gone", err, lists)
}

const crewsCRD = "customresourcedefinition.apiextensions.k8s.io/crews.kubemoot.ai\n"

func isCRDList(c call) bool {
	return c.Name == "kubectl" && len(c.Args) > 3 && c.Args[0] == "get" && c.Args[1] == "crd" && c.Args[2] == "-o"
}

// A CRD that never goes ends the wait at the uninstall's timeout, naming it, on the injected clock.
func TestUninstallGivesUpOnADefinitionThatNeverGoes(t *testing.T) {
	rig := newRig(t, "x", depsOpts{respond: func(c call) (string, error) {
		if isCRDList(c) {
			return crewsCRD, nil
		}
		return "", nil
	}})
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	rig.Now = func() time.Time { return now }
	sleeps := 0
	rig.Sleep = func(d time.Duration) { sleeps++; now = now.Add(d) }
	u := &Uninstaller{D: rig.Deps}
	err := u.deleteCRDs(t.Context(), rig.Run, "kubemoot.ai", "5s")
	expect(t, err != nil && strings.Contains(err.Error(), "crews.kubemoot.ai") && sleeps >= 4 && sleeps <= 6, "err=%v sleeps=%d", err, sleeps)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	expect(t, errors.Is(u.waitCRDsDeleted(ctx, rig.Run, []string{"crews.kubemoot.ai"}, "5s"), context.Canceled), "a cancelled context ends the wait")
}
