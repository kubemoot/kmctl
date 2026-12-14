package install

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	authv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apiextv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apiextfake "k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset/fake"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// call is one command the install ran.
type call struct {
	Stdin      string
	Name       string
	Args       []string
	Kubeconfig string
}

func (c call) String() string { return c.Name + " " + strings.Join(c.Args, " ") }

// fakeRunner records every command and answers from a table of canned results.
type fakeRunner struct {
	mu         *sync.Mutex
	calls      *[]call
	respond    func(c call) (string, error)
	kubeconfig string
}

func newFakeRunner(respond func(c call) (string, error)) *fakeRunner {
	return &fakeRunner{mu: &sync.Mutex{}, calls: &[]call{}, respond: respond}
}

func (f *fakeRunner) Run(_ context.Context, stdin, name string, args ...string) (string, error) {
	c := call{Stdin: stdin, Name: name, Args: args, Kubeconfig: f.kubeconfig}
	f.mu.Lock()
	*f.calls = append(*f.calls, c)
	f.mu.Unlock()
	if f.respond == nil {
		return "", nil
	}
	return f.respond(c)
}

func (f *fakeRunner) WithKubeconfig(path string) Runner {
	cp := *f
	cp.kubeconfig = path
	return &cp
}

func (f *fakeRunner) ran() []string {
	var out []string
	for _, c := range *f.calls {
		out = append(out, c.String())
	}
	return out
}

// has reports whether any command line contains all the parts.
func (f *fakeRunner) has(parts ...string) bool {
	for _, line := range f.ran() {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(line, p)
		}
		if ok {
			return true
		}
	}
	return false
}

// firstIndex is the position of the first command containing all the parts, or -1.
func (f *fakeRunner) firstIndex(parts ...string) int {
	for i, line := range f.ran() {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(line, p)
		}
		if ok {
			return i
		}
	}
	return -1
}

// fakeKube serves contexts and clusters from memory.
type fakeKube struct {
	names    []string
	current  string
	clusters map[string]Cluster
	pinned   Cluster
	pins     []string
}

func (k *fakeKube) Contexts() ([]string, string, error) { return k.names, k.current, nil }

func (k *fakeKube) Pin(name, dir string) (string, error) {
	if !hasContext(k.names, name) && !strings.HasPrefix(name, "kind-") {
		return "", fmt.Errorf("no context %s", name)
	}
	k.pins = append(k.pins, name)
	path := filepath.Join(dir, "kubeconfig")
	return path, os.WriteFile(path, []byte("pinned: "+name), 0o600)
}

func (k *fakeKube) Cluster(name, kubeconfig string) (Cluster, error) {
	if kubeconfig != "" {
		if k.pinned == nil {
			return nil, errors.New("no cluster")
		}
		return k.pinned, nil
	}
	c, ok := k.clusters[name]
	if !ok {
		return nil, errors.New("connection refused")
	}
	return c, nil
}

const (
	testUID    = "uid-1234"
	testServer = "https://127.0.0.1:6443"
)

// clusterOpts shapes a fake cluster.
type clusterOpts struct {
	major, minor       string
	memGiB             int64
	noStorage          bool
	deny               string // a resource the caller may not create
	crds               []string
	objects            []runtime.Object
	cnpgNotEstablished bool     // the CloudNativePG Cluster definition exists but is not Established yet
	nodePrefix         string   // the node names start with this ("node" when empty)
	archs              []string // one node each, with this .status.nodeInfo.architecture (one amd64 node when empty)
}

