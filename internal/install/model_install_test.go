package install

import (
	"cmp"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/accel"
	"github.com/kubemoot/kmctl/internal/clierr"
	"github.com/kubemoot/kmctl/internal/selfcmd"
)

// ollamaFake is an Ollama on localhost:11434: it lists tags and answers a pull with a stream.
type ollamaFake struct {
	tags       []string
	caps       map[string][]string // /api/show capabilities by tag; a tag missing from it is not described
	pullBody   string              // the stream a pull answers with; empty is a full success
	pullCode   int
	pulls      []string          // the bodies of the pulls it saw
	params     map[string]string // /api/show parameters by tag, such as "num_ctx 16384"
	made       []string          // the models a create or pull made, listed by /api/tags from then on
	createCode int               // a status for /api/create; 0 is success
	creates    []string          // the bodies of the creates it saw
	deletes    []string          // the bodies of the deletes it saw
	version    string            // what /api/version answers with; empty is not found
}

const pullOK = `{"status":"pulling manifest"}
{"status":"pulling abc","digest":"abc","total":1000,"completed":400}
{"status":"pulling abc","digest":"abc","total":1000,"completed":1000}
{"status":"success"}
`

// create records a create and answers success, or the status the test set.
// nameIn is the model a create or pull request names.
func nameIn(body []byte) string {
	var req struct{ Model, Name string }
	_ = json.Unmarshal(body, &req)
	return cmp.Or(req.Model, req.Name)
}

func (o *ollamaFake) create(r *http.Request) (int, string) {
	body, _ := io.ReadAll(r.Body)
	o.creates = append(o.creates, string(body))
	if o.createCode != 0 {
		return o.createCode, "create refused"
	}
	o.made = append(o.made, nameIn(body))
	return 200, `{"status":"creating new layer"}` + "\n" + `{"status":"success"}` + "\n"
}

// pull records a pull and answers it with the stream (or the error code) the test set.
func (o *ollamaFake) pull(r *http.Request) (int, string) {
	body, _ := io.ReadAll(r.Body)
	o.pulls = append(o.pulls, string(body))
	switch {
	case o.pullCode != 0:
		return o.pullCode, "pull refused"
	case o.pullBody == "":
		o.made = append(o.made, nameIn(body))
		return 200, pullOK
	}
	o.made = append(o.made, nameIn(body))
	return 200, o.pullBody
}

// show answers /api/show with the capabilities and parameters of the tag asked about; a tag it does not
// describe is not found.
func (o *ollamaFake) show(r *http.Request) (int, string) {
	body, _ := io.ReadAll(r.Body)
	for tag := range o.known() {
		if strings.Contains(string(body), `"`+tag+`"`) {
			caps := o.caps[tag]
			return 200, `{"capabilities":["` + strings.Join(caps, `","`) + `"],"parameters":"` + o.params[tag] + `"}`
		}
	}
	return 404, ""
}

func (o *ollamaFake) known() map[string]bool {
	out := map[string]bool{}
	for t := range o.caps {
		out[t] = true
	}
	for t := range o.params {
		out[t] = true
	}
	return out
}

func (o *ollamaFake) RoundTrip(r *http.Request) (*http.Response, error) {
	code, body := 404, ""
	if r.URL.Host == "localhost:11434" {
		routes := map[string]func(*http.Request) (int, string){
			"GET /api/tags":      o.listTags,
			"GET /api/version":   o.showVersion,
			"POST /api/show":     o.show,
			"POST /api/pull":     o.pull,
			"POST /api/create":   o.create,
			"DELETE /api/delete": o.remove,
		}
		if h, ok := routes[r.Method+" "+r.URL.Path]; ok {
			code, body = h(r)
		}
	}
	return &http.Response{StatusCode: code, Status: http.StatusText(code), Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}

func (o *ollamaFake) showVersion(*http.Request) (int, string) {
	if o.version == "" {
		return 404, ""
	}
	if o.version == "malformed" {
		return 200, "<html>not json"
	}
	return 200, `{"version":"` + o.version + `"}`
}

func (o *ollamaFake) listTags(*http.Request) (int, string) {
	items := make([]string, 0, len(o.tags))
	for _, t := range append(slices.Clone(o.tags), o.made...) {
		items = append(items, `{"name":"`+t+`"}`)
	}
	return 200, `{"models":[` + strings.Join(items, ",") + `]}`
}

func (o *ollamaFake) remove(r *http.Request) (int, string) {
	body, _ := io.ReadAll(r.Body)
	o.deletes = append(o.deletes, string(body))
	return 200, ""
}

const (
	smi5070    = "NVIDIA GeForce RTX 5070 Laptop GPU, 8151\n"
	smiTwoGPUs = "NVIDIA GeForce GTX 1650, 4096\nNVIDIA GeForce RTX 3090, 28672\n"
)

func modelRig(t *testing.T, o *ollamaFake, smi string) *installRig {
	t.Helper()
	d := depsOpts{http: o}
	if smi != "" {
		d.accel = map[string]string{"nvidia-smi": smi}
	}
	return newRig(t, "ollama-host", d)
}

var hostYes = Options{NewKind: true, ModelServer: "host", Yes: true}

func withOpts(o Options, f func(*Options)) Options {
	f(&o)
	return o
}

func TestInstallSuggestsAndPullsTheModelForTheAccelerator(t *testing.T) {
	o := &ollamaFake{}
	rig := modelRig(t, o, smi5070)
	err := rig.install("", hostYes)
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expect(t, len(o.pulls) == 1 && strings.Contains(o.pulls[0], `"qwen3:8b"`) && strings.Contains(o.pulls[0], `"stream":true`), "pulls: %v", o.pulls)
	text := rig.out.String()
	expectContains(t, flatten(text), "Accelerator NVIDIA GeForce RTX 5070 Laptop GPU, 8 GB", "Model qwen3:8b, 16k context, download about 5.2 GB; the crew uses qwen3:8b-kubemoot (suggested; set with --model)",
		"Downloading qwen3:8b (about 5.2 GB)", "What the install will do",
		"Cluster memory needs 3.0 GiB; 16.0 GiB free", "Left out Observability (Grafana, Prometheus, Tempo); see", "https://kubemoot.org/docs/introduction/install-reference/#add-observability",
		"NATS (the message bus)", "with its Moot")
	expectAbsent(t, text, "Which model should the crew use?", "Other: type a model name")
	file := rig.modelFile(t)
	expectContains(t, file, "kubectl --context kind-kubemoot apply -f "+selfcmd.Arg(rig.ModelFilePath(), rig.GOOS), "ollama pull NEW_TAG",
		"kind: ModelServer", "name: ollama-host", "kind: Model\n", "model: qwen3:8b", "serverRef: ollama-host", "contextLength: 16384", "namespace: kubemoot")
	expect(t, rig.runner.has("kubectl", "apply", "-f", rig.ModelFilePath()), "the file was not applied: %v", rig.runner.ran())
	pullAt := strings.Index(text, "Downloading qwen3:8b")
	expect(t, pullAt >= 0 && rig.runner.firstIndex("kind create") >= 0, "the download is the first step:\n%s", text)
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Has(keyModelFile, rig.ModelFilePath()) && rec.Has(keyModelServer, "ollama-host") && rec.Has(keyModel, "ollama-host-qwen3-8b-kubemoot"), "record: %v", rec.lines)
	expectContains(t, flatten(text), "Context kind-kubemoot (your current context is unchanged)", "Next steps", "conversation ask hello", "Change the model or add a model server: edit", "kubectl kmoot uninstall --context kind-kubemoot")
}

