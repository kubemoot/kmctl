package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/output"
	"github.com/kubemoot/kmoot/internal/resource"
	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// addResourceCommands adds `list` and `get` for a kind under a noun command; their
// examples name the noun the commands are reached by.
func addResourceCommands(parent *cobra.Command, f *client.Factory, k resource.Kind) {
	parent.AddCommand(newListCommand(f, parent.Name(), k), newGetCommand(f, parent.Name(), k))
}

// newListCommand builds a `list` subcommand for a kind, under the parent command
// named noun (its examples read `kubectl kmoot <noun> list`).
func newListCommand(f *client.Factory, noun string, k resource.Kind) *cobra.Command {
	var allNS bool
	var outFmt string
	cmd := &cobra.Command{
		Use:     cmdList,
		Aliases: []string{"ls"},
		Short:   fmt.Sprintf("List %s", k.Plural),
		Example: fmt.Sprintf("  kubectl kmoot %s list\n  kubectl kmoot %s list -A -o yaml", noun, noun),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkTableOutput(outFmt); err != nil {
				return err
			}
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			list, err := resource.List(cmd.Context(), dc, k, f.Namespace(), allNS)
			if err != nil {
				return err
			}
			mootOf := mootsFor(cmd, f, k, list.Items)
			if outFmt != "" && outFmt != outputWide {
				return output.Print(cmd.OutOrStdout(), output.Format(outFmt), list)
			}
			if len(list.Items) == 0 {
				if allNS {
					_, err = fmt.Fprintf(cmd.ErrOrStderr(), "No %s found.\n", k.Plural)
				} else {
					_, err = fmt.Fprintf(cmd.ErrOrStderr(), "No %s found in %s namespace.\n", k.Plural, f.Namespace())
				}
				return err
			}
			return renderTable(cmd.OutOrStdout(), k, list.Items, allNS, outFmt, mootOf)
		},
	}
	cmd.Flags().BoolVarP(&allNS, "all-namespaces", "A", false, "List across all namespaces")
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", tableFlagHelp)
	return cmd
}

// completeNames returns a shell-completion function that lists object names of a
// kind, so `kubectl kmoot crew get <TAB>` completes crew names. It degrades to no
// completion when the cluster is unreachable.
func completeNames(f *client.Factory, k resource.Kind) func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
		if len(args) != 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		dc, err := f.Dynamic()
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		list, err := resource.List(cmd.Context(), dc, k, f.Namespace(), false)
		if err != nil {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}
		var names []string
		for i := range list.Items {
			if n := list.Items[i].GetName(); strings.HasPrefix(n, toComplete) {
				names = append(names, n)
			}
		}
		return names, cobra.ShellCompDirectiveNoFileComp
	}
}

// newGetCommand builds a `get NAME` subcommand for a kind. Default output is a
// single-row table (kubectl-consistent); -o yaml|json|kyaml prints the full object.
func newGetCommand(f *client.Factory, noun string, k resource.Kind) *cobra.Command {
	var outFmt string
	cmd := &cobra.Command{
		Use:               "get NAME",
		Short:             fmt.Sprintf("Get %s by name", withArticle(k.Singular)),
		Example:           fmt.Sprintf("  kubectl kmoot %s get NAME\n  kubectl kmoot %s get NAME -o yaml", noun, noun),
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNames(f, k),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkTableOutput(outFmt); err != nil {
				return err
			}
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			obj, err := resource.Get(cmd.Context(), dc, k, f.Namespace(), args[0])
			if err != nil {
				return err
			}
			return printObject(cmd.OutOrStdout(), k, obj, outFmt, mootsFor(cmd, f, k, []unstructured.Unstructured{*obj}))
		},
	}
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", tableFlagHelp)
	return cmd
}

// printObject writes one object: the full object for -o yaml|json|kyaml, otherwise
// its table row followed by the kind's details, if it has any.
func printObject(w io.Writer, k resource.Kind, obj *unstructured.Unstructured, outFmt string, mootOf map[string]string) error {
	if outFmt != "" && outFmt != outputWide {
		return output.Print(w, output.Format(outFmt), obj)
	}
	if err := renderTable(w, k, []unstructured.Unstructured{*obj}, false, outFmt, mootOf); err != nil {
		return err
	}
	if k.Details == nil {
		return nil
	}
	return k.Details(w, obj.Object)
}

// outputWide is the -o value that prints the table with more columns.
const outputWide = "wide"

// tableFlagHelp is the -o help of commands that print a table by default.
var tableFlagHelp = output.FormatHelp("table") + "; wide adds columns to the table"

// renderTable prints the kind's table: -o wide adds the kind's wide columns.
func renderTable(w io.Writer, k resource.Kind, items []unstructured.Unstructured, withNamespace bool, outFmt string, mootOf map[string]string) error {
	return resource.RenderTableWith(w, k, items, withNamespace, outFmt == outputWide, mootOf)
}

// mootsFor names each namespace's Moot for the table of a kind that shows a MOOT column (a crew's
// Moot is the Moot whose status.namespace is the crew's namespace). It asks only when the table is
// printed and the items are there to show; when the Moots cannot be listed the column shows <none>
// and stderr says why, because the crews are still worth listing.
func mootsFor(cmd *cobra.Command, f *client.Factory, k resource.Kind, items []unstructured.Unstructured) map[string]string {
	if !k.ShowsMoot() || len(items) == 0 {
		return nil
	}
	moots, err := f.Moots(cmd.Context())
	if err != nil {
		writeLine(cmd.ErrOrStderr(), "The MOOT column is empty: the Moots could not be listed ("+err.Error()+")")
		return nil
	}
	return resource.MootsByNamespace(moots)
}

// checkTableOutput is checkOutput for a command whose table has a wide form.
func checkTableOutput(outFmt string) error {
	if outFmt == outputWide {
		return nil
	}
	return checkOutput(outFmt)
}

// checkDataOutput is checkOutput for a command whose result is one document: yaml, json or kyaml.
func checkDataOutput(outFmt string) error {
	if outFmt == "" {
		return nil
	}
	return usageOf(output.ValidateData(output.Format(outFmt)))
}

// checkOutput rejects an unsupported -o before kmoot calls the cluster; empty is
// the table.
func checkOutput(outFmt string) error {
	if outFmt == "" {
		return nil
	}
	return usageOf(output.Validate(output.Format(outFmt)))
}

// withArticle prefixes a singular noun with "a", or "an" before a vowel.
func withArticle(noun string) string {
	if noun != "" && strings.ContainsRune("aeiouAEIOU", rune(noun[0])) {
		return "an " + noun
	}
	return "a " + noun
}
