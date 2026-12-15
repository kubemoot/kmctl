package cmd

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kmoot/internal/resource"
	"github.com/spf13/cobra"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"
)

// recentEventLimit is how many of the newest events a describe shows.
const recentEventLimit = 10

// describeReport is what a describe prints about one object: the object, the Moot it belongs to,
// the agents of a crew, and the events that name it.
type describeReport struct {
	obj    *unstructured.Unstructured
	moot   string
	agents []unstructured.Unstructured
	events []eventRow
	// eventsNote says why there are no events to show, when they could not be read.
	eventsNote string
}

// eventRow is one event as a describe shows it.
type eventRow struct {
	Type, Reason, Message, From string
	At                          time.Time
}

func newCrewDescribeCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "describe NAME",
		Short: "Show a crew's spec, status, agents and recent events",
		Long: `Describe prints what is known about a crew in the form kubectl describe uses: its name, namespace
and Moot, its labels, a summary of its spec, its status and conditions, the agents that belong to
it (those labeled kubemoot.ai/crew=NAME) and the newest events that name it. Events are best
effort: where they cannot be read, describe says so and prints the rest.`,
		Example:           "  kubectl kmoot crew describe demo -n crew-demo",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeNames(f, resource.Crew),
		RunE: func(cmd *cobra.Command, args []string) error {
			dc, err := f.Dynamic()
			if err != nil {
				return fmt.Errorf("build client: %w", err)
			}
			ns := f.Namespace()
			obj, err := resource.Get(cmd.Context(), dc, resource.Crew, ns, args[0])
			if err != nil {
				return err
			}
			rep := describeReport{obj: obj}
			rep.moot = mootsFor(cmd, f, resource.Crew, []unstructured.Unstructured{*obj})[ns]
			rep.agents = crewAgents(cmd.Context(), dc, ns, args[0])
			rep.events, rep.eventsNote = recentEvents(cmd.Context(), f, obj)
			return describeObject(cmd.OutOrStdout(), rep)
		},
	}
	return cmd
}

func newMootDescribeCommand(f *client.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "describe NAME",
		Short: "Show a Moot's spec, status, crews and recent events",
		Long: `Describe prints what is known about a Moot in the form kubectl describe uses: its name, the
namespace it owns, its labels, a summary of its spec, its status and conditions, the crews it serves
and the newest events that name it (a Moot is cluster scoped, so its events are in the default namespace).`,
		Example:           "  kubectl kmoot moot describe pilot",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeMootNames(f),
		RunE: func(cmd *cobra.Command, args []string) error {
			moot, err := findMoot(cmd, f, args[0])
			if err != nil {
				return err
			}
			rep := describeReport{obj: moot}
			rep.events, rep.eventsNote = recentEvents(cmd.Context(), f, moot)
			return describeObject(cmd.OutOrStdout(), rep)
		},
	}
	return cmd
}

// crewAgents are the agents labeled for the crew in its namespace; a list that cannot be read is empty.
func crewAgents(ctx context.Context, dc dynamic.Interface, ns, crew string) []unstructured.Unstructured {
	list, err := dc.Resource(resource.Agent.GVR()).Namespace(ns).List(ctx, metav1.ListOptions{LabelSelector: crewLabel + "=" + crew})
	if err != nil {
		return nil
	}
	return list.Items
}

// recentEvents reads the newest events that name the object. A cluster-scoped object's events are
// in the default namespace. Events are best effort: a failure is a note, not an error.
func recentEvents(ctx context.Context, f *client.Factory, obj *unstructured.Unstructured) ([]eventRow, string) {
	cs, err := f.Clientset()
	if err != nil {
		return nil, "could not be read: " + err.Error()
	}
	ns := obj.GetNamespace()
	if ns == "" {
		ns = metav1.NamespaceDefault
	}
	sel := "involvedObject.name=" + obj.GetName() + ",involvedObject.kind=" + obj.GetKind()
	list, err := cs.CoreV1().Events(ns).List(ctx, metav1.ListOptions{FieldSelector: sel})
	if err != nil {
		return nil, "could not be read: " + err.Error()
	}
	rows := make([]eventRow, 0, len(list.Items))
	for i := range list.Items {
		e := &list.Items[i]
		at := e.LastTimestamp.Time
		if at.IsZero() {
			at = e.EventTime.Time
		}
		rows = append(rows, eventRow{Type: e.Type, Reason: e.Reason, Message: e.Message, From: e.Source.Component, At: at})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].At.After(rows[j].At) })
	if len(rows) > recentEventLimit {
		rows = rows[:recentEventLimit]
	}
	return rows, ""
}

// describeObject writes the report in kubectl describe's form: a block of "Field:  value" lines,
// then a section each for spec, status, conditions, agents or crews, and events.
func describeObject(w io.Writer, r describeReport) error {
	p := &describePrinter{w: w}
	p.header(r)
	p.spec(r.obj)
	p.status(r.obj)
	p.context(r.obj)
	p.conditions(r.obj)
	p.agents(r.agents)
	p.mootCrews(r.obj)
	p.events(r.events, r.eventsNote)
	return p.err
}

// describePrinter writes describe's sections and keeps the first write error.
type describePrinter struct {
	w   io.Writer
	err error
}

func (p *describePrinter) printf(format string, a ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, a...)
	}
}

