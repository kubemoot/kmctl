package install

import (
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

// kubectlSequence is the kubectl commands of the install that touch the bus-init pod, in order.
func kubectlSequence(rig *installRig) []string {
	var seq []string
	for _, c := range *rig.runner.calls {
		line := c.String()
		switch {
		case c.Name == "kubectl" && c.Args[0] == "apply" && strings.Contains(c.Stdin, `"kind":"Pod"`):
			seq = append(seq, "apply pod")
		case c.Name == "kubectl" && c.Args[0] == "get" && c.Args[1] == "pod":
			seq = append(seq, "get phase")
		case c.Name == "kubectl" && c.Args[0] == "logs":
			seq = append(seq, "logs")
		case c.Name == "kubectl" && c.Args[0] == "delete" && strings.Contains(line, "pod bus-init-"):
			seq = append(seq, "delete pod")
		case c.Name == "kubectl" && c.Args[0] == "run":
			seq = append(seq, "RUN")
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
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true})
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
		err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, NoAsk: true})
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
				expect(t, strings.Contains(line, "--timeout "+tc.want), "helm --wait lacks --timeout %s: %s", tc.want, line)
				checked++
			case c.Name == "kubectl" && len(c.Args) > 0 && c.Args[0] == "rollout":
				expect(t, strings.Contains(line, "--timeout="+tc.want), "rollout lacks --timeout=%s: %s", tc.want, line)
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
		pendingPod("kubemoot", "op-1", "harbor/op:1", "ImagePullBackOff", now.Add(-2*time.Minute)),
		pendingPod("kubemoot", "waiting-on-quota", "x:1", "CrashLoopBackOff", now.Add(-time.Hour)),
	}})
	rig := newRig(t, "ollama-local", depsOpts{})
	rig.Now = func() time.Time { return now }
	r := &run{in: &Installer{D: rig.Deps, O: Options{}}, cluster: cluster}
	note := r.pullingNote(t.Context())
	expectContains(t, note, "pod cnpg-system/cnpg-1 is still pulling ghcr.io/cloudnative-pg/cloudnative-pg:1.2 after 4:10",
		"pod kubemoot/op-1 is still pulling harbor/op:1 after 2:00", "--readiness-timeout", "slow network")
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
	expectContains(t, err.Error(), "did not become ready within 1m0s", "pod cnpg-system/cnpg-1 is still pulling img:1 after 6:00")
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
	expectContains(t, err.Error(), "context deadline exceeded", "still pulling img:1 after 5:00", "--readiness-timeout")
}

func TestBusInitFailureHints(t *testing.T) {
	r := &run{in: &Installer{D: newRig(t, "ollama-local", depsOpts{}).Deps, O: Options{}}, version: "1.0.0"}
	expectContains(t, message(r.busInitError(errors.New("the bus-init pod failed: x"))), "predate bus-init")
	timed := message(r.busInitError(errors.New("The NATS trust pod p did not become ready within 5m0s.")))
	expectContains(t, timed, "slow network", "--readiness-timeout")
	expectAbsent(t, timed, "predate")
}

func TestBusInitWaitTimeoutNamesThePullingPod(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	cluster := newTestCluster(t, clusterOpts{objects: []runtime.Object{pendingPod("kubemoot", "bus-init-1", "harbor/op:1", "ContainerCreating", now.Add(-6*time.Minute))}})
	rig := newRig(t, "ollama-local", depsOpts{busPhase: "Pending"})
	rig.Now = func() time.Time { return now }
	rig.Sleep = func(time.Duration) { now = now.Add(time.Minute) }
	r := &run{in: &Installer{D: rig.Deps, O: Options{ReadinessTimeout: 2 * time.Minute}}, cluster: cluster, kubectl: rig.Run, target: Target{Context: "prod"}}
	_, err := r.waitBusInit(t.Context(), "bus-init-1")
	expectContains(t, err.Error(), "did not become ready", "pod kubemoot/bus-init-1 is still pulling harbor/op:1 after", "--readiness-timeout")
}
