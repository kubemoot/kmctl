// Package resource describes Kubemoot CRD kinds and provides generic list/get +
// table rendering over the dynamic client, so command code stays thin and no
// compile-time dependency on the operator's Go types is needed.
package resource

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kubemoot/kmoot/internal/crewstate"
	"github.com/kubemoot/kmoot/internal/output"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/dynamic"
)

const (
	group   = "kubemoot.ai"
	version = "v1alpha1"
	none    = "<none>"
)

// Common column dot-paths, extracted to consts because they recur across many
// kinds' Column definitions.
const (
	fieldMetadataName              = "metadata.name"
	fieldStatusPhase               = "status.phase"
	fieldStatusReady               = "status.ready"
	fieldMetadataCreationTimestamp = "metadata.creationTimestamp"
	fieldStatusConditions          = "status.conditions"
	fieldMetadataLabels            = "metadata.labels"
)

// Computed column headers: their cell is derived from several fields, so Cell does
// not read the column's Path as a dot-path (the Path still names the status field
// the value comes from, which the contract test checks against the CRD).
const (
	headerCapacity       = "CAPACITY"
	headerMoot           = "MOOT"
	headerCategory       = "CATEGORY"
	headerPolicy         = "POLICY"
	headerReady          = "READY" // computed only where its path is the conditions (a Moot's)
	headerCapacityReason = "CAPACITY-REASON"
)

// Column is one table column: a header and a dot-path into the object. The
// "AGE" header is rendered as a humanized duration from a timestamp field.
type Column struct {
	Header string
	Path   string
}

// Kind describes a Kubemoot resource type for the generic commands. Wide are the
// columns `-o wide` adds after Columns. Details, when set, writes more of one
// object's status after the row `get` prints.
type Kind struct {
	Plural   string
	Singular string
	Columns  []Column
	Wide     []Column
	Details  func(w io.Writer, obj map[string]any) error
}

// ShowsMoot reports whether the kind's table has a MOOT column, which needs the Moots to fill.
func (k Kind) ShowsMoot() bool {
	for _, c := range append(slices.Clone(k.Columns), k.Wide...) {
		if c.Header == headerMoot {
			return true
		}
	}
	return false
}

// GVR returns the GroupVersionResource for the kind.
func (k Kind) GVR() schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: group, Version: version, Resource: k.Plural}
}

// Crew and Agent mirror the CRDs' additionalPrinterColumns.
var (
	Crew = Kind{
		Plural:   "crews",
		Singular: "crew",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{headerReady, fieldStatusReady},
			{headerPhase, fieldStatusPhase},
			{headerCapacity, fieldStatusConditions},
			{headerPolicy, "spec.schedulingPolicyRef"},
			{"COORDINATOR", "status.coordinatorRef"},
			{"AGENTS", "status.agentCount"},
			{headerContext, "status.context"},
			{headerMoot, fieldStatusConditions},
			{headerAge, fieldMetadataCreationTimestamp},
		},
		Wide:    []Column{{headerCapacityReason, fieldStatusConditions}},
		Details: RenderCrewDetails,
	}
	Agent = Kind{
		Plural:   "agents",
		Singular: "agent",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"TYPE", "spec.type"},
			{headerReady, fieldStatusReady},
			{headerPhase, fieldStatusPhase},
			{headerCategory, fieldMetadataLabels},
			{"ENDPOINT", "status.endpoint"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
	}
	// Moot is a project's durable layer: cluster scoped, named for the project, and owning the one
	// namespace its pattern names (status.namespace). kmoot lists Moots through the operator's
	// reports API, which shows a person only the Moots whose namespace they may view.
	Moot = Kind{
		Plural:   "moots",
		Singular: "moot",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"NAMESPACE", "status.namespace"},
			{headerReady, fieldStatusConditions},
			{"DOOR", "status.doorAddress"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
	}
	PromptModule = Kind{
		Plural:   "promptmodules",
		Singular: "promptmodule",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"ORDER", "spec.order"},
			{headerReady, fieldStatusReady},
			{"REFS", "status.referencedBy"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
	}
	ModelServer = Kind{
		Plural:   "modelservers",
		Singular: "modelserver",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"TYPE", "spec.type"},
			{"ENDPOINT", "spec.endpoint"},
			{headerReady, fieldStatusReady},
			{"CALIBRATION", "status.calibration.phase"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
		Details: RenderCalibration,
	}
	Model = Kind{
		Plural:   "models",
		Singular: "model",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"SERVER", "spec.serverRef"},
			{headerModel, "spec.model"},
			{"STATE", "status.state"},
			{"SIZE", "status.modelInfo.size"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
	}
	CrewFitnessSuite = Kind{
		Plural:   "crewfitnesssuites",
		Singular: "crewfitnesssuite",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{headerPhase, fieldStatusPhase},
			{"DONE", "status.iterationsCompleted"},
			{"TOTAL", "status.iterationsTotal"},
			{"GATES PASSED", "status.passed"},
			{"GATES FAILED", "status.failed"},
			{"JUDGE", "status.judge.phase"},
			{"JUDGE SCORE", "status.judge.mean"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
		Details: RenderSuiteResults,
	}
	// MCPServerReport is what the MCP gateway learned about an MCP server: the
	// verdict it computed and the one an administrator pinned.
	MCPServerReport = Kind{
		Plural:   "mcpserverreports",
		Singular: "mcpserverreport",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"VERDICT", "status.verdict"},
			{"PINNED", "spec.adminVerdict"},
			{headerAge, fieldMetadataCreationTimestamp},
		},
	}
	CrewFitness = Kind{
		Plural:   "crewfitnesses",
		Singular: "crewfitness",
		Columns: []Column{
			{headerName, fieldMetadataName},
			{"CREW", "spec.crewRef"},
			{"TEST", "spec.testRef"},
			{headerPhase, fieldStatusPhase},
			{headerAge, fieldMetadataCreationTimestamp},
		},
	}
)

