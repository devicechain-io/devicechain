---
title: Control holds
---

# Control holds

A control hold is a person's recorded claim on a device, or on a published version of a dynamic device group: *this person holds these points, for this reason, until this time*. The original recorded-hold operations have been covered by the [versioning policy](../deployment/versioning-policy.md#preview-interfaces) since v1.13. Pending holds and enforcement are in Preview.

:::warning A hold records. It refuses nothing in this release.

No attribute write, command, bulk change or schedule is stopped, delayed, cancelled or re-routed because a hold exists. Every claim answers `enforced: false`, and no setting, tier or flag turns enforcement on. Do not rely on a hold to protect equipment or people: it is a supervisory record, not an interlock, and it never replaces a physical lockout.

:::

Use holds in this release to record who has taken supervisory control of what and why, and to get the holds, roles and procedures in place before a later release starts acting on them.

## Access {#access}

Every hold operation requires the `control:hold` authority. It is not part of any built-in role; the tenant administrator's `*` satisfies it, and a custom role may grant it.

- Only a **person signed in directly** places, renews or releases a hold. An agent, a service account and a service are refused `INVALID_VALUE`, even when their token carries the authority.
- A member whose access is limited to part of the tenant (a customer, a group) holds, reads, renews and releases only the holds inside that part. A device or a hold outside it reads exactly as one that does not exist.
- Releasing follows access, not who placed the hold: anyone with `control:hold` who can see a hold may renew or release it. The record keeps who placed it and who released it.

Grant `control:hold` to custom roles only after the upgrade to v1.11 has finished rolling out, and remove the grants before going back to an earlier release; see [roles](../user-guide/members-roles-and-customer-users.md).

## Place a hold {#place}

A hold names a scope, the points it covers, a reason and an expiry.

Set the `expiresAt` variable to an RFC 3339 timestamp in the next seven days. For a short test hold, use one hour from the time you send the request.

```graphql
# schema: device-management
mutation PlaceHold($expiresAt: String!) {
  placeControlHold(request: {
    scope: { kind: DEVICE, token: "pump-17" }
    points: [{ kind: ALL }]
    reason: "Impeller replacement, work order 4411"
    expiresAt: $expiresAt
  }) {
    token
    enforced
    holder
    expiresAt
    latestExpiry
  }
}
```

- **Scope.** `DEVICE` with the device token, or `GROUP_VERSION` with the group token and a published `version` of a dynamic group of devices. No other kind can be held. A scope that names nothing is refused `REFERENCE_VIOLATION`.
- **Points.** `ALL` alone, or between one and sixty-four `KEY` points, each with the key it names.
- **Reason.** Required, at most 1024 bytes.
- **Expiry.** In the future and at most seven days from placement. A tenant has at most one thousand live holds; one more is refused `LIMIT_EXCEEDED`.

A hold on a group version keeps that version's membership resolved while the hold is unreleased. It does not stop the group from being deleted.

## Renew and release {#renew-release}

`renewControlHold(token, expiresAt)` moves a live hold's expiry, earlier or later, never past `latestExpiry` (seven days from placement). A hold that has lapsed or was released cannot be renewed: place a new one.

`releaseControlHold(token)` ends a hold now. Releasing a released hold changes nothing and returns it.

A hold whose expiry passes stops being live at that moment. It is marked with `releaseReason: EXPIRED` shortly afterwards, usually within a minute; until then it still has no `releasedAt`, so judge liveness by `expiresAt`, or list with `liveOnly: true`.

## Read holds {#read}

```graphql
# schema: device-management
query {
  controlClaims(criteria: { pageNumber: 1, pageSize: 50, liveOnly: true }) {
    results {
      token
      enforced
      holder
      reason
      scope { kind deviceToken groupToken groupVersion }
      points { kind key }
      expiresAt
    }
    pagination { totalRecords }
  }
}
```

`controlClaims` lists claims newest first and can be narrowed to one `scope`; `controlClaim(token)` reads one, released or not, and answers null for a token that names nothing you can see. Claims are never deleted. `acquiredGeneration` and `releasedGeneration` are decimal strings: they are 64-bit counters that order a tenant's claim changes.

The `scopeState` of a claim says whether its scope can be resolved to devices right now. `RESOLVED` is the normal answer. `UNRESOLVED` means it is not known which devices the claim covers, never that it covers none: a claim on a device whose device is gone, or a claim on a group version whose resolved membership is missing, which the platform restores for a live hold within about a minute. Reading it repairs nothing. For a member with limited access, a device or group that is no longer inside its access answers `UNRESOLVED`, exactly as one that no longer exists.

