package cmd

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/output"
)

// The archetype kinds and the PromptModule labels the operator writes for their files. The names are the
// operator's: the layers come from operator/internal/promptlayers (LayerMootArchetype, LayerCrewArchetype)
// and the labels from the operator chart's templates/archetypes.yaml, and a change there is a change here.
const (
	kindMootArchetype = "MootArchetype"
	kindCrewArchetype = "CrewArchetype"

	layerMootArchetype = "moot-archetype"
	layerCrewArchetype = "crew-archetype"

	labelLayer     = "kubemoot.ai/layer"
	labelArchetype = "kubemoot.ai/archetype"
	labelRole      = "kubemoot.ai/role"

	apiGroup   = "kubemoot.ai"
	apiVersion = "v1alpha1"

	flagOperatorNamespace = "operator-namespace"
	cmdArchetype          = "archetype"
	resourcePromptModules = "promptmodules"
	archetypeCellNone     = "-"
)

// archetypeRow is one archetype as `archetype list` shows it.
type archetypeRow struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Description string   `json:"description"`
	Roles       []string `json:"roles"`
	Signals     []string `json:"signals"`
	Files       []string `json:"files"`
}

// archetypeKinds says which PromptModule layer holds the files of each archetype kind, and the resource
// that declares the archetype.
var archetypeKinds = []struct {
	kind, layer, resource string
}{
	{kindMootArchetype, layerMootArchetype, "mootarchetypes"},
	{kindCrewArchetype, layerCrewArchetype, "crewarchetypes"},
}

// newArchetypeCommand groups the archetype subcommands.
func newArchetypeCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:     cmdArchetype,
		Short:   "List the archetypes that coordinate a Moot's crews and a crew's agents",
		Aliases: []string{"archetypes"},
		Args:    cobra.NoArgs,
	}
	cmd.AddCommand(newArchetypeListCommand(f))
	return cmd
}

func newArchetypeListCommand(f *client.Factory) *cobra.Command {
	var opNamespace, outFmt string
	cmd := &cobra.Command{
		Use:   cmdList,
		Short: "List the MootArchetypes and CrewArchetypes: name, kind, roles, signals and files",
		Long: "List the archetypes installed in the cluster. A MootArchetype coordinates the crews of a Moot; a\n" +
			"CrewArchetype coordinates the agents of a crew. Each is a directory of markdown in a Kubemoot chart: the\n" +
			"resource holds the meta the operator enforces, and its files are PromptModules the operator reads from\n" +
			"the operator's namespace. The files column names each file; a file written for one role reads role/file.",
		Example: "  kubectl kmoot archetype list\n  kubectl kmoot archetype list -o yaml",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOutput(outFmt); err != nil {
				return err
			}
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			rows, err := listArchetypes(cmd.Context(), dc, opNamespace)
			if err != nil {
				return err
			}
			if outFmt != "" {
				return output.Print(cmd.OutOrStdout(), output.Format(outFmt), rows)
			}
			if len(rows) == 0 {
				_, err = fmt.Fprintln(cmd.ErrOrStderr(), "No archetypes found.")
				return err
			}
			return writeArchetypes(cmd.OutOrStdout(), rows)
		},
	}
	cmd.Flags().StringVar(&opNamespace, flagOperatorNamespace, defaultOperatorNamespace, "Namespace of the Kubemoot operator, where the archetypes' files are")
	cmd.Flags().StringVarP(&outFmt, "output", "o", "", output.FormatHelp("table"))
	return cmd
}

// listArchetypes reads both archetype kinds and the files of each from the labelled PromptModules in the operator's namespace.
func listArchetypes(ctx context.Context, dc dynamic.Interface, opNamespace string) ([]archetypeRow, error) {
	rows := []archetypeRow{}
	for _, k := range archetypeKinds {
		gvr := schema.GroupVersionResource{Group: apiGroup, Version: apiVersion, Resource: k.resource}
		list, err := dc.Resource(gvr).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", k.resource, err)
		}
		files, err := archetypeFiles(ctx, dc, opNamespace, k.layer)
		if err != nil {
			return nil, err
		}
		for i := range list.Items {
			rows = append(rows, archetypeRowOf(k.kind, &list.Items[i], files[list.Items[i].GetName()]))
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].Kind != rows[j].Kind {
			return rows[i].Kind < rows[j].Kind
		}
		return rows[i].Name < rows[j].Name
	})
	return rows, nil
}

// archetypeFiles reads the PromptModules of one archetype layer and groups their files by archetype name:
// file for a file that names no role, role/file for a role file. Each list is sorted.
func archetypeFiles(ctx context.Context, dc dynamic.Interface, opNamespace, layer string) (map[string][]string, error) {
	gvr := schema.GroupVersionResource{Group: apiGroup, Version: apiVersion, Resource: resourcePromptModules}
	list, err := dc.Resource(gvr).Namespace(opNamespace).List(ctx, metav1.ListOptions{LabelSelector: labelLayer + "=" + layer})
	if err != nil {
		return nil, fmt.Errorf("list the archetype files in namespace %s: %w", opNamespace, err)
	}
	files := map[string][]string{}
	for i := range list.Items {
		labels := list.Items[i].GetLabels()
		file, _, _ := unstructured.NestedString(list.Items[i].Object, "spec", "file")
		name := labels[labelArchetype]
		if name == "" || file == "" {
			continue
		}
		if role := labels[labelRole]; role != "" {
			file = role + "/" + file
		}
		files[name] = append(files[name], file)
	}
	for name := range files {
		sort.Strings(files[name])
	}
	return files, nil
}

// archetypeRowOf is the row of one archetype resource: its description, the roles and signals it declares, and its files.
func archetypeRowOf(kind string, obj *unstructured.Unstructured, files []string) archetypeRow {
	description, _, _ := unstructured.NestedString(obj.Object, "spec", "description")
	if files == nil {
		files = []string{}
	}
	return archetypeRow{
		Name: obj.GetName(), Kind: kind, Description: description,
		Roles:   namesOf(obj, "roles"),
		Signals: namesOf(obj, "signals"),
		Files:   files,
	}
}

// namesOf is the name of each entry of the list at spec.<field>; an entry that is a bare string is its own name.
func namesOf(obj *unstructured.Unstructured, field string) []string {
	items, _, _ := unstructured.NestedSlice(obj.Object, "spec", field)
	names := make([]string, 0, len(items))
	for _, item := range items {
		switch v := item.(type) {
		case map[string]any:
			if n, ok := v["name"].(string); ok && n != "" {
				names = append(names, n)
			}
		case string:
			names = append(names, v)
		}
	}
	return names
}

func writeArchetypes(w io.Writer, rows []archetypeRow) error {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	out := output.NewWriter(tw)
	out.Printf("NAME\tKIND\tROLES\tSIGNALS\tFILES\tDESCRIPTION\n")
	for _, r := range rows {
		out.Printf("%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, r.Kind, joinOrDash(r.Roles), joinOrDash(r.Signals), joinOrDash(r.Files), orDash(r.Description))
	}
	if out.Err() != nil {
		return out.Err()
	}
	return tw.Flush()
}

func joinOrDash(items []string) string {
	if len(items) == 0 {
		return archetypeCellNone
	}
	return strings.Join(items, ",")
}
