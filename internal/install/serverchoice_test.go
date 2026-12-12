package install

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/kubemoot/kmctl/internal/clierr"
)

const (
	remoteHostName = "gaming-pc:11434"
	menuOther      = "A model server at another address"
)

// remoteOllama serves an Ollama at gaming-pc:11434 and nothing else.
func remoteOllama() serveFunc {
	return func(host, path string) (string, bool) {
		if host == remoteHostName && path == "/api/tags" {
			return ollamaTags, true
		}
		return "", false
	}
}

func serverRig(t *testing.T, h http.RoundTripper, stdin string, o Options) (*Installer, *testDeps) {
	t.Helper()
	d := newTestDeps(t, depsOpts{http: h})
	return &Installer{D: d.Deps, UI: plainUI(d, stdin), O: o}, d
}

var roomy = MemoryReading{FreeMiB: 1 << 20}

func TestMenuOffersAnotherAddressWhenAServerWasFound(t *testing.T) {
	in, d := serverRig(t, hostRoutes(map[string]string{"/api/tags": ollamaTags}), "2\n", Options{})
	found := in.D.DetectHostServers(context.Background(), "", "")
	expect(t, len(found) == 1, "found %d", len(found))
	_, err := in.chooseModelServer(context.Background(), found, roomy)
	expect(t, err == nil, "err = %v", err)
	expectContains(t, d.out.String(), menuOther, "Ollama on this machine")
}

func TestMenuSaysNothingWasFoundAndOffersAnotherAddress(t *testing.T) {
	in, d := serverRig(t, hostRoutes(map[string]string{}), "2\n", Options{})
	choice, err := in.chooseModelServer(context.Background(), nil, roomy)
	expect(t, err == nil && choice.Host == nil, "choice %+v, err %v", choice, err)
	expectContains(t, flatten(d.out.String()), "No Ollama or OpenAI-compatible server answered on this machine", menuOther, "Install Ollama")
}

func TestABadAddressThenAGoodOne(t *testing.T) {
	// menu: the address option is 3 (Ollama, CPU, other); then a bad address, retry, a good one
	in, d := serverRig(t, remoteOllama(), "3\nnowhere:1\n1\n"+remoteHostName+"\n", Options{})
	choice, err := in.chooseModelServer(context.Background(), nil, roomy)
	expect(t, err == nil && choice.Host != nil, "choice %+v, err %v\n%s", choice, err, d.out)
	expect(t, choice.Host.URL == "http://"+remoteHostName && !choice.Host.Local(), "server %+v", choice.Host)
	expectContains(t, flatten(d.out.String()), "Nothing at http://nowhere:1 answered", "That address did not work.")
}

func TestABadAddressThenBackToTheMenuThenTheCPUModel(t *testing.T) {
	in, d := serverRig(t, remoteOllama(), "3\nnowhere:1\n2\n2\n", Options{})
	choice, err := in.chooseModelServer(context.Background(), nil, roomy)
	expect(t, err == nil && choice.Host == nil, "choice %+v, err %v\n%s", choice, err, d.out)
	expect(t, strings.Count(d.out.String(), "What should the crew's models run on?") >= 2, "the menu was not asked again:\n%s", d.out)
}

func TestAddressQuestionEndsWhenInputEnds(t *testing.T) {
	in, _ := serverRig(t, remoteOllama(), "3\nnowhere:1\n", Options{})
	_, err := in.chooseModelServer(context.Background(), nil, roomy)
	expect(t, err != nil, "the question must end with an error when stdin ends")
}

func TestNonInteractiveHonorsOllamaHost(t *testing.T) {
	in, _ := serverRig(t, remoteOllama(), "", Options{Yes: true, OllamaHost: "gaming-pc"})
	found := in.D.DetectHostServers(context.Background(), in.O.ModelEndpoint, in.O.OllamaHost)
	expect(t, len(found) == 1 && found[0].URL == "http://"+remoteHostName, "found %+v", found)
	choice, err := in.chooseModelServer(context.Background(), found, roomy)
	expect(t, err == nil && choice.Host != nil && choice.Host.URL == "http://"+remoteHostName, "choice %+v, err %v", choice, err)
}

func TestNonInteractiveWithoutAServerStillNamesTheEndpointFlag(t *testing.T) {
	in, _ := serverRig(t, remoteOllama(), "", Options{ModelServer: "host"})
	_, err := in.chooseModelServer(context.Background(), nil, roomy)
	ce, ok := clierr.As(err)
	expect(t, ok && strings.Contains(ce.Message+ce.Hint, "--model-endpoint"), "err = %v", err)
}

func TestARemoteEndpointIsUsedAsGiven(t *testing.T) {
	d := newTestDeps(t, depsOpts{})
	route, err := d.HostRoute(context.Background(), Target{New: true, Context: "kind-kubemoot"}, nil, "http://"+remoteHostName, false)
	expect(t, err == nil && route.URL == "http://"+remoteHostName, "route %+v, err %v", route, err)
}
