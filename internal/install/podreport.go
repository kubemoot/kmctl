package install

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// issuesURL is where a problem in Kubemoot itself is reported.
const issuesURL = "https://github.com/kubemoot/kubemoot/issues"

// problemKind is what keeps a pod from being Ready, in the terms the person can act on.
type problemKind int

const (
	probStarting problemKind = iota // nothing telling: the pod is on its way
	probPulling                     // its image is still downloading
	probPullFail                    // its image cannot be downloaded: ImagePullBackOff, ErrImagePull
	probNoRoom                      // no node can take it: Unschedulable
	probCrash                       // CrashLoopBackOff, or a container that cannot be configured
	probMissing                     // a Secret or ConfigMap it mounts is not there
)

// The waiting reasons the install tells apart, each set named once: an image that cannot be had, and a container that
// cannot be made or keeps crashing.
const (
	reasonErrImagePull     = "ErrImagePull"
	reasonImagePullBackOff = "ImagePullBackOff"
	reasonInvalidImage     = "InvalidImageName"
	reasonCrashLoop        = "CrashLoopBackOff"
	reasonConfigError      = "CreateContainerConfigError"
)

var (
	pullFailReasons = []string{reasonErrImagePull, reasonImagePullBackOff, reasonInvalidImage}
	crashReasons    = []string{reasonCrashLoop, reasonConfigError}
)

// missingRe finds the Secret or ConfigMap a FailedMount event says is not there.
var missingRe = regexp.MustCompile(`(?i)(secret|configmap) "([^"]+)" not found`)

// podProblem is a pod of the install that is not Ready, with what keeps it so.
type podProblem struct {
	ns, name string
	kind     problemKind
	image    string
	backoff  bool   // an image that cannot be downloaded is in back-off
	detail   string // the missing object ("Secret x"), or the event's words for a pod with no room
	age      time.Duration
	reason   string // the waiting reason of its container, or the scheduler's for a pod with no room
}

// classify says why a pod that is not Ready is not.
func classify(pod *unstructured.Unstructured, events []unstructured.Unstructured) (kind problemKind, image, detail string) {
	waiting, image := waitingReason(pod)
	warning := latestWarning(events, pod.GetName())
	phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase")
	switch {
	case slices.Contains(pullFailReasons, waiting):
		return probPullFail, image, warning
	case phase == "Pending" && scheduleFailure(pod) != "":
		return probNoRoom, image, warning
	case slices.Contains(crashReasons, waiting):
		return probCrash, image, waiting
	}
	if m := missingRe.FindStringSubmatch(warning); m != nil {
		return probMissing, image, strings.ToUpper(m[1][:1]) + strings.ToLower(m[1][1:]) + " " + m[2]
	}
	if waiting == "ContainerCreating" || waiting == reasonPodInit {
		return probPulling, image, ""
	}
	return probStarting, image, ""
}

// notReady lists the pods of the namespaces that are not Ready (a finished pod is not waited for), each with
// its problem, and counts the pods that are waited for.
func (r *run) notReady(ctx context.Context, namespaces ...string) (problems []podProblem, total int) {
	return r.notReadyIn(ctx, nil, namespaces...)
}

// notReadyIn is notReady for the pods with the labels of selector (every pod when it has none).
func (r *run) notReadyIn(ctx context.Context, selector map[string]string, namespaces ...string) (problems []podProblem, total int) {
	scope := podWatch{selector: selector}
	if r.cluster == nil {
		return nil, 0
	}
	for _, ns := range namespaces {
		pods, err := r.cluster.List(ctx, gvrPod, ns)
		if err != nil {
			continue
		}
		events, _ := r.cluster.List(ctx, gvrEvent, ns)
		for i := range pods {
			if phase, _, _ := unstructured.NestedString(pods[i].Object, "status", "phase"); phase == "Succeeded" || !scope.owns(&pods[i]) {
				continue // a finished pod is not waited for, nor one of another workload
			}
			total++
			if podReady(&pods[i]) {
				continue
			}
			problems = append(problems, r.problemOf(&pods[i], events))
		}
	}
	return problems, total
}

// problemOf is the problem of one pod that is not Ready.
func (r *run) problemOf(pod *unstructured.Unstructured, events []unstructured.Unstructured) podProblem {
	p := podProblem{ns: pod.GetNamespace(), name: pod.GetName(), age: r.in.D.Now().Sub(pod.GetCreationTimestamp().Time)}
	p.kind, p.image, p.detail = classify(pod, events)
	p.reason, _ = waitingReason(pod)
	p.backoff = p.reason == reasonImagePullBackOff || p.reason == reasonErrImagePull
	if p.kind == probNoRoom {
		p.reason = scheduleFailure(pod)
	}
	return p
}

