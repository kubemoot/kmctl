package scaffold

import (
	"fmt"
	"strings"
)

// MaxMembers is the largest starter crew: four toolers and the reviewer.
const MaxMembers = 5

// The capabilities every tooler declares; the scheduler binds a Model by them.
const (
	capToolCalling = "tool-calling"
	capKubernetes  = "kubernetes"
)

// The workspace access each role declares on its Agent (spec.workspace.access),
// as the reference crews do: a tooler fetches and hands off, so it stores what it
// fetched and reads nothing; an analyst reads what the toolers stored and stores
// nothing of its own.
const (
	accessTooler  = "write"
	accessAnalyst = "read"
)

// workspaceReadTools are the tools that read a stored result by key. The analyst
// enables exactly these, from the crew's workspace MCP server (tools.yaml).
var workspaceReadTools = []string{"workspace_head", "workspace_tail", "workspace_grep"}

// specialist is one member of the starter crew beside the coordinator. The crew
// is a read-only guide to its own namespace, so every specialist owns one slice
// of that namespace and carries only the tools for it.
type specialist struct {
	Key          string   // short name; the Agent is <crew>-<Key>
	Role         string   // discussRole: tooler or analyst
	Summary      string   // what the specialist covers, for people (Agent description, README, CrewForge)
	Triage       string   // what the coordinator's selection step reads
	Capabilities []string // declared capabilities; the scheduler binds a Model by these
	Tools        []string // enabledTools: a tooler's Kubernetes MCP server tools, an analyst's workspace read tools
	Keywords     []string // discussKeywords: words added to the resume the coordinator matches by meaning, not a routing gate
	Namespaced   scope    // what it covers when the crew reads its own namespace
	ClusterWide  scope    // the same with access.clusterWide; zero when its rules do not depend on scope (see scoped)
	Rules        string   // the rest of its <crew>-<Key>-system PromptModule, the same in either scope
}

// scoped reports whether the specialist's prompt depends on how much of the cluster
// the crew reads. One that is not (the reviewer, which has no tools) keeps its
// one DESCRIPTION in Namespaced and renders it in either scope.
func (s specialist) scoped() bool { return s.ClusterWide != scope{} }

// scope is the part of a specialist's prompt that depends on how much of the
// cluster the crew reads: its DESCRIPTION.
type scope struct {
	Description string
}

// specialists is the starter crew in the order members adds them: --members N
// takes the first N, so every size from 1 to MaxMembers is a working crew.
var specialists = []specialist{workloads, events, networking, config, reviewer}

var workloads = specialist{
	Key:          "workloads",
	Role:         "tooler",
	Summary:      "Pods, Deployments, ReplicaSets, StatefulSets, and Jobs.",
	Triage:       "Lists and inspects Pods, Deployments, ReplicaSets, StatefulSets, and Jobs: phase, readiness, replicas, conditions, and logs.",
	Capabilities: []string{capToolCalling, capKubernetes},
	Tools:        []string{"pods_list_in_namespace", "pods_get", "pods_log", "resources_list", "resources_get"},
	Keywords:     []string{"pod", "pods", "deployment", "deployments", "replicaset", "statefulset", "job", "jobs", "replicas", "workload", "logs", "running"},
	Namespaced: scope{
		Description: "Pods, Deployments, ReplicaSets, StatefulSets, and Jobs in this crew's namespace",
	},
	ClusterWide: scope{
		Description: "Pods, Deployments, ReplicaSets, StatefulSets, and Jobs in every namespace of the cluster",
	},
	Rules: `DEFINE COMPONENT report
ALWAYS report a pod by its name, phase, and ready containers (for example 1/1)
ALWAYS report a Deployment by its desired, ready, updated, and available replicas, and its Available and Progressing conditions with their reasons
ASSERT a pod that is not Running or not ready explains itself in its status conditions and its log
ASSERT a Deployment is healthy when its ready replicas equal its desired replicas and Available is True
NEVER report a pod or workload the tools did not return`,
}