## Ask what admission would say {#admission}

`controlAdmission` answers what control admission **would** say about one effect on one point of each of up to 500 devices. It is evidence only: nothing is refused in this release. No answer stops, delays or re-routes a write, a command or a bulk change, `enforced` is always `false`, and `WOULD_REFUSE` describes what a later release may do, not what this one did. The query is read-only: it takes no lock, changes nothing and repairs nothing.

```graphql
# schema: device-management
query {
  controlAdmission(input: {
    deviceTokens: ["pump-17", "pump-18"]
    pointKey: "setpoint"
    effect: { originClass: "MANUAL", kind: DIRECT }
  }) {
    claimGeneration
    observedAt
    enforced
    entries { deviceToken state outcome wouldRefuseCode claimToken }
  }
}
```

It requires `device:read`. `pointKey` is the attribute key or command key the effect acts on.

**The effect.** `originClass` is `EMERGENCY`, `SAFETY`, `MANUAL`, `SCHEDULE` or `OPTIMIZATION`; a value this release does not know is judged as `OPTIMIZATION`, the lowest. `kind` is `DIRECT` for one effect on one device and `BULK` for one effect of a fan-out. A platform service describes the effect it is about to make and may name any class and `writer`. Everyone else is judged as themselves: a person, an agent or a service account that names a `writer` other than its own, or a class above its own, is refused `INVALID_VALUE`. You can ask what would happen if you did this; you cannot ask as someone else.

**The answer.** Every entry was judged against one observation of the tenant's claims: `claimGeneration` (a decimal string; `"0"` for a tenant that has never held a claim) and `observedAt`, the database clock the expiries were judged on. There is one entry per requested token, in request order.

| `state` | Meaning | `outcome` |
| --- | --- | --- |
| `EVALUATED` | The effect was judged. | `ADMITTED`, `MANUAL_OVER_HOLD` or `WOULD_REFUSE` |
| `DEVICE_NOT_FOUND` | No device you can see has that token. | null |
| `UNRESOLVED_SCOPE` | A live claim naming the point could not be resolved to devices, so whether it covers this device is not known. | null |
| `UNAVAILABLE` | A stored claim covering this device could not be read. | null |

- `ADMITTED`: no live claim would refuse the effect. This is also the answer for a device nothing covers.
- `MANUAL_OVER_HOLD`: a person acting directly over another person's hold. It is not a refusal; `claimToken` names the hold.
- `WOULD_REFUSE`: a live claim would refuse the effect once claims are enforced. `wouldRefuseCode` is `CONTROL_HOLD` or `CONTROL_CLAIM`, and `claimToken` names the claim. In this release the effect still goes ahead.

Only `EVALUATED` is evidence. Treat the other three states, and any state or outcome you do not recognize, as no evidence either way, never as an admission.

`claimToken` is told only to a caller that could read that claim through `controlClaim`: it is null without `control:hold`, and null for a member with limited access when the claim lies outside it. The outcome and the code are still told. A device outside a limited member's access answers `DEVICE_NOT_FOUND`, exactly as a missing one.

**Without `control:hold`, a member with limited access is answered only from the claims inside its access.** A claim outside it, resolved or not, takes no part in that member's entries, exactly as if it had never been placed, and `claimGeneration` is null for that member, because the counter moves with every claim change in the tenant. A platform service and any caller holding `control:hold` are answered from every claim of the tenant and always get `claimGeneration`.

**When the evidence cannot be read at all**, the whole request fails with the GraphQL error code `CONTROL_ADMISSION_UNAVAILABLE` and no data; it is never served as entries. Treat that error, and any other failure of this query, as no evidence, and do not let it decide whether your own operation proceeds.

## What a command records {#command-evidence}

