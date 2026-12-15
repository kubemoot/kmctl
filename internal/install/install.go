package install

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubemoot/kmoot/internal/accel"
	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kmoot/internal/selfcmd"
	"github.com/kubemoot/kmoot/internal/version"
	"sigs.k8s.io/yaml"
)

// Where the pieces come from. The operator chart is the published one, at the newest final release
// unless --chart-version says otherwise; no Kubemoot version is typed here. The two add-ons are
// pinned (OpenSSF: dependencies pinned): CloudNativePG's chart as the quickstart pins it, and
// NATS, the chart (repository and version) the release's installer files pin (nats-chart/Chart.yaml).
const (
	// DefaultChart is the published operator chart.
	DefaultChart = "oci://ghcr.io/kubemoot/charts/kubemoot-operator"
	// CNPGChartVersion is the CloudNativePG chart (its operator is 1.30.x), as quickstart.sh pins it.
	// Renovate updates this pin through the comment below; revise the operator version above with it.
	// renovate: datasource=helm depName=cloudnative-pg registryUrl=https://cloudnative-pg.github.io/charts
	CNPGChartVersion = "0.30.0"
	cnpgRepo         = "https://cloudnative-pg.github.io/charts"
	natsValuesMarker = "# ---- nats-values ----"
	createdByLabel   = "kubemoot.ai/created-by=quickstart"
)

// Installer installs Kubemoot: the operator, NATS, a model server and the starter crew.
type Installer struct {
	D  *Deps
	UI *UI
	O  Options

	imageRef   string // the operator image the install pulls, read once by operatorImage
	imageDone  bool
	imageWhy   string
	archWarn   string            // the architecture warning of the target, "" for none
	missing    []MissingTool     // tools a dry run found missing
	acc        accel.Result      // what Run found on this machine
	last       map[string]string // the last answer of each question, preselected when the person goes back to it
	models     []KnownModel      // the suggested models, read from the verified manifests
	cpu        CPUFacts          // what the installer files say about the CPU model server
	embed      string            // the embedding model the chart names, "" until read or when it cannot be
	embedGuess bool              // embed is a best guess from the installer files, not read from the chart
	embedRead  bool              // embed was looked for
	embedErr   error             // why the chart could not be read in a real install
	noModels   []string          // model servers found that serve no models
	checked    *machine          // what the first checks found, "" until they ran
}

// Run is the whole install, in the order the shell quickstart does it: look, check memory, ask,
// then change.
func (in *Installer) Run(ctx context.Context) error {
	if err := in.install(ctx); !errors.Is(err, errNothingToResume) {
		return err
	}
	return nil
}

// errNothingToResume ends a --rerun into a finished install: it is said, and it is a success.
var errNothingToResume = errors.New("the install finished; nothing to resume")

func (in *Installer) install(ctx context.Context) error {
	if err := in.begin(); err != nil {
		return err
	}
	if err := in.needTools(in.O.NewKind); err != nil {
		return err
	}
	tmp, err := in.D.TempDir()
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	res, manifests, err := in.release(ctx, tmp)
	if err != nil {
		return err
	}
	if in.O.ModelServer == flagCPU {
		// --model is checked against the release's list now, before anything on this machine or the cluster is probed
		if _, err := in.cpuPick(); err != nil {
			return err
		}
	}
	in.preflight(ctx, res)
	f := &flow{res: res}
	if err := in.runFlow(ctx, f); err != nil || f.dryRun {
		return err
	}
	target, model, cluster, reading := f.target, f.model, f.cluster, f.reading
	r := &run{in: in, mode: f.mode, tmp: tmp, target: target, model: model, cluster: cluster, memoryMiB: reading.FreeMiB, res: res, manifests: manifests}
	return r.execute(ctx)
}

// begin refuses a wrong flag, shows the title and settles --rerun against the record; errNothingToResume means a
// finished install was named.
func (in *Installer) begin() error {
	if err := in.checkFlags(); err != nil {
		return err
	}
	if in.O.DryRun {
		in.D.Run = dryRunRunner{in.D.Run}
	}
	if in.D.Notice == nil {
		in.D.Notice = in.UI.Notice
	}
	in.UI.Title("Kubemoot Installer", "kmoot "+version.Version, "Installs Kubemoot, its message bus and a starter crew. kubectl kmoot uninstall removes everything it adds.")
	return in.resumeRecorded()
}

