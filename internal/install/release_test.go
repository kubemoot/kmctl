package install

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kubemoot/kmoot/internal/clierr"
)

func installWith(t *testing.T, gh *fakeGitHub, v Verifier, o Options) (*installRig, error) {
	t.Helper()
	rig := newRig(t, "ollama-local", depsOpts{github: gh, verifier: v})
	if o.Context == "" {
		o.Context = "prod"
	}
	o.ModelServer, o.Yes = "cpu", true
	return rig, rig.install("", o)
}

func message(err error) string {
	if ce, ok := clierr.As(err); ok {
		return ce.Message + " " + ce.Hint
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestFinalIsDownloadedAndVerified(t *testing.T) {
	v := &fakeVerifier{}
	rig, err := installWith(t, nil, v, Options{})
	expect(t, err == nil, "install: %v", err)
	expect(t, v.called == 1, "the signature was checked %d times", v.called)
	expect(t, rig.runner.has("helm", "--version 0.99.0"), "ran %v", rig.runner.ran())
	rec := rig.record(t, "prod")
	expect(t, len(rec.All("optin")) == 0, "a verified install records no opt-in: %v", rec.lines)
	expectAbsent(t, rig.out.String(), "WARNING")
}

func TestSignatureMismatchRefuses(t *testing.T) {
	rig, err := installWith(t, nil, &fakeVerifier{err: errors.New("signature does not match")}, Options{})
	expectContains(t, message(err), "did not verify", "signature does not match", "--allow-unsigned")
	expect(t, !rig.runner.has("helm upgrade"), "went on after a bad signature")
}

func TestWrongIdentityRefuses(t *testing.T) {
	_, err := installWith(t, nil, &fakeVerifier{err: errors.New("no matching certificate identity")}, Options{})
	expectContains(t, message(err), "did not verify", "certificate identity")
}

func TestChecksumMismatchRefuses(t *testing.T) {
	gh := defaultGitHub(t)
	gh.tamper = true
	rig, err := installWith(t, gh, nil, Options{})
	expectContains(t, message(err), "do not match their checksum", "Nothing was changed")
	expect(t, !rig.runner.has("kind create", "helm upgrade"), "changed the cluster after a bad checksum")
}

func TestMissingSignatureRefusesUnlessAllowed(t *testing.T) {
	gh := defaultGitHub(t)
	gh.noBundle = true
	_, err := installWith(t, gh, nil, Options{})
	expectContains(t, message(err), "has no signature", "cosign verify-blob", "--allow-unsigned")
	gh2 := defaultGitHub(t)
	gh2.noBundle = true
	v := &fakeVerifier{}
	rig, err := installWith(t, gh2, v, Options{AllowUnsigned: true})
	expect(t, err == nil && v.called == 0, "err=%v called=%d", err, v.called)
	expectContains(t, flatten(rig.out.String()), "Not verified --allow-unsigned: the manifests' signature is not verified")
}

func TestReleaseWithoutTheAssetNamesTheOldestSupported(t *testing.T) {
	_, err := installWith(t, nil, nil, Options{Version: "0.96.0"})
	expectContains(t, message(err), "0.96.0 does not publish installer manifests", "oldest release kmoot can install is 0.97.1")
	_, err = installWith(t, nil, nil, Options{Version: "9.9.9"})
	expectContains(t, message(err), "9.9.9 does not publish installer manifests")
}

func TestNoReleaseHasTheAssetYet(t *testing.T) {
	gh := &fakeGitHub{noAsset: []string{"0.96.0"}, t: t}
	_, err := installWith(t, gh, nil, Options{})
	expectContains(t, message(err), "No Kubemoot release publishes installer manifests yet")
}

func TestOfflineSaysSo(t *testing.T) {
	gh := defaultGitHub(t)
	gh.offline = true
	rig, err := installWith(t, gh, nil, Options{})
	expectContains(t, message(err), "cannot reach GitHub", "--manifests DIR")
	expect(t, !rig.runner.has("kind create", "helm upgrade"), "changed the cluster while offline")
}

func TestManifestsDirNeedsNoNetworkAndIsNotVerified(t *testing.T) {
	gh := defaultGitHub(t)
	gh.offline = true
	v := &fakeVerifier{}
	abs, _ := filepath.Abs("testdata/manifests")
	rig, err := installWith(t, gh, v, Options{Manifests: abs})
	expect(t, err == nil && v.called == 0, "err=%v", err)
	expectContains(t, flatten(rig.out.String()), "Not verified --manifests: ", "is not checked against a release")
	rec := rig.record(t, "prod")
	expect(t, rec.Has("optin", "manifests-dir"), "record: %v", rec.lines)
	_, err = installWith(t, nil, nil, Options{Manifests: t.TempDir()})
	expectContains(t, message(err), "lacks", "nats-values.yaml")
}

func TestVersionPicksMustBeKubemootVersions(t *testing.T) {
	_, err := installWith(t, nil, nil, Options{Version: "latest"})
	expectContains(t, message(err), "is not a Kubemoot version")
}

// With --source, a candidate still needs --manifests: the registry is yours, not the public release.
func TestReleaseCandidateWithSourceStillNeedsManifests(t *testing.T) {
	gh := defaultGitHub(t)
	gh.candidates = []string{"0.98.0-rc.5"}
	rig, err := installWith(t, gh, nil, Options{Version: "0.98.0-rc.5", Source: "oci://harbor.test/kubemoot"})
	expectContains(t, message(err), "manifests of release candidate 0.98.0-rc.5 are not published", "--manifests DIR")
	expect(t, !rig.runner.has("kind create", "helm upgrade"), "changed the cluster")
	expect(t, len(gh.downloads) == 0, "--source did not win over GitHub: %v", gh.downloads)
}

func TestPublishedCandidateIsDownloadedVerifiedAndInstalled(t *testing.T) {
	gh := defaultGitHub(t)
	gh.candidates = []string{"0.98.0-rc.66"}
	v := &fakeVerifier{}
	rig, err := installWith(t, gh, v, Options{Version: "0.98.0-rc.66"})
	expect(t, err == nil, "install: %v", err)
	expect(t, v.called == 1, "the signature was checked %d times", v.called)
	expect(t, rig.runner.has("helm", "oci://ghcr.io/kubemoot/charts/kubemoot-operator", "--version 0.98.0-rc.66"), "ran %v", rig.runner.ran())
	expectContains(t, rig.out.String(), "Installing Kubemoot 0.98.0-rc.66 (a release candidate, for testing)", "(set by --version)")
	expectAbsent(t, rig.out.String(), "WARNING")
	expect(t, len(rig.record(t, "prod").All("optin")) == 0, "a candidate is an opt-in")
}

func TestCandidateNotPublishedRefusesWithBothWays(t *testing.T) {
	rig, err := installWith(t, nil, nil, Options{Version: "0.98.0-rc.5"})
	expectContains(t, message(err), "release candidate 0.98.0-rc.5 is not published", "Ask a maintainer to publish the candidate", "--source with --manifests")
	expect(t, !rig.runner.has("kind create", "helm upgrade"), "changed the cluster")
	// a prerelease without the manifests is not a published candidate either
	_, err = installWith(t, nil, nil, Options{Version: "1.0.0-rc.1"})
	expectContains(t, message(err), "is not published")
	// a final's tag is not a candidate
	gh := defaultGitHub(t)
	_, err = installWith(t, gh, nil, Options{Version: "0.99.0-rc.1"})
	expectContains(t, message(err), "is not published")
}

func TestDraftCandidateIsRefused(t *testing.T) {
	gh := defaultGitHub(t)
	gh.drafts = []string{"0.98.0-rc.7"}
	rig, err := installWith(t, gh, nil, Options{Version: "0.98.0-rc.7"})
	expectContains(t, message(err), "release candidate 0.98.0-rc.7 is a draft", "Ask a maintainer")
	expect(t, !rig.runner.has("kind create", "helm upgrade") && len(gh.downloads) == 0, "went on with a draft")
}

func TestCandidateSignatureFailureRefuses(t *testing.T) {
	gh := defaultGitHub(t)
	gh.candidates = []string{"0.98.0-rc.66"}
	rig, err := installWith(t, gh, &fakeVerifier{err: errors.New("signature does not match")}, Options{Version: "0.98.0-rc.66"})
	expectContains(t, message(err), "signature of the Kubemoot 0.98.0-rc.66 manifests did not verify", "--allow-unsigned")
	expect(t, !rig.runner.has("helm upgrade"), "went on after a bad signature")
}

func TestCandidateChecksumMismatchRefuses(t *testing.T) {
	gh := defaultGitHub(t)
	gh.candidates = []string{"0.98.0-rc.66"}
	gh.tamper = true
	rig, err := installWith(t, gh, nil, Options{Version: "0.98.0-rc.66"})
	expectContains(t, message(err), "do not match their checksum", "Nothing was changed")
	expect(t, !rig.runner.has("kind create", "helm upgrade"), "changed the cluster after a bad checksum")
}

func TestNewestNeverTakesAPrerelease(t *testing.T) {
	gh := defaultGitHub(t)
	gh.candidates = []string{"1.5.0-rc.1"}
	gh.drafts = []string{"1.6.0-rc.1"}
	all, err := gh2Releases(gh).List(context.Background())
	expect(t, err == nil && len(all) == 3 && all[0].Version == "0.99.0", "list = %v, %v", all, err)
	rig, err := installWith(t, gh, nil, Options{})
	expect(t, err == nil && rig.runner.has("helm", "--version 0.99.0"), "err=%v ran %v", err, rig.runner.ran())
	expectAbsent(t, rig.out.String(), "release candidate")
}

func gh2Releases(gh *fakeGitHub) *Releases {
	return &Releases{HTTP: gh.client(), API: "https://api.test"}
}

func TestReleaseCandidateWithSourceAndOptInsWarnsAndProceeds(t *testing.T) {
	abs, _ := filepath.Abs("testdata/manifests")
	rig, err := installWith(t, nil, nil, Options{Version: "0.98.0-rc.5", Source: "oci://harbor.test/kubemoot", Manifests: abs, AllowUnsigned: true})
	expect(t, err == nil, "install: %v", err)
	out := rig.out.String()
	expectContains(t, flatten(out), "--source: charts and images from harbor.test, not the public release", "--manifests: ", "--allow-unsigned: the manifests' signature is not verified")
	expectAbsent(t, out, "WARNING")
	expect(t, rig.runner.has("helm", "oci://harbor.test/kubemoot/charts/kubemoot-operator", "--version 0.98.0-rc.5", "global.imageRegistry=harbor.test/kubemoot"), "ran %v", rig.runner.ran())
	rec := rig.record(t, "prod")
	expect(t, rec.Has("optin", "source") && rec.Has("optin", "allow-unsigned") && rec.Has("optin", "manifests-dir") && rec.Get("version") == "0.98.0-rc.5", "record: %v", rec.lines)
}

func TestPlainHTTPNeedsInsecureRegistry(t *testing.T) {
	abs, _ := filepath.Abs("testdata/manifests")
	o := Options{Version: "0.98.0-rc.5", Source: "oci+http://harbor.test/kubemoot", Manifests: abs}
	_, err := installWith(t, nil, nil, o)
	expectContains(t, message(err), "plain HTTP", "--insecure-registry")
	o.InsecureRegistry = true
	rig, err := installWith(t, nil, nil, o)
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("helm", "oci://harbor.test/kubemoot/charts/kubemoot-operator", "--plain-http", "--insecure-skip-tls-verify"), "ran %v", rig.runner.ran())
	expectContains(t, flatten(rig.out.String()), "--insecure-registry: the registry is plain HTTP or not verified")
	expect(t, rig.record(t, "prod").Has("optin", "insecure-registry"), "record")
	_, err = installWith(t, nil, nil, Options{Source: "https://x"})
	expectContains(t, message(err), "not an OCI registry address")
}

func TestOptInsAreNeverInferred(t *testing.T) {
	expect(t, len(Options{Version: "0.98.0-rc.5"}.OptIns()) == 0, "an rc version switched an opt-in on")
	expect(t, strings.Join(Options{Source: "s", Manifests: "m", AllowUnsigned: true, InsecureRegistry: true}.OptIns(), ",") == "source,manifests-dir,allow-unsigned,insecure-registry", "order")
}

func TestDryRunChangesNothingAndListsOptIns(t *testing.T) {
	abs, _ := filepath.Abs("testdata/manifests")
	rig, err := installWith(t, nil, nil, Options{Version: "0.98.0-rc.5", Source: "oci://harbor.test/kubemoot", Manifests: abs, DryRun: true})
	expect(t, err == nil, "dry run: %v", err)
	expectContains(t, rig.out.String(), "Dry run: nothing was changed", "0.98.0-rc.5", "existing context prod")
	expectContains(t, flatten(rig.out.String()), "Not verified --source: charts and images from harbor.test, not the public release", "--manifests: ")
	expect(t, !rig.runner.has("kind create", "helm upgrade", "kubectl apply"), "a dry run changed something: %v", rig.runner.ran())
	_, statErr := os.Stat(rig.StateDir + "/kind-kubemoot.state")
	expect(t, statErr != nil, "a dry run wrote a record")
}

func TestSetAndValuesFilesReachTheOperatorChartInOrder(t *testing.T) {
	f := filepath.Join(t.TempDir(), "mine.yaml")
	_ = os.WriteFile(f, []byte("a: 1\n"), 0o600)
	rig, err := installWith(t, nil, nil, Options{ValuesFiles: []string{f}, Sets: []string{"x=1", "y=2"}})
	expect(t, err == nil, "install: %v", err)
	var line string
	for _, l := range rig.runner.ran() {
		if strings.Contains(l, "upgrade --install kubemoot-operator") {
			line = l
		}
	}
	i, j, k := strings.Index(line, "model-servers-values.yaml"), strings.Index(line, f), strings.Index(line, "--set x=1 --set y=2")
	expect(t, i > 0 && j > i && k > j, "values order wrong: %s", line)
}

func TestTimeoutDefaultsAndFlagsReachTheirWaits(t *testing.T) {
	o := Options{}
	expect(t, o.readiness() == DefaultReadinessTimeout && o.download() == DefaultDownloadTimeout && o.askTimeout() == DefaultAskTimeout, "defaults")
	o = Options{ReadinessTimeout: 7 * time.Minute, DownloadTimeout: 41 * time.Minute, AskTimeout: 3 * time.Minute}
	rig, err := installWith(t, nil, nil, o)
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("helm upgrade --install kubemoot-operator", "--timeout 420s"), "readiness reaches helm: %v", rig.runner.ran())
	expect(t, rig.runner.has("rollout status", "--timeout="+outerTimeout), "rollout runs on the far safety net; the readiness timeout bounds its time without progress")
}

