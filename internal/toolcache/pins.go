package toolcache

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// The pinned tools. Versions and checksums live only in this file. Each checksum is the SHA-256 of the file that is
// downloaded (helm: the archive; kind: the binary), copied from the publisher's own .sha256sum file.
//
// Pins of the CI scripts live beside them, each by version and sha256 or by digest: kubectl
// (.github/scripts/install-kubectl.sh), krew (scripts/krew-install-test.sh) and the krew-release-bot image
// (.github/scripts/run-krew-release-bot.sh, by digest, never by tag).
const (
	// renovate: datasource=github-releases depName=helm/helm
	helmVersion = "v4.3.3"
	// renovate: datasource=github-releases depName=kubernetes-sigs/kind
	kindVersion = "v0.33.0"

	helmBase = "https://get.helm.sh/"
	kindBase = "https://github.com/kubernetes-sigs/kind/releases/download/" + kindVersion + "/"
)

// Tool names, as the install code uses them.
const (
	Helm = "helm"
	Kind = "kind"
)

// Archive kinds.
const (
	archiveNone = ""
	archiveTgz  = "tgz"
	archiveZip  = "zip"
)

// pins is the table: tool, then "goos/goarch".
var pins = map[string]map[string]Source{
	Helm: {
		"linux/amd64":   helmSource("linux-amd64", archiveTgz, "6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656"),
		"linux/arm64":   helmSource("linux-arm64", archiveTgz, "4df87b2eb63600185b960efb3eb16524e4cc50a0165555943639fae4ca462637"),
		"darwin/amd64":  helmSource("darwin-amd64", archiveTgz, "5507653dc84c6df03802241446486777b421737ea15cf16f5bc59db8b31244fe"),
		"darwin/arm64":  helmSource("darwin-arm64", archiveTgz, "f9159afca8952e25e7fd4f9b74b07cb402b11a6c38c5366f930cfd2ef27f5462"),
		"windows/amd64": helmSource("windows-amd64", archiveZip, "ba71dfd72058f833fdbda342c8679afe934e5685b453c8adb5eea32ed56b8d18"),
		"windows/arm64": helmSource("windows-arm64", archiveZip, "1ceedde39647d3ea2a06d1d2af3ef0e9133834400948339243c0032fb6b0a074"),
	},
	Kind: {
		"linux/amd64":   kindSource("linux-amd64", "aee6151561422756b764a4ae28e7f44cda5af5a9eead3cc9985112b1de8d8e0d"),
		"linux/arm64":   kindSource("linux-arm64", "20022bee6cfcd5086cb7234d218e3454e6090022f2a8f55d1fa7fcf42c3867a2"),
		"darwin/amd64":  kindSource("darwin-amd64", "5a99f26f57246dc9319dd294803313197a0f34d33c525b3ea8b655db5916ece0"),
		"darwin/arm64":  kindSource("darwin-arm64", "0c8c7dbe5e23594a198b786c4bc13dacc101fa6196b0cb0b23a1ca44e61f4b4f"),
		"windows/amd64": kindSource("windows-amd64", "4b22adaa135368c5a465d56bbd8e520cbea87272a06ca00b6078e7b81515c9fc"),
	},
}

// scripts/update-tool-pins.sh rewrites the checksums by matching the literal shape of the helmSource( and kindSource(
// lines below: keep each pin on one line as helmSource("<platform>", <archive>, "<sum>") or kindSource("<platform>", "<sum>").
func helmSource(platform, archive, sum string) Source {
	ext := ".tar.gz"
	if archive == archiveZip {
		ext = ".zip"
	}
	return Source{Version: helmVersion, URL: helmBase + "helm-" + helmVersion + "-" + platform + ext,
		SHA256: sum, Archive: archive, Member: platform + "/helm"}
}

func kindSource(platform, sum string) Source {
	return Source{Version: kindVersion, URL: kindBase + "kind-" + platform, SHA256: sum, Archive: archiveNone}
}

// Version is the pinned release of tool ("v4.3.3"), or "" for a name kmoot does not pin.
func Version(tool string) string {
	switch tool {
	case Helm:
		return helmVersion
	case Kind:
		return kindVersion
	}
	return ""
}

// EnvName is the environment variable that names the person's own program for tool.
func EnvName(tool string) string { return "KUBEMOOT_" + strings.ToUpper(tool) }

// Override is the program the person named for tool in its environment variable, or "".
// A relative path is made absolute against the current directory, so the file that is checked is the file that runs: a
// bare name handed to exec would be searched for on PATH.
func Override(tool string) string {
	name := os.Getenv(EnvName(tool))
	if name == "" {
		return ""
	}
	if abs, err := filepath.Abs(name); err == nil {
		return abs
	}
	return name
}

// CheckOverride refuses an override that is not a regular file the person can run. It runs nothing.
func CheckOverride(tool string) error {
	path := Override(tool)
	if path == "" {
		return nil
	}
	st, err := os.Stat(path)
	switch {
	case err != nil:
		return fmt.Errorf("%s names %q, which cannot be read: %w", EnvName(tool), path, err)
	case !st.Mode().IsRegular():
		return fmt.Errorf("%s names %q, which is not a program file", EnvName(tool), path)
	case runtime.GOOS != "windows" && st.Mode().Perm()&0o111 == 0:
		return fmt.Errorf("%s names %q, which is not executable", EnvName(tool), path)
	}
	return nil
}