// resumeRecorded handles --rerun by the state of the install the record names. A finished install has nothing to
// resume: it says so, asks nothing and is done. A stopped one goes on with the answers it was given, for each
// question no flag answers. No record leaves the run as it is (the target checks refuse it, or install fresh).
func (in *Installer) resumeRecorded() error {
	if !in.O.Rerun || in.O.Context == "" {
		return nil
	}
	rec, err := LoadRecord(RecordPath(in.D.StateDir, in.O.Context))
	if err != nil || !rec.Exists() {
		return err
	}
	if at := rec.Get(keyFinished); at != "" {
		when, _ := time.Parse(time.RFC3339, at)
		in.UI.Printf("The install on %s finished at %s; nothing to resume. Run %s install without --rerun to change it.\n",
			in.O.Context, when.Local().Format("2006-01-02 15:04"), in.D.Self())
		return errNothingToResume
	}
	in.replay(rec)
	return nil
}

// replay fills the questions no flag answered from the answers the stopped install was given. The address and the
// model belong to the server they were given for: a flag that chose another kind of server drops them.
func (in *Installer) replay(rec *Record) {
	if !in.O.ModeSet {
		if m := rec.Get(keyAnswerMode); m != "" {
			in.O.Mode, in.O.ModeSet = m, true
		}
	}
	recorded := rec.Get(keyAnswerServer)
	if in.O.ModelServer == "" {
		in.O.ModelServer = recorded
	}
	if in.O.ModelServer != recorded {
		return
	}
	if in.O.ModelEndpoint == "" && in.O.OllamaHost == "" {
		in.O.ModelEndpoint = rec.Get(keyAnswerEndpoint)
	}
	if !in.O.ModelSet {
		if model := rec.Get(keyAnswerModel); model != "" {
			in.O.Model, in.O.ModelSet = model, true
		}
	}
}

// remember keeps the answer to a question, and recall gives it back when the question is asked again.
func (in *Installer) remember(id, answer string) {
	if in.last == nil {
		in.last = map[string]string{}
	}
	in.last[id] = answer
}

func (in *Installer) recall(id, fallback string) string {
	return cmp.Or(in.last[id], fallback)
}

// hostRoute chooses, before anything changes, the address the cluster reaches the host model server at; it refuses a
// loopback server for a cluster that cannot reach it. It is the zero route for the CPU server.
func (in *Installer) hostRoute(ctx context.Context, t Target, c Cluster, m ModelChoice) (HostRoute, error) {
	if m.Host == nil {
		return HostRoute{}, nil
	}
	return in.D.HostRoute(ctx, t, c, m.Host.URL, false)
}

// checkFlags refuses a flag that is wrong, before anything is read or changed.
func (in *Installer) checkFlags() error {
	if !kindRe.MatchString(in.O.KindName) {
		return stop(fmt.Sprintf("--kind-name %q is not a valid kind cluster name. Nothing was changed.", in.O.KindName), "Use lowercase letters, digits, - and . (it must start and end with a letter or digit).")
	}
	if err := in.O.validate(); err != nil {
		return err
	}
	return in.checkRegistryAuth()
}

// banner is the opener of the first trail: which kmoot installs what.
func (in *Installer) banner(res Resolved) string {
	what := "Kubemoot " + res.Version
	switch {
	case res.Version == "":
		what = productName
	case rcRe.MatchString(res.Version):
		what += " (a release candidate, for testing)"
	}
	return "Installing " + what
}

// needTools checks the tools the path needs, all at once. A real install refuses before it changes anything; a dry run
// goes on and lists them in the plan. A new kind cluster adds docker and kind, which are checked again once the
// target is known.
func (in *Installer) needTools(newKind bool) error {
	if err := toolOverrides(); err != nil {
		return err
	}
	in.missing = nil
	if missing := in.D.missingTools(newKind); len(missing) > 0 {
		if !in.O.DryRun {
			return in.D.refuseMissing(missing)
		}
		in.missing = missing
	}
	if newKind {
		return kindUnsupported(in.D)
	}
	return nil
}

