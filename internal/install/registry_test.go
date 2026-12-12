package install

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

const (
	testRegistryHost   = "harbor.test"
	testRegistrySource = "oci+http://harbor.test/kubemoot"
	testSecretToken    = "s3cr3t-token-value"
)

// authFile writes a Docker config with the given auths JSON and returns its path.
func authFile(t *testing.T, content string) string {
	t.Helper()
	return writeFile(t, filepath.Join(t.TempDir(), "config.json"), content)
}

func goodAuth(t *testing.T) string {
	t.Helper()
	token := base64.StdEncoding.EncodeToString([]byte("robot$pull:" + testSecretToken))
	return authFile(t, `{"auths":{"`+testRegistryHost+`":{"auth":"`+token+`"},"other.test":{"auth":"b3RoZXI="}}}`)
}

func registryOptions(t *testing.T, mod func(*Options)) Options {
	t.Helper()
	abs, _ := filepath.Abs("testdata/manifests")
	o := Options{Version: "0.98.0-rc.5", Source: testRegistrySource, InsecureRegistry: true, RegistryAuth: goodAuth(t), Manifests: abs}
	if mod != nil {
		mod(&o)
	}
	return o
}

func TestRegistryAuthFlagValidation(t *testing.T) {
	rows := []struct {
		name string
		mod  func(*Options)
		want string
	}{
		{"auth without source", func(o *Options) { o.Source, o.InsecureRegistry, o.Version = "", false, "" }, "valid only with --source"},
		{"missing file", func(o *Options) { o.RegistryAuth = filepath.Join(t.TempDir(), "gone.json") }, "cannot be read"},
		{"directory", func(o *Options) { o.RegistryAuth = t.TempDir() }, "cannot be read"},
		{"not json", func(o *Options) { o.RegistryAuth = authFile(t, "not json at all") }, "not a Docker config.json"},
		{"no entry for the host", func(o *Options) { o.RegistryAuth = authFile(t, `{"auths":{"other.test":{"auth":"eA=="}}}`) }, "no credentials for " + testRegistryHost},
		{"entry without a credential", func(o *Options) { o.RegistryAuth = authFile(t, `{"auths":{"harbor.test":{}}}`) }, "no credentials for"},
		{"credential helper only", func(o *Options) { o.RegistryAuth = authFile(t, `{"credsStore":"desktop"}`) }, "credential helper"},
		{"empty file", func(o *Options) { o.RegistryAuth = authFile(t, "") }, "not a Docker config.json"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			rig, err := installWith(t, nil, nil, registryOptions(t, r.mod))
			expectContains(t, message(err), r.want, "Nothing was changed")
			expect(t, !rig.runner.has("helm", "upgrade") && !rig.runner.has("kubectl", "apply") && !rig.runner.has("kind", "create"), "went on: %v", rig.runner.ran())
		})
	}
}

func TestRegistryAuthErrorsNeverShowTheFile(t *testing.T) {
	path := authFile(t, `{"auths":{"other.test":{"auth":"`+testSecretToken+`"}}}`)
	_, err := installWith(t, nil, nil, registryOptions(t, func(o *Options) { o.RegistryAuth = path }))
	expect(t, err != nil && !strings.Contains(message(err), testSecretToken), "the error shows the file: %v", err)
	bad := authFile(t, `{"auths": `+testSecretToken)
	_, err = installWith(t, nil, nil, registryOptions(t, func(o *Options) { o.RegistryAuth = bad }))
	expect(t, err != nil && !strings.Contains(message(err), testSecretToken), "the error shows the file: %v", err)
}

func TestRegistryAuthKeyForms(t *testing.T) {
	for _, key := range []string{"harbor.test", "http://harbor.test", "https://harbor.test/", "harbor.test:5000"} {
		host := "harbor.test"
		if strings.Contains(key, ":5000") {
			host = "harbor.test:5000"
		}
		data, err := registryAuthJSON(os.ReadFile, authFile(t, `{"auths":{"`+key+`":{"username":"u","password":"p"}}}`), host)
		expect(t, err == nil && strings.Contains(string(data), `"`+host+`"`), "key %s: %v %s", key, err, data)
	}
	_, err := registryAuthJSON(os.ReadFile, authFile(t, `{"auths":{"harbor.test":{"username":"u"}}}`), "harbor.test")
	expect(t, err != nil, "a user with no password has no credential")
}

func TestRegistryHost(t *testing.T) {
	cases := map[string]string{
		"oci+http://harbor.test/kubemoot": "harbor.test", "oci://harbor.test:5000/a/b": "harbor.test:5000", "oci://harbor.test": "harbor.test",
		"": "", "oci://bad host/x": "", "oci:///x": "", "oci://-bad/x": "",
	}
	for in, want := range cases {
		expect(t, registryHost(in) == want, "registryHost(%q) = %q, want %q", in, registryHost(in), want)
	}
}

