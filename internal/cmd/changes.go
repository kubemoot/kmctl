package cmd

import (
	"fmt"
	"io"

	"github.com/kubemoot/kmctl/internal/output"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// printLine writes one line and returns the write error, which writeLine drops.
func printLine(w io.Writer, s string) error {
	_, err := fmt.Fprintln(w, s)
	return err
}

// printObjects prints the objects a command changed for -o: -o name is one name per line; yaml,
// json and kyaml print the object itself when there is one, else a List of them, so the output
// is one document a script can read.
func printObjects(w io.Writer, outFmt string, objs []unstructured.Unstructured) error {
	format := output.Format(outFmt)
	if format == output.FormatName {
		return output.Print(w, format, objs)
	}
	if len(objs) == 1 {
		return output.Print(w, format, &objs[0])
	}
	if objs == nil {
		objs = []unstructured.Unstructured{}
	}
	return output.Print(w, format, &unstructured.UnstructuredList{
		Object: map[string]any{litAPIVersion: "v1", litKind: "List"},
		Items:  objs,
	})
}
