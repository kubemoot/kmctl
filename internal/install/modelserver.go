package install

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// sizeWords says a size the way the plan does: "3.8 GB", or "274 MB" under 1 GB.
func sizeWords(gb float64) string {
	if gb < 1 {
		return fmt.Sprintf("%d MB", int(math.Round(gb*1024)))
	}
	return trimFloat(gb) + " GB"
}

// downloadsRow is the plan's Downloads row: what comes over the network, and how long that takes on a fast
// connection. It is empty when nothing is downloaded. A size the installer files do not give is said as "size not
// known", never as 0, and then no total is given.
func (in *Installer) downloadsRow(m ModelChoice) string {
	parts, total, unknown := in.downloadParts(m)
	switch {
	case len(parts) == 0:
		return ""
	case unknown:
		return strings.Join(parts, ", ") + "; a few minutes on a fast connection"
	}
	return fmt.Sprintf("about %s (%s); a few minutes on a fast connection", sizeWords(total), strings.Join(parts, ", "))
}

// Phases of the background download, in the words the live detail uses.
const (
	phaseImage = iota
	phaseEmbedding
	phaseModel
)

// downloadJob is the CPU model server's downloads, started as soon as the cluster exists so that they run while
// the bus, the document store and Kubemoot install: the image (the node pulls it when the Deployment is made),
// then the embedding model and the chat model once the server answers.
type downloadJob struct {
	done  chan struct{} // closed when the job ends; err is read after that
	err   error
	mu    sync.Mutex
	phase int
}

func (j *downloadJob) setPhase(p int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.phase = p
}

func (j *downloadJob) current() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.phase
}

// ollamaPodLabels are the labels of the model server's pods in the release's ollama.yaml (its Deployment selector).
var ollamaPodLabels = map[string]string{"app.kubernetes.io/name": ollamaContainerName}

// startModelServer makes the CPU model server's Deployment and starts the downloads in the background. A model
// server on the host has none of this. Every wait in it is on the cluster's state.
func (r *run) startModelServer() error {
	if r.model.Host != nil {
		return nil
	}
	if err := r.apply(r.runCtx, ollamaWithContext(r.manifest("ollama.yaml"))); err != nil {
		return err
	}
	job := &downloadJob{done: make(chan struct{})}
	r.job = job
	go func() {
		defer close(job.done)
		job.err = r.fetchModels(r.runCtx, job)
	}()
	return nil
}

// fetchModels waits for the model server to roll out (its image downloaded and started), then downloads the
// embedding model and the chat model into it, so the operator finds them there.
func (r *run) fetchModels(ctx context.Context, job *downloadJob) error {
	if err := r.rollout(ctx, ollamaNS, true, ollamaPodLabels, "deployment/ollama"); err != nil {
		return err
	}
	if r.in.embed != "" {
		job.setPhase(phaseEmbedding)
		if err := r.pullInCluster(ctx, r.in.embed); err != nil {
			return err
		}
	}
	if name := r.model.Pick.Primary(); name != "" {
		job.setPhase(phaseModel)
		return r.pullInCluster(ctx, name)
	}
	return nil
}

// downloadLabel is the words of the step that waits for the model server's downloads.
func (r *run) downloadLabel() string {
	if gb := r.in.cpu.imageGB(); gb > 0 {
		return "Downloading the model server (about " + sizeWords(gb) + ")"
	}
	return "Downloading the model server"
}

// jobDetail is the live detail of the background download: a pod's problem when there is one, else what is
// being downloaded.
func (r *run) jobDetail(ctx context.Context) string {
	if d := r.podDetail(ctx, ollamaNS); d != "" {
		return d
	}
	received := r.receivedWords()
	if received != "" {
		received = " " + received
	}
	switch r.job.current() {
	case phaseEmbedding:
		return "downloading the embedding model " + r.in.embed + received
	case phaseModel:
		return "downloading " + r.model.Pick.Primary() + received
	}
	what := r.imageWords()
	if received != "" {
		return "pulling " + what + received
	}
	size := ""
	if gb := r.in.cpu.imageGB(); gb > 0 {
		size = "about " + sizeWords(gb) + ", "
	}
	return "pulling " + what + " (" + size + "this takes a few minutes)"
}