// toolURL is the install page of a tool, the fallback for a platform the table in tools.go does not list.
func toolURL(tool string) string {
	return map[string]string{
		toolKubectl: "https://kubernetes.io/docs/tasks/tools/",
		toolDocker:  "https://docs.docker.com/get-docker/",
	}[tool]
}

// check is the memory check and the refusals, all read-only. A new kind cluster is checked against the
// machine's free memory; an existing context against the cluster's allocatable memory and what it offers.
func (in *Installer) check(ctx context.Context, t Target) (Cluster, MemoryReading, error) {
	if !t.New {
		cluster, reading, err := in.D.PreflightImage(ctx, t.Context, in.mayRerun(ctx, t.Context), in.operatorImage)
		return cluster, reading, in.rerunWithoutRecord(err, t.Context)
	}
	if in.toolMissing(toolDocker) {
		// A dry run goes on, and the plan lists the missing tools. A failed host reading leaves FreeMiB at 0, which the
		// server step reads as too little memory for the CPU model and refuses with its own message, so ignoring the
		// error here cannot let an unread machine through.
		reading, _ := in.D.HostMemory(ctx)
		return nil, reading, nil
	}
	if err := in.D.needDockerRunning(ctx); err != nil {
		return nil, MemoryReading{}, err
	}
	reading, err := in.D.CheckHostMemory(ctx, BaseMemoryMiB)
	if err != nil {
		return nil, reading, err
	}
	if _, refuse := in.D.kindArch(ctx); refuse && in.D.armRefused(ctx, in.operatorImage) {
		return nil, reading, refuseARM("the Docker engine here and a new kind cluster's nodes")
	}
	return nil, reading, in.checkKindName(ctx, t.KindName)
}

// checkKindName refuses a new kind cluster whose name is taken. A provider other than Docker cannot be asked, and a dry
// run that cannot ask says so and goes on.
func (in *Installer) checkKindName(ctx context.Context, name string) error {
	if provider := kindProvider(); provider != "" {
		in.UI.Notice("Cluster name", fmt.Sprintf("the check for an existing kind cluster named %s was skipped: kind runs on %s here, and only Docker is asked", name, provider))
		return nil
	}
	taken, err := in.D.kindNameTaken(ctx, name)
	switch {
	case err != nil && in.O.DryRun:
		in.UI.Notice("Cluster name", fmt.Sprintf("could not check whether a kind cluster named %s exists: %v", name, err))
	case err != nil:
		return err
	case taken:
		return stop(fmt.Sprintf("A kind cluster named %s already exists. Nothing was changed.", name),
			fmt.Sprintf("To use it, choose its context (kind-%s); for another cluster pass --kind-name.", name))
	}
	return nil
}

// rerunWithoutRecord says, for a --rerun refused because Kubemoot is installed and no install is recorded, that the
// rerun had nothing to go on into; the usual hint offers --rerun, which was just given.
func (in *Installer) rerunWithoutRecord(err error, contextName string) error {
	var installed *installedError
	if err == nil || !in.O.Rerun || !errors.As(err, &installed) {
		return err
	}
	ce, ok := clierr.As(err)
	if !ok {
		return err
	}
	return clierr.New(ce.Message, fmt.Sprintf("--rerun found no install that kmoot recorded for this cluster (or the record is for another one), so there is nothing to go on into. To remove an install kmoot made: %s uninstall --context %s.", in.D.Self(), contextName), ce.Cause)
}

// toolMissing says whether a dry run found the tool missing.
func (in *Installer) toolMissing(name string) bool {
	return slices.ContainsFunc(in.missing, func(m MissingTool) bool { return m.Name == name })
}

// mayRerun allows a rerun only into an install kmoot recorded, and only into the same cluster.
// needDockerRunning refuses a new kind cluster when Docker does not answer, before anything changes.
func (d *Deps) needDockerRunning(ctx context.Context) error {
	if _, err := d.Run.Run(ctx, "", toolDocker, "info", "--format", "{{.ServerVersion}}"); err != nil {
		return clierr.New("A new kind cluster needs Docker, and Docker is not running. Nothing was changed.",
			"Start Docker (Docker Desktop, or the Docker engine in WSL), or choose an existing context with --context.", err)
	}
	return nil
}

