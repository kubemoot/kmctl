# Lab-Ops "Crew" #2

Its Kubernetes name is `lab-ops-crew-2`: the crew's objects are named after it.

A small, complete Kubemoot crew scaffolded by `kubectl kmoot crew init`: a read-only guide to its own
Kubernetes namespace. Ask it what is running, what is wrong, and why; it reads the
namespace with real tools and answers from what it found. It never changes anything.

It works on any cluster with Kubemoot installed and needs no configuration: everything
it reads is in the namespace you install it into, starting with its own pods.

## The crew

- **coordinator** (`lab-ops-crew-2-coordinator`) picks the agents for each question and writes the answer.
- **workloads** (`lab-ops-crew-2-workloads`, tooler): Pods, Deployments, ReplicaSets, StatefulSets, and Jobs.

Scaffold with `--members 5` for the full crew of five agents: workloads, events,
networking, config, and a reviewer.

## Your first five minutes

**1. Install it.**

The crew's prompts name no namespace: Kubemoot tells each agent the namespace it runs in. Every
manifest names `lab-ops-crew-2` in its `metadata.namespace`, so `apply` needs no `-n`. For another
namespace, scaffold again with `kubectl kmoot crew init lab-ops-crew-2 --moot <name>`.

```bash
kubectl get moot lab-ops-crew-2 >/dev/null 2>&1 || kubectl create -f ../lab-ops-crew-2-moot.yaml
kubectl wait --for=jsonpath='{.status.namespace}'=lab-ops-crew-2 moot/lab-ops-crew-2 --timeout=2m
kubectl apply -f access/
kubectl kmoot apply -f .
kubectl kmoot crew wait lab-ops-crew-2 -n lab-ops-crew-2   # wait until the crew can answer
```

A Moot owns the namespace, so it comes first: the operator creates `lab-ops-crew-2` for the Moot
`lab-ops-crew-2` and deletes it with the Moot. Who may ask the crew is set by that Moot, not by the
crew: its one door serves every crew in the namespace. `kubectl kmoot crew init` wrote
`lab-ops-crew-2-moot.yaml` next to this directory. It lets anyone who can reach the door ask, which a
try-out on your own cluster needs when your kubeconfig has no bearer token. The line creates it only
when it does not exist: one that exists is never replaced. The same step is
`kubectl kmoot moot create lab-ops-crew-2` with the defaults of the install, which require identity.

**2. Ask it something.**

```bash
kubectl kmoot conversation ask lab-ops-crew-2 "List the pods in this namespace and their status." -n lab-ops-crew-2
```

The answer names the crew's own pods: you can check it with `kubectl get pods -n lab-ops-crew-2`.
Ask it to delete something and it declines: it is read-only by its prompts and by its RBAC.

**3. Run its fitness suite.**

```bash
kubectl kmoot fitness run -f fitness/fitness.yaml -n lab-ops-crew-2
kubectl kmoot fitness get lab-ops-crew-2-starter -n lab-ops-crew-2
```

Each scenario asks a question whose answer the namespace itself proves. Delete the suite
before running it again: `kubectl delete crewfitnesssuite lab-ops-crew-2-starter -n lab-ops-crew-2`.

**4. Change one rule and see the difference.** The crew's behavior is markdown in ADL. The `lab-ops-crew-2-coordinator` module in `promptmodules.yaml`, which shapes the answer, holds the
coordinator's. In its `answer` component, add one rule:

```text
ALWAYS end with a one-line summary that starts "In short:"
```

Apply it again (`kubectl kmoot apply -f .`); the operator rolls the agents. Ask the
same question: the answer now ends with that line.

## What is here

- `crew.yaml`: the Crew and its CrewSchedulingPolicy.
- `agents.yaml`: the coordinator and the agents. Agents declare capabilities, never a
  model.
- `promptmodules.yaml`: every prompt, in ADL, one PromptModule each (spec.file and layer labels).
- `tools.yaml`: the Kubernetes MCP server, read-only, and the MCP gateway the agents reach it through.
- `access/rbac.yaml`: the read-only Role the tool server runs with (apply it with kubectl).
- `access/fitness-scenarios.yaml`: the fitness scenarios as a ConfigMap, so the deployed crew carries
  its tests (apply it with kubectl).
- `fitness/fitness.yaml`: the fitness suite.
- `../lab-ops-crew-2-moot.yaml`: the Moot for a try-out, which owns the namespace, written next to this directory.

## Where its models come from

The crew ships no models and names no model server. Its CrewSchedulingPolicy, in
`crew.yaml`, states what it needs: every phase requires a model that can call
tools; mulling then leans on `qualityBias` (larger models for reasoning) and triage favors the
model measured fastest. The scheduler matches those rules against the cluster's model
catalog, which the cluster owner keeps, so the same crew runs on any cluster that has at
least one model that can call tools. See the catalog, and whether it has one:

```bash
kubectl kmoot model list
```

## What it can read

This bundle reads only the namespace `lab-ops-crew-2`: its Role binds there, and the crew is told
it runs in it. Every answer names that namespace, and a question about other namespaces or the
whole cluster gets a plain statement that this crew reads only that namespace. For read-only access to the whole cluster,
scaffold the crew as a Helm chart (`kubectl kmoot crew init lab-ops-crew-2 --chart`) and set `access.clusterWide: true`.

## Read-only by design

The tool server runs with `--read-only`, so it offers no tool that changes the cluster, and its
Role grants only get, list, and watch. Secrets are not readable at all: Kubernetes cannot
grant a Secret's name without its data, so the crew names Secrets from the references in
pod specs instead.

## Its results are the workspace

Every tool result an agent gets is stored as a file in the discussion's workspace, and a
small one is posted in the discussion as well. Each agent declares what it does with the
workspace in `spec.workspace.access`: the toolers declare `write` (they store what they fetched and
read nothing), and the coordinator calls no tool, so it declares nothing. With the `reviewer` (`--members 5`) the crew also has an analyst that reads those
results to check what the toolers claim.
