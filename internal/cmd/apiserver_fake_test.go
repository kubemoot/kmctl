package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/kubemoot/kmctl/internal/client"
)

// fakeAPIServer is an in-memory stand-in for the Kubernetes API server: discovery
// for the kubemoot.ai group, reads and writes of its resources, Services, and the
// service proxy. Commands run against it end to end through a kubeconfig, so the
// tests cover the path from flags to clients to output that the fake dynamic
// client skips.
type fakeAPIServer struct {
	mu            sync.Mutex
	objs          map[string]map[string]any   // by objKey
	services      map[string][]map[string]any // by namespace
	events        map[string][]map[string]any // core Events, by namespace
	proxy         map[string]http.HandlerFunc // by "<service>/<path>"
	tokenRequests []string                    // each TokenRequest served: "<ns>/<name> <body>"
	denyTokens    bool                        // a TokenRequest is forbidden
	noKubemoot    bool                        // the cluster does not serve kubemoot.ai
	warning       string                      // when set, every answer carries this as a Warning header
	missingNS     map[string]bool             // namespaces that do not exist: a write or read there is a 404 for the namespace
	resourceVer   int                         // the last resourceVersion handed out
	// react, when set, stands in for the operator: it sees each object the server
	// stores on create or apply and may change it (set a status) before it is stored.
	react func(obj map[string]any)
	// refuse, when set, answers a request with an error Status instead of
	// serving it: it returns the HTTP code and message, or 0 to serve the request.
	refuse func(r *http.Request) (code int, message string)

	// reports, when set, serves the operator's aggregated report API through the API server
	// (its discovery document is served for it).
	reports http.HandlerFunc
	// reportsProbes counts the discovery requests the aggregated report API answered.
	reportsProbes int

	// openErr, when set, fails every port-forward to a Service.
	openErr error

	srv        *httptest.Server // the API server, over TLS so client-go keeps a kubeconfig token
	gw         *httptest.Server // the same handlers over HTTP, for the gateway clients that need no CA
	kubeconfig string
}

// openService stands in for the port-forward to a Service: the base URL it returns
// is the fake's service proxy for that Service, which serves the s.proxy handlers.
func (s *fakeAPIServer) openService(_ context.Context, namespace, service, port string) (string, func(), error) {
	if s.openErr != nil {
		return "", nil, s.openErr
	}
	return s.gw.URL + "/api/v1/namespaces/" + namespace + "/services/" + service + ":" + port + "/proxy", func() {}, nil
}

// kubemootKinds maps each kubemoot.ai resource the fake serves to its kind.
var kubemootKinds = map[string]string{
	"crews":                  "Crew",
	"agents":                 "Agent",
	"promptmodules":          "PromptModule",
	"modelservers":           "ModelServer",
	"models":                 "Model",
	"crewfitnesssuites":      "CrewFitnessSuite",
	"crewfitnesses":          "CrewFitness",
	"kubemootconfigs":        "KubemootConfig",
	"moots":                  "Moot",
	"crewschedulingpolicies": "CrewSchedulingPolicy",
	"mcpservers":             "MCPServer",
	"mcpgateways":            "MCPGateway",
}

const (
	kubemootAPIPath = "/apis/kubemoot.ai/v1alpha1"
	reportsAPIPath  = client.ReportsAPIPath
)

// contextNS is the namespace of the kubeconfig's current context.
const contextNS = "team-a"

// contextMoot is the cluster-scoped Moot that owns contextNS: named for its project, not for its namespace.
const contextMoot = "project"

