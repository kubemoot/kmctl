package install

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"
)

// Phases of the bus-init pod that end the wait.
const (
	podSucceeded = "Succeeded"
	podFailed    = "Failed"
)

// busInit runs the operator's bus-init in the cluster and returns its output: a Secret manifest, then
// the marker line, then the NATS chart values. With existing, the seeds of the Secret already there are
// mounted into the pod, so the values printed match the trust the operator holds.
//
// It is a pod made with apply, waited on by its phase, read with logs and deleted after: bus-init ends in
// milliseconds, and an attached `kubectl run -i` can lose the output of a container that exits before it
// attaches.
func (r *run) busInit(ctx context.Context, existing bool) (string, error) {
	image, err := r.operatorImage(ctx)
	if err != nil {
		return "", err
	}
	pod := fmt.Sprintf("bus-init-%d", r.in.D.Now().Unix())
	manifest, err := busInitPod(image, pod, existing, r.in.O.RegistryAuth != "")
	if err != nil {
		return "", err
	}
	return r.runBusInitPod(ctx, pod, manifest)
}

// runBusInitPod applies the pod, waits for its phase, reads its logs and deletes it.
func (r *run) runBusInitPod(ctx context.Context, pod, manifest string) (string, error) {
	// the pod goes on every path, even when the install is interrupted
	defer func() {
		_, _ = r.kubectl.Run(context.WithoutCancel(ctx), "", toolKubectl, "delete", "pod", pod, "-n", operatorNS, "--ignore-not-found", "--wait=false")
	}()
	if err := r.apply(ctx, manifest); err != nil {
		return "", err
	}
	phase, err := r.waitBusInit(ctx, pod)
	if err != nil {
		return "", err
	}
	logs, logErr := r.kubectl.Run(ctx, "", toolKubectl, "logs", pod, "-n", operatorNS)
	if phase == podFailed {
		return "", fmt.Errorf("the bus-init pod %s failed: %s", pod, tail(logs, 600))
	}
	return logs, logErr
}

// operatorImage is the operator image the chart renders.
func (r *run) operatorImage(ctx context.Context) (string, error) {
	values, err := r.operatorValues()
	if err != nil {
		return "", err
	}
	render := append([]string{"template", operatorRelease, r.chart, flagNamespace, operatorNS, flagValues, values,
		"--show-only", "templates/deployment.yaml"}, append(r.operatorArgs(), r.chartArgs()...)...)
	out, err := r.kubectl.Run(ctx, "", toolHelm, render...)
	if err != nil {
		return "", err
	}
	image := firstImage(out)
	if image == "" {
		return "", fmt.Errorf("could not find the operator image in the chart")
	}
	return image, nil
}

// waitBusInit waits for the pod to reach Succeeded or Failed, the states it ends in; --readiness-timeout is
// only the safety net. A timeout while the pod pulls its image names the pod and the image.
func (r *run) waitBusInit(ctx context.Context, pod string) (string, error) {
	phase := ""
	err := r.waitFor(ctx, wait{
		what: "The NATS trust pod " + pod, look: "kubectl describe pod " + pod + " -n " + operatorNS,
		pods: []string{operatorNS}, pullFast: true,
		ready: func(ctx context.Context) (bool, error) {
			out, err := r.kubectl.Run(ctx, "", toolKubectl, "get", "pod", pod, "-n", operatorNS, "-o", "jsonpath={.status.phase}")
			phase = strings.TrimSpace(out)
			return phase == podSucceeded || phase == podFailed, err
		},
	})
	return phase, err
}

// busInitArgs are the arguments of the operator image's bus-init command. With existing, the seeds of the
// Secret already there are read from the mounted trust.
func busInitArgs(existing bool) []string {
	args := []string{"bus-init", flagNamespace, operatorNS}
	if existing {
		args = append(args, "--operator-seed-file", "/trust/operator.nk", "--system-seed-file", "/trust/system.nk")
	}
	return args
}

// busInitPod is the manifest of the bus-init pod: it runs once (restartPolicy Never), with the pull secret
// when the install has one and, in the existing case, the trust Secret mounted.
func busInitPod(image, pod string, existing, pullSecret bool) (string, error) {
	container := map[string]any{fieldName: "bus-init", "image": image, "imagePullPolicy": "IfNotPresent", "args": toAny(busInitArgs(existing))}
	spec := map[string]any{"restartPolicy": "Never", "containers": []any{container}}
	if pullSecret {
		spec["imagePullSecrets"] = []any{map[string]any{fieldName: registrySecretName}}
	}
	if existing {
		spec["volumes"] = []any{map[string]any{fieldName: "trust", "secret": map[string]any{"secretName": "kubemoot-nats-trust"}}}
		container["volumeMounts"] = []any{map[string]any{fieldName: "trust", "mountPath": "/trust"}}
	}
	data, err := json.Marshal(map[string]any{fieldAPIVersion: "v1", "kind": "Pod",
		fieldMetadata: map[string]any{fieldName: pod, fieldNamespace: operatorNS}, "spec": spec})
	return string(data), err
}

// checkBusInitOutput refuses output that cannot be applied: the marker must be there, and, when the Secret is
// to be made, the part before it must hold one. The output holds seeds, so the error gives only its size and
// whether the marker was found.
func checkBusInitOutput(out string, existing bool) error {
	secret, _, found := strings.Cut(out, natsValuesMarker)
	if found && (existing || strings.Contains(secret, "kind: Secret")) {
		return nil
	}
	return clierr.New(fmt.Sprintf("bus-init printed no Secret (%d bytes of output, marker found: %t)", len(out), found),
		"The operator image did not print what kmctl install needs; try --version with a newer release, or run again.", nil)
}
