package selfcmd

import (
	"errors"
	"testing"
)

func TestResolve(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/kmctl", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	exe := func(p string, err error) func() (string, error) { return func() (string, error) { return p, err } }
	for name, c := range map[string]struct {
		look func(string) (string, error)
		exe  func() (string, error)
		want string
	}{
		"on the path":     {found, exe("/x/kmctl-125", nil), "kmctl"},
		"not on the path": {missing, exe(`C:\Users\a\kmctl-125.exe`, nil), `C:\Users\a\kmctl-125.exe`},
		"spaces":          {missing, exe(`C:\My Tools\kmctl.exe`, nil), `& 'C:\My Tools\kmctl.exe'`},
		"unknown binary":  {missing, exe("", errors.New("no")), "kmctl"},
		"empty path":      {missing, exe("", nil), "kmctl"},
	} {
		if got := Resolve("windows", c.look, c.exe); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestRewriteNamesOnlyCommands(t *testing.T) {
	Override = `C:\k\kmctl.exe`
	defer func() { Override = "" }()
	got := Rewrite("Check with: kmctl moot list; kmctl port-forwards to it; run kmctl logout and a newer kmctl")
	want := `Check with: C:\k\kmctl.exe moot list; kmctl port-forwards to it; run C:\k\kmctl.exe logout and a newer kmctl`
	if got != want {
		t.Errorf("got %q", got)
	}
	Override = "kmctl"
	if Rewrite("kmctl moot list") != "kmctl moot list" {
		t.Error("on the path, the text stays")
	}
}

// A path with spaces is quoted for the shell it will be pasted into: PowerShell runs `& 'path'`, and a POSIX shell
// expands nothing inside single quotes (a "$" or a backtick stays text, a single quote is closed and reopened).
func TestResolveQuotesForTheShell(t *testing.T) {
	missing := func(string) (string, error) { return "", errors.New("not found") }
	exe := func(p string) func() (string, error) { return func() (string, error) { return p, nil } }
	for name, c := range map[string]struct{ goos, path, want string }{
		"windows spaces":      {"windows", `C:\Jane Doe\kmctl.exe`, `& 'C:\Jane Doe\kmctl.exe'`},
		"windows quote":       {"windows", `C:\Jane's Tools\kmctl.exe`, `& 'C:\Jane''s Tools\kmctl.exe'`},
		"posix spaces":        {"linux", "/home/Jane Doe/kmctl", `'/home/Jane Doe/kmctl'`},
		"posix dollar, quote": {"linux", "/home/$USER 's/kmctl", `'/home/$USER '\''s/kmctl'`},
		"posix no spaces":     {"linux", "/opt/kmctl", "/opt/kmctl"},
		"windows no spaces":   {"windows", `C:\k\kmctl.exe`, `C:\k\kmctl.exe`},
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
