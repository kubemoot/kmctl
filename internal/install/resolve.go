package install

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"charm.land/huh/v2"
)

// Opt-ins: each loosens a check, is never on by default and never inferred from the version string. Each
// prints one warning naming what was not verified, goes into the record, and shows in --dry-run.
const (
	optSource       = "source"
	optUnsigned     = "allow-unsigned"
	optInsecure     = "insecure-registry"
	optManifestsDir = "manifests-dir"
)

// OptIns is the list of opt-ins in effect, in a fixed order.
func (o Options) OptIns() []string {
	var out []string
	for _, c := range []struct {
		on   bool
		name string
	}{{o.Source != "", optSource}, {o.Manifests != "", optManifestsDir}, {o.AllowUnsigned, optUnsigned}, {o.InsecureRegistry, optInsecure}} {
		if c.on {
			out = append(out, c.name)
		}
	}
	return out
}

// optWarning is the one line that names what an opt-in leaves unchecked.
func (o Options) optWarning(name string) string {
	switch name {
	case optSource:
		return "WARNING: --source " + o.Source + ": the charts and images come from there, not from the public Kubemoot release; they were not verified."
	case optManifestsDir:
		return "WARNING: --manifests " + o.Manifests + ": the manifests were not checked against a Kubemoot release (no checksum, no signature)."
	case optUnsigned:
		return "WARNING: --allow-unsigned: the signature of the downloaded manifests was not verified."
	}
	return "WARNING: --insecure-registry: the registry connection is plain HTTP or not verified; the images and charts it serves are unauthenticated."
}

// Resolved is where the release's pieces come from.
type Resolved struct {
	Version      string // the Kubemoot release; "" only with --manifests and a local chart
	Chart        string // the operator chart
	ManifestsDir string
}

// readiness, download and ask are the timeouts, each the flag's value or its default.
func (o Options) readiness() time.Duration {
	return orDuration(o.ReadinessTimeout, DefaultReadinessTimeout)
}
func (o Options) download() time.Duration {
	return orDuration(o.DownloadTimeout, DefaultDownloadTimeout)
}
func (o Options) askTimeout() time.Duration {
	return orDuration(o.AskTimeout, DefaultAskTimeout)
}

