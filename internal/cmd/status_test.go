package cmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/client"
)

func TestStatusCommand_Construction(t *testing.T) {
	cmd := newStatusCommand(client.NewFactory())
	if cmd.Use != "status" {
		t.Errorf("Use = %q, want %q", cmd.Use, "status")
	}
}

func TestStatusCommand_RejectsArgs(t *testing.T) {
	// cobra validates Args before RunE, so this never reaches the cluster call.
	cmd := newStatusCommand(client.NewFactory())
	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"extra"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected error for unexpected positional arg, got nil")
	}
}

func TestStatus_StructuredOutput(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmctl(t, "status", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var got statusReport
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("status -o json is not JSON: %v\n%s", err, out)
	}
	if !got.Cluster.Reachable || got.Cluster.Version != "v1.33.1" || !got.Kubemoot.Installed || got.Kubemoot.Group != "kubemoot.ai" {
		t.Errorf("status = %+v", got)
	}
}

func TestStatus_YAMLRefusesNameAndNotesNoKubemoot(t *testing.T) {
	s := newFakeAPIServer(t)
	out, _, err := s.kmctl(t, "status", "-o", "yaml")
	if err != nil || !strings.Contains(out, "installed: true") {
		t.Errorf("status -o yaml: %q, %v", out, err)
	}
	if _, _, err := s.kmctl(t, "status", "-o", "name"); err == nil {
		t.Error("status has no names: -o name is refused")
	}
	s.noKubemoot = true
	out, _, _ = s.kmctl(t, "status", "-o", "json")
	if !strings.Contains(out, `"installed": false`) {
		t.Errorf("a cluster without Kubemoot says so: %s", out)
	}
}

func TestListsAcceptNameAndWide(t *testing.T) {
	s := newFakeAPIServer(t)
	s.add("crews", contextNS, "demo", nil)
	out, _, err := s.kmctl(t, "crew", "list", "-o", "name")
	if err != nil || out != "crew.kubemoot.ai/demo\n" {
		t.Errorf("crew list -o name: %q, %v", out, err)
	}
	out, _, err = s.kmctl(t, "crew", "get", "demo", "-o", "name")
	if err != nil || out != "crew.kubemoot.ai/demo\n" {
		t.Errorf("crew get -o name: %q, %v", out, err)
	}
	for _, args := range [][]string{{"model", "list"}, {"moot", "list"}, {"conversation", "list", "demo"}} {
		if _, _, err := s.kmctl(t, append(args, "-o", "wide")...); err != nil && strings.Contains(err.Error(), "unsupported output") {
			t.Errorf("%v -o wide is refused: %v", args, err)
		}
	}
	if _, _, err := s.kmctl(t, "model", "list", "-o", "name"); err != nil {
		t.Errorf("model list -o name: %v", err)
	}
}
