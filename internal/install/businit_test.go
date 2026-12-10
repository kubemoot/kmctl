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

// overrideContainer decodes the override JSON and returns its one container and the spec.
func overrideContainer(t *testing.T, overrides string) (container, spec map[string]any) {
	t.Helper()
	var doc struct {
		Spec map[string]any `json:"spec"`
	}
	if err := json.Unmarshal([]byte(overrides), &doc); err != nil {
		t.Fatalf("overrides are not JSON: %v", err)
	}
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

func TestBusInitOverridesCarryTheWholeCommand(t *testing.T) {
	fresh, err := busInitOverrides("img:1", "bus-init-1", false, false)
	expect(t, err == nil, "fresh: %v", err)
	c, spec := overrideContainer(t, fresh)
	expect(t, slices.Equal(stringList(c["args"]), []string{"bus-init", "--namespace", "kubemoot"}), "fresh args: %v", c["args"])
	expect(t, spec["volumes"] == nil && spec["imagePullSecrets"] == nil, "fresh spec: %v", spec)

	existing, err := busInitOverrides("img:1", "bus-init-1", true, true)
	expect(t, err == nil, "existing: %v", err)
	c, spec = overrideContainer(t, existing)
	expect(t, slices.Equal(stringList(c["args"]), []string{"bus-init", "--namespace", "kubemoot",
		"--operator-seed-file", "/trust/operator.nk", "--system-seed-file", "/trust/system.nk"}), "existing args: %v", c["args"])
	expect(t, spec["volumes"] != nil && c["volumeMounts"] != nil, "the trust Secret is not mounted: %v", spec)
	expect(t, spec["imagePullSecrets"] != nil, "pull secret missing")
}

func TestBusInitRunPassesNothingAfterTheDoubleDash(t *testing.T) {
	rig, err := installWith(t, nil, nil, Options{})
	expect(t, err == nil, "install: %v", err)
	var found bool
	for _, c := range *rig.runner.calls {
		if c.Name != "kubectl" || len(c.Args) == 0 || c.Args[0] != "run" {
			continue
		}
		found = true
		expect(t, !slices.Contains(c.Args, "--"), "arguments after -- would disagree with the override: %v", c.Args)
		for _, a := range c.Args {
			if v, ok := strings.CutPrefix(a, "--overrides="); ok {
				container, _ := overrideContainer(t, v)
				args := stringList(container["args"])
				expect(t, len(args) > 0 && args[0] == "bus-init", "container args: %v", args)
			}
		}
	}
	expect(t, found, "no kubectl run: %v", rig.runner.ran())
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
			case c.Name == "kubectl" && len(c.Args) > 0 && (c.Args[0] == "rollout" || c.Args[0] == "run"):
				key := "--timeout=" + tc.want
				if c.Args[0] == "run" {
					key = "--pod-running-timeout=" + tc.want
				}
				expect(t, strings.Contains(line, key), "%s lacks %s: %s", c.Args[0], key, line)
				checked++
			}
		}
		expect(t, checked >= 4, "only %d waiting commands found: %v", checked, rig.runner.ran())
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
	expectContains(t, message(r.busInitError(t.Context(), errors.New("exit 1"))), "predate bus-init")
	timed := message(r.busInitError(t.Context(), errors.New("timed out waiting for the condition")))
	expectContains(t, timed, "slow network", "--readiness-timeout")
	expectAbsent(t, timed, "predate")
}
