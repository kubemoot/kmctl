# Homelab Health Guide

Its Kubernetes name is `homelab-health-guide`: the crew's objects are named after it.

A small, complete Kubemoot crew scaffolded by `kmctl create`: a read-only guide to its own
Kubernetes namespace. Ask it what is running, what is wrong, and why; it reads the
namespace with real tools and answers from what it found. It never changes anything.

It works on any cluster with Kubemoot installed and needs no configuration: everything
it reads is in the namespace you install it into, starting with its own pods.

## The crew

- **coordinator** (`homelab-health-guide-coordinator`) picks the specialists for each question and writes the answer.
- **workloads** (`homelab-health-guide-workloads`, tooler): Pods, Deployments, ReplicaSets, StatefulSets, and Jobs.

Scaffold with `--members 5` for the full crew of five specialists: workloads, events,
networking, config, and a reviewer.

## Your first five minutes

**1. Install it.**

```bash
kubectl get moot homelab-health-guide >/dev/null 2>&1 || kubectl create -f ../homelab-health-guide-moot.yaml
kubectl wait --for=jsonpath='{.status.namespace}'=crew-homelab-health-guide moot/homelab-health-guide --timeout=2m
helm upgrade --install homelab-health-guide . --namespace crew-homelab-health-guide
kmctl crew wait homelab-health-guide -n crew-homelab-health-guide   # wait until the crew can answer
```

A Moot owns the namespace, so it comes first: the operator creates `crew-homelab-health-guide` for the Moot
`homelab-health-guide` and deletes it with the Moot. Who may ask the crew is set by that Moot, not by the
crew: its one door serves every crew in the namespace. `kmctl create` wrote
`homelab-health-guide-moot.yaml` next to this directory. It lets anyone who can reach the door ask, which a
try-out on your own cluster needs when your kubeconfig has no bearer token. The line creates it only
when it does not exist: one that exists is never replaced. The same step is
`kmctl moot create homelab-health-guide` with the defaults of the install, which require identity.

**2. Ask it something.**

```bash
kmctl conversation ask homelab-health-guide "List the pods in this namespace and their status." -n crew-homelab-health-guide
```

The answer names the crew's own pods: you can check it with `kubectl get pods -n crew-homelab-health-guide`.
Ask it to delete something and it declines: it is read-only by its prompts and by its RBAC.

**3. Run its fitness suite.**

```bash
kmctl fitness run -f fitness/fitness.yaml -n crew-homelab-health-guide
kmctl fitness get homelab-health-guide-starter -n crew-homelab-health-guide
```

Each scenario asks a question whose answer the namespace itself proves. Delete the suite
before running it again: `kubectl delete crewfitnesssuite homelab-health-guide-starter -n crew-homelab-health-guide`.

**4. Change one rule and see the difference.** The crew's behavior is the ADL in
`templates/promptmodules.yaml`. In the `synthesis-prompt` module, which shapes
the coordinator's answer, add one rule:

```text
ALWAYS end with a one-line summary that starts "In short:"
```

Apply it again (the `helm upgrade` above); the operator rolls the agents. Ask the
same question: the answer now ends with that line.

## What is here

- `templates/crew.yaml`: the Crew and its CrewSchedulingPolicy.
- `templates/agents.yaml`: the coordinator and the specialists. Agents declare capabilities,
  never a model.
- `templates/promptmodules.yaml`: every prompt, in ADL.
- `templates/tools.yaml`: the Kubernetes MCP server, read-only, and the MCP gateway the agents reach it through.
- `templates/rbac.yaml`: the read-only Role the tool server runs with. Set `access.clusterWide: true` in
  `values.yaml` to let it read every namespace.
- `fitness/fitness.yaml`: the fitness suite, outside `templates/` so installing does not start a run.
- `../homelab-health-guide-moot.yaml`: the Moot for a try-out, which owns the namespace, written next to the chart and never part of
  it (a chart that rendered it would overwrite who may ask).
- `templates/fitness-scenarios.yaml`: a ConfigMap built from `fitness/`, so the deployed crew carries
  its tests; CrewForge runs them from the live crew.

## Where its models come from

The crew ships no models and names no model server. Its CrewSchedulingPolicy, in
`templates/crew.yaml`, states what it needs: every phase requires a model that can call
tools; mulling then leans on `qualityBias` (larger models for reasoning) and triage favors the
model measured fastest. The scheduler matches those rules against the cluster's model
catalog, which the cluster owner keeps, so the same crew runs on any cluster that has at
least one model that can call tools. See the catalog, and whether it has one:

```bash
kmctl model list
```

## What it can read

By default the crew reads only the namespace it is installed into: its Role covers that
namespace, and its prompts say so. Every answer names the namespace, and a question about
other namespaces or the whole cluster gets a plain "this crew reads only ..." with the way
to widen it. Set `access.clusterWide: true` in `values.yaml` and redeploy (the `helm upgrade` above) to
widen both: a ClusterRole lets the tool server read every namespace, still read-only and
without Secrets, and the prompts switch with it: the specialists read every namespace
unless a question names one, and the crew names the namespace of each resource it reports.

## Read-only by design

The tool server runs with `--read-only`, so it offers no tool that changes the cluster, and its
Role grants only get, list, and watch. Secrets are not readable at all: Kubernetes cannot
grant a Secret's name without its data, so the crew names Secrets from the references in
pod specs instead.

## Its results are the workspace

Every tool result a specialist gets is stored as a file in the discussion's workspace, and a
small one is posted in the discussion as well. Each agent declares what it does with the
workspace in `spec.workspace.access`: the toolers declare `write` (they store what they fetched and
read nothing), and the coordinator calls no tool, so it declares nothing. With the `reviewer` (`--members 5`) the crew also has an analyst that reads those
results to check what the toolers claim.
