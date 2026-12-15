package install

import "testing"

const (
	wantLocal11434 = "http://localhost:11434"
	wantLocal11435 = "http://localhost:11435"
	port11435      = "0.0.0.0:11435"
	loopback11434  = "127.0.0.1:11434"
	gamingPC       = "http://gaming-pc:11434"
)

func TestOllamaHostURL(t *testing.T) {
	cases := []struct {
		name, value, want string
		ok                bool
	}{
		{"empty", "", "", false},
		{"blank", "   ", "", false},
		{"any address", "0.0.0.0", wantLocal11434, true},
		{"any address with port", port11435, wantLocal11435, true},
		{"any address v6", "[::]", wantLocal11434, true},
		{"port only", ":11436", "http://localhost:11436", true},
		{"host only", "gaming-pc", gamingPC, true},
		{"host and port", "gaming-pc:9999", "http://gaming-pc:9999", true},
		{"ip", "192.168.1.20", "http://192.168.1.20:11434", true},
		{"http with port", "http://gaming-pc:11434", gamingPC, true},
		{"http without port is port 80", "http://gaming-pc", "http://gaming-pc:80", true},
		{"https without port is 443", "https://ollama.example.org", "https://ollama.example.org:443", true},
		{"https with port and path", "https://gaming-pc:8443/api", "https://gaming-pc:8443", true},
		{"bad port falls back", "gaming-pc:notaport", gamingPC, true},
		{"double quotes", `"gaming-pc:9999"`, "http://gaming-pc:9999", true},
		{"single quotes", "'0.0.0.0'", wantLocal11434, true},
		{"only quotes", `""`, "", false},
		{"unknown scheme", "ftp://gaming-pc", "", false},
		{"garbage with spaces", "not a host", "", false},
		{"garbage with user info", "user@host", "", false},
	}
	for _, c := range cases {
		got, ok := OllamaHostURL(c.value)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: OllamaHostURL(%q) = %q, %v; want %q, %v", c.name, c.value, got, ok, c.want, c.ok)
		}
	}
}

func TestParseServerAddress(t *testing.T) {
	good := map[string]string{
		"gaming-pc":                gamingPC,
		" 192.168.1.20:8000 ":      "http://192.168.1.20:8000",
		"http://gaming-pc:8000/":   "http://gaming-pc:8000",
		"https://models.lan":       "https://models.lan",
		"http://gaming-pc:8000/v1": "http://gaming-pc:8000",
	}
	for typed, want := range good {
		if got, err := ParseServerAddress(typed); err != nil || got != want {
			t.Errorf("ParseServerAddress(%q) = %q, %v; want %q", typed, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "ftp://x", "http://", "two words", "://x", "\x1d", "host\x00name", "ho\x7fst"} {
		if got, err := ParseServerAddress(bad); err == nil {
			t.Errorf("ParseServerAddress(%q) = %q, want an error", bad, got)
		}
	}
}

// --model-endpoint goes through the same parser as a typed address.
func TestEndpointFlagIsParsedLikeATypedAddress(t *testing.T) {
	got := probeAddresses("gaming-pc", gamingPC)
	expect(t, len(got) == 1 && got[0] == gamingPC, "got %v", got)
	expect(t, (Options{ModelEndpoint: "ftp://x"}).validate() != nil, "a bad endpoint must be refused up front")
	expect(t, (Options{ModelEndpoint: "gaming-pc:8000"}).validate() == nil, "a host:port endpoint is fine")
}

func TestProbeAddressesOrderAndDedupe(t *testing.T) {
	cases := []struct {
		name, override, env string
		want                []string
	}{
		{"defaults", "", "", defaultProbes},
		{"endpoint alone", "http://gpu:9000/", gamingPC, []string{"http://gpu:9000"}},
		{"env first", "", "gaming-pc", append([]string{gamingPC}, defaultProbes...)},
		{"env equal to a default is listed once", "", loopback11434, []string{"http://" + loopback11434, defaultProbes[1]}},
		{"any address is this machine", "", "0.0.0.0", defaultProbes},
		{"env on another local port", "", port11435, append([]string{wantLocal11435}, defaultProbes...)},
		{"garbage env is ignored", "", "not a host", defaultProbes},
	}
	for _, c := range cases {
		got := probeAddresses(c.override, c.env)
		if len(got) != len(c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: %v, want %v", c.name, got, c.want)
			}
		}
	}
}
