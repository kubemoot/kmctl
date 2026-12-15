package cmd

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmoot/internal/client"
	"github.com/kubemoot/kubemoot/operator/pkg/crewmemory"
	"github.com/kubemoot/kubemoot/operator/pkg/crewmemory/ompi"
	"github.com/kubemoot/kubemoot/operator/pkg/crewscope"
	"github.com/kubemoot/kubemoot/operator/pkg/mootstore"
)

// The OMPI export compliance tests. They are pinned to one version of the spec, the editors' draft
// the fixtures in testdata/ompi come from, so the export cannot be removed or drift from the format
// without a failing test. When the spec moves, change the pin, the fixtures and the export together.
const (
	pinnedSpecVersion = "0.6"
	pinnedSpecCommit  = "5fd045c5a492fd51aca4a65cdf817d5a9f37c8a1"
)

const (
	memoryExportKey = "kubemoot-operator-report/memory-export/" + contextNS + "/demo"
	personExportKey = "moot-door/api/v1/memory/person/export"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "ompi", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestOMPICompliance_PinnedToTheSpecVersion(t *testing.T) {
	if ompi.SpecVersion != pinnedSpecVersion || ompi.SpecCommit != pinnedSpecCommit {
		t.Fatalf("the export is for spec v%s (%s), these tests and fixtures are for v%s (%s): update both together",
			ompi.SpecVersion, ompi.SpecCommit, pinnedSpecVersion, pinnedSpecCommit)
	}
	var memory struct {
		Protocol string `json:"protocol_version"`
	}
	if err := json.Unmarshal(fixture(t, "appendix-a-memory.json"), &memory); err != nil || memory.Protocol != pinnedSpecVersion {
		t.Errorf("the Appendix A fixture is of protocol %q, want %q (%v)", memory.Protocol, pinnedSpecVersion, err)
	}
}

func TestOMPICompliance_TheSpecsOwnExamplesPassTheSchemaKmootChecksWith(t *testing.T) {
	for name, check := range map[string]func([]byte) error{
		"appendix-a-memory.json":   ompi.ValidateMemory,
		"appendix-b-memory.json":   ompi.ValidateMemory,
		"appendix-a-manifest.json": ompi.ValidateManifest,
	} {
		if err := check(fixture(t, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOMPICompliance_TheSchemaRefusesWhatTheSpecRequires(t *testing.T) {
	for _, field := range []string{"identifier", "media_type", "created_at", "body"} {
		var m map[string]any
		if err := json.Unmarshal(fixture(t, "appendix-b-memory.json"), &m); err != nil {
			t.Fatal(err)
		}
		delete(m, field)
		raw, _ := json.Marshal(m)
		if ompi.ValidateMemory(raw) == nil {
			t.Errorf("a memory without %s was accepted", field)
		}
	}
}

// operatorZip is the zip the operator's memory export answers with, built with the operator's own
// export from the facts the Moot store holds.
func operatorZip(t *testing.T, scope crewscope.Scope, kind, ref string, facts []mootstore.Fact) []byte {
	t.Helper()
	res := crewmemory.FromStore(scope.Namespace, kind, ref, facts)
	_, files, err := ompi.ExportFiles(res, scope, false, ompi.Options{ExportedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ompi.Archive(files)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

var storeFactsFixture = []mootstore.Fact{
	{ID: "hardware/gpu0", Text: "RTX 5090, 32 GiB", Scope: "crew", CreatedAt: time.Date(2026, 10, 30, 10, 0, 0, 0, time.UTC),
		UpdatedAt:  time.Date(2026, 10, 31, 10, 0, 0, 0, time.UTC),
		Attributes: map[string]string{"topic": "hardware", "key": "gpu0", "learnedBy": "demo-specialist-0"}},
	{ID: "notes/rack", Text: "The rack is in the garage.", Scope: "crew", CreatedAt: time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC),
		Attributes: map[string]string{"topic": "notes", "key": "rack"}},
	{ID: "ops/login", Text: "password=hunter2hunter2", Scope: "crew", CreatedAt: time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC),
		Attributes: map[string]string{"topic": "ops", "key": "login"}},
}

func serveZip(s *fakeAPIServer, body []byte) *exportSeen {
	seen := &exportSeen{}
	s.setProxy(memoryExportKey, func(w http.ResponseWriter, r *http.Request) {
		seen.query, seen.headers = r.URL.Query(), r.Header.Clone()
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(body)
	})
	return seen
}

// readTree reads every file under dir, by path relative to it.
func readTree(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		files[filepath.ToSlash(rel)] = raw
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// checkOMPILayout checks what an export directory must hold to be an OMPI export of the pinned spec:
// a manifest that names the version, and one memory object per fact, each valid against the schema and
// carrying the fields the spec requires. It returns the memories by identifier.
func checkOMPILayout(t *testing.T, dir string, wantMemories int) map[string]map[string]any {
	t.Helper()
	files := readTree(t, dir)
	checkManifestFile(t, files[ompi.ManifestFile])
	memories := map[string]map[string]any{}
	for name, raw := range files {
		if name == ompi.ManifestFile {
			continue
		}
		if filepath.Dir(name) != ompi.MemoriesDir {
			t.Errorf("unexpected file %s", name)
			continue
		}
		obj := checkMemoryFile(t, name, raw)
		memories[obj["identifier"].(string)] = obj
	}
	if len(memories) != wantMemories {
		t.Errorf("%d memory object(s), want %d", len(memories), wantMemories)
	}
	return memories
}

// checkManifestFile checks a manifest against the schema and the pinned protocol version.
func checkManifestFile(t *testing.T, manifest []byte) {
	t.Helper()
	if manifest == nil {
		t.Fatalf("no %s in the export", ompi.ManifestFile)
	}
	if err := ompi.ValidateManifest(manifest); err != nil {
		t.Errorf("manifest: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(manifest, &m); err != nil || m["protocol_version"] != pinnedSpecVersion {
		t.Errorf("manifest protocol_version = %v, want %q (%v)", m["protocol_version"], pinnedSpecVersion, err)
	}
}

// checkMemoryFile checks one memory object against the schema and the fields the spec requires.
func checkMemoryFile(t *testing.T, name string, raw []byte) map[string]any {
	t.Helper()
	if err := ompi.ValidateMemory(raw); err != nil {
		t.Errorf("%s: %v", name, err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"identifier", "media_type", "created_at", "body"} {
		if obj[field] == nil || obj[field] == "" {
			t.Errorf("%s lacks the required %s", name, field)
		}
	}
	return obj
}

func TestMemoryExport_CrewZipBecomesAnOMPIExportOfThePinnedSpec(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveZip(s, operatorZip(t, crewscope.Scope{Namespace: contextNS, Crew: "demo"}, "crew", "demo", storeFactsFixture))
	dir := filepath.Join(t.TempDir(), "mem")
	out, _, err := s.kmoot(t, "memory", "export", "demo", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "export", out, "left out 1 entry(ies); list them with --report", "wrote 2 memory object(s) of team-a/demo to "+dir)
	memories := checkOMPILayout(t, dir, 2)
	var bodies []string
	for _, m := range memories {
		bodies = append(bodies, m["body"].(string))
	}
	sort.Strings(bodies)
	if strings.Join(bodies, "|") != "RTX 5090, 32 GiB|The rack is in the garage." {
		t.Errorf("bodies = %v", bodies)
	}
	if strings.Contains(string(readAll(t, dir)), "hunter2") {
		t.Error("a fact that holds a credential reached the export")
	}
	if got := seen.query["scope"]; len(got) != 1 || got[0] != "crew" {
		t.Errorf("scope = %v", got)
	}
	if _, ok := seen.query["allowUnscreened"]; ok {
		t.Error("kmoot asked for an unscreened export")
	}
	if got := seen.headers.Get("Authorization"); got != "Bearer fake-token" {
		t.Errorf("Authorization = %q, want the kubeconfig token", got)
	}
}

func readAll(t *testing.T, dir string) []byte {
	t.Helper()
	var all []byte
	for _, raw := range readTree(t, dir) {
		all = append(all, raw...)
	}
	return all
}

func TestMemoryExport_TheExportIsTheOperatorsByteForByte(t *testing.T) {
	scope := crewscope.Scope{Namespace: contextNS, Crew: "demo"}
	archive := operatorZip(t, scope, "crew", "demo", storeFactsFixture[:2])
	s := newFakeAPIServer(t)
	serveZip(s, archive)
	dir := filepath.Join(t.TempDir(), "mem")
	if _, _, err := s.kmoot(t, "memory", "export", "demo", "--dir", dir); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	got := readTree(t, dir)
	if len(got) != len(zr.File) {
		t.Fatalf("%d files written, the zip holds %d", len(got), len(zr.File))
	}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()
		if !bytes.Equal(got[zf.Name], buf.Bytes()) {
			t.Errorf("%s differs from the operator's", zf.Name)
		}
	}
}

func TestMemoryExport_MootScopeAndTheDefaultDirectory(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := serveZip(s, operatorZip(t, crewscope.Scope{Namespace: contextNS}, "moot", "", storeFactsFixture[:1]))
	t.Chdir(t.TempDir())
	out, _, err := s.kmoot(t, "memory", "export", "demo", "--scope", "moot")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "moot export", out, "wrote 1 memory object(s) of the Moot of team-a to ."+string(filepath.Separator)+"team-a-moot-memory")
	checkOMPILayout(t, "team-a-moot-memory", 1)
	if got := seen.query["scope"]; len(got) != 1 || got[0] != "moot" {
		t.Errorf("scope = %v", got)
	}
}

func TestMemoryExport_ReportListsWhatWasLeftOutAndWritesNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	seen := &exportSeen{}
	s.setProxy(memoryExportKey, func(w http.ResponseWriter, r *http.Request) {
		seen.query = r.URL.Query()
		writeJSON(w, http.StatusOK, map[string]any{"namespace": contextNS, "scope": "crew", "crew": "demo", "memories": 2,
			"leftOut": []map[string]string{{"key": "team-a.demo.#ab12", "reason": "holds a credential"}}})
	})
	t.Chdir(t.TempDir())
	out, _, err := s.kmoot(t, "memory", "export", "demo", "--report")
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "report", out, `left out "team-a.demo.#ab12": holds a credential`, "would write 2 memory object(s) of team-a/demo")
	if got := seen.query["report"]; len(got) != 1 || got[0] != "true" {
		t.Errorf("report = %v", got)
	}
	if entries, _ := os.ReadDir("."); len(entries) != 0 {
		t.Errorf("a report wrote %v", entries)
	}
}

func TestMemoryExport_RefusesWhatIsNotAValidOMPIExportAndWritesNothing(t *testing.T) {
	valid := operatorZip(t, crewscope.Scope{Namespace: contextNS, Crew: "demo"}, "crew", "demo", storeFactsFixture[:1])
	zr, _ := zip.NewReader(bytes.NewReader(valid), int64(len(valid)))
	good := map[string][]byte{}
	for _, zf := range zr.File {
		rc, _ := zf.Open()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(rc)
		_ = rc.Close()
		good[zf.Name] = buf.Bytes()
	}
	mutate := func(f func(map[string][]byte)) []byte {
		files := map[string][]byte{}
		for k, v := range good {
			files[k] = v
		}
		f(files)
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for k, v := range files {
			w, _ := zw.Create(k)
			_, _ = w.Write(v)
		}
		_ = zw.Close()
		return buf.Bytes()
	}
	memoryName := func(files map[string][]byte) string {
		for k := range files {
			if strings.HasPrefix(k, ompi.MemoriesDir+"/") {
				return k
			}
		}
		return ""
	}
	cases := map[string][]byte{
		"not a zip":    []byte("this is not a zip"),
		"no manifest":  mutate(func(f map[string][]byte) { delete(f, ompi.ManifestFile) }),
		"bad manifest": mutate(func(f map[string][]byte) { f[ompi.ManifestFile] = []byte(`{"protocol_version":1}`) }),
		"memory without id": mutate(func(f map[string][]byte) {
			f[memoryName(f)] = []byte(`{"media_type":"text/plain","created_at":"2026-10-14T00:00:00Z","body":"x"}`)
		}),
		"stray file":  mutate(func(f map[string][]byte) { f["notes.txt"] = []byte("x") }),
		"path escape": mutate(func(f map[string][]byte) { f["memories/../../evil.json"] = good[memoryName(f)] }),
	}
	for name, body := range cases {
		s := newFakeAPIServer(t)
		serveZip(s, body)
		dir := filepath.Join(t.TempDir(), "mem")
		stderr, code := s.run(t, "memory", "export", "demo", "--dir", dir)
		wantInStderr(t, stderr, code, []string{"Nothing was written"}, nil)
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s: the directory was written", name)
		}
	}
}

func TestMemoryExport_RefusesANonEmptyDirectory(t *testing.T) {
	s := newFakeAPIServer(t)
	serveZip(s, operatorZip(t, crewscope.Scope{Namespace: contextNS, Crew: "demo"}, "crew", "demo", storeFactsFixture[:1]))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr, code := s.run(t, "memory", "export", "demo", "--dir", dir)
	wantInStderr(t, stderr, code, []string{"could not write the memory export", "Nothing was written"}, nil)
	if raw, _ := os.ReadFile(filepath.Join(dir, "keep.txt")); string(raw) != "mine" {
		t.Error("an existing file was touched")
	}
}

func TestMemoryExport_OperatorRefusals(t *testing.T) {
	for _, tc := range []struct {
		code   int
		text   string
		wanted []string
	}{
		{http.StatusForbidden, "no", []string{"refused the memory export", "kubectl auth can-i get crews.kubemoot.ai/demo -n team-a"}},
		{http.StatusUnauthorized, "no", []string{"did not accept your Kubernetes token"}},
		{http.StatusBadRequest, "scope is crew or moot", []string{"scope is crew or moot"}},
		{http.StatusServiceUnavailable, "crew memory export is not available", []string{"cannot export memory", "kubectl kmoot moot list"}},
		{http.StatusBadGateway, "crew memory is not reachable", []string{"could not export the memory", "kubectl logs -n kubemoot deploy/kubemoot-operator"}},
	} {
		s := newFakeAPIServer(t)
		s.setProxy(memoryExportKey, func(w http.ResponseWriter, _ *http.Request) { http.Error(w, tc.text, tc.code) })
		stderr, code := s.run(t, "memory", "export", "demo", "--dir", filepath.Join(t.TempDir(), "m"))
		if tc.code == http.StatusBadRequest {
			wantInStderrExit(t, stderr, code, 2, tc.wanted, nil)
			continue
		}
		wantInStderr(t, stderr, code, tc.wanted, nil)
	}
}

func TestMemoryExport_UsageErrors(t *testing.T) {
	s := newFakeAPIServer(t)
	for _, tc := range []struct {
		args   []string
		wanted string
	}{
		{[]string{"memory", "export", "demo", "--scope", "everyone"}, `--scope is crew, moot or person, not "everyone"`},
		{[]string{"memory", "export", "demo", "--scope", "person", "--report"}, "--report is for the crew and moot scopes"},
		{[]string{"memory", "export", "Not A Crew"}, "crew"},
	} {
		stderr, code := s.run(t, tc.args...)
		wantInStderrExit(t, stderr, code, 2, []string{tc.wanted}, nil)
	}
}

func TestMemoryExport_PersonScopeBuildsTheExportFromTheDoorsAnswer(t *testing.T) {
	s := newFakeAPIServer(t)
	var asked string
	s.setProxy(personExportKey, func(w http.ResponseWriter, r *http.Request) {
		asked = r.Method + " " + r.URL.Path
		writeJSON(w, http.StatusOK, map[string]any{"facts": []map[string]string{
			{"namespace": contextNS, "topic": "prefs", "key": "units", "value": "metric", "learnedBy": "demo-specialist-0",
				"learnedAt": "2026-11-01T10:00:00Z", "usedAt": "2026-11-02T10:00:00Z", "scope": "person"},
			{"namespace": contextNS, "topic": "notes", "key": "blank", "value": "", "learnedAt": "2026-11-01T12:00:00Z", "scope": "person"},
			{"namespace": contextNS, "topic": "ops", "key": "login", "value": "token=abcdefghijklmnop0123456789", "learnedAt": "2026-11-01T11:00:00Z", "scope": "person"},
		}})
	})
	dir := filepath.Join(t.TempDir(), "mine")
	out, _, err := s.kmoot(t, "memory", "export", "demo", "--scope", "person", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	assertContains(t, "person export", out, "left out ", "wrote 1 memory object(s) of your own memory in team-a to "+dir)
	if !strings.HasSuffix(asked, "/api/v1/memory/person/export") || !strings.HasPrefix(asked, "GET ") {
		t.Errorf("asked %q", asked)
	}
	memories := checkOMPILayout(t, dir, 1)
	for _, m := range memories {
		scope, _ := json.Marshal(m["scope"])
		if !strings.Contains(string(scope), "person:"+contextNS+"/") || m["body"] != "metric" {
			t.Errorf("memory = %v", m)
		}
	}
	if strings.Contains(string(readAll(t, dir)), "abcdefghijklmnop") {
		t.Error("a fact that holds a credential reached the export")
	}
}

func TestMemoryExport_PersonScopeFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		serve  http.HandlerFunc
		wanted []string
	}{
		{"unknown person", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) },
			[]string{"does not know you as a person", "kubectl kmoot login --crew demo"}},
		{"not json", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
			[]string{"the door's answer is not readable", "Nothing was written"}},
		{"store down", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "down", http.StatusServiceUnavailable) },
			[]string{"is not ready"}},
	} {
		s := newFakeAPIServer(t)
		s.add("crews", contextNS, "demo", nil)
		s.setProxy(personExportKey, tc.serve)
		dir := filepath.Join(t.TempDir(), "mine")
		stderr, code := s.run(t, "memory", "export", "demo", "--scope", "person", "--dir", dir)
		wantInStderr(t, stderr, code, tc.wanted, nil)
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("%s: the directory was written", tc.name)
		}
	}
}