func TestInstallTwoGPUsSuggestsForTheLargest(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:32b"}}
	rig := modelRig(t, o, smiTwoGPUs)
	expect(t, rig.install("", hostYes) == nil, "install failed\n%s", rig.out)
	expectContains(t, flatten(rig.out.String()), "RTX 3090", "Model qwen3:32b,", "(suggested; set with --model)")
	expect(t, len(o.pulls) == 0, "the model is on the server: no pull, got %v", o.pulls)
	expect(t, strings.Contains(rig.modelFile(t), "model: qwen3:32b"), "file:\n%s", rig.modelFile(t))
}

func TestInstallTagAlreadyPulledDoesNotPull(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b"}}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", hostYes) == nil, "install failed")
	expect(t, len(o.pulls) == 0, "pulled: %v", o.pulls)
	expectAbsent(t, rig.out.String(), "Downloading the model")
	expectContains(t, rig.out.String(), "Configuring qwen3:8b for Kubemoot (16k context)")
	expectContains(t, flatten(rig.out.String()), "Model qwen3:8b, 16k context, no download")
}

func TestInstallTierBoundaries(t *testing.T) {
	for _, c := range []struct {
		smi, want string
	}{
		{"GPU A, 8192\n", "qwen3:8b"}, {"GPU A, 8170\n", "qwen3:8b"}, {"GPU A, 7000\n", "qwen2.5:1.5b"},
		{"GPU B, 12288\n", "qwen3:14b"}, {"GPU B, 12282\n", "qwen3:14b"}, {"GPU B, 11000\n", "qwen3:8b"},
		{"GPU C, 24576\n", "qwen3:32b"}, {"GPU C, 24564\n", "qwen3:32b"},
	} {
		o := &ollamaFake{}
		rig := modelRig(t, o, c.smi)
		expect(t, rig.install("", hostYes) == nil, "%q: install failed", c.smi)
		expect(t, strings.Contains(rig.modelFile(t), "model: "+c.want+"-kubemoot\n"), "%q: want %s in\n%s", c.smi, c.want, rig.modelFile(t))
	}
}

func TestInstallFourGiBFitsOnlyTheCPUModel(t *testing.T) {
	o := &ollamaFake{}
	rig := modelRig(t, o, "GPU, 4096\n")
	expect(t, rig.install("", hostYes) == nil, "install failed")
	expectContains(t, flatten(rig.out.String()), "Model qwen2.5:1.5b,", "(suggested; set with --model)")
	expect(t, len(o.pulls) == 1 && strings.Contains(o.pulls[0], "qwen2.5:1.5b"), "pulls %v", o.pulls)
}

func TestInstallNoAcceleratorAndFailingToolAreCPUOnly(t *testing.T) {
	o := &ollamaFake{tags: []string{"mine:1b"}}
	for name, smi := range map[string]string{"none": "", "garbage": "Failed to initialize NVML\n"} {
		rig := modelRig(t, o, smi)
		expect(t, rig.install("", hostYes) == nil, "%s: install failed\n%s", name, rig.out)
		expectContains(t, flatten(rig.out.String()), "Accelerator none: models run on the CPU", "Model mine:1b,", "(suggested; set with --model)")
	}
}