// kindClusterExists asks kind whether it lists a cluster of that name (the uninstall runs kind anyway).
func (d *Deps) kindClusterExists(ctx context.Context, name string) (bool, error) {
	out, err := d.Run.Run(ctx, "", toolKind, "get", "clusters")
	if err != nil {
		return false, clierr.New("kind could not list its clusters. Nothing was changed.", "Check that Docker answers and that kind works: kind get clusters", err)
	}
	return slices.Contains(strings.Fields(out), name), nil
}

// kindProvider is the container provider kind is set to use when it is not Docker (KIND_EXPERIMENTAL_PROVIDER), else "".
func kindProvider() string {
	if p := strings.TrimSpace(os.Getenv("KIND_EXPERIMENTAL_PROVIDER")); p != "docker" {
		return p
	}
	return ""
}

// kindClusterLabel is the label kind puts on the node containers of a cluster, with the cluster's name as its value.
const kindClusterLabel = "io.x-k8s.kind.cluster"

// kindNameTaken asks Docker whether a node container of a kind cluster with that name exists, running or not. It needs
// no kind program.
func (d *Deps) kindNameTaken(ctx context.Context, name string) (bool, error) {
	out, err := d.Run.Run(ctx, "", toolDocker, "ps", "-a", "--filter", "label="+kindClusterLabel+"="+name, "--format", "{{.Names}}")
	if err != nil {
		return false, clierr.New("Docker could not list the kind clusters' containers. Nothing was changed.", "Check that Docker answers: docker ps -a", err)
	}
	return strings.TrimSpace(out) != "", nil
}

func (in *Installer) mayRerun(ctx context.Context, contextName string) func(Cluster) error {
	return func(c Cluster) error {
		rec, err := LoadRecord(RecordPath(in.D.StateDir, contextName))
		if err != nil {
			return err
		}
		if !in.O.Rerun || !rec.Exists() {
			return errors.New("no rerun asked, or no record")
		}
		return CheckFingerprint(ctx, rec, c)
	}
}

// run is one install in progress.
type run struct {
	desktopNodes bool // the target is Docker Desktop's Kubernetes
	in           *Installer
	mode         string // the install mode
	tmp          string
	target       Target
	model        ModelChoice
	cluster      Cluster
	memoryMiB    int64
	rec          *Record
	kubectl      Runner // pinned to the target's kubeconfig
	chart        string
	version      string
	res          Resolved
	manifests    map[string]string // the installer manifests by path
	msName       string            // the model server's name
	hostURL      string            // the address the cluster reaches the host model server at
	started      time.Time         // when the steps began, for the total time on the last screen
	answer       string            // the crew's answer to the first question
	runCtx       context.Context   // the install's own context, which the background downloads run on
	noted        bool              // the background download was announced in plain output
	rx           *rxWatch          // the bytes the nodes have received, for the waits on downloads
	job          *downloadJob      // the CPU model server's downloads, nil with a host server
}

func (r *run) execute(ctx context.Context) error {
	ctx, stop := context.WithCancel(ctx)
	defer r.stopBackground(stop) // the background downloads end with the install, before it returns
	r.runCtx = ctx
	r.started = r.in.D.Now()
	type step struct {
		label string
		fn    func(context.Context) error
	}
	steps := []step{
		{"Preparing the cluster", r.prepare},
		{"Setting up the message bus", r.nats},
		{"Installing the document store", r.addons},
		{"Installing Kubemoot", r.operator},
		{r.waitLabel(), r.waitOperator},
		{"Creating your first crew", r.crew},
	}
	if r.model.Host == nil {
		at := slices.IndexFunc(steps, func(s step) bool { return s.label == "Installing Kubemoot" }) + 1
		steps = slices.Insert(steps, at, step{r.downloadLabel(), r.downloadModelServer})
	}
	// the download and the copy come first: when one fails nothing in the cluster has changed yet
	if r.model.Pick.CopyCreate {
		steps = append([]step{{r.copyLabel(), r.createCopy}}, steps...)
	}
	if embeddingMissing(r.model, r.in.embed) {
		steps = append([]step{{r.embeddingLabel(), r.pullEmbedding}}, steps...)
	}
	if r.model.Pick.Pull {
		steps = append([]step{{r.pullLabel(), r.pull}}, steps...)
	}
	steps = append(steps, step{r.checkLabel(), r.check})
	asking := r.in.O.Ask != ""
	total := len(steps)
	if asking {
		total++
	}
	r.in.UI.heading("Installing")
	r.in.UI.TrailOpen(strings.TrimSpace(productName+" "+r.res.Version) + " into " + r.target.Context)
	for n, s := range steps {
		if err := r.in.UI.Step(ctx, n+1, total, s.label, s.fn); err != nil {
			return fmt.Errorf("%s: %w", s.label, err)
		}
	}
	var askErr error
	if asking {
		askErr = r.in.UI.StepSoft(ctx, total, total, r.askLabel(), r.ask)
	}
	r.finish(askErr == nil)
	r.summary(ctx)
	if askErr != nil {
		return fmt.Errorf("the install finished, but the crew did not answer: %w", askErr)
	}
	return nil
}