// newFakeAPIServer starts a fake API server and writes a kubeconfig whose current
// context points at it with namespace contextNS.
func newFakeAPIServer(t *testing.T) *fakeAPIServer {
	t.Helper()
	s := &fakeAPIServer{
		objs:     map[string]map[string]any{},
		services: map[string][]map[string]any{},
		proxy:    map[string]http.HandlerFunc{},
	}
	s.srv = httptest.NewTLSServer(s)
	t.Cleanup(s.srv.Close)
	s.gw = httptest.NewServer(s)
	t.Cleanup(s.gw.Close)
	s.kubeconfig = filepath.Join(t.TempDir(), "kubeconfig")
	kc := `apiVersion: v1
kind: Config
clusters:
- name: fake
  cluster:
    server: ` + s.srv.URL + `
    insecure-skip-tls-verify: true
users:
- name: fake
  user:
    token: fake-token
contexts:
- name: fake
  context:
    cluster: fake
    user: fake
    namespace: ` + contextNS + `
current-context: fake
`
	if err := os.WriteFile(s.kubeconfig, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}
	// Every namespace with a crew has a Moot, cluster scoped, found by status.namespace; a test that
	// needs another replaces this one.
	s.add("moots", "", contextMoot, map[string]any{
		"status": map[string]any{"namespace": contextNS, "doorAddress": "http://moot-door." + contextNS + ".svc.cluster.local"},
	})
	return s
}

// kmctl runs one kmctl command line against the server and returns what it wrote
// to stdout and stderr.
func (s *fakeAPIServer) kmctl(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	return s.kmctlWithInput(t, "", args...)
}

// add stores a kubemoot.ai object, keyed by its resource, namespace, and name.
func (s *fakeAPIServer) add(plural, ns, name string, fields map[string]any) {
	obj := map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1",
		"kind":       kubemootKinds[plural],
		"metadata":   map[string]any{"name": name, "namespace": ns, "creationTimestamp": "2026-01-01T00:00:00Z"},
	}
	for k, v := range fields {
		obj[k] = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objs[objKey(plural, ns, name)] = obj
}

// addMoot stores the context namespace's Moot, with the door address the operator reports, and
// serves the Moot's door the way the crew gateways already registered are served: every handler
// registered for demo (under demo-discussion, where the tests register handlers) answers at moot-door too, as the door serves each crew
// at /api/v1/discussions/<crew>. Register the gateway before calling it.
func (s *fakeAPIServer) addMoot(fields map[string]any) {
	fields["status"] = map[string]any{"namespace": contextNS, "doorAddress": "http://moot-door." + contextNS + ".svc.cluster.local"}
	s.add("moots", "", contextMoot, fields)
	s.mirrorDoor()
}

// setProxy registers the handler for a service-proxy route. The tests set routes while the server
// goroutines read them, so the write takes the server's lock, as the read in serveProxy does.
func (s *fakeAPIServer) setProxy(key string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proxy[key] = h
}

// mirrorDoor serves the handlers registered for demo's own gateway at the Moot's door as well.
// Call it again after a handler is replaced.
func (s *fakeAPIServer) mirrorDoor() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, h := range s.proxy {
		if rest, ok := strings.CutPrefix(key, "demo-discussion/"); ok {
			s.proxy["moot-door/"+rest] = h
		}
	}
}

// get returns a kubemoot.ai object stored in the context's namespace, or nil.
func (s *fakeAPIServer) get(plural, name string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.objs[objKey(plural, contextNS, name)]
}

func objKey(plural, ns, name string) string { return plural + "/" + ns + "/" + name }

func (s *fakeAPIServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.refuse != nil {
		if code, msg := s.refuse(r); code != 0 {
			writeStatus(w, code, http.StatusText(code), msg)
			return
		}
	}
	p := r.URL.Path
	if s.warning != "" {
		w.Header().Add("Warning", `299 - "`+s.warning+`"`)
	}
	if doc, ok := s.discovery()[p]; ok {
		writeJSON(w, http.StatusOK, doc)
		return
	}
	switch {
	case s.reports != nil && strings.HasPrefix(p, reportsAPIPath):
		s.serveReports(w, r)
	case strings.HasPrefix(p, kubemootAPIPath+"/") && !s.noKubemoot:
		s.serveKubemoot(w, r, strings.TrimPrefix(p, kubemootAPIPath+"/"))
	case strings.HasPrefix(p, "/api/v1/namespaces/"):
		s.serveCore(w, r, strings.Split(strings.TrimPrefix(p, "/api/v1/namespaces/"), "/"))
	default:
		writeStatus(w, http.StatusNotFound, "NotFound", "no route for "+p)
	}
}