func orDuration(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// checkSourceFlags refuses the combinations that would loosen a check without being asked to.
func (o Options) checkSourceFlags() error {
	if err := o.checkSource(); err != nil {
		return err
	}
	switch {
	case rcRe.MatchString(o.Version) && o.Source == "":
		return stop("Release candidate "+o.Version+" is not on the public sources. Nothing was changed.",
			"Release candidates live in a registry you name: --source oci://HOST/PROJECT, with --manifests DIR (a Kubemoot checkout at the candidate's commit).")
	case o.Version != "" && !finalRe.MatchString(o.Version) && !rcRe.MatchString(o.Version):
		return stop(fmt.Sprintf("--version %q is not a Kubemoot version. Nothing was changed.", o.Version), "Use X.Y.Z, or X.Y.Z-rc.N with --source.")
	}
	return nil
}

// checkSource refuses a --source that is not an OCI registry, or plain HTTP without --insecure-registry.
func (o Options) checkSource() error {
	switch {
	case strings.HasPrefix(o.Source, "oci+http://") && !o.InsecureRegistry:
		return stop("--source "+o.Source+" is plain HTTP. Nothing was changed.", "Pass --insecure-registry to allow it.")
	case o.Source != "" && !strings.HasPrefix(o.Source, "oci://") && !strings.HasPrefix(o.Source, "oci+http://"):
		return stop("--source "+o.Source+" is not an OCI registry address. Nothing was changed.", "Use oci://HOST/PROJECT (the project that holds charts/kubemoot-operator and the images).")
	}
	return nil
}

// chartRef is the operator chart: --chart, else the one under --source, else the published one.
func (o Options) chartRef() string {
	switch {
	case o.Chart != "":
		return o.Chart
	case o.Source != "":
		return strings.Replace(strings.TrimSuffix(o.Source, "/"), "oci+http://", "oci://", 1) + "/charts/kubemoot-operator"
	}
	return DefaultChart
}

// resolve decides the release and gets its manifests, before anything changes: the version (a flag,
// the form's choice or the newest final), the verified manifests, and the chart.
func (in *Installer) resolve(ctx context.Context, tmp string) (Resolved, error) {
	o := in.O
	if err := o.checkSourceFlags(); err != nil {
		return Resolved{}, err
	}
	res := Resolved{Version: o.Version, Chart: o.chartRef()}
	if o.Manifests != "" {
		if missing := missingManifests(o.Manifests); len(missing) > 0 {
			return res, o.manifestsMismatch(missing)
		}
		res.ManifestsDir = o.Manifests
		in.UI.Printf("%s\n", in.banner(res))
		return res, nil
	}
	if rcRe.MatchString(o.Version) {
		return res, stop("The manifests of release candidate "+o.Version+" are not published. Nothing was changed.",
			"Pass --manifests DIR: the quickstart directory of a Kubemoot checkout at the candidate's commit.")
	}
	rel, how, err := in.pickRelease(ctx)
	if err != nil {
		return res, err
	}
	res.Version = rel.Version
	res.ManifestsDir = filepath.Join(tmp, "manifests")
	in.UI.Printf("%s\n", in.banner(res))
	if how != "" {
		in.UI.Decided("Kubemoot version", rel.Version, how)
	}
	in.UI.Printf("Downloading and verifying its installer manifests\n")
	err = FetchManifests(ctx, in.D.Releases, in.D.Verifier, rel, res.ManifestsDir, o.download(), o.AllowUnsigned)
	return res, err
}

// pickRelease is the release --version names, the form's choice, or the newest final. how says how it was
// decided when nobody was asked, for the line that names the decision.
func (in *Installer) pickRelease(ctx context.Context) (rel Release, how string, err error) {
	if in.O.Version != "" {
		rel, err = in.D.Releases.Find(ctx, in.O.Version)
		return rel, "set by --version", err
	}
	all, err := in.D.Releases.List(ctx)
	if err != nil {
		return Release{}, "", err
	}
	if len(all) == 0 {
		return Release{}, "", stop("No Kubemoot release publishes installer manifests yet. Nothing was changed.", "Pass --manifests DIR, or wait for the next release.")
	}
	choice := all[0].Version
	if in.UI.Plain || in.O.Yes {
		return all[0], "the newest release; set with --version", nil
	}
	if err := in.UI.Ask([]Question{versionQuestion(all, &choice)}); err != nil {
		return Release{}, "", err
	}
	for _, r := range all {
		if r.Version == choice {
			return r, "", nil
		}
	}
	return all[0], "", nil
}

// recentVersions is how many releases the version choice lists.
const recentVersions = 5

// versionQuestion is the form's version choice: the last few finals, the newest first and preselected, so
// Enter accepts it.
func versionQuestion(all []Release, choice *string) Question {
	n := min(len(all), recentVersions)
	opts := make([]huh.Option[string], 0, n)
	for i, r := range all[:n] {
		label := "Kubemoot " + r.Version
		if i == 0 {
			label += " (newest)"
		}
		opts = append(opts, huh.NewOption(label, r.Version))
	}
	return Question{
		ID: "version", Hint: "--version X.Y.Z", Default: 1,
		Answered: func() bool { return false },
		Field: func() huh.Field {
			return huh.NewSelect[string]().Title("Which Kubemoot version?").Options(opts...).Value(choice)
		},
	}
}

// release resolves the version, gets and verifies its manifests, reads them into memory, and prints one
// warning line for each opt-in in effect.
func (in *Installer) release(ctx context.Context, tmp string) (Resolved, map[string]string, error) {
	res, err := in.resolve(ctx, tmp)
	if err != nil {
		return res, nil, err
	}
	files := map[string]string{}
	for _, f := range installerFiles {
		data, err := os.ReadFile(filepath.Join(res.ManifestsDir, filepath.FromSlash(f)))
		if err != nil {
			return res, nil, stop("The manifests lack "+f+". Nothing was changed.", "Use another --version, or fix the --manifests directory.")
		}
		files[f] = string(data)
	}
	for _, name := range in.O.OptIns() {
		in.UI.Printf("%s\n", in.O.optWarning(name))
	}
	return res, files, nil
}

// optInText says the opt-ins in effect in words, or "" when there are none.
func (o Options) optInText() string {
	var parts []string
	for _, name := range o.OptIns() {
		switch name {
		case optSource:
			parts = append(parts, "you passed --source: the charts and images are not the public release")
		case optManifestsDir:
			parts = append(parts, "you passed --manifests: unsigned manifests, not checked against a release")
		case optUnsigned:
			parts = append(parts, "you passed --allow-unsigned: the manifests' signature was not verified")
		case optInsecure:
			parts = append(parts, "you passed --insecure-registry: the registry is plain HTTP or not verified")
		}
	}
	return strings.Join(parts, "; ")
}

// dryRun prints what the install would do, after every check, and stops.
func (in *Installer) dryRun(t Target, m ModelChoice, res Resolved) {
	what := "a small CPU model run in the cluster"
	if m.Host != nil {
		what = m.Host.Label + " on this machine"
	}
	checked := "downloaded, checksum and signature verified"
	switch {
	case in.O.Manifests != "":
		checked = "read from " + in.O.Manifests + ", not verified"
	case in.O.AllowUnsigned:
		checked = "downloaded, checksum verified, signature not verified"
	}
	lines := []string{
		"Cluster:      " + t.Where(),
		"Model server: " + what,
		"Kubemoot:     " + strings.TrimPrefix(in.kubemootText(res), "Kubemoot ") + " (chart " + res.Chart + ")",
		"Manifests:    " + checked,
		"",
		"It would create: the namespaces kubemoot, nats, cnpg-system and hello, the releases nats,",
		"cnpg and kubemoot-operator, the hello Moot and its crew, and a record under " + in.D.StateDir + ".",
		"It would " + in.modelDryRun(m) + ".",
	}
	if words := in.O.optInText(); words != "" {
		lines = append(lines, "", "Not verified: "+words)
	}
	in.UI.Box("Dry run: nothing was changed", lines...)
}

// modelDryRun says what the install would do with the model: download it, and write the model file.
func (in *Installer) modelDryRun(m ModelChoice) string {
	text := "write the model file " + in.D.ModelFilePath()
	if p := m.Pick; p.CopyCreate {
		text = fmt.Sprintf("create the model %s from %s with num_ctx %d, then %s", p.Primary(), p.Base, p.Context, text)
	}
	if m.Pick.Pull && m.Host != nil {
		text = fmt.Sprintf("download %s to Ollama at %s (%s), then %s", m.Pick.PullName(), m.Host.URL, m.Pick.DownloadText(), text)
	}
	return text
}