func TestInstallAcceleratorMemoryFlagOverridesDetection(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:14b"}}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", withOpts(hostYes, func(o *Options) { o.AcceleratorMemory, o.AcceleratorMemorySet = 15, true })) == nil, "install failed")
	expectContains(t, flatten(rig.out.String()), "Accelerator 15 GB, as --accelerator-memory says", "Model qwen3:14b,", "(suggested")
	expectAbsent(t, rig.out.String(), "RTX 5070")

	cpu := modelRig(t, &ollamaFake{tags: []string{"mine:1b"}}, smi5070)
	expect(t, cpu.install("", withOpts(hostYes, func(o *Options) { o.AcceleratorMemorySet = true })) == nil, "install failed")
	expectContains(t, flatten(cpu.out.String()), "Accelerator none (CPU only, as --accelerator-memory 0 says)", "Model mine:1b,", "(suggested")
}

func TestInstallModelFlag(t *testing.T) {
	t.Run("a known name", func(t *testing.T) {
		o := &ollamaFake{}
		rig := modelRig(t, o, smi5070)
		expect(t, rig.install("", withOpts(hostYes, func(o *Options) { o.Model = "Qwen/Qwen3-14B-AWQ" })) == nil, "install failed")
		expect(t, strings.Contains(rig.modelFile(t), "model: qwen3:14b-kubemoot\n"), "the repository maps to its tag:\n%s", rig.modelFile(t))
		expectContains(t, flatten(rig.out.String()), "Warning qwen3:14b needs about 12.5 GB at a 16k context, your accelerator has 8 GB, so Ollama will run part of it on the CPU (slower)")
	})
	t.Run("an unknown name is accepted and flagged", func(t *testing.T) {
		o := &ollamaFake{}
		rig := modelRig(t, o, smi5070)
		expect(t, rig.install("", withOpts(hostYes, func(o *Options) { o.Model = "mistral:7b" })) == nil, "install failed")
		expectContains(t, rig.out.String(), "mistral:7b is not in the list of models checked for fit, so kmoot has not checked that it fits your accelerator.",
			"not in the list of models checked for fit")
		expect(t, len(o.pulls) == 1 && strings.Contains(o.pulls[0], "mistral:7b"), "pulls %v", o.pulls)
		expectContains(t, rig.modelFile(t), "model: mistral:7b-kubemoot", "contextLength: 16384")
	})
}

func TestInstallPullFailureStopsBeforeTheCluster(t *testing.T) {
	for name, o := range map[string]*ollamaFake{
		"error line":      {pullBody: pullOKHalf + `{"error":"pull model manifest: file does not exist"}` + "\n"},
		"stream ends":     {pullBody: pullOKHalf},
		"http error":      {pullCode: 500},
		"refused pull ok": {pullBody: `{"error":"disk full"}` + "\n"},
	} {
		rig := modelRig(t, o, smi5070)
		err := rig.install("", hostYes)
		ce, ok := clierr.As(err)
		expect(t, ok, "%s: want a kind error, got %v", name, err)
		expectContains(t, ce.Message+" "+ce.Hint, "Nothing was changed in the cluster", "ollama pull qwen3:8b", "run kubectl kmoot install again")
		expect(t, !rig.runner.has("kind create") && !rig.runner.has("helm upgrade") && !rig.runner.has("helm template") && !rig.runner.has("kubectl apply"), "%s: the cluster was touched: %v", name, rig.runner.ran())
		_, statErr := os.Stat(rig.ModelFilePath())
		expect(t, statErr != nil, "%s: the model file was written", name)
		rec := rig.record(t, "kind-kubemoot")
		expect(t, !rec.Exists(), "%s: a record was made: %v", name, rec.lines)
	}
}

const pullOKHalf = `{"status":"pulling manifest"}
{"status":"pulling abc","digest":"abc","total":1000,"completed":400}
`

func TestPullProgressAddsTheLayers(t *testing.T) {
	var got []Measure
	err := readPullStream(strings.NewReader(`{"status":"pulling a","digest":"a","total":100,"completed":50}
not json
{"status":"pulling b","digest":"b","total":300,"completed":0}
{"status":"pulling b","digest":"b","total":300,"completed":300}
{"status":"success"}
`), func(m Measure) { got = append(got, m) })
	expect(t, err == nil, "stream: %v", err)
	expect(t, len(got) == 3 && got[2].Done == 350 && got[2].Total == 400 && got[2].Bytes, "readings: %+v", got)
}

func TestDryRunWritesNoFileAndPullsNothing(t *testing.T) {
	o := &ollamaFake{}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", withOpts(hostYes, func(o *Options) { o.DryRun = true })) == nil, "dry run failed")
	expect(t, len(o.pulls) == 0 && len(o.creates) == 0, "a dry run pulled or created: %v %v", o.pulls, o.creates)
	_, statErr := os.Stat(rig.ModelFilePath())
	expect(t, statErr != nil, "a dry run wrote the model file")
	flat := strings.Join(strings.Fields(strings.NewReplacer("|", " ").Replace(rig.out.String())), " ")
	expectContains(t, flat, "Dry run: nothing was changed", "It would download qwen3:8b to Ollama at http://localhost:11434 (download about 5.2 GB), then configure qwen3:8b-kubemoot from qwen3:8b with num_ctx 16384, then write the model file "+rig.ModelFilePath())
	expect(t, !rig.runner.has("kind create", "helm upgrade", "kubectl apply"), "changed something: %v", rig.runner.ran())
}