// finish marks the install finished in the record once the crew has answered (the readiness check and, with --ask,
// the question), then closes the trail. A failed ask leaves the install resumable: --rerun retries the check. A record
// that cannot be written costs only the stamp, so a later --rerun goes on instead of saying there is nothing to resume.
func (r *run) finish(answered bool) {
	now := r.in.D.Now()
	if answered {
		_ = r.rec.Set(keyFinished, now.UTC().Format(time.RFC3339))
	}
	r.in.UI.TrailClose(now.Sub(r.started))
}

// waitLabel is the words of the step that waits for the operator's parts: it claims a download only when the
// model server in the cluster makes one.
func (r *run) waitLabel() string {
	if r.model.Host != nil {
		return "Starting the document store and connecting the model server"
	}
	return "Downloading the model and starting the model server"
}

// askLabel is the words of the last step, with the note for the model that will answer: a model on the
// accelerator loads on the first call; the small CPU model is slow.
func (r *run) askLabel() string {
	switch {
	case r.model.Host == nil:
		return "Asking the crew a question (a small CPU model can take a minute or two)"
	case r.in != nil && r.in.acc.Kind != accel.None && r.in.acc.Kind != "":
		return "Asking the crew a question (the first answer loads the model into the accelerator's memory, which can take a minute)"
	}
	return "Asking the crew a question (the first answer loads the model, which can take a minute)"
}

// replaceStaleRecord drops the record of an earlier cluster of this context's name once the new kind cluster exists.
// A new kind cluster is made only when kind lists none of that name (check refused otherwise), so such a record
// describes a cluster that is gone: an uninstall cut short, or a cluster deleted by hand. It would tie this install to
// the old cluster's fingerprint. It is replaced only after kind made the cluster, so a failed create leaves it as it was.
func (r *run) replaceStaleRecord() error {
	if err := r.rec.Forget(); err != nil {
		return err
	}
	rec, err := LoadRecord(RecordPath(r.in.D.StateDir, r.target.Context))
	if err != nil {
		return err
	}
	r.rec = rec
	return r.recordTarget()
}

// recordAndCreate writes the record before the first change and makes the kind cluster when asked. When a record of
// an earlier cluster of the name exists, it stays as it was until kind has made the new cluster, then it is replaced.
func (r *run) recordAndCreate(ctx context.Context) error {
	rec, err := LoadRecord(RecordPath(r.in.D.StateDir, r.target.Context))
	if err != nil {
		return err
	}
	r.rec = rec
	stale := r.target.New && rec.Exists()
	if !stale {
		if err := r.recordTarget(); err != nil {
			return err
		}
	}
	if r.target.New {
		if err := r.createKind(ctx); err != nil {
			return err
		}
	}
	if stale {
		return r.replaceStaleRecord()
	}
	return nil
}

// prepare records the install before the first change, makes the kind cluster when asked, and pins
// every later command to a private kubeconfig, so the user's own current context never changes.
func (r *run) prepare(ctx context.Context) error {
	d := r.in.D
	if err := r.recordAndCreate(ctx); err != nil {
		return err
	}
	path, err := d.Kube.Pin(r.target.Context, r.tmp)
	if err != nil {
		return err
	}
	r.kubectl = d.Run.WithKubeconfig(path)
	if r.cluster, err = d.Kube.Cluster("", path); err != nil {
		return err
	}
	r.noteExistingRegistry(ctx)
	if err := r.recordCluster(ctx); err != nil {
		return err
	}
	if err := r.resolveChart(ctx); err != nil {
		return err
	}
	return r.startWithCluster()
}

