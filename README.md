<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/kubemoot-horizontal-white-text.png">
  <img src=".github/assets/kubemoot-horizontal-color.png" alt="Kubemoot" height="64">
</picture>

# kmctl

[![Latest release](https://img.shields.io/github/v/release/kubemoot/kmctl?sort=semver)](https://github.com/kubemoot/kmctl/releases/latest) [![Build status](https://github.com/kubemoot/kmctl/actions/workflows/ci.yaml/badge.svg?branch=main)](https://github.com/kubemoot/kmctl/actions/workflows/ci.yaml?query=branch%3Amain) [![License: Apache 2.0](https://img.shields.io/github/license/kubemoot/kmctl)](https://github.com/kubemoot/kmctl/blob/main/LICENSE) [![OpenSSF Scorecard](https://img.shields.io/ossf-scorecard/github.com/kubemoot/kmctl?label=openssf%20scorecard)](https://scorecard.dev/viewer/?uri=github.com/kubemoot/kmctl)

`kmctl` is the command-line tool for working with crews and Kubemoot: the scriptable
counterpart to [CrewForge for VS Code](https://github.com/kubemoot/vscode-crewforge). It
is a client of the Kubernetes resources the Kubemoot operator manages, with the same
flags and output formats as `kubectl`.

## Install

Install the latest release. Each [release](https://github.com/kubemoot/kmctl/releases)
holds a static binary per platform (`linux` and `darwin` on `amd64` and `arm64`, as
`.tar.gz`; `windows` as `.zip`), `checksums.txt`, and its signature.

### One line (Linux, macOS, and Windows through WSL)

```bash
curl -fsSL https://kubemoot.org/get-kmctl | sh -
```

The script picks your OS and CPU, checks the archive against `checksums.txt` (and the
Sigstore signature when `cosign` is installed), installs to `$HOME/.kmctl/bin/kmctl` without
sudo, and starts `kmctl install` when a terminal is attached. Arguments after `sh -s --` go to
`kmctl install`. `KMCTL_VERSION`, `TARGET_OS` and `TARGET_ARCH` override the defaults.

### Linux and macOS by hand

```bash
V=$(curl -fsSLo /dev/null -w '%{url_effective}' https://github.com/kubemoot/kmctl/releases/latest | sed 's|.*/v||')
OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
BASE="https://github.com/kubemoot/kmctl/releases/download/v${V}"
cd "$(mktemp -d)" \
  && curl -fsSLO "${BASE}/kmctl_${V}_${OS}_${ARCH}.tar.gz" \
  && curl -fsSLO "${BASE}/checksums.txt" \
  && grep " kmctl_${V}_${OS}_${ARCH}.tar.gz\$" checksums.txt | if command -v sha256sum >/dev/null; then sha256sum -c -; else shasum -a 256 -c -; fi \
  && tar xzf "kmctl_${V}_${OS}_${ARCH}.tar.gz" kmctl \
  && sudo install kmctl /usr/local/bin/
kmctl version
```

### Windows

In PowerShell, in a new empty folder. The checksum is checked before the archive is extracted, and the command stops if it differs:

```powershell
$V = (Invoke-RestMethod https://api.github.com/repos/kubemoot/kmctl/releases/latest).tag_name.TrimStart('v')
$Arch = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64') { 'arm64' } else { 'amd64' }
$Zip = "kmctl_${V}_windows_$Arch.zip"
$Base = "https://github.com/kubemoot/kmctl/releases/download/v$V"
Invoke-WebRequest "$Base/$Zip" -OutFile $Zip
Invoke-WebRequest "$Base/checksums.txt" -OutFile checksums.txt
$Want = ((Get-Content checksums.txt | Where-Object { $_ -match ('\s' + [regex]::Escape($Zip) + '$') }) -split '\s+')[0]
if ((Get-FileHash $Zip -Algorithm SHA256).Hash -ne $Want) { throw "checksum mismatch for $Zip" }
Expand-Archive $Zip -DestinationPath .
.\kmctl.exe version
```

Then move `kmctl.exe` to a folder on your `PATH`.

### Verify the signature

Releases are signed without a stored key. With [cosign](https://docs.sigstore.dev/cosign/system_config/installation/),
run this in the directory the Linux and macOS commands left you in:

```bash
curl -fsSLO "${BASE}/checksums.txt.sigstore.json" && cosign verify-blob checksums.txt \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/kubemoot/kmctl/\.github/workflows/publish-release\.yaml@' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

A verified `checksums.txt` vouches for every archive in it. The release also carries
build provenance (`kmctl_<version>.intoto.jsonl`); verify it with
`gh attestation verify <archive> --repo kubemoot/kmctl`.

## Installing Kubemoot with kmctl

`kmctl install` brings up Kubemoot on one machine from the published charts: the operator, NATS, a
model server and a starter crew (`hello`, in the namespace `hello`). It needs `kubectl` and `helm`, and
`docker` and `kind` for a new kind cluster (Linux, macOS, or Windows with WSL).

```sh
kmctl install                      # ask where, and which model server, then install
kmctl install --plain              # the same questions as plain line-by-line prompts from stdin
kmctl install --new-kind --model-server host --yes      # asks nothing (CI)
kmctl install --context my-cluster --model-server cpu --yes
kmctl install --model qwen3:14b    # use this model instead of the suggestion
kmctl install --accelerator-memory 12   # suggest a model for 12 GiB (0 means CPU only)
kmctl uninstall --plan             # what an uninstall would remove
kmctl uninstall                    # remove exactly what the install recorded
```

**Questions and flags.** Where to install (a new kind cluster, the default, or one of your kubectl
contexts, filterable with `/`), which model server, and one confirmation. Each has a flag, and a question
a flag answers is not asked: `--context NAME` or `--new-kind` (`--kind-name`), `--model-server host|cpu`
(`--model-endpoint URL` says where this machine reaches a host server, on this machine or another), `--yes` (the confirmation),
`--model NAME` and `--accelerator-memory GiB` (below), `--ask "QUESTION"` (put a question to the crew at the end and wait for the answer, for CI), `--rerun` (go on into an install kmctl recorded, with the answers it was given; an install whose crew answered says so and exits 0), `--chart`, and `--version` (below). On a terminal the questions are arrow-key menus and slow steps show
a spinner and, where progress can be measured, a bar. With `--plain`, or when stdin or stdout is not a terminal, they are plain prompts read from
stdin, colour appears only on a terminal with `NO_COLOR` unset, and a question that cannot be asked stops
the install and names its flag.

**`--yes` and the flags print their decisions.** A question that `--yes` or a flag answers draws no menu; the install prints one
line for it instead, naming the flag that sets it, for example `Model: qwen3:8b (suggested; set with --model)`. The summary names
what will run (the Kubemoot version, or "from DIR" with `--manifests`; for a new kind cluster the node image) and which memory limits
the install: the nodes' allocatable memory for a context, or for a new kind cluster the machine's free memory against what Docker may
use. A bad flag stops before anything is read: a negative `--accelerator-memory`, and `--version` together with `--manifests` (a
release candidate takes both with `--source`). Manifests of an older release (for example without `crew/moot.yaml`) are refused with
the version found and how to get matching ones. Ctrl-C at a question prints "Cancelled. Nothing was changed." and exits 130. When it
finishes, the install prints the kubectl context it used (your current context is unchanged) and the next command to run.

**Checking your clusters.** When the "where" menu is shown, the install first checks every context at once (about 3
seconds each, behind a spinner) with the same checks a pick would run, and labels the ones that cannot take
the install: "not reachable", "already has Kubemoot", "too little memory (N GiB free, M needed)" or "missing
what the install needs". Usable contexts come first after the kind default. A labelled context can still be
picked and gets the usual refusal. `--context` and `--new-kind` run no checks.

**Accelerator and model.** The install looks for an accelerator on this machine: an NVIDIA GPU (through
`nvidia-smi`, also at `/usr/lib/wsl/lib/nvidia-smi` on WSL, and `nvidia-smi.exe` on Windows) or Apple
Silicon, whose unified memory counts at about 70% of the RAM. With several GPUs it uses the one with the
most memory. A tool that is missing, fails or prints something unreadable means "none found" and the
install goes on; `--accelerator-memory GiB` sets the memory by hand, and `0` means CPU only.

With a host Ollama it then asks "Which model should the crew use?" from a short list: the largest model
that fits first and marked recommended, then the others that fit, then those that need more memory
("needs 24 GB, your accelerator has 8 GB", the smallest first), and last "Other: type a model name". The list is a suggestion, not a limit:
any name is accepted, and one outside the list is flagged as not tested with Kubemoot. Picking one that will not fit asks "Download anyway?" (the
default is No and the menu comes back); `--model NAME` with such a model is allowed and prints the same warning. A name is checked
against Ollama's syntax (no spaces), and an empty `--model ""` is refused. `--plain` asks the question as a plain line prompt that shows the
default (`Enter a number between 1 and 5 [1]:`); `--yes` takes the recommended model without drawing a menu. Models
already on the server that are not in the list appear too, except embedding models (Ollama's `/api/show`
capabilities must include `completion`), with those that can call tools first. When Ollama lacks the model, the
install downloads it first (`/api/pull`, with progress, bounded by `--download-timeout`) and stops before
touching the cluster if the download fails. With an NVIDIA GPU and no model server on the machine, the
install says so and offers to stop so you can install Ollama (https://ollama.com/download), or to run the
small CPU model in the cluster.

| Accelerator memory | Model (Ollama tag) | Hugging Face repository (vLLM) |
|---|---|---|
| 24 GiB or more | `qwen3:32b` | `Qwen/Qwen3-32B-AWQ` |
| 12 GiB or more | `qwen3:14b` | `Qwen/Qwen3-14B-AWQ` |
| 6 GiB or more | `qwen3:8b` | `Qwen/Qwen3-8B-AWQ` |
| CPU only | the quickstart's CPU model (`modelServers` in the release's `operator-values.yaml`; `qwen2.5:1.5b` for releases older than that entry) | |

The list is `internal/install/models.yaml`; each entry also records the context length, the size of the
Ollama download (the vLLM AWQ repositories are about 6, 10 and 19 GB) and whether a Kubemoot crew has been measured on the model. With `--model-server cpu`, `--model` takes the release's CPU model or any other entry small enough for the in-cluster Ollama. The Ollama image (tag and digest) comes from the release's `ollama.yaml`, and the sizes the plan shows from its `downloads:` list in `models.yaml`; a size the list lacks is shown as "size not known".

**Why the model is configured.** Kubemoot reaches Ollama through its OpenAI-compatible API, which cannot set the
context window, so Ollama would serve its short default. After the download the install therefore asks Ollama
(`POST /api/create`) to configure the model: a named variant, `<tag>-kubemoot`, that holds `num_ctx` (8192 tokens with no
accelerator, 16384 under 12 GiB of accelerator memory, 32768 from 12 GiB). It adds no weights and downloads nothing;
the weights load into accelerator memory on the crew's first call. The crew's Model is that variant, with
`contextLength` to match; one that already has the same window is reused. If it cannot be configured,
the install stops before the cluster changes. The model file names both the base tag and the variant and says
how to change the window (configure it again with another `num_ctx`, then edit `contextLength`).
The file also holds a Model for the base tag with `disabled: true`: Ollama reports the base too, and
Kubemoot's catalog would offer it at the short window Ollama serves it at, so the crew can use only the variant. A Model of another name that points at the base model would still run at
Ollama's 4096 window.
The in-cluster CPU Ollama is made with `OLLAMA_CONTEXT_LENGTH=8192` (unless the release's `ollama.yaml` sets it), and its Model declares the same `contextLength`.
`kmctl uninstall` removes the configured variant only when this install made it, and never the base model.

**The model file.** The model server and the model are written to `<config>/kubemoot/model.yaml` (under
`$XDG_CONFIG_HOME`, else `~/.config`) and applied from it. The file starts with a comment that says what to
edit and how to apply it (`kubectl apply -f`, after `ollama pull` when the tag changes). A file from an
earlier install is shown (its model is named in the summary) before it is replaced, and the replaced model
is recorded. `kmctl uninstall` deletes the objects the file made and leaves the file, and says so.

Before anything changes, the install shows what it will do: where, the accelerator, the model server, the
model and its download, memory needed and free, what is installed (Kubemoot, NATS, the starter crew) and
what is not (Observability: Grafana, Prometheus and Tempo). `--dry-run` shows the same and also what it would
download and write, and changes nothing. The install ends with a readiness check of the starter crew (it asks the
crew a question only with `--ask "QUESTION"`) and then prints how to ask yourself (`kmctl conversation ask`), where the model file is, and `kmctl uninstall`.

**Version and manifests.** `--version X.Y.Z` picks the Kubemoot release: its chart and the installer
manifests of the same GitHub release, installed together. The default is the newest final release; the form
lists the last few finals with the newest preselected, and `--plain` or `--yes` take the flag or the default
without asking. `--chart-version` is the old name and still works. A release that does not publish
`installer-manifests.tar.gz` is refused with the oldest version that does. kmctl downloads the manifests and
`checksums.txt`, checks the SHA-256, and verifies the Sigstore signature of `checksums.txt` itself (sigstore-go,
no cosign needed): the signer must be the Publish Release workflow of kubemoot/kubemoot on refs/heads/main (an exact match: a tag or branch ref is refused), certified by GitHub's
OIDC issuer. Any failure refuses. By hand: `cosign verify-blob --bundle checksums.txt.sigstore.json
--certificate-identity https://github.com/kubemoot/kubemoot/.github/workflows/publish-release.yaml@refs/heads/main
--certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt`.

**Opt-ins (zero trust by default).** Release candidates are not on the public sources, so
`--version 0.98.0-rc.5` is refused unless `--source oci://HOST/PROJECT` names the registry that holds
`charts/kubemoot-operator` and the images (kmctl sets `global.imageRegistry`), and `--manifests DIR` supplies
the manifests (the `quickstart` directory of a checkout at the candidate's commit; no candidate manifests are
published). `--manifests DIR` also serves air-gapped installs; it skips the checksum and says so. The `KMCTL_MANIFESTS` environment variable is the same as `--manifests` (the flag wins; an empty value is ignored). A Harbor
registry is reachable only from inside the cluster, so candidate installs run there (an ARC runner or another
in-cluster job). `--insecure-registry` allows plain HTTP (`--source oci+http://...`) or an unverified
certificate; `--allow-unsigned` skips the signature check. None is on by default or inferred from the version.
Each prints one WARNING line naming what was not verified, is recorded in the install record (`optin=`), and
is listed by `--dry-run`.

**Dry run, values, timeouts.** `--dry-run` runs every check and prints the plan (cluster, model server,
version, what would be created, the opt-ins) and changes nothing. `--set key=value` and `-f/--values FILE`
(both repeatable, overlaid left to right, after kmctl's own values) go to the Kubemoot operator chart. Every
wait ends on the state it waits for; the timeouts are safety nets, each a flag: `--readiness-timeout` (default
45m, enough for a 6 GB download on a slow home link; it counts only time without progress), `--download-timeout`
(the manifests and the model download, 30m), `--ask-timeout` (the first question, 15m) and, for uninstall,
`--timeout`. A rollout waits while its pods progress (bytes arriving at the nodes, or a container moving on: an init
container completing, a container starting, restarting or becoming Ready; a pod that waits unchanged for a volume or
Secret is no progress) and stops at once, naming the pod and the reason, on `ErrImagePull`,
`ImagePullBackOff`, `InvalidImageName`, `CrashLoopBackOff`, `CreateContainerConfigError` or a pod no node can
take (`Unschedulable`), for the pods of the rolling workload only (an image that cannot be downloaded gets a minute's
grace first, for a registry login being fixed). While the model server image downloads, the live line says so ("pulling the
ollama/ollama image"). A timeout says in plain words what did not become ready, names
the flag, gives the `kubectl describe` line to look closer, and leaves the cluster as it is for you to inspect
(`kmctl uninstall` removes it). Output shows `Step N of M` for each step; with `--plain` or in a CI log it
prints a start line, a done line with the elapsed time, and an ASCII bar line at most every 10 percent or 15
seconds, no escape codes.

**Memory.** Before anything changes it reads the free memory (`MemAvailable` on Linux and WSL, `vm_stat`
on macOS, plus the container engine's limit; for an existing context, the cluster's allocatable memory)
and stops with how much is free, how much is needed and what to do. It needs 3 GiB with a model server on
the machine and 9 GiB with the CPU model (3 GiB base, 6 GiB for the model). With less than 9 GiB and no host
server it points to installing Ollama on the host.

**Host model servers.** It looks, in this order, at `--model-endpoint URL` (any host name or address, not only this
machine; when given it is the only address looked at), then at the address the `OLLAMA_HOST` environment variable
names (read the way Ollama reads it: a bare host, `host:port` or a URL; `0.0.0.0` or no host means this machine; the port is 11434
when missing, and 80 or 443 for an `http://` or `https://` URL with none), then at Ollama (`localhost:11434`,
`/api/tags`) and an OpenAI-compatible server such as vLLM (`localhost:8000`, `/v1/models`). Each server found is
listed once, with its models. The question "which model server" always offers "A model server at another address":
it asks for a URL or `host:port` (a bare host is taken as Ollama's port, 11434), probes it as the defaults are
probed, and on a failure shows why and asks again or goes back to the menu. When nothing was found the menu says
so in plain words. With `--yes` nothing is asked: `OLLAMA_HOST` is honored, and with no server found the CPU
model is used, or `--model-server host` stops and names `--model-endpoint`. A dry run on Docker Desktop with a private `--source` stops with an error, as the install would. The server is registered as the
crew's ModelServer (`ollama-host`, or `vllm-host`). A server on this machine is reached through
`host.docker.internal` (Docker Desktop, macOS, WSL with Docker Desktop) or the gateway of the `kind` docker
network (Linux), so it must listen on an address the cluster can reach (for Ollama, `OLLAMA_HOST=0.0.0.0`); a server on
another machine is used at the address it was given, and the cluster's nodes must be able to reach it. A vLLM
server runs with `--enable-sleep-mode` and `VLLM_SERVER_DEV_MODE=1`. With none found it offers the small CPU
model and says answers will be slow. It never installs Ollama.

**Refusals and the record.** It refuses an unreachable context, a context that already has Kubemoot (unless
`--rerun` into an install it recorded, in the same cluster), and a cluster that lacks Kubernetes 1.35, a default
StorageClass or the permissions it needs (NATS, the vector store and the in-cluster Ollama keep their data on
PersistentVolumeClaims). The in-cluster Ollama keeps its models on a 10 Gi claim, `ollama-models`, so a restart of its
pod, the operator or the node does not download them again; if that claim stays Pending with a warning from the
cluster, the install stops and says why, and `kmctl uninstall` deletes the claim with the rest of Ollama. An older
release whose `ollama.yaml` has no claim is installed as before. What it creates is recorded under
`~/.config/kubemoot/quickstart/<context>.state` (the record the shell quickstart also writes), before the
first change. A new kind cluster replaces a record left for the same context, since kind lists no cluster of that name
and the record describes one that is gone (an uninstall cut short); a record for a cluster that exists but does not
match is still refused. `kmctl uninstall` reads only that record, acts only on the cluster whose fingerprint matches,
stops at Moots it did not create (`--include-others`), and deletes a kind cluster only when the install made
it (`--keep-cluster` empties it instead). A CRD group or Secret that existed before the install is never recorded, so
never removed. With no record, `kmctl uninstall --context NAME` considers only objects labelled
`kubemoot.ai/created-by=quickstart` (never CRDs or the cluster) and always asks. `--timeout` (default
`UNINSTALL_TIMEOUT` seconds, else 600) bounds each deletion. The install ends with a readiness check; the crew is
asked a question only with `--ask`, and its answer is shown. Your current kubectl context is not changed.

## First use

Point your kubeconfig at a cluster that runs Kubemoot, then:

```bash
kmctl status                 # is the cluster reachable and is Kubemoot installed?
kmctl version                # kmctl's version and the cluster's Kubemoot release
kmctl crew init demo            # scaffold a new crew in ./demo: one coordinator, and demo-moot.yaml beside it
kmctl moot list              # the Moots whose namespace you may view
```

A Moot is a project's durable layer. It is cluster scoped, named for the project, and owns one
namespace that the operator creates and deletes with it (`status.namespace`). Who may ask a crew is
set by the Moot that owns its namespace, not by the crew, so the scaffold's crew files set no
access and name no Moot. `crew init` writes `demo-moot.yaml` next to the crew's directory, never
inside it, for a try-out on your own cluster: a cluster-scoped Moot named `demo` whose
`namespacePattern: "*"` makes the namespace `demo`, and which lets anyone who can reach
the door ask. The next step creates that Moot only where it does not exist, waits for the
operator to report its namespace, and then deploys the crew into it; it never replaces a Moot that
exists. Every namespace with a crew has a Moot: when a crew appears in a namespace no Moot owns,
the operator makes a default Moot named after the namespace, with secure defaults.

The scaffold also writes `.vscode/settings.json` and `.vscode/extensions.json`, so the crew
opens in VS Code with its manifests checked against the Kubemoot JSON Schemas (a Kubemoot
release asset) and no Problems; `--schema-url` points them at a mirror.

Shell completion for bash, zsh, fish, and PowerShell comes from `kmctl completion <shell>`;
the [user guide](https://kubemoot.org/docs/user-guides/kmctl/#shell-completion) shows how
to install it for each shell.

## A new crew is one coordinator

`kmctl crew init demo` scaffolds one coordinator and nothing else. Until you add agents, the crew
answers each question from its coordinator, which means from the model's own knowledge: it has no
tools and cannot read your cluster. Add agents one at a time, each with a purpose in your own
words (the command writes files and changes nothing in a cluster; apply the crew again afterward):

```bash
kmctl agent add pod-reader --crew ./demo --role tooler \
  --purpose "Reads the pods of this namespace and says which are unhealthy" --category kubernetes
kmctl apply -f ./demo
```

`--role` says how Kubemoot sees the agent:

| Role | What it is |
|------|------------|
| `tooler` | Calls tools and reports what they return. Add an MCPServer to the crew and list the tools it may call in the agent's `enabledTools`. |
| `analyst` | Reasons over what the others found; it holds no live tools. |
| `researcher` | Adds background to the answer, such as a web search, without gating it: the crew does not wait on it to settle. |

The coordinator is never added this way: a crew has one. `--purpose` becomes the agent's description
and its system prompt, in ADL. Every added agent also uses the crew's shared `<crew>-discussion-protocol` and `<crew>-response-style` modules (in `promptmodules.yaml`; every object of a crew carries the crew's name, so two crews fit in one namespace), so the rules for taking part in a discussion are written once; edit them to change how every agent behaves. `--category` is a word of your own (a label value, so no spaces) kept
as `kubemoot.ai/category`; only people read it, in the CATEGORY column of `kmctl agent list` and in
`kmctl crew describe`, and Kubemoot ignores it. Without `--purpose` or `--role`, the command asks, and
explains each choice.

The Kubernetes-reading starter (workloads, events, networking, config and a reviewer, with a
read-only Kubernetes MCP server and a fitness suite) is an archetype:
`kmctl crew init demo --archetype=kubernetes-reader --members 3`. `--members` (1 to 5, default 1)
applies to that archetype only.

## Crew status and waiting

A crew reports two separate things. It is **reconciled** when its agents, gateways, and
policies exist as declared (`READY`). It **can answer** when a model in the cluster catalog
can run its agents now (`CAPACITY`, the `CapacityAvailable` condition). Accelerators come and
go, so a crew can be reconciled and still wait for one (phase `WaitingForCapacity`).

`CONTEXT` is what the crew's context costs: the system prompt plus the tool definitions each agent
sends with every call, in characters (`12.4k chars`). `kmctl crew describe demo` and `kmctl crew get demo`
break it down per agent (prompt characters, tool characters, tool count) and per model (the last and
average prompt tokens the model server counted, with the number of samples). An agent that has not
reported shows `no report`, and a crew where none has shows `-`. kmctl reads these figures from the
Crew status and never computes them; `-o json` and `-o yaml` carry the status as is.

```bash
kmctl crew get demo -o wide    # READY, PHASE, CAPACITY, and the capacity reason
kmctl crew get demo            # also the capacity message and the last retention cleanup
kmctl crew list                # CONTEXT: prompt plus tool characters the crew sends, or - before any agent reports
kmctl crew wait demo           # wait until the crew can answer
kmctl crew wait demo --for reconciled   # wait only until it is reconciled as declared
```

While no model fits, `crew wait` prints `waiting for an accelerator:` and the scheduler's
reason, and keeps waiting; the crew answers when a model returns. `conversation ask` prints the
same note before it asks a crew that is waiting, and asks anyway. Against a Kubemoot that does
not report `CapacityAvailable` (0.95), `CAPACITY` shows `<none>` and a crew can answer when it
is reconciled and its phase is `Ready`.
`crew wait` also requires every agent of the crew to have a Ready pod, and prints which agent
it still waits for (`waiting for agent NAME: no pod yet`, or the pod that is not Ready).

## Changing things

The Kubemoot dashboard changes nothing in Kubernetes: it acts as you when you sign in with a
token (`kmctl dashboard token --token-service-account NAMESPACE/NAME` prints an eight-hour one) and
asks a crew through its gateway, nothing more. A change is made with your own credentials, and
kmctl makes the ones the dashboard used to. Each command that changes state takes `--dry-run`,
and each one that cannot be undone asks first unless you pass `--yes`. That includes
`kmctl delete`: it names what it will delete (`Delete crew/demo in namespace demo?`) and
waits for `y`; `--yes` skips the question, and is required when there is no terminal to answer on (a script, a pipe, CI: without it the command exits 2 and changes nothing) and `--dry-run` has the API server check
the delete and changes nothing. A mistyped subcommand in a group (`kmctl crew lst`) is an error
with a suggestion and exit code 2, not help.

`-o` means the output format (`table`, `yaml`, `json`, ...) on every command that has it.
A command that writes a file or a directory names it with its own flag: `--dir` for
`crew init` and `memory export`, `--output-file` for `fitness download` and
`conversation export`. The old `-o`/`--output` spelling on those four still works for one
release, prints a deprecation message, and is hidden from help. A value of `-` is refused:
these commands write a file or directory, never standard output.

Every command in this section, and `apply`, `delete`, `conversation ask` and `model add`,
needs a usable Kubernetes context and fails before doing anything without one: no
kubeconfig, no current context, a `--context` that is not in the kubeconfig, a context
whose user has no credentials, a cluster that cannot be reached, or credentials the API
server refuses. The error says what is missing; fix it with `kubectl config use-context NAME`,
`--context NAME` or `--kubeconfig PATH`. Reading commands, and `crew init`, `version` and
`completion`, keep working as before.

| To do this | Run | It writes through |
|------------|-----|-------------------|
| Run a tier of a crew's fitness scenarios | `kmctl fitness run --tier smoke\|standard\|full --crew CREW` | a create of a `CrewFitnessSuite` with `spec.tier` (you need `create` on `crewfitnesssuites`); the operator chooses the scenarios when it starts the suite |
| Pause, resume or stop a fitness suite | `kmctl fitness pause\|resume\|stop SUITE` | a merge patch of the suite's spec (you need `patch` on `crewfitnesssuites`) |
| Pin or remove an MCP server report verdict | `kmctl mcp report pin REPORT --verdict use\|caution\|avoid`, `kmctl mcp report unpin REPORT` | a merge patch of the report's spec (you need `patch` on `mcpserverreports`) |
| Add, change, delete or clear crew or Moot memory, or import an OMPI export into it (asks first for delete and clear; `--yes`, `--dry-run`) | `kmctl memory add\|edit\|delete\|clear CREW ...`, `kmctl memory import CREW -f EXPORT` | the operator's memory API, as the caller (you need `update` on the Crew, or on the Moot with `--scope moot`) |
| Stop, pause or resume a conversation, or erase it | `kmctl conversation stop\|pause\|resume\|delete CREW ID` | the namespace's door (the Moot's gateway), as the caller |
| Ask a conversation's first question again | `kmctl conversation replay CREW ID` | the same door, like `conversation ask` |
| Create a Moot; the operator creates its namespace (`--namespace-pattern`, one `*` for the Moot's name, `--dry-run`) | `kmctl moot create NAME [--namespace-pattern 'moot-*']` | a create of the cluster-scoped `Moot` (you need `create` on `moots`); kmctl never creates a namespace |
| Delete a Moot, its crews, its data and the namespace it created (lists them and asks first; `--yes`, `--dry-run`) | `kmctl moot delete NAME` | a delete of the `Moot` (you need `delete` on that Moot); the operator's finalizer does the rest. Export first with `kmctl memory export CREW -n NAMESPACE --scope moot`: there is no way back |
| Remove a crew or a suite run (asks first; `--yes`, `--dry-run`) | `kmctl delete crew NAME`, `kmctl delete crewfitnesssuite NAME` | a delete of the resource; the operator cleans up |

```bash
kmctl fitness run --tier smoke --crew demo -n demo   # a few scenarios that take every call path
kmctl fitness get demo-smoke-x7k2p                        # the tier, the path-coverage table and its gaps
kmctl fitness stop demo-starter --dry-run            # the API server checks it and your access
```

```bash
kmctl memory add demo hardware gpu0 "RTX 5090" -n demo
kmctl memory edit demo hardware gpu0 "RTX 5090, 32 GiB" -n demo
kmctl memory delete demo hardware gpu0 -n demo   # asks first; --yes skips it
kmctl memory clear demo -n demo                  # asks, then deletes every fact of the crew
kmctl memory add demo policy backups "restores are tested monthly" --scope moot -n demo
```

Memory lives in the Moot store, and these commands change it through the operator's memory API
(the aggregated `reports.kubemoot.ai` API, else the operator's report Service), as you: no
port-forward to the store and no NATS address. `--scope crew` (the default) needs `update` on the
Crew, `--scope moot` needs `update` on the Moot. A topic and a key are 1 to 64 letters, digits,
dots, hyphens or underscores. The store refuses a value that holds a credential. A 502 that says
the change was made but could not be recorded means the audit trail missed it: do not repeat it.
Reading memory is [below](#taking-memory-away).

Stopping, pausing, resuming and deleting a conversation go through the discussion gateway
that serves the crew, which checks who is asking; kmctl does not publish raw messages to the bus or
purge a stream. The owner of a conversation may do all four. An operator needs the
ClusterRole `kubemoot-conversation-controller` and a `--reason`, which the gateway audits.

```bash
kmctl conversation stop|pause|resume homelab-pilot 6733c361 -n crew-homelab-pilot
kmctl conversation delete homelab-pilot 6733c361     # asks, then erases and prints what it removed
kmctl conversation delete homelab-pilot 6733c361 --force --yes --reason "erasure request 88"
```

`stop` says what happened and its exit code follows. `stopped` (the turn confirmed it
abandoned the work), `cancelled` (a question still waiting in the crew's queue, removed before
the crew saw it) and `nothing_to_stop` (every turn had already finished) exit 0. `unconfirmed`
(the crew did not confirm in time, the work may still be running) and the 409 for a question the
crew has just taken (stop again in a moment) exit non-zero. A stopped turn closes with a text
that says you stopped it; `ask` and `watch` show it as `STOPPED`, report `"outcome":"stopped"`
with an empty `answer` in `-o json`, and exit non-zero because the crew gave no answer.

`kmctl conversation get CREW ID` shows the conversation's state and each turn's (queued with its
place in the crew's queue, running, paused, stopped, finished), read from the gateway, so it
answers for a conversation another client started. While a question waits in the queue, `ask`
and `watch` print its place on stderr (the live view shows it in its header).

`delete` removes the conversation from every store that holds it and prints the gateway's
report: what it removed per store, and what it cannot remove (logs and backups). A
conversation with a running discussion is refused (409) unless you pass `--force`, which stops
it first. If a store could not be cleared the report names it; repeat the delete. The gateway
has no dry run, so `delete` has no `--dry-run`; `conversation export --report` shows what a
conversation holds. Unloading a model is still not a kmctl command.

## Taking conversations away

```bash
kmctl conversation export homelab-pilot 6733c361                    # ./homelab-pilot-conversation-<id>.zip
kmctl conversation export homelab-pilot 6733c361 9f1e22a0 --output-file review.zip   # a zip of zips plus a manifest
kmctl conversation export homelab-pilot 6733c361 9f1e22a0 --report  # the manifest only, no zip
```

The operator builds the zip on request and keeps no copy. When the operator serves its
aggregated report API (`reports.kubemoot.ai`), kmctl reaches it through the API server with your
own kubeconfig, whatever it signs in with (a client certificate, OIDC or a token). Otherwise, or
with `--operator-namespace`, `--operator-service` or `--token-service-account`, kmctl
port-forwards to the report service (`kubemoot/kubemoot-operator-report`) with your kubeconfig
token. Either way you need `get` on the Crew. After a download of
several conversations, kmctl prints each ID the manifest lists as refused, expired or failed.
The file is written whole or not at all and never overwrites an existing one.

## Taking memory away

`kmctl memory export CREW` writes memory in the interchange format of the Open Memory Protocol
Initiative (OMPI), exchange-and-runtime working spec v0.6: a `manifest.json` and one JSON memory
object per fact under `memories/`. Every document is checked against the spec's schema before
anything is written, and the directory (`--dir`, default `./<crew>-memory`) is written whole or
not at all; it must not exist or be empty.

```bash
kmctl memory export demo -n demo                      # the crew's facts
kmctl memory export demo -n demo --scope moot         # the facts the Moot keeps, shared by every crew
kmctl memory export demo -n demo --scope person       # your own facts, kept about you
kmctl memory export demo -n demo --report             # what would be left out, with no files written
```

`--scope crew` (the default) and `--scope moot` are built by the operator from the Moot store and
downloaded, reached as `conversation export` reaches it; you need `get` on the Crew. `--scope person`
is read from the Moot's door as the person you signed in as (`kmctl login`), because only the door
has verified who you are, and kmctl builds the export with the operator's mapping. The export is
always screened: a fact whose value, topic or key holds a credential is left out and never printed
as text (`--report` lists what the operator left out). Treat the files as data: the facts are
text agents wrote. Compliance tests with fixtures from the spec pin the output to v0.6.

## Who is asking

`kmctl conversation` reaches the discussion gateway that serves the crew through a port-forward
to its pod and sends your kubeconfig's bearer token with each request. Every namespace with a
crew has a Moot, which has one door for every crew in it: kmctl finds the Moot whose
`status.namespace` is the crew's namespace, whatever its own name, through the operator's reports
API (`GET /apis/reports.kubemoot.ai/v1alpha1/moots`, which lists as you only the Moots whose
namespace you may view; you need `get` on crews there, and no cluster-wide right on `moots`),
reads its `status.doorAddress`, forwards to that Service
(`moot-door`), and names the crew in each call. The operator creates the Moot when a crew appears
and none is declared, with secure defaults (identity required, Kubernetes tokens checked); until
it exists kmctl says "the Moot is being created" and sends nothing. The Moot's `spec.door.access` uses the token to know who you are: each
conversation belongs to the caller that started it, and `conversation list` shows yours. A crew
may narrow who may ask it (`spec.discussion.restrictTo`) and never widen it. A Moot with
`allowAnonymous: true` (the one `kmctl crew init` writes for a try-out) accepts the call and the
token only names the owner of the conversation. kmctl never prints or logs the token.

**Operators.** Reading another caller's conversation needs `get` (to read one) or `list`
(to list all) on the crew's virtual `crews/conversations` resource in the `kubemoot.ai`
group, which the Kubemoot chart's ClusterRole `kubemoot-conversation-reader` grants, and a
reason of 1 to 200 characters, which the gateway audits:

```bash
kmctl conversation list homelab-pilot --all --reason "weekly review of unanswered questions"
kmctl conversation watch homelab-pilot 6733c361-aa0c-4bde-85c6-e143af23b251 --reason "ticket 1234: wrong answer"
```

Without the permission, another caller's conversation answers 404, the same as one that does
not exist.

**Signing in as yourself.** A namespace whose installer set `spec.door.access.oidc` on its Moot verifies
your own sign-in at the identity provider (Dex, Keycloak, Entra ID, anything that speaks
OpenID Connect), and each conversation then belongs to you, not to a Kubernetes account. Sign
in once:

```bash
kmctl login --crew homelab-pilot -n crew-homelab-pilot
kmctl conversation ask homelab-pilot "hello" -n crew-homelab-pilot
kmctl logout --crew homelab-pilot -n crew-homelab-pilot
```

`login` reads the issuer, the audience and the CA bundle from the Moot's `oidc` block (the
Moot of the namespace given with `-n`; `--crew` names a crew in it) through your kubeconfig, then runs the authorization code flow with PKCE: it opens your browser and
prints the address too, for a shell without one, and the identity provider redirects back to a
port kmctl opens on `127.0.0.1` only. `--device` uses the device flow instead, for a machine
with no browser, when the issuer offers it; `--no-browser` only prints the address.
`--oidc-issuer` and `--oidc-client-id` replace what the Moot names.

kmctl keeps the ID token and its refresh token in `os.UserConfigDir()/kmctl/tokens` (on Linux
`~/.config/kmctl/tokens`), one file per issuer, client and audience, mode 0600 in a 0700
directory, and refreshes it when it expires. `kmctl logout` deletes it. The token goes to the
namespace's door only. It is never sent to the Kubernetes API as a credential (kmctl still reaches
the cluster with your kubeconfig, for the port-forward; the token travels inside that
port-forward to the gateway, as your kubeconfig's token does today). kmctl never prints or
logs it. It is kept per issuer, client and audience, so every Moot that names the same
issuer and audience shares one sign-in, and a door receives your token when you ask a crew
in it: ask only crews whose author you trust. The issuer must be https (a loopback
address excepted), and so must every endpoint it advertises.

Conversation commands choose who you are in this order: `--token-service-account`, your saved
sign-in (when the Moot has an `oidc` block), then your kubeconfig's token. With no saved
sign-in, or one that expired and cannot be refreshed, kmctl tells you to run `kmctl login`
and never opens a browser by itself; it keeps your kubeconfig's token only for a door that
also accepts Kubernetes tokens (`tokenReview`, the default) and only when your kubeconfig has
one. A Moot with `tokenReview: false` and no saved sign-in never falls back to it.

kmctl runs on Linux, macOS and Windows; the private-file check on the saved sign-in applies
where file modes mean something (not Windows, where your user profile is the protection).

**What your identity provider needs.** A public client for kmctl (id `kmctl` unless you pass
`--oidc-client-id`; no secret, PKCE required) that allows redirects to `http://127.0.0.1` on any
port, and, because the crew's `audience` is usually the door's client, trust from the door's
client to kmctl's, so the issuer names the door as the token's audience when kmctl asks for the
scope `audience:server:client_id:<door audience>`. In Dex that is `public: true` on the kmctl
client, with no `redirectURIs` (Dex allows any loopback port only for a public client that lists none), and `trustedPeers: [kmctl]` on the door's. See the
[who is asking](https://github.com/kubemoot/kubemoot/blob/main/docs/concepts/who-is-asking.md)
page of Kubemoot for the whole setup.

### Signing in with a certificate

A kubeconfig that signs in with a client certificate (Talos, kind, k3s, and most cluster
admins) carries no bearer token. When the crew requires one, name a ServiceAccount you may
`create` on `serviceaccounts/token`:

```bash
kmctl conversation ask homelab-pilot "hello" --token-service-account ops/crew-operator
```

kmctl requests a ten-minute token for that ServiceAccount (TokenRequest) and sends it. The
crew sees the ServiceAccount as the caller, and the Kubernetes audit log records who
requested the token. When the crew declares `tokenAudiences`, add `--token-audience`.
Without `--token-service-account`, kmctl sends no token, and a crew that requires one
answers 401, and kmctl says the crew requires a Kubernetes token (not that the API server
rejected your credentials) and names this flag. A kubeconfig user with a token or an OIDC
login needs no flag. A crew with an `oidc` block takes `kmctl login` instead (below).

### What the door's answers mean

Errors name the door you reached: "the Moot door of namespace ...".
`kmctl crew list` shows the Moot that serves each crew in its `MOOT` column.

- `conversation list --all` without `list` on `crews/conversations`: the door refuses, and kmctl
  says what is needed. `--all` without `--reason` is refused before any call.
- `conversation get` for an id the door will not show you: "no conversation with that id that
  you may see". The door answers the same for an id that does not exist and one that belongs to
  another caller, so an id cannot be probed. Only a door that lacks the state route at all is
  called older than this kmctl.

## Moots, deleting, output and exit codes

```bash
kmctl moot create team-a             # a Moot, and the namespace it owns
kmctl moot get team-a -o yaml        # one Moot (also: moot list, moot describe team-a)
kmctl crew init demo --moot team-a   # scaffold a crew; every manifest names its namespace
kmctl apply -f demo                  # says created, configured or unchanged for each object
kmctl crew describe demo -n team-a   # the crew, its agents and its recent events
kmctl crew delete demo -n team-a     # the Crew and everything labeled for it; asks first
kmctl delete -f demo --ignore-not-found   # repeatable: an object already gone is not an error
```

`kmctl create` is now `kmctl crew init`. The old name still works as a hidden, deprecated alias
that prints one line to stderr; it will not be removed in this release line.

`apply -f` follows kubectl for the namespace: a manifest's own namespace is used, `-n` names the
namespace for a manifest that has none, and the two disagreeing is an error. A namespace that does
not exist gets the hint `kmctl moot create NAME`. `crew delete` lists what it will remove one per
line, and takes `--yes` and `--dry-run`. A child the operator already removed with the crew is
reported as `already removed with its crew` and counts as deleted. It removes Kubemoot objects
only; for a ServiceAccount, Role, RoleBinding or ConfigMap that carries the crew's label it prints
the `kubectl` command.

Every `get`, `list` and `status` command, and `apply` and `delete`, takes the same `-o` set:
`json`, `yaml` and `name` (`kind.group/name`), with `wide` where a table has more columns. The
`managedFields` noise is left out of `json` and `yaml`, and shell completion offers the values.
A warning the API server sends is printed to stderr as `warning: ...`. `kmctl options` lists the
flags every command accepts (`--kubeconfig`, `--context`, `-n`, `-v` and the connection set); each
command's help lists its own flags after its examples.

| Exit code | Meaning |
|-----------|---------|
| 0 | Success, or you answered no at a confirmation (`Cancelled.` on stderr) |
| 1 | The command failed, including an offline `kmctl info` (`no cluster`) |
| 2 | A usage error: a bad flag, a missing argument, an unknown subcommand; found before any request is made |
| 3 | `conversation ask` ran and every agent failed |

`--timeout` is a deadline on the whole wait, the last read included.

### Configuration precedence

For every setting that has more than one source, the first of these wins:

1. A flag (`--kubeconfig`, `--context`, `-n`, `--cache-dir`, `--server`, ...).
2. An environment variable: `KUBECONFIG` (the kubeconfig), `KUBECACHEDIR` (the discovery cache),
   `XDG_CACHE_HOME` (the cache lives in `$XDG_CACHE_HOME/kmctl` when it is an absolute path), `TZ`.
3. The kubeconfig: its current context and that context's namespace.
4. The default: `~/.kube/config`, `~/.kube/cache`, namespace `default`.

## Documentation

The [kmctl reference](https://kubemoot.org/docs/reference/kmctl/) describes every command,
flag, and output format, and the [kmctl user guide](https://kubemoot.org/docs/user-guides/kmctl/)
walks through a first crew. `kmctl --help` and `kmctl <command> --help` show the same
information in the terminal.

## Migrating to the workspace names

What Kubemoot called discussion artifacts is now the discussion's workspace. Update kmctl
together with Kubemoot, then:

1. Replace `kmctl conversation artifact CREW KEY` with `kmctl conversation workspace CREW KEY` in
   scripts. The old command still works, is hidden, and prints a deprecation warning on stderr; it
   is removed in the next release.
2. Read `workspace` (per event and per agent) and `workspaces` (in the summary) from
   `kmctl conversation -o json`. The old `artifact` and `artifacts` keys carry the same content for
   one release.
3. Nothing changes for `kmctl fitness download`: the results workbook is generated work and keeps
   its name.

kmctl asks the gateway's workspace route first and falls back to the old route when the gateway
does not have it, so a newer kmctl works against an older Kubemoot.

## Migrating to the accelerator names

Kubemoot names the accelerator, not the GPU. Update kmctl together with Kubemoot, then read
`accelerator` (per event, per activity and per agent) and `waitedForAccelerator` (in the summary)
from `kmctl conversation -o json`. The old `gpu` and `waitedForGpu` keys carry the same content
for one release and are removed in the next release (deprecated: read `accelerator` and `waitedForAccelerator`). kmctl reads `accelerator` from a gateway and falls
back to `gpu` from an older one. The `kmctl crew init` scaffold check flags `vramMib` (now
`acceleratorMemoryMiB`) and the `gpu-busy` reason (now `accelerator-busy`) through Kubemoot's
published deprecated names.

## Contributing

To build kmctl from source, run its tests, or send a change, see
[CONTRIBUTING.md](CONTRIBUTING.md). Kubemoot is an independent open-source project under
the Apache License 2.0; contributing, support, governance, the code of conduct, security
reporting, and releases are in the [Community section of kubemoot.org](https://kubemoot.org/docs/community/).
Ask questions in [GitHub Discussions](https://github.com/orgs/kubemoot/discussions).

## License

Apache License 2.0. See [LICENSE](LICENSE).