var events = specialist{
	Key:          "events",
	Role:         "tooler",
	Summary:      "Warning events, container restarts, and recent failures.",
	Triage:       "Reads Warning events, container restart counts, and the reasons for recent failures (crashes, failed probes, failed pulls).",
	Capabilities: []string{capToolCalling, capKubernetes},
	Tools:        []string{"events_list", "pods_list_in_namespace", "pods_get", "pods_log"},
	Keywords:     []string{"event", "events", "warning", "warnings", "restart", "restarts", "crash", "failing", "failed", "error", "unhealthy", "problem"},
	Namespaced: scope{
		Description: "Warning events, container restarts, and recent failures in this crew's namespace",
	},
	ClusterWide: scope{
		Description: "Warning events, container restarts, and recent failures in every namespace of the cluster",
	},
	Rules: `DEFINE COMPONENT report
ASSERT an event records something that happened; whether it is still happening is the pod's current state
ASSERT a container's restart count, its last state and its previous log hold the cause of a restart; restarts across the cluster show as BackOff events
ALWAYS report each Warning event as: object, reason, message, count, last seen, and whether its pod is Running and ready now
ALWAYS report each restarted container as: pod, container, restart count, last termination reason
ASSERT a Warning that names a pod now Running and ready is past and cleared (a startup probe, a slow image pull), not a current failure
ASSERT no Warning events and no restarts is a healthy finding, and you say so plainly
NEVER treat a Normal event as a problem`,
}

var networking = specialist{
	Key:          "networking",
	Role:         "tooler",
	Summary:      "Services, endpoints, Ingresses or HTTPRoutes, and NetworkPolicies.",
	Triage:       "Lists Services and whether they have ready endpoints, Ingresses, HTTPRoutes, and NetworkPolicies.",
	Capabilities: []string{capToolCalling, capKubernetes},
	Tools:        []string{"resources_list", "resources_get"},
	Keywords:     []string{"service", "services", "endpoint", "endpoints", "port", "ports", "ingress", "httproute", "route", "networkpolicy", "network", "traffic", "dns"},
	Namespaced: scope{
		Description: "Services, endpoints, Ingresses, HTTPRoutes, and NetworkPolicies in this crew's namespace",
	},
	ClusterWide: scope{
		Description: "Services, endpoints, Ingresses, HTTPRoutes, and NetworkPolicies in every namespace of the cluster",
	},
	Rules: `DEFINE COMPONENT report
ALWAYS report a Service as: name, type, ports, ready endpoints
ASSERT a Service has backends when ready endpoints of its EndpointSlices carry its name; a Service with zero ready endpoints sends its traffic nowhere, so report it as a problem
ASSERT an HTTPRoute belongs to the gateway.networking.k8s.io API group and an Ingress to networking.k8s.io; ingress and routes are both read when asked about ingress
ASSERT a namespace with no NetworkPolicy does not restrict its traffic, and you say so
ASSERT a kind the cluster does not serve is a finding, not an error: report that this cluster does not serve that API
NEVER report a Service, route, or policy the tools did not return`,
}

var config = specialist{
	Key:          "config",
	Role:         "tooler",
	Summary:      "ConfigMaps, ServiceAccounts, and the Secrets workloads reference.",
	Triage:       "Lists ConfigMaps and their keys, ServiceAccounts and the pods that use them, and the names of the Secrets workloads reference.",
	Capabilities: []string{capToolCalling, capKubernetes},
	Tools:        []string{"resources_list", "resources_get"},
	Keywords:     []string{"configmap", "configmaps", "config", "configuration", "secret", "secrets", "serviceaccount", "serviceaccounts", "account", "env", "volume"},
	Namespaced: scope{
		Description: "ConfigMaps, ServiceAccounts, and the Secrets workloads reference in this crew's namespace",
	},
	ClusterWide: scope{
		Description: "ConfigMaps, ServiceAccounts, and the Secrets workloads reference in every namespace of the cluster",
	},
	Rules: `DEFINE COMPONENT secrets
ASSERT the Secrets a workload uses are named in its pod spec: its volumes, secretKeyRef, envFrom and imagePullSecrets
ASSERT this crew has no permission on Secrets: Kubernetes cannot grant names without data, so it grants nothing
ALWAYS say that Secret names come from the references in workloads, not from reading the Secrets
NEVER attempt to read a Secret, and NEVER guess a secret value

DEFINE COMPONENT report
ALWAYS report a ConfigMap as its name and its data keys; give values only when asked
ALWAYS report a ServiceAccount as its name and the pods that use it: those whose serviceAccountName names it
NEVER report a ConfigMap, ServiceAccount, or Secret the tools did not show`,
}

