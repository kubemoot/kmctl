package install

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// The pull secret and the paths of a registry set up for a --source that needs credentials or plain HTTP.
const (
	// secretTypeField is the field of a Secret that names its type.
	secretTypeField = "type"
	// verbCreate is the kind subcommand that makes a cluster.
	verbCreate = "create"
	// registrySecretName is the pull secret the install makes in the operator's namespace; the operator
	// copies it into each namespace it makes for a crew.
	registrySecretName = "kubemoot-registry-auth"
	// containerdCertsDir is where containerd looks for a host's hosts.toml (kind's documented pattern).
	containerdCertsDir = "/etc/containerd/certs.d"
	// dockerConfigSecretKey is the key of a kubernetes.io/dockerconfigjson Secret.
	dockerConfigSecretKey = ".dockerconfigjson"
	// dockerConfigSecretType is the type of that Secret.
	dockerConfigSecretType = "kubernetes.io/dockerconfigjson"
	// kindConfigFile is the kind cluster config the install writes into its private directory.
	kindConfigFile   = "kind-config.yaml"
	flagRegistryAuth = "--registry-auth "
	flagName         = "--name"
)

// hostRe is a registry host with an optional port: letters, digits, dots and dashes.
var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?(:[0-9]{1,5})?$`)

// ociSource is a --source address taken apart once: oci://HOST/PROJECT, or oci+http://HOST/PROJECT for plain HTTP.
type ociSource struct {
	oci   bool   // the address has an oci:// or oci+http:// scheme
	plain bool   // oci+http: the registry speaks plain HTTP
	rest  string // everything after the scheme: HOST/PROJECT
	host  string // HOST with its port, "" when malformed
	path  string // PROJECT, after the first slash
}

// parseSource takes a --source address apart; "" gives the zero value.
func parseSource(source string) ociSource {
	s := ociSource{rest: source}
	switch {
	case strings.HasPrefix(source, schemeOCIHTTP):
		s.oci, s.plain, s.rest = true, true, strings.TrimPrefix(source, schemeOCIHTTP)
	case strings.HasPrefix(source, "oci://"):
		s.oci, s.rest = true, strings.TrimPrefix(source, "oci://")
	}
	host, path, _ := strings.Cut(s.rest, "/")
	s.path = path
	if hostRe.MatchString(host) {
		s.host = host
	}
	return s
}

// scheme is the scheme the nodes use to reach the registry.
func (s ociSource) scheme() string {
	if s.plain {
		return "http"
	}
	return schemeHTTPS
}

// registryHost is the host (and port) of a --source address, or "" when there is none or it is malformed.
func registryHost(source string) string { return parseSource(source).host }

// registryScheme is the scheme the nodes use to reach the --source registry.
func (o Options) registryScheme() string { return parseSource(o.Source).scheme() }

// needsNodeRegistry is true when a new kind cluster's nodes must be told how to reach the registry: the
// registry is plain HTTP or has a certificate that is not trusted.
func (o Options) needsNodeRegistry() bool { return o.Source != "" && o.InsecureRegistry }

// dockerAuth is one entry of a Docker config.json "auths" map, kept whole.
type dockerAuth struct {
	Auth          string `json:"auth,omitempty"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	IdentityToken string `json:"identitytoken,omitempty"`
}

func (a dockerAuth) usable() bool {
	return a.Auth != "" || a.IdentityToken != "" || (a.Username != "" && a.Password != "")
}

// authKeys are the keys a Docker config may file a registry's credentials under.
func authKeys(host string) []string {
	return []string{host, "http://" + host, "https://" + host, "http://" + host + "/", "https://" + host + "/"}
}

