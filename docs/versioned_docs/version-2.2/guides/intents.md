---
title: Read and change intents
---

import GuideShot from '@site/src/components/GuideShot';

# Read and change intents

Read intents with `dcctl intent list`, `get TOKEN` and `versions TOKEN`, and change them with `create`, `edit`, `publish`, `rollback`, `suspend`, `resume` and `retire`. Configuration intents are managed through GraphQL and `dcctl`, command line only. Outcome intents (Preview) have their own Console page, **Operate > Outcome intents**. The trial of an outcome intent counts only readings the device sends as itself, signed in to the platform with its own login, certificate or credential; readings that arrive through a gateway, an integration, Sparkplug or LwM2M do not count, and after a device's physical unit is replaced its readings over an ordinary MQTT login do not count either. These commands require the automation area to be enabled. Intents observe and report what they would change. A Preview, off by default, lets a tenant administrator allow [one approved intent to act](#acting-intents). A published intent is evaluated, and what it would change is served as its [status, plans and shadow report](#shadow-evaluation). To run the area they live in, see [Running the automation area](../deployment/automation-area.md).

<GuideShot id="outcome-intent-trial" alt="The page of the outcome intent ahu-201-supply-air, marked Trial, changes nothing. Where it stands lists what is still missing before a review can be asked for. What it may do states the wanted range of the supply air temperature, the setting it would change and its limits. Trial shows how many minutes have usable readings and what the platform decided, and why." />

## What an intent is, and is not {#what-an-intent-is}

An intent declares one configuration value that the devices of a published dynamic group should hold, for example `mode` = `eco` for the group `quay-lamps` at version 3. It is stored with the spec, its published versions and a record of who changed it.

An intent:

