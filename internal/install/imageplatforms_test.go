package install

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestOperatorImageRef(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    Options
		ver  string
		want string
	}{
		{"a release", Options{}, "0.99.1", "ghcr.io/kubemoot/kubemoot-operator:0.99.1"},
		{"no release known", Options{}, "", ""},
		{"a source registry", Options{Source: "oci://registry.example/proj/"}, "1.2.3", "registry.example/proj/kubemoot-operator:1.2.3"},
		{"a chart reference that names its project", Options{Chart: "oci://registry.example/proj/charts/kubemoot-operator"}, "1.0.0", "registry.example/proj/kubemoot-operator:1.0.0"},
		{"a chart reference that does not say where the images are", Options{Chart: "oci://registry.example/other"}, "1.0.0", ""},
		{"a chart on disk", Options{Chart: "/tmp/chart.tgz"}, "1.0.0", ""},
	} {
		if got := operatorImageRef(tc.o, tc.ver); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// lookup is a platform lookup that answers the same for every image.
func lookup(platforms []string, err error) PlatformLookup {
	return func(context.Context, string) ([]string, error) { return platforms, err }
}

// img is an image resolver that always names ref.
func img(ref string) imageFn {
	return func(context.Context) (string, string) { return ref, notInARegistry }
}

func TestArmRefusedAsksTheRegistry(t *testing.T) {
	both := []string{platformAMD64, platformARM64}
	for _, tc := range []struct {
		name    string
		look    PlatformLookup
		image   string
		refused bool
		note    string
	}{
		{"no lookup wired keeps the old rule", nil, "x/y:1", true, ""},
		{"an index with both platforms goes on silently", lookup(both, nil), "x/y:1", false, ""},
		{"an index with arm64 alone goes on", lookup([]string{platformARM64}, nil), "x/y:1", false, ""},
		{"amd64 only is refused", lookup([]string{platformAMD64}, nil), "x/y:1", true, ""},
		{"no platforms listed is refused", lookup(nil, nil), "x/y:1", true, ""},
		{"an unreachable registry warns and goes on", lookup(nil, errors.New("no route")), "x/y:1", false, "could not check whether x/y:1 supports arm64 (no route)"},
		{"images in no registry warn and go on", lookup(both, nil), "", false, "could not check whether the Kubemoot images support arm64 (the images are not in a registry kmoot can read)"},
	} {
		var notes []string
		d := &Deps{Platforms: tc.look, Notice: func(label, text string) { notes = append(notes, label+": "+text) }}
		if got := d.armRefused(context.Background(), img(tc.image)); got != tc.refused {
			t.Errorf("%s: refused %v, want %v", tc.name, got, tc.refused)
		}
		joined := strings.Join(notes, "\n")
		if tc.note == "" && joined != "" {
			t.Errorf("%s: unexpected note %q", tc.name, joined)
		}
		if tc.note != "" && !strings.Contains(joined, "Architecture: "+tc.note) {
			t.Errorf("%s: note %q does not hold %q", tc.name, joined, tc.note)
		}
	}
}

func TestListsBothSilencesTheAmd64OnlyWarnings(t *testing.T) {
	both := []string{platformAMD64, platformARM64}
	d := &Deps{Platforms: lookup(both, nil)}
	expect(t, d.listsBoth(context.Background(), img("x/y:1")), "an index with both is native on both")
	expect(t, !(&Deps{Platforms: lookup([]string{platformAMD64}, nil)}).listsBoth(context.Background(), img("x/y:1")), "amd64 only is not")
	expect(t, !(&Deps{Platforms: lookup(both, errors.New("down"))}).listsBoth(context.Background(), img("x/y:1")), "an unreadable registry is not")
	expect(t, !(&Deps{}).listsBoth(context.Background(), img("x/y:1")), "no lookup is not")
	expect(t, !d.listsBoth(context.Background(), img("")), "images in no registry are not")
}

func TestArm64ClusterIsAcceptedWhenTheImagesListArm64(t *testing.T) {
	for _, tc := range []struct {
		name    string
		look    PlatformLookup
		refused bool
	}{
		{"both platforms", lookup([]string{platformAMD64, platformARM64}, nil), false},
		{"amd64 only", lookup([]string{platformAMD64}, nil), true},
		{"registry unreachable", lookup(nil, errors.New("no route")), false},
	} {
		rig := newRig(t, "ollama-local", depsOpts{})
		rig.kube.clusters["prod"] = newTestCluster(t, clusterOpts{archs: []string{"arm64"}})
		rig.Platforms = tc.look
		_, _, err := rig.PreflightImage(t.Context(), "prod", nil, img("ghcr.io/kubemoot/kubemoot-operator:1.0.0"))
		if got := errors.Is(err, errArm64); got != tc.refused {
			t.Errorf("%s: refused %v (%v), want %v", tc.name, got, err, tc.refused)
		}
	}
}

func TestRegistryPlatformsReadsAnIndexAndASingleImage(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "http://")

	push := func(tag string, write func(name.Reference) error) {
		t.Helper()
		ref, err := name.ParseReference(host+"/kubemoot/"+tag, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		if err := write(ref); err != nil {
			t.Fatal(err)
		}
	}
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	var idx v1.ImageIndex = empty.Index
	for _, arch := range []string{"amd64", "arm64"} {
		idx = mutate.AppendManifests(idx, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: arch}}})
	}
	push("both:1", func(r name.Reference) error { return remote.WriteIndex(r, idx) })
	single, err := mutate.ConfigFile(img, &v1.ConfigFile{OS: "linux", Architecture: "amd64"})
	if err != nil {
		t.Fatal(err)
	}
	push("single:1", func(r name.Reference) error { return remote.Write(r, single) })

	got, err := RegistryPlatforms(t.Context(), host+"/kubemoot/both:1")
	expect(t, err == nil && strings.Join(got, ",") == "linux/amd64,linux/arm64", "an index: %v %v", got, err)
	got, err = RegistryPlatforms(t.Context(), host+"/kubemoot/single:1")
	expect(t, err == nil && strings.Join(got, ",") == "linux/amd64", "a single image: %v %v", got, err)
	_, err = RegistryPlatforms(t.Context(), host+"/kubemoot/missing:1")
	expect(t, err != nil, "a missing image is an error")
	_, err = RegistryPlatforms(t.Context(), "not a reference")
	expect(t, err != nil, "a bad reference is an error")
	srv.Close()
	_, err = RegistryPlatforms(t.Context(), host+"/kubemoot/both:1")
	expect(t, err != nil, "an unreachable registry is an error")
}

