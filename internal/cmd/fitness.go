package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/dashboard"
	"github.com/kubemoot/kmctl/internal/manifest"
	"github.com/kubemoot/kmctl/internal/output"
	"github.com/kubemoot/kmctl/internal/resource"
	"github.com/kubemoot/kmctl/internal/selfcmd"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// newFitnessCommand groups the fitness subcommands.
func newFitnessCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "fitness",
		Short:   "Run and inspect crew fitness suites",
		Aliases: []string{"fit"},
		Args:    cobra.NoArgs,
	}
	addResourceCommands(cmd, f, resource.CrewFitnessSuite)
	cmd.AddCommand(newScenariosCommand(f))
	cmd.AddCommand(newRunCommand(f))
	cmd.AddCommand(newDownloadCommand(f))
	addSuiteControlCommands(cmd, f, f.Dynamic)
	return cmd
}

// newDownloadCommand fetches a suite's XLSX artifact from the dashboard's
// artifact endpoint through a port-forward to its pod (kubeconfig creds, no
// direct NATS object-store access). The dashboard Service is found by label.
func newDownloadCommand(f *client.Factory) *cobra.Command {
	var outFile, dashNS, dashSvc string
	cmd := &cobra.Command{
		Use:   "download SUITE",
		Short: "Download a fitness suite's XLSX artifact",
		Long: `Download fetches a fitness suite's XLSX artifact from the Kubemoot dashboard
through a port-forward to its pod, as kubectl port-forward does, which works
under any network policy. The dashboard Service is found in
--dashboard-namespace by its labels (` + dashboard.Selector + `);
--dashboard-service names it instead.`,
		Example: `  kubectl kmoot fitness download demo-starter
  kubectl kmoot fitness download demo-starter --output-file results.xlsx
  kubectl kmoot fitness download demo-starter --dashboard-namespace ops --dashboard-service my-dashboard`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			suite := args[0]
			if err := checkPath(cmd, outputFileFlag, outFile); err != nil {
				return err
			}
			cs, err := f.Clientset()
			if err != nil {
				return err
			}
			data, err := dashboard.DownloadArtifact(cmd.Context(), cs.CoreV1().Services(dashNS), f.ServiceClient, dashNS, dashSvc, f.Namespace(), suite)
			if err != nil {
				return err
			}
			if outFile == "" {
				outFile = suite + ".xlsx"
			}
			if err := os.WriteFile(outFile, data, 0o644); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "wrote %s (%d bytes)\n", outFile, len(data))
			return err
		},
	}
	outputFileFlag.add(cmd.Flags(), &outFile, "", "File to write (default <suite>.xlsx)")
	cmd.Flags().StringVar(&dashNS, "dashboard-namespace", "kubemoot", "Namespace of the Kubemoot dashboard Service")
	cmd.Flags().StringVar(&dashSvc, "dashboard-service", "", "Name of the dashboard Service (default: found by label)")
	return cmd
}

func newScenariosCommand(f *client.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "scenarios SUITE",
		Short: "List the scenarios in a fitness suite",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dc, err := f.Dynamic()
			if err != nil {
				return err
			}
			suite, err := resource.Get(cmd.Context(), dc, resource.CrewFitnessSuite, f.Namespace(), args[0])
			if err != nil {
				return err
			}
			refs := scriptTestRefs(suite)
			if len(refs) == 0 {
				_, err = fmt.Fprintln(cmd.ErrOrStderr(), "no scenarios found in suite")
				return err
			}
			out := output.NewWriter(cmd.OutOrStdout())
			for _, r := range refs {
				out.Printf("%s\n", r)
			}
			return out.Err()
		},
	}
}

