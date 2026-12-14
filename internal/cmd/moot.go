package cmd

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/kubemoot/kmctl/internal/client"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/output"
	"github.com/kubemoot/kmctl/internal/resource"
	"github.com/kubemoot/kmctl/internal/selfcmd"
	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// maxLabelLength is the longest DNS label: a Moot's name, and the namespace its pattern makes.
const maxLabelLength = 63

var (
	// dnsLabel is a DNS-1123 label: the form of a Moot's name and of the namespace it owns.
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	// namespacePatternChars are the characters a namespace pattern may hold, the one * included.
	namespacePatternChars = regexp.MustCompile(`^[-a-z0-9*]+$`)
)

// Moot origins the operator records in status.namespaceOrigin: only these namespaces go with the Moot.
// The operator module kmoot is built against does not export them yet, so they are named here; the
// rest of kmoot reads a Moot as plain unstructured data.
const (
	originCreated = "created"
	originAdopted = "adopted"
)

// newMootCommand groups the Moot commands. A Moot is cluster scoped and owns one namespace, which
// the operator creates and deletes with it.
func newMootCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "moot",
		Short: "List, get, describe, create and delete Moots",
		Long: `A Moot is a project's durable layer: cluster scoped, named for the project, and owning one
namespace that the Kubemoot operator creates and deletes with it. Its crews, memory and store live in
that namespace.

You need no cluster-wide right on moots: "kubectl kmoot moot list" asks the operator, as you, which Moots
have a namespace you may view.`,
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newMootListCommand(f), newMootGetCommand(f), newMootDescribeCommand(f), newMootCreateCommand(f), newMootDeleteCommand(f))
	return cmd
}

func newMootListCommand(f *client.Factory) *cobra.Command {
	var outFmt string
	cmd := &cobra.Command{
		Use:     cmdList,
		Aliases: []string{"ls"},
		Short:   "List the Moots whose namespace you may view",
		Long: `List Moots through the operator's reports API, as you: only the Moots whose namespace you may
view are listed, and a Moot with no namespace yet is not. Where that API is not installed, the
cluster's own list of Moots is read, which takes the right to list moots.`,
		Example: "  kubectl kmoot moot list\n  kubectl kmoot moot list -o yaml",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkTableOutput(outFmt); err != nil {
				return err
			}
			moots, err := f.Moots(cmd.Context())
			if err != nil {
				return explainMootError(err)
			}
			if outFmt != "" && outFmt != outputWide {
				return output.Print(cmd.OutOrStdout(), output.Format(outFmt), mootList(moots))
			}
			if len(moots) == 0 {
				_, err = fmt.Fprintln(cmd.ErrOrStderr(), "No Moots found.")
				return err
			}
			return renderTable(cmd.OutOrStdout(), resource.Moot, moots, false, outFmt, nil)
		},
	}
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", tableFlagHelp)
	return cmd
}

// mootList is the list as it is printed for -o yaml and json.
func mootList(moots []unstructured.Unstructured) *unstructured.UnstructuredList {
	return &unstructured.UnstructuredList{
		Object: map[string]any{keyAPIVersion: client.KubemootGroup + "/v1alpha1", keyKind: "MootList"},
		Items:  moots,
	}
}

// noMootsMessage is what a cluster whose Kubemoot has no Moot resource type is told.
const noMootsMessage = "This cluster's Kubemoot has no Moots; Moots need Kubemoot 0.98 or later"

// mootsUnsupported reports whether err says the cluster does not serve the Moot resource: the API
// server answers a resource it does not have with a 404 that names no object.
func mootsUnsupported(err error) bool {
	var se *apierrors.StatusError
	if !errors.As(err, &se) || !apierrors.IsNotFound(err) {
		return false
	}
	d := se.Status().Details
	return d == nil || d.Name == ""
}

// explainMootError explains a failed Moot call: a cluster without Moots, or a refusal to list them.
func explainMootError(err error) error {
	if mootsUnsupported(err) || meta.IsNoMatchError(err) {
		return clierr.New(noMootsMessage, "Check the installed release with: kubectl kmoot version", err)
	}
	return explainMootList(err)
}

func explainMootList(err error) error {
	if client.IsMootListForbidden(err) {
		return clierr.New("the Moots could not be listed for you",
			"The reports API lists the Moots whose namespace you may view; it takes list on moots in the reports.kubemoot.ai group, which the operator chart grants to signed-in users", err)
	}
	return err
}