func TestHelmReadsTheAuthFileAndNoSecretReachesACommandLine(t *testing.T) {
	o := registryOptions(t, nil)
	rig, err := installWith(t, nil, nil, o)
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("helm", "upgrade --install kubemoot-operator", "--registry-config "+o.RegistryAuth, "--plain-http", "--insecure-skip-tls-verify"), "ran %v", rig.runner.ran())
	expect(t, rig.runner.has("helm", "show crds", "--registry-config"), "show crds lacks the registry config")
	for _, line := range rig.runner.ran() {
		expectAbsent(t, line, testSecretToken, base64.StdEncoding.EncodeToString([]byte("robot$pull:"+testSecretToken)))
	}
	expectAbsent(t, rig.out.String(), testSecretToken)
}

func TestPullSecretIsAppliedFromStdinAndNamedInTheChartValues(t *testing.T) {
	rig, err := installWith(t, nil, nil, registryOptions(t, nil))
	expect(t, err == nil, "install: %v", err)
	var secret call
	for _, c := range *rig.runner.calls {
		if c.Name == "kubectl" && strings.Contains(c.Stdin, "kubernetes.io/dockerconfigjson") {
			secret = c
		}
	}
	expect(t, secret.Name != "", "no pull secret was applied: %v", rig.runner.ran())
	expectContains(t, secret.Stdin, "name: "+registrySecretName, "namespace: "+operatorNS)
	expect(t, strings.Join(secret.Args, " ") == "apply -f -", "the command line is %v", secret.Args)
	expectAbsent(t, secret.String(), testSecretToken)
	expect(t, rig.runner.firstIndex("kubectl", "apply") >= 0 && rig.runner.firstIndex("create", "namespace") < rig.runner.firstIndex("kubectl", "logs"), "namespace before bus-init")
	expect(t, rig.runner.has("upgrade --install kubemoot-operator", "global.imagePullSecrets[0].name="+registrySecretName, " imagePullSecrets[0].name="+registrySecretName), "ran %v", rig.runner.ran())
	var pod string
	for _, c := range *rig.runner.calls {
		if strings.Contains(c.Stdin, `"kind":"Pod"`) {
			pod = c.Stdin
		}
	}
	expectContains(t, pod, `"imagePullSecrets":[{"name":"`+registrySecretName+`"}]`)
	// the secret holds the entry of the source host and no other
	b64 := secret.Stdin[strings.Index(secret.Stdin, ".dockerconfigjson: ")+len(".dockerconfigjson: "):]
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(strings.Split(b64, "\n")[0]))
	expect(t, err == nil && strings.Contains(string(raw), testRegistryHost) && !strings.Contains(string(raw), "other.test"), "secret content: %s %v", raw, err)
}

func TestNoAuthMakesNoSecretAndNoRegistryConfig(t *testing.T) {
	o := registryOptions(t, func(o *Options) { o.RegistryAuth = "" })
	rig, err := installWith(t, nil, nil, o)
	expect(t, err == nil, "install: %v", err)
	expect(t, !rig.runner.has("--registry-config") && !rig.runner.has(registrySecretName) && !rig.runner.has("imagePullSecrets"), "ran %v", rig.runner.ran())
	for _, c := range *rig.runner.calls {
		expectAbsent(t, c.Stdin, registrySecretName)
	}
}

func TestHostsTomlAndKindConfig(t *testing.T) {
	o := Options{Source: testRegistrySource, InsecureRegistry: true}
	want := "server = \"http://harbor.test\"\n\n[host.\"http://harbor.test\"]\n  capabilities = [\"pull\", \"resolve\"]\n  skip_verify = true\n"
	expect(t, o.hostsToml() == want, "hosts.toml:\n%s", o.hostsToml())
	expect(t, o.hostsDir() == "/etc/containerd/certs.d/harbor.test", "dir %s", o.hostsDir())
	https := Options{Source: "oci://harbor.test:5000/p", InsecureRegistry: true}
	expectContains(t, https.hostsToml(), `server = "https://harbor.test:5000"`, "skip_verify = true")
	expect(t, https.hostsDir() == "/etc/containerd/certs.d/harbor.test:5000", "dir %s", https.hostsDir())
	cfg := kindRegistryConfig()
	expectContains(t, cfg, "kind: Cluster", "containerdConfigPatches", `config_path = "/etc/containerd/certs.d"`)
}

