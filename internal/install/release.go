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
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubemoot/kmctl/internal/clierr"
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
	body, status, err := c.get(ctx, c.base()+"/repos/"+releaseRepo+"/releases?per_page=100")
	if err != nil {
		return nil, offline(err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %d when asked for the Kubemoot releases", status)
	}
	var raw []ghRelease
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("cannot read the list of Kubemoot releases: %w", err)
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
	return Release{}, stop(fmt.Sprintf("Kubemoot %s does not publish installer manifests (%s on its release), which kmctl install needs.", version, manifestsAsset),
		fmt.Sprintf("The oldest release kmctl can install is %s. Pick %s or newer with --version.", oldest, oldest))
}

// Download fetches one asset, bounded by the download timeout.
func (c *Releases) Download(ctx context.Context, url string, timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body, status, err := c.get(ctx, url)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, fmt.Errorf("the download of %s did not finish in %s; raise --download-timeout", path.Base(url), timeout)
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
	hint := "Check the files yourself with: cosign verify-blob --bundle " + bundleAsset + " --certificate-identity-regexp '" + signerIdentity + "' --certificate-oidc-issuer " + signerIssuer + " " + checksumsAsset + ". To go on without verifying, pass --allow-unsigned."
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
	tr := tar.NewReader(zr)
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
		if err := unpackFile(tr, h.Name, dir); err != nil {
			return err
		}
	}
}

// unpackFile writes one archive entry under dir.
func unpackFile(r io.Reader, name, dir string) error {
	clean := path.Clean(name)
	if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("the manifests archive holds a path outside itself: %s", name)
	}
	target := filepath.Join(dir, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(r, maxDownload))
	if err != nil {
		return err
	}
	return os.WriteFile(target, data, 0o600)
}

// installerFiles are what the install reads from the manifests directory.
var installerFiles = []string{"nats-values.yaml", "operator-values.yaml", "ollama.yaml",
	"crew/moot.yaml", "crew/promptmodules.yaml", "crew/agents.yaml", "crew/crew.yaml"}

// CheckManifestsDir says what is missing from a manifests directory.
func CheckManifestsDir(dir string) error {
	var missing []string
	for _, f := range installerFiles {
		if info, err := os.Stat(filepath.Join(dir, filepath.FromSlash(f))); err != nil || info.IsDir() {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		return stop(fmt.Sprintf("The manifests directory %s lacks %s. Nothing was changed.", dir, strings.Join(missing, ", ")),
			"Point --manifests at the quickstart directory of a Kubemoot checkout.")
	}
	return nil
}