func TestExistingModelFileIsShownThenReplacedAndRecorded(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b"}}
	rig := modelRig(t, o, smi5070)
	old := "---\nkind: ModelServer\nmetadata:\n  name: ollama-host\n---\nkind: Model\nspec:\n  model: qwen3:14b\n  serverRef: ollama-host\n"
	writeFile(t, rig.ModelFilePath(), old)
	expect(t, rig.install("", hostYes) == nil, "install failed")
	expectContains(t, rig.out.String(), "(will be replaced)")
	expectAbsent(t, rig.modelFile(t), "qwen3:14b")
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Has(keyModelReplaced, "qwen3:14b"), "the replaced model is recorded: %v", rec.lines)
}

func TestNvidiaWithoutAHostServerOffersOllamaOrTheCPUModel(t *testing.T) {
	setup := func() *installRig {
		return newRig(t, "ollama-local", depsOpts{accel: map[string]string{"nvidia-smi": smi5070}})
	}
	t.Run("install Ollama stops kindly", func(t *testing.T) {
		rig := setup()
		err := rig.install("1\n", Options{NewKind: true})
		ce, ok := clierr.As(err)
		expect(t, ok, "err = %v", err)
		expectContains(t, ce.Message+ce.Hint, "Nothing was changed", "https://ollama.com/download", "run kubectl kmoot install again")
		expectContains(t, flatten(rig.out.String()), "No Ollama or OpenAI-compatible server answered on this machine, at the default addresses or at OLLAMA_HOST.", "Without a server, Kubemoot cannot use an accelerator.", "A model server at another address",
			"Install Ollama from https://ollama.com/download, then run kubectl kmoot install again", "A small model on the CPU in the cluster (answers will be slow)")
		expectAbsent(t, rig.out.String(), "vLLM")
		expect(t, !rig.runner.has("kind create") && !rig.runner.has("helm upgrade"), "changed something: %v", rig.runner.ran())
	})
	t.Run("the CPU model installs", func(t *testing.T) {
		rig := setup()
		err := rig.install("2\ny\n", Options{NewKind: true})
		expect(t, err == nil, "install: %v\n%s", err, rig.out)
		expectContains(t, rig.modelFile(t), "name: ollama-local", "model: qwen2.5:1.5b")
	})
	t.Run("--yes takes the CPU model and says so", func(t *testing.T) {
		rig := setup()
		expect(t, rig.install("", Options{NewKind: true, Yes: true}) == nil, "install failed")
		expectContains(t, rig.out.String(), "cannot use the accelerator it found")
	})
}

func TestModelFlagNeedsAHostServerForTheCPUModel(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Model: "qwen3:8b"})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "--model qwen3:8b is not a model the small model server in the cluster can run"), "err = %v", err)
	expect(t, !rig.runner.has("helm upgrade"), "changed something")
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, Model: cpuTestModel}) == nil, "naming the CPU model itself is fine")
}

func TestModelFlagOnAnOpenAIServer(t *testing.T) {
	rig := newRig(t, "vllm-host", depsOpts{http: hostRoutes(map[string]string{"/v1/models": vllmModels})})
	err := rig.install("", Options{Context: "prod", ModelServer: "host", Yes: true, Model: "other/model"})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message, "is not served by"), "err = %v", err)
	rig = newRig(t, "vllm-host", depsOpts{http: hostRoutes(map[string]string{"/v1/models": vllmModels})})
	expect(t, rig.install("", Options{Context: "prod", ModelServer: "host", Yes: true, Model: "Qwen/Qwen2.5-7B-Instruct"}) == nil, "a served model is accepted")
	expectContains(t, rig.modelFile(t), "kind: ModelServer", "type: vllm", "model: Qwen/Qwen2.5-7B-Instruct")
}

func TestRerunAfterASuccessfulInstallStillRefuses(t *testing.T) {
	crds := newTestCluster(t, clusterOpts{crds: []string{"crews.kubemoot.ai"}, objects: readyObjects("ollama-host")})
	rig := newRig(t, "ollama-host", depsOpts{cluster: crds, http: &ollamaFake{tags: []string{"qwen3:8b"}}, accel: map[string]string{"nvidia-smi": smi5070}})
	rec := &Record{Path: RecordPath(rig.StateDir, "prod")}
	for _, kv := range [][2]string{{"context", "prod"}, {"cluster_created", "false"}, {"fingerprint_uid", testUID}, {"fingerprint_server", testServer}} {
		_ = rec.Add(kv[0], kv[1])
	}
	opts := Options{Context: "prod", ModelServer: "host", Yes: true}
	expect(t, rig.install("", opts) != nil, "an install over a recorded install must refuse without --rerun")
	_, statErr := os.Stat(rig.ModelFilePath())
	expect(t, statErr != nil, "the refused install wrote the model file")
	opts.Rerun = true
	expect(t, rig.install("", opts) == nil, "--rerun goes on")
	expect(t, rig.record(t, "prod").Has(keyModelFile, rig.ModelFilePath()), "the rerun records the model file")
}

func TestUninstallRemovesTheModelObjectsAndKeepsTheFile(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{helmInstalled: true})
	file := writeFile(t, rig.ModelFilePath(), "# mine\n")
	writeRecord(t, rig, "prod", append(append([]string{}, existingInstall...),
		"model_file="+file, "modelserver=ollama-host", "model=ollama-host-qwen3-8b", "model_replaced=qwen3:14b")...)
	err := rig.uninstall("", UninstallOptions{Yes: true})
	expect(t, err == nil, "%v\n%s", err, rig.out)
	ran := strings.Join(rig.runner.ran(), "\n")
	expectInOrder(t, ran, "delete moot hello", "delete model ollama-host-qwen3-8b -n kubemoot", "delete modelserver ollama-host -n kubemoot", "helm uninstall kubemoot-operator")
	expectContains(t, flatten(rig.out.String()), "Model file keep "+file+" (yours to delete)", "Delete the model file when you no longer need it")
	expectAbsent(t, rig.out.String(), "keep-file", "forget-record")
	_, statErr := os.Stat(file)
	expect(t, statErr == nil, "the model file must stay")
}