// List returns the items of a kind in a namespace, or across all namespaces.
func List(ctx context.Context, dc dynamic.Interface, k Kind, namespace string, allNamespaces bool) (*unstructured.UnstructuredList, error) {
	ri := dc.Resource(k.GVR())
	if allNamespaces {
		return ri.List(ctx, metav1.ListOptions{})
	}
	return ri.Namespace(namespace).List(ctx, metav1.ListOptions{})
}

// Get returns a single named object.
func Get(ctx context.Context, dc dynamic.Interface, k Kind, namespace, name string) (*unstructured.Unstructured, error) {
	return dc.Resource(k.GVR()).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
}

// RenderTable writes items as an aligned table using the kind's columns.
func RenderTable(w io.Writer, k Kind, items []unstructured.Unstructured, withNamespace bool) error {
	return renderColumns(w, k.Columns, items, withNamespace, nil)
}

// RenderTableWide is RenderTable with the kind's wide columns added.
func RenderTableWide(w io.Writer, k Kind, items []unstructured.Unstructured, withNamespace bool) error {
	return renderColumns(w, append(slices.Clone(k.Columns), k.Wide...), items, withNamespace, nil)
}

// RenderTableWith is RenderTable (or RenderTableWide) for a table whose MOOT column needs the
// Moots: mootOf names each namespace's Moot, as MootsByNamespace builds it.
func RenderTableWith(w io.Writer, k Kind, items []unstructured.Unstructured, withNamespace, wide bool, mootOf map[string]string) error {
	columns := k.Columns
	if wide {
		columns = append(slices.Clone(columns), k.Wide...)
	}
	return renderColumns(w, columns, items, withNamespace, mootOf)
}

func renderColumns(w io.Writer, columns []Column, items []unstructured.Unstructured, withNamespace bool, mootOf map[string]string) error {
	headers := make([]string, 0, len(columns)+1)
	if withNamespace {
		headers = append(headers, "NAMESPACE")
	}
	for _, c := range columns {
		headers = append(headers, c.Header)
	}
	rows := make([][]string, 0, len(items))
	for i := range items {
		cells := make([]string, 0, len(headers))
		if withNamespace {
			cells = append(cells, items[i].GetNamespace())
		}
		for _, c := range columns {
			cells = append(cells, cellIn(items[i].Object, c, mootOf))
		}
		rows = append(rows, cells)
	}
	return writeTable(w, headers, rows)
}

