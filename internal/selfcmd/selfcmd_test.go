package selfcmd

import (
	"errors"
	"testing"
)

func TestResolve(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/kubectl-kmoot", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	exe := func(p string, err error) func() (string, error) { return func() (string, error) { return p, err } }
	for name, c := range map[string]struct {
		look func(string) (string, error)
		exe  func() (string, error)
		want string
	}{
		"on the path":     {found, exe("/x/kubectl-kmoot-125", nil), "kubectl kmoot"},
		"not on the path": {missing, exe(`C:\Users\a\kubectl-kmoot-125.exe`, nil), `C:\Users\a\kubectl-kmoot-125.exe`},
		"spaces":          {missing, exe(`C:\My Tools\kubectl-kmoot.exe`, nil), `& 'C:\My Tools\kubectl-kmoot.exe'`},
		"unknown binary":  {missing, exe("", errors.New("no")), "kubectl kmoot"},
		"empty path":      {missing, exe("", nil), "kubectl kmoot"},
	} {
		if got := Resolve("windows", c.look, c.exe); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestRewriteNamesOnlyCommands(t *testing.T) {
	Override = `C:\k\kubectl-kmoot.exe`
	defer func() { Override = "" }()
	got := Rewrite("Check with: kubectl kmoot moot list; kubectl kmoot port-forwards to it; run kubectl kmoot logout and a newer kubectl kmoot")
	want := `Check with: C:\k\kubectl-kmoot.exe moot list; kubectl kmoot port-forwards to it; run C:\k\kubectl-kmoot.exe logout and a newer kubectl kmoot`
	if got != want {
		t.Errorf("got %q", got)
	}
	Override = "kubectl kmoot"
	if Rewrite("kubectl kmoot moot list") != "kubectl kmoot moot list" {
		t.Error("on the path, the text stays")
	}
}

// A path with spaces is quoted for the shell it will be pasted into: PowerShell runs `& 'path'`, and a POSIX shell
// expands nothing inside single quotes (a "$" or a backtick stays text, a single quote is closed and reopened).
func TestResolveQuotesForTheShell(t *testing.T) {
	missing := func(string) (string, error) { return "", errors.New("not found") }
	exe := func(p string) func() (string, error) { return func() (string, error) { return p, nil } }
	for name, c := range map[string]struct{ goos, path, want string }{
		"windows spaces":      {"windows", `C:\Jane Doe\kubectl-kmoot.exe`, `& 'C:\Jane Doe\kubectl-kmoot.exe'`},
		"windows quote":       {"windows", `C:\Jane's Tools\kubectl-kmoot.exe`, `& 'C:\Jane''s Tools\kubectl-kmoot.exe'`},
		"posix spaces":        {"linux", "/home/Jane Doe/kubectl-kmoot", `'/home/Jane Doe/kubectl-kmoot'`},
		"posix dollar, quote": {"linux", "/home/$USER 's/kubectl-kmoot", `'/home/$USER '\''s/kubectl-kmoot'`},
		"posix no spaces":     {"linux", "/opt/kubectl-kmoot", "/opt/kubectl-kmoot"},
		"windows no spaces":   {"windows", `C:\k\kubectl-kmoot.exe`, `C:\k\kubectl-kmoot.exe`},
	} {
		if got := Resolve(c.goos, missing, exe(c.path)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestArgQuotesOnlyWhatAShellWouldSplitOrExpand(t *testing.T) {
	for _, c := range []struct{ goos, text, want string }{
		{"linux", "/home/a/model.yaml", "/home/a/model.yaml"},
		{"linux", "kind-kubemoot", "kind-kubemoot"},
		{"linux", "/home/Jane Doe/m.yaml", "'/home/Jane Doe/m.yaml'"},
		{"linux", "/tmp/$HOME/m", "'/tmp/$HOME/m'"},
		{"linux", `/tmp/a\b`, `'/tmp/a\b'`},
		{"windows", `C:\Users\jane\m.yaml`, `C:\Users\jane\m.yaml`},
		{"windows", `C:\Users\Jane Doe\m.yaml`, `'C:\Users\Jane Doe\m.yaml'`},
		{"windows", `C:\Users\J'D\m.yaml`, `'C:\Users\J''D\m.yaml'`},
	} {
		if got := Arg(c.text, c.goos); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.goos, c.text, got, c.want)
		}
	}
}