// serveReports serves the aggregated report API: its discovery document, and the reports.
func (s *fakeAPIServer) serveReports(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == reportsAPIPath {
		s.reportsProbes++
		writeJSON(w, http.StatusOK, map[string]any{"kind": "APIResourceList", "groupVersion": "reports.kubemoot.ai/v1alpha1", "resources": []any{}})
		return
	}
	if r.URL.Path == reportsAPIPath+"/moots" {
		s.serveMootReport(w)
		return
	}
	s.reports(w, r)
}

// serveMootReport serves the report API's Moot list: every Moot the fake holds, as a person who may
// view each Moot's namespace sees it (the operator's SubjectAccessReview is not modelled).
func (s *fakeAPIServer) serveMootReport(w http.ResponseWriter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := []string{}
	for key := range s.objs {
		if strings.HasPrefix(key, "moots/") {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	items := make([]any, 0, len(keys))
	for _, key := range keys {
		items = append(items, s.objs[key])
	}
	writeJSON(w, http.StatusOK, map[string]any{"apiVersion": "reports.kubemoot.ai/v1alpha1", "kind": "MootList", "items": items})
}

// discovery returns the discovery documents by path: the server version, the
// core group, and the kubemoot.ai group unless the cluster lacks it.
func (s *fakeAPIServer) discovery() map[string]any {
	groups := []any{}
	docs := map[string]any{
		"/version": map[string]any{"major": "1", "minor": "33", "gitVersion": "v1.33.1"},
		"/api":     map[string]any{"kind": "APIVersions", "versions": []string{"v1"}},
		"/api/v1": map[string]any{"kind": "APIResourceList", "groupVersion": "v1", "resources": []any{
			map[string]any{"name": "services", "singularName": "service", "namespaced": true, "kind": "Service", "verbs": []string{"get", "list"}},
		}},
	}
	if !s.noKubemoot {
		gv := map[string]any{"groupVersion": "kubemoot.ai/v1alpha1", "version": "v1alpha1"}
		groups = append(groups, map[string]any{"name": "kubemoot.ai", "versions": []any{gv}, "preferredVersion": gv})
		docs[kubemootAPIPath] = kubemootResourceList()
	}
	docs["/apis"] = map[string]any{"kind": "APIGroupList", "apiVersion": "v1", "groups": groups}
	return docs
}

func kubemootResourceList() map[string]any {
	resources := []any{}
	for plural, kind := range kubemootKinds {
		resources = append(resources, map[string]any{
			"name": plural, "singularName": strings.ToLower(kind), "namespaced": plural != "moots", "kind": kind,
			"verbs": []string{"get", "list", "create", "patch", "delete"},
		})
	}
	return map[string]any{"kind": "APIResourceList", "groupVersion": "kubemoot.ai/v1alpha1", "resources": resources}
}

// serveKubemoot serves namespaces/<ns>/<plural>[/<name>] and <plural> (every namespace).
func (s *fakeAPIServer) serveKubemoot(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.Split(rest, "/")
	ns := ""
	if len(parts) >= 3 && parts[0] == "namespaces" {
		ns, parts = parts[1], parts[2:]
	}
	plural, name := parts[0], ""
	if len(parts) > 1 {
		name = parts[1]
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.missingNS[ns] {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"kind": "Status", "apiVersion": "v1", "status": "Failure", "message": `namespaces "` + ns + `" not found`,
			"reason": "NotFound", "code": http.StatusNotFound, "details": map[string]any{"name": ns, "kind": "namespaces"},
		})
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.readSelected(w, plural, ns, name, r.URL.Query().Get("labelSelector"))
	case http.MethodPost:
		s.create(w, r, plural, ns)
	case http.MethodPatch:
		s.apply(w, r, plural, ns)
	case http.MethodDelete:
		s.remove(w, r, plural, ns, name)
	default:
		writeStatus(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method)
	}
}

// readSelected reads one object, or lists them narrowed by a label selector of "key=value" terms.
func (s *fakeAPIServer) readSelected(w http.ResponseWriter, plural, ns, name, selector string) {
	if name != "" {
		obj, ok := s.objs[objKey(plural, ns, name)]
		if !ok {
			writeNotFound(w, plural, name)
			return
		}
		writeJSON(w, http.StatusOK, obj)
		return
	}
	keys := []string{}
	for key := range s.objs {
		if strings.HasPrefix(key, plural+"/") && (ns == "" || strings.HasPrefix(key, plural+"/"+ns+"/")) && matchesSelector(s.objs[key], selector) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys) // a stable order, as the API server lists by key
	items := make([]any, 0, len(keys))
	for _, key := range keys {
		items = append(items, s.objs[key])
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"apiVersion": "kubemoot.ai/v1alpha1", "kind": kubemootKinds[plural] + "List",
		"metadata": map[string]any{}, "items": items,
	})
}