// subjectOf is what the person calls the pods of these namespaces.
func subjectOf(namespaces []string) string {
	if len(namespaces) != 1 {
		return productName
	}
	switch namespaces[0] {
	case natsNS:
		return "NATS"
	case cnpgNS:
		return "the document store"
	case ollamaNS:
		return "the model server"
	case crewNamespace:
		return "the crew"
	}
	return productName
}

// firstOf is the first problem of a kind, and whether there is one.
func firstOf(problems []podProblem, kind problemKind) (podProblem, bool) {
	for _, p := range problems {
		if p.kind == kind {
			return p, true
		}
	}
	return podProblem{}, false
}

// podDetail is the live line of a wait, in the person's terms and with no internal names: what is going on
// ("downloading Kubemoot images (2 of 5)", "starting Kubemoot (3 of 5 ready)"). A problem that does not heal by
// waiting (an image that cannot be downloaded, no room on the cluster) shows at once; every other cause shows
// only in the report at a timeout. It is empty when there is nothing to say.
func (r *run) podDetail(ctx context.Context, namespaces ...string) string {
	problems, total := r.notReady(ctx, namespaces...)
	if len(problems) == 0 {
		return r.crDetail(ctx, namespaces...)
	}
	subject := subjectOf(namespaces)
	if p, ok := firstOf(problems, probPullFail); ok {
		return "Can't download images from " + imageHost(p.image)
	}
	if _, ok := firstOf(problems, probNoRoom); ok {
		return "waiting for room on the cluster"
	}
	pulling := 0
	for _, p := range problems {
		if p.kind == probPulling {
			pulling++
		}
	}
	if pulling > 0 {
		if r.rx != nil {
			if bytes, _ := r.rx.soFar(); bytes > 0 {
				return r.pullingWords(problems)
			}
		}
		return fmt.Sprintf("downloading %s images (%d of %d)", subject, total-pulling, total)
	}
	return fmt.Sprintf("starting %s (%d of %d ready)", subject, total-len(problems), total)
}

// crDetail is the live line when every pod is ready and an EmbeddingModel is not: "waiting for the embedding
// model".
func (r *run) crDetail(ctx context.Context, namespaces ...string) string {
	if len(r.embeddingsNotReady(ctx, namespaces...)) > 0 {
		return "waiting for the embedding model"
	}
	return ""
}

// embeddingProblem is an EmbeddingModel whose Ready condition is False.
type embeddingProblem struct{ name, model, reason string }

// embeddingsNotReady lists the EmbeddingModels of the namespaces that are not Ready.
func (r *run) embeddingsNotReady(ctx context.Context, namespaces ...string) []embeddingProblem {
	if r.cluster == nil {
		return nil
	}
	var out []embeddingProblem
	for _, ns := range namespaces {
		objs, err := r.cluster.List(ctx, gvrEmbeddingModel, ns)
		if err != nil {
			continue
		}
		for i := range objs {
			conds, _, _ := unstructured.NestedSlice(objs[i].Object, "status", "conditions")
			for _, c := range conds {
				if m, ok := c.(map[string]any); ok && m["type"] == condReady && m["status"] == "False" {
					reason, _ := m["reason"].(string)
					model, _, _ := unstructured.NestedString(objs[i].Object, "spec", "model")
					out = append(out, embeddingProblem{name: objs[i].GetName(), model: model, reason: reason})
				}
			}
		}
	}
	return out
}