func TestModelDownloadTimeoutNamesItsFlag(t *testing.T) {
	objs := readyObjects("ollama-local")
	cluster := newTestCluster(t, clusterOpts{objects: objs[:2]}) // the store and the server, no model
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, DownloadTimeout: 2 * time.Minute})
	expectContains(t, message(err), "The model download did not", "--download-timeout", "kubectl get models -n kubemoot", "left as it is", "kubectl kmoot uninstall --context prod")
}

func TestReadinessTimeoutMessageIsPlain(t *testing.T) {
	objs := readyObjects("ollama-local")
	cluster := newTestCluster(t, clusterOpts{objects: objs[:1]})
	rig := newRig(t, "ollama-local", depsOpts{cluster: cluster})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true, ReadinessTimeout: time.Minute})
	expectContains(t, message(err), "The model server did not appear within 1m0s", "--readiness-timeout",
		"kubectl describe modelserver ollama-local -n kubemoot", "left as it is", "kubectl kmoot uninstall --context prod")
	expectAbsent(t, message(err), "kubemoot-vectors", "CNPG")
}

func TestWaitThatSeesItsObjectButNeverReadySaysNotReady(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	r := &run{in: &Installer{D: rig.Deps, UI: &UI{Out: rig.out, Plain: true}}, target: Target{Context: "prod"}}
	err := r.waitFor(context.Background(), wait{what: "The thing", look: "kubectl describe thing", ready: func(context.Context) (bool, error) { return false, nil }})
	expectContains(t, err.Error(), "The thing did not become ready within 45m0s", "--readiness-timeout")
}

