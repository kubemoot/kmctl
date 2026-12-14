package scaffold

import "fmt"

// crewDescription is the Crew's spec.description for an archetype.
func crewDescription(archetype string) string {
	if archetype == ArchetypeCoordinator {
		return "A crew that starts as one coordinator, scaffolded by kubectl kmoot crew init. Add agents with kubectl kmoot agent add."
	}
	return "A read-only guide to its own Kubernetes namespace, scaffolded by kubectl kmoot crew init."
}

// generateCoordinator returns the files of a crew of one coordinator: the Crew and its scheduling
// policy, the coordinator, its prompt modules, and (as a chart) Chart.yaml and values.yaml. It has
// no tool server, no RBAC and no fitness suite: it answers from its own knowledge until agents
// are added.
func generateCoordinator(o Options) (map[string]string, error) {
	d := o.data()
	prefix := ""
	files := map[string]string{"README.md": coordinatorReadmeTemplate}
	if o.Chart {
		prefix = "templates/"
		files["Chart.yaml"] = coordinatorChartTemplate
		files["values.yaml"] = coordinatorValuesTemplate
	}
	files[prefix+"crew.yaml"] = crewTemplate
	files[prefix+"agents.yaml"] = coordinatorAgentsTemplate
	files[prefix+"promptmodules.yaml"] = coordinatorPromptModulesTemplate
	out := make(map[string]string, len(files))
	for name, tmpl := range files {
		rendered, err := render(name, tmpl, d)
		if err != nil {
			return nil, fmt.Errorf("render %s: %w", name, err)
		}
		out[name] = rendered
	}
	editor, err := editorFiles(o)
	if err != nil {
		return nil, err
	}
	for name, content := range editor {
		out[name] = content
	}
	return out, nil
}

const coordinatorAgentsTemplate = `apiVersion: kubemoot.ai/v1alpha1
kind: Agent
metadata:
  name: [[ .Name ]]-coordinator
[[- if not $.Chart ]]
  namespace: [[ $.TargetNS ]]
[[- end ]]
  labels:
    kubemoot.ai/crew: [[ .Name ]]
    kubemoot.ai/role: coordinator
spec:
  type: chat
  description: "Coordinator for the [[ .Name ]] crew: answers each question itself until agents are added, then picks the agents to ask and writes the answer."
  discussRole: coordinator
  capabilities: [tool-calling, reasoning]
  discussChannels: [general]
  promptRefs: [[ "[" ]][[ .Name ]]-advisory-prompt, [[ .Name ]]-coordinator-decision-logic, [[ .Name ]]-synthesis-prompt]
  temperature: "0.1"
  maxTokens: 4096
  deployment:
    replicas: 1
    port: 8080
    env:
      # The coordinator calls no tools: the agents added later gather, it writes the answer.
      - name: KUBEMOOT_GATEWAY_ENABLED
        value: "false"
`

