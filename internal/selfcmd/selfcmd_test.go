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
		"spaces":          {missing, exe(`C:\My Tools\kmctl.exe`, nil), `"C:\My Tools\kmctl.exe"`},
		"unknown binary":  {missing, exe("", errors.New("no")), "kmctl"},
		"empty path":      {missing, exe("", nil), "kmctl"},
	} {
		if got := Resolve(c.look, c.exe); got != c.want {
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