var reviewer = specialist{
	Key:          "reviewer",
	Role:         "analyst",
	Summary:      "Checks the answer against the data the other specialists gathered and flags unsupported claims.",
	Triage:       "Reviews the findings the other specialists gathered: checks that each claim is supported by tool output, reconciles contradictions, and draws the conclusion (healthy or not, and why).",
	Capabilities: []string{"reasoning"},
	Tools:        workspaceReadTools,
	Keywords:     []string{"healthy", "unhealthy", "why", "check", "review", "summary", "overall"},
	Namespaced: scope{
		Description: "Checks the specialists' findings before the answer goes to the user",
	},
	Rules: `ASSERT you are an analyst: you call no cluster tools, and the findings earlier in this discussion are your data
ASSERT a finding may describe stored data instead of holding it: a call line names the data and holds none of it, so you read the stored data with your tools before you conclude anything from it
ASSERT you ask for the slice you need, never the whole result
ASSERT a specialist whose stored data you cannot read is unseen; you NEVER conclude that its resources are missing, healthy, or unhealthy
NEVER answer from a call line alone
ASSERT a Warning event records something that happened; a resource is unhealthy now only when its current state says so (not Running, containers not ready, replicas short)
ASSERT a Warning event that names a pod whose current state no finding shows has an unconfirmed impact; NEVER call the pod unhealthy from the event alone
ASSERT when the findings answer the question you confirm that in one line and state the conclusion they support (a count, what is healthy, what is not and why)
ASSERT two findings that contradict each other are both named, with the one the tool output supports
ASSERT a claim that names a resource, number, or status that no finding or stored result contains is flagged as unsupported
ASSERT when the findings are not enough to answer you say exactly what is missing
NEVER add a resource, number, or status of your own
NEVER respond NOTHING_TO_ADD only because the question needs live data: the live data is already in the findings`,
}

// agent is a specialist as the templates render it, named for its crew.
type agent struct {
	specialist
	Name string
}

// CapabilityList, ToolList, and KeywordList render as YAML flow sequences.
func (a agent) CapabilityList() string { return flow(a.Capabilities) }
func (a agent) ToolList() string       { return flow(a.Tools) }
func (a agent) KeywordList() string    { return flow(a.Keywords) }

// WorkspaceAccess is the access the agent declares: write for a tooler, read for an analyst.
func (a agent) WorkspaceAccess() string {
	if a.IsAnalyst() {
		return accessAnalyst
	}
	return accessTooler
}

// IsAnalyst reports whether the specialist reasons over gathered data with no tools.
func (a agent) IsAnalyst() bool { return a.Role == "analyst" }

// Prompt is the content of the specialist's <crew>-<Key>-system PromptModule,
// indented for its block scalar. A bundle reads one namespace, so it gets the
// namespaced rules; a chart holds both scopes behind access.clusterWide, so a
// widened crew's specialists gather across namespaces and a namespaced crew's do not.
func (a agent) Prompt(chart bool) string {
	head := "DEFINE DOMAIN " + a.Key + "\n"
	rules := "\n\n" + indent(promptIndent, a.Rules)
	if !chart || !a.scoped() {
		return indent(promptIndent, head) + indent(promptIndent, a.Namespaced.text()) + rules
	}
	return indent(promptIndent, head) +
		helmIfClusterWide + "\n" + indent(promptIndent, a.ClusterWide.text()) + "\n" +
		helmElse + "\n" + indent(promptIndent, a.Namespaced.text()) + "\n" +
		helmEnd + rules
}

// The Helm actions of the access switch, as the chart's prompts write them, one per line.
const (
	helmIfClusterWide    = "{{- if .Values.access.clusterWide }}"
	helmIfNotClusterWide = "{{- if not .Values.access.clusterWide }}"
	helmElse             = "{{- else }}"
	helmEnd              = "{{- end }}"
)

// promptIndent is the depth of a PromptModule's content block scalar.
const promptIndent = 4

// text renders the scope as a prompt line: the DESCRIPTION.
func (s scope) text() string {
	return "DESCRIPTION " + s.Description
}

func flow(items []string) string {
	return "[" + strings.Join(items, ", ") + "]"
}

// crewAgents returns the first n specialists, named for the crew.
func crewAgents(crew string, n int) []agent {
	out := make([]agent, 0, n)
	for _, s := range specialists[:n] {
		out = append(out, agent{specialist: s, Name: fmt.Sprintf("%s-%s", crew, s.Key)})
	}
	return out
}

// SizeSummary describes the starter crew of each size, one line per specialist, for
// prompts and help text: "workloads: Pods, Deployments, ...".
func SizeSummary(n int) []string {
	n = min(max(n, 0), MaxMembers)
	lines := make([]string, 0, n)
	for _, s := range specialists[:n] {
		lines = append(lines, s.Key+": "+s.Summary)
	}
	return lines
}
