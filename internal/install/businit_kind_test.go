//go:build kind

package install

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBusInitOverridesReachTheContainerInKind is the medium tier: the same override construction as the
// install's, run by the real kubectl against a throwaway kind cluster with a tiny image, proves the args
// reach the container. A test on the JSON alone misses how kubectl run merges the override into its pod.
// Run it with `make test-businit-kind` (needs docker, kind and kubectl; the image is pulled by the node).
func TestBusInitOverridesReachTheContainerInKind(t *testing.T) {
	for _, tool := range []string{"docker", "kind", "kubectl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	name := "kmctl-businit-test"
	env := append(os.Environ(), "KUBECONFIG="+kubeconfig)
	run := func(stdin string, args ...string) string {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	run("", "kind", "create", "cluster", "--name", name, "--wait", "180s")
	t.Cleanup(func() { _ = exec.Command("kind", "delete", "cluster", "--name", name).Run() })
	run("", "kubectl", "create", "namespace", operatorNS)
	run("", "kubectl", "create", "secret", "generic", "kubemoot-nats-trust", "-n", operatorNS, "--from-literal=operator.nk=x", "--from-literal=system.nk=y")
	for _, existing := range []bool{false, true} {
		overrides, err := busInitOverrides("busybox:1.37", "bus-init-test", existing, false)
		if err != nil {
			t.Fatal(err)
		}
		// busybox has no bus-init: make its entrypoint echo, so the args are what the container prints
		overrides = strings.Replace(overrides, `"args":`, `"command":["echo"],"args":`, 1)
		out := run("", "kubectl", "run", "bus-init-test", "-n", operatorNS, "--rm", "-i", "--quiet", "--restart=Never",
			"--image=busybox:1.37", "--image-pull-policy=IfNotPresent", "--overrides="+overrides)
		want := strings.Join(busInitArgs(existing), " ")
		if !strings.Contains(out, want) {
			t.Errorf("existing=%v: the container printed %q, want %q", existing, out, want)
		}
	}
}