- is checked when you publish it, against the target group and against every other live intent on the same key and class;
- is evaluated in `SHADOW` after publishing: the automation area reads its target and records what the intent would change, without changing it;
- does not write to devices unless a tenant administrator starts it under the [acting intents](#acting-intents) Preview; `automationInfo` reports `activationServed: true`, which says that this release can do it, not that any intent may;
- is read and changed by a person, never by an agent or a service token.

Its target is a count of devices in the **desired record**: the configuration DeviceChain holds, not the device's reported state.

| Lifecycle | Meaning | How it is entered |
| --- | --- | --- |
| `DRAFT` | Being written; observes nothing. | `create`; `edit` changes the draft and keeps the state. |
| `SHADOW` | Published; observed and reported on, not acted on. | `publish`, `rollback`, or `resume` from `SUSPENDED`. |
| `SUSPENDED` | Stopped by a person, with an optional note. | `suspend` from `SHADOW`. |
| `RETIRED` | Ended for good; its token is never reused in the tenant. | `retire`. |
| `ACTIVE` | Reserved. | Not used. An acting intent stays in `SHADOW`; read `intentExecution` to see whether it acts. |

`edit` is allowed in `DRAFT`, `SHADOW` and `SUSPENDED`. `publish` works from `DRAFT` and `SHADOW`, `rollback` from `SHADOW` only, and both are refused `NOT_IN_STATE` from `SUSPENDED`: resume first. `retire` works from any state that is not already `RETIRED`.

The usual path is `create`, `edit` until the draft is right, `publish`, then `suspend` and `resume` around maintenance, `rollback` to publish an earlier version again as the next one, and `retire` when it is no longer wanted.

## Access {#access}

Sign in as a tenant member with `intent:read` to read and `intent:write` to change, using `--tenant`, `--email` and `--password`; add `--otp` when sign-in requires a second factor. Members limited to part of the tenant and service tokens are refused. Select the host with `--server` and `--tls`, or use `--instance` for its declared host and TLS setting. Server refusal messages and codes are preserved.

## Read commands {#read-commands}

`list` reads every page, newest first. Its optional `--lifecycle` accepts `DRAFT`, `SHADOW`, `ACTIVE`, `SUSPENDED` or `RETIRED`. `get` includes the draft spec and the server's draft digest. `versions` reads every page of published versions, newest first, including each spec, digest, compiler build and publisher. Use `-o table` (default) or `-o json`.

Set `PASSWORD` locally before these examples:

```bash
dcctl intent list --lifecycle SHADOW --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent get harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent versions harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

The JSON listings contain `results`, `totalRecords` and `countBasis`; `get` returns one intent object. A listing is printed only after all pages succeed. `this instance does not serve intents` means consecutive discovery samples found no automation route or no required field; the message distinguishes these cases. `still upgrading; retry` means support is mixed or unknown: wait and retry. Earlier evidence of support is kept through later old-pod answers. These conditions never become a missing token or a zero result. An actual `NOT_FOUND` refusal is preserved.


### Read shadow evaluations {#read-shadow-evaluations}

Use the same tenant credentials as for the other read commands. All three commands support `-o table` (default) and `-o json`.

```bash
dcctl intent status harbor-mode --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
dcctl intent plans harbor-mode --page-number 2 --page-size 25 --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD" -o json
dcctl intent shadow-report harbor-mode --from 2026-11-01T00:00:00Z --to 2026-11-02T00:00:00Z --server localhost --tenant harbor --email reader@example.invalid --password "$PASSWORD"
```

- `status TOKEN` shows the latest evaluation's state, code and timestamp, with the intent's current epoch. When the status is absent, the table prints `no status` and JSON returns `"status": null` alongside the epoch.
- `plans TOKEN` reads one page of recorded plans, newest first across published versions. It defaults to page 1 with 100 plans per page. Use `--page-number` and `--page-size` to navigate. The output includes the page bounds and total.
- `shadow-report TOKEN --from TIME [--to TIME]` summarizes the measured window. Use RFC 3339 timestamps. The start is inclusive, the end is exclusive, and omitting `--to` uses the server's current time. The report shows the plans recorded, the bulk changes the intent would have created and how many devices they would have carried, entries into `BLOCKED` by code, time in each status, owner-standing changes, and time in `SHADOW` so far. Counts come from the desired record DeviceChain holds for each device. For `INVALID_WINDOW`, check the timestamp format and ordering. For `WINDOW_TOO_LARGE`, request a shorter window.

## Change commands {#change-commands}

Changing an intent requires `intent:write`. Members limited to part of the tenant, agents and service tokens are refused. `publish` and `rollback` also require `device:read`, and `suspend` is allowed with `alarm:write` instead of `intent:write`. Each command sends one change and prints the intent as the server returned it, with `-o table` (default) or `-o json`.

`create -f FILE` and `edit TOKEN -f FILE` read an intent file, in YAML or JSON:

```yaml
apiVersion: automation.devicechain.io/v1alpha1
kind: Intent
metadata:
  token: harbor-mode
  name: Harbor mode
  description: Quay lamps hold eco mode
spec:
  target:
    groupToken: quay-lamps
    groupVersion: 3
  point:
    configKey: mode
  value:
    valueType: STRING
    value: eco
  class: OPTIMIZATION
  ceiling:
    maxDevices: 100
  reconcile:
    minIntervalSeconds: 300
    maxLinesPerReconcile: 50
    maxActuationsPerDevicePerDay: 4
```

The file borrows the layout of a Kubernetes manifest, but it is a dcctl format, not a Kubernetes resource. dcctl sends the intent to the platform, which stores it, so the file is not applied with `kubectl`. The `apiVersion` and `kind` lines identify the file format, so a later format can be told apart.

The file is read strictly. An unknown key, a missing key, a duplicate key, a second document, another `apiVersion` or `kind`, or a spec the platform refuses is rejected before anything is sent. `create` makes a `DRAFT` intent owned by you. `edit` replaces the draft spec only: it reads the intent and names the draft digest it read, so if the draft changed in between, the server answers `CONFLICT`. The command prints that and does not try again; read the intent again and decide. A file whose token, name or description differs from the intent's is rejected.

`publish TOKEN` publishes the draft as a new version and puts the intent in `SHADOW`. Add `--draft-digest` with the digest printed by `get`, `create` or `edit` to publish exactly the draft you read; without it the command reads the intent and publishes the draft held at that moment. `rollback TOKEN --version N` publishes an earlier version again, as the next version. `suspend TOKEN` stops a `SHADOW` intent and records an optional `--note`, `resume TOKEN` returns it to `SHADOW`, and `retire TOKEN` ends it for good: there is no delete, and a retired token is never reused in the tenant.

```bash
dcctl intent create -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent edit harbor-mode -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent publish harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent rollback harbor-mode --version 1 --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent suspend harbor-mode --note "maintenance window" --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent resume harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent retire harbor-mode --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

A refusal is printed with the server's code and message, unchanged, and nothing is retried: for example `CONFLICT`, `INVALID_SPEC`, `NOT_IN_STATE`, `OVERLAPPING_INTENT`, `QUOTA_EXCEEDED` or `BOUNDARY_NOT_HELD`. `publish` and `rollback` are refused `DEPENDENCY_UNAVAILABLE` whenever the instance cannot check the intent's target; nothing is published in that case.

## Preview a document {#preview-a-document}

The GraphQL query `previewIntent` takes an intent document and answers what its target holds now: how many devices it has, those devices by the value type their profile declares for the key, and how many hold a value. Devices whose profile does not declare the key are counted in the row whose `declaredValueType` is null. It stores nothing, and needs `intent:write` and `device:read` together; agents, service tokens and members limited to part of the tenant are refused.

Its `eligibility` is `ELIGIBLE` or the refusal code publishing would give about the target, the declarations or an overlap with another intent. Eligible does not mean the document will be published: the answer is a snapshot, and publishing also checks the tenant's observed-devices quota, which a preview does not read, so it may still be refused. Each `automation` pod runs one preview per tenant at a time. A second preview for the same tenant on that pod returns `CONFLICT`. You can retry it. Every count in the answer is from the desired record.

```bash
dcctl intent preview -f harbor-mode.yaml --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
dcctl intent preview -f harbor-mode.yaml --token harbor-mode -o json --server localhost --tenant harbor --email author@example.invalid --password "$PASSWORD"
```

`dcctl intent preview -f FILE` reads the intent file as `create` does, strictly and before signing in, and sends only its spec. Add `--token` when the file is a draft of an intent that already exists, so that intent's own published version is not counted as an overlap. The table form lists the members by declared value type, with a `not declared` row for the members whose profile does not declare the key. When the target could not be observed, each count and the declarations print as `unknown`, never as 0, and `-o json` prints them as `null`. The verdict is printed as eligibility to publish, not as a promise that publishing will succeed. A document that is not eligible is an answer, printed with its code, and the command exits normally.

## Status, plans and the shadow report {#shadow-evaluation}

Every 15 seconds each automation pod evaluates the published intents that are due, at most two at a time. An evaluation only reads device-management: the members of the target and what they hold for the key, whether the intent's owner could run the bulk change it would create, and whether a bulk change could start in the tenant. When what it read differs from the last evaluation, it records a **plan**: the devices by outcome and the size of the bulk change the intent would create. Nothing is sent to a device and no bulk change is created. An intent is evaluated no more often than its `reconcile.minIntervalSeconds`, and less often when its evaluations are slow.

Read what the evaluations recorded through GraphQL or the [dcctl commands above](#read-shadow-evaluations). These reads require `intent:read`. Members limited to part of the tenant and service tokens are refused.

- `Intent.status` is what the intent would be if it acted: a state (`SATISFIED`, `CONVERGING`, `PARTIAL` or `BLOCKED`), a code that says why when there is one, and the plan it rests on. It is null while the intent is a draft, suspended or retired, and from each publish, rollback or resume until the first evaluation after it has completed. Null never means satisfied.
- `intentPlans(token, criteria)` lists the intent's recorded plans, newest first, across its published versions. Plans older than 90 days, or beyond the newest 5,000, are deleted, except the one the status rests on.
- `intentShadowReport(token, from, to)` sums a window given as RFC 3339 timestamps, `from` included and `to` excluded (by default, now): the plans recorded, the bulk changes the intent would have created and the devices they would have carried, each time its status became `BLOCKED` by code, the time it held each status (the times add up to the window, and time with no status has a null state), each change of its owner's standing, and how long it has been in `SHADOW`. It reads only what was recorded and asks device-management nothing. The `journalRetainedFrom` field gives the start of retained journal coverage. The reported window starts at that time when the requested start is earlier. Evaluation events older than 90 days can be compacted. Bulk-change totals count eligible plans with a nonempty preview, including a new plan when eligibility changes while observations stay the same.

```graphql
query Report($token: String!, $from: String!) {
  intent(token: $token) { lifecycle status { state code plan { memberCount driftedCount plannedLines } } }
  intentShadowReport(token: $token, from: $from) {
    journalRetainedFrom wouldBeBulkChanges wouldBeLines
    refusals { code count }
    statusTimes { state code seconds }
  }
}
```

## What the numbers mean {#what-the-numbers-mean}

The **desired record** is the configuration DeviceChain holds for each device. A `driftedCount` of 0 means that record matches the intent. The device counts in `dcctl intent plans`, `dcctl intent shadow-report` and the corresponding GraphQL evaluation fields come from the desired record. To check whether devices applied the configuration, use their reported state. Listing totals count records, such as intents, versions or plans. Version numbers and epochs identify revisions. The `list` and `versions` JSON outputs label `countBasis` as `desired-record`.

## Configuration counts {#configuration-counts}

Use `dcctl intent counts lamps` to read the published intent's frozen group. Add
`--profile dock-sensor` to count only members with that active profile at observation time.
Use `-o json` for structured output. The GraphQL query is
`intentConfigurationCounts(token: String!, profileToken: String)`. The MCP tool
`get_intent_configuration_counts` accepts `token` and optional `profileToken` under the
`intents` OAuth scope. All three require tenant-wide `intent:read` and `device:read`.

The desired-record buckets describe the current declarations and stored desired values.
The reported buckets describe the last accepted configuration report and its revision document.
Confirmed means the device reported applying a document with the intended key state.
Rejected means it rejected a document carrying the intended value or, for `UNSET`,
omitting the key. Pending covers a received-only report or a document with a different key state.
Never reported includes devices that have only synced. Unverified means the report evidence
could not be checked. Each set of buckets sums to the member count. Quiet can overlap any
reported bucket and means the newest recorded configuration sync or report was over 72 hours
old at observation time.

An explicit count read requests an asynchronous refresh. The area starts at most one refresh
per intent every five minutes while the intent has been requested in the previous 24 hours.
`observedAt` records when device-management read the data. A snapshot expires after ten minutes.
An unavailable observation returns `UNKNOWN` and a reason. A prior success for that scope can
appear as a separately labelled last-good snapshot. Draft, suspended, and retired intents
return `NOT_OBSERVING`. Counts are read-only data with no freshness SLO.

The observation bound is 10,000 members for standard intents and up to 100,000 for compatible
larger published intents. The observation has a 20-second processing budget, reads at most
4 KiB per document and 128 MiB of document bodies, and returns at most 128 profile cohorts.
Evidence outside the document budgets contributes to `unverified`. The group total remains
available when a profile breakdown exceeds its own cap.

## Author and publish through GraphQL {#author-and-publish}

Intents are written against the automation area's GraphQL endpoint, `/api/automation/graphql`, as a signed-in person: every mutation is refused to an agent or a service token (`AGENT_NOT_PERMITTED`) and to a member limited to part of the tenant. An agent can only [propose a new intent](../concepts/mcp.md#proposing-an-intent) for people to approve. `createIntent` needs `intent:write`; `publishIntent` and `rollbackIntent` also need `device:read`. The spec is one JSON document passed as a string. This one asks the devices of version 3 of the published dynamic group `quay-lamps` to hold the configuration value `dim` = `40`:

```json
{
  "target": { "groupToken": "quay-lamps", "groupVersion": 3 },
  "point": { "configKey": "dim" },
  "value": { "valueType": "LONG", "value": "40" },
  "class": "SCHEDULE",
  "ceiling": { "maxDevices": 2000 },
  "reconcile": {
    "minIntervalSeconds": 60,
    "maxLinesPerReconcile": 500,
    "maxActuationsPerDevicePerDay": 4
  }
}
```

```graphql
mutation Create($request: IntentCreateRequest!) {
  createIntent(request: $request) { token lifecycle draftDigest }
}

mutation Publish($token: String!, $digest: String!) {
  publishIntent(token: $token, draftDigest: $digest) { token lifecycle publishedVersion }
}
```

Pass the spec document as the string `request.spec`, together with `token`, `name` and an optional `description`. `createIntent` returns a `DRAFT`; its `draftDigest` is what `publishIntent` must name, so a draft changed since you read it is refused with `CONFLICT` instead of being published unseen. Change a draft with `replaceIntentDraft`, naming the digest you last read in `expectedDraftDigest`. The value text is exact: write it the way device-management stores that value, since it is compared as written. `target.groupVersion` names a published version of the group, and the group's membership is frozen at that version.

`ceiling.maxDevices` limits how many devices the target may hold. When an observed group exceeds the spec's ceiling, publishing fails with `CEILING_EXCEEDED`. This release accepts ceilings through **10,000** devices. A group with more than 10,000 members is refused with `TARGET_REJECTED` and `targetCode: TARGET_TOO_LARGE`. To cover a larger fleet, publish several intents over groups of at most 10,000 devices each.

`automationInfo.limits.maxDevicesPerIntent` reports the admission ceiling. v1.12 keeps it at 10,000 devices per intent throughout the rollout and after it completes. A later release can raise the ceiling after all automation and device-management pods can read larger intents.

Publishing makes a new version and puts the intent in `SHADOW`. Publishing the same spec again changes nothing. `rollbackIntent` publishes an earlier version again as the next version, from `SHADOW` only. `suspendIntent` (also allowed with `alarm:write`), `resumeIntent` and `retireIntent` move the lifecycle; a retired intent's token is never reused. Read the result back with `dcctl intent get`, as described above.

## Overlaps {#overlaps}

Two live intents may not hold the same configuration key on the same class for a device in common. `publishIntent` asks device-management, and refuses `OVERLAPPING_INTENT` when another live intent on the same key and class shares a device with the target; the refusal names the other intent in its `otherIntentToken` extension. Resolve it by narrowing one group, choosing another key or class, or retiring the other intent, then publish again. `CANDIDATE_TARGET_REJECTED` means whether the two overlap could not be decided because one target was rejected; the other intent or its group has to change first, and retrying does not help.

## Troubleshooting {#troubleshooting}

| Refusal | Meaning and what to do |
| --- | --- |
| `INVALID_SPEC` | The spec does not parse or validate: an unknown or duplicate key, a missing field, a number that is not an integer, or a value over a limit. Compare it with the limits `automationInfo` reports. |
| `CONFLICT` | The draft changed since you read it, another publish in the tenant holds the slot, or the token was ever used. Re-read the intent and retry. |
| `NOT_IN_STATE` | The operation is not allowed from the intent's lifecycle, for example `rollbackIntent` on a `DRAFT`. |
| `TARGET_REJECTED`, `KEY_UNDECLARED`, `DECLARED_TYPE_MISMATCH`, `CEILING_EXCEEDED` | The target cannot be observed: the group or version is not usable, no member's profile declares the key, none declares it with the intended value's type, or the group has more members than `ceiling.maxDevices`. |
| `QUOTA_EXCEEDED` | The tenant is at its limit of intents that are not retired, or of devices its intents observe together; the `quota` extension names which. |
| `DEPENDENCY_UNAVAILABLE` | device-management gave no usable answer, or the publish deadline passed. Nothing was written. During an upgrade, publish again once it has finished. |
| `BOUNDARY_NOT_HELD` | The area cannot show that the message broker refuses an anonymous client. Every mutation except `suspendIntent` and `retireIntent` is refused until it can. |
| `AGENT_NOT_PERMITTED` | An agent or a service token tried to change an intent. Sign in as a person. |
| `INVALID_WINDOW` | A shadow report's `from` or `to` is not an RFC 3339 timestamp, or the window does not end after it begins. |
| `WINDOW_TOO_LARGE` | The report's window holds more than 20,000 of the intent's recorded status and lifecycle changes. Ask for a shorter window. |

`lifecycle` stays `SHADOW` for an intent that acts. `intentExecution` on device-management says whether it does.


See [Running the automation area](../deployment/automation-area.md) for enabling the area, its database login and broker check, the bulk-change alert, and `dcctl disable-area`. See the [command reference](../reference/dcctl.md#dcctl-intent) and [compatibility policy](../deployment/versioning-policy.md#compatibility-surfaces).

## Watch intent events

Run `dcctl intent status TOKEN --watch` with your tenant sign-in flags to print the current lifecycle and evaluation status, then pull new events. Use `-o json` for JSON Lines with `snapshot`, `event`, and `checkpoint` records. Save the cursor after consuming its record and resume with `--watch --after CURSOR`. Deduplicate retried events by their event IDs. Diagnostics go to stderr.

GraphQL clients can pull a page with `intentEvents(token: "TOKEN", first: 25)` to replay up to seven days of available history, or add `start: TAIL` for the current snapshot and a cursor at the journal head. Pass each page's `nextCursor` as `after` for the next pull, including after an empty page. Omit `start` when resuming. Drain pages while `hasMore` is true, then wait before polling again. Page sizes range from 1 to 100. The MCP tool `list_intent_events` pulls one page with an optional cursor under the caller's own token.

The feed reports lifecycle, evaluation status, and owner-standing changes. It requires tenant-wide `intent:read`. A cursor has a 24-hour resume lease. If it expires or the journal no longer covers it, the server returns `CURSOR_EXPIRED`. Explicitly start a new watch for the current snapshot or request history again for the available replay window. Keep the cursor with the intent and tenant that issued it.

`dcctl` provisions the cursor key in the automation runtime Secret and replaces it during relational recovery. If you manage the runtime Secret yourself, store a random 32-byte key encoded in hex under `intent-event-keys`. To rotate with overlap, publish both keys separated by a comma, with the current key first. After all replicas can read both keys, put the new key first. Keep the previous key for 24 hours after its last use. When restoring the relational store yourself, replace the entire keyring with a fresh key before serving traffic. Previously issued cursors then require a fresh start.

## Review a published intent {#intent-promotion-review}

Promotion review is a Preview on the automation GraphQL endpoint. It is off for each tenant by default. Use a personal, tenant-wide session with `intent:actuation-policy` to call `setIntentActuationPolicy(enabled: true)`. Read the policy with `intentActuationPolicy` and `intent:read`. Re-enable review after reinstalling the automation area or rotating its mint credential. The policy allows review only: an approved intent changes nothing until it is also [started](#acting-intents).

1. With tenant-wide `intent:read` and `device:read`, call `previewIntentActivation(token, version)` for the current publication. It needs a fresh completed observation and a journal covering 24 continuous hours in `SHADOW` on the same version and epoch.
2. With a personal, tenant-wide session with `intent:write` and `device:read`, pass the preview's `digest` as `evidenceDigest` to `requestIntentActivation` with the same token and version. Reviewers can read the pinned evidence using `previewIntentActivation` with `approvalDigest`.
3. Each reviewer calls `approveIntentActivation` with the token, version, `approvalDigest` and the current review `round`. Each needs tenant-wide `fleet:operate`, `intent:read`, `device:read` and `device:write` and a personal session with TOTP verified in the last hour. Reviewers must differ from the requesters, owner, publisher, draft authors and each other. A cohort larger than 100 needs two reviewers.

The review round allows 24 hours for votes. Approval lasts seven days. During its final day, use `requestIntentActivation` with `renew: true` and the same digest while the approved plan is still current. Renewal needs new votes and cannot extend approval beyond 90 days from the original request. With personal, tenant-wide `intent:write`, use `revokeIntentApproval(token, approvalDigest)` to revoke all rounds.

Wait for automation and user-management to finish upgrading before granting the policy permission or using the review. Publish outstanding v1.18 drafts first. If a publication has unknown draft authors, make a fresh edit and publish again before requesting review.

## Let one approved intent act {#acting-intents}

Acting intents are a Preview and off by default. An acting intent changes its configuration key on the devices that differ from it, through ordinary [bulk changes](./bulk-changes.md), a few devices at a time.

Only an intent whose `class` is `OPTIMIZATION` and which sets a configuration value, not one that clears it, can act. The review accepts other intents too, but `prepareIntentExecution` then refuses them. Check the class before you publish: to change it you edit the draft and publish a new version, and the 24 hours in `SHADOW` start again.

**Limit: this works only in a tenant that does not [enforce control holds and claims](./enforcing-control-holds.md).** While a tenant enforces them, its desired configuration is closed to intents. Starting one is refused with `DESIRED_CONFIGURATION_CLOSED`, a started one makes no further bulk change, and the remaining lines of an open one are skipped with the same code.

### Turn it on {#acting-intents-on}

1. The operator sets `intentExecutionPreview.enabled` to `true` in the values file, applied with `dcctl upgrade --values`. Do this only after every device-management and automation pod runs v2.1. Keep the overrides you already have in that file.
2. A person with tenant-wide `intent:actuation-policy` calls `setIntentExecutionPolicy(enabled: true)` on the device-management endpoint. `intentExecutionPolicy` reads it.
3. Have the published version [reviewed and approved](#intent-promotion-review).
4. Call `prepareIntentExecution(token, version, approvalDigest)` on the automation endpoint. It checks the approval and the reviewers again and hands the terms to device-management. Nothing acts yet.
5. Read `intentExecution(intentToken)` on the device-management endpoint: the exact spec, the number of reviewed devices and when the approval ends.
6. Call `startIntentExecution(intentToken, termsDigest)` with the `termsDigest` you read. It needs `intent:actuation-policy`, `device:write` and `fleet:operate`, your own sign-in, and a second factor verified within five minutes. The bulk changes run on your behalf, so the intent stops if you lose those permissions.

### What limits it {#acting-intents-limits}

- One bulk change at a time per intent, for at most 50 devices, at one device per second. They are at least 15 minutes apart, or `reconcile.minIntervalSeconds` of the approved spec when that is longer.
- No device is changed more often than the intent's own daily limit. All intents of a tenant together use at most half of its daily bulk changes.
- It stops by itself when one device in ten fails in a bulk change, or one in ten does not report within an hour. One is enough in a bulk change of fewer than 20 devices.
- Only reviewed devices are changed. A new device in the group, a new published version, a revoked or expired approval, an owner who lost access, or a reviewer who lost a required permission or whose identity was reset or deleted stops it and needs a new review.
- The automation area confirms the approval every minute, and the first change waits for the first confirmation after the start. Without a confirmation, for example because the area is disabled or unreachable, no device is changed after five minutes (`confirmedUntil`). It continues when the confirmations return and the approval still holds.
- A device under a hold or a claim is skipped, and so is one that a person configured recently, that left the group, or that already has the value. Each device is checked again at the moment it would change.

### Stop it {#acting-intents-stop}

`stopIntentExecution(intentToken)` needs `device:write`. When it returns, the intent changes no further device, and its open bulk change is aborted. `setIntentExecutionPolicy(enabled: false)` does the same for every intent in the tenant. Suspending or retiring the intent, publishing another version of it, or revoking its approval stops it at once; if device-management cannot be reached at that moment, it stops within five minutes. Aborting its open bulk change by hand ends the permission with it, and pausing it does so within about a minute.

Turning review off with `setIntentActuationPolicy(enabled: false)` stops every acting intent in the tenant before it answers. If it is refused with `WITHDRAWAL_UNCONFIRMED`, review is off, but it is not confirmed that every intent stopped. Repeat the call until it succeeds. Without that, each one stops within five minutes.

An intent's bulk change cannot be started or resumed by hand.

An approval starts an intent once. A stopped intent needs a new review, and turning a switch on again restarts nothing.

Stopping keeps the values already sent. To put them back, stop the intent first, then [reverse the bulk change](./bulk-changes.md#reverse) named in `lastBulkChange`.

### Why nothing happens {#acting-intents-waiting}

| `waitingCode` or `stopCode` | Meaning |
| --- | --- |
| `WAVE_OPEN`, `WAVE_INTERVAL` | The last bulk change is still collecting answers, or the next one is not due yet: 15 minutes, or the approved interval when that is longer, have not passed. |
| `NOTHING_ELIGIBLE` | No device needs the change and may have it now. |
| `TENANT_WAVE_LIMIT` | The tenant's intents used their half of the daily bulk changes. |
| `DESIRED_CONFIGURATION_CLOSED` | The tenant enforces control holds and claims. |
| `AWAITING_CONFIRMATION` | Just started: the first confirmation of the approval is due within a minute. |
| `WAVE_FAILED` | A bulk change could not be made or started, for example because the tenant has too many running. It is tried again. |
| `UNREVIEWED_MEMBER`, `TARGET_TOO_LARGE` | Stopped: the group holds a device nobody reviewed, or more devices than the approved ceiling. |
| `AUTHORITY_REVOKED` | Stopped: the person who started the intent lost a permission that starting it needs. |
| `PLAN_CHANGED` | Stopped before its first bulk change: the reviewed plan is no longer the latest. |
| `FAILURE_THRESHOLD`, `AMBIGUITY_THRESHOLD` | Stopped: too many devices failed, or did not answer. |
| `APPROVAL_WITHDRAWN`, `APPROVAL_EXPIRED`, `REVIEWER_LOST` | Stopped: the approval no longer covers the intent, or a reviewer no longer qualifies. |
| `INTENT_SUSPENDED`, `INTENT_RETIRED` | Stopped: a person suspended or retired the intent. |
| `USER`, `WAVE_ABORTED` | Stopped by a person: with `stopIntentExecution` or by pausing the bulk change, or by aborting the bulk change. |
| `INTENT_EXECUTION_OFF`, `TENANT_EXECUTION_OFF` | The instance or the tenant does not allow acting intents. |