func newTestCluster(t *testing.T, o clusterOpts) *KubeCluster {
	t.Helper()
	if o.major == "" {
		o.major = "1"
	}
	if o.minor == "" {
		o.minor = "35"
	}
	if o.memGiB == 0 {
		o.memGiB = 16
	}
	if len(o.archs) == 0 {
		o.archs = []string{"amd64"}
	}
	objs := []runtime.Object{&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kube-system", UID: testUID}}}
	for i, arch := range o.archs {
		objs = append(objs, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("%s%d", cmp.Or(o.nodePrefix, "node"), i+1), Labels: map[string]string{minikubeLabel: "test"}}, Status: corev1.NodeStatus{
			NodeInfo:    corev1.NodeSystemInfo{Architecture: arch},
			Allocatable: corev1.ResourceList{corev1.ResourceMemory: *resource.NewQuantity(o.memGiB<<30/int64(len(o.archs)), resource.BinarySI)}}})
	}
	if !o.noStorage {
		objs = append(objs, &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "std",
			Annotations: map[string]string{"storageclass.kubernetes.io/is-default-class": "true"}}})
	}
	core := kubefake.NewClientset(objs...)
	core.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{Major: o.major, Minor: o.minor, GitVersion: "v" + o.major + "." + o.minor + ".0"}
	core.PrependReactor("create", "selfsubjectaccessreviews", func(a clienttesting.Action) (bool, runtime.Object, error) {
		review := a.(clienttesting.CreateAction).GetObject().(*authv1.SelfSubjectAccessReview)
		allowed := review.Spec.ResourceAttributes.Resource != o.deny
		return true, &authv1.SelfSubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{Allowed: allowed}}, nil
	})
	var crdObjs []runtime.Object
	for _, name := range o.crds {
		crdObjs = append(crdObjs, &apiextv1.CustomResourceDefinition{ObjectMeta: metav1.ObjectMeta{Name: name}})
	}
	kinds := map[schema.GroupVersionResource]string{
		gvrCNPGCluster: "ClusterList", gvrModelServer: "ModelServerList", gvrModel: "ModelList", gvrMoot: "MootList", gvrCrew: "CrewList", gvrPod: "PodList", gvrPVC: "PersistentVolumeClaimList", gvrEvent: "EventList", gvrEmbeddingModel: "EmbeddingModelList", gvrAgent: "AgentList",
	}
	o.objects = append(o.objects, cnpgClusterCRDObject(!o.cnpgNotEstablished))
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), kinds, o.objects...)
	return &KubeCluster{Core: core, Ext: apiextfake.NewClientset(crdObjs...), Dyn: dyn, Server: testServer}
}

// cnpgClusterCRDObject is the CloudNativePG Cluster definition, Established or not yet.
func cnpgClusterCRDObject(established bool) *unstructured.Unstructured {
	status := map[string]any{}
	if established {
		status["conditions"] = []any{map[string]any{"type": "Established", "status": "True"}}
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "apiextensions.k8s.io/v1", "kind": "CustomResourceDefinition",
		"metadata": map[string]any{"name": cnpgClusterCRD}, "status": status}}
}

// readyObjects is what a healthy install ends up with, so the waits finish at once.
func readyObjects(server string) []runtime.Object {
	obj := func(gv, kind, ns, name string, status map[string]any, spec map[string]any) *unstructured.Unstructured {
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": gv, "kind": kind,
			"metadata": map[string]any{"name": name}, "status": status}}
		if ns != "" {
			u.SetNamespace(ns)
		}
		if spec != nil {
			u.Object["spec"] = spec
		}
		return u
	}
	return []runtime.Object{
		obj("postgresql.cnpg.io/v1", "Cluster", "kubemoot", "kubemoot-vectors", map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}, nil),
		obj("kubemoot.ai/v1alpha1", "ModelServer", "kubemoot", server, map[string]any{"ready": true}, nil),
		obj("kubemoot.ai/v1alpha1", "Model", "kubemoot", server+"-m", map[string]any{"ready": true}, map[string]any{"serverRef": server}),
		obj("kubemoot.ai/v1alpha1", "Moot", "", "hello", map[string]any{"namespace": "hello"}, nil),
		obj("kubemoot.ai/v1alpha1", "Crew", "hello", "hello", map[string]any{"ready": true, "agentCount": int64(1)}, nil),
		obj("kubemoot.ai/v1alpha1", "Agent", "hello", "hello-a", map[string]any{"ready": true}, nil),
	}
}

// testDeps is a Deps whose every outside is a fake, and a record of what it was asked.
type testDeps struct {
	*Deps
	runner *fakeRunner
	kube   *fakeKube
	out    *bytes.Buffer
}

type depsOpts struct {
	goos       string
	meminfo    string
	vmstat     string
	dockerArch string // what docker info says the engine runs on
	respond    func(c call) (string, error)
	http       http.RoundTripper
	contexts   []string
	cluster    *KubeCluster
	have       map[string]bool
	github     *fakeGitHub
	// releases are Helm releases that exist before the install.
	releases []string
	verifier Verifier
	// dockerDown makes `docker info` fail: Docker is not running.
	dockerDown bool
	// chartVersion is the chart version `helm status -o json` reports for an installed release ("" reports none).
	chartVersion string
	// secretLookupDown makes the lookup of the Helm release Secret fail: the cluster does not answer kubectl.
	secretLookupDown bool
	// helmInstalled makes `helm status` find a release.
	helmInstalled bool
	// busPhase and busLogs are the phase and logs of the bus-init pod (Succeeded and a Secret when empty).
	busPhase, busLogs string
	// embedModel is the model the default EmbeddingModel of the chart names ("" has the chart name none).
	embedModel string
	// valuesDown makes `helm show values` fail with this message.
	valuesDown string
	busLogsSet bool // busLogs is what the pod printed, even when empty
	// accel maps an nvidia-smi or sysctl command name to what it prints; a name missing from it is not found.
	accel map[string]string
}

