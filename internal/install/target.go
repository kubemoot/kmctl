package install

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/kubemoot/kmoot/internal/clierr"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// The Kubernetes version the install needs: CloudNativePG mounts pgvector as an image volume.
const (
	minKubeMajor = 1
	minKubeMinor = 35
)

// DefaultKindName is the name of the kind cluster the install makes.
const DefaultKindName = "kubemoot"

// Target is where the install goes: a new kind cluster, or an existing context.
type Target struct {
	New      bool
	Context  string // the existing context, or "kind-<name>" once the cluster is made
	KindName string
}

// The reasons a context is refused, as causes inside the refusal, so the menu can say them before a pick.
var (
	errUnreachable      = errors.New("the API server did not answer")
	errAlreadyInstalled = errors.New("kubemoot is already installed")
	errMissingFeatures  = errors.New("the cluster lacks what the install needs")
)

// installedError is errAlreadyInstalled with the version that was read from the cluster ("" when none could be).
type installedError struct{ version string }

func (e *installedError) Error() string { return errAlreadyInstalled.Error() }

// Is makes errors.Is(err, errAlreadyInstalled) true for it.
func (e *installedError) Is(target error) bool { return target == errAlreadyInstalled }

// stop is a refusal: nothing was changed, and the hint says what to do.
func stop(message, hint string) error { return clierr.New(message, hint, nil) }

// ContextNames reads the user's contexts.
func (d *Deps) ContextNames() (names []string, current string, err error) {
	return d.Kube.Contexts()
}

// hasContext reports whether name is one of names.
func hasContext(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// RefuseUnknownContext is the refusal for a --context the kubeconfig does not hold.
func RefuseUnknownContext(name string) error {
	return stop(fmt.Sprintf("no context named %s in your kubeconfig", name), "List yours with: kubectl config get-contexts")
}

// Preflight refuses a context that cannot take the install, naming why. It reads only: it changes
// nothing in the cluster. It returns the cluster it read, and the memory it measured.
func (d *Deps) Preflight(ctx context.Context, contextName string, mayRerun func(Cluster) error) (Cluster, MemoryReading, error) {
	return d.PreflightImage(ctx, contextName, mayRerun, func(context.Context) (string, string) { return "", notInARegistry })
}

// PreflightImage is Preflight for an install whose operator image image names ("" when not known), asked only when needed: the
// registry says whether an arm64-only cluster can run it.
func (d *Deps) PreflightImage(ctx context.Context, contextName string, mayRerun func(Cluster) error, image imageFn) (Cluster, MemoryReading, error) {
	var none MemoryReading
	cluster, err := d.Kube.Cluster(contextName, "")
	if err != nil {
		return nil, none, unreachable(contextName, err)
	}
	major, minor, err := cluster.ServerVersion(ctx)
	if err != nil {
		return nil, none, unreachable(contextName, err)
	}
	if err := d.refuseInstalled(ctx, cluster, contextName, mayRerun); err != nil {
		return nil, none, err
	}
	if missing := missingFeatures(ctx, cluster, major, minor); len(missing) > 0 {
		return nil, none, clierr.New(fmt.Sprintf("context %s is missing what the install needs:\n  - %s", contextName, strings.Join(missing, "\n  - ")),
			"Choose another context (--context), or let kmoot make a kind cluster (--new-kind).", errMissingFeatures)
	}
	if _, refuse := d.clusterArch(ctx, cluster, contextName); refuse && d.armRefused(ctx, image) {
		return nil, none, refuseARM("this cluster's nodes")
	}
	reading, err := CheckClusterMemory(ctx, cluster, BaseMemoryMiB)
	return cluster, reading, err
}

// errArm64 marks the refusal of a cluster whose nodes are arm64 only.
var errArm64 = errors.New("arm64 nodes")

func unreachable(contextName string, cause error) error {
	return clierr.New(fmt.Sprintf("context %s is unreachable: no answer from its API server", contextName),
		unreachableHint(contextName), fmt.Errorf("%w: %w", errUnreachable, cause))
}

// unreachableHint says what to do about a context that does not answer: a Docker-backed one usually needs
// Docker started.
func unreachableHint(contextName string) string {
	switch {
	case isDockerDesktop(contextName, false):
		return "Start Docker Desktop and turn on its Kubernetes (Settings, Kubernetes)."
	case strings.HasPrefix(contextName, "kind-"):
		return "Start Docker (Docker Desktop, or the Docker engine in WSL)."
	}
	return fmt.Sprintf("Check it with: kubectl --context %s version", contextName)
}

// refuseInstalled stops when Kubemoot is already in the cluster, unless this install recorded it and
// a rerun was asked for.
func (d *Deps) refuseInstalled(ctx context.Context, cluster Cluster, contextName string, mayRerun func(Cluster) error) error {
	crds, err := cluster.HasCRDGroup(ctx, crdGroup)
	if err != nil {
		return unreachable(contextName, err)
	}
	if !crds {
		crds = d.releaseRecorded(ctx, contextName)
	}
	if !crds {
		return nil
	}
	if mayRerun != nil {
		if err := mayRerun(cluster); err == nil {
			return nil
		}
	}
	return clierr.New(fmt.Sprintf("Kubemoot is already installed in context %s (its CRDs or the kubemoot-operator release exist). Nothing was changed.", contextName),
		fmt.Sprintf("To remove an install kmoot made: %s uninstall --context %s. To go on into one it recorded: --rerun.", d.Self(), contextName),
		&installedError{version: d.installedVersion(ctx, cluster, contextName)})
}

// helmReleaseType is the type of the Secret in which Helm records each revision of a release.
const helmReleaseType = "helm.sh/release.v1"

// releaseRecorded asks kubectl for the Secret Helm keeps for the kubemoot-operator release, so no helm program is
// needed. When kubectl cannot answer, the plan says so and the CRD check alone has decided.
func (d *Deps) releaseRecorded(ctx context.Context, contextName string) bool {
	out, err := d.Run.Run(ctx, "", toolKubectl, "--context", contextName, "get", "secret", "-n", operatorNS,
		"-l", "owner=helm,name="+operatorRelease, "--field-selector", "type="+helmReleaseType, "-o", "name")
	if err != nil {
		if d.Notice != nil {
			d.Notice("Installed", fmt.Sprintf("could not check for a %s release in context %s: %v", operatorRelease, contextName, err))
		}
		return false
	}
	return strings.TrimSpace(out) != ""
}

// gvrDeployment is how the operator Deployment is read when no Helm release names the version.
var gvrDeployment = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}

