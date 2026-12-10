package install

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kubemoot/kmctl/internal/clierr"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

var (
	gvrCNPGCluster = schema.GroupVersionResource{Group: "postgresql.cnpg.io", Version: "v1", Resource: "clusters"}
	gvrPod         = schema.GroupVersionResource{Version: "v1", Resource: "pods"}
	gvrModelServer = schema.GroupVersionResource{Group: crdGroup, Version: crdVersion, Resource: "modelservers"}
	gvrModel       = schema.GroupVersionResource{Group: crdGroup, Version: crdVersion, Resource: "models"}
	gvrMoot        = schema.GroupVersionResource{Group: crdGroup, Version: crdVersion, Resource: "moots"}
	gvrCrew        = schema.GroupVersionResource{Group: crdGroup, Version: crdVersion, Resource: "crews"}
)

// nats installs NATS JetStream. The operator signs one NATS account per namespace, and the server must
// trust the operator before it starts, so "bus-init" (run from the operator's own image) makes the
// trust first: the seeds go into a Secret for the operator, the public half into the NATS chart's values.
func (r *run) nats(ctx context.Context) error {
	values, err := r.natsTrust(ctx)
	if err != nil {
		return err
	}
	trust, err := r.writeTmp("trust-values.yaml", values)
	if err != nil {
		return err
	}
	base, err := r.writeTmp("nats-values.yaml", r.manifest("nats-values.yaml"))
	if err != nil {
		return err
	}
	err = r.retry(func() error {
		return r.helm(ctx, "upgrade", "--install", "nats", "nats", "--repo", natsRepo, flagNamespace, natsNS, "--create-namespace",
			flagValues, base, flagValues, trust, "--wait", "--timeout", r.timeoutSeconds())
	})
	if err != nil {
		return err
	}
	if err := r.markNamespaces(ctx); err != nil {
		return err
	}
	return r.markRelease(ctx, "nats", natsNS)
}

// natsTrust makes the operator's trust (the Secret, unless one is there) and returns the NATS chart values
// that carry its public half.
func (r *run) natsTrust(ctx context.Context) (string, error) {
	ns, err := r.kubectl.Run(ctx, "", toolKubectl, "create", "namespace", operatorNS, "--dry-run=client", "-o", "yaml")
	if err != nil {
		return "", err
	}
	if err := r.apply(ctx, ns); err != nil {
		return "", err
	}
	if err := r.pullSecret(ctx); err != nil {
		return "", err
	}
	existing := secretExists(ctx, r.kubectl, operatorNS, "kubemoot-nats-trust")
	out, err := r.busInit(ctx, existing)
	if err != nil {
		return "", r.busInitError(ctx, err)
	}
	secret, values, _ := strings.Cut(out, natsValuesMarker)
	if existing {
		return values, nil
	}
	if err := r.apply(ctx, secret); err != nil {
		return "", err
	}
	return values, r.mark(ctx, "secret", "kubemoot-nats-trust", "-n", operatorNS)
}

// operatorValues is the values file the install gives the operator chart, and where it is.
func (r *run) operatorValues() (string, error) {
	return r.writeTmp("operator-values.yaml", r.manifest("operator-values.yaml"))
}

// chartArgs are the version arguments every command on the chart takes.
func (r *run) chartArgs() []string {
	var args []string
	if r.version != "" {
		args = append(args, "--version", r.version)
	}
	if r.in.O.InsecureRegistry {
		args = append(args, "--plain-http", "--insecure-skip-tls-verify")
	}
	if r.in.O.RegistryAuth != "" {
		args = append(args, "--registry-config", r.in.O.RegistryAuth)
	}
	return args
}

// operatorArgs are the values the Kubemoot operator chart gets after the install's own: the registry of
// --source, then the user's -f files and --set pairs, overlaid left to right.
func (r *run) operatorArgs() []string {
	var args []string
	if src := r.in.O.Source; src != "" {
		args = append(args, "--set", "global.imageRegistry="+strings.TrimPrefix(strings.TrimPrefix(src, "oci+http://"), "oci://"))
	}
	args = append(args, r.in.O.pullSecretArgs()...)
	for _, f := range r.in.O.ValuesFiles {
		args = append(args, flagValues, f)
	}
	for _, kv := range r.in.O.Sets {
		args = append(args, "--set", kv)
	}
	return args
}

