package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubemoot/kmoot/internal/clierr"
	"github.com/kubemoot/kmoot/internal/version"
)

// A Kubemoot release on GitHub carries, besides its chart, the installer manifests this install applies,
// a checksums file over them and a Sigstore signature of that file. The manifests come from the same
// release as the chart, so what is installed is what was tested together.
const (
	githubAPI      = "https://api.github.com"
	releaseRepo    = "kubemoot/kubemoot"
	releaseTagPref = "operator-chart-v"
	manifestsAsset = "installer-manifests.tar.gz"
	checksumsAsset = "checksums.txt"
	bundleAsset    = "checksums.txt.sigstore.json"

	// DefaultDownloadTimeout is the safety net for each download (the manifests, the model).
	DefaultDownloadTimeout = 30 * time.Minute
	maxDownload            = 64 << 20
	maxUnpacked            = 16 << 20 // the whole archive, all entries together
	maxEntry               = 4 << 20
)

var (
	finalRe = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)
	rcRe    = regexp.MustCompile(`^\d+\.\d+\.\d+-rc\.\d+$`)
)

// Release is one Kubemoot release that publishes the installer manifests.
type Release struct {
	Version string
	Assets  map[string]string // asset name -> download URL
}

// Releases reads the Kubemoot releases from GitHub.
type Releases struct {
	HTTP *http.Client
	API  string // the API base; githubAPI when empty
	// AllowHosts, for tests, adds hosts a download may come from besides GitHub's.
	AllowHosts []string
}

// checkRedirect is the redirect policy of the release client: every hop is held to the same host rule as the
// first URL (https, GitHub only), at most ten of them, so a redirect cannot lead the download elsewhere.
func checkRedirect(extra []string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return checkHost(req.URL.String(), extra)
	}
}

// NewReleases is the real release client.
func NewReleases() *Releases {
	return &Releases{HTTP: &http.Client{CheckRedirect: checkRedirect(nil)}}
}

// checkHost refuses a download from anywhere but GitHub: the release asset URLs come from an API answer,
// and a hostile answer must not send the install elsewhere.
func checkHost(raw string, extra []string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != schemeHTTPS {
		return fmt.Errorf("refusing to download %q: not an https address", raw)
	}
	h := u.Hostname()
	if h == "github.com" || strings.HasSuffix(h, ".githubusercontent.com") || slices.Contains(extra, h) {
		return nil
	}
	return fmt.Errorf("refusing to download from %s: Kubemoot release files come from github.com", h)
}

type ghRelease struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (c *Releases) base() string {
	if c.API == "" {
		return githubAPI
	}
	return c.API
}

func (c *Releases) get(ctx context.Context, url string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload))
	return body, resp.StatusCode, err
}

// List is every final release that publishes the installer manifests, newest first. The asset's presence
// is the test: no version number is hardcoded as a floor.
func (c *Releases) List(ctx context.Context) ([]Release, error) {
	raw, err := c.fetchAll(ctx)
	if err != nil {
		return nil, err
	}
	var out []Release
	for _, g := range raw {
		if r, ok := g.release(); ok {
			out = append(out, r)
		}
	}
	slices.SortStableFunc(out, func(a, b Release) int { return compareFinal(b.Version, a.Version) })
	return out, nil
}

// releaseStatusError is an answer of GitHub that is not the list: 403 and 429 are its rate limits.
type releaseStatusError struct{ Status int }

func (e *releaseStatusError) Error() string {
	return fmt.Sprintf("GitHub answered %d when asked for the Kubemoot releases", e.Status)
}

// rateLimited says the answer was GitHub's limit on anonymous requests.
func (e *releaseStatusError) rateLimited() bool {
	return e.Status == http.StatusForbidden || e.Status == http.StatusTooManyRequests
}

// fetchAll reads the release list: finals, candidates and drafts alike; the callers choose.
func (c *Releases) fetchAll(ctx context.Context) ([]ghRelease, error) {
	body, status, err := c.get(ctx, c.base()+"/repos/"+releaseRepo+"/releases?per_page=100")
	if err != nil {
		return nil, offline(err)
	}
	if status != http.StatusOK {
		return nil, &releaseStatusError{Status: status}
	}
	var raw []ghRelease
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("cannot read the list of Kubemoot releases: %w", err)
	}
	return raw, nil
}

// FindCandidate is the published release candidate of one X.Y.Z-rc.N version: a GitHub prerelease on its rc
// tag that carries the installer manifests. A draft is refused, and so is a candidate nobody published. The
// newest-release choice never comes here: List skips every prerelease.
func (c *Releases) FindCandidate(ctx context.Context, version string) (Release, error) {
	raw, err := c.fetchAll(ctx)
	if err != nil {
		return Release{}, err
	}
	for _, g := range raw {
		if g.Tag != releaseTagPref+version {
			continue
		}
		if g.Draft {
			return Release{}, stop(fmt.Sprintf("The release candidate %s is a draft, not published. Nothing was changed.", version),
				"Ask a maintainer to publish the candidate, or use --source with --manifests for a registry you can reach.")
		}
		r := Release{Version: version, Assets: map[string]string{}}
		for _, a := range g.Assets {
			r.Assets[a.Name] = a.URL
		}
		if _, has := r.Assets[manifestsAsset]; has && g.Prerelease {
			return r, nil
		}
		break // the first tag match is the candidate: a duplicate tag is not looked for
	}
	return Release{}, candidateNotFound(version)
}

