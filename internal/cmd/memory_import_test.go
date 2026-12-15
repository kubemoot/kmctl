package cmd

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kubemoot/operator/pkg/crewmemory/ompi"
	"github.com/kubemoot/kubemoot/operator/pkg/crewscope"
)

const memoryImportAPI = memoryAPI + "-import"

const importReceipt = `{"dryRun":false,"counts":{"accepted":2,"merged":1,"replaced":0,"refused":1,"tombstones":1},
"results":[{"identifier":"a","status":"accepted"},
{"identifier":"gone","status":"refused","reason":"forgotten: a tombstone in this import says it was forgotten"}]}`

// importSeen is what the fake operator was sent.
type importSeen struct {
	method, path, contentType string
	query                     map[string][]string
	body                      []byte
	calls                     int
}

func serveImport(s *fakeAPIServer, code int, answer string) *importSeen {
	seen := &importSeen{}
	s.reports = func(w http.ResponseWriter, r *http.Request) {
		seen.calls++
		seen.method, seen.path, seen.query, seen.contentType = r.Method, r.URL.Path, r.URL.Query(), r.Header.Get("Content-Type")
		seen.body, _ = io.ReadAll(r.Body)
		if code >= 400 {
			http.Error(w, answer, code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}
	return seen
}

func writeTemp(t *testing.T, name string, content []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func zipNames(t *testing.T, raw []byte) []string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	return names
}

func TestMemoryImport_SendsTheZipAsItIsAndPrintsTheCountsAndEachRefusal(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveImport(s, 200, importReceipt)
	archive := operatorZip(t, crewscope.Scope{Namespace: contextNS, Crew: "demo"}, "crew", "demo", storeFactsFixture)
	out, _, err := s.kmoot(t, "memory", "import", "demo", "-f", writeTemp(t, "m.zip", archive))
	if err != nil {
		t.Fatal(err)
	}
	if seen.method != http.MethodPost || seen.path != memoryImportAPI {
		t.Errorf("request = %s %s", seen.method, seen.path)
	}
	if seen.contentType != "application/zip" || !bytes.Equal(seen.body, archive) {
		t.Errorf("the zip was not sent as it is: %s, %d bytes", seen.contentType, len(seen.body))
	}
	if seen.query["scope"][0] != "crew" || seen.query["dryRun"][0] != "false" {
		t.Errorf("query = %v", seen.query)
	}
	assertContains(t, "counts", out, "2 accepted, 1 merged, 0 replaced, 1 refused, 1 tombstones honored into crew demo in namespace "+contextNS)
	assertContains(t, "refusal", out, `refused "gone": forgotten: a tombstone in this import says it was forgotten`)
	if strings.Contains(out, "dry run") {
		t.Errorf("a real import says it is a dry run: %q", out)
	}
}

func TestMemoryImport_DryRunAsksTheOperatorToChangeNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveImport(s, 200, strings.Replace(importReceipt, `"dryRun":false`, `"dryRun":true`, 1))
	out, _, err := s.kmoot(t, "memory", "import", "demo", "--scope", "moot", "--dry-run", "-f", writeTemp(t, "m.json", []byte(`[]`)))
	if err != nil {
		t.Fatal(err)
	}
	if seen.query["dryRun"][0] != "true" || seen.query["scope"][0] != "moot" {
		t.Errorf("query = %v", seen.query)
	}
	assertContains(t, "dry run", out, "(dry run: nothing was changed)")
	assertContains(t, "moot", out, "the Moot of namespace "+contextNS)
}

// The spec's own examples are imported as they are: kmoot sends the bytes of a JSON file untouched, so the
// operator reads the spec's field names and kmoot invents none.
func TestOMPICompliance_ImportSendsTheSpecsOwnExamplesUntouched(t *testing.T) {
	for _, name := range []string{"appendix-a-memory.json", "appendix-b-memory.json", "appendix-a-manifest.json"} {
		s := newFakeAPIServer(t)
		seen := serveImport(s, 200, importReceipt)
		if _, _, err := s.kmoot(t, "memory", "import", "demo", "-f", filepath.Join("testdata", "ompi", name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if seen.contentType != "application/json" || !bytes.Equal(seen.body, fixture(t, name)) {
			t.Errorf("%s: sent %s, %d bytes, not the fixture", name, seen.contentType, len(seen.body))
		}
	}
}

// The round trip: export into a directory, import that directory, and the operator is sent the same
// manifest and memory objects the export wrote.
func TestOMPICompliance_ExportThenImportSendsTheSameObjects(t *testing.T) {
	s := newFakeAPIServer(t)
	serveZip(s, operatorZip(t, crewscope.Scope{Namespace: contextNS, Crew: "demo"}, "crew", "demo", storeFactsFixture[:2]))
	dir := filepath.Join(t.TempDir(), "mem")
	if _, _, err := s.kmoot(t, "memory", "export", "demo", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	exported := readTree(t, dir)
	seen := serveImport(s, 200, importReceipt)
	if _, _, err := s.kmoot(t, "memory", "import", "demo", "-f", dir); err != nil {
		t.Fatal(err)
	}
	if seen.contentType != "application/zip" {
		t.Fatalf("content type %s", seen.contentType)
	}
	sent, err := readMemoryZip(bytes.NewReader(seen.body))
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) != len(exported) || len(sent) != 3 {
		t.Fatalf("sent %v, exported %d files", zipNames(t, seen.body), len(exported))
	}
	for name, want := range exported {
		if !bytes.Equal(sent[name], want) {
			t.Errorf("%s differs from the export", name)
		}
	}
	if _, err := checkMemoryFiles(sent); err != nil {
		t.Errorf("what was sent is not a valid OMPI export: %v", err)
	}
}

func TestMemoryImport_ADirectoryWithAMarkdownProjectionSendsTheInterchangeFormOnly(t *testing.T) {
	dir := t.TempDir()
	res := operatorZip(t, crewscope.Scope{Namespace: contextNS, Crew: "demo"}, "crew", "demo", storeFactsFixture[:1])
	files, err := readMemoryZip(bytes.NewReader(res))
	if err != nil {
		t.Fatal(err)
	}
	files[ompi.MarkdownDir+"/hardware/gpu0.md"] = []byte("RTX 5090")
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := newFakeAPIServer(t)
	seen := serveImport(s, 200, importReceipt)
	if _, _, err := s.kmoot(t, "memory", "import", "demo", "-f", dir); err != nil {
		t.Fatal(err)
	}
	for _, n := range zipNames(t, seen.body) {
		if strings.HasPrefix(n, ompi.MarkdownDir+"/") {
			t.Errorf("%s was sent", n)
		}
	}
}

func TestMemoryImport_RefusesBeforeItCalls(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveImport(s, 200, importReceipt)
	notAnExport := t.TempDir()
	_ = os.WriteFile(filepath.Join(notAnExport, "x.txt"), []byte("x"), 0o600)
	cases := map[string]struct {
		args []string
		want string
	}{
		"person scope":                      {[]string{"--scope", "person", "-f", writeTemp(t, "a.json", []byte(`[]`))}, "--scope person is refused"},
		"another scope":                     {[]string{"--scope", "all", "-f", writeTemp(t, "b.json", []byte(`[]`))}, "--scope is crew or moot"},
		"no file":                           {nil, "required flag"},
		"a missing file":                    {[]string{"-f", filepath.Join(t.TempDir(), "nope.zip")}, missingFileText()},
		"a directory that is not an export": {[]string{"-f", notAnExport}, "is not a valid OMPI export"},
		"too large":                         {[]string{"-f", writeTemp(t, "big.json", bytes.Repeat([]byte("a"), memoryImportLimit+1))}, "larger than the 16 MiB"},
	}
	for name, c := range cases {
		_, _, err := s.kmoot(t, append([]string{"memory", "import", "demo"}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	if seen.calls != 0 {
		t.Errorf("%d request(s) were sent for a refused import", seen.calls)
	}
}

func TestMemoryImport_ADirectoryAboveTheLimitOrWithALinkIsRefusedBeforeAnythingIsSent(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveImport(s, 200, importReceipt)
	big := t.TempDir()
	if err := os.WriteFile(filepath.Join(big, "memories"), bytes.Repeat([]byte("a"), memoryImportLimit+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.kmoot(t, "memory", "import", "demo", "-f", big); err == nil || !strings.Contains(err.Error(), "holds more than the 16 MiB") {
		t.Errorf("a directory above the limit: %v", err)
	}
	linked := t.TempDir()
	if err := os.Symlink("/etc/hostname", filepath.Join(linked, ompi.ManifestFile)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.kmoot(t, "memory", "import", "demo", "-f", linked); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Errorf("a directory with a link: %v", err)
	}
	if seen.calls != 0 {
		t.Errorf("%d request(s) were sent", seen.calls)
	}
}

func TestMemoryImport_ExplainsTheOperatorsRefusals(t *testing.T) {
	cases := []struct {
		name string
		code int
		body string
		want string
	}{
		{"no right on the crew", 403, "forbidden", "update on the Crew demo in " + contextNS},
		{"no right on the report API", 403, "forbidden", "create on crews/memory-import in the reports.kubemoot.ai group"},
		{"an export of another version", 422, `unsupported protocol_version "9.0"`, "does not read this export"},
		{"too large", 413, "the import is larger than one scope can keep", "refused the import"},
		{"not an export", 400, "not an OMPI export", "not an OMPI export"},
		{"no store", 503, "crew memory editing is not available", "cannot change memory"},
		{"an unreachable store", 502, "crew memory is not reachable", "nothing was changed"},
	}
	for _, c := range cases {
		s := newFakeAPIServer(t)
		serveImport(s, c.code, c.body)
		_, _, err := s.kmoot(t, "memory", "import", "demo", "-f", writeTemp(t, "m.json", []byte(`[]`)))
		if err == nil || !strings.Contains(err.Error()+hintOf(err), c.want) {
			t.Errorf("%s: %v (%s), want %q", c.name, err, hintOf(err), c.want)
		}
	}
}

func TestMemoryImport_IsInTheMemoryCommandAndNeedsAContext(t *testing.T) {
	root := NewRootCommand()
	cmd, _, err := root.Find([]string{"memory", "import"})
	if err != nil || cmd.Name() != "import" {
		t.Fatalf("kubectl kmoot memory import is not a command: %v", err)
	}
	for _, flag := range []string{"file", "scope", "dry-run"} {
		if cmd.Flags().Lookup(flag) == nil {
			t.Errorf("kubectl kmoot memory import lost the flag --%s", flag)
		}
	}
	if cmd.Annotations[stateAnnotation] != "true" {
		t.Error("an import changes state and must need a Kubernetes context")
	}
}