func TestMemoryExport_AMootBeingCreatedSendsNothing(t *testing.T) {
	s := newFakeAPIServer(t)
	delete(s.objs, objKey("moots", "", contextMoot))
	called := false
	s.setProxy(personExportKey, func(http.ResponseWriter, *http.Request) { called = true })
	stderr, code := s.run(t, "memory", "export", "demo", "--scope", "person")
	wantInStderr(t, stderr, code, []string{"is being created, so nothing was sent"}, nil)
	if called {
		t.Error("the door was asked")
	}
}

// The write commands exist, change state (so the context is checked first), carry the flags the
// reference documents and take no NATS address.
func TestMemoryWriteCommandsExistWithTheirFlags(t *testing.T) {
	root := newRootCommand(client.NewFactory())
	flags := map[string][]string{
		"add":    {"scope", "from-file", "dry-run"},
		"edit":   {"scope", "from-file", "dry-run"},
		"delete": {"scope", "dry-run", "yes"},
		"clear":  {"scope", "dry-run", "yes"},
	}
	for name, want := range flags {
		c, _, err := root.Find([]string{"memory", name})
		if err != nil || c.Name() != name {
			t.Errorf("kubectl kmoot memory %s is missing", name)
			continue
		}
		if !changesClusterState(c) {
			t.Errorf("kubectl kmoot memory %s must declare that it changes state", name)
		}
		for _, f := range want {
			if c.Flags().Lookup(f) == nil {
				t.Errorf("kubectl kmoot memory %s has no --%s", name, f)
			}
		}
		if c.Flags().Lookup("nats-url") != nil {
			t.Errorf("kubectl kmoot memory %s must not take a NATS address", name)
		}
	}
}