func TestNewKindClusterWithSourceGetsTheConfigAndHostsToml(t *testing.T) {
	var kindConfig string
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		switch {
		case c.Name == "kind" && c.Args[0] == "create":
			for i, a := range c.Args {
				if a == "--config" {
					data, _ := os.ReadFile(c.Args[i+1])
					kindConfig = string(data)
				}
			}
		case c.Name == "kind" && c.Args[0] == "get" && c.Args[1] == "nodes":
			return "kubemoot-control-plane\nkubemoot-worker\n", nil
		case c.Name == "docker" && c.Args[0] == "exec":
			return "done", nil
		}
		return "", nil
	}})
	o := registryOptions(t, func(o *Options) { o.NewKind, o.ModelServer, o.Yes = true, "cpu", true })
	err := rig.install("", o)
	expect(t, err == nil, "install: %v", err)
	expectContains(t, kindConfig, `config_path = "/etc/containerd/certs.d"`)
	expect(t, rig.runner.firstIndex("kind create cluster", "--config") >= 0, "ran %v", rig.runner.ran())
	checkNodeExecs(t, rig, o)
	expect(t, rig.runner.firstIndex("docker exec") < rig.runner.firstIndex("helm upgrade"), "nodes are set up before the install")
}

func TestNewKindWithoutInsecureRegistryKeepsThePlainKindCreate(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	o := registryOptions(t, func(o *Options) {
		o.NewKind, o.ModelServer, o.Yes, o.Source, o.InsecureRegistry = true, "cpu", true, "oci://harbor.test/kubemoot", false
	})
	expect(t, rig.install("", o) == nil, "install")
	// the config is always passed now (parallel image pulls) but without the registry's containerd patch and hosts.toml
	expect(t, rig.runner.has("--config") && !rig.runner.has("docker exec"), "ran %v", rig.runner.ran())
	expect(t, rig.runner.has("kind create cluster --name kubemoot --wait"), "ran %v", rig.runner.ran())
}

func TestKindWithNoNodesFails(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	o := registryOptions(t, func(o *Options) { o.NewKind, o.ModelServer, o.Yes = true, "cpu", true })
	err := rig.install("", o)
	expectContains(t, message(err), "no nodes")
}

func TestExistingClusterNotes(t *testing.T) {
	o := Options{Source: testRegistrySource, InsecureRegistry: true}
	dd := o.existingRegistryNote(Target{Context: contextDockerDesktop})
	expectContains(t, dd, "Docker Desktop's Kubernetes cannot download images from harbor.test")
	other := o.existingRegistryNote(Target{Context: "prod"})
	expectContains(t, other, "Warning", "prod", "harbor.test")
	rig, err := installWith(t, nil, nil, registryOptions(t, nil))
	expect(t, err == nil, "install: %v", err)
	expectContains(t, rig.out.String(), "Warning: kmctl did not make prod")
}

// A plan that cannot succeed stops at the plan, even with --yes: Docker Desktop's nodes cannot pull from a private registry.
func TestDockerDesktopWithAPrivateRegistryStopsAtThePlan(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{contextDockerDesktop}})
	o := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.Yes = contextDockerDesktop, "cpu", true })
	err := rig.install("", o)
	ce, ok := clierr.As(err)
	expect(t, ok, "err = %v", err)
	expectContains(t, ce.Message, "Docker Desktop's Kubernetes cannot download images from harbor.test", "Nothing was changed")
	expectContains(t, ce.Hint, "Install into a new kind cluster instead.")
	expectContains(t, flatten(rig.out.String()), "What the install will do")
	expect(t, !rig.runner.has("helm upgrade") && !rig.runner.has("kubectl apply"), "changed something: %v", rig.runner.ran())
}

// Interactively the refusal offers going back or quitting; with no earlier question there is nothing to go back to.
func TestStopAtPlanOffersBackOrQuit(t *testing.T) {
	in := &Installer{UI: &UI{In: strings.NewReader("2\n"), Out: io.Discard, Plain: true, AllowBack: true}}
	refusal := stop("cannot succeed.", "Do the other thing.")
	expect(t, in.stopAtPlan(refusal) == refusal, "quit returns the refusal")
	in = &Installer{UI: &UI{In: strings.NewReader("1\n"), Out: io.Discard, Plain: true, AllowBack: true}}
	expect(t, errors.Is(in.stopAtPlan(refusal), ErrBack), "back goes back")
	in = &Installer{UI: &UI{In: strings.NewReader(""), Out: io.Discard, Plain: true}}
	expect(t, in.stopAtPlan(refusal) == refusal, "nothing to go back to: the refusal")
}

// A caution is only a row of the plan: the same registry on a cluster kmctl did not make still installs.
func TestACautionStillProceeds(t *testing.T) {
	rig, err := installWith(t, nil, nil, registryOptions(t, nil))
	expect(t, err == nil, "install: %v", err)
	expectContains(t, rig.out.String(), "Warning: kmctl did not make prod")
}