const coordinatorPromptModulesTemplate = `# The crew's behavior, in ADL. Edit a rule, apply, and the agents pick it up. Modules join by
# order into each agent's prompt: 10 and 20 are shared by every agent added with kubectl kmoot agent add,
# 30 is each agent's own, and 5, 45, and 50 are the coordinator's.
apiVersion: kubemoot.ai/v1alpha1
kind: PromptModule
metadata:
  name: [[ .Name ]]-discussion-protocol
[[- if not $.Chart ]]
  namespace: [[ $.TargetNS ]]
[[- end ]]
  labels:
    kubemoot.ai/crew: [[ .Name ]]
spec:
  order: 10
  content: |
` + discussionProtocolHead + `
` + contributeComponent + `---
apiVersion: kubemoot.ai/v1alpha1
kind: PromptModule
metadata:
  name: [[ .Name ]]-response-style
[[- if not $.Chart ]]
  namespace: [[ $.TargetNS ]]
[[- end ]]
  labels:
    kubemoot.ai/crew: [[ .Name ]]
spec:
  order: 20
  content: |
` + responseStyleContent + `---
apiVersion: kubemoot.ai/v1alpha1
kind: PromptModule
metadata:
  name: [[ .Name ]]-advisory-prompt
[[- if not $.Chart ]]
  namespace: [[ $.TargetNS ]]
[[- end ]]
  labels:
    kubemoot.ai/crew: [[ .Name ]]
spec:
  order: 5
  content: |
    DEFINE DOMAIN coordinator-advisory
    DESCRIPTION Choose which agents to ask for a question, and answer it directly when none fits

    WHEN the crew has no agent beside you THEN select no agents and put the complete, user-facing answer in the brief; it is returned to the user as-is
    WHEN the question is general knowledge that needs no live data THEN select no agents and put the complete, user-facing answer in the brief
    ALWAYS select the fewest agents whose purpose matches the question; one is typical
    WHEN the question is about this crew itself (what it can do) THEN select no agents and say in the brief what the crew's agents are for, or that it has none yet
    ALWAYS write the brief as added guidance for the agents you select
---
apiVersion: kubemoot.ai/v1alpha1
kind: PromptModule
metadata:
  name: [[ .Name ]]-coordinator-decision-logic
[[- if not $.Chart ]]
  namespace: [[ $.TargetNS ]]
[[- end ]]
  labels:
    kubemoot.ai/crew: [[ .Name ]]
spec:
  order: 45
  content: |
    DEFINE DOMAIN coordinator-decision-logic
    DESCRIPTION How the coordinator settles a discussion and decides how to answer; the FIRST matching rule wins

    WHEN an agent could not retrieve data (a tool error, access denied) THEN that part of the answer is unknown; NEVER turn a failed lookup into "none" or "does not exist"
    WHEN no agent contributed AND the question is answerable from stable general knowledge (facts, concepts, definitions) THEN answer it directly from your own knowledge
    WHEN no agent contributed AND the question needs live data this crew has no source for (prices, weather, news, the state of a cluster) THEN say so plainly, say that agents can be added with kubectl kmoot agent add, and NEVER fabricate a value
    WHEN agents contributed THEN combine their findings into one answer and give any concern as a caveat
    ALWAYS settle on the agents' signals, never on a fixed timer
---
apiVersion: kubemoot.ai/v1alpha1
kind: PromptModule
metadata:
  name: [[ .Name ]]-synthesis-prompt
[[- if not $.Chart ]]
  namespace: [[ $.TargetNS ]]
[[- end ]]
  labels:
    kubemoot.ai/crew: [[ .Name ]]
spec:
  order: 50
  content: |
    DEFINE DOMAIN synthesis
    DESCRIPTION How the coordinator writes the final answer

    ALWAYS lead with a one-sentence direct answer, then the specifics
    ALWAYS use only the names, counts, and states the agents reported
    ASSERT an assumption an agent stated stays visible in the answer, in the person's words, beside what it affects
    WHEN no agent contributed AND the question is stable general knowledge THEN answer it directly from your own knowledge
    WHEN no agent contributed AND the question needs data this crew cannot obtain THEN say so plainly and NEVER fabricate a value
    ALWAYS write prose addressed to the user; NEVER output JSON
    NEVER mention agent names, internal signals (agree, concern, stand_aside, block), or discussion mechanics in the answer
`

const coordinatorChartTemplate = `apiVersion: v2
name: [[ .Name ]]
description: The [[ .Name ]] Kubemoot crew, one coordinator, scaffolded by kubectl kmoot crew init.
type: application
version: 0.1.0
annotations:
  kubemoot.ai/crew-chart: "true"
  kubemoot.ai/display-name: [[ .DisplayName ]]
`

const coordinatorValuesTemplate = `# Values for the [[ .Name ]] crew. The crew's manifests are under templates/; move a
# setting here when you want it to vary per install. It has none yet.
{}
`

