# Roadmap: 1.4 metric gates and 2.0 AI configuration

**English** · [简体中文](ROADMAP.md)

The 1.3 goal of being ready for enterprise use (single sign-on, account and per-environment permissions, client auth, key rotation and KMS, export and import) is done. The next two releases follow one shift: **configuration is now read by models and agents, not only by programs.** A wrong prompt or model parameter costs as much as a wrong thread-pool size, and it is harder to test. So Dbollo should be able to **manage AI configuration** and to **be used safely by AI**.

The plan is not another prompt-management console to compete with Nacos or Langfuse. It is to apply the release guardrails Dbollo already has (drafts, diffs, schema validation, percentage gray releases, two-person approval, freezes, rollback to any version, encrypted secrets, audit) to prompts, model routes and similar configuration.

This page is a plan, not a commitment. Estimates assume one person full time. Each item gets ticked in the README roadmap when it ships.

## Contents

- [Overview](#overview)
- [Order](#order)
- [1.4 Metric gates and automatic rollouts](#14-metric-gates-and-automatic-rollouts)
- [2.0 AI configuration](#20-ai-configuration)
  - [Managing AI configuration](#managing-ai-configuration)
  - [Rolling out by outcome](#rolling-out-by-outcome)
  - [Evaluation gate before release](#evaluation-gate-before-release)
  - [Model keys and quotas](#model-keys-and-quotas)
  - [Interfaces for agents](#interfaces-for-agents)
  - [Audit and attribution](#audit-and-attribution)
- [Out of scope](#out-of-scope)
- [Not yet scheduled](#not-yet-scheduled)

## Overview

| ID | Item | Release | Reuse / new | Depends on | Estimate |
|----|------|---------|-------------|------------|----------|
| G1 | Metric gate: pause or abort a gray release on metrics | 1.4 | **Done** ([guide](GATES.en.md)) | — | — |
| G2 | Progressive rollout: step up automatically, gated at each step | 1.4 | **Done** ([guide](GATES.en.md)) | G1 | — |
| A1 | AI namespace types `prompt` and `model-route` | 2.0 | New formats and built-in schemas; reuses format plugins, schema validation, diff, rollback | — | 1.5–2 weeks |
| A2 | Version labels (`stable` / `canary`) | 2.0 | New; reuses releases and rollback | A1 | 1 week |
| E1 | Outcome reporting from SDKs | 2.0 | New (four SDKs plus server aggregation) | — | 1.5–2 weeks |
| E2 | AI metric gate: quality score, cost, latency, error rate | 2.0 | Reuses G1 and G2; adds a metric source | G1, G2, E1 | 1 week |
| V1 | Evaluation gate before release | 2.0 | New; reuses pre-release validation, change requests, audited emergency release | A1 | 1.5 weeks |
| K1 | Central storage and rotation of model API keys | 2.0 | Mostly reuse of secrets, envelope encryption, Vault / KMS; new expiry reminders | — | 3–5 days |
| K2 | Call quotas and cost caps | 2.0 | New; Dbollo delivers the limits, SDKs enforce them | A1, E1 | 1.5 weeks |
| M1 | Read-only MCP | 1.3 | **Done** (13 read-only tools) | — | — |
| M2 | MCP "explain this value" tool | 2.0 | One new read-only tool; reuses merge, link, gray and audit data | — | 3–5 days |
| M3 | MCP writes drafts and submits change requests | 2.0 | New token scope; reuses approval, audit, masking | — | 1.5 weeks |
| T1 | Per-key change history | 2.0 | New; reuses release history and audit | — | 1 week |
| T2 | Config version on traces, integration with Langfuse and others | 2.0 | New (four SDKs), built together with E1 | E1 | 1 week |

Total: about 3–4 weeks for 1.4 and 12–14 weeks for 2.0.

## Order

```
1.4   G1 metric gate ──► G2 progressive rollout
                              │
2.0a  A1 AI namespace types   E1 outcome reporting + T2 version on traces   K1 model keys
          │                       │
2.0b  V1 evaluation gate   A2 labels   E2 AI metric gate (needs G1, G2, E1)   K2 quotas (needs A1, E1)

2.0c  M2 explain this value   M3 draft writes   T1 per-key history
```

- **G1 comes first.** Rolling out by outcome and falling back when a quota runs out both depend on it to tell good from bad. It also helps ordinary configuration: abort the gray release when error rate or latency gets worse.
- **E1 and T2 ship together.** Both change the same part of the four SDKs: the client knows which release it is running and whether it is in a gray release, and carries that into reports and traces.
- **M2, M3 and T1 depend on nothing above** and can fill gaps while waiting for feedback.

## 1.4 Metric gates and automatic rollouts

### G1 Metric gate

> Done; see [Metric gate and progressive rollout](GATES.en.md). The design notes below are the original plan.

- Attach gate rules to a namespace (or to one gray release): a PromQL query, a comparison and a threshold, such as "the 5xx ratio on gray instances is at most 1.2 times that of the rest". Alertmanager and similar alert webhooks can also be received; a firing alert counts as a failure.
- While a gray release runs, the leader evaluates the rules at an interval. On failure it **pauses** or **aborts** the gray release as configured, records an audit entry, fires a webhook, and the console shows each verdict on the gray release card.
- No data means "unknown": the release neither advances nor aborts, so a monitoring outage does not trigger a rollback.
- Reuses percentage gray, abort, leader lease, webhooks, audit. New: rule model, evaluator, console UI.

### G2 Progressive rollout

> Done; see [Metric gate and progressive rollout](GATES.en.md).

- Step up automatically (for example 1% → 10% → 50% → 100%), with a soak period at each step. The next step starts only after G1 passes; the last step merges to full release.
- Release windows, freezes and approval still apply: no step-ups during a freeze, and a namespace that needs approval is approved once when the rollout starts.
- Reuses percentage gray, the scheduler and G1.

## 2.0 AI configuration

### Managing AI configuration

**A1 AI namespace types.** Two new formats:

- `prompt`: a template with `{{variables}}`. Publishing checks that every variable used is declared, and the diff view shows long-text changes by paragraph.
- `model-route`: JSON with a built-in schema covering model name, temperature, max tokens, timeout, fallback model and tool allowlist (tool switches). Teams can add their own constraints on top.

Both types get drafts, diffs, gray releases, approval, freezes and rollback to any version as usual.

**A2 Version labels.** Releases can carry labels such as `stable` and `canary`, and SDKs can fetch by label; moving a label back is a rollback. This is for teams used to labels in Langfuse or Nacos prompts. Gray releases and rollback work without labels.

### Rolling out by outcome

**E1 Outcome reporting.** The four SDKs get a reporting call. The app reports quality score, token cost, latency, error and refusal for each model call, and the SDK attaches the current release and whether it is in a gray release. The server aggregates by gray group and full group, feeds the gates and exposes the result on `/metrics`. Reporting is optional and batched; a failed send drops data and never affects the business call.

**E2 AI metric gate.** G1 and G2 rules can use E1 metrics, for example "average quality score of the gray group is at least 98% of the full group, and cost per call is at most 1.1 times". A miss pauses or aborts the gray release.

### Evaluation gate before release

**V1 Evaluation gate.** A namespace can name an evaluation endpoint. Before publishing or submitting a change request, Dbollo sends the candidate version to that endpoint (the team's own evaluation service, running a set of cases) and gets back a pass rate and details. Below the threshold, the release is blocked.

- The result goes on the change request, so the approver sees "94% on 200 cases, previous version 96%".
- An emergency release can skip the gate with a recorded reason, the same as skipping a release window today.
- Dbollo never calls a model and does not store the cases.

### Model keys and quotas

**K1 Model API keys.** Provider keys are stored as secrets, reusing envelope encryption, a master key held in Vault or KMS, masking in the console, audited views and environment-scoped tokens. New: record an expiry date and last rotation date per key, and remind in the console and by webhook before expiry.

**K2 Quotas and cost caps.** `model-route` declares call, token and cost limits per app and environment. Dbollo does not proxy model calls, so the SDK enforces the limits: from its local count and the usage aggregated by E1 it warns near the limit, and past it switches to the configured fallback model or refuses the call (optional). Teams with a model gateway can have the gateway read the same configuration and enforce it there.

### Interfaces for agents

**M1 Read-only MCP (done).** `dbollo mcp` already lets agents read configuration, release history, diffs, change history and change requests, with secrets masked. See the [MCP guide](MCP.en.md).

**M2 Explain this value.** A new read-only tool, `explain_value`: given an app, environment and key, it says where the value comes from (this namespace, a public namespace, a linked override, cluster fallback or a gray rule) and which recent releases changed it, who made them and who approved them.

**M3 Draft writes.** A new token scope, `mcp:draft`, that can edit drafts and submit change requests, and nothing else: no publishing, no approving (its own requests included), no emergency release, no changes to approval or freeze settings, and no plaintext secrets. The audit log marks the actor as an agent and records the token name. The MCP server stays read-only by default; write tools must be enabled explicitly.

### Audit and attribution

**T1 Per-key change history.** In the console and Open API, look up a key: which release, who, when, old and new value, who approved it. Today only whole-release diffs are available.

**T2 Config version on traces.** SDKs expose the current release ID and gray flag and can add them to OpenTelemetry span attributes automatically. A Langfuse integration example makes every model call record carry the prompt and model-route versions it used. When behaviour changes in production, the trace leads to the release and the release leads to its approver.

## Out of scope

- **A model is never the release gate.** Research shows LLM-based config validation is unreliable for dependency errors; deterministic rules (schema, evaluation gate, metric gate) decide whether a release goes out.
- **Secrets never go to a model.** MCP, evaluation endpoints and AI features never see plaintext secrets.
- **No proxying of model calls.** Apps or model gateways call models; Dbollo manages configuration and verdicts.
- **No agent / MCP registry.** That belongs to service registries; Dbollo stays focused on configuration.

## Not yet scheduled

Some items from the gap report are left out of 2.0 until the items above ship and there is user feedback: AI change summaries on the approval page, semantic search and dependency graph, placeholder rendering and distribution of Skill Markdown, and an OpenFeature provider.
