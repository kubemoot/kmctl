package install

import (
	"context"
	"fmt"
	"os"
	"strings"

	"charm.land/huh/v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

// The install modes of the Kubemoot chart (global.mode). Demo is the default: the access a first install expects.
// Production is the hardened profile: the chart ships the broad grants unbound, refuses anonymous callers and
// requires token auth on the liaison.
const (
	ModeDemo       = "demo"
	ModeProduction = "production"
	chartModeKey   = "global.mode"
	rowMode        = "Mode"
	idMode         = "mode"
	hintMode       = "--mode demo|production"
)

// modeDemoText and modeProductionText say what each mode is, for the plan.
const (
	modeDemoText       = "demo: easy to use, anonymous callers and a readable dashboard allowed (the default)"
	modeProductionText = "production: hardened defaults, no anonymous callers, token auth on the liaison, network policies on NATS monitoring and the model servers"
)

// mode is the install mode: --mode, or demo.
func (o Options) mode() string {
	if o.Mode == "" {
		return ModeDemo
	}
	return o.Mode
}

// validateMode refuses a --mode that is not demo or production, and a --set of the chart's mode key, which --mode owns.
func (o Options) validateMode() error {
	if o.Mode != "" && o.Mode != ModeDemo && o.Mode != ModeProduction {
		return stop(fmt.Sprintf("--mode %q is not demo or production. Nothing was changed.", o.Mode), "Use --mode demo or --mode production.")
	}
	for _, kv := range o.Sets {
		if kv == chartModeKey || strings.HasPrefix(kv, chartModeKey+"=") {
			return stop("--set "+chartModeKey+" duplicates --mode. Nothing was changed.", "Use --mode demo or --mode production.")
		}
	}
	for _, f := range o.ValuesFiles {
		if valuesFileSetsMode(f) {
			return stop("The values file "+f+" sets "+chartModeKey+", which --mode owns. Nothing was changed.", "Remove it from the file and use --mode demo or --mode production.")
		}
	}
	return nil
}

// valuesFileSetsMode says whether a -f values file sets global.mode. A file that cannot be read or parsed is left to helm.
func valuesFileSetsMode(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var values map[string]any
	if yaml.Unmarshal(data, &values) != nil {
		return false
	}
	_, found, _ := unstructured.NestedFieldNoCopy(values, "global", "mode")
	return found
}

// mootForMode is the hello Moot manifest for the mode: demo keeps the release's manifest as it is, production
// turns anonymous callers off in it (the value is changed, the manifest is not forked).
func mootForMode(manifest, mode string) (string, error) {
	if mode != ModeProduction {
		return manifest, nil
	}
	var moot map[string]any
	if err := yaml.Unmarshal([]byte(manifest), &moot); err != nil {
		return "", fmt.Errorf("the Moot manifest does not parse: %w", err)
	}
	if err := unstructured.SetNestedField(moot, false, "spec", "door", "access", "allowAnonymous"); err != nil {
		return "", err
	}
	return asYAML(moot)
}

// modeArgs are the helm arguments that give a chart the mode.
func (o Options) modeArgs() []string { return []string{flagSet, chartModeKey + "=" + o.mode()} }

// modeLine is the plan's Mode row: the mode and what it changes.
func modeLine(mode string) string {
	if mode == ModeProduction {
		return modeProductionText
	}
	return modeDemoText
}

// stepMode asks the install mode, or takes it from --mode, or from --yes (demo).
func (in *Installer) stepMode(_ context.Context, f *flow) error {
	how := ""
	switch {
	case in.O.ModeSet:
		how = "set by --mode"
	case in.O.Yes:
		how = "default; set with --mode"
	}
	if how != "" {
		in.UI.Decided(rowMode, in.O.mode(), how)
		f.mode = in.O.mode()
		return nil
	}
	pick, err := in.askTwo(idMode, hintMode, "Which install mode?",
		"Demo is for a first look. Production turns on the hardened defaults: no anonymous callers, token auth on the liaison, and network policies.",
		huh.NewOption("Demo: easy to use, anonymous callers allowed (the default)", ModeDemo),
		huh.NewOption("Production: hardened defaults, no anonymous callers", ModeProduction))
	f.mode = pick
	in.O.Mode = pick
	return err
}