// candidateNotFound is the refusal for a candidate that is not published to GitHub.
func candidateNotFound(version string) error {
	return stop(fmt.Sprintf("The release candidate %s is not published (no GitHub prerelease with installer manifests). Nothing was changed.", version),
		"Ask a maintainer to publish the candidate, or use --source with --manifests for a registry you can reach.")
}

// release is the Release of a published final that carries the installer manifests.
func (g ghRelease) release() (Release, bool) {
	version, ok := strings.CutPrefix(g.Tag, releaseTagPref)
	if !ok || g.Draft || g.Prerelease || !finalRe.MatchString(version) {
		return Release{}, false
	}
	r := Release{Version: version, Assets: map[string]string{}}
	for _, a := range g.Assets {
		r.Assets[a.Name] = a.URL
	}
	_, has := r.Assets[manifestsAsset]
	return r, has
}

func offline(err error) error {
	return clierr.New("cannot reach GitHub for the Kubemoot release (offline?)", "Check your network. For an install without GitHub, pass --manifests DIR with --version.", err)
}

// compareFinal orders X.Y.Z versions numerically.
func compareFinal(a, b string) int {
	ma, mb := finalRe.FindStringSubmatch(a), finalRe.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return strings.Compare(a, b)
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(ma[i])
		y, _ := strconv.Atoi(mb[i])
		if x != y {
			return x - y
		}
	}
	return 0
}

// Find is the release of one final version, with the plain message when it has no installer manifests:
// it names the oldest version that does.
func (c *Releases) Find(ctx context.Context, version string) (Release, error) {
	all, err := c.List(ctx)
	if err != nil {
		return Release{}, err
	}
	for _, r := range all {
		if r.Version == version {
			return r, nil
		}
	}
	if len(all) == 0 {
		return Release{}, stop(fmt.Sprintf("Kubemoot %s has no installer manifests, and no Kubemoot release publishes them yet.", version),
			"Use --manifests DIR with the manifests of a Kubemoot checkout, or wait for the next release.")
	}
	oldest := all[len(all)-1].Version
	return Release{}, stop(fmt.Sprintf("Kubemoot %s does not publish installer manifests (%s on its release), which kubectl kmoot install needs.", version, manifestsAsset),
		fmt.Sprintf("The oldest release kmoot can install is %s. Pick %s or newer with --version.", oldest, oldest))
}

// Download fetches one asset, bounded by the download timeout.
func (c *Releases) Download(ctx context.Context, url string, timeout time.Duration) ([]byte, error) {
	if err := checkHost(url, c.AllowHosts); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, status, err := c.get(ctx, url)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("the download of %s did not finish in %s; raise --download-timeout", path.Base(url), timeout)
	case err != nil && strings.Contains(err.Error(), "refusing to download"):
		return nil, err
	case err != nil:
		return nil, offline(err)
	case status != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %d for %s", status, url)
	}
	return body, nil
}

// FetchManifests downloads the release's manifests and checksums, verifies the SHA-256 and the Sigstore
// signature (unless allowUnsigned), and unpacks them into dir. Any failure refuses.
func FetchManifests(ctx context.Context, c *Releases, v Verifier, rel Release, dir string, timeout time.Duration, allowUnsigned bool) error {
	tarball, err := c.Download(ctx, rel.Assets[manifestsAsset], timeout)
	if err != nil {
		return err
	}
	sums, err := fetchAsset(ctx, c, rel, checksumsAsset, timeout)
	if err != nil {
		return err
	}
	if err := checkSum(sums, manifestsAsset, tarball); err != nil {
		return stop(fmt.Sprintf("The manifests of Kubemoot %s do not match their checksum (%v). Nothing was changed.", rel.Version, err),
			"The download may be corrupt or tampered with. Try again; if it persists, report it.")
	}
	if !allowUnsigned {
		if err := checkSignature(ctx, c, v, rel, sums, timeout); err != nil {
			return err
		}
	}
	return unpack(tarball, dir)
}

func fetchAsset(ctx context.Context, c *Releases, rel Release, name string, timeout time.Duration) ([]byte, error) {
	url, ok := rel.Assets[name]
	if !ok {
		return nil, stop(fmt.Sprintf("The Kubemoot %s release has no %s. Nothing was changed.", rel.Version, name),
			"The release is incomplete; use another --version.")
	}
	return c.Download(ctx, url, timeout)
}