func TestRegistryPlanLines(t *testing.T) {
	expect(t, len(Options{}.registryPlan(Target{})) == 0, "no source, no plan lines")
	o := Options{Source: testRegistrySource, InsecureRegistry: true, RegistryAuth: "/x/auth.json"}
	kind := strings.Join(o.registryPlan(Target{New: true, KindName: "k"}), "\n")
	expectContains(t, kind, "/x/auth.json (never shown)", "--registry-config", registrySecretName, "certs.d", "hosts.toml", "http://harbor.test")
	existing := strings.Join(o.registryPlan(Target{Context: "prod"}), "\n")
	expectContains(t, existing, registrySecretName, "Warning")
	expectAbsent(t, existing, "certs.d")
	secure := strings.Join(Options{Source: "oci://harbor.test/p", RegistryAuth: "/x/a.json"}.registryPlan(Target{New: true}), "\n")
	expectAbsent(t, secure, "certs.d", "Warning")
	expectContains(t, secure, registrySecretName)
}

// checkNodeExecs holds the docker exec calls to one hosts.toml write per node, with no secret in them.
func checkNodeExecs(t *testing.T, rig *installRig, o Options) {
	t.Helper()
	var execs []call
	for _, c := range *rig.runner.calls {
		if c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "exec" {
			execs = append(execs, c)
		}
	}
	expect(t, len(execs) == 2, "want one exec per node: %v", rig.runner.ran())
	for i, node := range []string{"kubemoot-control-plane", "kubemoot-worker"} {
		expect(t, execs[i].Args[2] == node && execs[i].Args[len(execs[i].Args)-1] == "/etc/containerd/certs.d/harbor.test", "exec %v", execs[i].Args)
		expect(t, execs[i].Stdin == o.hostsToml(), "hosts.toml stdin: %q", execs[i].Stdin)
		expectAbsent(t, execs[i].String(), testSecretToken)
	}
}

// kmctl never logs Docker in: on Docker Desktop with a private source it stops at the plan, and other contexts
// carry no such stop.
func TestDockerDesktopPrivateSourceStopsAndIsNotALogin(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{contextDockerDesktop}})
	o := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.Yes = contextDockerDesktop, "cpu", true })
	err := rig.install("", o)
	expectContains(t, message(err), "Docker Desktop's Kubernetes cannot download images from harbor.test")
	expect(t, !rig.runner.has("docker", "login"), "kmctl does not log Docker in: %v", rig.runner.ran())

	other := newRig(t, "ollama-local", depsOpts{contexts: []string{"prod"}})
	o2 := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.Yes = "prod", "cpu", true })
	expect(t, other.install("", o2) == nil, "install on another context failed")
	expectAbsent(t, flatten(other.out.String()), "Warning Docker Desktop")
}

// Only a private source on Docker Desktop is a certain failure: a public source, or none, goes on, whether Docker
// Desktop is known by its context name or by its desktop-* nodes.
func TestCertainFailureNeedsDockerDesktopAndAPrivateSource(t *testing.T) {
	ctx := t.Context()
	private := Installer{O: Options{Source: testRegistrySource, InsecureRegistry: true}}
	public := Installer{O: Options{Source: "oci://harbor.test/kubemoot"}}
	none := Installer{}
	desktopNodes := newTestCluster(t, clusterOpts{nodePrefix: "desktop-"})
	plainNodes := newTestCluster(t, clusterOpts{})
	byName := Target{Context: contextDockerDesktop}
	byNodes := Target{Context: "renamed"}
	expect(t, private.certainFailure(ctx, byName, nil) != nil, "private source on docker-desktop")
	expect(t, private.certainFailure(ctx, byNodes, desktopNodes) != nil, "private source on desktop-* nodes")
	for name, in := range map[string]Installer{"public": public, "no source": none} {
		expect(t, in.certainFailure(ctx, byName, nil) == nil, "%s on docker-desktop by name must go on", name)
		expect(t, in.certainFailure(ctx, byNodes, desktopNodes) == nil, "%s on desktop-* nodes must go on", name)
	}
	expect(t, private.certainFailure(ctx, byNodes, plainNodes) == nil, "private source on another cluster goes on")
	expect(t, private.certainFailure(ctx, Target{New: true, Context: contextDockerDesktop}, nil) == nil, "a new kind cluster goes on")
}

func TestDockerDesktopDryRunWithAPrivateSourceStops(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{contextDockerDesktop}})
	o := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.DryRun = contextDockerDesktop, "cpu", true })
	expectContains(t, message(rig.install("", o)), "Docker Desktop's Kubernetes cannot download images from harbor.test")
}
