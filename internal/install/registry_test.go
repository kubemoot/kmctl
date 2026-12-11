package install

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	expect(t, !rig.runner.has("--config") && !rig.runner.has("docker exec"), "ran %v", rig.runner.ran())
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
	expectContains(t, dd, "Docker Desktop", `add harbor.test to "insecure-registries"`)
	other := o.existingRegistryNote(Target{Context: "prod"})
	expectContains(t, other, "WARNING", "prod", "harbor.test")
	rig, err := installWith(t, nil, nil, registryOptions(t, nil))
	expect(t, err == nil, "install: %v", err)
	expectContains(t, rig.out.String(), "WARNING: kmctl did not make prod")
}

func TestDockerDesktopNoteInARealRun(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{contextDockerDesktop}})
	o := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.Yes = contextDockerDesktop, "cpu", true })
	err := rig.install("", o)
	expect(t, err == nil, "install: %v", err)
	expectContains(t, flatten(rig.out.String()), `add harbor.test to "insecure-registries"`)
}

func TestRegistryPlanLines(t *testing.T) {
	expect(t, len(Options{}.registryPlan(Target{})) == 0, "no source, no plan lines")
	o := Options{Source: testRegistrySource, InsecureRegistry: true, RegistryAuth: "/x/auth.json"}
	kind := strings.Join(o.registryPlan(Target{New: true, KindName: "k"}), "\n")
	expectContains(t, kind, "/x/auth.json (never shown)", "--registry-config", registrySecretName, "certs.d", "hosts.toml", "http://harbor.test")
	existing := strings.Join(o.registryPlan(Target{Context: "prod"}), "\n")
	expectContains(t, existing, registrySecretName, "WARNING")
	expectAbsent(t, existing, "certs.d")
	secure := strings.Join(Options{Source: "oci://harbor.test/p", RegistryAuth: "/x/a.json"}.registryPlan(Target{New: true}), "\n")
	expectAbsent(t, secure, "certs.d", "WARNING")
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

func TestDockerLoginCommandsReadThePasswordFromTheFileAndNeverPrintIt(t *testing.T) {
	o := Options{Source: "oci://harbor.test/kubemoot", RegistryAuth: "/x/auth.json"}
	ps := o.dockerLoginCommand("windows")
	expectContains(t, ps, "ConvertFrom-Json", "FromBase64String", "docker login harbor.test", "--password-stdin", "'/x/auth.json'")
	posix := o.dockerLoginCommand("linux")
	expectContains(t, posix, "jq -r", `.auths["harbor.test"].auth`, "base64 -d", "--password-stdin", "'/x/auth.json'")
	expectAbsent(t, ps+posix, "-p ", "--password ")
}

func TestDockerLoginIsOfferedOnDockerDesktopAndRunsWithThePasswordOnStdin(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{contexts: []string{contextDockerDesktop}})
	o := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.Yes = contextDockerDesktop, "cpu", true })
	rig.ReadFile = os.ReadFile
	rig.DockerConfig = filepath.Join(t.TempDir(), "config.json")
	expect(t, os.WriteFile(rig.DockerConfig, []byte(`{"auths":{"harbor.test":{"auth":"`+base64.StdEncoding.EncodeToString([]byte("robot:pw"))+`"}}}`), 0o600) == nil, "config")
	expect(t, rig.install("", o) == nil, "install failed\n%s", rig.out)
	var login *call
	for i, c := range rig.runner.snapshot() {
		if c.Name == "docker" && len(c.Args) > 0 && c.Args[0] == "login" {
			login = &rig.runner.snapshot()[i]
		}
	}
	expect(t, login != nil, "docker login did not run: %v", rig.runner.ran())
	expectContains(t, strings.Join(login.Args, " "), "login harbor.test", "--password-stdin")
	expect(t, login.Stdin != "" && !strings.Contains(strings.Join(login.Args, " "), login.Stdin), "the password goes on stdin, not in the arguments")
	expectContains(t, flatten(rig.out.String()), "Docker login Docker is logged in to harbor.test")
	expectAbsent(t, rig.out.String(), login.Stdin)

	other := newRig(t, "ollama-local", depsOpts{contexts: []string{"prod"}})
	o2 := registryOptions(t, func(o *Options) { o.Context, o.ModelServer, o.Yes = "prod", "cpu", true })
	expect(t, other.install("", o2) == nil, "install on another context failed")
	expect(t, !other.runner.has("docker", "login"), "docker login is for Docker Desktop only")
}