func TestUninstallOfAKindClusterListsTheKeptFile(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{contexts: []string{"kind-kubemoot"}})
	file := rig.ModelFilePath()
	writeRecord(t, rig, "kind-kubemoot", "kind_name=kubemoot", "context=kind-kubemoot", "cluster_created=true",
		"fingerprint_uid="+testUID, "fingerprint_server="+testServer, "model_file="+file)
	expect(t, rig.uninstall("", UninstallOptions{PlanOnly: true}) == nil, "plan failed")
	expectInOrder(t, flatten(rig.out.String()), "Cluster delete the kind cluster kubemoot, and everything in it", "Model file keep "+file, "Record forget the install record")
}

func TestRecordAcceptsOnlyTheModelNamesTheInstallMakes(t *testing.T) {
	for _, bad := range []string{"modelserver=prod-db", "model=Not_A_Name", "model=-x", "model_file=/tmp/a\x01b", "model_replaced=$(rm)", "model_replaced= x"} {
		expect(t, validLine(bad) != nil, "accepted %q", bad)
	}
	for _, good := range []string{"modelserver=vllm-host", "model=vllm-host-qwen-qwen2-5-7b", "model_file=/home/a b/.config/kubemoot/model.yaml", "model_replaced=Qwen/Qwen3-8B-AWQ"} {
		expect(t, validLine(good) == nil, "refused %q", good)
	}
}

func TestTypedModelNameIsAskedAndTrimmed(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{})
	in := &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, "  mistral:7b \n"), models: KnownModels()}
	name, err := in.askTypedName()
	expect(t, err == nil && name == "mistral:7b", "name %q err %v", name, err)
	empty := &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), models: KnownModels()}
	_, err = empty.askTypedName()
	expect(t, err != nil, "no answer must not pick a model")
}

func TestPickFromChoiceRefusesAnUnknownChoice(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{})
	in := &Installer{D: rig.Deps, UI: plainUI(rig.testDeps, ""), models: KnownModels()}
	h := &HostServer{Engine: EngineOllama, URL: "http://localhost:11434"}
	for _, bad := range []string{"", "known:99", "known:-1", "known:x", "server", "nonsense"} {
		_, err := in.pickFromChoice(h, bad, accelFor(8))
		expect(t, err != nil, "accepted %q", bad)
	}
	pick, err := in.pickFromChoice(h, "known:0", accelFor(28))
	expect(t, err == nil && pick.Primary() == "qwen3:32b" && pick.Pull, "pick %+v err %v", pick, err)
}

func TestRecommendedPrefersAModelAlreadyOnTheServerOverTheCPUModel(t *testing.T) {
	cpuOnly := Menu(KnownModels(), 0, nil)
	expect(t, recommended(cpuOnly, nil) == pickKnown+"0", "no extras: the CPU entry, got %s", recommended(cpuOnly, nil))
	expect(t, recommended(cpuOnly, []string{"mine:1b"}) == pickServer+"mine:1b", "with a model of its own")
	onServer := Menu(KnownModels(), 0, []string{cpuTestModel})
	expect(t, recommended(onServer, []string{"mine:1b"}) == pickKnown+"0", "the CPU model is already there: keep it")
	big := Menu(KnownModels(), 24, nil)
	expect(t, recommended(big, []string{"mine:1b"}) == pickKnown+"0", "a fitting known model wins")
}

func TestMenuOptionsEndWithOther(t *testing.T) {
	opts := menuOptions(&HostServer{}, Menu(KnownModels(), 12, nil), []string{"mine:1b"}, pickKnown+"0")
	expect(t, opts[len(opts)-1].Value == pickOther && strings.HasPrefix(opts[len(opts)-1].Key, "Other: type a model name"), "last option %+v", opts[len(opts)-1])
	expect(t, strings.Contains(opts[0].Key, "recommended") && strings.Contains(opts[len(opts)-2].Key, "mine:1b"), "options %+v", opts)
}

func TestModelFileHeaderForEachServer(t *testing.T) {
	host := modelFileHeader(ModelChoice{Host: &HostServer{Engine: EngineOllama}}, "ctx", "/p/model.yaml", "linux")
	expectContains(t, host, "kubectl --context ctx apply -f /p/model.yaml", "ollama pull NEW_TAG")
	cpu := modelFileHeader(ModelChoice{}, "ctx", "/p/model.yaml", "linux")
	expectContains(t, cpu, "kubectl --context ctx apply -f /p/model.yaml", "downloads the model")
	expectAbsent(t, cpu, "ollama pull")
}

func TestExistingModelsReadsOnlyModels(t *testing.T) {
	dir := t.TempDir()
	_, exists := existingModels(dir + "/none.yaml")
	expect(t, !exists, "a missing file")
	models, exists := existingModels(writeFile(t, dir+"/m.yaml", "# c\n---\nkind: ModelServer\nspec:\n  type: ollama\n---\nkind: Model\nspec:\n  model: a:1\n---\nkind: Model\nspec:\n  model: b:2\n"))
	expect(t, exists && len(models) == 2 && models[0] == "a:1" && models[1] == "b:2", "models %v", models)
	models, exists = existingModels(writeFile(t, dir+"/junk.yaml", "{{{ not yaml"))
	expect(t, exists && len(models) == 0, "an unreadable file still exists: %v", models)
}