// registryAuthJSON reads the Docker config file and returns a config holding only the entry for the
// source host, filed under the host name. It never puts what the file holds into an error.
func registryAuthJSON(readFile func(string) ([]byte, error), path, host string) ([]byte, error) {
	data, err := readFile(path)
	if err != nil {
		return nil, stop(flagRegistryAuth+path+" cannot be read. Nothing was changed.", "Give the path of a Docker config.json (a file `docker login` wrote) that the current user can read.")
	}
	var cfg struct {
		Auths map[string]dockerAuth `json:"auths"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, stop(flagRegistryAuth+path+" is not a Docker config.json (it is not valid JSON with an \"auths\" map). Nothing was changed.",
			"Give a file shaped like {\"auths\": {\""+host+"\": {\"auth\": \"BASE64 of user:password\"}}}.")
	}
	for _, key := range authKeys(host) {
		if entry, ok := cfg.Auths[key]; ok && entry.usable() {
			return json.Marshal(map[string]any{"auths": map[string]dockerAuth{host: entry}})
		}
	}
	return nil, stop(flagRegistryAuth+path+" has no credentials for "+host+" (the host of --source). Nothing was changed.",
		"Run `docker login "+host+"` against a config file of its own, or add an \"auths\" entry for "+host+" with an \"auth\" value; a credential helper (credsStore) is not read.")
}

// checkRegistryAuth refuses --registry-auth without --source, and a file that is missing, unreadable, not a
// Docker config or lacking an entry for the source host, before anything changes. It makes the path
// absolute, so Helm finds the file from any directory.
func (in *Installer) checkRegistryAuth() error {
	path := in.O.RegistryAuth
	if path == "" {
		return nil
	}
	host := registryHost(in.O.Source)
	if in.O.Source == "" {
		return stop("--registry-auth is valid only with --source. Nothing was changed.", "Pass --source oci://HOST/PROJECT (the registry the credentials are for), or leave out --registry-auth.")
	}
	if host == "" {
		return stop("--source "+in.O.Source+" has no registry host. Nothing was changed.", "Use oci://HOST/PROJECT.")
	}
	if _, err := registryAuthJSON(in.D.ReadFile, path, host); err != nil {
		return err
	}
	if abs, err := filepath.Abs(path); err == nil {
		in.O.RegistryAuth = abs
	}
	return nil
}

// registrySecret is the pull secret manifest for the source host, built from the auth file. The credentials
// go to kubectl on stdin and nowhere else.
func (r *run) registrySecret() (string, error) {
	cfg, err := registryAuthJSON(r.in.D.ReadFile, r.in.O.RegistryAuth, registryHost(r.in.O.Source))
	if err != nil {
		return "", err
	}
	return asYAML(map[string]any{
		fieldAPIVersion: "v1", "kind": "Secret", secretTypeField: dockerConfigSecretType,
		fieldMetadata: map[string]any{fieldName: registrySecretName, fieldNamespace: operatorNS},
		"data":        map[string]any{dockerConfigSecretKey: base64.StdEncoding.EncodeToString(cfg)},
	})
}

// pullSecret makes the registry pull secret in the operator's namespace, which must exist; the operator
// replicates it into each crew namespace. A run with no --registry-auth makes nothing.
func (r *run) pullSecret(ctx context.Context) error {
	if r.in.O.RegistryAuth == "" {
		return nil
	}
	manifest, err := r.registrySecret()
	if err != nil {
		return err
	}
	return r.apply(ctx, manifest)
}

// pullSecretArgs are the chart values that name the pull secret for the operator and the dashboard subchart.
func (o Options) pullSecretArgs() []string {
	if o.RegistryAuth == "" {
		return nil
	}
	return []string{"--set", "global.imagePullSecrets[0].name=" + registrySecretName, "--set", "imagePullSecrets[0].name=" + registrySecretName}
}

// kindBaseConfig is the kind cluster config every new cluster gets: the kubelet pulls images in parallel, so the
// model server's large image does not hold the small ones of the bus and the document store behind it.
const kindBaseConfig = "kind: Cluster\napiVersion: kind.x-k8s.io/v1alpha4\nkubeadmConfigPatches:\n- |\n  kind: KubeletConfiguration\n  serializeImagePulls: false\n"

// kindRegistryConfig is the kind cluster config that also makes containerd read hosts.toml files.
func kindRegistryConfig() string {
	return kindBaseConfig + "containerdConfigPatches:\n- |-\n" +
		"  [plugins.\"io.containerd.grpc.v1.cri\".registry]\n    config_path = \"" + containerdCertsDir + "\"\n"
}

// hostsToml is the containerd hosts.toml of the registry: pulls and resolves, and a certificate that is
// not checked when --insecure-registry says so (the token realm is HTTPS with a certificate nobody trusts).
func (o Options) hostsToml() string {
	base := o.registryScheme() + "://" + registryHost(o.Source)
	return fmt.Sprintf("server = %q\n\n[host.%q]\n  capabilities = [\"pull\", \"resolve\"]\n  skip_verify = %t\n", base, base, o.InsecureRegistry)
}

// hostsDir is the directory of the registry's hosts.toml on a node.
func (o Options) hostsDir() string { return containerdCertsDir + "/" + registryHost(o.Source) }

// writeNodeRegistry writes the registry's hosts.toml into every node of the new kind cluster.
func (r *run) writeNodeRegistry(ctx context.Context) error {
	out, err := r.in.D.Run.Run(ctx, "", toolKind, "get", "nodes", flagName, r.target.KindName)
	if err != nil {
		return err
	}
	nodes := strings.Fields(out)
	if len(nodes) == 0 {
		return fmt.Errorf("kind lists no nodes for the cluster %s", r.target.KindName)
	}
	o := r.in.O
	const script = `mkdir -p "$1" && cat > "$1/hosts.toml"`
	for _, node := range nodes {
		if _, err := r.in.D.Run.Run(ctx, o.hostsToml(), toolDocker, "exec", "-i", node, "sh", "-c", script, "sh", o.hostsDir()); err != nil {
			return err
		}
	}
	return nil
}

// kindCreateArgs are the arguments of `kind create cluster`: with a registry the nodes must reach, the
// config that turns on containerd's certs.d.
func (r *run) kindCreateArgs(ctx context.Context) ([]string, error) {
	args := []string{verbCreate, "cluster", flagName, r.target.KindName, "--wait", r.timeoutSeconds()}
	// The plan names the node image; passing it makes the plan true, whatever default the installed kind has.
	if image, ok := kindNodeImages[r.in.D.kindRelease(ctx)]; ok {
		args = append(args, "--image", image)
	}
	config := kindBaseConfig
	if r.in.O.needsNodeRegistry() {
		config = kindRegistryConfig()
	}
	path, err := r.writeTmp(kindConfigFile, config)
	if err != nil {
		return nil, err
	}
	return append(args, "--config", path), nil
}

// registryPlan says in plan lines what the registry options do on this target; it never names a secret.
func (o Options) registryPlan(t Target) []string {
	if o.Source == "" {
		return nil
	}
	host := registryHost(o.Source)
	var lines []string
	if o.RegistryAuth != "" {
		lines = append(lines, "It would read the registry credentials for "+host+" from "+o.RegistryAuth+" (never shown), give the file to Helm (--registry-config),",
			"and store them as the pull secret "+registrySecretName+" in the namespace "+operatorNS+"; the operator copies it into each crew namespace.")
	}
	if !o.needsNodeRegistry() {
		return lines
	}
	if t.New {
		return append(lines, "The new kind cluster would be made with containerd's certs.d enabled, and each node would get "+o.hostsDir()+"/hosts.toml:",
			"pull and resolve from "+o.registryScheme()+"://"+host+", TLS not verified.")
	}
	return append(lines, o.existingRegistryNote(t))
}

// existingRegistryNote is what a cluster kmoot did not make needs: its nodes must allow the registry.
func (o Options) existingRegistryNote(t Target) string {
	host := registryHost(o.Source)
	if isDockerDesktop(t.Context, false) {
		if note := o.dockerDesktopNote(); note != "" {
			return note
		}
		return "Docker Desktop: nothing to set up for " + host + "."
	}
	return "Warning: kmoot did not make " + t.Context + ", so it cannot set up its nodes: they must allow " + host + " (plain HTTP or an untrusted certificate) themselves."
}

// noteExistingRegistry puts the note about an existing cluster's registry on the step in progress.
func (r *run) noteExistingRegistry(ctx context.Context) {
	o := r.in.O
	if r.target.New {
		return
	}
	if r.madeByKmctl() {
		r.checkNodeRegistry(ctx)
		return
	}
	r.desktopNodes = r.dockerDesktop(ctx)
	if r.desktopNodes {
		if note := o.dockerDesktopNote(); note != "" {
			r.in.UI.Note(note)
		}
		return
	}
	if o.needsNodeRegistry() {
		r.in.UI.Note(o.existingRegistryNote(r.target))
	}
}

// dockerDesktop says the target is Docker Desktop's Kubernetes: its context name, or nodes named desktop-*.
func (r *run) dockerDesktop(ctx context.Context) bool {
	return desktopCluster(ctx, r.target.Context, r.cluster)
}

// desktopCluster says the context is Docker Desktop's Kubernetes: by its name, or because every node is named desktop-*.
func desktopCluster(ctx context.Context, contextName string, cluster Cluster) bool {
	if isDockerDesktop(contextName, false) {
		return true
	}
	if cluster == nil {
		return false
	}
	nodes, err := cluster.Nodes(ctx)
	if err != nil || len(nodes) == 0 {
		return false
	}
	for _, n := range nodes {
		if !strings.HasPrefix(n.Name, "desktop-") {
			return false
		}
	}
	return true
}

// dockerDesktopNote says that Docker Desktop's Kubernetes cannot download from a private --source registry: its nodes
// pull through Docker's registry mirror, which fails for such a registry even when Docker is logged in to it, and
// kmoot cannot change it. It is empty for a public registry (no credentials, verified TLS).
func (o Options) dockerDesktopNote() string {
	if !o.privateSource() {
		return ""
	}
	return o.dockerDesktopMessage() + " " + dockerDesktopHint
}

// dockerDesktopHint is what to do instead.
const dockerDesktopHint = "Install into a new kind cluster instead."

// dockerDesktopMessage is the sentence that says why the install cannot succeed on Docker Desktop's Kubernetes.
func (o Options) dockerDesktopMessage() string {
	return "Docker Desktop's Kubernetes cannot download images from " + registryHost(o.Source) +
		": its nodes pull through Docker's registry mirror, which kmoot cannot set up."
}

// certainFailure is the refusal for a plan that cannot succeed, nil for one that can: a warning of this kind stops
// the install at the plan, where a caution (the install may still work) only stays a row of it.
func (in *Installer) certainFailure(ctx context.Context, t Target, cluster Cluster) error {
	if t.New || !in.O.privateSource() || !desktopCluster(ctx, t.Context, cluster) {
		return nil
	}
	return stop(in.O.dockerDesktopMessage()+" Nothing was changed.", dockerDesktopHint)
}

// privateSource is true when the images come from a registry that needs credentials or is not verified.
func (o Options) privateSource() bool {
	return o.Source != "" && (o.RegistryAuth != "" || o.needsNodeRegistry())
}

// madeByKmctl says the target is a kind cluster this install's record names as made by kmoot (a rerun into it): its
// nodes are set up as a new one's, and the kubelet there pulls in parallel.
func (r *run) madeByKmctl() bool {
	return !r.target.New && r.rec != nil && r.rec.Get(keyClusterCreated) == recordTrue && r.rec.Get(keyKindName) != ""
}

// checkNodeRegistry makes sure the nodes of a cluster kmoot made still hold the registry's hosts.toml: it checks the
// file on each node and writes it where it is missing, never assuming.
func (r *run) checkNodeRegistry(ctx context.Context) {
	o := r.in.O
	if !o.needsNodeRegistry() {
		return
	}
	name := r.rec.Get(keyKindName)
	out, err := r.in.D.Run.Run(ctx, "", toolKind, "get", "nodes", flagName, name)
	if err != nil {
		r.in.UI.Note("Warning: kmoot could not list the nodes of " + r.target.Context + " to check that they allow " + registryHost(o.Source) + ".")
		return
	}
	const script = `mkdir -p "$1" && cat > "$1/hosts.toml"`
	for _, node := range strings.Fields(out) {
		if _, err := r.in.D.Run.Run(ctx, "", toolDocker, "exec", node, "test", "-f", o.hostsDir()+"/hosts.toml"); err == nil {
			continue
		}
		if _, err := r.in.D.Run.Run(ctx, o.hostsToml(), toolDocker, "exec", "-i", node, "sh", "-c", script, "sh", o.hostsDir()); err != nil {
			r.in.UI.Note("Warning: the node " + node + " does not allow " + registryHost(o.Source) + " and kmoot could not set it up.")
		}
	}
}

// schemeOCIHTTP is the source prefix of an OCI registry reached over plain HTTP.
const schemeOCIHTTP = "oci+http://"
