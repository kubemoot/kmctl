package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestModeValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    Options
		want string
	}{
		{"unset is demo", Options{}, ""},
		{"demo", Options{Mode: ModeDemo, ModeSet: true}, ""},
		{"production", Options{Mode: ModeProduction, ModeSet: true}, ""},
		{"unknown value", Options{Mode: "staging", ModeSet: true}, "is not demo or production"},
		{"wrong case", Options{Mode: "Production", ModeSet: true}, "is not demo or production"},
		{"set of the chart key", Options{Sets: []string{"global.mode=production"}}, "duplicates --mode"},
		{"another global key", Options{Sets: []string{"global.imageRegistry=x"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.o.validate()
			if tc.want == "" {
				expect(t, err == nil, "unexpected refusal: %v", err)
				return
			}
			expect(t, err != nil && strings.Contains(message(err), tc.want), "err = %v, want %q", err, tc.want)
		})
	}
}

func TestModeArgsReachTheOperatorChart(t *testing.T) {
	for mode, want := range map[string]string{"": "global.mode=demo", ModeDemo: "global.mode=demo", ModeProduction: "global.mode=production"} {
		r := &run{in: &Installer{O: Options{Mode: mode}}}
		got := strings.Join(r.operatorArgs(), " ")
		expect(t, strings.HasPrefix(got, "--set "+want), "mode %q: args %q", mode, got)
	}
}

func TestProductionModeIsPassedRecordedAndShown(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Mode: ModeProduction, ModeSet: true})
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, rig.runner.has("helm", "upgrade --install kubemoot-operator", "global.mode=production"), "the operator chart did not get the mode: %v", rig.runner.ran())
	expect(t, rig.record(t, "prod").Get("answer_mode") == ModeProduction, "the record lacks the mode")
	expectContains(t, flatten(rig.out.String()), "Mode production: hardened defaults")
}

func TestDemoModeIsTheDefaultAndRecorded(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, rig.runner.has("helm", "upgrade --install kubemoot-operator", "global.mode=demo"), "no demo mode: %v", rig.runner.ran())
	expect(t, rig.record(t, "prod").Get("answer_mode") == ModeDemo, "the record lacks the mode")
}

func TestDryRunNamesTheMode(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DryRun: true, Mode: ModeProduction, ModeSet: true})
	expect(t, err == nil, "dry run: %v\n%s", err, rig.out)
	expectContains(t, flatten(rig.out.String()), "It would install Kubemoot in production mode (global.mode=production).")
	expect(t, !rig.runner.has("helm", "upgrade"), "a dry run changed something")
}

// installAsking runs the install the way a person does: nothing answers the mode question but stdin.
func (r *installRig) installAsking(stdin string, o Options) error {
	o.KindName = DefaultKindName
	in := &Installer{D: r.Deps, UI: plainUI(r.testDeps, stdin), O: o}
	return in.Run(context.Background())
}

func TestInstallAsksTheModeWithDemoPreselected(t *testing.T) {
	for stdin, want := range map[string]string{"1\n\ny\n": ModeDemo, "1\n1\ny\n": ModeDemo, "1\n2\ny\n": ModeProduction} {
		rig := newRig(t, "ollama-local", depsOpts{})
		err := rig.installAsking(stdin, Options{ModelServer: "cpu"})
		expect(t, err == nil, "stdin %q: %v\n%s", stdin, err, rig.out)
		expectContains(t, rig.out.String(), "Which install mode?", "Production: hardened defaults")
		expect(t, rig.runner.has("helm", "upgrade --install kubemoot-operator", "global.mode="+want), "stdin %q: %v", stdin, rig.runner.ran())
	}
}

func TestRerunReplaysTheRecordedMode(t *testing.T) {
	rec := &Record{}
	_ = rec.Add(keyAnswerMode, ModeProduction)
	in := &Installer{}
	in.replay(rec)
	expect(t, in.O.Mode == ModeProduction && in.O.ModeSet, "not replayed: %+v", in.O)
	flagged := &Installer{O: Options{Mode: ModeDemo, ModeSet: true}}
	flagged.replay(rec)
	expect(t, flagged.O.Mode == ModeDemo, "the flag lost to the record: %+v", flagged.O)
}

