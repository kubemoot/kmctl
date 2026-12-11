package install

import "testing"

func TestParseSourceSplitsSchemeHostAndPath(t *testing.T) {
	for _, tc := range []struct{ in, host, path, scheme string }{
		{"oci://ghcr.io/kubemoot", "ghcr.io", "kubemoot", "https"},
		{"oci+http://harbor.test/proj", "harbor.test", "proj", "http"},
	} {
		s := parseSource(tc.in)
		expect(t, s.host == tc.host && s.path == tc.path && s.scheme() == tc.scheme, "%s: %+v", tc.in, s)
	}
}

func TestIsDockerDesktopByContextOrByNodeNames(t *testing.T) {
	expect(t, isDockerDesktop("docker-desktop", false) && isDockerDesktop("kind-x", true), "either")
	expect(t, !isDockerDesktop("kind-x", false), "neither")
}
