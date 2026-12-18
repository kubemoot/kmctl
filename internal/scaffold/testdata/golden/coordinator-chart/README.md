# hello crew

A new Kubemoot crew scaffolded by `kubectl kmoot crew init`: one coordinator and nothing else. Until you add
agents, the crew answers each question from its coordinator, which means from the model's own
knowledge. It has no tools and cannot read your cluster or any other live data. Agents give it
more: each one has a purpose in your own words, and the coordinator asks the ones that fit a question.

## The crew

- **coordinator** (`hello-coordinator`) answers the question itself, or asks the agents you add and writes
  the answer from what they found.

## Your first five minutes

**1. Install it.**

```bash
kubectl get moot hello >/dev/null 2>&1 || kubectl create -f ../hello-moot.yaml
kubectl wait --for=jsonpath='{.status.namespace}'=hello moot/hello --timeout=2m
helm upgrade --install hello . --namespace hello
kubectl kmoot crew wait hello -n hello   # wait until the crew can answer
```

A Moot owns the namespace, so it comes first: the operator creates `hello` for the Moot
`hello` and deletes it with the Moot. Who may ask the crew is set by that Moot, not by the
crew. `kubectl kmoot crew init` wrote `hello-moot.yaml` next to this directory for a try-out on your own
cluster; it lets anyone who can reach the door ask. The line creates it only when it does not exist.

**2. Ask it something.**

```bash
kubectl kmoot conversation ask hello "What is a Kubernetes namespace?" -n hello
```

## Add agents

An agent is one more member of the crew, added one at a time. Say what it is for in plain words:

```bash
kubectl kmoot agent add pod-reader --crew . --role tooler --purpose "Reads the pods of this namespace and says which are unhealthy" --category kubernetes
```

`--role` says how Kubemoot sees the agent: a `tooler` calls tools and reports what they return, an `analyst`
reasons over what the others found, a `researcher` adds background to the answer without gating it.
`--category` is a label of your choosing that only people read; Kubemoot ignores it. The command writes
files and changes nothing in a cluster: apply the crew again (the `helm upgrade` above).
A tooler needs a tool server to call: add an MCPServer and list its tools in the agent's `enabledTools`.

## What is here

- `templates/crew.yaml`: the Crew and its CrewSchedulingPolicy.
- `templates/agents.yaml`: the coordinator. Agents declare capabilities, never a model.
- `prompts/crew/CREW.md`, `prompts/agents/hello-coordinator/AGENT.md` and `prompts/order.yaml`: the prompts, in ADL, one markdown
  file each.
- `templates/promptmodules.yaml`: renders each prompt file as a PromptModule (spec.file and layer labels).
- `../hello-moot.yaml`: the Moot for a try-out, which owns the namespace, written next to the chart and never part of it.

## Where its models come from

The crew ships no models and names no model server. Its CrewSchedulingPolicy, in
`templates/crew.yaml`, states what it needs: every phase requires a model that can call
tools. The scheduler matches that against the cluster's model catalog, which the cluster owner
keeps. See the catalog, and whether it has such a model:

```bash
kubectl kmoot model list
```

For a crew that reads a Kubernetes namespace with real tools, scaffold with
`kubectl kmoot crew init hello --template=kubernetes-reader`.