func TestMootForModeKeepsDemoAndClosesProduction(t *testing.T) {
	const moot = "apiVersion: kubemoot.ai/v1alpha1\nkind: Moot\nmetadata:\n  name: hello\nspec:\n  namespacePattern: \"*\"\n  door:\n    access:\n      allowAnonymous: true\n"
	demo, err := mootForMode(moot, ModeDemo)
	expect(t, err == nil && demo == moot, "demo changed the manifest: %v %q", err, demo)
	prod, err := mootForMode(moot, ModeProduction)
	expect(t, err == nil && strings.Contains(prod, "allowAnonymous: false") && strings.Contains(prod, "namespacePattern") && strings.Contains(prod, "name: hello"), "production: %v %q", err, prod)
	_, err = mootForMode("a: [", ModeProduction)
	expect(t, err != nil, "a manifest that does not parse was accepted")
}

// applied is the stdin of the kubectl apply calls.
func applied(rig *installRig) string {
	var all []string
	for _, c := range *rig.runner.calls {
		if c.Name == "kubectl" && len(c.Args) > 0 && c.Args[0] == "apply" {
			all = append(all, c.Stdin)
		}
	}
	return strings.Join(all, "\n---\n")
}

func TestTheHelloMootIsAnonymousInDemoAndClosedInProduction(t *testing.T) {
	for mode, want := range map[string]string{ModeDemo: "allowAnonymous: true", ModeProduction: "allowAnonymous: false"} {
		rig := newRig(t, "ollama-local", depsOpts{})
		err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Mode: mode})
		expect(t, err == nil, "%s: %v\n%s", mode, err, rig.out)
		expectContains(t, applied(rig), want)
		if mode == ModeProduction {
			expectAbsent(t, applied(rig), "allowAnonymous: true")
		}
	}
}

func askRigAnswering(t *testing.T, fail bool) *installRig {
	t.Helper()
	return newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if !slices.Contains(c.Args, "conversation") {
			return "", nil
		}
		if fail {
			return "", errors.New("the kubeconfig has no bearer token")
		}
		return "Hello from the crew\n", nil
	}})
}

func TestProductionAskUsesTheIdentifiedPath(t *testing.T) {
	rig := askRigAnswering(t, false)
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Mode: ModeProduction, Ask: testQuestion})
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, rig.runner.has("kmoot --context prod conversation ask hello", "-n hello", "-o quiet"), "no identified ask: %v", rig.runner.ran())
	expect(t, !rig.runner.has("/proxy/api/v1/discussions"), "the anonymous service proxy was used")
	expectContains(t, flatten(rig.out.String()), "Hello from the crew", "In production mode the door needs an identified caller")
}

func TestDemoAskKeepsTheServiceProxyAndNoIdentityNote(t *testing.T) {
	rig := askRigAnswering(t, false)
	_ = rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Ask: testQuestion})
	expect(t, !rig.runner.has("conversation ask hello", "-o quiet"), "demo used the identified ask: %v", rig.runner.ran())
	expectAbsent(t, rig.out.String(), "needs an identified caller")
}

func TestProductionAskWithNoIdentitySaysHowToAskAsOne(t *testing.T) {
	rig := askRigAnswering(t, true)
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Mode: ModeProduction, Ask: testQuestion})
	expect(t, err != nil, "the failed ask was not reported")
	msg := message(err)
	for _, want := range []string{"refuses an anonymous caller", "--token-service-account NAMESPACE/NAME", "login", "conversation ask hello"} {
		expect(t, strings.Contains(msg+" "+flatten(rig.out.String()), want), "the message lacks %q: %v", want, err)
	}
}

func TestAValuesFileOrASetWithoutEqualsCannotSetTheMode(t *testing.T) {
	dir := t.TempDir()
	bad, ok := filepath.Join(dir, "bad.yaml"), filepath.Join(dir, "ok.yaml")
	_ = os.WriteFile(bad, []byte("global:\n  mode: production\n"), 0o600)
	_ = os.WriteFile(ok, []byte("global:\n  imageRegistry: x\n"), 0o600)
	err := Options{ValuesFiles: []string{bad}}.validate()
	expect(t, err != nil && strings.Contains(message(err), "--mode"), "a values file set the mode: %v", err)
	expect(t, Options{ValuesFiles: []string{ok}}.validate() == nil, "an ordinary values file was refused")
	expect(t, Options{ValuesFiles: []string{filepath.Join(dir, "missing.yaml")}}.validate() == nil, "an unreadable file is helm's to report")
	expect(t, Options{Sets: []string{"global.mode"}}.validate() != nil, "--set global.mode without = was accepted")
}