// A release that was there before the install is the user's: it is not recorded, not labelled, and so a
// label-mode uninstall never finds it.
func TestPreexistingNATSReleaseIsNeitherRecordedNorLabelled(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{releases: []string{"nats"}})
	err := rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	expect(t, err == nil, "install: %v", err)
	rec := rig.record(t, "prod")
	expect(t, !rec.Has("release", "nats/nats") && rec.Has("release", "cnpg/cnpg-system"), "record: %v", rec.lines)
	expect(t, !rig.runner.has("label secrets -n nats"), "labelled the user's nats release: %v", rig.runner.ran())
	expect(t, rig.runner.has("label secrets -n cnpg-system"), "the release the install made must be labelled")
	plan, _ := rec.Plan(UninstallOptions{}, nil)
	expectAbsent(t, planText(plan), "uninstall-release nats nats")
}

// A Moot named hello that exists before the install is not the install's: not recorded, not labelled.
func TestPreexistingMootIsNeitherRecordedNorLabelled(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{respond: func(c call) (string, error) {
		if c.String() == "kubectl get moot hello" {
			return "moot.kubemoot.ai/hello", nil
		}
		return "", nil
	}})
	_ = rig.install("", Options{Context: "prod", ModelServer: "cpu", Yes: true})
	rec := rig.record(t, "prod")
	expect(t, !rec.Has("moot", crewName), "record: %v", rec.lines)
	expect(t, !rig.runner.has("label moot hello"), "labelled the user's Moot")
}