// imageWords names the model server image the wait is for: "the ollama/ollama image", or "the model server image"
// when the installer files do not say.
func (r *run) imageWords() string {
	if repo := imageRepo(r.in.cpu.Image); repo != "" {
		return "the " + repo + " image"
	}
	return "the model server image"
}

// downloadModelServer waits for what is left of the background downloads; often they are done already. It ends
// on the job's own end, and stops early when an image cannot be pulled or the models volume cannot be provisioned.
func (r *run) downloadModelServer(ctx context.Context) error {
	if r.job == nil {
		return nil
	}
	since, claimSince := map[string]time.Time{}, map[string]time.Time{}
	tick := time.NewTicker(detailEvery)
	defer tick.Stop()
	for {
		select {
		case <-r.job.done:
			r.in.UI.Detail("")
			return r.job.err
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			// the node's byte counter shows in every download wait, and a download that stopped ends this one
			r.sample(ctx)
			if _, err := r.downloadProgress(ctx, []string{ollamaNS}, ollamaPodLabels, time.Time{}, 0); err != nil {
				return err
			}
			r.in.UI.Detail(r.jobDetail(ctx))
			if err := r.checkPullStuck(ctx, []string{ollamaNS}, since); err != nil {
				return err
			}
			if err := r.checkClaimStuck(ctx, claimSince); err != nil {
				return err
			}
		}
	}
}

// liveDetail is the pods' live detail of a step, with a word on the background download while it runs, so a long
// step is not a mystery.
func (r *run) liveDetail(ctx context.Context, namespaces ...string) string {
	detail := r.podDetail(ctx, namespaces...)
	if r.job == nil {
		return detail
	}
	select {
	case <-r.job.done:
		return detail
	default:
	}
	note := "the model server downloads in the background"
	if gb := r.in.cpu.imageGB(); gb > 0 {
		note += " (" + sizeWords(gb) + ")"
	}
	if r.in.UI != nil && r.in.UI.Plain {
		// plain output is a log: the note is said once, when the job starts, and never as a line of its own
		if r.noted {
			return detail
		}
		r.noted = true
		if detail == "" {
			return ""
		}
	}
	if detail == "" {
		return note
	}
	return detail + "; " + note
}

// backgroundRunning is true while the background download has not ended.
func (r *run) backgroundRunning() bool {
	if r.job == nil {
		return false
	}
	select {
	case <-r.job.done:
		return false
	default:
		return true
	}
}

// downloadParts are the downloads of the install, each with its words and its size in GB, and their total.
func (in *Installer) downloadParts(m ModelChoice) (parts []string, total float64, unknown bool) {
	add := func(what string, gb float64) {
		parts = append(parts, what+" "+sizeOrUnknown(gb))
		total += gb
		unknown = unknown || gb <= 0
	}
	if m.Host == nil {
		add("the model server", in.cpu.imageGB())
	}
	switch {
	case m.Pick.Known != nil && (m.Host == nil || m.Pick.Pull):
		add("the model", m.Pick.Known.SizeGB)
	case m.Host == nil:
		add("the model", in.cpu.modelGB(m.Pick.Primary()))
	}
	if in.embed != "" && (m.Host == nil || embeddingMissing(m, in.embed)) {
		add("embeddings", in.cpu.modelGB(in.embed))
	}
	return parts, total, unknown
}

// backgroundFailed is the error of the background download once it has ended in failure; nil while it runs, after
// it succeeded, and when there is none. Every wait asks, so a failed download stops the install at the step that
// is running, not only at the one that waits for it.
func (r *run) backgroundFailed() error {
	if r.job == nil {
		return nil
	}
	select {
	case <-r.job.done:
		return r.job.err
	default:
		return nil
	}
}

// teardownWait bounds the wait for the background job to notice it was cancelled: it is a safety net, the job ends
// as soon as its running command returns.
var teardownWait = 10 * time.Second

// stopBackground cancels the install's context and waits for the background job to end, so that no command it started
// is still running while the install tears down.
func (r *run) stopBackground(stop context.CancelFunc) {
	stop()
	if r.job == nil {
		return
	}
	select {
	case <-r.job.done:
	case <-time.After(teardownWait):
	}
}