func accelFor(gib float64) accel.Result { return accel.Override(gib) }

func TestPlainStillAsksTheModelQuestion(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b", "qwen3:14b"}}
	rig := modelRig(t, o, "GPU, 15360\n")
	// --plain is not --yes: the question is asked as a line prompt; answer 2 takes the second entry
	err := rig.install("2\ny\n", Options{NewKind: true, ModelServer: "host"})
	expect(t, err == nil, "install: %v\n%s", err, rig.out)
	expectContains(t, rig.out.String(), "Which model should the crew use?", "Enter a number between", "1. qwen3:14b  recommended")
	expect(t, strings.Contains(rig.modelFile(t), "model: qwen3:8b-kubemoot\n"), "answer 2 picked the second entry:\n%s", rig.modelFile(t))
	// no answer on stdin names the flag
	bare := modelRig(t, o, "GPU, 15360\n")
	err = bare.install("", Options{NewKind: true, ModelServer: "host"})
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Hint, "--model NAME"), "err = %v", err)
}

func TestMenuNeverOffersEmbeddingModelsAndPrefersTools(t *testing.T) {
	o := &ollamaFake{
		tags: []string{"nomic-embed-text:latest", "plain:1b", "tooly:3b"},
		caps: map[string][]string{"nomic-embed-text:latest": {"embedding"}, "plain:1b": {"completion"}, "tooly:3b": {"completion", "tools"}},
	}
	rig := modelRig(t, o, "")
	expect(t, rig.install("", hostYes) == nil, "install failed\n%s", rig.out)
	text := rig.out.String()
	expectAbsent(t, text, "> nomic-embed-text", "    nomic-embed-text")
	expectContains(t, flatten(text), "Model tooly:3b,", "(suggested; set with --model)")
	expectAbsent(t, text, "runs on the CPU")
	// the menu (asked, not suggested) lists the tool-capable model first
	asked := modelRig(t, o, "")
	expect(t, asked.install("\ny\n", Options{NewKind: true, ModelServer: "host"}) == nil, "install failed\n%s", asked.out)
	menu := asked.out.String()
	expectContains(t, menu, "tooly:3b  recommended, already on your server, not tested with Kubemoot",
		"plain:1b  already on your server, not tested with Kubemoot, cannot call tools")
	expect(t, strings.Index(menu, "tooly:3b  ") < strings.Index(menu, "plain:1b  "), "tools first:\n%s", menu)
}

func TestCapsReadFromShowAndUnknownIsOffered(t *testing.T) {
	h := HostServer{Caps: map[string]ModelCaps{"e": {}, "c": {Completion: true}}}
	expect(t, !h.Chat("e") && h.Chat("c") && h.Chat("unread"), "chat")
	expect(t, !h.CanCallTools("c") && h.CanCallTools("unread"), "tools")
}

func TestContextCopyIsCreatedAfterThePullAndRegistered(t *testing.T) {
	o := &ollamaFake{}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", hostYes) == nil, "install failed\n%s", rig.out)
	expect(t, len(o.creates) == 1, "creates: %v", o.creates)
	for _, want := range []string{`"model":"qwen3:8b-kubemoot"`, `"from":"qwen3:8b"`, `"num_ctx":16384`} {
		expect(t, strings.Contains(o.creates[0], want), "create lacks %s: %s", want, o.creates[0])
	}
	text := rig.out.String()
	expect(t, strings.Index(text, "Downloading qwen3:8b") < strings.Index(text, "Configuring qwen3:8b for Kubemoot"), "pull before create:\n%s", text)
	file := rig.modelFile(t)
	expectContains(t, file, "model: qwen3:8b-kubemoot", "contextLength: 16384", "the Ollama model qwen3:8b configured with its context window set to 16384 tokens",
		"/api/create", `"from":"qwen3:8b"`, "set contextLength below")
	expectContains(t, file, "model: qwen3:8b\n", "disabled: true", "is disabled on purpose")
	rec := rig.record(t, "kind-kubemoot")
	expect(t, rec.Has(keyModelCopy, "qwen3:8b-kubemoot") && rec.Has(keyModelCopyHost, "http://localhost:11434"), "record: %v", rec.lines)
	expectContains(t, flatten(text), "16k context, download about 5.2 GB; the crew uses qwen3:8b-kubemoot")
}

func TestContextCopyWindowByMemoryTier(t *testing.T) {
	expect(t, contextForMemory(0) == 8192, "no accelerator")
	expect(t, contextForMemory(4) == 16384 && contextForMemory(6) == 16384 && contextForMemory(11) == 16384, "under 12")
	expect(t, contextForMemory(12) == 32768 && contextForMemory(24) == 32768, "12 and up")
	for smi, want := range map[string]string{"GPU, 8192\n": "16384", "GPU, 15360\n": "32768", "GPU, 24576\n": "32768", "": "8192"} {
		o := &ollamaFake{tags: []string{"mine:1b"}}
		rig := modelRig(t, o, smi)
		expect(t, rig.install("", withOpts(hostYes, func(o *Options) { o.Model = "mine:1b" })) == nil, "%q: install failed", smi)
		expect(t, len(o.creates) == 1 && strings.Contains(o.creates[0], `"num_ctx":`+want), "%q: creates %v", smi, o.creates)
		expectContains(t, rig.modelFile(t), "contextLength: "+want)
	}
}