// fakeAccel answers the accelerator commands from a table.
type fakeAccel map[string]string

func (f fakeAccel) Run(_ context.Context, name string, args ...string) (string, error) {
	if name == "sysctl" && len(args) > 0 {
		if out, ok := f[args[len(args)-1]]; ok {
			return out, nil
		}
	}
	if out, ok := f[name]; ok {
		return out, nil
	}
	return "", errors.New("not found")
}

const (
	meminfo16G = "MemTotal: 33554432 kB\nMemAvailable: 16777216 kB\n"
	meminfo2G  = "MemTotal: 8388608 kB\nMemAvailable: 2097152 kB\n"
)

func newTestDeps(t *testing.T, o depsOpts) *testDeps {
	t.Helper()
	if o.goos == "" {
		o.goos = "linux"
	}
	if o.meminfo == "" {
		o.meminfo = meminfo16G
	}
	runner := newFakeRunner(o.answer)
	kube := &fakeKube{names: o.contexts, clusters: map[string]Cluster{}, pinned: o.cluster}
	for _, n := range o.contexts {
		if o.cluster != nil {
			kube.clusters[n] = o.cluster
		}
	}
	have := map[string]bool{"kubectl": true, "helm": true, "kind": true, "docker": true}
	for k, v := range o.have {
		have[k] = v
	}
	gh := o.github
	if gh == nil {
		gh = defaultGitHub(t)
	}
	verifier := o.verifier
	if verifier == nil {
		verifier = &fakeVerifier{}
	}
	now := time.Unix(1_800_000_000, 0)
	var nowMu sync.Mutex // the background waits read the clock from their own goroutines
	d := &Deps{
		Run: runner, Kube: kube, GOOS: o.goos, GOARCH: "amd64", ReadFile: o.readFile,
		Have:     func(tool string) bool { return have[tool] },
		HTTP:     o.httpClient(),
		Releases: &Releases{HTTP: gh.client(), AllowHosts: []string{"dl.test"}},
		Verifier: verifier,
		Sleep:    func(time.Duration) {},
		Now: func() time.Time {
			nowMu.Lock()
			defer nowMu.Unlock()
			now = now.Add(time.Second)
			return now
		},
		StateDir: t.TempDir(),
		TempDir:  func() (string, error) { return os.MkdirTemp(t.TempDir(), "tmp") },
		Accel:    fakeAccel(o.accel), ConfigDir: t.TempDir(),
	}
	return &testDeps{Deps: d, runner: runner, kube: kube, out: &bytes.Buffer{}}
}