// recordCluster records the cluster's fingerprint, what the install creates in it, and the release.
func (r *run) recordCluster(ctx context.Context) error {
	if err := r.recordFingerprint(ctx); err != nil {
		return err
	}
	if err := r.recordWhatItCreates(ctx); err != nil {
		return err
	}
	return r.recordRelease()
}

// startWithCluster starts the model server's downloads with a new kind cluster, which pulls images in parallel.
func (r *run) startWithCluster() error {
	if !r.target.New && !r.madeByKmoot() {
		return nil
	}
	return r.startModelServer()
}

// startAfterKubemoot starts them on a cluster kmoot did not make, which pulls images one at a time (the kubelet's
// default): the model server's large image waits behind the images of the bus, the document store and Kubemoot.
func (r *run) startAfterKubemoot() error {
	if r.target.New || r.madeByKmoot() {
		return nil
	}
	return r.startModelServer()
}

// recordRelease records the Kubemoot version and each opt-in in effect, so the record says what was not verified.
func (r *run) recordRelease() error {
	if r.res.Version != "" {
		if err := r.rec.SetOnce(keyVersion, r.res.Version); err != nil {
			return err
		}
	}
	for _, name := range r.in.O.OptIns() {
		if err := r.rec.Add(keyOptIn, name); err != nil {
			return err
		}
	}
	return r.recordTools()
}

// createKind makes the cluster. kind makes its context the current one in the user's kubeconfig, so the
// current context is put back afterwards: the install never changes it.
func (r *run) createKind(ctx context.Context) error {
	d := r.in.D
	_, previous, _ := d.ContextNames()
	args, err := r.kindCreateArgs(ctx)
	if err != nil {
		return err
	}
	if _, err := d.Run.Run(ctx, "", toolKind, args...); err != nil {
		return err
	}
	r.offerResume()
	if r.in.O.needsNodeRegistry() {
		if err := r.writeNodeRegistry(ctx); err != nil {
			return err
		}
	}
	if previous == "" {
		return nil
	}
	_, err = d.Run.Run(ctx, "", toolKubectl, "config", "use-context", previous)
	return err
}

func (r *run) recordTarget() error {
	if r.target.New {
		// the name first: a record that says "created" always names the cluster
		if err := r.rec.SetOnce(keyKindName, r.target.KindName); err != nil {
			return err
		}
	}
	if err := r.rec.SetOnce(keyContext, r.target.Context); err != nil {
		return err
	}
	if err := r.rec.SetOnce(keyClusterCreated, strconv.FormatBool(r.target.New)); err != nil {
		return err
	}
	if !r.target.New {
		r.offerResume()
	}
	return r.recordAnswers()
}

// recordAnswers keeps the answers this install was given, so a rerun after a stop asks nothing again: the kind of
// model server, the address of a host server and the model.
func (r *run) recordAnswers() error {
	answers := [][2]string{{keyAnswerServer, "cpu"}}
	if r.model.Host != nil {
		answers = [][2]string{{keyAnswerServer, "host"}}
		if endpoint, ok := recordableEndpoint(r.model.Host.URL); ok {
			answers = append(answers, [2]string{keyAnswerEndpoint, endpoint})
		}
	}
	if name := cmp.Or(r.model.Pick.Base, r.model.Pick.Primary()); name != "" && validModelName(name) {
		answers = append(answers, [2]string{keyAnswerModel, name})
	}
	// This run's answers replace an earlier run's, and an old "finished" stamp goes: a new install is not finished.
	answers = append(answers, [2]string{keyAnswerMode, cmp.Or(r.mode, ModeDemo)})
	return r.rec.Replace([]string{keyAnswerServer, keyAnswerEndpoint, keyAnswerModel, keyAnswerMode, keyFinished}, answers)
}

// recordableEndpoint reduces a model server's address to scheme://host:port. An address that carries a user name or
// password, a query or a fragment, or that does not parse as http(s) with a host, is not recorded at all: the
// record is a file on disk, and a secret never goes in it. The install goes on without the address.
func recordableEndpoint(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(raw, "@") {
		return "", false
	}
	return u.Scheme + "://" + u.Host, true
}

