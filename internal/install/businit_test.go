package install

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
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