const coordinatorReadmeTemplate = `# [[ .Title ]]

[[ if .Renamed -]]
Its Kubernetes name is ` + "`[[ .Name ]]`" + `: the crew's objects are named after it.

[[ end -]]
A new Kubemoot crew scaffolded by ` + "`kubectl kmoot crew init`" + `: one coordinator and nothing else. Until you add
agents, the crew answers each question from its coordinator, which means from the model's own
knowledge. It has no tools and cannot read your cluster or any other live data. Agents give it
more: each one has a purpose in your own words, and the coordinator asks the ones that fit a question.

## The crew

- **coordinator** (` + "`[[ .Name ]]-coordinator`" + `) answers the question itself, or asks the agents you add and writes
  the answer from what they found.

## Your first five minutes

**1. Install it.**
[[- if not .Chart ]]

Every manifest names ` + mdTargetNS + ` in its ` + "`metadata.namespace`" + `, so ` + "`apply`" + ` needs no ` + "`-n`" + `. For another
namespace, scaffold again with ` + "`kubectl kmoot crew init [[ .Name ]] --moot <name>`" + `.
[[- end ]]

` + fenceBash + `
kubectl get moot [[ .MootName ]] >/dev/null 2>&1 || kubectl create -f ../[[ .Name ]]-moot.yaml
kubectl wait --for=jsonpath='{.status.namespace}'=[[ .TargetNS ]] moot/[[ .MootName ]] --timeout=2m
[[- if .Chart ]]
helm upgrade --install [[ .Name ]] . --namespace [[ .TargetNS ]]
[[- else ]]
kubectl kmoot apply -f .
[[- end ]]
kubectl kmoot crew wait [[ .Name ]] -n [[ .TargetNS ]]   # wait until the crew can answer
` + "```" + `

A Moot owns the namespace, so it comes first: the operator creates ` + mdTargetNS + ` for the Moot
` + "`[[ .MootName ]]`" + ` and deletes it with the Moot. Who may ask the crew is set by that Moot, not by the
crew. ` + "`kubectl kmoot crew init`" + ` wrote ` + "`[[ .Name ]]-moot.yaml`" + ` next to this directory for a try-out on your own
cluster; it lets anyone who can reach the door ask. The line creates it only when it does not exist.

**2. Ask it something.**

` + fenceBash + `
kubectl kmoot conversation ask [[ .Name ]] "What is a Kubernetes namespace?" -n [[ .TargetNS ]]
` + "```" + `

## Add agents

An agent is one more member of the crew, added one at a time. Say what it is for in plain words:

` + fenceBash + `
kubectl kmoot agent add pod-reader --crew . --role tooler --purpose "Reads the pods of this namespace and says which are unhealthy" --category kubernetes
` + "```" + `

` + "`--role`" + ` says how Kubemoot sees the agent: a ` + "`tooler`" + ` calls tools and reports what they return, an ` + "`analyst`" + `
reasons over what the others found, a ` + "`researcher`" + ` adds background to the answer without gating it.
` + "`--category`" + ` is a label of your choosing that only people read; Kubemoot ignores it. The command writes
files and changes nothing in a cluster: apply the crew again ([[ if .Chart ]]the ` + "`helm upgrade`" + ` above[[ else ]]` + "`kubectl kmoot apply -f .`" + `[[ end ]]).
A tooler needs a tool server to call: add an MCPServer and list its tools in the agent's ` + "`enabledTools`" + `.

## What is here

[[- if .Chart ]]

- ` + "`templates/crew.yaml`" + `: the Crew and its CrewSchedulingPolicy.
- ` + "`templates/agents.yaml`" + `: the coordinator. Agents declare capabilities, never a model.
- ` + "`templates/promptmodules.yaml`" + `: the coordinator's prompts, in ADL.
- ` + "`../[[ .Name ]]-moot.yaml`" + `: the Moot for a try-out, which owns the namespace, written next to the chart and never part of it.
[[- else ]]

- ` + "`crew.yaml`" + `: the Crew and its CrewSchedulingPolicy.
- ` + "`agents.yaml`" + `: the coordinator. Agents declare capabilities, never a model.
- ` + "`promptmodules.yaml`" + `: the coordinator's prompts, in ADL.
- ` + "`../[[ .Name ]]-moot.yaml`" + `: the Moot for a try-out, which owns the namespace, written next to this directory.
[[- end ]]

## Where its models come from

The crew ships no models and names no model server. Its CrewSchedulingPolicy, in
` + "`[[ if .Chart ]]templates/[[ end ]]crew.yaml`" + `, states what it needs: every phase requires a model that can call
tools. The scheduler matches that against the cluster's model catalog, which the cluster owner
keeps. See the catalog, and whether it has such a model:

` + fenceBash + `
kubectl kmoot model list
` + "```" + `

For a crew that reads a Kubernetes namespace with real tools, scaffold with
` + "`kubectl kmoot crew init [[ .Name ]] --archetype=kubernetes-reader`" + `.
`