// busInit runs the operator's bus-init in the cluster and returns its output: a Secret manifest, then
// the marker line, then the NATS chart values. With existing, the seeds of the Secret already there are
// mounted into the pod, so the values printed match the trust the operator holds.
func (r *run) busInit(ctx context.Context, existing bool) (string, error) {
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
	pod := fmt.Sprintf("bus-init-%d", r.in.D.Now().Unix())
	overrides, err := busInitOverrides(image, pod, existing, r.in.O.RegistryAuth != "")
	if err != nil {
		return "", err
	}
	run := []string{"run", pod, "-n", operatorNS, "--rm", "-i", "--quiet", "--restart=Never", "--image=" + image,
		"--image-pull-policy=IfNotPresent", "--pod-running-timeout=" + r.timeoutSeconds(), "--overrides=" + overrides}
	return r.kubectl.Run(ctx, "", toolKubectl, run...)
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

// busInitOverrides is the --overrides JSON of the bus-init pod. kubectl run merges it into the pod it
// generates as a JSON merge patch, which replaces a list whole: the container here replaces the generated
// one, so its args must carry the whole command, and nothing after "--" is given to kubectl run.
func busInitOverrides(image, pod string, existing, pullSecret bool) (string, error) {
	container := map[string]any{fieldName: pod, "image": image, "imagePullPolicy": "IfNotPresent", "args": toAny(busInitArgs(existing))}
	spec := map[string]any{"containers": []any{container}}
	if pullSecret {
		spec["imagePullSecrets"] = []any{map[string]any{fieldName: registrySecretName}}
	}
	if existing {
		spec["volumes"] = []any{map[string]any{fieldName: "trust", "secret": map[string]any{"secretName": "kubemoot-nats-trust"}}}
		container["volumeMounts"] = []any{map[string]any{fieldName: "trust", "mountPath": "/trust"}}
	}
	data, err := json.Marshal(map[string]any{"spec": spec})
	return string(data), err
}

// toAny is a string list as the []any a JSON object holds.
func toAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// firstImage is the first "image:" line of rendered manifests.
func firstImage(rendered string) string {
	for _, line := range strings.Split(rendered, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "image:"); ok {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// addons installs the CPU Ollama (when the CPU model is the choice) and CloudNativePG, which runs the
// vector store; its pgvector image is mounted as an image volume, which needs Kubernetes 1.35.
func (r *run) addons(ctx context.Context) error {
	cpu := r.model.Host == nil
	if cpu {
		if err := r.apply(ctx, r.manifest("ollama.yaml")); err != nil {
			return err
		}
	}
	if err := r.helm(ctx, "upgrade", "--install", "cnpg", "cloudnative-pg", "--repo", cnpgRepo, "--version", CNPGChartVersion,
		flagNamespace, cnpgNS, "--create-namespace", "--wait", "--timeout", r.timeoutSeconds()); err != nil {
		return err
	}
	if cpu {
		if _, err := r.kubectl.Run(ctx, "", toolKubectl, "rollout", "status", "deployment/ollama", "-n", ollamaNS, "--timeout="+r.timeoutSeconds()); err != nil {
			return err
		}
	}
	if err := r.markNamespaces(ctx); err != nil {
		return err
	}
	return r.markRelease(ctx, "cnpg", cnpgNS)
}

// timeoutSeconds is the readiness timeout in the form kubectl and helm take.
func (r *run) timeoutSeconds() string { return fmt.Sprintf("%ds", int(r.in.O.readiness().Seconds())) }

// noChartModelServers keeps the chart from registering a model server of its own (the release's values
// name one, for the shell quickstart): the install registers the one chosen, from the model file.
const noChartModelServers = "modelServers: []\n"

// operator applies the chart's CRDs (Helm never upgrades them, so a rerun gets new fields) and installs
// the operator chart. The model server and model come after, from the model file.
func (r *run) operator(ctx context.Context) error {
	values, err := r.operatorValues()
	if err != nil {
		return err
	}
	servers, err := r.writeTmp("model-servers-values.yaml", noChartModelServers)
	if err != nil {
		return err
	}
	crds, err := r.kubectl.Run(ctx, "", toolHelm, append([]string{"show", "crds", r.chart}, r.chartArgs()...)...)
	if err != nil {
		return err
	}
	if err := r.apply(ctx, crds, "--server-side", "--force-conflicts"); err != nil {
		return err
	}
	install := append([]string{"upgrade", "--install", operatorRelease, r.chart, flagNamespace, operatorNS, "--create-namespace",
		flagValues, values, flagValues, servers, "--wait", "--timeout", r.timeoutSeconds()}, append(r.operatorArgs(), r.chartArgs()...)...)
	if err := r.helm(ctx, install...); err != nil {
		return err
	}
	if err := r.markRelease(ctx, operatorRelease, operatorNS); err != nil {
		return err
	}
	return r.registerModel(ctx)
}

// waitOperator waits for the document store, the model server and the first model.
func (r *run) waitOperator(ctx context.Context) error {
	pods := func(ctx context.Context) (Measure, bool) { return r.podsReady(ctx, operatorNS) }
	if err := r.waitFor(ctx, wait{
		what: "The document store", look: "kubectl describe cluster.postgresql.cnpg.io kubemoot-vectors -n " + operatorNS,
		ready: func(ctx context.Context) (bool, error) {
			return r.conditionTrue(ctx, gvrCNPGCluster, operatorNS, "kubemoot-vectors")
		},
		measure: pods,
	}); err != nil {
		return err
	}
	look := "kubectl describe modelserver " + r.msName + " -n " + operatorNS
	if r.model.Host != nil {
		look += ". " + hostReachHint(r.hostURL, r.in.D.GOOS)
	}
	if err := r.waitFor(ctx, wait{
		what: "The model server", look: look, measure: pods,
		ready: func(ctx context.Context) (bool, error) {
			return r.statusReady(ctx, gvrModelServer, operatorNS, r.msName)
		},
	}); err != nil {
		return err
	}
	return r.waitFor(ctx, wait{
		what: "The model download", look: "kubectl get models -n " + operatorNS,
		timeout: r.in.O.download(), flag: "--download-timeout",
		ready: r.anyModelReady, measure: r.modelPull,
	})
}

func (r *run) conditionTrue(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (bool, error) {
	obj, err := r.cluster.Get(ctx, gvr, ns, name)
	if err != nil {
		return false, err
	}
	conds, _, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Ready" {
			return m["status"] == "True", nil
		}
	}
	return false, nil
}

func (r *run) statusReady(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (bool, error) {
	obj, err := r.cluster.Get(ctx, gvr, ns, name)
	if err != nil {
		return false, err
	}
	ready, _, _ := unstructured.NestedBool(obj.Object, "status", "ready")
	return ready, nil
}

// anyModelReady is true once the operator has put one of the server's models on it.
func (r *run) anyModelReady(ctx context.Context) (bool, error) {
	models, err := r.cluster.List(ctx, gvrModel, operatorNS)
	if err != nil {
		return false, err
	}
	for i := range models {
		server, _, _ := unstructured.NestedString(models[i].Object, "spec", "serverRef")
		ready, _, _ := unstructured.NestedBool(models[i].Object, "status", "ready")
		if server == r.msName && ready {
			return true, nil
		}
	}
	return false, nil
}

// crew makes the hello Moot (cluster scoped; it makes and owns its namespace) and the crew in it.
func (r *run) crew(ctx context.Context) error {
	if err := r.apply(ctx, r.manifest("crew/moot.yaml")); err != nil {
		return err
	}
	if err := r.markOurMoot(ctx, "moot", crewName); err != nil {
		return err
	}
	err := r.waitFor(ctx, wait{what: "The crew's workspace", look: "kubectl describe moot " + crewName, ready: func(ctx context.Context) (bool, error) {
		obj, err := r.cluster.Get(ctx, gvrMoot, "", crewName)
		if err != nil {
			return false, err
		}
		ns, _, _ := unstructured.NestedString(obj.Object, "status", "namespace")
		return ns == crewNamespace, nil
	}})
	if err != nil {
		return err
	}
	if err := r.markNamespaces(ctx); err != nil {
		return err
	}
	var docs []string
	for _, f := range []string{"promptmodules.yaml", "agents.yaml", "crew.yaml"} {
		docs = append(docs, r.manifest(filepath.ToSlash(filepath.Join("crew", f))))
	}
	if err := r.apply(ctx, strings.Join(docs, "\n---\n"), "-n", crewNamespace); err != nil {
		return err
	}
	if err := r.markOurMoot(ctx, "crew", crewName, "-n", crewNamespace); err != nil {
		return err
	}
	err = r.waitFor(ctx, wait{what: "The crew", look: "kubectl describe crew " + crewName + " -n " + crewNamespace,
		measure: func(ctx context.Context) (Measure, bool) { return r.podsReady(ctx, crewNamespace) },
		ready:   func(ctx context.Context) (bool, error) { return r.statusReady(ctx, gvrCrew, crewNamespace, crewName) }})
	if err != nil {
		return err
	}
	_, err = r.kubectl.Run(ctx, "", toolKubectl, "rollout", "status", "deployment", "-n", crewNamespace, "-l", "kubemoot.ai/crew="+crewName, "--timeout="+r.timeoutSeconds())
	return err
}

// markOurMoot labels the Moot or its crew only when the record says this install made the Moot.
func (r *run) markOurMoot(ctx context.Context, args ...string) error {
	if !r.rec.Has(keyMoot, crewName) {
		return nil
	}
	return r.mark(ctx, args...)
}

// summary is the box at the end: what was made, and what to do next.
func (r *run) summary() {
	model := "a CPU model (small, so answers will be slow)"
	if h := r.model.Host; h != nil {
		model = fmt.Sprintf("%s on this machine (%d model(s))", h.Name(), len(h.Models))
	}
	if r.answer != "" {
		r.in.UI.Box("The crew answered", firstQuestion, "", r.answer)
	}
	ctxName := r.target.Context
	lines := []string{
		"kubectl context: " + ctxName + " (your current context is unchanged; use kmctl --context " + ctxName + " or kubectl --context " + ctxName + ")",
		"Model server: " + model,
		"Model:        " + r.model.Pick.Primary(),
		"Record:       " + r.rec.Path,
		"",
		"Next, ask the crew a question of your own:",
		fmt.Sprintf("  kmctl --context %s conversation ask %s \"What is the capital of France?\" -n %s", ctxName, crewName, crewNamespace),
		"Change the model, or add more model servers (Kubemoot picks one per call): edit " + r.in.D.ModelFilePath() + ", then",
		fmt.Sprintf("  kubectl --context %s apply -f %s", ctxName, r.in.D.ModelFilePath()),
	}
	if h := r.model.Host; h != nil && h.Engine == EngineOllama {
		lines = append(lines, "After the first answer, `ollama ps` shows whether the model runs fully on the GPU (\"100% GPU\") or partly on the CPU (slower).")
	}
	lines = append(lines,
		"Open the dashboard:",
		fmt.Sprintf("  kubectl --context %s port-forward -n kubemoot svc/kubemoot-operator-dashboard 8080:80", ctxName),
		"Remove it again (the model file stays):",
		"  kmctl uninstall --context "+ctxName,
	)
	r.in.UI.Box("Kubemoot is installed", lines...)
}

// busInitError explains a failed bus-init: a pod that was still pulling the operator image or never started
// within the readiness timeout points at the network, anything else at a Kubemoot that predates bus-init.
func (r *run) busInitError(ctx context.Context, err error) error {
	hint := "Kubemoot " + r.version + " may predate bus-init, which kmctl install needs; try --version with a newer release."
	if note := r.pullingNote(ctx); note != "" {
		hint = strings.TrimSpace(note)
	} else if strings.Contains(err.Error(), "timed out") {
		hint = "The pod did not start within " + r.timeoutSeconds() + ", usually because the operator image is still being pulled over a slow network: raise --readiness-timeout."
	}
	return clierr.New("the operator image could not make the NATS trust (bus-init failed)", hint, err)
}