func (o depsOpts) httpClient() *http.Client {
	if o.http != nil {
		return &http.Client{Transport: o.http}
	}
	return &http.Client{Transport: roundTrip(func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") })}
}

func (o depsOpts) readFile(p string) ([]byte, error) {
	switch p {
	case "/proc/meminfo":
		return []byte(o.meminfo), nil
	case "/proc/sys/kernel/osrelease":
		if o.goos == "linux" && strings.Contains(o.meminfo, "WSL") {
			return []byte("5.15.0-microsoft-standard-WSL2"), nil
		}
		return []byte("6.1.0"), nil
	}
	return os.ReadFile(p)
}

// reply is a canned answer; ok says a rule handled the command.
type reply struct {
	out string
	err error
	ok  bool
}

func say(out string) reply { return reply{out: out, ok: true} }

func fail(msg string) reply { return reply{err: errors.New(msg), ok: true} }

// answer is what the fake commands print: canned answers for the ones every install makes, then the
// test's own respond for the rest.
func (o depsOpts) answer(c call) (string, error) {
	for _, rule := range []func(call) reply{o.vmStat, o.kindRule, o.dockerRule, o.helmRule, o.kubectlRule} {
		if r := rule(c); r.ok {
			return r.out, r.err
		}
	}
	if o.respond != nil {
		return o.respond(c)
	}
	return "", nil
}

func (o depsOpts) delegate(c call) reply {
	if o.respond == nil {
		return reply{}
	}
	out, err := o.respond(c)
	return reply{out: out, err: err, ok: out != "" || err != nil}
}

func (o depsOpts) vmStat(c call) reply {
	if c.Name == "vm_stat" {
		return say(o.vmstat)
	}
	return reply{}
}

func (o depsOpts) kindRule(c call) reply {
	if c.Name != "kind" || len(c.Args) == 0 || c.Args[0] != "get" {
		return reply{}
	}
	if r := o.delegate(c); r.ok {
		return r
	}
	return say("")
}

func (o depsOpts) dockerRule(c call) reply {
	switch {
	case c.Name != "docker":
		return reply{}
	case len(c.Args) > 0 && c.Args[0] == "network":
		return say("172.18.0.1 \n")
	}
	if r := o.delegate(c); r.ok {
		return r
	}
	if o.dockerDown {
		return fail("Cannot connect to the Docker daemon")
	}
	return o.dockerInfo(c)
}

// dockerInfo is what a running Docker answers: its architecture when asked, nothing for the other info queries.
func (o depsOpts) dockerInfo(c call) reply {
	switch {
	case len(c.Args) > 2 && c.Args[0] == "info" && c.Args[2] == "{{.Architecture}}":
		return say(o.dockerArch)
	case len(c.Args) > 0 && c.Args[0] == "ps":
		return say("") // no kind node container unless a test says so
	case len(c.Args) > 0 && (c.Args[0] == "info" || c.Args[0] == "login"):
		return say("") // Docker answers
	}
	return fail("no docker")
}

func (o depsOpts) helmRule(c call) reply {
	switch {
	case c.Name != "helm":
		return reply{}
	case len(c.Args) > 1 && c.Args[0] == "show":
		return o.showReply(c.Args[1])
	case len(c.Args) > 0 && c.Args[0] == "template":
		return say("kind: Deployment\n        image: \"ghcr.io/kubemoot/operator:9.8.7\"\n")
	case slices.Contains(c.Args, "status"):
		return o.helmStatus(c)
	}
	return reply{}
}

// showReply is `helm show chart` and `helm show values`; the chart names an embedding model only when the test says so.
func (o depsOpts) showReply(what string) reply {
	if what == "chart" {
		return say("apiVersion: v2\nname: kubemoot-operator\nversion: 9.8.7\n")
	}
	if what != "values" {
		return reply{}
	}
	if o.valuesDown != "" {
		return fail(o.valuesDown)
	}
	if o.embedModel == "" {
		return say("{}\n")
	}
	return say("kubemootConfig:\n  defaultEmbeddingModel:\n    name: nomic-embed\n    model: " + o.embedModel + "\n")
}

// helmStatus finds the releases that exist before the install (or all of them with helmInstalled).
func (o depsOpts) helmStatus(c call) reply {
	name := ""
	if i := slices.Index(c.Args, "status"); i+1 < len(c.Args) {
		name = c.Args[i+1]
	}
	if o.helmInstalled || slices.Contains(o.releases, name) {
		if o.chartVersion != "" && slices.Contains(c.Args, "json") {
			return say(`{"name":"kubemoot-operator","chart":{"metadata":{"version":"` + o.chartVersion + `"}}}`)
		}
		return say("deployed")
	}
	return fail("release: not found")
}

// isBusCall is a read of the bus-init pod: its logs, or its phase.
func isBusCall(c call) bool {
	return c.Args[0] == "logs" || (c.Args[0] == "get" && len(c.Args) > 1 && slices.Contains([]string{"pod", "deployments,statefulsets"}, c.Args[1]) && slices.Contains(c.Args, "-o"))
}

// busRule answers the bus-init pod: its phase, and what it printed.
func (o depsOpts) busRule(c call) reply {
	switch {
	case c.Args[0] == "get" && c.Args[1] == "deployments,statefulsets":
		return say("deployment.apps/kubemoot-operator\n")
	case c.Args[0] != "logs":
		return say(cmp.Or(o.busPhase, podSucceeded))
	case o.busLogsSet:
		return say(o.busLogs)
	}
	return say("kind: Secret\n" + natsValuesMarker + "\nconfig: {}\n")
}

func (o depsOpts) kubectlRule(c call) reply {
	switch {
	case c.Name != "kubectl" || len(c.Args) == 0:
		return reply{}
	case slices.Contains(c.Args, "--raw"):
		return o.rawRule(c)
	case slices.Contains(c.Args, "owner=helm,name="+operatorRelease):
		return o.releaseSecretRule()
	case isBusCall(c):
		return o.busRule(c)
	case len(c.Args) > 1 && c.Args[0] == "get" && c.Args[1] != "crd":
		if r := o.delegate(c); r.ok {
			return r
		}
		return fail("NotFound")
	}
	return reply{}
}

// releaseSecretRule answers the lookup of the Secret Helm keeps for a release: one when the release exists.
func (o depsOpts) releaseSecretRule() reply {
	switch {
	case o.secretLookupDown:
		return fail("Unable to connect to the server")
	case o.helmInstalled || slices.Contains(o.releases, operatorRelease):
		return say("secret/sh.helm.release.v1." + operatorRelease + ".v1\n")
	}
	return say("")
}

// rawRule answers the crew's door: a conversation id, then a discussion stream that ends in a synthesis.
func (o depsOpts) rawRule(c call) reply {
	if r := o.delegate(c); r.ok {
		return r
	}
	if c.Args[0] == "create" {
		return say(`{"conversationId":"c1"}`)
	}
	return say("data: {\"type\":\"phase\",\"agent\":\"a\"}\n\ndata: {\"type\":\"synthesis\",\"content\":\"Paris.\"}\n")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const (
	ollamaTags = `{"models":[{"name":"qwen2.5:7b"},{"name":"llama3.2:3b"}]}`
	vllmModels = `{"object":"list","data":[{"id":"Qwen/Qwen2.5-7B-Instruct","owned_by":"vllm"}]}`
)

// plainUI is a UI that reads answers from stdin text and writes to the deps' buffer.
func plainUI(d *testDeps, stdin string) *UI {
	return &UI{In: strings.NewReader(stdin), Out: d.out, Plain: true}
}

// serveFunc is an http.RoundTripper that answers by host and path; anything else is a refused connection
// (unknown host) or a 404.
type serveFunc func(host, path string) (string, bool)

func (f serveFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	body, ok := f(r.URL.Host, r.URL.Path)
	if !ok {
		rec.WriteHeader(http.StatusNotFound)
		return rec.Result(), nil
	}
	_, _ = rec.WriteString(body)
	return rec.Result(), nil
}

// mootNamed is a Moot of someone else's.
func mootNamed(name string) runtime.Object {
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "kubemoot.ai/v1alpha1", "kind": "Moot", "metadata": map[string]any{"name": name}}}
}

func bufioReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }

