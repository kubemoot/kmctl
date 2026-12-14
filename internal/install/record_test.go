package install

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRecordRoundTripAndSetOnce(t *testing.T) {
	path := RecordPath(t.TempDir(), "kind-kubemoot")
	rec, _ := LoadRecord(path)
	expect(t, !rec.Exists(), "a missing file is an empty record")
	for _, kv := range [][2]string{{"context", "kind-kubemoot"}, {"cluster_created", "true"}, {"cluster_created", "false"}, {"namespace", "nats"}, {"namespace", "nats"}} {
		_ = rec.SetOnce(kv[0], kv[1])
	}
	_ = rec.Add("namespace", "nats")
	_ = rec.Add("kind_name", "kubemoot")
	again, err := LoadRecord(path)
	expect(t, err == nil, "reload: %v", err)
	expect(t, again.Get("cluster_created") == "true", "the first writer must win, got %q", again.Get("cluster_created"))
	expect(t, len(again.All("namespace")) == 1, "a value is recorded once, got %v", again.All("namespace"))
	info, _ := os.Stat(path)
	// Windows has no Unix permission bits: files carry the read-write flags only.
	expect(t, runtime.GOOS == "windows" || info.Mode().Perm() == 0o600, "record mode %v", info.Mode().Perm())
	expect(t, again.Forget() == nil && !again.Exists(), "forget failed")
	_, err = os.Stat(path)
	expect(t, errors.Is(err, os.ErrNotExist), "record file still there")
}

// A record may name only what the install makes, so a hand-edited or hostile file cannot make the
// uninstall delete something the install never touched.
func TestRecordRefusesUntrustedContent(t *testing.T) {
	for _, line := range []string{
		"namespace=kube-system",
		"namespace=default",
		"release=prometheus/monitoring",
		"moot=production",
		"crd_group=cert-manager.io",
		"secret=kube-system/token",
		"manifest=../../etc/passwd",
		"context=$(rm -rf /)",
		"fingerprint_server=file:///etc/passwd",
		"unknown_key=x",
		"no equals sign",
	} {
		path := filepath.Join(t.TempDir(), "x.state")
		_ = os.WriteFile(path, []byte("context=ok\n"+line+"\n"), 0o600)
		if _, err := LoadRecord(path); !errors.Is(err, ErrRecordUntrusted) {
			t.Errorf("%q was accepted: %v", line, err)
		}
		rec := &Record{Path: filepath.Join(t.TempDir(), "y.state")}
		if k, _, ok := strings.Cut(line, "="); ok && rec.Add(k, strings.SplitN(line, "=", 2)[1]) == nil {
			t.Errorf("Add accepted %q", line)
		}
	}
	path := filepath.Join(t.TempDir(), "k.state")
	_ = os.WriteFile(path, []byte("context=my-cluster\nkind_name=other\n"), 0o600)
	if _, err := LoadRecord(path); !errors.Is(err, ErrRecordUntrusted) {
		t.Errorf("a kind name that disagrees with its context was accepted: %v", err)
	}
}

func TestRecordPathKeepsNamesSafe(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "d")
	got := RecordPath(dir, "arn:aws:eks/us-east-1/x y")
	if filepath.Dir(got) != dir || strings.ContainsAny(filepath.Base(got), "/: ") {
		t.Errorf("unsafe path %s", got)
	}
}

func recordWith(t *testing.T, lines ...string) *Record {
	t.Helper()
	path := filepath.Join(t.TempDir(), "r.state")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := LoadRecord(path)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func planText(plan []Action) string {
	var out []string
	for _, a := range plan {
		out = append(out, a.String())
	}
	return strings.Join(out, "\n")
}

// uninstall removes only what was recorded: an existing cluster's own namespaces and releases are not in
// the plan, and the cluster itself is deleted only when kmoot made it.
func TestPlanRemovesOnlyWhatWasRecorded(t *testing.T) {
	rec := recordWith(t, "context=prod", "cluster_created=false", "namespace=nats", "namespace=hello",
		"release=nats/nats", "release=kubemoot-operator/kubemoot", "moot=hello", "crd_group=kubemoot.ai", "secret=kubemoot/kubemoot-nats-trust")
	plan, err := rec.Plan(UninstallOptions{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `delete-crew hello
delete-moot hello
uninstall-release kubemoot-operator kubemoot
uninstall-release nats nats
delete-secret kubemoot kubemoot-nats-trust
delete-crds kubemoot.ai
delete-namespace nats
delete-namespace hello
forget-record`
	if got := planText(plan); got != want {
		t.Errorf("plan:\n%s\nwant:\n%s", got, want)
	}
	for _, never := range []string{"kind", "kube-system", "ollama", "cnpg", "delete-cluster"} {
		if strings.Contains(planText(plan), never) {
			t.Errorf("the plan mentions %q, which was not recorded", never)
		}
	}
}

func TestPlanForACreatedKindClusterDeletesItWhole(t *testing.T) {
	rec := recordWith(t, "context=kind-kubemoot", "cluster_created=true", "kind_name=kubemoot", "namespace=nats", "release=nats/nats")
	plan, _ := rec.Plan(UninstallOptions{}, nil)
	if got := planText(plan); got != "delete-kind-cluster kubemoot\nforget-record" {
		t.Errorf("plan = %q", got)
	}
	plan, _ = rec.Plan(UninstallOptions{KeepCluster: true}, nil)
	if strings.Contains(planText(plan), "delete-kind-cluster") || !strings.Contains(planText(plan), "uninstall-release nats nats") {
		t.Errorf("--keep-cluster plan = %q", planText(plan))
	}
}

func TestPlanStopsAtMootsItDidNotCreate(t *testing.T) {
	rec := recordWith(t, "context=prod", "cluster_created=false", "moot=hello", "crd_group=kubemoot.ai", "crd_group=cnpg.io", "release=cnpg/cnpg-system")
	if _, err := rec.Plan(UninstallOptions{}, []string{"team-a"}); err == nil || !strings.Contains(err.Error(), "team-a") {
		t.Fatalf("err = %v", err)
	}
	plan, err := rec.Plan(UninstallOptions{IncludeOthers: true}, []string{"team-a"})
	if err != nil || !strings.HasPrefix(planText(plan), "delete-moot team-a") {
		t.Errorf("--include-others: %v %q", err, planText(plan))
	}
	if !strings.Contains(planText(plan), "delete-crds cnpg.io") {
		t.Error("the cnpg.io CRDs were recorded as this install's, so they are removed")
	}
}

func TestRecordRewriteKeepsTheFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file modes")
	}
	path := RecordPath(t.TempDir(), "kind-kubemoot")
	rec, _ := LoadRecord(path)
	expect(t, rec.Add("context", "kind-kubemoot") == nil, "the first line is recorded")
	expect(t, os.Chmod(path, 0o640) == nil, "the record's mode is set")
	expect(t, rec.Replace([]string{"finished"}, [][2]string{{"finished", "2026-12-13T08:00:00Z"}}) == nil, "the rewrite succeeds")
	info, err := os.Stat(path)
	expect(t, err == nil, "the record exists after the rewrite")
	expect(t, info.Mode().Perm() == 0o640, "the rewrite keeps the mode the user set, not CreateTemp's 0600")
	again, _ := LoadRecord(path)
	expect(t, again.Get("finished") == "2026-12-13T08:00:00Z", "the rewritten value is read back")
}