func TestContextCopyIsReusedWhenItHasTheSameWindow(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b", "qwen3:8b-kubemoot"}, params: map[string]string{"qwen3:8b-kubemoot": "num_ctx 16384"}}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", hostYes) == nil, "install failed\n%s", rig.out)
	expect(t, len(o.creates) == 0 && len(o.pulls) == 0, "creates %v pulls %v", o.creates, o.pulls)
	expectAbsent(t, rig.out.String(), "Configuring ")
	expectContains(t, rig.modelFile(t), "model: qwen3:8b-kubemoot")
	expectContains(t, rig.modelFile(t), "model: qwen3:8b\n", "disabled: true")
	expectAbsent(t, rig.modelFile(t), "model: qwen3:8b-kubemoot-kubemoot")
	expect(t, len(rig.record(t, "kind-kubemoot").All(keyModelCopy)) == 0, "a copy that was there is not ours to delete")
}

func TestContextCopyWithAnotherWindowIsCreatedAgainButNotRecorded(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b", "qwen3:8b-kubemoot"}, params: map[string]string{"qwen3:8b-kubemoot": "num_ctx 4096"}}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", hostYes) == nil, "install failed")
	expect(t, len(o.creates) == 1, "creates %v", o.creates)
	expect(t, len(rig.record(t, "kind-kubemoot").All(keyModelCopy)) == 0, "it was there before: not ours to delete")
}

func TestContextCopyCreateFailureStopsBeforeTheCluster(t *testing.T) {
	o := &ollamaFake{createCode: 500}
	rig := modelRig(t, o, smi5070)
	err := rig.install("", hostYes)
	ce, ok := clierr.As(err)
	expect(t, ok, "err = %v", err)
	expectContains(t, ce.Message+" "+ce.Hint, "could not configure qwen3:8b-kubemoot from qwen3:8b", "Nothing was changed in the cluster", "ollama pull qwen3:8b", "run kubectl kmoot install again")
	expect(t, !rig.runner.has("kind create") && !rig.runner.has("helm upgrade") && !rig.runner.has("helm template") && !rig.runner.has("kubectl apply"), "the cluster was touched: %v", rig.runner.ran())
	_, statErr := os.Stat(rig.ModelFilePath())
	expect(t, statErr != nil && !rig.record(t, "kind-kubemoot").Exists(), "a file or record was made")
}

func TestParseNumCtx(t *testing.T) {
	expect(t, parseNumCtx("stop <|im_end|>\nnum_ctx                        16384\ntemperature 0.6") == 16384, "found")
	for _, bad := range []string{"", "num_ctx", "num_ctx abc", "temperature 1"} {
		expect(t, parseNumCtx(bad) == 0, "%q", bad)
	}
}

func TestUninstallDeletesTheRecordedCopyAndNeverTheBase(t *testing.T) {
	o := &ollamaFake{}
	rig := newRig(t, "ollama-host", depsOpts{helmInstalled: true, http: o})
	writeRecord(t, rig, "prod", append(append([]string{}, existingInstall...),
		"model_file="+rig.ModelFilePath(), "modelserver=ollama-host", "model=ollama-host-qwen3-8b-kubemoot",
		"model_copy=qwen3:8b-kubemoot", "model_copy_host=http://localhost:11434")...)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true}) == nil, "uninstall failed\n%s", rig.out)
	expect(t, len(o.deletes) == 1 && strings.Contains(o.deletes[0], `"qwen3:8b-kubemoot"`) && !strings.Contains(o.deletes[0], `"qwen3:8b"`), "deletes: %v", o.deletes)
	expectContains(t, rig.out.String(), "Ollama remove qwen3:8b-kubemoot; the model it was made from stays")
}

func TestUninstallWithoutARecordedCopyDeletesNothingFromOllama(t *testing.T) {
	o := &ollamaFake{}
	rig := newRig(t, "ollama-host", depsOpts{helmInstalled: true, http: o})
	writeRecord(t, rig, "prod", append(append([]string{}, existingInstall...), "modelserver=ollama-host", "model=ollama-host-qwen3-8b-kubemoot")...)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true}) == nil, "uninstall failed")
	expect(t, len(o.deletes) == 0, "deleted from Ollama: %v", o.deletes)
}

func TestUninstallSaysHowWhenOllamaDoesNotAnswer(t *testing.T) {
	rig := newRig(t, "ollama-host", depsOpts{helmInstalled: true})
	writeRecord(t, rig, "prod", append(append([]string{}, existingInstall...), "model_copy=qwen3:8b-kubemoot", "model_copy_host=http://localhost:11434")...)
	expect(t, rig.uninstall("", UninstallOptions{Yes: true}) == nil, "an Ollama that is down must not stop the uninstall")
	expectContains(t, rig.out.String(), "ollama rm qwen3:8b-kubemoot", "Ollama did not remove qwen3:8b-kubemoot")
}

func TestUninstallOfAKindClusterAlsoDeletesTheCopy(t *testing.T) {
	o := &ollamaFake{}
	rig := newRig(t, "ollama-host", depsOpts{contexts: []string{"kind-kubemoot"}, http: o})
	writeRecord(t, rig, "kind-kubemoot", "kind_name=kubemoot", "context=kind-kubemoot", "cluster_created=true",
		"fingerprint_uid="+testUID, "fingerprint_server="+testServer, "model_copy=qwen3:8b-kubemoot", "model_copy_host=http://localhost:11434")
	expect(t, rig.uninstall("", UninstallOptions{Yes: true}) == nil, "uninstall failed\n%s", rig.out)
	expect(t, len(o.deletes) == 1, "deletes: %v", o.deletes)
}