// writeTable writes a header line and rows as tab-aligned columns.
func writeTable(w io.Writer, headers []string, rows [][]string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 3, ' ', 0)
	out := output.NewWriter(tw)
	out.Printf("%s\n", strings.Join(headers, "\t"))
	for _, cells := range rows {
		out.Printf("%s\n", strings.Join(cells, "\t"))
	}
	if out.Err() != nil {
		return out.Err()
	}
	return tw.Flush()
}

// Cell extracts a column's display value from an object's map form.
func Cell(obj map[string]any, c Column) string { return cellIn(obj, c, nil) }

// cellIn is Cell with the Moots that name each namespace's Moot, for the MOOT column.
func cellIn(obj map[string]any, c Column, mootOf map[string]string) string {
	if cell, computed := computedCell(obj, c, mootOf); computed {
		return cell
	}
	v, found, err := unstructured.NestedFieldNoCopy(obj, strings.Split(c.Path, ".")...)
	if err != nil || !found || v == nil {
		return none
	}
	if c.Header == headerAge {
		if ts, ok := v.(string); ok {
			return humanAge(ts)
		}
	}
	return fmt.Sprintf("%v", v)
}

// computedCell is the cell of a column derived from several fields, and whether c is one.
func computedCell(obj map[string]any, c Column, mootOf map[string]string) (string, bool) {
	switch {
	case c.Header == headerCapacity:
		return capacityCell(obj, func(cond *crewstate.Condition) string { return cond.Status }), true
	case c.Header == headerCapacityReason:
		return capacityCell(obj, func(cond *crewstate.Condition) string { return cond.Reason }), true
	case c.Header == headerMoot:
		return mootCell(obj, mootOf), true
	case c.Header == headerContext:
		return contextCell(obj), true
	case c.Header == headerCategory:
		return categoryCell(obj), true
	case c.Header == headerReady && c.Path == fieldStatusConditions:
		return conditionStatus(obj, "Ready"), true
	}
	return "", false
}

// conditionStatus is the status of the named condition, or <none> when the object does not report it.
func conditionStatus(obj map[string]any, condType string) string {
	if cond := crewstate.FindCondition(obj, condType); cond != nil && cond.Status != "" {
		return cond.Status
	}
	return none
}

// capacityCell reads one part of a Crew's CapacityAvailable condition. A Crew from a
// Kubemoot that predates the condition shows <none>, as an absent field does.
func capacityCell(obj map[string]any, part func(*crewstate.Condition) string) string {
	cond := crewstate.FindCondition(obj, crewstate.ConditionCapacity)
	if cond == nil || part(cond) == "" {
		return none
	}
	return part(cond)
}

// MootsByNamespace maps each namespace to the name of the Moot that owns it: a crew's Moot is the
// Moot whose status.namespace is the crew's namespace. A Moot that owns no namespace yet is left out.
func MootsByNamespace(moots []unstructured.Unstructured) map[string]string {
	byNamespace := make(map[string]string, len(moots))
	for i := range moots {
		if ns, _, _ := unstructured.NestedString(moots[i].Object, "status", "namespace"); ns != "" {
			byNamespace[ns] = moots[i].GetName()
		}
	}
	return byNamespace
}

// mootCell is the name of the Moot that serves a Crew: the Moot that owns the Crew's namespace, or
// <none> when the Moots are not known or none owns it.
func mootCell(obj map[string]any, mootOf map[string]string) string {
	ns, _, _ := unstructured.NestedString(obj, "metadata", "namespace")
	if name := mootOf[ns]; name != "" {
		return name
	}
	return none
}

// CategoryLabel is the label that holds an agent's category, a word people choose and only people
// read; Kubemoot ignores it.
const CategoryLabel = "kubemoot.ai/category"

// categoryCell is an agent's category, or <none> when it has none.
func categoryCell(obj map[string]any) string {
	labels, _, _ := unstructured.NestedStringMap(obj, "metadata", "labels")
	if c := labels[CategoryLabel]; c != "" {
		return c
	}
	return none
}

func humanAge(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return none
	}
	return duration.HumanDuration(time.Since(t))
}