// validateMoot checks a Moot's name and namespace pattern before anything is sent, with the words the
// API server's refusal would not use.
func validateMoot(name, pattern string) error {
	if len(name) > maxLabelLength || !dnsLabel.MatchString(name) {
		return usageError{fmt.Errorf("the Moot name %q must be a DNS label: lowercase letters, digits and hyphens, starting and ending with a letter or digit, at most %d characters", name, maxLabelLength)}
	}
	if pattern == "" {
		return nil
	}
	if strings.Count(pattern, "*") != 1 || !namespacePatternChars.MatchString(pattern) {
		return usageError{fmt.Errorf("--namespace-pattern %q must hold lowercase letters, digits and hyphens and exactly one *, which stands for the Moot's name", pattern)}
	}
	if ns := strings.Replace(pattern, "*", name, 1); len(ns) > maxLabelLength || !dnsLabel.MatchString(ns) {
		return usageError{fmt.Errorf("--namespace-pattern %q gives %q for Moot %q, which is not a valid namespace name (a DNS label of at most %d characters)", pattern, ns, name, maxLabelLength)}
	}
	return nil
}

// mootManifest is a new Moot: only the namespace pattern is set, so every other setting is the
// secure default (identity required, no person memory, its own bus account and store).
func mootManifest(name, pattern string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{
		keyAPIVersion: client.KubemootGroup + "/v1alpha1",
		keyKind:       "Moot",
		keyMetadata:   map[string]any{"name": name},
	}}
	if pattern != "" {
		_ = unstructured.SetNestedField(obj.Object, pattern, keySpec, "namespacePattern")
	}
	return obj
}

func newMootGetCommand(f *client.Factory) *cobra.Command {
	var outFmt string
	cmd := &cobra.Command{
		Use:   "get NAME",
		Short: "Get a Moot by name",
		Long: `Get prints one Moot: its name, the namespace it owns, whether it is ready and the address of its
door. Like "moot list" it asks the operator, as you, so it finds only a Moot whose namespace you may
view (or one you may read directly).`,
		Example:           "  kubectl kmoot moot get pilot\n  kubectl kmoot moot get pilot -o yaml\n  kubectl kmoot moot get pilot -o name",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMootNames(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkTableOutput(outFmt); err != nil {
				return err
			}
			moot, err := findMoot(cmd, f, args[0])
			if err != nil {
				return err
			}
			return printObject(cmd.OutOrStdout(), resource.Moot, moot, outFmt, nil)
		},
	}
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", tableFlagHelp)
	return cmd
}

func newMootCreateCommand(f *client.Factory) *cobra.Command {
	var pattern string
	var dryRun bool
	cmd := &cobra.Command{
		Use:         "create NAME",
		Annotations: changesState(),
		Short:       "Create a Moot; the operator creates its namespace",
		Long: `Create a Moot named for the project. The operator creates the namespace the Moot owns and
reports it in the Moot's status; kmoot never creates a namespace.

NAME is a DNS label (at most 63 characters). --namespace-pattern names the namespace: the one * in it
stands for the Moot's name, so "moot-*" gives moot-NAME. Left out, the install's default applies, which
is * (the namespace is named NAME). The pattern cannot change afterwards.

The Moot has the secure defaults: identity required, no memory about people, its own bus account and
store. Create refuses to replace a Moot that exists. Change a Moot's settings by applying its manifest
("kubectl kmoot apply -f moot.yaml").`,
		Example: `  kubectl kmoot moot create pilot
  kubectl kmoot moot create pilot --namespace-pattern 'moot-*'
  kubectl kmoot moot create pilot --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateMoot(args[0], pattern); err != nil {
				return err
			}
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			opts := metav1.CreateOptions{}
			if dryRun {
				opts.DryRun = []string{metav1.DryRunAll}
			}
			if _, err := dc.Resource(client.MootGVR).Create(cmd.Context(), mootManifest(args[0], pattern), opts); err != nil {
				return explainMootError(err)
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "moot/%s created%s\n", args[0], dryRunSuffix(dryRun)); err != nil {
				return err
			}
			if dryRun {
				return nil
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), selfcmd.Rewrite("The operator creates its namespace; see it with: kubectl kmoot moot list"))
			return err
		},
	}
	preflight(cmd, func(_ *cobra.Command, args []string) error { return validateMoot(args[0], pattern) })
	cmd.Flags().StringVar(&pattern, "namespace-pattern", "", "Name of the Moot's namespace, with one * for the Moot's name (default: the install's, normally *)")
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

func newMootDeleteCommand(f *client.Factory) *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:         "delete NAME",
		Annotations: changesState(),
		Short:       "Delete a Moot, its crews, its data and the namespace it created",
		Long: `Delete a Moot. The operator then deletes the Moot's crews, everything they and the Moot
store (memory, conversations), and the namespace it created. There is no way back.

kubectl kmoot lists the crews and says what goes, and asks first; answer y to go on. Export the memory you
want to keep before you answer: "kubectl kmoot memory export CREW -n NAMESPACE --scope moot". Pass --yes to skip
the question (scripts), or --dry-run to have the API server check the delete and change nothing.

You need the right to delete that Moot. A namespace the Moot only uses (the default Moot the operator
makes for a namespace that had crews) is kept.`,
		Example: `  kubectl kmoot moot delete pilot
  kubectl kmoot moot delete pilot --dry-run
  kubectl kmoot moot delete pilot --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			moot, err := findMoot(cmd, f, args[0])
			if err != nil {
				return err
			}
			if !dryRun {
				writeLine(cmd.ErrOrStderr(), deleteMootNotice(moot))
				if err := confirmChange(cmd, yes, deleteMootQuestion(moot)); err != nil {
					return err
				}
			}
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			opts := metav1.DeleteOptions{}
			if dryRun {
				opts.DryRun = []string{metav1.DryRunAll}
			}
			if err := dc.Resource(client.MootGVR).Delete(cmd.Context(), moot.GetName(), opts); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "moot/%s deleted%s\n", moot.GetName(), dryRunSuffix(dryRun))
			return err
		},
		ValidArgsFunction: completeMootNames(f),
	}
	addYesFlag(cmd, &yes)
	addDryRunFlag(cmd, &dryRun)
	return cmd
}