func (p *describePrinter) header(r describeReport) {
	o := r.obj
	p.field("Name", o.GetName())
	if ns := o.GetNamespace(); ns != "" {
		p.field("Namespace", ns)
	}
	if r.moot != "" {
		p.field("Moot", r.moot)
	}
	p.field("Labels", joinPairs(o.GetLabels()))
	p.field("Annotations", joinPairs(o.GetAnnotations()))
	p.field("Created", createdText(o))
}

// field writes one "Field:  value" line; an empty value is <none>.
func (p *describePrinter) field(name, value string) {
	if value == "" {
		value = "<none>"
	}
	p.printf("%-14s%s\n", name+":", value)
}

func (p *describePrinter) spec(o *unstructured.Unstructured) {
	spec, ok := o.Object[keySpec].(map[string]any)
	if !ok || len(spec) == 0 {
		return
	}
	p.printf("Spec:\n%s", indented(spec))
}

// status prints the status's plain fields (phase, ready, message and the like) and leaves the
// lists to the sections that have a table for them.
func (p *describePrinter) status(o *unstructured.Unstructured) {
	status, ok := o.Object["status"].(map[string]any)
	if !ok {
		return
	}
	plain := map[string]any{}
	for k, v := range status {
		if k != "conditions" && k != "crews" && k != "agents" && k != "context" {
			plain[k] = v
		}
	}
	if len(plain) > 0 {
		p.printf("Status:\n%s", indented(plain))
	}
}

// context prints what each agent's context costs, as the Crew status reports it.
func (p *describePrinter) context(o *unstructured.Unstructured) {
	var b strings.Builder
	if err := resource.RenderContext(&b, o.Object); err != nil {
		return
	}
	p.printf("%s", strings.TrimPrefix(b.String(), "\n"))
}

func (p *describePrinter) conditions(o *unstructured.Unstructured) {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	if len(conds) == 0 {
		p.printf("Conditions:  <none>\n")
		return
	}
	p.printf("Conditions:\n")
	rows := [][]string{{headerType, "STATUS", "REASON", "MESSAGE"}}
	for _, c := range conds {
		m, _ := c.(map[string]any)
		rows = append(rows, []string{str(m["type"]), str(m["status"]), str(m["reason"]), str(m["message"])})
	}
	p.table(rows)
}

func (p *describePrinter) agents(agents []unstructured.Unstructured) {
	if agents == nil {
		return
	}
	p.printf("Agents:\n")
	if len(agents) == 0 {
		p.printf("  <none>\n")
		return
	}
	rows := [][]string{{"NAME", headerType, "READY", "PHASE", "CATEGORY"}}
	for i := range agents {
		a := agents[i].Object
		row := []string{agents[i].GetName()}
		for _, col := range resource.Agent.Columns[1:5] {
			row = append(row, resource.Cell(a, col))
		}
		rows = append(rows, row)
	}
	p.table(rows)
}

// mootCrews prints the crews a Moot reports in its status.
func (p *describePrinter) mootCrews(o *unstructured.Unstructured) {
	if o.GetKind() != "Moot" {
		return
	}
	crews := mootCrews(o)
	p.printf("Crews:\n")
	if len(crews) == 0 {
		p.printf("  <none>\n")
		return
	}
	for _, c := range crews {
		p.printf("  %s\n", c)
	}
}

func (p *describePrinter) events(events []eventRow, note string) {
	switch {
	case note != "":
		p.printf("Events:  %s\n", note)
		return
	case len(events) == 0:
		p.printf("Events:  <none>\n")
		return
	}
	p.printf("Events:\n")
	rows := [][]string{{headerType, "REASON", "AGE", "FROM", "MESSAGE"}}
	for _, e := range events {
		rows = append(rows, []string{e.Type, e.Reason, ageOf(e.At), e.From, e.Message})
	}
	p.table(rows)
}

// table writes rows as tab-aligned columns, indented under their section.
func (p *describePrinter) table(rows [][]string) {
	tw := tabwriter.NewWriter(p.w, 0, 0, 3, ' ', 0)
	for _, r := range rows {
		_, _ = fmt.Fprintln(tw, "  "+strings.Join(r, "\t"))
	}
	if p.err == nil {
		p.err = tw.Flush()
	}
}

// indented is v as YAML, indented two spaces under its section.
func indented(v map[string]any) string {
	b, err := yaml.Marshal(v)
	if err != nil {
		return "  <unreadable>\n"
	}
	var out strings.Builder
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		out.WriteString("  " + line + "\n")
	}
	return out.String()
}

// joinPairs is a map as "k=v" pairs in key order, which a describe shows for labels and annotations.
func joinPairs(m map[string]string) string {
	pairs := make([]string, 0, len(m))
	for k, v := range m {
		pairs = append(pairs, k+"="+v)
	}
	sort.Strings(pairs)
	return strings.Join(pairs, ", ")
}

func createdText(o *unstructured.Unstructured) string {
	ts := o.GetCreationTimestamp()
	if ts.IsZero() {
		return ""
	}
	return ts.UTC().Format(time.RFC3339) + " (" + ageOf(ts.Time) + " ago)"
}

// ageOf is how long ago t was, in the short form kubectl uses (5m, 3h, 2d).
func ageOf(t time.Time) string {
	if t.IsZero() {
		return "<unknown>"
	}
	return duration.HumanDuration(time.Since(t))
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

// crewLabel is the label every object of a crew carries; the scaffold and the operator set it.
const crewLabel = "kubemoot.ai/crew"