func TestKindCreateWaitIsTheReadinessTimeout(t *testing.T) {
	rig := newRig(t, "ollama-local", depsOpts{})
	err := rig.install("", Options{NewKind: true, ModelServer: "cpu", Yes: true, ReadinessTimeout: 9 * time.Minute})
	expect(t, err == nil, "install: %v", err)
	expect(t, rig.runner.has("kind create cluster", "--wait 540s"), "ran %v", rig.runner.ran())
}

func TestSetValuesAreRedactedInMessages(t *testing.T) {
	got := redactSets("helm upgrade x --set a.token=hunter2 --set=b=2 --values f --set-string c=3 --set-json d={\"k\":1} --set-literal e=sec")
	expectAbsent(t, got, "hunter2", "b=2", "c=3", "{\"k\":1}", "e=sec")
	expectContains(t, got, "--set a.token=<redacted>", "--values f")
}

func TestUnpackRefusesWhatLeavesTheDirectory(t *testing.T) {
	cases := map[string]struct {
		entries []tarEntry
		ok      bool
	}{
		"a plain file":          {[]tarEntry{{name: "a/b.yaml", body: "x"}}, true},
		"dot dot":               {[]tarEntry{{name: "../x", body: "x"}}, false},
		"nested dot dot":        {[]tarEntry{{name: "a/../../x", body: "x"}}, false},
		"an absolute path":      {[]tarEntry{{name: "/etc/x", body: "x"}}, false},
		"a symlink is skipped":  {[]tarEntry{{name: "link", link: "/etc/passwd"}, {name: "ok.yaml", body: "x"}}, true},
		"too much in one entry": {[]tarEntry{{name: "big", body: strings.Repeat("x", maxEntry+1)}}, false},
		"too much in all":       {manyEntries(), false},
	}
	for name, c := range cases {
		dir := t.TempDir()
		err := unpack(tarOf(t, c.entries), dir)
		expect(t, (err == nil) == c.ok, "%s: err = %v", name, err)
		if name == "a symlink is skipped" {
			_, statErr := os.Lstat(filepath.Join(dir, "link"))
			expect(t, statErr != nil, "the symlink was created")
		}
		if !c.ok {
			entries, _ := os.ReadDir(filepath.Dir(dir))
			_ = entries
			_, statErr := os.Stat(filepath.Join(dir, "..", "x"))
			expect(t, statErr != nil, "%s: wrote outside the directory", name)
		}
	}
}