// offerResume lets a failure screen say how to go on into the cluster the install recorded: a rerun into the same
// context keeps what the nodes already hold, so images are not fetched again.
func (r *run) offerResume() {
	ctxArg := selfcmd.Arg(r.target.Context, runtime.GOOS)
	r.in.UI.Resume = r.in.D.Self() + " install --context " + ctxArg + " --rerun"
	r.in.UI.Remove = r.in.D.Self() + " uninstall --context " + ctxArg
}

func (r *run) recordFingerprint(ctx context.Context) error {
	uid, server, err := r.cluster.Fingerprint(ctx)
	if err != nil {
		return clierr.New("cannot read the cluster's fingerprint (namespace kube-system)", "Check the cluster answers.", err)
	}
	if err := r.rec.SetOnce(keyFingerprintUID, uid); err != nil {
		return err
	}
	return r.rec.SetOnce(keyFingerprintSrv, server)
}

// recordWhatItCreates writes, before the first object exists, what this install will create: only the
// namespaces and releases that are not there already, so the uninstall never removes a user's own.
func (r *run) recordWhatItCreates(ctx context.Context) error {
	if err := r.recordMissing(ctx); err != nil {
		return err
	}
	var fixed [][2]string
	if r.mootIsOurs(ctx) {
		fixed = append(fixed, [2]string{keyMoot, crewName})
	}
	if r.model.Host == nil {
		fixed = append(fixed, [2]string{keyManifest, ollamaManifest})
	}
	fixed = append(fixed, r.modelRecords()...)
	for _, kv := range fixed {
		if err := r.rec.Add(kv[0], kv[1]); err != nil {
			return err
		}
	}
	return r.recordClusterScoped(ctx)
}

// modelRecords are the record lines for the model file: the file, the objects it makes, and the models of
// an earlier file it replaces.
func (r *run) modelRecords() [][2]string {
	path := r.in.D.ModelFilePath()
	out := [][2]string{{keyModelFile, path}, {keyModelServer, serverName(r.model)}}
	for _, n := range modelObjectNames(r.model) {
		out = append(out, [2]string{keyModel, n})
	}
	if p := r.model.Pick; p.CopyCreate && !p.CopyExisted {
		out = append(out, [2]string{keyModelCopy, p.Primary()}, [2]string{keyModelCopyHost, r.model.Host.URL})
	}
	old, _ := existingModels(path)
	for _, m := range old {
		out = append(out, [2]string{keyModelReplaced, m})
	}
	return out
}

// mootIsOurs is true when this install makes the Moot: it is not there yet, or an earlier run recorded it.
func (r *run) mootIsOurs(ctx context.Context) bool {
	if r.rec.Has(keyMoot, crewName) {
		return true
	}
	return !exists(ctx, r.kubectl, toolKubectl, "get", "moot", crewName)
}

// recordClusterScoped records the cluster-scoped objects this install will create, and only those: a CRD
// group or the NATS trust Secret that exists before the install belongs to someone else, so the uninstall
// is never told to remove it.
func (r *run) recordClusterScoped(ctx context.Context) error {
	for _, group := range []string{crdGroup, cnpgCRDGroup} {
		there, err := r.cluster.HasCRDGroup(ctx, group)
		if err != nil {
			return err
		}
		if !there || r.rec.Has(keyCRDGroup, group) {
			if err := r.rec.Add(keyCRDGroup, group); err != nil {
				return err
			}
		}
	}
	if !secretExists(ctx, r.kubectl, operatorNS, "kubemoot-nats-trust") || r.rec.Has(keySecret, trustSecret) {
		return r.rec.Add(keySecret, trustSecret)
	}
	return nil
}

// recordMissing records the namespaces and Helm releases that do not exist yet.
func (r *run) recordMissing(ctx context.Context) error {
	namespaces := []string{operatorNS, natsNS, cnpgNS, crewNamespace}
	if r.model.Host == nil {
		namespaces = append(namespaces, ollamaNS)
	}
	for _, ns := range namespaces {
		if !namespaceExists(ctx, r.kubectl, ns) {
			if err := r.rec.Add(keyNamespace, ns); err != nil {
				return err
			}
		}
	}
	for _, rel := range []struct{ name, ns string }{{"nats", natsNS}, {"cnpg", cnpgNS}, {operatorRelease, operatorNS}} {
		if !releaseExists(ctx, r.kubectl, rel.name, rel.ns) {
			if err := r.rec.Add(keyRelease, rel.name+"/"+rel.ns); err != nil {
				return err
			}
		}
	}
	return nil
}