func checkSignature(ctx context.Context, c *Releases, v Verifier, rel Release, sums []byte, timeout time.Duration) error {
	hint := "Check the files yourself with: cosign verify-blob --bundle " + bundleAsset + " --certificate-identity '" + signerIdentity + "' --certificate-oidc-issuer " + signerIssuer + " " + checksumsAsset + ". To go on without verifying, pass --allow-unsigned."
	bundle, err := fetchAsset(ctx, c, rel, bundleAsset, timeout)
	if err != nil {
		return stop(fmt.Sprintf("The Kubemoot %s release has no signature (%s), so its manifests cannot be verified. Nothing was changed.", rel.Version, bundleAsset), hint)
	}
	if err := v.Verify(sums, bundle); err != nil {
		return stop(fmt.Sprintf("The signature of the Kubemoot %s manifests did not verify: %v. Nothing was changed.", rel.Version, err), hint)
	}
	return nil
}

// checkSum finds name in a sha256sum file and compares it with the bytes.
func checkSum(sums []byte, name string, data []byte) error {
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	for _, line := range strings.Split(string(sums), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			if strings.EqualFold(f[0], got) {
				return nil
			}
			return fmt.Errorf("expected %s, got %s", f[0], got)
		}
	}
	return fmt.Errorf("%s is not in %s", name, checksumsAsset)
}

// unpack extracts a tar.gz of plain files, refusing any path that leaves dir.
func unpack(tarball []byte, dir string) error {
	zr, err := gzip.NewReader(bytes.NewReader(tarball))
	if err != nil {
		return fmt.Errorf("the manifests archive is not a gzip file: %w", err)
	}
	tr := tar.NewReader(io.LimitReader(zr, maxUnpacked+1))
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("the manifests archive is damaged: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if total += h.Size; total > maxUnpacked {
			return fmt.Errorf("the manifests archive unpacks to more than %d MiB", maxUnpacked>>20)
		}
		if err := unpackFile(tr, h.Name, dir); err != nil {
			return err
		}
	}
}

// entryTarget maps an archive entry name to a file path under dir. It refuses, on every OS, a name
// with a backslash or NUL, an empty or dot name, and any name that is not local (absolute, a volume
// name, or climbing out with ..), then confirms the joined path stays inside dir.
func entryTarget(dir, name string) (string, error) {
	outside := fmt.Errorf("the manifests archive holds a path outside itself: %s", name)
	if strings.ContainsAny(name, "\\\x00") || hasVolumeName(name) {
		return "", outside
	}
	clean := path.Clean(name)
	local := filepath.FromSlash(clean)
	if clean == "." || path.IsAbs(clean) || !filepath.IsLocal(local) {
		return "", outside
	}
	target := filepath.Join(dir, local)
	rel, err := filepath.Rel(dir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", outside
	}
	return target, nil
}

// hasVolumeName reports a Windows drive prefix such as C:, refused on every OS so an archive
// unpacks the same everywhere.
func hasVolumeName(name string) bool {
	if len(name) < 2 || name[1] != ':' {
		return false
	}
	c := name[0] | 0x20
	return c >= 'a' && c <= 'z'
}

// unpackFile writes one archive entry under dir.
func unpackFile(r io.Reader, name, dir string) error {
	target, err := entryTarget(dir, name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(r, maxEntry+1))
	if err != nil {
		return err
	}
	if len(data) > maxEntry {
		return fmt.Errorf("%s in the manifests archive is larger than %d MiB", name, maxEntry>>20)
	}
	return os.WriteFile(target, data, 0o600)
}

// installerFiles are what the install reads from the manifests directory.
var installerFiles = []string{natsChartFile, "nats-values.yaml", "operator-values.yaml", "ollama.yaml",
	"models.yaml", "crew/moot.yaml", "crew/promptmodules.yaml", "crew/agents.yaml", "crew/crew.yaml"}

// missingManifests lists the installer files a manifests directory lacks.
func missingManifests(dir string) []string {
	var missing []string
	for _, f := range installerFiles {
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil || info.IsDir() {
			missing = append(missing, f)
		}
	}
	return missing
}

// CheckManifestsDir says what is missing from a manifests directory.
func CheckManifestsDir(dir string) error {
	if missing := missingManifests(dir); len(missing) > 0 {
		return stop(fmt.Sprintf("The manifests directory %s lacks %s. Nothing was changed.", dir, strings.Join(missing, ", ")),
			"Point --manifests at the quickstart directory of a Kubemoot checkout.")
	}
	return nil
}

var pathVersionRe = regexp.MustCompile(`\d+\.\d+\.\d+(?:-rc\.\d+)?`)

// manifestsMismatch is the refusal for a manifests directory of another Kubemoot release than the one
// this kmoot installs: it names the version asked for, the version found (read from the directory's
// path, when it carries one) and how to get matching manifests.
func (o Options) manifestsMismatch(missing []string) error {
	want := "a current release"
	if o.Version != "" {
		want = "release " + o.Version
	}
	found := "not stated by the directory's name"
	if all := pathVersionRe.FindAllString(o.Manifests, -1); len(all) > 0 {
		found = all[len(all)-1]
	}
	return stop(fmt.Sprintf("The manifests in %s are not the ones this kmoot (%s) installs: it expects the manifests of %s of Kubemoot, and this directory (version %s) lacks %s. Nothing was changed.",
		o.Manifests, version.Version, want, found, strings.Join(missing, ", ")),
		"Leave out --manifests to download the matching ones, or check out that release's tag of the Kubemoot repository and point --manifests at its quickstart directory.")
}
