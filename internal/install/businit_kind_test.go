//go:build kind

package install

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestBusInitOverridesReachTheContainerInKind is the medium tier: the install's own sequence (apply the pod,
// wait for its phase, read its logs, delete it) run by the real kubectl against a throwaway kind cluster with a
// tiny image that prints at once and exits. It proves the args reach the container and that a fast exit loses
// no output.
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
	sh := func(stdin string, args ...string) string {
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	sh("", "kind", "create", "cluster", "--name", name, "--wait", "180s")
	t.Cleanup(func() { _ = exec.Command("kind", "delete", "cluster", "--name", name).Run() })
	sh("", "kubectl", "create", "namespace", operatorNS)
	sh("", "kubectl", "create", "secret", "generic", "kubemoot-nats-trust", "-n", operatorNS, "--from-literal=operator.nk=x", "--from-literal=system.nk=y")
	ex := &ExecRunner{kubeconfig: kubeconfig}
	r := &run{in: &Installer{D: &Deps{Now: time.Now, Sleep: time.Sleep}, UI: &UI{}, O: Options{ReadinessTimeout: 4 * time.Minute}}, kubectl: ex}
	for i, existing := range []bool{false, true} {
		pod := fmt.Sprintf("bus-init-test-%d", i)
		manifest, err := busInitPod("busybox:1.37", pod, existing, false)
		if err != nil {
			t.Fatal(err)
		}
		// busybox has no bus-init: it prints a fake Secret, the marker and the values at once, then exits, the
		// way bus-init does in milliseconds, and echoes the args it was given so they are proved to arrive
		manifest = strings.Replace(manifest, `"args":`, `"command":["sh","-c","echo 'kind: Secret'; echo \"$0 $@\"; echo '`+natsValuesMarker+`'; echo 'config: {}'"],"args":`, 1)
		out, err := r.runBusInitPod(ctx, pod, manifest)
		if err != nil {
			t.Fatalf("existing=%v: %v", existing, err)
		}
		want := strings.Join(busInitArgs(existing), " ")
		if !strings.Contains(out, want) || checkBusInitOutput(out, existing) != nil {
			t.Errorf("existing=%v: the output is %q, want the args %q, a Secret and the marker", existing, out, want)
		}
		if _, err := ex.Run(ctx, "", "kubectl", "get", "pod", pod, "-n", operatorNS); err == nil {
			t.Errorf("existing=%v: the pod %s was not deleted", existing, pod)
		}
	}
}