func manyEntries() []tarEntry {
	var out []tarEntry
	for i := 0; i < 6; i++ { // each under the entry cap, together over the total
		out = append(out, tarEntry{name: "f" + string(rune('a'+i)), body: strings.Repeat("x", maxEntry)})
	}
	return out
}

func TestDownloadsComeFromGitHubOnly(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://github.com/kubemoot/kubemoot/releases/download/x/y": true,
		"https://objects.githubusercontent.com/x":                    true,
		"https://evil.example.com/x":                                 false,
		"https://github.com.evil.example/x":                          false,
		"http://github.com/x":                                        false,
	} {
		expect(t, (checkHost(url, nil) == nil) == ok, "%s: %v", url, checkHost(url, nil))
	}
}

// A CRD group the record does not name existed before the install: the plan never removes it.
func TestPlanNeverDeletesACRDGroupTheRecordDoesNotName(t *testing.T) {
	rig := newRig(t, "x", depsOpts{})
	path := writeRecord(t, rig, "prod", "context=prod", "cluster_created=false", "release=cnpg/cnpg-system", "namespace=cnpg-system")
	rec, err := LoadRecord(path)
	expect(t, err == nil, "load: %v", err)
	plan, err := rec.Plan(UninstallOptions{}, nil)
	expect(t, err == nil, "plan: %v", err)
	expectAbsent(t, planText(plan), "delete-crds")
	expectContains(t, planText(plan), "uninstall-release cnpg cnpg-system")
}