// pullingNote says which images are still downloading and for how long, and what to do; it is empty when none is.
func (r *run) pullingNote(ctx context.Context) string {
	problems, _ := r.notReady(ctx, installNamespaces...)
	var lines []string
	for _, p := range problems {
		if p.kind == probPulling {
			lines = append(lines, fmt.Sprintf("%s is still downloading after %s", shortImage(p.image), clock(p.age)))
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return " " + strings.Join(lines, "; ") + ". Check your network, or rerun with a longer --readiness-timeout."
}

// notReadyNote is the report of a wait that ran out of time: for each cause, what it is and what the person
// does. Internal names (pods, Secrets) appear only where the problem is Kubemoot's, under "Details for a bug
// report:".
func (r *run) notReadyNote(ctx context.Context) string {
	problems, _ := r.notReady(ctx, installNamespaces...)
	note := r.pullingNote(ctx)
	if p, ok := firstOf(problems, probPullFail); ok {
		note += " Can't download images from " + imageHost(p.image) + ". " + r.pullAction(p.image)
	}
	if p, ok := firstOf(problems, probNoRoom); ok {
		note += r.noRoomNote(p)
	}
	note += r.bugNote(problems)
	return note + r.embeddingNote(ctx)
}

// noRoomNote says the cluster has no room, with the shortfall the cluster reports.
func (r *run) noRoomNote(p podProblem) string {
	need := "The cluster needs more memory or CPU."
	if isDockerDesktop(r.target.Context, r.desktopNodes) {
		need = "Docker Desktop needs more memory or CPU (Settings, Resources)."
	}
	if p.detail != "" {
		need += " The cluster says: " + p.detail
		if !strings.HasSuffix(p.detail, ".") {
			need += "."
		}
	}
	return " " + need
}

// bugNote is the report for pods that crash or lack a Secret or ConfigMap at the timeout: Kubemoot's fault, with
// the command that shows the log and where to report it.
func (r *run) bugNote(problems []podProblem) string {
	var details []string
	var first *podProblem
	for i, p := range problems {
		if p.kind == probCrash || p.kind == probMissing {
			details = append(details, fmt.Sprintf("pod %s/%s: %s", p.ns, p.name, p.detail))
			if first == nil {
				first = &problems[i]
			}
		}
	}
	if first == nil {
		return ""
	}
	return fmt.Sprintf(" Kubemoot did not start; this is a problem in Kubemoot, not in your setup. See its log with: kubectl --context %s logs %s -n %s --all-containers, and report it at %s. Details for a bug report: %s.",
		r.target.Context, first.name, first.ns, issuesURL, strings.Join(details, "; "))
}

// embeddingNote is the report for an EmbeddingModel that has no server: the model and how to pull it.
func (r *run) embeddingNote(ctx context.Context) string {
	var out string
	for _, e := range r.embeddingsNotReady(ctx, operatorNS) {
		if e.reason == "NoServer" && e.model != "" {
			out += fmt.Sprintf(" No model server has the embedding model %s: pull it on your model server (ollama pull %s).", e.model, e.model)
		}
	}
	return out
}

// imageHost is the registry an image comes from: "harbor.example.com" in "harbor.example.com/kubemoot/x:1".
func imageHost(image string) string {
	host, rest, found := strings.Cut(image, "/")
	if !found || (!strings.ContainsAny(host, ".:") && host != "localhost") {
		_ = rest
		return "the registry"
	}
	return host
}

// pullAction says what to do about an image that cannot be downloaded. Docker Desktop's nodes pull through its
// registry mirror, which uses Docker's own login, so the action there is docker login: with --registry-auth, the
// exact command, on a paragraph of its own and indented.
func (r *run) pullAction(image string) string {
	host := imageHost(image)
	if isDockerDesktop(r.target.Context, r.desktopNodes) {
		if note := r.in.O.dockerDesktopNote(); note != "" && host == registryHost(r.in.O.Source) {
			return note
		}
	}
	return "Check access to " + host + " and the --registry-auth credentials."
}

// pullStuck is the error of a pod whose image cannot be downloaded and keeps failing: back-off seen on two polls
// running, with the cluster's own words. It is nil while the pull may still heal.
type pullStuck struct{ host, action, said, pod, reason string }

func (e *pullStuck) Error() string {
	msg := "Can't download images from " + e.host + "."
	if e.pod != "" {
		msg += " The pod " + e.pod + " is in " + e.reason + "."
	}
	msg += "\n" + e.action
	if e.said != "" {
		msg += "\nThe cluster said: " + tail(e.said, 300)
	}
	return msg
}

// pullStuckAfter is how long an image must keep failing to download, in back-off, before a wait gives up on it: long
// enough for a registry that is being fixed (a login made in another window) to heal.
var pullStuckAfter = time.Minute

// checkPullStuck remembers since when each pod has been in back-off to pull an image; once one has been for
// pullStuckAfter, it returns the error to stop with.
func (r *run) checkPullStuck(ctx context.Context, namespaces []string, since map[string]time.Time) error {
	problems, _ := r.notReady(ctx, namespaces...)
	now := r.in.D.Now()
	current := map[string]bool{}
	for _, p := range problems {
		if p.kind != probPullFail || !p.backoff {
			continue
		}
		key := p.ns + "/" + p.name + "|" + p.image
		current[key] = true
		if _, ok := since[key]; !ok {
			since[key] = now
		}
		if now.Sub(since[key]) >= pullStuckAfter {
			return &pullStuck{host: imageHost(p.image), action: r.pullAction(p.image), said: p.detail, pod: p.ns + "/" + p.name, reason: p.reason}
		}
	}
	for k := range since {
		if !current[k] {
			delete(since, k)
		}
	}
	return nil
}
