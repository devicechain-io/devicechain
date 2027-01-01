---
title: Governance & Quotas
---

# Governance & Quotas

DeviceChain runs [one shared set of services for all tenants](./multi-tenancy.md). Tenant isolation on that shared instance is about **correctness**: one tenant can never see another's data. Governance is about **fairness**. Per-tenant quotas stop one tenant's burst, reconnect storm or misconfigured rule from exhausting the capacity every tenant shares. Isolating data without sharing resources fairly would still let one fleet degrade everyone, and governance closes that gap.

Limits are enforced at the edges, before traffic reaches shared infrastructure:

- **Ingest.** Every device transport (HTTP, MQTT, LwM2M and Sparkplug) applies a per-tenant rate limit **counted in readings**, one stored value each, before device traffic is published onto the internal pipeline. On HTTP, MQTT and LwM2M each message is also charged once before it is decoded, at the same number. An over-limit tenant's excess is shed at the front door instead of backing up the shared stream. See [what the default allows](#ingest-default).
- **Egress.** Outbound volume from [actions](./outbound-connectors.md#governance) is rate-limited per tenant at both ends of the hop. Commands a rule sends get a separate budget of the same size as connector calls at the detection engine, using the same outbound settings and tenant overrides. Exhausting either budget leaves the other available. The detection engine sheds over-budget emissions before dispatch, and the outbound-connectors service admits sink traffic within a bounded budget. Both ends meter an action on the time the telemetry that triggered it reached the platform, so a backlog drained after a restart is charged as it happened.
- **AI inference.** The opt-in AI service applies a per-tenant rate limit, so one tenant's authoring sessions cannot monopolize the shared inference path. You can observe inference spend: the input and output tokens the provider reports are counted as instance-wide metrics an operator can watch and alert on. Spend is not tracked per tenant, and no budget is enforced against it. The rate ceiling is the only thing that bounds a tenant here.
- **Undelivered commands.** A per-tenant ceiling caps how many commands may be waiting to go out at once, enforced as a command is enqueued. This one **refuses** rather than sheds. The ingest and egress limits drop a tenant's excess traffic (an AI request over its limit gets a visible, retryable `INFERENCE_RATE_LIMITED` error instead, because a person is waiting on it); this one returns a rejection the caller can see and retry, because a command is a physical actuation and quietly dropping one is not an option. See [how much backlog a tenant may hold](./commands.md#held-command-ceiling).

Every enforcement point resolves limits through one shared governance library in the platform core, a single per-tenant limit fetcher and resolver. So every dimension answers "what is this tenant allowed?" the same way.

## The fail-safe rule

This is the safety property the rest of governance depends on:

> If a rate or burst is missing or zero, the **platform default** applies. Traffic is still limited.

Count limits have their own rules. A tier can set inbound integrations per tenant, calculated metrics per device profile or active detection rules per tenant to zero. Zero means none are allowed. It is a deliberate setting, not "no limit". The [tenant data scope](./multi-tenancy.md#isolation) refuses a query when the tenant is missing.

### Before a tenant's ceiling is known {#unresolved-ceilings}

A service learns a tenant's ceilings from the control plane and caches them. Until it has read them, it meters that tenant at its **platform default**. That happens the first time it sees a tenant after it starts, and for as long as the control plane is unreachable. The default is still a ceiling, never unlimited. But for a tenant whose tier sets a lower one, it admits more than the tier allows until the read succeeds. A tenant whose ceilings were already read keeps its last-known values through an outage.

Each enforcing service counts the traffic it admitted this way on `devicechain_<service>_governance_unresolved_admissions_total`, labelled by dimension and cause:

- `unreachable`: the control plane could not be asked;
- `unknown-tenant`: it answered that no such tenant exists;
- `pending`: no answer yet.

The `TenantsMeteredAtPlatformDefault` alert fires when the increase in `unreachable` over the preceding 10 minutes stays above zero for 15 minutes. Intermittent increases can trigger it.

### Tenant names that cannot be confirmed {#unconfirmed-tenants}

On the ordinary HTTP endpoint (`/events`), the service counts readings against the tenant's allowance before checking the device credential in the body. The optional `/devices/{token}/uplink` route checks the credential in the headers before counting readings. HTTP ingest has an allowance of its own for each tenant, separate from the one the tenant's MQTT, NATS and broker presence traffic spends. HTTP requests naming a tenant cannot use up that tenant's device traffic.

Anyone who can reach the ordinary HTTP endpoint (`/events`) and knows a tenant's name can still use up that tenant's HTTP allowance, because the device credential is checked only after the request is admitted. The allowance is counted in readings, and a request's readings are charged before its credential is checked, so this takes few requests: at the platform default, about four requests a second of 256 readings each are enough. Within the HTTP allowance, a tenant name gets an allowance of its own only if the control plane has confirmed it, or from a fixed set of 1024. Past that set, all such names share one allowance at the platform default, and the `RateLimiterOverflowInUse` alert fires.

Unconfirmed HTTP tenant names can use up to 1,024 individual buckets plus one shared overflow bucket. Each bucket has the platform-default allowance.

MQTT, NATS and LwM2M traffic comes from a source that is authenticated or that the operator chose to trust, and it always gets its own allowance:

- the platform broker authenticates each device;
- LwM2M checks the device's key;
- an external MQTT broker source is trusted because the operator configured it.

## Where limits live

Governance limits are operator and tenant configuration, not client input:

- They are declared on the tenant's **control-plane record** and edited through the admin console and control-plane API.
- They are **never a token claim**. A caller's JWT identifies the tenant, and the enforcing service then resolves that tenant's limits from configuration. Nothing a client sends — headers, claims, payloads — can raise its own ceiling.

## Tiers supply the ceilings

A tenant's governance ceilings come from its **[tier](./tenant-tiers.md)**, the operator-defined packaging entity that answers "what kind of customer is this?". The tier is where an operator packages *how much*: the default ceilings a class of tenants inherits. Resolution follows a three-level cascade:

**per-tenant override → tier setting → platform default**

Per-tenant overrides are audited exceptions, not the main mechanism. The tier carries the packaged answer, and the platform default is the floor the fail-safe rule guarantees.

The same cascade governs AI model entitlement: a per-tenant model assignment, then the model the tenant's tier marks as its default. So "which tier is this tenant on?" answers one consistent question across governance and AI. Tenant branding cascades too, but with no tier level: a tenant's override, then the operator's `branding.default` system setting, then the shipped default.

## Which ceilings apply per replica? {#per-replica}

Each replica of `event-sources` and `outbound-connectors` meters traffic independently. Two replicas sharing a tenant's traffic can admit up to twice its ceiling, even during a rolling update. The default profile runs one `event-sources` replica and omits `outbound-connectors` and `ai-inference`.

Adding replicas does not raise these limits:

- all `ai-inference` replicas share one rate limit per tenant;
- the undelivered-command ceiling is a count kept in the database;
- the inbound-integration count is also taken from the database, under a per-tenant lock, so it holds across every replica;
- the detection engine's outbound ceiling is charged only on the replica that detects.

For limits enforced per replica, set tier ceilings for the number of replicas you run.

### When ingest can admit a tenant above its ceiling {#ingest-above-ceiling}

The allowances below describe the default `legacy` metering. For opt-in `lagCredit`, its shared fresh allowance and limits, see [Ingest metering](../deployment/tuning-an-instance.md#ingest-metering).

Within one `event-sources` replica, a tenant's ingest ceiling applies to each of four allowances separately, not to the tenant as a whole:

- **Live traffic**: what the tenant's devices send now over MQTT and NATS, including broker presence.
- **Backlog**: messages the platform broker stored while `event-sources` was down or behind, metered by when they were sent as they drain. A message counts as backlog once it is more than the time the tenant's burst covers behind (the burst divided by the rate: 2 seconds at the default, and never more than 5 seconds), so a brief platform stall is metered on the timeline the devices sent on and a tenant sending within its ceiling loses nothing to it. A tenant draining a backlog after an outage while also sending live can be admitted up to twice its ceiling until the drain catches up.
- **HTTP ingest**: metered separately, so a tenant sending over HTTP and MQTT at once can be admitted up to its ceiling on each.
- **Inbound integrations**: the traffic of [integrations](../guides/inbound-integrations.md#limits) (a LoRaWAN network server or a webhook) has an allowance of its own, so it never spends what the tenant's MQTT traffic spends. An array of N uplinks is charged N times. Over this allowance the route answers `202` and drops the message, rather than `429`.

Within `event-sources`, a tenant can therefore be admitted at up to four times its ceiling on each replica, multiplied by the number of replicas as above. LwM2M and Sparkplug each meter the tenant on an allowance of their own, so with both running the worst case is six times its ceiling.

### What the default allows {#ingest-default}

The platform default is 1000 readings per second per tenant, with a burst of 2000. A reading is one stored value: one key of a measurement entry, one location or one alert. A message carrying 256 readings costs 256.

A default high-availability installation on a cluster of three dedicated 4-vCPU/16 GB database nodes and three 4-vCPU/8 GB service nodes, with one `event-sources` replica, was measured storing 6,000 readings per second for 10 minutes, with `event-management` at two pods. At the default, a single tenant's own devices are admitted at most six times 1000, or 6,000 readings per second, even with a backlog draining, integrations sending and both edge services running, which is the rate that installation was measured storing, with no headroom. Without a drain or the edge services it is 3,000.

That is not a guarantee in every setup:

- A smaller cluster stores less. Lower the default there.
- More than one `event-sources` replica, and a rolling update while the old and new pods both run, multiply the bound.
- A tenant whose tier raises its ceiling can send more.
- Tenants together can still exceed what the installation stores. When they do, the shared backpressure gate refuses everyone.
- HTTP ingest names its tenant before any credential is checked, so a sender can post under names that are not tenants. Each such name is metered at the platform default in its own right, and many of them together can still close the gate.

### One device's share of the ceiling {#device-share}

On the platform MQTT and NATS broker, each device is also held to a share of its tenant's ceiling, so one device sending far faster than the rest cannot use up the whole allowance and leave its tenant's other devices shed. By default a device may use half of its tenant's ceiling (500 readings per second, with a burst of 1000, at the platform default). Traffic above a device's share is dropped and counted against that device only; the rest of the tenant's devices keep the other half. A device sending within its share is metered exactly as before.

- The share applies to messages before they are decoded and to the readings they carry. A device's single message always fits its share when it has been idle, however small the share.
- It is metered on the time the broker stored each message, like the tenant's own ceiling, so a backlog a device sent within its share is admitted in full when it drains.
- Each child device behind a gateway has a share of its own, counted for that gateway. A replica tracks up to 10,000 of one gateway's children at once; past that, the gateway's further children are metered together on one shared share.
- Set `ingestRateLimit.deviceShare` in the `event-sources` configuration to change the fraction: any value above 0 and up to 1. `1` lets a single device use its tenant's whole ceiling, as before this share existed. Any other value stops the service at startup.
- Messages dropped at a device's share are counted on `total_msg_device_share_limited`, by stage (`message` or `reading`). The metric does not name the device; the service logs the device it dropped, at most once every 10 seconds. A single replica tracks up to 100,000 devices drawing on their share at once. Past that, a further device is metered only against its tenant's ceiling, and each such message is counted on `total_device_share_untracked`.

## Observing governance {#seeing-it-work}

Shed volume is reported as an operational metric. An operator sees a tenant that has hit a ceiling, or a rule that has started to over-emit, before it becomes a support ticket. Governance is meant to show up as observable pressure, not silent loss.

:::note Status
**Enforced today:** per-tenant ingest rate limiting (event-sources), outbound egress governance at both ends of the action hop (event-processing and outbound-connectors), per-tenant AI-inference rate limiting with spend observability, the per-tenant undelivered-command ceiling (command-delivery), and the per-tenant rate of [device self-registrations](../guides/device-self-registration.md#operating) (device-management; a burst of 500 and 20 registrations a second by default, set through the tier or a tenant override as `provisioningBurst` and `provisioningRegistrationsPerSecond`). All of them follow the fail-safe rule above.

**Planned on the same model:** per-tenant API/query governance, per-tenant stream bounds on the internal bus, and a relationship fan-out ceiling.
:::

## Related

- **[Multi-Tenancy](./multi-tenancy.md)**: the correctness half, data isolation that refuses unscoped queries on the same shared instance.
- **[Outbound Connectors](./outbound-connectors.md#governance)**: how egress governance applies to webhooks and broker publishes.
- **[Tenant Tiers](./tenant-tiers.md)**: the packaging entity that supplies a tenant's default ceilings.

:::tip Try it

**First device in about 30 minutes.** Install DeviceChain locally, connect a simulated device and watch its telemetry arrive. [Start the quickstart →](../quickstart/first-device.md)

:::
