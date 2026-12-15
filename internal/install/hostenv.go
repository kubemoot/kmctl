package install

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Ollama's own defaults for OLLAMA_HOST, which `ollama serve` and the ollama client both read.
const (
	ollamaDefaultPort = "11434"
	schemeHTTP        = "http"
	schemeHTTPS       = "https"
	schemeSeparator   = "://"
	thisMachine       = "localhost"
	maxPort           = 65535
)

// OllamaHostURL is the address this machine reaches the Ollama named by the OLLAMA_HOST value at, read
// the way Ollama reads it: a bare host, host:port or a URL, with or without a scheme. A missing scheme
// is http; a missing host is this machine; a missing or invalid port is 11434 for a bare host and the
// scheme's own port (80, 443) for a URL. A server that listens on every address (0.0.0.0, ::) or on
// none named is reached on this machine. ok is false for an empty value or one that names no address.
func OllamaHostURL(value string) (string, bool) {
	s := strings.Trim(strings.TrimSpace(value), "\"'") // Ollama trims quotes too
	if s == "" {
		return "", false
	}
	scheme, hostport, hasScheme := strings.Cut(s, schemeSeparator)
	defaultPort := ollamaDefaultPort
	switch {
	case !hasScheme:
		scheme, hostport = schemeHTTP, s
	case scheme == schemeHTTP:
		defaultPort = "80"
	case scheme == schemeHTTPS:
		defaultPort = "443"
	default:
		return "", false
	}
	hostport, _, _ = strings.Cut(hostport, "/")
	host, port := splitHostPort(hostport, defaultPort)
	if strings.ContainsAny(host, " \t@?#%") {
		return "", false
	}
	base := scheme + schemeSeparator + net.JoinHostPort(clientHost(host), port)
	if u, err := url.Parse(base); err != nil || u.Hostname() == "" {
		return "", false // a control character or another byte no URL can carry
	}
	return base, true
}

// splitHostPort is the host and port of hostport, with the default port when it names none or a bad one.
func splitHostPort(hostport, defaultPort string) (host, port string) {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		host, port = strings.Trim(hostport, "[]"), defaultPort
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > maxPort {
		port = defaultPort
	}
	return host, port
}

// clientHost is the name a client uses for a server bound to host: an unspecified address (0.0.0.0, ::)
// and the empty host are this machine.
func clientHost(host string) string {
	if host == "" {
		return thisMachine
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		return thisMachine
	}
	return host
}

// ParseServerAddress turns what a person typed into a base URL to probe: a URL as given, or a bare
// host or host:port taken as http, with Ollama's port when it names none. Any DNS name or address is
// accepted; an error says what is wrong in words for the person.
func ParseServerAddress(typed string) (string, error) {
	s := strings.TrimSpace(typed)
	if s == "" {
		return "", errEmptyAddress
	}
	if !strings.Contains(s, schemeSeparator) {
		base, ok := OllamaHostURL(s)
		if !ok {
			return "", errBadAddress(typed)
		}
		return base, nil
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) || u.Hostname() == "" {
		return "", errBadAddress(typed)
	}
	return strings.TrimRight(u.Scheme+schemeSeparator+u.Host, "/"), nil
}

var errEmptyAddress = errors.New("type an address, for example http://gaming-pc:11434")

func errBadAddress(typed string) error {
	return fmt.Errorf("%q is not an address: use a host name or IP with an optional port, or an http:// or https:// URL", strings.TrimSpace(typed))
}