// The copy's num_ctx and the Model's contextLength follow the model's own window, not the memory tier.
func TestInstallUsesThePerModelContext(t *testing.T) {
	for _, c := range []struct{ smi, model, ctx string }{
		{"GPU, 12288\n", "qwen3:14b", "16384"}, {"GPU, 16384\n", "qwen3:14b", "32768"},
		{"GPU, 24576\n", "qwen3:32b", "16384"}, {"GPU, 8192\n", "qwen3:8b", "16384"},
	} {
		o := &ollamaFake{}
		rig := modelRig(t, o, c.smi)
		expect(t, rig.install("", hostYes) == nil, "%q: install failed\n%s", c.smi, rig.out)
		expect(t, len(o.creates) == 1 && strings.Contains(o.creates[0], `"from":"`+c.model+`"`) && strings.Contains(o.creates[0], `"num_ctx":`+c.ctx), "%q: creates %v", c.smi, o.creates)
		expectContains(t, rig.modelFile(t), "contextLength: "+c.ctx, "the Ollama model "+c.model+" configured with its context window set to "+c.ctx+" tokens")
	}
}

// A copy that exists with another window is replaced, and the dry run and the summary say so.
func TestExistingCopyWithAnotherWindowIsSaidToBeReplaced(t *testing.T) {
	o := &ollamaFake{tags: []string{"qwen3:8b", "qwen3:8b-kubemoot"}, params: map[string]string{"qwen3:8b-kubemoot": "num_ctx 4096"}}
	rig := modelRig(t, o, smi5070)
	expect(t, rig.install("", withOpts(hostYes, func(o *Options) { o.DryRun = true })) == nil, "dry run failed\n%s", rig.out)
	out := flatten(rig.out.String())
	expectContains(t, out, "reconfigure qwen3:8b-kubemoot from qwen3:8b with num_ctx 16384", "the crew uses qwen3:8b-kubemoot (it replaces the existing one, which has another context)")
	expectAbsent(t, out, " configure qwen3:8b-kubemoot", "then configure")
	fresh := modelRig(t, &ollamaFake{tags: []string{"qwen3:8b"}}, smi5070)
	expect(t, fresh.install("", withOpts(hostYes, func(o *Options) { o.DryRun = true })) == nil, "dry run failed")
	expectContains(t, flatten(fresh.out.String()), "configure qwen3:8b-kubemoot from qwen3:8b")
	expectAbsent(t, fresh.out.String(), "replaces the existing configured model")
	second := modelRig(t, &ollamaFake{tags: []string{"qwen3:8b", "qwen3:8b-kubemoot"}, params: map[string]string{"qwen3:8b-kubemoot": "num_ctx 4096"}}, smi5070)
	expect(t, second.install("", hostYes) == nil, "install failed")
	expectContains(t, second.out.String(), "Reconfiguring qwen3:8b for Kubemoot (16k context)")
}

func TestWindowForFree(t *testing.T) {
	m := KnownModel{Ollama: "x:1", SizeGB: 5, ContextGBPer16k: 2, OverheadGB: 1} // 8 GB at 16k, 7 GB at 8k, 10 GB at 32k
	rows := []struct {
		name   string
		window int
		free   float64
		want   int
		spills bool
	}{
		{"free unknown keeps the window", contextHalf, 0, contextHalf, false},
		{"fits free", contextHalf, 8, contextHalf, false},
		{"32k steps down to 16k", contextFull, 7.6, contextHalf, false},
		{"16k steps down to 8k", contextHalf, 7, contextNoAccelerator, false},
		{"nothing fits: 8k and a spill", contextHalf, 3, contextNoAccelerator, true},
		{"a window of 8k that does not fit spills", contextNoAccelerator, 3, contextNoAccelerator, true},
		{"no window stays", 0, 3, 0, false},
		{"negative free is unknown", contextHalf, -1, contextHalf, false},
	}
	for _, r := range rows {
		got, spills := windowForFree(m, r.window, r.free)
		expect(t, got == r.want && spills == r.spills, "%s: got %d %v, want %d %v", r.name, got, spills, r.want, r.spills)
	}
	cpu, _ := windowForFree(KnownModel{Ollama: cpuTestModel, CPU: true, SizeGB: 1}, contextNoAccelerator, 0.5)
	expect(t, cpu == contextNoAccelerator, "the CPU model keeps its window")
}

func TestWindowWords(t *testing.T) {
	for tokens, want := range map[int]string{8192: "an 8k context window", 16384: "a 16k context window", 32768: "a 32k context window"} {
		expect(t, windowWords(tokens) == want, "windowWords(%d) = %q", tokens, windowWords(tokens))
	}
}

// The paths and the context in the printed apply commands stay one word each, even with spaces in them.
func TestModelFileCommandsQuoteWhatAShellWouldSplit(t *testing.T) {
	head := modelFileHeader(ModelChoice{}, "my ctx", `C:\Users\Jane Doe\model.yaml`, "windows")
	expectContains(t, head, `kubectl --context 'my ctx' apply -f 'C:\Users\Jane Doe\model.yaml'`)
	plain := modelFileHeader(ModelChoice{}, "kind-kubemoot", "/home/a/model.yaml", "linux")
	expectContains(t, plain, "kubectl --context kind-kubemoot apply -f /home/a/model.yaml")
}