// operatorName is the Helm release and the Deployment of the operator.
const operatorName = operatorRelease

// installedVersion is the Kubemoot version in the cluster, read only: the kubemoot-operator release's chart
// version, else the operator Deployment's image tag. It is "" when neither can be read.
func (d *Deps) installedVersion(ctx context.Context, cluster Cluster, contextName string) string {
	if out, err := d.Run.Run(ctx, "", toolHelm, "--kube-context", contextName, "status", operatorName, "-n", operatorNS, "-o", "json"); err == nil {
		var rel struct {
			Chart struct {
				Metadata struct {
					Version string `json:"version"`
				} `json:"metadata"`
			} `json:"chart"`
		}
		if json.Unmarshal([]byte(out), &rel) == nil && strings.TrimSpace(rel.Chart.Metadata.Version) != "" {
			return strings.TrimSpace(rel.Chart.Metadata.Version)
		}
	}
	dep, err := cluster.Get(ctx, gvrDeployment, operatorNS, operatorName)
	if err != nil {
		return ""
	}
	containers, _, _ := unstructured.NestedSlice(dep.Object, "spec", "template", "spec", "containers")
	if len(containers) == 0 {
		return ""
	}
	first, _ := containers[0].(map[string]any)
	image, _ := first["image"].(string)
	return imageTag(image)
}

// imageTag is the tag of an image reference ("" for none or "latest"), ignoring a registry port and a digest.
func imageTag(image string) string {
	image, _, _ = strings.Cut(image, "@")
	slash := strings.LastIndex(image, "/")
	colon := strings.LastIndex(image, ":")
	if colon <= slash {
		return ""
	}
	if tag := image[colon+1:]; tag != "latest" {
		return tag
	}
	return ""
}

// missingFeatures names what an existing cluster lacks.
func missingFeatures(ctx context.Context, c Cluster, major, minor int) []string {
	var missing []string
	if major < minKubeMajor || (major == minKubeMajor && minor < minKubeMinor) {
		missing = append(missing, fmt.Sprintf("Kubernetes %d.%d or later (the cluster runs %d.%d; CloudNativePG mounts pgvector as an image volume)", minKubeMajor, minKubeMinor, major, minor))
	}
	if ok, err := c.HasDefaultStorageClass(ctx); err != nil || !ok {
		missing = append(missing, "a default StorageClass (NATS, the vector store and the in-cluster Ollama keep their data on PersistentVolumeClaims)")
	}
	for _, need := range []struct{ group, resource string }{
		{"apiextensions.k8s.io", "customresourcedefinitions"}, {"", "namespaces"},
		{"rbac.authorization.k8s.io", "clusterroles"}, {"rbac.authorization.k8s.io", "clusterrolebindings"},
	} {
		if ok, err := c.CanCreate(ctx, need.group, need.resource); err != nil || !ok {
			missing = append(missing, fmt.Sprintf("permission to create %s (the install creates CRDs, namespaces and the operator's cluster roles)", need.resource))
		}
	}
	return missing
}

// CheckFingerprint refuses unless the live cluster is the one the record was made against.
func CheckFingerprint(ctx context.Context, rec *Record, c Cluster) error {
	wantUID, wantServer := rec.Get(keyFingerprintUID), rec.Get(keyFingerprintSrv)
	if wantUID == "" || wantServer == "" {
		return stop(fmt.Sprintf("the record %s has no cluster fingerprint, so it cannot be tied to this cluster. Nothing was changed.", rec.Path), "Delete the record if it is stale.")
	}
	uid, server, err := c.Fingerprint(ctx)
	if err != nil {
		return stop("cannot read the live cluster's fingerprint (namespace kube-system). Nothing was changed.", "Check that the context answers: kubectl get namespace kube-system")
	}
	if uid != wantUID || server != wantServer {
		return stop(fmt.Sprintf("this is not the cluster kmoot installed into. Recorded: uid %s, server %s. Live: uid %s, server %s. Nothing was changed.", wantUID, wantServer, uid, server),
			"A context name now points at another cluster; check your kubeconfig.")
	}
	return nil
}