// resolveChart picks the operator chart and the one version every later command uses: --chart-version,
// else the newest final release the registry publishes.
func (r *run) resolveChart(ctx context.Context) error {
	r.chart = r.res.Chart
	r.version = r.res.Version
	if info, err := os.Stat(r.chart); err == nil && info.IsDir() {
		// A checkout carries the dashboard as a local subchart that must be built into charts/.
		return r.helm(ctx, "dependency", "build", r.chart)
	}
	if r.version != "" || !strings.HasPrefix(r.chart, "oci://") {
		return nil
	}
	out, err := r.kubectl.Run(ctx, "", toolHelm, append([]string{verbHelmShow, "chart", r.chart}, r.chartArgs()...)...)
	if err != nil {
		return fmt.Errorf("cannot read the published chart %s: %w", r.chart, err)
	}
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, "version:"); ok {
			r.version = strings.TrimSpace(v)
			return nil
		}
	}
	return fmt.Errorf("no version in the chart %s", r.chart)
}

// mark labels objects the install created, so an uninstall with no record can still tell them from a
// namesake of the user's.
func (r *run) mark(ctx context.Context, args ...string) error {
	_, err := r.kubectl.Run(ctx, "", toolKubectl, append(append([]string{"label"}, args...), createdByLabel, "--overwrite")...)
	return err
}

func (r *run) markNamespaces(ctx context.Context) error {
	for _, ns := range r.rec.All(keyNamespace) {
		if namespaceExists(ctx, r.kubectl, ns) {
			if err := r.mark(ctx, "namespace", ns); err != nil {
				return err
			}
		}
	}
	return nil
}

// markRelease labels a release's Helm secrets, only when the record says this install made the release: a
// release that was there before is the user's, and an uninstall with no record must never find it.
func (r *run) markRelease(ctx context.Context, name, ns string) error {
	if !r.rec.Has(keyRelease, name+"/"+ns) {
		return nil
	}
	return r.mark(ctx, "secrets", "-n", ns, "-l", "owner=helm,name="+name)
}

// manifest is one installer manifest, read when the release was resolved.
func (r *run) manifest(name string) string { return r.manifests[name] }

func (r *run) writeTmp(name, content string) (string, error) {
	path := filepath.Join(r.tmp, name)
	return path, os.WriteFile(path, []byte(content), 0o600)
}

// helm runs helm; a failure while a pod of the install is still pulling its image says so.
func (r *run) helm(ctx context.Context, args ...string) error {
	var err error
	if ns := helmNamespace(args); ns != "" && slices.Contains(args, "--wait") {
		err = r.withDetail(ctx, []string{ns}, r.in.O.readiness(), func(ctx context.Context) error {
			_, e := r.kubectl.Run(ctx, "", toolHelm, withoutClock(args)...)
			return e
		})
	} else {
		_, err = r.kubectl.Run(ctx, "", toolHelm, args...)
	}
	if err != nil {
		if note := r.notReadyNote(ctx); note != "" {
			return fmt.Errorf("%w.%s", err, note)
		}
	}
	return err
}

func (r *run) apply(ctx context.Context, manifest string, extra ...string) error {
	_, err := r.kubectl.Run(ctx, manifest, toolKubectl, append([]string{"apply", "-f", "-"}, extra...)...)
	return err
}

// retry runs fn up to three times, the way the shell fetch does: GitHub, which serves the NATS chart,
// now and then refuses a download with a transient error.
func (r *run) retry(fn func() error) error {
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		if err = fn(); err == nil {
			return nil
		}
		r.in.D.Sleep(time.Duration(attempt) * 10 * time.Second)
	}
	return err
}

func asYAML(v any) (string, error) {
	data, err := yaml.Marshal(v)
	return string(data), err
}

// debugf says a thing that matters only to someone debugging, when KMOOT_DEBUG asks for it.
func (in *Installer) debugf(format string, args ...any) {
	if clierr.Debug(os.Getenv) {
		in.UI.Printf("debug: "+format+"\n", args...)
	}
}