// findMoot finds the Moot by its own name among the Moots the caller may see. The reports API leaves
// out a Moot that has no namespace yet (still being created, or refused), so a Moot the list misses
// is read by name: one that never got a namespace can still be deleted by whoever may delete it.
func findMoot(cmd *cobra.Command, f *client.Factory, name string) (*unstructured.Unstructured, error) {
	moots, err := f.Moots(cmd.Context())
	if err != nil {
		return nil, explainMootError(err)
	}
	for i := range moots {
		if moots[i].GetName() == name {
			return &moots[i], nil
		}
	}
	if dc, derr := f.Dynamic(); derr == nil {
		if moot, gerr := dc.Resource(client.MootGVR).Get(cmd.Context(), name, metav1.GetOptions{}); gerr == nil {
			return moot, nil
		}
	}
	return nil, clierr.New(fmt.Sprintf("no Moot named %q that you may see", name),
		"List the Moots you may view with: kubectl kmoot moot list", nil)
}

func completeMootNames(f *client.Factory) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) != 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		moots, err := f.Moots(cmd.Context())
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var names []string
		for i := range moots {
			if n := moots[i].GetName(); strings.HasPrefix(n, toComplete) {
				names = append(names, n)
			}
		}
		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

// mootCrews are the names of the crews the Moot reports in its status.
func mootCrews(moot *unstructured.Unstructured) []string {
	crews, _, _ := unstructured.NestedSlice(moot.Object, "status", "crews")
	var names []string
	for _, c := range crews {
		if m, ok := c.(map[string]any); ok {
			if n, _ := m["name"].(string); n != "" {
				names = append(names, n)
			}
		}
	}
	return names
}

// ownsNamespace reports whether deleting the Moot deletes its namespace: only one it created or was
// told to adopt.
func ownsNamespace(moot *unstructured.Unstructured) bool {
	origin, _, _ := unstructured.NestedString(moot.Object, "status", "namespaceOrigin")
	return origin == originCreated || origin == originAdopted
}

// deleteMootNotice says what deleting the Moot takes with it, and how to keep the memory first.
func deleteMootNotice(moot *unstructured.Unstructured) string {
	ns, _, _ := unstructured.NestedString(moot.Object, "status", "namespace")
	crews := mootCrews(moot)
	var b strings.Builder
	fmt.Fprintf(&b, "Moot %s serves ", moot.GetName())
	if len(crews) == 0 {
		b.WriteString("no crews")
	} else {
		fmt.Fprintf(&b, "%d crew(s): %s", len(crews), strings.Join(crews, ", "))
	}
	b.WriteString(". Deleting it deletes those crews and all their data in the Moot")
	if ownsNamespace(moot) {
		fmt.Fprintf(&b, ", and the namespace %s it owns", ns)
	} else if ns != "" {
		fmt.Fprintf(&b, "; the namespace %s only uses stays", ns)
	}
	b.WriteString(". There is no way back.")
	if len(crews) > 0 && ns != "" {
		fmt.Fprintf(&b, "\nTo keep its memory, export it first: %s memory export %s -n %s --scope moot", selfcmd.Name(), crews[0], ns)
	}
	return b.String()
}

func deleteMootQuestion(moot *unstructured.Unstructured) string {
	return "Delete Moot " + moot.GetName() + " and what it owns?"
}
