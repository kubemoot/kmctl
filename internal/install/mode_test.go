package install

import (
	"context"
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
