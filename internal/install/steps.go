package install

import (
	"context"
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
	// --wait (Helm 4's default "watcher" mode, which waits on every resource of the release by its kstatus) is
	// safe here: the NATS chart holds only workloads and Services, no custom resource whose Ready condition waits
	// on something the install adds later.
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
		return "", r.busInitError(err)
	}
	if err := checkBusInitOutput(out, existing); err != nil {
		return "", err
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
func (r *run) chartArgs() []string { return r.in.O.chartArgsFor(r.version) }

// chartArgsFor are the arguments every helm command on the chart takes: its version, and the registry options.
func (o Options) chartArgsFor(version string) []string {
	var args []string
	if version != "" {
		args = append(args, "--version", version)
	}
	if o.InsecureRegistry {
		args = append(args, "--plain-http", "--insecure-skip-tls-verify")
	}
	if o.RegistryAuth != "" {
		args = append(args, "--registry-config", o.RegistryAuth)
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
	// --wait is safe here too: the CloudNativePG chart holds the operator Deployment and its CRDs, and no custom
	// resource with a condition of its own.
	if err := r.helm(ctx, "upgrade", "--install", "cnpg", "cloudnative-pg", "--repo", cnpgRepo, "--version", CNPGChartVersion,
		flagNamespace, cnpgNS, "--create-namespace", "--wait", "--timeout", r.timeoutSeconds()); err != nil {
		return err
	}
	if cpu {
		if _, err := r.kubectl.Run(ctx, "", toolKubectl, "rollout", "status", "deployment/ollama", "-n", ollamaNS, "--timeout="+r.timeoutSeconds()); err != nil {
			return err
		}
		if err := r.pullEmbeddingInCluster(ctx); err != nil {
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
	crds, err := r.kubectl.Run(ctx, "", toolHelm, append([]string{verbHelmShow, "crds", r.chart}, r.chartArgs()...)...)
	if err != nil {
		return err
	}
	if err := r.apply(ctx, crds, "--server-side", "--force-conflicts"); err != nil {
		return err
	}
	install := append([]string{"upgrade", "--install", operatorRelease, r.chart, flagNamespace, operatorNS, "--create-namespace",
		flagValues, values, flagValues, servers, "--timeout", r.timeoutSeconds()}, append(r.operatorArgs(), r.chartArgs()...)...)
	// No --wait: Helm 4's watcher waits on every resource of the release, and the chart's EmbeddingModel is Ready
	// only once a ModelServer lists its model, which the install adds after the release. Waiting on it here would
	// never end. The state the install needs is that the release's workloads roll out; that is waited on below.
	if err := r.helm(ctx, install...); err != nil {
		return err
	}
	if err := r.rolloutRelease(ctx); err != nil {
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
		measure: pods, pods: []string{operatorNS},
	}); err != nil {
		return err
	}
	look := "kubectl describe modelserver " + r.msName + " -n " + operatorNS
	if r.model.Host != nil {
		look += ". " + hostReachHint(r.hostURL, r.in.D.GOOS)
	}
	if err := r.waitFor(ctx, wait{
		what: "The model server", look: look, measure: pods, pods: []string{operatorNS},
		ready: func(ctx context.Context) (bool, error) {
			return r.statusReady(ctx, gvrModelServer, operatorNS, r.msName)
		},
	}); err != nil {
		return err
	}
	if err := r.waitFor(ctx, wait{
		what: "The embedding model", look: "kubectl get embeddingmodels -n " + operatorNS,
		ready: r.embeddingsReady, pods: []string{operatorNS},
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
		if m, ok := c.(map[string]any); ok && m["type"] == condReady {
			return m["status"] == condTrue, nil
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
		measure: func(ctx context.Context) (Measure, bool) { return r.podsReady(ctx, crewNamespace) }, pods: []string{crewNamespace},
		ready: func(ctx context.Context) (bool, error) { return r.statusReady(ctx, gvrCrew, crewNamespace, crewName) }})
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

// summary is the end of the install: the command to try first, a box with what was made, and the other
// commands. Commands are printed outside the box, on lines that never wrap, so they can be copied.
func (r *run) summary(ctx context.Context) {
	model := "a CPU model (small, so answers will be slow)"
	if h := r.model.Host; h != nil {
		model = h.Name() + " on this machine"
	}
	if r.answer != "" {
		r.in.UI.Box("The crew answered", r.in.O.Ask, "", r.answer)
	}
	ctxName, self := r.target.Context, r.in.D.Self()
	u := r.in.UI
	u.Printf("\nNext, ask the crew a question of your own:\n")
	questions := r.exampleQuestions(ctx)
	first, questions := shownQuestions(questions, r.in.D.perm())
	u.PrintCommand(r.askCommand(first))
	u.Printf("The first answer loads the model and can take a minute or two; later answers are faster.\n")
	if len(questions) > 0 {
		u.Printf("Other questions to try:\n")
		for _, q := range questions {
			u.Printf("  %s\n", q)
		}
	}
	u.Printf("\n")
	lines := []string{
		"kubectl context: " + ctxName + " (your current context is unchanged; pass --context " + ctxName + " to kmctl and kubectl)",
		"Model server: " + model,
		"Models:       " + r.modelsText(),
		"Record:       " + r.rec.Path,
	}
	if h := r.model.Host; h != nil && h.Engine == EngineOllama {
		lines = append(lines, "After the first answer, `ollama ps` shows whether the model runs fully on the GPU (\"100% GPU\") or partly on the CPU (slower).")
	}
	u.Box("Kubemoot is installed", lines...)
	u.Printf("\nChange the model, or add more model servers (Kubemoot picks one per call): edit %s, then\n", r.in.D.ModelFilePath())
	u.PrintCommand(fmt.Sprintf("kubectl --context %s apply -f %s", ctxName, r.in.D.ModelFilePath()))
	u.Printf("Open the dashboard:\n")
	u.PrintCommand(fmt.Sprintf("kubectl --context %s port-forward -n kubemoot svc/kubemoot-operator-dashboard 8080:80", ctxName))
	u.Printf("Remove it again (the model file stays):\n")
	u.PrintCommand(fmt.Sprintf("%s uninstall --context %s", self, ctxName))
	u.Printf("\nWhat to do next: %s\n", NextStepsDocs)
}

// busInitError explains a failed bus-init: a pod that did not finish within the readiness timeout points at the
// network (the error already names the image when it is still being pulled), anything else at a Kubemoot that
// predates bus-init.
func (r *run) busInitError(err error) error {
	hint := "Kubemoot " + r.version + " may predate bus-init, which kmctl install needs; try --version with a newer release."
	if msg := err.Error(); strings.Contains(msg, "did not become ready") || strings.Contains(msg, "did not appear") {
		hint = "The pod did not finish within the readiness timeout, usually because the operator image is pulled over a slow network: raise --readiness-timeout."
	}
	return clierr.New("the operator image could not make the NATS trust (bus-init failed): "+tail(err.Error(), 600), hint, err)
}

// rolloutRelease waits until every Deployment and StatefulSet of the operator release has rolled out, bounded by
// --readiness-timeout, with the live detail of what is not ready.
func (r *run) rolloutRelease(ctx context.Context) error {
	selector := "app.kubernetes.io/instance=" + operatorRelease
	out, err := r.kubectl.Run(ctx, "", toolKubectl, "get", "deployments,statefulsets", "-n", operatorNS, "-l", selector, "-o", outputName)
	if err != nil {
		return err
	}
	return r.withDetail(ctx, []string{operatorNS}, func() error {
		for _, workload := range strings.Fields(out) {
			if _, err := r.kubectl.Run(ctx, "", toolKubectl, "rollout", "status", workload, "-n", operatorNS, "--timeout="+r.timeoutSeconds()); err != nil {
				return fmt.Errorf("%s did not roll out: %w%s", workload, err, r.notReadyNote(ctx))
			}
		}
		return nil
	})
}