// matchesSelector reports whether the object's labels satisfy every "key=value" term of selector.
func matchesSelector(obj map[string]any, selector string) bool {
	if selector == "" {
		return true
	}
	labels, _ := obj["metadata"].(map[string]any)["labels"].(map[string]any)
	for _, term := range strings.Split(selector, ",") {
		k, v, _ := strings.Cut(term, "=")
		if labels[k] != v {
			return false
		}
	}
	return true
}

// create stores a POSTed object, naming it from generateName as the API server does.
func (s *fakeAPIServer) create(w http.ResponseWriter, r *http.Request, plural, ns string) {
	obj, ok := decodeBody(w, r)
	if !ok {
		return
	}
	meta := obj["metadata"].(map[string]any)
	if meta["name"] == nil {
		meta["name"] = meta["generateName"].(string) + "x7k2p"
	}
	meta["namespace"] = ns
	s.store(plural, obj)
	writeJSON(w, http.StatusCreated, obj)
}

// apply stands in for server-side apply: the patch is the whole object. A dry run
// answers without storing.
func (s *fakeAPIServer) apply(w http.ResponseWriter, r *http.Request, plural, ns string) {
	obj, ok := decodeBody(w, r)
	if !ok {
		return
	}
	meta := obj["metadata"].(map[string]any)
	meta["namespace"] = ns
	old, had := s.objs[objKey(plural, ns, meta["name"].(string))]
	if had && sameApplied(old, obj) {
		// As the API server does, an apply that changes nothing keeps the resourceVersion.
		meta["resourceVersion"] = old["metadata"].(map[string]any)["resourceVersion"]
		writeJSON(w, http.StatusOK, obj)
		return
	}
	s.resourceVer++
	meta["resourceVersion"] = strconv.Itoa(s.resourceVer)
	if r.URL.Query().Get("dryRun") == "" {
		s.store(plural, obj)
	}
	writeJSON(w, http.StatusOK, obj)
}

// sameApplied reports whether an applied object equals the stored one, resourceVersion aside.
func sameApplied(stored, applied map[string]any) bool {
	strip := func(o map[string]any) map[string]any {
		c := map[string]any{}
		_ = json.Unmarshal(mustJSON(o), &c)
		delete(c["metadata"].(map[string]any), "resourceVersion")
		return c
	}
	return reflect.DeepEqual(strip(stored), strip(applied))
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func (s *fakeAPIServer) store(plural string, obj map[string]any) {
	if s.react != nil {
		s.react(obj)
	}
	meta := obj["metadata"].(map[string]any)
	s.objs[objKey(plural, meta["namespace"].(string), meta["name"].(string))] = obj
}

// remove deletes an object; a dry run (in the query or the DeleteOptions body)
// answers without deleting.
func (s *fakeAPIServer) remove(w http.ResponseWriter, r *http.Request, plural, ns, name string) {
	body, _ := io.ReadAll(r.Body)
	dry := r.URL.Query().Get("dryRun") != "" || strings.Contains(string(body), "dryRun")
	key := objKey(plural, ns, name)
	if _, ok := s.objs[key]; !ok {
		writeNotFound(w, plural, name)
		return
	}
	if !dry {
		delete(s.objs, key)
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Success"})
}

// serveCore serves <ns>/services[/<name>] and the service proxy,
// <ns>/services/<name>:<port>/proxy/<path>.
func (s *fakeAPIServer) serveCore(w http.ResponseWriter, r *http.Request, parts []string) {
	if s.serveSpecial(w, r, parts) {
		return
	}
	if len(parts) < 2 || parts[1] != "services" {
		writeStatus(w, http.StatusNotFound, "NotFound", "only services are served")
		return
	}
	ns := parts[0]
	if len(parts) >= 4 && parts[3] == "proxy" {
		service, _, _ := strings.Cut(parts[2], ":")
		s.serveProxy(w, r, service+"/"+strings.Join(parts[4:], "/"))
		return
	}
	s.mu.Lock()
	items := s.services[ns]
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"kind": "ServiceList", "apiVersion": "v1", "metadata": map[string]any{}, "items": items})
}

