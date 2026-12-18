# LMA — Local Model Anywhere

**Use your own models from anywhere. Give them tools, context, and boundaries.**

LMA is an open-source platform for connecting local AI models and device-hosted capabilities to a web-based chat, automation, and agent workspace. Run inference on a machine you control, access it remotely through an authenticated outbound connector, and choose exactly which models, tools, files, and data an account or application can use.

Rather than trying to turn every local model into a bigger model, LMA explores how **better orchestration, bounded context, verifiable tool use, and human control** can make smaller models useful for real tasks.

**[Documentation](https://lma.darlinggoose.com/doc) · [Source](https://github.com/DarlingGoose/LMA) · [Task board](tasks/README.md) · [Architecture](docs/ARCHITECTURE.md) · [Security policy](SECURITY.md)**

> **Project status:** Active development. Many foundations are implemented, but not every workflow, plugin, or deployment path is production-ready. The [completed work](completed/README.md) records delivered milestones; [active tasks](tasks/README.md) identify remaining implementation and validation. A completed specification is not a guarantee that every deployment configuration has been exercised.

## Why LMA?

Running a model locally gives you control over inference hardware and model choice, but it does not by itself provide remote access, scoped tool permissions, multi-user sharing, useful agent workflows, or a way to recognize when a model's answer is unsupported.

LMA connects these pieces without requiring the model itself to be trusted with unrestricted access to your computer. It is intended for self-hosters, developers, and people experimenting with capable, resource-constrained local models.

### Project goals

1. **Own your compute.** Run local models through Ollama or Strata and make them available remotely without opening inbound ports on your model machine.
2. **Keep control of data.** Choose hosted or user-owned local chat/memory storage, with explicit project and sharing boundaries. Be transparent about traffic that passes through the gateway.
3. **Make small models more practical.** Use context budgeting, compaction, model-role routing, evidence tracking, deterministic checks, and optional model-assisted verification instead of assuming a single generation is correct.
4. **Expose capabilities safely.** Integrate MCP servers, plugins, local files, code execution, and external apps with independently enforced permissions, resource limits, and approvals.
5. **Support real work.** Build reusable agent workflows, coding sessions, research steps, artifacts, review, and recovery—not just chat completions.
6. **Stay extensible.** Let third-party plugins provide tools, data, and widgets without requiring bespoke integrations in the core UI.
7. **Be honest about uncertainty.** Distinguish successful tool execution, policy acceptance, and evidence-backed claims from actual correctness.

## What exists today?

| Area | Current capabilities | Important qualification |
| --- | --- | --- |
| **Model access** | Ollama and Strata connectors, model catalog, streaming chat, model selection and permitted automatic routing, capacity/queue controls | Performance and model capabilities depend on your own hardware and model server. Strata model installation and unloading remain in Strata. |
| **Remote access** | Outbound, authenticated connector; replicated Go API, web UI, optional self-hosting | The hosted gateway relays traffic; remote access is not equivalent to strictly offline inference. |
| **Projects and sharing** | Personal projects/workspaces, connector capability grants, selected chat/memory sharing, application authorization | Sharing is opt-in and scope-bound; project membership does not automatically grant a private connector. |
| **Tools and integrations** | MCP registration/gateway, configured local command and HTTP plugins, OAuth-backed external applications | Only explicitly authorized capabilities are callable. Plugins can themselves have side effects and must be reviewed. |
| **Files and execution** | Confined local file roots, audited file operations, optional isolated Go/Python execution | File access and code execution are separate permissions. Execution is disabled by default. |
| **Reliability and context** | Evidence ledgers, citation/tool-receipt checks, optional semantic verification and repair, multiple compaction strategies | Verification is configurable and defaults **Off**; passing checks does **not** prove factual truth. |
| **Agents and Work** | Workflow contracts, planning, scheduling, templates, coding/review integrations, artifact handling | Production runtime still has documented gaps for durable approvals, external mutations, local Work storage and multi-pod recovery. |
| **Widgets** | Declarative widget contracts, chat and dashboard rendering, event sources, component packages, installation validation, media nodes, and shared dashboard/Canvas/pinned layouts | Authenticated production media and layout acceptance checks remain open; MCP Apps and A2UI support is a gated preview. |

For the exact boundary between delivered code and outstanding acceptance tests, see the [completed task index](completed/README.md) and [current task board](tasks/README.md).

## How it works

```mermaid
flowchart LR
  User[Browser / client] --> API[LMA API / gateway]
  Apps[Authorized external apps] --> API
  API <--> DB[(Hosted metadata / optional hosted data)]
  API <-->|Authenticated outbound tunnel| CLI[LMA connector on your device]
  CLI --> Model[Local Ollama or Strata models]
  CLI --> MCP[Configured MCP servers / plugins]
  CLI --> Files[Approved local file root]
  CLI --> Store[Optional local data store]
  CLI --> Run[Optional Docker / Kubernetes sandbox]
```

The connector opens an **outbound** authenticated connection to the API, so the machine running your models normally needs no publicly exposed inbound listener. The API authenticates users, checks the relevant grants, routes a request to the correct connector, and streams the result back. Self-hosted deployments can run the gateway and browser UI under your control.

**Privacy distinction:** Models can run locally while prompts, responses, and tool outputs still transit the API gateway. Hosted chat storage and local chat storage are different configurations. Local storage avoids persisting private transcript/memory content to the hosted database according to the documented mode; it does not remove the online relay from the communication path. Review your transport, logging, backups, external plugins and hosting choices before handling sensitive information.

See [architecture](docs/ARCHITECTURE.md), [connector protocol](docs/CONNECTOR_PROTOCOL.md), and [deployment](docs/DEPLOYMENT.md).

## Sandboxing, permissions, and security

LMA separates what a model may **request** from what the system will **authorize and execute**. Model-generated tool arguments and retrieved content are treated as untrusted input—not permission grants.

**1. Local file boundary.** Users configure an explicit file root and allowed operations. The connector validates relative paths, confines access with Go `os.OpenRoot`, rejects unsafe path/file types, checks file types and quotas, writes uploads atomically, and keeps a hash-chained audit log. The connector rechecks the local policy even after the API authorizes a request. This is *filesystem confinement*, not permission to browse the entire host.

**2. Separate execution boundary.** Running code requires separately enabling `execute_mode: docker` or `kubernetes`, the appropriate permission, and an explicit approval for that run. The execution environment receives copies of approved inputs, not arbitrary host mounts. The documented Docker baseline disables networking, uses a read-only root filesystem, drops capabilities, enables no-new-privileges, runs without root, and limits processes/CPU/memory. The Kubernetes baseline uses restricted pod settings. Execution defaults to `none`.

**3. Identity and least privilege.** Browser sessions, device credentials, OAuth app tokens and internal peer identities are separate. Tool calls are checked against actor, connector, model/tool allowlist and relevant sharing grants. MCP commands and local endpoints must be configured by the device owner; the model cannot select arbitrary host commands by inventing a tool name.

**4. Bounded autonomy.** Tool-call rounds, output volume, workflow budgets and external effects are limited and policy-checked. The workflow design requires approval and mutation tracking, but some production paths remain closed until their durability and recovery work is complete. Disabling reliability checking does not disable ordinary authorization and approval rules.

**Important limitations:** Containers and permission checks reduce risk; they are not a formal guarantee against kernel vulnerabilities, misconfigured runtimes, malicious authorized plugins, prompt injection, or credentials exposed outside LMA. Do not expose an unrestricted Docker socket or mount secrets into an execution sandbox. A connected tool with explicit authority can still perform a destructive action. Review [the file/execution threat model](docs/FILES_THREAT_MODEL.md), [security review](docs/SECURITY_REVIEW.md), and [security reporting policy](SECURITY.md).

## Reliability for small models

A small model can produce useful plans or tool calls and still invent facts, lose context, overlook evidence, or claim a tool succeeded when it did not. LMA provides opt-in infrastructure to catch **some** of these failures:

- **Context management:** sliding-window, extractive, structured, rolling-summary, retrieval and adaptive compaction; protected instructions and tool-call/result groups are budgeted separately.
- **Grounded checks:** evidence/claim provenance, citation checks, structured-output validation, and tool-execution receipts.
- **Optional verification:** model-assisted semantic checks, bounded repairs, and policy-driven warnings, abstentions or rejection.
- **Model routing:** allocate generation, verification and repair work to authorized models while respecting connector capacity and privacy rules.

Reliability modes are **Off**, **Fast** (deterministic; no extra model calls), **Balanced** (optional semantic checks and repairs) and **Strict** (more restrictive verification requirements). **Off is the current default.** The cost of stronger checking is additional computation, latency and possible false positives; same-model checking can repeat the generator's mistakes. The existence of a verification report is not a certification of accuracy.

See [reliability](docs/RELIABILITY.md) and [compaction](docs/COMPACTION.md).

## Plugins, MCP, widgets, and agents

LMA aims to make capabilities reusable across **chat, Work, dashboards, external applications, and human-operated UI**, rather than implementing every integration as a special case. The current system supports configurable plugin/MCP tools, typed widget definitions, and interactive chat/dashboard surfaces. The longer-term platform work targets declarative component dependencies, reusable collections, artifact retrieval, live sources, secure actions and equivalent access for people and agents.

Examples include system/GPU telemetry, music playback controls, searchable catalogs, and external-service actions. These are demonstrations of generic extension mechanisms—not promises that every third-party service is integrated.

Agent workflows can compose approved models and tools into plans, tasks, checkpoints, verifications and artifacts. Work execution should be treated as **experimental** where the current runtime lacks end-to-end durable approval, mutation reconciliation, local storage or distributed recovery guarantees. A completed engine specification does not mean unrestricted autonomous actions are safe or enabled.

See [MCP gateway](docs/MCP_GATEWAY.md), [plugin/widget manifests](docs/WIDGET_MANIFESTS.md), [widget guide](docs/WIDGET_REFERENCE_GUIDE.md), [workflow contracts](docs/WORKFLOW_CONTRACTS.md), and [workflow release gates](docs/WORKFLOW_RELEASE_GATES.md).

## Advantages and trade-offs

| Advantages | Costs and limitations |
| --- | --- |
| Use your own model hardware and choose when/where inference runs. | You operate and maintain hardware, model runtimes, updates and network access. |
| Outbound connector avoids opening an inbound model-serving port. | The gateway is in the live request path and creates an availability/trust dependency unless self-hosted. |
| Fine-grained model, tool, file and app access controls. | More configuration and permission management than a simple local chat interface. |
| Local-storage option and explicit sharing boundaries. | Local storage is not the same as end-to-end offline operation; backups and external plugins require separate care. |
| Sandboxed code execution and audited file operations. | Sandboxes are optional, require a supported runtime, and do not eliminate all risks. |
| Tools, memory, compaction and checks can help constrained models. | None of these increases a model's underlying knowledge or guarantees correct reasoning. |
| Extensible MCP/plugins/widgets and reusable agent workflows. | Some integrations and production workflow paths are unfinished or not broadly validated. |
| Open source, interoperable interfaces and self-hosting paths. | This is an actively evolving platform, not a polished substitute for every hosted assistant. |

## Getting started

Use a tagged release and verify its published checksums for your platform. Set up an LMA account on the hosted service or your own deployment, then sign in and connect a local model server:

```bash
lma auth login
lma connect --ollama

# Or, after starting a model with `strata launch`:
lma connect --strata
```

For a headless machine or server:

```bash
lma auth login --device --profile prod
```

To explicitly enable confined local files or user-owned local data, follow the setup guides first:

```bash
lma files setup
lma files connect

# Optional: user-owned private data storage
lma data setup --encrypt
lma data connect
```

To run the gateway and UI yourself using the documented local multi-pod Compose setup:

```bash
sh scripts/init-compose-env.sh
docker compose up -d --build
```

See the [user guide](docs/USER_GUIDE.md) for authentication profiles, service installation, capacity and security defaults; see [deployment](docs/DEPLOYMENT.md) for environment configuration and Kubernetes. Self-hosting requires configuring secrets and a database. **Do not enable tools, file writes or code execution until you understand the relevant permissions.**

## Roadmap and current gaps

The actively maintained [task board](tasks/README.md) is the source of truth. Current priorities include:

- **Plugin platform:** unified credentials, structured results, dependency-aware component packages, accessible UI and human/agent action parity ([PLT](tasks/README.md)).
- **Widget ecosystem:** complete browser/install validation, isolated component packages, event streams, Canvas interactions and media viewers ([WGT](tasks/lma-widget-tasks/README.md)).
- **Workflow hardening:** durable approvals/mutation receipts, local workflow storage and recovery tests across multiple API pods ([WFX](tasks/lma-workflow-fix-tasks/README.md)).
- **Reliability:** typed verification failures, explicit degradation modes, adaptive evidence budgets and bounded retries ([REL](tasks/lma-reliability-tasks/README.md)).
- **Activity and operations:** clearer execution events, tool-call inspection, progress and diagnostics ([ACT](tasks/lma-activity-tasks/README.md)).

Completed milestone specifications and recorded validation are in [completed/](completed/README.md). Actual availability depends on server flags, configured connectors, model capabilities, and unfinished release gates.

## Development and contribution

LMA combines a **Go** API/CLI and connector with a **Nuxt 4** frontend, plus MySQL/MariaDB and optional Docker/Kubernetes execution services. Changes should preserve server-side authorization, user/device isolation, bounded resources, safe handling of untrusted outputs and compatibility with existing manifests where possible.

Start with [development](docs/DEVELOPMENT.md), [contributing](CONTRIBUTING.md), [architecture](docs/ARCHITECTURE.md), and the [task board](tasks/README.md). For security issues, use [private vulnerability reporting](SECURITY.md) rather than a public issue.

## License

LMA's repository is licensed under [Apache License 2.0](LICENSE). Third-party components have their own terms; see [third-party reuse and license audit](docs/THIRD_PARTY.md).
