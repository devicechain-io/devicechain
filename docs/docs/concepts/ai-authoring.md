---
title: AI-Assisted Authoring
---

# AI-Assisted Authoring

You can author a detection rule in DeviceChain three ways: a typed **form**, a visual **automation canvas**, and, with the AI service enabled, a plain-English **"Describe" door**. With the Describe door you type *"raise a high alarm when a freezer's temperature stays above -15°C for more than ten minutes"*, and the platform drafts a rule. The draft opens in the rule form, where you review and adjust it, then save it into the device profile's draft. Like any rule, it starts running only when you publish the profile.

All three doors lower to the **same structured rule schema** and pass through the **same compiler**. The AI is one more front door onto a single, deterministic back end. It is never a second engine, and it is never part of the live event path.

:::note Status
**Available today:** an opt-in `ai-inference` service (in the `full` deployment profile); an operator-registered **AI provider** registry with write-only key handles; the natural-language **"Describe"** door on the device-profile rule authoring surface, backed by the `draftDetectionRuleFromText` mutation; per-tenant opt-in consent; and per-tenant AI rate limiting with spend metrics. A read-only [assistant](#assistant) that answers questions in the console is in Preview and off by default.

**Planned:** a durable per-tenant AI **spend budget** (a hard cost ceiling — rate limiting and spend observability ship today). This repository is the source of truth for what currently builds.
:::

The `draftDetectionRuleFromText` mutation calls the AI service and runs a bounded compile-and-repair loop. It lives on the API that owns the rule **compiler**, not the one that stores rules, because drafting is a compile-time operation. You save the draft it returns through the ordinary rule-creation API afterwards.

## How a drafted rule is checked {#ai-proposes-the-compiler-disposes}

Every authoring surface produces a candidate rule. The **CEL compiler** then parses it, type-checks it, and cost-gates it. The console runs that check as you author, and the platform runs it again when the profile is published: a rule that is malformed, mistyped, or over the platform's cost ceiling is **rejected at publish, before it ever runs**. The AI door is no exception: the model proposes a candidate, and the compiler accepts or rejects it exactly as it does a hand-drawn canvas rule.

This is the **determinism boundary**, and it is a hard line:

- The AI (and the canvas) sit **only** on the authoring side. They help you write a rule.
- What runs is the **compiled rule** — deterministic CEL over the keyed-streaming engine. By construction it gives the same firings when events are replayed ([replay-correct](./event-processing.md)).
- **Neither the model nor the canvas ever sits in the replay-correct detection path.** A restart re-derives identical firings from the compiled rule; the model that helped draft it is nowhere in that loop.
- **One caveat applies to the claims above:** a rule whose threshold reads a **device attribute** is evaluated against the attribute's *current* value on replay, so a replay can lose a firing or add one. Rules with a fixed threshold are unaffected. See [what a restart costs](../deployment/detection-engine.md#what-a-restart-costs).

When you use the Describe door, the service runs a **bounded compile-and-repair loop**. It drafts a candidate and compiles it. If the compiler rejects it, the service feeds the error back for a limited number of repair attempts. What you receive is a candidate that already compiles. You still review it in the form and save it into the profile's draft yourself, and it runs only once you publish the profile; nothing is armed on your behalf.

## AI providers {#ai-providers-are-operator-configuration}

AI is **operator-registered, instance-scoped** configuration, not something a tenant brings. An operator registers one or more **AI providers** on the admin plane (`/admin/ai-providers`), each with a kind, an endpoint, a model, and an **API key**.

The API key is a **write-only secret handle** ([secret store](./architecture.md)). It is sealed on write, resolved server-internally at inference time, and **never returned**. The read side of a provider exposes only whether a key is set (`hasSecret`), never the value. The provider detail view has **Basic / Connection / Test** tabs, and a **Test** action probes connectivity without exposing the key.

External-model use is **per-tenant opt-in**, and it refuses rather than falls back. A tenant must consent before any external inference runs on its behalf. Any gap in the chain — no consent, no provider, a disabled provider, or no key — resolves to "no inference", never to a silent fallback.

## Model entitlement by tier {#ai-is-a-tiered-entitlement}

A tenant's [**tenant tier**](./tenant-tiers.md) governs which model it actually runs, and the rules are deliberately strict:

- An operator grants providers/models to **tiers**, and (optionally) to individual tenants.
- The model in use for a given capability is a **`(tenant, function) → model` assignment** that falls back to the **tier's default**.
- In **AI packaging**, an operator can choose a default model for a tier or select **No default**. The default applies only if the tenant has no assignment for that function and the model is on the tenant's menu.
- An assignment that points **off** the current menu resolves to **NONE**, never a silent substitution.

Users do **not** pick a model per task. Model choice is operator configuration, set once per function on the tenant's settings, not a parameter on any request. There are three AI functions: **rule drafting**; **solution drafting** (Preview), which fills in [Set up a solution](../user-guide/setting-up-a-solution.md#describe) from a description; and the [**assistant**](#assistant) (Preview). A tenant without an assignment for a function uses its tier's default. The mechanism generalizes to future functions without changing the contract.

## In the console {#where-it-lives-in-the-console}

- **Describe door** — on the device profile's detection-rule authoring surface, alongside the form builder and the automation canvas. It is offered when you **create** a new rule; you edit an existing rule in the form or on the canvas. Type a description, review the drafted rule in the form, and save it into the profile's draft. It runs once you publish the profile.
- **Assistant** (Preview) — the **Assistant** button in the top bar, once it is [turned on](#assistant).
- **AI providers** — `/admin/ai-providers` (admin plane): register providers, set keys, test connectivity.
- **AI packaging** — the cross-tier grant matrix that maps which models each tier may use.
- **Per-tenant model** — set on the tenant detail page, per function, from the tier-derived menu.

## The assistant (Preview) {#assistant}

The assistant answers questions about your tenant in a side panel of the console, such as *"which alarms are active?"* or *"how is the device pump-1?"*. It changes nothing. Where an operator allows it, you can [propose acknowledging an alarm](#assistant-propose) from an answer, and another person decides.

**What it can look up:** one device with its connection, latest readings and active alarms; devices by a part of their name or ID, or by type; active alarms; and detection rules as drafted. It cannot yet answer "which devices are offline?", and it has no history, trends or advice. Each question stands alone.

**What leaves the tenant:** the model provider receives your question, including anything you type into it, plus the console language and fixed instructions. It only chooses what to look up; what the platform then reads with your own permissions is never sent to it.

**How to read an answer:**

- **Unknown.** means that something could not be read, because you lack the permission or a service did not answer. It never means "none".
- An icon beside a text says **May come from a device** or **From tenant configuration**. Such text is shown as plain text, and nothing in it becomes a link.
- An answer does not say whether anybody was notified of an alarm or whether a rule runs.

**Turning it on** takes all of these:

1. The optional `ai-inference` service is deployed, and an operator sets `consoleAssistantPreview.enabled` for the instance.
2. The tenant has a usable model for the assistant, which can be its tier's default, and an operator has turned on external AI for the tenant.
3. A tenant administrator with `ai:assistant-policy` turns on **Members can use the assistant** under **Access → Sign-in security**.
4. The member has `ai:assistant`, and access to the whole tenant. Members limited to some customers cannot use it in this version.

**Limits:** the members of a tenant can together ask 100 questions a day, counted from 00:00 UTC. A question counts once it is accepted, even if no answer comes back. The tenant's rate per minute is shared with rule and solution drafting.

**What is kept:** questions and answers stay in the browser tab. They are cleared when you sign out, change tenant, reload the page or do not use the assistant for 15 minutes. For an accepted question the platform tries to record who asked, when it ended and the outcome, never the question or the answer. An hourly cleanup removes these records after 30 days and the tenant's daily totals after 35 days. What your model provider keeps is up to your agreement with it.

### Propose acknowledging an alarm {#assistant-propose}

An active alarm in an answer that nobody has acknowledged can carry a **Propose acknowledging** button. It checks the alarm again and shows the alarm, its device, when it was raised, its severity and how many approvals are needed. Nothing is stored until you select **Propose**.

- **It only proposes.** The proposal waits under **Approvals**, and another person must approve it. You can never approve what you proposed through the assistant, even where the agent policy lets people confirm their own agents' proposals.
- **What approval does:** the alarm is acknowledged and its escalation stops. What caused it can stay active.
- **If the reply is lost,** select **Try again**. The same proposal is sent, so there is never a second one.
- **If the alarm changed after the check,** the proposal is not accepted. Check it again.

The model provider receives nothing of this: not the click, the alarm or the device's name.

**Turning it on** takes, besides the assistant itself:

1. An operator sets `consoleAssistantProposalsPreview.enabled`, in an upgrade of its own and only after every user-management and device-management pod runs a release that has it. Until then proposals stay off and answers work.
2. Agent actions are on for the instance and the tenant, and the tenant's published agent policy allows acknowledging alarms for the client `devicechain-console-assistant`.
3. The member has `alarm:read` and `alarm:write` besides `ai:assistant`, and somebody else may approve.

## Limits and boundaries {#limits-and-boundaries}

### What the AI never touches

- It never runs in the live [detection and actions](./event-processing.md) path. That path is deterministic CEL, replay-correct for rules with fixed thresholds (see the [replay caveat](../deployment/detection-engine.md#what-a-restart-costs) for attribute-based ones), and model-free.
- It never sees another tenant's data, and it is not a privileged backdoor. This is distinct from the [MCP surface](./mcp.md), where an AI *agent* operates the platform under a user's own tenant-scoped token.
- Tenant business data (device names, attribute values) and secrets are not the model's to expose; keys stay write-only in the secret store.
- **You decide whether to save the rule.** Review the draft and save it through the usual authoring path under your own token. When the service calls a provider, it queues a usage receipt with the tenant, a random ID and a timestamp.

### Bring-your-own-key is not supported {#bring-your-own-key-is-not-supported-and-will-not-be}

A tenant cannot supply its own provider key, and this will not change. Providers are **instance-level operator configuration**: an operator registers them, holds the keys, and decides which tiers and tenants may use which models. An operator can assign a model to each function for a tenant. The tenant can read its consent flag for external inference, but only an operator can set it.

This is a decision, not a gap. A customer that needs to run on its own key and its own account needs a dedicated instance, which is where every other request for per-tenant infrastructure also lands. A per-tenant key inside a shared instance would be the one piece of that isolation offered without the rest of it.

### Bounds

- **Two provider kinds ship today: `anthropic` and `openai-compatible`.**
  - `anthropic` routes to the Anthropic Claude API. Its endpoint is an optional override of the built-in base URL.
  - `openai-compatible` routes to any endpoint speaking the OpenAI chat-completions API — vLLM, Ollama, DeepSeek, llama.cpp's server, or a gateway in front of them. This kind is defined by its address rather than a vendor, so its endpoint is **required**. A provider written without one is refused rather than stored unusable.
  - Both kinds count as **external** for the consent gate. The same wire protocol serves an in-cluster vLLM pod and a public API, and the kind alone cannot tell them apart, so a self-hosted `openai-compatible` model still needs the tenant's opt-in.
  - The provider entity is designed to accept other kinds, but other kinds are refused at write until their implementation lands, rather than accepted and left inert.
- **The repair loop is bounded.** A candidate the compiler rejects is fed back with the compiler's own error a fixed, small number of times. If no candidate compiles by then, the draft comes back unsuccessful, with the compiler's reasons and the model's last attempt so you can see what it tried. The loop never loosens the compiler to make a draft fit.
- **Every tenant call is capped server-side**: prompt size, output length, timeout, and a per-tenant request rate. None of these is caller-supplied, and none of them is unlimited.
- **A fixed list of functions.** Rule drafting, solution drafting (Preview) and the assistant (Preview) are the only three, and the server decides which one a call uses. A caller cannot choose its own function, because choosing a function would be choosing an entitlement.

### Exception: provider connectivity tests {#one-deliberate-exception-to-the-consent-gate}

When an operator tests a provider's connectivity from the admin console, the call reaches the provider without a tenant's consent flag and **without the per-tenant rate limit**. That path resolves the provider by token, so neither gate applies to it. This exception is deliberate: the call is an operator's own prompt against an operator's own configuration, no tenant data crosses the boundary, and the key must still resolve. Every path that carries tenant input goes through both gates.

## See also

- [Event Processing & Alarms](./event-processing.md) — the compiler and the engine the AI drafts against.
- [Tenant Tiers & Packaging](./tenant-tiers.md) — how AI model entitlement is packaged.
- [AI Access (MCP)](./mcp.md) — the separate surface for AI agents to read the platform and, when the mcp area's `agentActuation.enabled` is on, use [Preview proposal tools](./mcp.md#agent-proposals). People approve in the console; MCP executes nothing.

Changing a provider's `kind` or effective `endpoint` while it holds an API key requires `secret` in the same `updateAiProvider` request; omission returns `SECRET_RESUPPLY_REQUIRED`. Supply the key again, or clear it with `secret: null`. Name, model and enabled edits keep the key, as does explicitly sending the kind's default endpoint.