func newRunCommand(f *client.Factory) *cobra.Command {
	var scenario string
	var filename string
	var timeout time.Duration
	var tier tierRun
	cmd := &cobra.Command{
		Use:         "run [SUITE]",
		Annotations: changesState(),
		Short:       "Run a fitness suite (or one scenario) and wait for completion",
		Long: `Run waits for a fitness suite's iterations to finish (phase Completed, or
Cancelled when the suite is stopped), printing progress. The deferred judge scores
the run after that: when run returns while the judge is still scoring, it says so,
and kubectl kmoot fitness get shows the judge's progress and scores from the suite's status.
The exit code is 0 when every iteration passed its gates (the deterministic
assertions), and 1 when the suite failed: an iteration failed or could not run, the
tool smoke failed, or the suite was stopped. The reason is printed. It is also 1 on
a timeout or an API error. The judge's score is separate and does not change the
exit code. Name an
existing suite, or apply one from a manifest with -f; run then waits in the
namespace the manifest was applied to (its own, else -n, else the kubeconfig default).
With --scenario NAME, only that one scenario runs: a single CrewFitness is created
from the suite's matching script, useful for iterating on one scenario.

With --tier smoke|standard|full and --crew NAME, run creates a suite that runs that tier
of the crew's own scenarios (the ConfigMap NAME-fitness in the namespace) and waits for
it. Smoke takes every call path in a few scenarios, for a change to plumbing; standard is
what a change to crew behavior is gated on; full is every scenario. The operator picks
the scenarios when the suite starts and records them, with the paths the run exercised,
in the suite's status (kubectl kmoot fitness get SUITE -o yaml).`,
		Example: `  kubectl kmoot fitness run demo-starter
  kubectl kmoot fitness run -f suite.yaml
  kubectl kmoot fitness run demo-starter --scenario smoke-hello --timeout 10m
  kubectl kmoot fitness run --tier smoke --crew demo -n crew-demo`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dc, err := f.Dynamic()
			if err != nil {
				return err
			}
			if tier.tier == "" && tier.dryRun {
				return fmt.Errorf("--dry-run applies to --tier only")
			}
			if tier.tier != "" {
				return runTier(cmd, f, dc, tier, tierContext{args: args, filename: filename, scenario: scenario, timeout: timeout})
			}
			suiteName, ns, err := resolveRunSuite(cmd, f, dc, args, filename)
			if err != nil {
				return err
			}
			run := fitnessRun{dc: dc, ns: ns, w: cmd.OutOrStdout(), timeout: timeout}
			if scenario == "" {
				return run.suite(cmd.Context(), suiteName)
			}
			return run.scenario(cmd.Context(), suiteName, scenario)
		},
	}
	cmd.Flags().StringVar(&scenario, "scenario", "", "Run only this scenario (by testRef) as a single CrewFitness")
	cmd.Flags().StringVarP(&filename, "filename", "f", "", "Apply a CrewFitnessSuite manifest, then run it")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "Max time to wait for completion")
	cmd.Flags().StringVar(&tier.tier, "tier", "", "Run a tier of the crew's scenarios as a new suite: "+strings.Join(fitnessTiers, ", "))
	cmd.Flags().StringVar(&tier.crew, flagCrew, "", "With --tier: the crew whose scenarios the tier selects")
	cmd.Flags().StringVar(&tier.name, "name", "", "With --tier: the suite's name (default: generated from the crew and tier)")
	cmd.Flags().IntVar(&tier.iterations, "iterations", 1, "With --tier: how many times each scenario runs")
	addDryRunFlag(cmd, &tier.dryRun)
	_ = cmd.RegisterFlagCompletionFunc("tier", cobra.FixedCompletions(fitnessTiers, cobra.ShellCompDirectiveNoFileComp))
	return cmd
}

// tierContext is what a tier run takes from the command line besides the tier flags.
type tierContext struct {
	args     []string
	filename string
	scenario string
	timeout  time.Duration
}

// runTier creates a suite for the tier and waits for it like a named suite.
func runTier(cmd *cobra.Command, f *client.Factory, dc dynamic.Interface, tier tierRun, tc tierContext) error {
	if err := tier.validate(tc.args, tc.filename, tc.scenario); err != nil {
		return err
	}
	ns := f.Namespace()
	name, err := tier.start(cmd, dc, ns)
	if err != nil || tier.dryRun {
		return err
	}
	return fitnessRun{dc: dc, ns: ns, w: cmd.OutOrStdout(), timeout: tc.timeout}.suite(cmd.Context(), name)
}

// fitnessRun waits on a fitness run in one namespace, printing its progress to w.
type fitnessRun struct {
	dc      dynamic.Interface
	ns      string
	w       io.Writer
	timeout time.Duration
}