// A redirect is held to the same host rule as the first URL.
func TestRedirectToADisallowedHostIsRefused(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/payload", http.StatusFound)
	}))
	defer srv.Close()
	client := srv.Client()
	client.CheckRedirect = checkRedirect([]string{"127.0.0.1"})
	c := &Releases{HTTP: client, AllowHosts: []string{"127.0.0.1"}}
	_, err := c.Download(context.Background(), srv.URL+"/asset", time.Minute)
	expect(t, err != nil && strings.Contains(err.Error(), "refusing to download from evil.example.com"), "err = %v", err)
	expect(t, checkRedirect(nil)(&http.Request{URL: &url.URL{Scheme: "http", Host: "github.com"}}, nil) != nil, "http hop allowed")
	expect(t, checkRedirect(nil)(&http.Request{URL: &url.URL{Scheme: "https", Host: "github.com"}}, make([]*http.Request, 10)) != nil, "11th hop allowed")
	expect(t, checkRedirect(nil)(&http.Request{URL: &url.URL{Scheme: "https", Host: "objects.githubusercontent.com"}}, nil) == nil, "github hop refused")
}

func TestEntryTargetIsLocalOnEveryOS(t *testing.T) {
	cases := map[string]bool{
		"a.yaml": true, "crew/crew.yaml": true, "./a/b/c.yaml": true, "a/../b.yaml": true,
		"../x": false, "a/../../x": false, "/abs": false, "..": false, "": false, ".": false,
		"..\\x": false, "a\\b": false, "C:x": false, "C:\\x": false,
		"\\\\host\\share\\x": false, "a\x00b": false,
	}
	for name, ok := range cases {
		parent := t.TempDir()
		dir := filepath.Join(parent, "out")
		expect(t, os.Mkdir(dir, 0o700) == nil, "mkdir")
		target, err := entryTarget(dir, name)
		expect(t, (err == nil) == ok, "%q: err = %v", name, err)
		if err == nil {
			rel, relErr := filepath.Rel(dir, target)
			expect(t, relErr == nil && filepath.IsLocal(rel), "%q: target %s is outside", name, target)
			continue
		}
		expect(t, strings.Contains(err.Error(), "outside itself: "), "%q: message %v", name, err)
		err = unpackFile(strings.NewReader("x"), name, dir)
		expect(t, err != nil, "%q: unpackFile accepted it", name)
		entries, _ := os.ReadDir(parent)
		files, _ := os.ReadDir(dir)
		expect(t, len(entries) == 1 && len(files) == 0, "%q: wrote something", name)
	}
}