func TestPlatformsAreAskedOncePerImage(t *testing.T) {
	calls := 0
	d := &Deps{Platforms: func(context.Context, string) ([]string, error) {
		calls++
		return []string{platformAMD64, platformARM64}, nil
	}}
	for range 3 {
		expect(t, !d.armRefused(t.Context(), img("x/y:1")), "arm64 is listed")
		expect(t, d.listsBoth(t.Context(), img("x/y:1")), "both are listed")
	}
	expect(t, calls == 1, "one round trip for one image, got %d", calls)
	d.listsBoth(t.Context(), img("x/z:2"))
	expect(t, calls == 2, "another image is another question, got %d", calls)
}

func TestARegistryThatNeverAnswersWarnsAndGoesOn(t *testing.T) {
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	}))
	defer srv.Close()
	defer close(done)
	var notes []string
	d := &Deps{Platforms: RegistryPlatforms, Notice: func(_, text string) { notes = append(notes, text) }}
	start := time.Now()
	refused := d.armRefused(t.Context(), img(strings.TrimPrefix(srv.URL, "http://")+"/kubemoot/kubemoot-operator:1.0.0"))
	expect(t, !refused, "an unanswered lookup is not a refusal")
	expect(t, time.Since(start) < platformLookupTimeout+3*time.Second, "the lookup was bounded, took %v", time.Since(start))
	expect(t, len(notes) == 1 && strings.Contains(notes[0], "going on"), "one note, got %v", notes)
}

// githubRig serves a fake release list and returns the Installer that reads it, with the request headers seen.
func githubRig(t *testing.T, handler http.HandlerFunc) (*Installer, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	rel := &Releases{HTTP: srv.Client(), API: srv.URL}
	return &Installer{D: &Deps{Releases: rel}}, srv
}

const releaseList = `[{"tag_name":"operator-chart-v0.9.0","assets":[{"name":"installer-manifests.tar.gz","browser_download_url":"https://github.com/x"}]},
{"tag_name":"operator-chart-v0.10.0","assets":[{"name":"installer-manifests.tar.gz","browser_download_url":"https://github.com/x"}]}]`

func TestOperatorImageIsTheNewestFinalReadAnonymously(t *testing.T) {
	var auth string
	calls := 0
	in, _ := githubRig(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(releaseList))
	})
	ref, why := in.operatorImage(t.Context())
	expect(t, ref == "ghcr.io/kubemoot/kubemoot-operator:0.10.0" && why == "", "got %q %q", ref, why)
	in.operatorImage(t.Context())
	expect(t, calls == 1, "one read of the release list, got %d", calls)
	expect(t, auth == "", "the read is anonymous, sent %q", auth)
}

func TestOperatorImageWarnsOnARateLimitOrAnUnreachableGitHub(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		in, _ := githubRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
		ref, why := in.operatorImage(t.Context())
		expect(t, ref == "" && strings.Contains(why, "rate-limited"), "status %d: %q %q", status, ref, why)
		var notes []string
		d := &Deps{Platforms: lookup([]string{platformARM64}, nil), Notice: func(_, text string) { notes = append(notes, text) }}
		expect(t, !d.armRefused(t.Context(), in.operatorImage), "a rate limit goes on")
		expect(t, len(notes) == 1 && strings.Contains(notes[0], "rate-limited") && strings.Contains(notes[0], "going on"), "the note: %v", notes)
	}
	in, srv := githubRig(t, func(http.ResponseWriter, *http.Request) {})
	srv.Close()
	ref, why := in.operatorImage(t.Context())
	expect(t, ref == "" && strings.Contains(why, "could not be read"), "unreachable: %q %q", ref, why)
	in, _ = githubRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	_, why = in.operatorImage(t.Context())
	expect(t, strings.Contains(why, "could not be read"), "a server error: %q", why)
}

func TestOperatorImageWithAVersionReadsNothing(t *testing.T) {
	in, _ := githubRig(t, func(http.ResponseWriter, *http.Request) { t.Error("GitHub was asked") })
	in.O.Version = "0.9.0"
	ref, _ := in.operatorImage(t.Context())
	expect(t, ref == "ghcr.io/kubemoot/kubemoot-operator:0.9.0", "got %q", ref)
}

func TestReleaseLookupThatNeverAnswersIsBounded(t *testing.T) {
	done := make(chan struct{})
	in, _ := githubRig(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-done:
		}
	})
	defer close(done)
	start := time.Now()
	ref, why := in.operatorImage(t.Context())
	expect(t, ref == "" && why != "", "got %q %q", ref, why)
	expect(t, time.Since(start) < releaseLookupTimeout+3*time.Second, "bounded, took %v", time.Since(start))
}