// expect reports a failed condition; the tests use it so each test function stays simple.
func expect(t *testing.T, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

// flatten joins the lines of a wrapped box into one line of single-spaced words, so a sentence that a box
// wrapped can still be found.
func flatten(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("|", " ", "+", " ").Replace(s)), " ")
}

// expectContains fails for each of subs that s lacks, in the text as printed or with its boxes unwrapped.
func expectContains(t *testing.T, s string, subs ...string) {
	t.Helper()
	flat := flatten(s)
	for _, sub := range subs {
		expect(t, strings.Contains(s, sub) || strings.Contains(flat, flatten(sub)), "lacks %q in:\n%s", sub, s)
	}
}

// expectAbsent fails for each of subs that s holds.
func expectAbsent(t *testing.T, s string, subs ...string) {
	t.Helper()
	for _, sub := range subs {
		expect(t, !strings.Contains(s, sub), "holds %q in:\n%s", sub, s)
	}
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// unstructuredPod is a fake object of the dynamic client: a pod or an event as unstructured data.
type unstructuredPod = unstructured.Unstructured

// newPod is a pod with a phase, a Ready condition, one container waiting for waiting (when not empty) and
// an owner: a ReplicaSet named owner when it is not empty.
func newPod(ns, name, phase, ready, waiting, image, owner string) *unstructuredPod {
	status := map[string]any{"phase": phase, "conditions": []any{map[string]any{"type": "Ready", "status": ready}}}
	if waiting != "" {
		status["containerStatuses"] = []any{map[string]any{"name": "c", "image": image, "state": map[string]any{"waiting": map[string]any{"reason": waiting}}}}
	}
	meta := map[string]any{"name": name, "namespace": ns, "creationTimestamp": "2026-12-10T12:00:00Z"}
	if owner != "" {
		meta["ownerReferences"] = []any{map[string]any{"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": owner, "uid": "u"}}
	}
	return &unstructuredPod{Object: map[string]any{"apiVersion": "v1", "kind": "Pod", "metadata": meta, "status": status}}
}

// ownTools names an executable file for helm and kind in KUBEMOOT_HELM and KUBEMOOT_KIND, so a dry run runs the
// rig's fake helm and kind (a dry run never fetches the pinned ones).
func ownTools(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, tool := range []string{toolHelm, toolKind} {
		path := filepath.Join(dir, tool)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("KUBEMOOT_"+strings.ToUpper(tool), path)
	}
}
