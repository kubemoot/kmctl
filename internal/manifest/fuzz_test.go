package manifest

import (
	"strings"
	"testing"
)

// FuzzDecode feeds arbitrary bytes as a manifest stream. It never panics, and every object it
// returns holds at least one field (empty documents are skipped).
func FuzzDecode(f *testing.F) {
	for _, s := range []string{
		twoDocs,
		"",
		"---\n",
		"---\n---\n",
		"{\"kind\":\"Crew\",\"metadata\":{\"name\":\"a\"}}\n",
		"a: 1\n---\nb: [1, 2\n",
		"- not\n- a map\n",
		"a: &x [*x]\n",
		"\xff\xfe binary",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, doc string) {
		objs, err := Decode(strings.NewReader(doc))
		if err != nil {
			return
		}
		for i, o := range objs {
			if len(o.Object) == 0 {
				t.Fatalf("object %d of %q is empty", i, doc)
			}
		}
	})
}