// suite waits for the named suite's iterations to finish, then says whether the
// judge is still scoring it.
func (r fitnessRun) suite(ctx context.Context, name string) error {
	done, err := pollPhase(ctx, r.dc, resource.CrewFitnessSuite, r.ns, name, r.w, r.timeout)
	if err != nil {
		return err
	}
	if err := printJudgeHint(r.w, done); err != nil {
		return err
	}
	return suiteVerdict(done)
}

// scenario runs one of the suite's scripts as a single CrewFitness and waits for it.
func (r fitnessRun) scenario(ctx context.Context, suiteName, scenario string) error {
	suite, err := resource.Get(ctx, r.dc, resource.CrewFitnessSuite, r.ns, suiteName)
	if err != nil {
		return err
	}
	content, ok := findScript(suite, scenario)
	if !ok {
		return fmt.Errorf("scenario %q not found in suite %q (see: kubectl kmoot fitness scenarios %s)", scenario, suiteName, suiteName)
	}
	crewRef, _, _ := unstructured.NestedString(suite.Object, keySpec, "crewRef")
	cf := buildCrewFitness(suiteName, scenario, crewRef, content)
	created, err := r.dc.Resource(resource.CrewFitness.GVR()).Namespace(r.ns).Create(ctx, cf, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("create single-scenario run: %w", err)
	}
	if _, err := fmt.Fprintf(r.w, "running scenario %q as crewfitness/%s\n", scenario, created.GetName()); err != nil {
		return err
	}
	done, err := pollPhase(ctx, r.dc, resource.CrewFitness, r.ns, created.GetName(), r.w, r.timeout)
	if err != nil {
		return err
	}
	return scenarioVerdict(done, scenario)
}

// resolveRunSuite returns the suite name and namespace to run: from -f (apply the
// manifest and use the CrewFitnessSuite it contains, in the namespace it was
// applied to) or from the SUITE argument (in the -n / kubeconfig namespace).
func resolveRunSuite(cmd *cobra.Command, f *client.Factory, dc dynamic.Interface, args []string, filename string) (name, ns string, err error) {
	if filename == "" {
		if len(args) != 1 {
			return "", "", fmt.Errorf("provide a SUITE name or -f FILE")
		}
		return args[0], f.Namespace(), nil
	}
	if len(args) > 0 {
		return "", "", fmt.Errorf("provide either a SUITE name or -f, not both")
	}
	suite, err := applyRunManifest(cmd, f, dc, filename)
	if err != nil {
		return "", "", err
	}
	ns = suite.GetNamespace()
	if ns == "" {
		ns = f.Namespace()
	}
	return suite.GetName(), ns, nil
}

// applyRunManifest applies every object in the manifest and returns its
// CrewFitnessSuite.
func applyRunManifest(cmd *cobra.Command, f *client.Factory, dc dynamic.Interface, filename string) (*unstructured.Unstructured, error) {
	mapper, err := f.RESTMapper()
	if err != nil {
		return nil, err
	}
	objs, err := manifest.FromPath(filename, cmd.InOrStdin())
	if err != nil {
		return nil, err
	}
	var suite *unstructured.Unstructured
	for i := range objs {
		if err := applyObject(cmd.Context(), dc, mapper, objs[i], applyOpts{defaultNS: f.Namespace()}, cmd.OutOrStdout()); err != nil {
			return nil, err
		}
		if objs[i].GetKind() == "CrewFitnessSuite" {
			suite = &objs[i]
		}
	}
	if suite == nil {
		return nil, fmt.Errorf("no CrewFitnessSuite found in %q", filename)
	}
	return suite, nil
}

// scriptTestRefs returns the testRef of each script in a suite.
func scriptTestRefs(suite *unstructured.Unstructured) []string {
	scripts, _, _ := unstructured.NestedSlice(suite.Object, keySpec, "scripts")
	refs := make([]string, 0, len(scripts))
	for _, s := range scripts {
		if m, ok := s.(map[string]any); ok {
			if ref, ok := m["testRef"].(string); ok {
				refs = append(refs, ref)
			}
		}
	}
	return refs
}