func zipOfFiles(names []string, size int) *bytes.Reader {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, _ := zw.Create(n)
		_, _ = w.Write(make([]byte, size))
	}
	_ = zw.Close()
	return bytes.NewReader(buf.Bytes())
}

func TestReadMemoryZip_BoundsWhatItUnpacks(t *testing.T) {
	many := make([]string, memoryEntryLimit+1)
	for i := range many {
		many[i] = "memories/" + strconv.Itoa(i) + ".json"
	}
	old := memoryUnpackedLimit
	memoryUnpackedLimit = 100
	t.Cleanup(func() { memoryUnpackedLimit = old })
	for name, tc := range map[string]struct {
		names []string
		size  int
		want  string
	}{
		"too many files":    {many, 0, "more than"},
		"a file twice":      {[]string{"memories/a.json", "memories/a.json"}, 1, "twice"},
		"a file too large":  {[]string{"memories/a.json"}, memoryFileLimit + 1, "is larger than"},
		"too much unpacked": {[]string{"memories/a.json", "memories/b.json"}, 60, "unpacks to more than"},
	} {
		if _, err := readMemoryZip(zipOfFiles(tc.names, tc.size)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestMemoryExport_OriginIsForAPersonsExport(t *testing.T) {
	s := newFakeAPIServer(t)
	stderr, code := s.run(t, "memory", "export", "demo", "--origin", "store:x")
	wantInStderrExit(t, stderr, code, 2, []string{"--origin is for a person's export"}, nil)
}

func TestMemoryExport_PersonAnswerTooLarge(t *testing.T) {
	s := newFakeAPIServer(t)
	s.setProxy(personExportKey, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte(" "), personMemoryLimit+10))
	})
	dir := filepath.Join(t.TempDir(), "mine")
	stderr, code := s.run(t, "memory", "export", "demo", "--scope", "person", "--dir", dir)
	wantInStderr(t, stderr, code, []string{"too large to read"}, nil)
	if _, err := os.Stat(dir); err == nil {
		t.Error("the directory was written")
	}
}
