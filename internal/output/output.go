// Package output renders command results in kubectl-consistent formats.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
	"sigs.k8s.io/yaml/kyaml"
)

// Format is a supported -o value.
type Format string

// Supported output formats. Table/name printing for resource lists lands with
// the resource commands; these cover structured single-object output.
const (
	FormatYAML  Format = "yaml"
	FormatJSON  Format = "json"
	FormatKYAML Format = "kyaml" // KYAML, the strict, quoted, bracketed YAML subset kubectl also prints
	// FormatName is one name per line, as kubectl -o name prints: resource.group/name for a
	// Kubernetes object, the name or id for anything else that has them.
	FormatName Format = "name"
)

// Formats lists the supported formats in the order help text names them.
var Formats = []Format{FormatYAML, FormatJSON, FormatKYAML, FormatName}

// DataFormats are the formats of a command whose result is one document and not a set of named
// things (info, version, status).
var DataFormats = []Format{FormatYAML, FormatJSON, FormatKYAML}

// printers writes v in each supported format.
var printers = map[Format]func(io.Writer, any) error{
	FormatYAML:  printYAML,
	FormatJSON:  printJSON,
	FormatKYAML: printKYAML,
	FormatName:  printName,
}

// FormatHelp is the -o flag's help: the supported formats, then the default.
func FormatHelp(fallback string) string { return formatHelp(Formats, fallback) }

// DataFormatHelp is FormatHelp for a command that takes only DataFormats.
func DataFormatHelp(fallback string) string { return formatHelp(DataFormats, fallback) }

func formatHelp(formats []Format, fallback string) string {
	names := make([]string, len(formats))
	for i, f := range formats {
		names[i] = string(f)
	}
	help := "Output format: " + strings.Join(names[:len(names)-1], ", ") + ", or " + names[len(names)-1]
	if fallback != "" {
		help += " (default: " + fallback + ")"
	}
	return help
}

// Validate reports an error when format is not a supported -o value.
func Validate(format Format) error {
	if _, ok := printers[format]; !ok {
		return fmt.Errorf("unsupported output format %q (want one of %s)", format, quotedFormats())
	}
	return nil
}

// ValidateData reports an error when format is not one of DataFormats.
func ValidateData(format Format) error {
	for _, f := range DataFormats {
		if f == format {
			return nil
		}
	}
	return fmt.Errorf("unsupported output format %q (want one of %s)", format, quoteAll(DataFormats))
}

// Print writes v to w in the requested structured format. Kubernetes objects are printed
// without their managedFields, as kubectl does.
func Print(w io.Writer, format Format, v any) error {
	if err := Validate(format); err != nil {
		return err
	}
	return printers[format](w, StripManagedFields(v))
}

// StripManagedFields returns v without metadata.managedFields when v is an unstructured object,
// a list of them, or a slice of them; v itself is not changed. Anything else is returned as is.
func StripManagedFields(v any) any {
	switch o := v.(type) {
	case *unstructured.Unstructured:
		return stripObject(o)
	case *unstructured.UnstructuredList:
		c := o.DeepCopy()
		for i := range c.Items {
			unstructured.RemoveNestedField(c.Items[i].Object, "metadata", "managedFields")
		}
		return c
	case []unstructured.Unstructured:
		out := make([]unstructured.Unstructured, len(o))
		for i := range o {
			out[i] = *stripObject(&o[i])
		}
		return out
	}
	return v
}

func stripObject(o *unstructured.Unstructured) *unstructured.Unstructured {
	c := o.DeepCopy()
	unstructured.RemoveNestedField(c.Object, "metadata", "managedFields")
	return c
}

// ObjectName is the -o name form of an object: resource.group/name, with the kind in lower case.
func ObjectName(o *unstructured.Unstructured) string {
	kind := strings.ToLower(o.GetKind())
	if g := o.GroupVersionKind().Group; g != "" {
		kind += "." + g
	}
	return kind + "/" + o.GetName()
}

func printName(w io.Writer, v any) error {
	var names []string
	switch o := v.(type) {
	case *unstructured.Unstructured:
		names = []string{ObjectName(o)}
	case *unstructured.UnstructuredList:
		for i := range o.Items {
			names = append(names, ObjectName(&o.Items[i]))
		}
	case []unstructured.Unstructured:
		for i := range o {
			names = append(names, ObjectName(&o[i]))
		}
	default:
		return fmt.Errorf("-o name is not available for this output: it has no names to print")
	}
	return PrintNames(w, names)
}

// PrintNames writes one name per line: the -o name form of a result that is not a Kubernetes
// object (a conversation's id, a model's name).
func PrintNames(w io.Writer, names []string) error {
	for _, n := range names {
		if _, err := fmt.Fprintln(w, n); err != nil {
			return err
		}
	}
	return nil
}

func quotedFormats() string { return quoteAll(Formats) }

func quoteAll(formats []Format) string {
	quoted := make([]string, len(formats))
	for i, f := range formats {
		quoted[i] = fmt.Sprintf("%q", f)
	}
	return strings.Join(quoted, ", ")
}

func printJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}

func printYAML(w io.Writer, v any) error {
	b, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprint(w, string(b))
	return err
}

// printKYAML writes one KYAML document, opened by the "---" header that marks it
// as YAML rather than JSON, as kubectl -o kyaml does.
func printKYAML(w io.Writer, v any) error {
	enc := &kyaml.Encoder{}
	return enc.FromObject(v, w)
}

// Writer is a thin io.Writer wrapper that records the first write error, so
// command code can emit several lines and check the error once at the end.
type Writer struct {
	w   io.Writer
	err error
}

// NewWriter wraps w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: w} }

// Printf writes a formatted line, skipping work once an error has occurred.
func (x *Writer) Printf(format string, a ...any) {
	if x.err != nil {
		return
	}
	_, x.err = fmt.Fprintf(x.w, format, a...)
}

// Err returns the first write error, if any.
func (x *Writer) Err() error { return x.err }