From v1.11, command delivery records control-admission evidence after its existing checks pass. This evidence is recorded for single commands, batches and their retries, campaign cycles, and commands from approved agent proposals. The recorded `originClass` on commands and batches is [covered from v2.0](../deployment/versioning-policy.md#covered-interfaces). Control-admission enforcement remains in Preview.

- **What it asks about** is the command's own effect: the command key, the origin class the command records, `DIRECT` for a single command and `BULK` for a batch, a retry or a campaign. A campaign's commands are asked about as `SCHEDULE`. An approved agent proposal is asked about as `OPTIMIZATION` and as the agent that proposed it, never as the person who approved it.
- **What it keeps** is `ADMITTED`, `MANUAL_OVER_HOLD`, or the refusal code a later release would give (`CONTROL_HOLD` or `CONTROL_CLAIM`), together with the claim generation the answer was judged at.
- **Nothing acts on it.** A command whose recorded answer is `CONTROL_HOLD` is enqueued, dispatched and delivered exactly as one whose answer is `ADMITTED`. A hold does not stop, delay or cancel a command in this release.
- **No answer is recorded as no answer.** When the question cannot be answered, the command is created as usual and keeps nothing: device management is still on the earlier release during a rolling upgrade, is unreachable or slow, or answers something this release cannot read in full. An unanswered question is never recorded as `ADMITTED`. The read is bounded at one second per question and five seconds for a whole batch. Commands created before the upgrade, or by a command-delivery server of the earlier release while the upgrade rolls out, keep nothing either.
- **A command-delivery server can reuse evidence that a tenant has never held a claim for up to two seconds.** The two seconds start when the evidence request is sent. A command on an already validated device can still record cached `ADMITTED` at generation `0` in the two seconds after the tenant places its first claim. A cache lookup at or after expiry prompts a fresh request to device-management when the enqueue has time to spare, even if a background refresh is still finishing. The evidence fields are left empty if no answer is available within that budget or if the cached evidence expires before it can be recorded. An approved agent proposal always needs a fresh answer.

A tenant with a live hold normally incurs one evidence request to device-management per single command and one per chunk of up to 500 distinct devices in a batch. Each request added a few milliseconds in the enqueue benchmark. For tenants that have never held a claim, the benchmark allows up to 1 ms of added latency at p99 for single commands and up to 5% at p50 for batches. It reports batch p99 and separately reports latency for tenants with live holds. Those figures are informational.

The record is kept for a later release to act on and is not yet a field of the GraphQL API. To see how much evidence is being gathered, read `control_evidence_devices_total{path, outcome}` in the [metrics reference](../deployment/metrics-reference.md#command-delivery): a standing `unavailable` share after the upgrade has finished means command delivery cannot read device management's answers, and `shortcircuit` counts the devices recorded without asking.

## Shadow journal in v1.13 {#shadow-journal}

All tenants use `SHADOW` in v1.13. An equal-class hold records `WOULD_REFUSE / CONTROL_HOLD` for a person's bulk effects, including the placer’s own command batch and retry. Existing checks still determine whether those commands are queued.

Platform operators can read the requested mode, effective mode, and revision with `tenantControlAdmissionPolicy` on the admin GraphQL endpoint. `setTenantControlAdmissionPolicy` accepts `INHERIT` or `SHADOW` with the current revision and a reason. The evidence workers refresh their local policy copies while processing observations.

The journal records the claim decision and the actual enqueue or committed attribute outcome separately. Each observation records the generation only if the reader obtained it or reused the two-second enqueue cache. A timeout records `UNKNOWN / TIMEOUT`. An unavailable claim store records `UNKNOWN / CLAIM_STORE_UNAVAILABLE`. Journals cover enqueues and the existing post-commit attribute observer. A pod from an earlier release leaves no journal entry, and a process crash or an extended outage can leave gaps. The hourly attribute counts and command enqueue summaries remain available.

## Check tenant readiness {#control-readiness}

With an instance administrator identity token carrying `tenant:read`, query `tenantControlAdmissionReadiness(tenant: ...)` on the admin GraphQL endpoint. Use `effectiveMode` and `blockers` to inspect the current state. A readiness result never turns enforcement on. Enforcement is off, so placing a hold records it immediately. The Preview pending-hold fields are present in the schema, and no pending holds are created yet. Wait for user-management to finish rolling out before interpreting a transient `DATABASE_GUARD_MISSING` result.

The optional writer inventory is off by default. To include it in readiness checks, set `claimReadinessCensus.enabled: true` in the instance values and apply them with `dcctl upgrade --values`. The upgrade identity must be allowed to create the namespace Role and RoleBinding for pod inventory. When `dcctl` supplies the verified release image list, it also needs permission to create the ClusterRole and binding for Kubernetes TokenReviews and node reads, and a Role and RoleBinding in the `kube-node-lease` namespace for reading node leases. The namespace Role also allows reading the `dc-nats` StatefulSet. New command-delivery replicas must verify their container and node through user-management before serving. This check needs Kubernetes 1.30 or newer. On an older cluster, `dcctl` refuses `claimReadinessCensus.enabled: true` before it changes anything. Use the instance’s `dc-nats` service on port 4222. Unknown images and unverified containers can still count as possible old writers. Local builds, custom registries or tags, and upgrades retaining older image pins omit the verified list. The census has no effect on whether a hold blocks an operation.