// findScript returns the testContent of the script whose testRef matches name.
func findScript(suite *unstructured.Unstructured, name string) (string, bool) {
	scripts, _, _ := unstructured.NestedSlice(suite.Object, keySpec, "scripts")
	for _, s := range scripts {
		m, ok := s.(map[string]any)
		if !ok || m["testRef"] != name {
			continue
		}
		content, _ := m["testContent"].(string)
		return content, true
	}
	return "", false
}

func buildCrewFitness(suite, scenario, crewRef, testContent string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		keyAPIVersion: "kubemoot.ai/v1alpha1",
		keyKind:       "CrewFitness",
		keyMetadata:   map[string]any{"generateName": fmt.Sprintf("%s-%s-kmoot-", suite, scenario)},
		keySpec: map[string]any{
			"crewRef":     crewRef,
			"testRef":     scenario,
			"testContent": testContent,
		},
	}}
}

func isTerminalPhase(phase string) bool {
	switch phase {
	case "Completed", "Cancelled", "Passed", phaseFailed, phaseError, "ToolSmokeFailed":
		return true
	default:
		return false
	}
}

// pollEvery is how often pollPhase reads the object while it waits.
var pollEvery = 3 * time.Second

// pollPhase polls an object's status.phase until terminal or timeout, printing
// progress lines (phase + iteration progress where present), and returns the
// object as last read. The timeout is a deadline on the whole wait, the last read included: a read
// that would end after it is cut at it, and a sleep never runs past it, so the command ends when
// --timeout says and not up to one poll later.
func pollPhase(ctx context.Context, dc dynamic.Interface, kind resource.Kind, ns, name string, w io.Writer, timeout time.Duration) (*unstructured.Unstructured, error) {
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	last, phase := "", ""
	for {
		obj, err := resource.Get(ctx, dc, kind, ns, name)
		if err != nil {
			return nil, waitEnded(parent, ctx, err, kind, name, phase, timeout)
		}
		phase, _, _ = unstructured.NestedString(obj.Object, "status", "phase")
		if line := progressLine(obj, phase); line != last {
			if _, werr := fmt.Fprintln(w, line); werr != nil {
				return nil, werr
			}
			last = line
		}
		if isTerminalPhase(phase) {
			return obj, nil
		}
		select {
		case <-ctx.Done():
			return nil, waitEnded(parent, ctx, ctx.Err(), kind, name, phase, timeout)
		case <-time.After(pollEvery):
		}
	}
}

// waitEnded is the error of a wait that stopped: the timeout, named with the phase last seen,
// when its deadline is what ended it; else the error as it was (a cancelled command, a failed read).
func waitEnded(parent, deadline context.Context, err error, kind resource.Kind, name, phase string, timeout time.Duration) error {
	if parent.Err() == nil && deadline.Err() != nil {
		return fmt.Errorf("timed out after %s waiting for %s/%s (phase=%q)", timeout, kind.Singular, name, phase)
	}
	if parent.Err() != nil {
		return parent.Err()
	}
	return err
}

// printJudgeHint tells the reader when a finished suite's judge is still to
// score it (status.judge.phase Pending or Judging), and where the scores show.
func printJudgeHint(w io.Writer, suite *unstructured.Unstructured) error {
	phase, _, _ := unstructured.NestedString(suite.Object, "status", "judge", "phase")
	if phase != "Pending" && phase != "Judging" {
		return nil
	}
	_, err := fmt.Fprintf(w, "The judge is still scoring this run (judge %s); %s fitness get %s shows its progress and scores.\n",
		phase, selfcmd.Name(), suite.GetName())
	return err
}

func progressLine(obj *unstructured.Unstructured, phase string) string {
	if phase == "" {
		phase = "Pending"
	}
	done, ok1, _ := unstructured.NestedInt64(obj.Object, "status", "iterationsCompleted")
	total, ok2, _ := unstructured.NestedInt64(obj.Object, "status", "iterationsTotal")
	if ok1 && ok2 && total > 0 {
		passed, _, _ := unstructured.NestedInt64(obj.Object, "status", "passed")
		failed, _, _ := unstructured.NestedInt64(obj.Object, "status", "failed")
		return fmt.Sprintf("%-10s %d/%d done  (gates passed %d, failed %d)", phase, done, total, passed, failed)
	}
	return phase
}