// serveTokenRequest answers a TokenRequest for a ServiceAccount with a token naming the
// account, and records the request: "<ns>/<name>" and its body (which names the audiences).
func (s *fakeAPIServer) serveTokenRequest(w http.ResponseWriter, r *http.Request, ns, name string) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.tokenRequests = append(s.tokenRequests, ns+"/"+name+" "+string(body))
	deny := s.denyTokens
	s.mu.Unlock()
	if deny {
		writeStatus(w, http.StatusForbidden, "Forbidden", `serviceaccounts "`+name+`" is forbidden: cannot create resource "serviceaccounts/token"`)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"kind": "TokenRequest", "apiVersion": "authentication.k8s.io/v1",
		"status": map[string]any{"token": "minted-" + name, "expirationTimestamp": "2099-01-01T00:10:00Z"}})
}

// serveSpecial serves a ServiceAccount's TokenRequest and a namespace's Events, and says whether it did.
func (s *fakeAPIServer) serveSpecial(w http.ResponseWriter, r *http.Request, parts []string) bool {
	switch {
	case len(parts) == 4 && parts[1] == "serviceaccounts" && parts[3] == "token" && r.Method == http.MethodPost:
		s.serveTokenRequest(w, r, parts[0], parts[2])
	case len(parts) == 2 && parts[1] == "events":
		s.serveEvents(w, r, parts[0])
	default:
		return false
	}
	return true
}

// serveEvents serves a namespace's core Events, narrowed by the field selector's involvedObject.name.
func (s *fakeAPIServer) serveEvents(w http.ResponseWriter, r *http.Request, ns string) {
	name := ""
	for _, part := range strings.Split(r.URL.Query().Get("fieldSelector"), ",") {
		if v, ok := strings.CutPrefix(part, "involvedObject.name="); ok {
			name = v
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	items := []any{}
	for _, e := range s.events[ns] {
		if involved, _ := e["involvedObject"].(map[string]any); name == "" || involved["name"] == name {
			items = append(items, e)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "EventList", "apiVersion": "v1", "metadata": map[string]any{}, "items": items})
}

func (s *fakeAPIServer) serveProxy(w http.ResponseWriter, r *http.Request, key string) {
	s.mu.Lock()
	h, ok := s.proxy[key]
	if rest, door := strings.CutPrefix(key, "moot-door/"); !ok && door {
		// The tests register a crew's handlers once, under demo-discussion; the Moot's door serves them too.
		h, ok = s.proxy["demo-discussion/"+rest]
	}
	s.mu.Unlock()
	if !ok {
		writeStatus(w, http.StatusServiceUnavailable, "ServiceUnavailable", "no endpoints for "+key)
		return
	}
	h(w, r)
}

func decodeBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	body, err := io.ReadAll(r.Body)
	var obj map[string]any
	if err == nil {
		err = json.Unmarshal(body, &obj)
	}
	if err != nil {
		writeStatus(w, http.StatusBadRequest, "BadRequest", err.Error())
		return nil, false
	}
	return obj, true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeStatus(w http.ResponseWriter, code int, reason, message string) {
	writeJSON(w, code, map[string]any{
		"kind": "Status", "apiVersion": "v1", "status": "Failure",
		"message": message, "reason": reason, "code": code,
	})
}

// writeNotFound answers as the API server does for a missing object: a NotFound
// Status whose details name the object.
func writeNotFound(w http.ResponseWriter, plural, name string) {
	writeJSON(w, http.StatusNotFound, map[string]any{
		"kind": "Status", "apiVersion": "v1", "status": "Failure",
		"message": plural + `.kubemoot.ai "` + name + `" not found`, "reason": "NotFound", "code": http.StatusNotFound,
		"details": map[string]any{"name": name, "group": "kubemoot.ai", "kind": plural},
	})
}
