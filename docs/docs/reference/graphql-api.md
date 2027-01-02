---
sidebar_position: 1
title: GraphQL API
---

# GraphQL API

DeviceChain offers **GraphQL** APIs and HTTP routes for artifact uploads and downloads. This page lists
the endpoints, how to get the schemas, the conventions every mutation follows, and the limits every
request is held to.

:::note Status
From v1.0.0 the served schemas follow the [versioning policy](../deployment/versioning-policy.md): a
minor release adds to them and marks anything it deprecates with `@deprecated`, and removals wait for
a major release. The published schema files are the authoritative reference. Introspection is disabled by default (see [Exploring the schema](#exploring-the-schema)).
:::

## Download the schemas {#download-the-schemas}

Here you can download a selection of the schemas the services parse at startup:

| | |
|---|---|
| **Reference pages** | [GraphQL schema reference](/reference/graphql/) — one page per published schema: every query, mutation, subscription and type, with its description |
| **Index** | [`/schema/index.json`](pathname:///schema/index.json) — auth plane, endpoint and schema file for each published API. Other entries have `api: false` and a note. |
| **Schemas** | `/schema/<area>.graphql`, plus `-admin` for the five areas that serve an admin plane (`user-management`, `ai-inference`, `outbound-connectors`, `event-management` and `device-management`) and `-settings` for user-management |

Start with the index. It lists the auth plane and accepted token for each published API.
Each published schema file also opens with a comment naming its own plane,
endpoint and token. The plane matters because an admin mutation offered to a tenant developer is a
call they can never authorize.

The files are served as plain text with permissive CORS, so you can fetch them directly:

```bash
curl -s https://docs.devicechain.io/schema/index.json | jq '.areas[] | {area, endpoint}'
curl -s https://docs.devicechain.io/schema/device-management.graphql
```

## Endpoints {#endpoints}

Request `tenantName` alongside `tenant` in the user-management membership list returned by password sign-in, MFA verification, SSO, invitation acceptance, or `identityMemberships`. Use the name for display and keep `tenant` as the ID passed to `selectTenant`. A null name means the tenant is unnamed, missing, inactive, or unavailable to the current sign-in. Use the ID as the display fallback. Call `identityMemberships` again to read a renamed tenant’s current name.

The console and dashboard viewer recover from an authenticated HTTP 401 with one forced
tenant-token refresh and one replay of the same operation. A refused refresh or a second 401
ends that session. A refresh that fails transiently (no response, a 5xx or a 429) fails the
request with that error and keeps the session, so an outage never signs anyone out. Identity tokens cannot be refreshed; a 401 ends the identity session.

External `@devicechain/client` hosts opt in with `setUnauthorizedHandler({ refresh, onEnd })`.
Use `session.forceRefresh(token)` in `refresh` for the tenant lane and return null for the
identity lane. In `onEnd(error, token, identity)`, end only the session still owning that token.
Anonymous login and refresh calls never trigger recovery. Without the handler, the SDK still
throws `GraphQLRequestError` with status 401 immediately.

The ingress routes `/api/<area>/graphql` to each functional-area service and strips the prefix, so
the request reaches that service's own `/graphql`. Every endpoint below is therefore
`https://<your-host>/api/<area>/graphql`:

| Area | Covers |
|---|---|
| `user-management` | authentication — `login`, `selectTenant`, `refresh` — and the tenant's own governance view |
| `device-management` | devices, device types, profiles, assets, areas, customers, groups, relationships, alarms, credentials, detection-rule authoring |
| `event-management` | time-series event queries — `events`, `locationEvents`, `measurementEvents`, `alertEvents`, `bucketedMeasurements` — plus `calculatedEvents`, which previews a draft calculated-metric formula over a device's stored readings |
| `device-state` | live last-known state — `latestMeasurements`, `latestLocation`, `deviceStates` — plus `demoteAssertedPresence`, which returns an event source's asserted devices to inferred presence |
| `command-delivery` | command dispatch — `createCommand`, `cancelCommand`, fleet-wide batches (`createCommandBatch`, `cancelCommandBatch`), command history |
| `event-processing` | detection-rule validation, replay preview, rule testing (`evaluateRules`, behind `dcctl test`), rule health |
| `dashboard-management` | dashboard CRUD and versioning |
| `outbound-connectors` | per-tenant outbound connector CRUD |
| `notification-management` | notification channels and policies |
| `update-management` | over-the-air updates: the artifact catalogue, device assignments and group rollouts. The `default` and `full` profiles include the area; deployments using `telemetry` or `ingest-only` must opt in (see below) |
| `ai-inference` | When you enable the service, `inferRuleCandidate` drafts rules from natural language and requires `ai:infer`. The service also offers `aiInferenceInfo`. Only `event-processing` can call `inferSolutionCandidate`. To draft a solution, call `draftSolutionFromText` (Preview) on `event-processing`. The Console assistant (Preview) adds `askAssistant`, `assistantStatus` and `setAssistantEnabled`. |
| `automation` | When the area is deployed, `/api/automation/graphql` serves declared intents, shadow evaluations, configuration counts and intent events |

`deviceCapabilityDiscovery(deviceToken:)` on `device-management` reads bindings from a device's active published profile version and requires unscoped `device:read`. When capability authoring is enabled, `setDeviceProfileCapabilityBindings` replaces the draft bindings using the current revision and requires unscoped `device:write`.

The `proposeAssistantAlarmAck` mutation on `user-management` is in Preview and off by default. With `dryRun: true` it checks one alarm without storing a proposal. Use `dryRun: false` with the same `requestId` and the preview digest as `expectedDigest` to submit for approval. After `OUTCOME_UNKNOWN` or a lost reply, repeat that submission unchanged to recover the receipt.

**Delegated alarm acknowledgement (Preview)** on `device-management` lets you propose acknowledgements for one customer. Use `previewDelegatedAlarmAck`, then pass the same input and returned digest to `submitDelegatedAlarmAck` with a unique request ID. Read your receipts with `delegatedAlarmAckReceipt` or `delegatedAlarmAckReceipts`. A different person uses `delegatedAlarmAckForReview`, then `approveDelegatedAlarmAck` or `rejectDelegatedAlarmAck`. Only approval acknowledges the alarms.

**Alarm owners (Preview)** requires a tenant-wide human session with `alarm:read`. On `user-management`, `alarmOwnerSession` returns your membership and permissions. With `member:read`, use `alarmOwnerCandidates` to browse and `alarmOwnerMembers` to resolve references in order. Follow `hasMore` even on an empty page. With both grants and `alarm:write`, use `alarmOwnerTarget` to recheck a choice. A failed query leaves eligibility unknown. Device-management adds `assignment` on alarms, the `owner` filter, `alarmAssignmentHistory` and `setAlarmOwner` under the same Preview.

To enable the buildings Preview, pass the chart values `buildingsPreview.enabled: true` and `fleetSnapshotScalePreview.enabled: true` to `dcctl` with `--values`.
`buildingView` requires `device:read` and shows only rooms and devices you can see. Room outlines use metres relative to each room. Without installed-position access, each device position is null and `positionWithheld` is true.
`buildingReportedPositions` takes up to 100 device tokens and omits devices you cannot see. It requires both `device:read` and `location:read`.
Both queries return `null` if the Preview is off or no room is visible to you. The latest reported position includes a room and a point only when `status` is `PLACED`.
A floor needs a reported `elevation` with a `verticalAccuracy` that fits inside that floor. Without it the floor stays unknown. Each position has the `version` of the plan it was looked up in. Draw it only on a plan with the same version: that of `buildingView`, or `publishedVersion` for tenant-wide readers.

After a local frame moves, use `refreshBuildingFrame` with the building token and draft timestamp to update only the draft’s frame. Review the changed fences again before publishing.

With the room fence Preview enabled, tenant-wide readers can list `roomFences` on `publishedBuilding`. Use `bindRoomFence` to get a stable token for an alarm rule and `retireRoomFence` after removing references. Both require the same approval as creating a 3D zone. Before publishing changed shapes, review `previewBuildingPublication` and send its approvals in order as `roomConfirmations` to `publishBuilding`.

Tenant-wide building readers can ask for `GeoFence` field `roomOwner` to see the building, published room and floor. With room or 3D zone authoring off, they can still list existing bindings. Authors can preview changes and retire bindings. Retirement requires a fresh second factor and also works while plans with equipment are switched off. `roomRules` on `buildingDraft` says whether another room can be bound now.

Six more endpoints use a **separate identity-token plane**. Check the permissions for each operation.
The fleet manager can use a service token for the one query described below.

| Endpoint | Covers |
|---|---|
| `/api/user-management/admin/graphql` | the instance admin API — identity directory, memberships, role catalog, tenant registry and tiers |
| `/api/user-management/settings/graphql` | instance settings |
| `/api/ai-inference/admin/graphql` | operator-registered inference providers and daily inference admissions (`tenantInferenceUsage`) |
| `/api/outbound-connectors/admin/graphql` | daily connector dispatch attempts (`tenantConnectorUsage`) |
| `/api/event-management/admin/graphql` | per-tenant event usage (`tenantEventUsage`), read-only |
| `/api/device-management/admin/graphql` | initialization of the bulk-change evidence issuer and publication of its public trust document |

All three usage queries require `usage:read`. Pass `tenant`, `from` and `to` for up to 366 UTC days, including both dates (`YYYY-MM-DD`). For inference and outbound connectors, each `count` is a whole-number lower bound by receipt date (`quality` is `LOWER_BOUND`). A zero can mean that receipts are missing.

Each `tenantEventUsage` request reads the daily totals and `complete` from the same database snapshot. `complete=true` means all 24 hourly rollups are final; an event stored after its hour was finalized is not counted.

The fleet manager's service token can call one operation on `/api/user-management/admin/graphql`: `identitySessionStanding` (Preview), which takes 1 to 10 `principal` and `sid` pairs and returns `qualifies` for each and, for a qualifying sign-in, the identity's `incarnation`. A sign-in qualifies only while it is still open and belongs to the current, enabled identity; a malformed or empty `sid` does not qualify. Superusers, identity tokens and every other caller are refused, and the fleet manager's token is limited to that one query on the administration endpoint.

Authorization across the data-plane services is **capability-based**: each resolver checks for a
specific authority (for example `device:write`) carried on the caller's tenant token. A few
authorities do not line up with intuition:

- Reading device credentials requires `device:write`, not `device:read`.
- `latestLocation` and `latestLocations` require `location:read`. Most other `device-state` queries
  require `state:read`. `fleetLatestMeasurement` requires both `state:read` and `device:read`.
- An alarm raised by a rule that tests geofence containment is read only by a caller that also holds
  `location:read`: its raise and clear times are the device entering and leaving the fence. Without it, the
  alarm queries, the alarm counts, `alarmDispositions` and `alarmStream` leave the alarm out, and
  `acknowledgeAlarm`, `clearAlarm` and `setAlarmDisposition` answer as for an unknown token. The same rule's
  detections are left out of `detectionStream` on the same terms, and `ruleHealth` leaves out when and how
  often it fired and says so in `message`.
- A fixed asset's installed position (`Device.installedPosition`, `Asset.installedPosition`) requires
  `location:installed:read`, which `location:read` includes. It is installation data and never falls back to
  a position the device reported. A caller without either authority reads `positionWithheld: true` on every
  device and asset, whether or not it has a position; the flag concerns the installed position only. Setting and clearing an installed position (`setInstalledPosition`,
  `clearInstalledPosition`) require `device:write`, and a member limited to part of the tenant may not write one.
- `demoteAssertedPresence` requires `state:demote`, which is neither of those. No role names it by
  default; only a role holding the `*` super-authority, such as the seeded `tenant-admin` role, has
  it without an explicit grant. It is the only thing outside the event pipeline that writes the
  live-state projection, and one call reaches an entire event source's devices.

`sparkplug-ingest` and `lwm2m-ingest` serve no GraphQL at all and are deliberately kept off the
`/api` router entirely. `event-sources` is routed but answers with a placeholder schema: ingest
reaches it over the device-plane transports, not this API. `update-management` is routed too: its API is the artifact
catalogue (`createArtifact`, `artifact`, `artifacts`, `retireArtifact`) and the assignment of an available artifact to a
device (`assignArtifact`, `cancelUpdate`, `updateAssignment`, `updateAssignments`) or, as a capped rollout, to a device
group (`createUpdateRollout`, `startUpdateRollout`, `pauseUpdateRollout`, `resumeUpdateRollout`, `abortUpdateRollout`,
`updateRollout`, `updateRollouts`, `updateRolloutTargets`). An assignment carries
an update attempt whose state moves from `QUEUED` through `INITIATED`, `DOWNLOADING`, `DOWNLOADED`, `VERIFIED`, `UPDATING` and
`REBOOTING` to `UPDATED`, or to `FAILED`, `TIMED_OUT`, `UNKNOWN` or `CANCELLED`; `UPDATED` is reached only
when the device reports the target version running, on a new boot when the update needs a reboot. Assigning
an artifact that no active signer has signed is refused unless the instance sets
`updates.allowUnverifiedArtifacts`, which is shown in `updateManagementInfo`. Signers are public keys
registered with `registerArtifactSigner` and revoked with `revokeArtifactSigner` (both need
`artifact:trust`); `addArtifactSignature` attaches a signature that is verified against the artifact's
digest. An update left `UNKNOWN`
(the device went quiet during installation or reboot) blocks a new assignment for that component until the
device reports what it runs; if it never will, `abandonUnknownUpdate(assignmentToken, reason)` ends the update
as `CANCELLED` with your reason recorded, journals the change under your name, and tells the device. It does not
find out what the device runs, which may be either version, so check its inventory before relying on either.
[Over-the-air updates](../concepts/over-the-air-updates.md) describes the lifecycle and the settings. The artifact content itself is not sent
through GraphQL: it is uploaded with `PUT /api/update-management/updates/artifacts/{token}/content`,
authenticated with a tenant access token that holds `artifact:write`. The Gateway serves that route with no body cap and no buffering: Traefik streams the body and the service enforces its ceiling, so the token is checked before the image is read. If you route the API through a controller of your own, make sure it does not buffer the request body to disk before the service sees it, and that its body limit is at or above your largest artifact.

A device fetches an assigned artifact from `GET /api/update-management/updates/download/{artifact}?cap=...`.
The request carries no tenant credential: `cap` is a capability the platform sent the device over its
authenticated MQTT session, naming one artifact for one device under one assignment, and it expires within
fifteen minutes. A device that needs longer asks again and is given a new capability for the same artifact.
Because `cap` is in the query string, it must not reach an access log. Traefik's access log is off by default; if you turn it on, or put another proxy in front, make sure the query string of
`/api/update-management/updates/download/` is not written to it.
The endpoint answers `Range` requests with `206`, so an interrupted download resumes where it stopped, and it
refuses a forged, expired or no-longer-current capability before it reads any of the artifact. The public
URL a device is sent to is `updates.downloadBaseUrl`. Unless you set it, the chart derives it from the
instance's ingress host as `<origin>/api/update-management`; an instance with no ingress and no value has no
base, and then no device can be given a capability. `updateManagementInfo.downloadsConfigured` says whether
a base is set. Setting the value to an empty string turns downloads off.

### Subscriptions over WebSocket {#subscriptions-over-websocket}

A service that offers GraphQL subscriptions also accepts a WebSocket on its GraphQL endpoint. The
client must negotiate the `graphql-transport-ws` subprotocol and send its access token in the
`connection_init` payload, as `{"Authorization": "Bearer <token>"}` or `{"token": "<token>"}`. The
token is checked once, when the connection opens.

- **The WebSocket runs subscriptions and nothing else.** A query or mutation sent over it is refused
  with the error `only subscription operations are accepted over a WebSocket; send queries and
  mutations over HTTP`, and nothing runs. Send queries and mutations as HTTP requests.
- **The connection closes with code `4401` when its access token expires.** To keep a feed running,
  open a new connection with a fresh token and subscribe again. `@devicechain/client` does this once
  on its own: when a connection it had established is closed with `4401`, it reconnects with a newly
  resolved token, subscribes again, and reports the reconnect to your sink as `connected(true)`. The
  .NET SDK raises the close from `SubscribeAsync` as an exception that names the code; subscribe
  again to continue.
- **Open subscriptions are bounded per connection and per tenant.** One connection carries at most
  1,000 subscriptions at a time. Set `subscriptionsPerTenant` on the tenant's tier to limit its open
  subscriptions across all connections, services and replicas. If the tier has no positive limit,
  the instance limit applies (20,000 by default). After every pod is on v1.11 or
  later, a chart-only installation can set `instance.config.infrastructure.graphql.maxSubscriptionsPerTenant`
  in Helm values, or set `infrastructure.graphql.maxSubscriptionsPerTenant` in its externally managed
  instance configuration document. `dcctl --values` rejects this key. A missing, zero or negative
  instance limit restores the default of 20,000, and no value
  turns the bound off. A `subscribe` past either bound gets an `error` message for that operation
  with `extensions.code` `LIMIT_EXCEEDED` and a message that names the bound (`subscriptions per
  connection` or `subscriptions per tenant`). No stream starts, and the connection and its other
  subscriptions carry on. A place is given back when the stream ends, when the client completes the
  subscription, or when its connection closes. Subscriptions held by a replica that stops without
  closing them stop counting within about 35 seconds. Each service counts its decisions in the
  `devicechain_graphql_subscription_admissions_total` metric, labeled `result="admitted"`,
  `"refused"` or `"admitted_unshared"`. The last is a subscription admitted while the count shared
  between replicas could not be reached: until it can be, each replica applies the tenant's number
  to the subscriptions that replica holds itself.
- **A service with no subscriptions refuses the upgrade** with HTTP 400 (`this service offers no
  GraphQL subscriptions`).

A subscription the server cannot read gets a syntax error, and a document that names an operation
it does not hold gets its own error. Both apply to that operation only, and the connection stays
open.

## Querying events {#querying-events}

event-management exposes read queries over the persisted event history. Each takes a search
criteria — device, event types, an occurred-time range, a relationship anchor (`{type, token}`), and
pagination — and returns paginated results:

```graphql
query {
  measurementEvents(criteria: {
    pageNumber: 1, pageSize: 50,
    deviceToken: "sensor-001",
    startTime: "2026-06-01T00:00:00Z",
    endTime: "2026-06-24T00:00:00Z",
    anchor: { type: "customer", token: "acme-corp" }
  }) {
    results { deviceToken occurredTime name value }
    pagination { totalRecords }
  }
}
```

`EventSearchCriteria.includeTotal` is optional: omitted or true preserves the exact `totalRecords` count. Set it to false for large histories to skip the count; `totalRecords` is then null. All five event list queries (`events`, `locationEvents`, `measurementEvents`, `alertEvents`, `stateChangeEvents`) return `SearchResultsPagination.hasMore`; request it to decide whether to read another page. With the default, it equals `pageEnd < totalRecords`. Without a total, `pageStart` and `pageEnd` describe returned rows; an empty page has `pageEnd = pageStart - 1` and `hasMore: false`. Send `includeTotal` or select `hasMore` only after every event-management pod runs v1.7; an older pod rejects both.

- Entities are named by token throughout, including inside the anchor.
- Both time bounds are inclusive, and they filter on `occurredTime`: the instant the device
  reported, not the instant the platform stored it.
- Results come back newest first.
- Pagination is 1-based.

All event queries are **tenant-scoped automatically**: results are limited to the caller's tenant,
and a query without a resolved tenant is rejected.

An event's `processedTime` is when the platform **received** it. For MQTT on the platform's broker,
this is when the broker stored the message, which after an `event-sources` outage can be well before
the event was processed. For other transports, it is when the ingest service took the event in.

**`measurementEvents` does not filter by measurement name.** Its criteria has no `name` field, so
"only the temperature readings for this device" is not directly expressible. Either filter
client-side on `results[].name`, or use `bucketedMeasurements`, which does take a `name` and returns
time buckets:

```graphql
query {
  bucketedMeasurements(criteria: {
    deviceToken: "sensor-001",
    name: "temperature",
    startTime: "2026-06-01T00:00:00Z",
    endTime: "2026-06-24T00:00:00Z",
    intervalSeconds: 300
  }) { bucketStart name avg min max sum count }
}
```

:::caution Backfilled readings can be missing from `bucketedMeasurements`
A reading **written now but stamped more than 30 days in the past** (by its own `occurredTime`,
which a device controls) can appear in `measurementEvents` at once. If `bucketedMeasurements` uses
the rollup, it may miss that reading until the next successful sweep, usually within about an hour.
This can affect a device that buffered for over a month or whose clock is wrong by that much.
See [Backfilled readings and the rollup](#backfilled-readings-and-the-rollup).
:::

### Backfilled readings and the rollup {#backfilled-readings-and-the-rollup}

`bucketedMeasurements` can use the rollup when `intervalSeconds` is a positive multiple of 60 and you
omit the anchor filter. The query uses raw readings in these cases:

- Your access is limited to part of the tenant.
- The device token was reused after deletion.
- The instance has rollup reads disabled.

The rollup refreshes a **trailing 30-day window** every minute. Everything older than that was materialized
once, when the database was created, and is refreshed again by a sweep that runs hourly (and a few
minutes after a restart), one chunk of history at a time, from the oldest reading the platform keeps
(or accepts) up to that window.

A reading stamped more than 30 days back can appear in `measurementEvents` before a bucketed query
that uses the rollup includes it. The next successful sweep usually picks it up within about an
hour. Three things can delay it. A calculated-metric backfill in progress holds the rollup, and the sweep
retries every five minutes until it is free. An instance whose event-store connection pool has no
connection to spare does not run the sweep at all (the service logs that at start), so such readings
stay out of the rollup until the pool is enlarged. And a chunk that keeps failing to refresh is skipped and
retried after a growing delay; `devicechain_eventmanagement_calc_backfill_rollup_tail_windows_skipped_total{reason}`
counts those. Readings from the last 30 days may wait until the next successful refresh.
The platform rejects a reading if its timestamp is more than 366 days before receipt.
Intervals that are not whole minutes and reads with an anchor filter always use raw readings and are unaffected.

## Exploring the schema {#exploring-the-schema}

**Introspection is disabled by default.** A production deploy that sets nothing exposes no
introspection surface. If you point a GraphQL client at an endpoint and expect it to self-document,
the introspection query is rejected.

That leaves two ways to read the schema.

**The published schema files**, listed under [Download the schemas](#download-the-schemas). This is
the reliable route: it needs no running instance and no token, which matters most while you are
still evaluating DeviceChain. The files are generated from each service's schema sources on every
docs build, so they cannot drift from the schemas the services parse. You can also read the
committed sources in the repository. Every one is a `.graphql` file named for the endpoint that
serves it: `schema.graphql` for the tenant API, plus `admin_schema.graphql` and
`settings_schema.graphql` in the areas that also serve an identity-token API.

**Introspection on a development instance.** Set `DC_GRAPHQL_DEV_TOOLS=true` on the service to
enable it. Do this on a dev instance only; it is off by default deliberately. Any value that does not
parse as a boolean is treated as disabled rather than guessed. With it enabled, the usual query
works:

```graphql
query {
  __schema {
    types { name kind }
  }
}
```

Enabling dev tools also serves a **GraphiQL explorer** at `/graphiql` on each service. Through the
ingress that is `/api/<area>/graphiql`; on a port-forward straight at the pod it is `/graphiql`. The
explorer posts to the endpoint it was reached through, so it works on all three routes: ingress,
port-forward, and the console's dev proxy. Before `v0.12.0` the page loaded and then failed every
query it sent, because it pointed at a path no service serves.

## Conventions {#conventions}

- Entities are addressed by a human-readable **token** in addition to an internal id.
- List queries take a search-criteria input with pagination.
- Mutations follow a `create* / update* / delete*` naming pattern.

### How much of a record an update writes {#an-update-replaces-the-whole-record}

**Every `update*` mutation is a partial update, and there is only one contract.** Each takes a
dedicated `*UpdateRequest`, never the `create*` sibling's input, and each distinguishes three states
rather than two:

| What you send for a field | What happens to the stored value |
| --- | --- |
| Nothing — the field is absent | Left alone |
| An explicit `null` | Cleared |
| A value | Set to that value |

Individual **fields** can still deviate: a required reference that refuses to be cleared, a
write-only secret, a field that is not in the update input at all. Those are listed in
[Where the default does not hold](#where-the-default-does-not-hold). Read it before you automate
anything.

A rename is only a rename:

```graphql
# Changes the name. The description, the externalId, the metadata and the device's
# type are all left exactly as they were, because none of them is mentioned.
mutation {
  updateDevice(token: "sensor-001", request: { name: "Cold store probe" }) {
    token
    name
  }
}
```

**Send only what you mean to change.** Reading the record and posting the whole thing back is the
habit a full-replace API teaches, and it is the wrong one here. It is more work, it widens the window
in which you overwrite a concurrent edit, and on a write-only `secret` field it is actively
destructive — see [the warning below](#where-the-default-does-not-hold).

A partial update narrows concurrency conflicts without removing them. Two writers who touch
different fields no longer overwrite each other, but two who touch the same field still do.
`updateDashboard`, `updateConnector`, `updateAiProvider`, `updateNotificationPolicy`, `updateArea`,
`updateAsset`, `updateCustomer` and `updateEntityGroup` take an
optional `expectedUpdatedAt` and refuse the write when the stored timestamp has moved since you read
it. Pass the `updatedAt` you last read, or omit it for last-write-wins. The `updatedAt` a `create*`
response carries is not one to send: read the record back first, or the first guarded update may be
refused as stale although nothing changed it.

#### How an update identifies the record {#the-token-argument-names-the-record}

Most `update*` mutations identify the record by the **argument** `token: String!`.
`updateRole` also takes `scope: String!` and identifies the role by scope and token together.
`updateOauthClient` takes `clientId: String!` instead. `updateDashboardNote` takes `id: ID!`.
`updateProfile` needs no locator because it edits the signed-in identity.

The payload carries no token. On every [partial update](#which-mutations-are-partial-updates), the
input has no `token` field, so a payload token that disagrees with the argument is unrepresentable:
the schema rejects it.

Two other behaviours existed before and are gone:

- A payload token that had to agree with the argument — refused when it disagreed, read as
  "unspecified" when empty. Its last two mutations have converted.
- A payload token that named the record's new token, which is how a profile, a connector, a
  provider and a notification channel were renamed. All four now have a
  [rename mutation of their own](#renaming-a-record), and with that the last update input on the
  platform that carried a token is gone.

A payload token can no longer **blank** a record or make the mutation write to a different record.

#### Renaming a record {#renaming-a-record}

Four records used to be renamed by sending a different token inside a full-replace update payload.
Each now has a mutation of its own, where the new token can mean only one thing:

```graphql
renameDeviceProfile(token: String!, newToken: String!): DeviceProfile!
renameConnector(token: String!, newToken: String!): Connector!
renameAiProvider(token: String!, newToken: String!): AiProvider!
renameNotificationChannel(token: String!, newToken: String!): NotificationChannel!
```

All four follow one contract:

- A blank `newToken` (empty or whitespace-only) is refused, because it would leave a live record
  addressable by nothing.
- Renaming a record to the token it already has is an idempotent success that returns the
  record, so retrying after a partial failure is safe.
- A token another record of that kind already holds is refused by name, with `extensions.code` set
  to `CONFLICT`, whether the refusal comes from the lookup or from a concurrent rename that got
  there first. See [A value that must be unique](#unique-values).
- The required authority is the one the matching update takes: a rename is an edit of the record,
  not a new kind of act.

Each of these renames was always intended, because what depends on the record keys on its internal
id rather than its token. That covers a channel's delivery secret and the channel id a policy's rules
store, a connector's credential, and a provider's API key along with its tier grants and every
tenant's model assignment. A rename orphans none of them.

Two things a rename does still move; check both before you issue one:

- A rule's actions name their connector by token, so rules pointing at a renamed connector have
  to be re-pointed.
- `renameDeviceProfile` refuses a rename outright once the profile has been published or
  adopted by a device type, because from that point published rules and device rosters name it by
  token.

`updateNotificationPolicy` needed no rename mutation: nothing keys on a policy's token, so you move a
policy by creating the new one and deleting the old.

**A geofence's token is immutable.** `updateGeoFence` used to reconcile two tokens and refuse a
disagreement. Its input now carries no token, so no request can ask for a rename. The reason is
unchanged: detection rules name fences by token inside compiled expressions this service cannot
rewrite, so a rename would leave every one of them naming nothing while the mutation returned
success. If you need a fence under a different token, **create the new one first and delete the old
one after**. Doing it the other way round can forfeit position headroom you are grandfathered on and
leave the fence unrecreatable.

:::note[This changed]
Before this release, token handling on updates was neither uniform nor safe, and both failures
returned success. See [How token handling changed](#how-token-handling-changed).
:::

##### How token handling changed {#how-token-handling-changed}

Most `update*` mutations located the record by the payload token and ignored the argument
entirely. A request naming one entity in `token:` and another in `request.token` silently updated
the second and returned it. The rest honoured the argument but then wrote the payload token over the
stored one, so the payload still moved the record. An empty payload token, which `token: String!`
permits (`""` is a valid non-null String), blanked the record's token and left a live row
addressable by nothing.

A client that relied on the payload naming the record now gets an error rather than writing the
wrong row. A client that sends `token: ""` on an update now gets an error either way, where before it
destroyed the record's identity: the rename mutations refuse it, and on a partial update the schema
rejects it, because the input has no `token` field to send it in. A third set of mutations used to
*ignore* an empty token (that was the "must agree" rule); those have all converted.

### Where the default does not hold {#where-the-default-does-not-hold}

These are the field-level exceptions in the API this release serves. The last two rows describe a
kind of field and give examples rather than listing every one; each field's comment in the
[published schema](#download-the-schemas) says whether it can be cleared. A field that is not an
exception follows the three states above: absent leaves it alone, `null` clears it, a value sets it.

| Field | What omitting it does |
| --- | --- |
| `secret` on `updateNotificationChannel`, `updateConnector`, `updateAiProvider` | **Kept.** A value rotates it; `null` — or an empty string — deletes it. You cannot read a secret back, so omitting it is how you say "leave the credential alone". A notification channel whose webhook config declares `bearer` or `header` auth refuses to be left without one |
| `config` on `updateTenantTier` | **Kept.** Clearing a tier's settings re-prices every tenant at it, so it is not reachable by omission — send `null` or `{}` to clear |
| `selector` on `updateEntityGroup` | **Kept** when omitted. Unlike most partial-update fields it cannot be *cleared*: `null` is refused, because a dynamic group with no selector matches nothing and cannot be repaired. A static group is refused a selector outright |
| `definition` on `updateDashboard` | **Kept** when omitted, which is how you rename a dashboard without resending its document. Like `selector` above it cannot be *cleared*: `null` is refused, because a dashboard with no definition is not a thing. A malformed one refuses the whole update, so a rename sent with it is not applied either |
| `credentialType` on `updateProvisioningProfile` | **Not in the update input.** Provisioning can mint exactly one credential type today, so the field would only ever restate what is stored. It used to be *reset* to `ACCESS_TOKEN` by any update that omitted it |
| `activeVersion` on a device profile or an entity group | Nothing: it is not writable here at all, and moves only by publish and rollback |
| `memberType` / `membershipMode` on `updateEntityGroup` | **Not in the update input.** Both are identity, so a change is unrepresentable rather than refused |
| A tenant's [governance overrides](../concepts/governance.md) on `updateTenant` | **Kept.** Sending `null` removes the override, which means **inherit the tier and then the platform default** — never zero, and never "unlimited" |
| A field the record cannot exist without — for example `type` and `config` on `updateConnector`; `kind`, `model` and `enabled` on `updateAiProvider`; `channelType` and `enabled` on `updateNotificationChannel`; `enabled` on `updateNotificationPolicy`; `tierToken` on `updateTenant`; `redirectUris` and `scopes` on `updateOauthClient`; and the required references and fields listed under [Fields worth knowing about](#two-fields-on-converted-mutations) | **Kept** when omitted. An explicit `null` is refused rather than cleared |
| A field validated together with another — for example `endpoint` on `updateAiProvider`, and `entityGroupToken` / `entityGroupVersion` on `updateDetectionRule` | **Kept** when omitted. A `null` clears it only if the record is still valid with what the other field holds: `endpoint: null` is refused for a provider kind with no default address, and clearing one half of a rule's group scope without the other is refused |

:::danger An empty string does not mean "leave this alone"
For every write-only `secret` field, **`""` deletes the stored credential**, and the mutation returns
success. (The one exception is a notification channel whose webhook config declares `bearer` or
`header` auth: there the whole update is refused instead.) A client that fills in every field deletes a credential it never meant to touch, and a
connector whose credential is gone fails authentication on every outbound dispatch. **Leave the field
out.** See [Secrets and empty strings](#secrets-and-empty-strings).
:::

#### Secrets and empty strings {#secrets-and-empty-strings}

You cannot read a secret back, so there is nothing to re-send; the API's answer is that omitting it
keeps it. "Read the record, change one thing, send it all back" is the habit a full-replace API
teaches, and clients written against one still do it. Filling in every field means sending
`secret: ""` for a credential you never meant to touch, which deletes it.

`null` deletes the credential too. That is the platform's ordinary meaning of a null rather than an
exception: a null clears the field it names. The inversion these fields used to carry, where
null preserved and only `""` deleted, is gone.

#### Text is trimmed; credentials are not {#text-and-credentials}

A name, a description, and similar display text — a person's first or last name, an icon, a unit,
a tier's color — is stored without its leading and trailing spaces, and an empty or
whitespace-only value clears it, so it reads back as `null`. That happens on create and on update
alike, so sending back a value you read is not a change for anything stored under this rule. A
value saved with surrounding spaces by an earlier release, such as a person's name, is trimmed the
first time an update names that field. Structured text, such as `metadata`, a
channel's `config` or a dashboard `definition`, is not trimmed.

For `MQTT_BASIC`, send the password in `credentialValue`. Each new password must be **16 to 4,096 bytes**, inclusive.
Spaces count, even at either end. The server stores only a keyed digest of the exact bytes you send.
An older, shorter password keeps working until you change it.

When switching to `MQTT_BASIC`, include the password in the same request. For an existing `MQTT_BASIC`
credential, omit `credentialValue` to keep the password. An empty string or explicit `null` clears it.
Without a password, the credential cannot authenticate.

### Which mutations are partial updates {#which-mutations-are-partial-updates}

**All of them.** The conversion arrived one area at a time and is now complete. This section records
what changed in each area, because a client written against the old behaviour needs to know.

**device-management.** Every `update*` takes a dedicated `*UpdateRequest`:

`updateDeviceType` · `updateDevice` · `updateAssetType` · `updateAsset` · `updateCustomerType` ·
`updateCustomer` · `updateAreaType` · `updateArea` · `updateMetricDefinition` ·
`updateCommandDefinition` · `updateDetectionRule` · `updateGeoFence` · `updateEntityGroup` ·
`updateDeviceCredential` · `updateProvisioningProfile` · `updateEntityRelationshipType` ·
`updateDeviceProfile` · `updateIntegration` ·
`updateDeviceTrustAnchor` · `updateLocalFrame` ·
`updateMaintenanceWindow` · `updateAlarmSuppressionWindow`

**Outbound connectors and AI inference.** Each converted its one update: `updateConnector` and
`updateAiProvider`. Every rename channel those areas' payload tokens carried moved to a
[dedicated rename mutation](#renaming-a-record) rather than being dropped. Both keep an optional
`expectedUpdatedAt`. On both, `type`/`config` and `kind`/`endpoint` respectively are validated as a
pair against the values the record will hold. Naming one of a pair re-checks the stored other,
and a change that would leave the record unusable is refused at the write rather than at first use.

**notification-management.** Both `update*` mutations have converted: `updateNotificationChannel` and
`updateNotificationPolicy`. Three things about the policy are worth knowing before you send one:

- **`rules` is optional, and omitting it leaves the rule set exactly as it is** — the same rows, not
  a rebuilt copy of them. It used to be required, and every update replaced the whole rule set, so an
  edit that only changed a name destroyed and recreated every rule, and an edit that left `rules` out
  emptied the policy and returned success. Whole-replace is still available: send the list. Sending
  `null` or `[]` empties the rule set; for a list those are one request spelled two ways.
- **`deviceTypeToken` is not in the update input at all.** A non-empty value is refused at write,
  because the dispatcher skips a device-type-scoped policy, so accepting one would return success on
  a policy that delivers nothing. That left the field with no request it could accept beyond a no-op.
  It stays on the create input, where the refusal explains itself.
- **It takes an optional `expectedUpdatedAt`.** Send the `updatedAt` you last read, or the one an
  update returned, and the update is refused, with nothing written, if anyone has changed the policy
  since — its rules included. Leave it out and the last write wins, as before.

**dashboard-management.** `updateDashboard` takes a `DashboardUpdateRequest` and carries no token at
all. Its one wrinkle is `definition`: the field is nullable so it can be *omitted*, which is how you
rename a dashboard without resending its whole document, but an explicit `null` on it is
refused, because a dashboard with no definition is not a thing. It keeps its optional
`expectedUpdatedAt` precondition. An update that names no field at all writes nothing (not even
`updatedAt`), while a stale precondition on it is still refused as a stale write, with
`extensions.code` set to `STALE_WRITE`.

**user-management.** Every `update*` takes a dedicated request too:

`updateRole` · `updateTenant` · `updateTenantTier` · `updateOauthClient` · `updateProfile` ·
`updateTenantRole` · `updateIdpConnection`

**That is the whole update surface.** No `update*` mutation anywhere takes a `create*` sibling's
input, so this page no longer carries a list for you to check a mutation against. Earlier releases
did, twice: first a roster of the areas that had not converted, then a rule saying the signature was
the authority because two contracts coexisted. Both went stale when their premise expired. What
replaced them is the [three states](#an-update-replaces-the-whole-record) and the
[field-level exceptions](#where-the-default-does-not-hold), which describe the whole API.

:::caution[Check the schema for what a given input declares]
One contract does not mean every input takes every field. Some fields are absent from their
`*UpdateRequest` on purpose, and others accept a value but refuse a `null`. The
[schema you downloaded](#download-the-schemas) is the authority for the first; the
[exceptions table](#where-the-default-does-not-hold), with each field's schema comment, covers the
second. See [What an update input can express](#what-an-update-input-can-express).
:::

#### What an update input can express {#what-an-update-input-can-express}

What an update *can* express is what its `*UpdateRequest` declares. Some fields are deliberately
absent — `deviceTypeToken` on `updateNotificationPolicy`, `memberType` on `updateEntityGroup`,
`credentialType` on `updateProvisioningProfile` — because no request for them would be accepted.
Others accept a value but refuse a `null`; the
[exceptions table](#where-the-default-does-not-hold) describes them, and each one's schema comment
says so. Neither is a question about which contract the mutation is on, because there is only one.

:::note[This changed for user-management]
Four user-management updates used to write every field their input declared. See
[user-management changes](#user-management-changes) before re-running an old client, starting with
`updateTenant`.
:::

#### user-management changes {#user-management-changes}

`updateRole`, `updateTenant`, `updateTenantTier` and `updateOauthClient` used to write every field
their input declared, so a request naming only `name` blanked the rest and returned the emptied
record. Re-check `updateTenant` first: omitting a governance override used to **erase** it, so
renaming a tenant removed every ceiling an operator had set. Omitting one now leaves it alone, and
only an explicit `null` removes it.

`tierToken` on `updateTenant` became optional. Omitting it keeps the tenant at its current tier;
an explicit `null` is refused, because every tenant has a tier.

`authorities`, `redirectUris` and `scopes` became nullable lists (`[String!]`, not `[String!]!`),
so they now have an absent state:

- Omitting one leaves it alone.
- Sending a list replaces it wholesale.
- `null` and `[]` both mean "empty".

A role's authorities may be emptied, because a role that grants nothing is a thing you can
create. An OAuth client's redirect URIs and scopes may not: an empty redirect allowlist matches
nothing, so the client could never complete an authorization.

`updateProfile` now takes `request: ProfileUpdateRequest!` instead of bare `firstName` / `lastName`
arguments. It writes only the names you send. A name is trimmed like other display text, and `""`,
a whitespace-only value or `null` clears it, so it reads back as `null`.

#### Fields worth knowing about on the converted mutations {#two-fields-on-converted-mutations}

- **A required reference cannot be cleared.** `updateAsset`'s `assetTypeToken`, and its peers on
  devices, customers and areas, re-point the entity when you send one and leave it alone when you do
  not. An explicit `null` is refused, because "no type" is not a state those entities can be in.
  An unknown token is refused too, and the refusal is total: nothing is written.
- **`updateDeviceType`'s `profileToken` *can* be cleared**, because a device type with no
  [device profile](../concepts/domain-model.md) is a real thing. Under the old full-replace shape,
  omitting it while renaming a type **detached the profile**, which silently un-declared position for
  every device built on the type and returned success. Omitting it now keeps the current profile;
  `null`, or an empty token, detaches it. A detection rule's optional `entityGroupToken` can be
  cleared too, but only as a pair: send `null` for both `entityGroupToken` and `entityGroupVersion`.
  Clearing one and leaving the other set is refused, because a scope needs both.
- **A required field cannot be cleared either, even when it is not a reference.** A metric's
  `dataType`, a credential's `credentialType` and `enabled`, a rule's `definition` and `enabled`, a
  fence's `geometry`, a provisioning profile's `provisionKey`: send a value to
  change one, omit it to leave it alone, and an explicit `null` is refused. The failure this
  prevents is invisible: folding `enabled: null` to `false` would disable a credential or park a rule
  and return success, and `false` is a value you could legitimately have sent.
- **Omitting a secret now keeps it.** `credentialValue` on `updateDeviceCredential` used to be
  blanked by any update that failed to restate it, which took the device offline at its next
  connection, with a `200` on the edit that broke it. A provisioning profile's secret cannot be
  changed by an update at all: `updateProvisioningProfile` has no secret field, and
  `rotateProvisioningProfileSecret` is the only way to replace it.

`metadata` is replaced wholesale when you send it, and cleared by `null`. It is an opaque JSON string
in the schema rather than a map, so there is no per-key merge to choose between: the API has never been able to address an individual key.

## Provisioning profiles {#provisioning-profiles}

The provisioning-profile operations belong to [device self-registration](../guides/device-self-registration.md). The mutations need `device:write` and the queries `device:read`; a caller whose membership is scoped to a customer is refused on all of them.

| Operation | What it does |
| --- | --- |
| `createProvisioningProfile` | Creates a profile and returns `{ profile, issuedSecret }`. For a secret profile the server generates the secret (43 characters, 256 bits) and this response is the only place it appears: the platform stores a digest. The request has no `provisionSecret`. A certificate profile, which names a trust anchor, has no secret, and `issuedSecret` is `null`. `maxDevices` (at least 1, or omitted for no cap) bounds how many devices the profile registers. |
| `rotateProvisioningProfileSecret(token)` | Replaces the secret and returns the new one once. The old secret stops working at once, with no overlap. Registered devices are unaffected. It is also what brings a profile created before the server generated secrets into service. A certificate profile has no secret, so rotating one is refused. |
| `updateProvisioningProfile` | A partial update. It has no secret field. `maxDevices` can be set, or cleared with `null`. |
| `revokeProvisionedDevices(profileToken)` | Disables every credential the profile issued, ends those devices' live sessions, and returns how many it disabled. |
| `resetDeviceProvisioning(deviceToken)` | Deletes the credentials self-registration issued to a device and ends its sessions. The device keeps its earmark, so it can register again. |
| `deleteProvisioningProfile(token)` | Refused (`REFERENCE_VIOLATION`) while any device holds a credential the profile issued, revoked ones included. |

On the types, `ProvisioningProfile` gains `maxDevices`, `provisionedDeviceCount` and `secretIssued` (false until the server has generated the secret, which is when the profile is **Rotate required**; a certificate profile has no secret, so it is always false). A device gains `expectedProvisioningProfile`, its earmark, and a credential gains `provisioningProfile`. `createDevice` and `importDevices` take `provisioningProfileToken` to earmark a device, and `DeviceSearchCriteria` takes `provisioningProfile` and `expectedProvisioningProfile`. The endpoint itself is plain HTTP and described in the [device protocol reference](./device-protocol.md#self-registration).

## Inbound integrations {#integrations}

The integration operations belong to [inbound integrations](../guides/inbound-integrations.md). The mutations need `device:write` and the queries `device:read`; a caller whose membership is scoped to a customer is refused on all of them.

| Operation | What it does |
| --- | --- |
| `createIntegration` | Creates an integration and returns `{ integration, issuedToken }`. The server generates the bearer token (43 characters, 256 bits) and this response is the only place it appears: the platform stores a keyed digest. The request has no token field of its own for the secret. Refused (`LIMIT_EXCEEDED`) when the tenant already holds as many integrations as its tier allows. |
| `rotateIntegrationToken(token)` | Replaces the bearer token and returns the new one once. The old token stops working at once, with no overlap. |
| `updateIntegration(token, request)` | A partial update. Neither the token nor the `type` can be changed. `deviceTypeTokens` replaces the scope and needs at least one type; `generic` is refused for the network-server types. |
| `deleteIntegration(token)` | Deletes the integration and returns whether there was one. Aliases on devices stay. A device type that an integration scopes cannot be deleted (`REFERENCE_VIOLATION`). |
| `integration(token)`, `integrations(criteria)` | Read one integration, or search by `type`, `enabled` or scoped `deviceType`. The bearer token is never returned. |
| `unregisteredIntegrationDevices(criteria)` | The identifiers an integration received that no device in its scope carries, most recently seen first. |
| `clearUnregisteredIntegrationDevices(integration)` | Empties that list and returns how many rows it removed. |

On the types, `Integration` carries `undecodedCount`, `lastUndecodedAt`, `lastUndecodedSample` and `lastAuthFailureAt`. A device gains `aliases`, a list of `{scheme, value}`, and `DeviceCreateRequest`, `DeviceUpdateRequest` and the `importDevices` rows take `aliases`. On an update the list replaces the device's aliases, and `null` or an empty list removes them. `DeviceSearchCriteria` takes `alias`. A value is normalized by its scheme when it is written, so a DevEUI is stored in upper case, and a malformed one is refused with `INVALID_VALUE`.

`integrationAuth`, `resolveIntegrationDevice`, `recordIntegrationUndecoded` and `recordIntegrationAuthFailure` are for the ingest service. They require a service token with `device:read` and reject a user's access token.

## Input validation {#input-validation}

**An input field the schema does not define is rejected.** Sending an undeclared field fails the
whole request with an error that names the offending field and suggests the declared field you
probably meant:

```json
{
  "errors": [{
    "message": "Variable \"request\" has invalid value.\nField \"deviceProfileToken\" is not defined by type \"DeviceTypeCreateRequest\". Did you mean \"profileToken\"?"
  }]
}
```

This holds whether the value is written as a literal in the query or supplied through a variable.

It matters more than a typo check. A silently discarded field is indistinguishable from one that was
applied: the mutation returns success, and you get a partially configured entity with nothing to
indicate a value went missing. Rejecting it is what makes a success response mean the whole input
was understood.

### What a token may contain {#what-a-token-may-contain}

Every entity token, and every tenant id, must match:

```
^[A-Za-z0-9][A-Za-z0-9_-]*$
```

That is letters (either case), digits, hyphens and underscores, starting with a letter or a digit,
and at most 128 characters. Anything else is refused at write, on create *and* on update, before
anything is stored.

This is a security rule rather than a house style, which is why it is this narrow. A token is
spliced into infrastructure namespaces: a tenant id becomes a segment of a NATS subject recovered by
splitting on `.`, and a device token becomes a segment of an MQTT topic. A `.` shifts subject
segments, and `*`, `>`, `+` and `#` inject wildcards that match **across tenants**. Uppercase is
allowed deliberately, because machine-supplied identifiers like device serials and VINs are usually
uppercase.

The identifiers integrators reach for first are the ones this rejects: `sensor.001`, a MAC address
`AA:BB:CC:DD:EE:FF`, `plant/line-2`, anything with a space. **Put those in `externalId` instead.** It
is opaque, has no format constraints, and is unique within a tenant when present. Give the entity a
token you choose and keep the device's own identifier alongside it.

The console mints tokens for you from a per-entity-type template, so this rarely comes up there. It
bites first on the API and in scripted provisioning.

### A value that must be unique {#unique-values}

Some values must be unique: a token within its tenant, a device's `externalId`, a command key
within a profile, an identity's email, one membership per identity and tenant. A create, update or
rename that would repeat one is refused, and the error carries `extensions.code` set to `CONFLICT`:

```json
{
  "errors": [{
    "message": "the request conflicts with an existing record: a value that must be unique is already in use",
    "path": ["createDeviceType"],
    "extensions": { "code": "CONFLICT" }
  }]
}
```

Branch on the code, not on the message. Where the service has more to say, the message is its own
sentence instead, for example a rename onto a token already in use, and the code is the same. The
database's own wording for the collision is replaced by the sentence above, so the message does not
name a database index or column. A service's own sentence may repeat the token you sent.

`CONFLICT` often means the write collided with a value that must be unique. That is usually a value you
sent, but it can be one the server assigns during the write, such as the next version number when
two publishes of the same record run at once. A retry can succeed in that case. The code alone does
not prove that the record you asked for already exists. If the only unique value involved is yours,
such as the token of a tenant you are creating, a collision means that value is taken.
You also get `CONFLICT` if you reuse a snapshot token for a different group or requested version.

Some refusals look similar and do not carry `CONFLICT`:

- A save refused because the record changed since you read it ("modified by another writer; reload
  and try again") is a stale write, not a duplicate.
- A deleted tenant's token is permanently retired. The current service refuses a create at that
  token with `TENANT_DELETED`. An exact duplicate of a live tenant still returns `CONFLICT`.
- Creating a command with a token already in use is not refused at all: you get the original
  command back. See [Issue a command](../guides/sending-commands.md#issue-it).
- Deleting a record that other records still refer to carries `REFERENCE_VIOLATION`. See
  [A reference or a value that is refused](#reference-and-invalid-values).

A write of a device's attributes that finds one of them held by another write, and keeps finding it after five short retries, is refused with `errors[*].extensions.code` set to `ATTRIBUTE_WRITE_BUSY`. It can come from `setEntityAttribute`, `deleteEntityAttribute`, `restoreDeviceConfiguration` and `copyDeviceConfiguration`. Nothing was written, and the request is safe to retry. It is most likely while an upgrade is rolling out, when a pod that has not been upgraded yet may be writing the same attribute.

An update whose precondition, such as `expectedUpdatedAt`, no longer matches the record because someone changed it after you read it is refused with `errors[*].extensions.code` set to `STALE_WRITE`. Every service answers a stale write this way: connectors, dashboards, AI providers, notification policies, customer types, entity groups, roles and alarms alike. Nothing is written, and the message is the same as before the code existed: `<record> was modified by another writer; reload and try again`, such as `dashboard was modified by another writer; reload and try again`. `CONFLICT` can indicate a uniqueness collision. It is never used for a stale write. Classify by code rather than message text; `isStaleWrite(err)` in `@devicechain/client` does that, and falls back to the message for an older server. The console recognizes the code wherever it saves with a precondition.

### A reference or a value that is refused {#reference-and-invalid-values}

Two other refusals are answered the same way, each with its own code.

`REFERENCE_VIOLATION` means the write was refused because of how records refer to each other.
Deleting a record that other records still refer to is refused this way: for example a device
profile a device type still uses, a device type its devices still use, a tenant tier that tenants
are still at, a tenant that still has memberships, an AI provider that is still granted, or a
notification channel a policy rule still names. The message is the service's own sentence, which
says what still refers to the record and may repeat the token you sent:

    entity is still referenced and cannot be deleted: 1 device type(s) reference device profile "rover"

Remove or reassign what still refers to the record, then try again.

When the database refuses the write rather than the service's own check, the message is:

    the request refers to a record that does not exist, or removes one that other records still refer to

That can happen when the records change between the check and the write, for example when a record
your write refers to is deleted while the write runs. Reload and try again: you then get the
service's own answer, or the write succeeds. If the same request keeps getting this answer,
something you cannot see through the API still refers to the record. Report it with the time of
the request; the server logs which reference refused it.

A write that names a record that does not exist is normally refused by the service's own lookup
before the write, with [`NOT_FOUND`](#not-found) rather than with this code. It carries
`REFERENCE_VIOLATION` only when that record was removed while the write ran.

`INVALID_VALUE` means a value in the request is one the record does not allow, and the service did
not catch it before the write. The message is:

    the request contains a value this record does not allow

Change the value. Sending the same request again normally gives the same answer.

In both cases the database's own wording is replaced, so these two sentences name no table, column
or constraint and repeat none of the values you sent. Neither code is `CONFLICT`, so code that
treats `CONFLICT` as "the record already exists" does not treat them as success. A refusal that
involves both a value that must be unique and one of these carries `REFERENCE_VIOLATION` or
`INVALID_VALUE`, never `CONFLICT`, and its message uses that code's sentence in place of the one for
a value already in use.

### A record that does not exist {#not-found}

An operation refused because the record it names does not exist, or does not exist in your tenant,
carries `extensions.code` set to `NOT_FOUND`:

```json
{
  "errors": [{
    "message": "record not found",
    "path": ["cancelCommandBatch"],
    "extensions": { "code": "NOT_FOUND" }
  }]
}
```

Branch on the code, not on the message, which a service may prefix with what it was doing. A few
operations answer a missing record with a code of their own that says what is missing, such as
`ARTIFACT_NOT_FOUND`, and those keep their own code.

### An operation you may not perform {#forbidden}

An operation refused because you may not perform it carries `extensions.code` set to `FORBIDDEN`.
Your token is valid, but it does not hold the authority the operation requires:

```json
{
  "errors": [{
    "message": "forbidden: missing required authority",
    "path": ["deleteDevice"],
    "extensions": { "code": "FORBIDDEN" }
  }]
}
```

A request without a valid token is answered differently. An invalid or expired token is refused
with HTTP 401 before any operation runs. With no token, the admin and settings endpoints also return
HTTP 401. On a tenant endpoint, an operation that needs a token can fail with a message starting
`unauthenticated` and no code.

A refusal takes precedence over every other answer to the same operation. If you may not perform
an operation, you get `FORBIDDEN` even when the record it names does not exist, so the answer never
tells you whether the record is there. Some refusals add `extensions.reason` to say why. Branch on
`code`, and treat `reason` as detail: a `FORBIDDEN` without a reason is still a refusal.

### When your access is limited to some customers {#limited-access}

A tenant member's access can be limited to some of the tenant's customers. A device belongs to a
customer through a tracked relationship to it, such as the built-in `assigned` relationship that
`claimDevice` writes when you name no `relationshipType`. The table shows what a member with
limited access can see and do:

| Operation | What a member with limited access sees |
| --- | --- |
| `devices`, `devicesById`, `devicesByToken`, `devicesByExternalId` | The devices the customers own now. A device moved to another customer leaves the list at once. For `devices`, using `provisioningProfile`, `expectedProvisioningProfile` or `alias` as a filter returns `FORBIDDEN` with reason `SCOPE_UNSUPPORTED`. |
| `customers`, `customersById`, `customersByToken` | Only the member's own customer records. |
| `alarms`, `alarmsById`, `alarmsByToken`, `alarmStream` | Alarms raised while the device belonged to one of the customers. |
| `acknowledgeAlarm`, `acknowledgeAlarms`, `clearAlarm` | The same alarms. |
| `alarmDispositions` | The labels of alarm cycles raised while the device belonged to one of the customers. `setAlarmDisposition` is refused: labels are the tenant's ground truth for its rules. |
| `events`, `measurementEvents`, `locationEvents`, `alertEvents`, `bucketedMeasurements`, `measurementStream` | Events recorded while the device belonged to one of the customers. A customer keeps the history from the time it owned a device, and does not see the history from before. |
| `deviceStates`, `deviceStatesByDeviceToken`, `deviceStatesByExternalId`, `latestMeasurements`, `droppedMeasurements`, `latestLocation`, `latestLocations` | The live state, latest readings and last-known position of the devices the customers own now. When a device moves to another customer, its live state moves with it, without waiting for the device to report again. `latestLocation` and `latestLocations` also require `location:read`, which the read-only baseline does not include. |
| Areas and assets | With `device:read`, you can see the areas that contain devices you can read and the assets those devices are assigned to. |
| Device types, device profiles and their versions, metric and command definitions, customer types | Everything, because this is configuration. These can be read but not changed. |

A record the member cannot see is answered exactly as one that does not exist: it is left out of a
list, or the operation answers `NOT_FOUND`. A `measurementStream` subscription for a device outside
the member's customers is accepted and delivers nothing. An operation that does not support limited access answers `FORBIDDEN`
with `extensions.reason` set to `SCOPE_UNSUPPORTED`.

`measurementStream(deviceTokens: [String!], name: String)` accepts up to 1000 device tokens on one subscription; duplicates are ignored. The list must not be empty and cannot be combined with `deviceToken`. Omit both device arguments to stream all devices. The same access-scope and name filters apply to every reading.

An event recorded while the device belonged to no customer is not visible to a member with
limited access. Neither is an alarm raised before this release: alarms record their customers only
from this release on. A device's live state from before this release becomes visible when the
device next reports or changes owner. An alarm keeps the customers it was raised with, so a customer
that sells a device keeps seeing the alarms raised while it owned it, including one that is still
active.

Because these records name a customer by its token, a deleted customer's token is retired: no other
customer in the tenant can take it, or the new customer's members would see the deleted customer's
alarms, commands, update assignments, shared dashboards and event history as their own.
`createCustomer` at a retired token answers `INVALID_VALUE`, and the message says the token is
retired. Choose another token. A token is freed only when the whole tenant is deleted. A customer
that still exists at the token answers `CONFLICT`, as before.

### When your access is limited to a group {#limited-to-a-group}

A member's access can also be limited to an entity group, or to groups and customers together. The
group must be an access scope: a published dynamic group of devices that someone with
`device:write` has made one with `setEntityGroupAccessScope`. A tenant can have at most 32. A group
that is not an access scope gives a member limited to it nothing.

A member limited to a group sees the devices in the group at its active version, and only while
they are in it. Membership follows the devices' shared attributes, so a device whose attributes
move it into the group appears without anyone editing the member, and a device moved out
disappears. Publishing a new version of the group, or rolling it back, changes the set in the same
way. The operations in the table above answer for a group as they do for a customer: events,
alarms, commands and update assignments recorded while the device was in the group stay visible,
and the live state follows the device. `entityGroupsByToken` answers with the member's own groups,
and no others, so a client can name what the member is limited to; a group's `members` and
`versions` are refused to them.

A dashboard can be shared with an access-scope group as it is with a customer: `shareDashboard`
takes `{ kind: GROUP, token: "..." }` beside customers, and a member limited to the group then lists
and opens it. Every group named must exist in the tenant and be an access scope. One that does not
exist, and one that exists but is not an access scope, both answer `NOT_FOUND` with the same message,
and nothing is changed. A share with a group that later stops being an access scope is kept.

A deleted group's token is retired as a customer's is, because a member's access and these records
name the group by its token. `createEntityGroup` at a retired token answers `INVALID_VALUE`.

### Creating tenants {#creating-tenants}

On the instance admin API, omit `createTenant.request.token` or pass null to generate a UUIDv4.
Each such request can create a separate tenant. If your client may retry, generate and save its
own UUID before the first request, then resend that same value. An exact live duplicate returns
`CONFLICT`. A different capitalization of a live ID returns `TENANT_TOKEN_CASE_MISMATCH`. A retired ID returns
`TENANT_DELETED`. Use an explicit ID while older API pods are still serving requests.

### Refusals when administering a tenant {#tenant-administration-refusals}

A tenant's own administrators manage its members, invitations and roles through user-management's
tenant API (`inviteMember`, `setMemberRoles`, `setMemberScope`, `setMemberAccess`, `setMemberEnabled`, `removeMember`,
`createTenantRole`, `updateTenantRole`, `deleteTenantRole` and the rest). Those operations refuse
with codes of their own, so a client can tell the reason without reading the message:

| `extensions.code` | Meaning |
| --- | --- |
| `ESCALATION` | The change would grant an authority you do not hold yourself: a role you define or assign may carry only authorities you hold, a tenant role may carry only tenant authorities, and you cannot change a member who holds something you do not. |
| `SELF_MODIFICATION` | The change is to your own membership. Nobody changes their own roles, scope or status, or removes themselves, through this API. |
| `LAST_ADMIN` | The change would leave the tenant with no enabled member who sees the whole tenant and can manage members. |
| `MANAGED_BY_IDP` | The membership is managed by the tenant's identity provider and can only change there. |
| `READ_ONLY` | The role belongs to the instance operator. It can be assigned in your tenant but not changed by it. |
| `INVALID_INVITATION` | The invitation code cannot be used. One code covers every reason (unknown, expired, revoked, already used, or presented by someone it was not issued to), so a code cannot be probed for which. |

A member whose access is limited to some of the tenant's customers is refused all of these with
`FORBIDDEN` and the reason `SCOPE_UNSUPPORTED`. Asking about a member of another tenant answers
`NOT_FOUND`, exactly as for an address with no account.

A change to a member, including taking something away (narrowing their scope, removing an
authority, disabling or removing them), takes effect at the member's next token refresh.
By default this takes up to 15 minutes. For access limited to customers or groups, it takes at most
5 minutes, or less if the instance sets a shorter lifetime.
Every refresh reads the membership as it is now,
so the next access token carries the narrower grant, and a disabled or removed member's refresh for
your tenant is refused. An access token already issued keeps working until it expires. The member's
sessions in other tenants are not affected.

## Signing in with two-factor authentication {#two-factor-sign-in}

An account that has [two-factor authentication](../guides/two-factor-authentication.md) does not get a token from `login`. When the password is right, `login` fails with the error code `MFA_CHALLENGE`, which carries a challenge in `extensions`, and nothing is issued until the client sends a code to `verifyMfa`. **A client that only handles a successful `login` now fails for these accounts**, with an error, and never receives a token it should not have.

```json
{
  "errors": [{
    "message": "a second factor is required to finish signing in; send the challenge and a code to verifyMfa",
    "path": ["login"],
    "extensions": {
      "code": "MFA_CHALLENGE",
      "challenge": "...",
      "expiresAt": "2026-10-27T12:05:00Z",
      "methods": ["TOTP", "RECOVERY_CODE"]
    }
  }],
  "data": null
}
```

```graphql
mutation Verify($challenge: String!, $code: String!) {
  verifyMfa(challenge: $challenge, code: $code) {
    identityToken
    memberships { tenant }
  }
}
```

`verifyMfa` returns what `login` returns, and the client carries on with `selectTenant` as before. `code` is the six-digit app code or a recovery code (`ABCD-EFGH-JKMN-PQRS`, in any case, with or without the hyphens). A challenge lasts five minutes, takes five attempts and signs in once.

**In-session step-up.** When an agent approval or policy loosening returns `STEP_UP_REQUIRED`, send your own tenant access token in `Authorization: Bearer ...` and your console refresh token with a fresh authenticator code:

```graphql
mutation StepUp($refreshToken: String!, $code: String!) {
  stepUp(refreshToken: $refreshToken, code: $code) {
    accessToken
    refreshToken
    expiresAt
  }
}
```

`stepUp` returns the same `AuthToken` pair as `refresh`. Store both replacement tokens, then retry the action. It keeps the session id and epoch and advances `mfa_time`; an ordinary refresh does not renew factor freshness. The refresh token must belong to the same username and tenant as the access token. Agent-origin, service, identity and refresh tokens cannot authorize this operation, and OAuth refresh tokens cannot name the session. Ended sessions and rotated session epochs are refused.

Only TOTP codes are accepted: recovery codes are refused **without being evaluated or consumed**. Wrong, replayed and locked codes all return `invalid code` and share sign-in's factor lockout; a wrong code leaves the refresh token usable. One verification is allowed per request. Single sign-on sessions return `STEP_UP_SSO`; accounts without a factor return `MFA_NOT_ENROLLED`. The console's approval dialog verifies without signing out and tells you to retry; sign-in again is offered only when the mutation is unavailable, including older servers, network/store outages, single sign-on and missing enrollment.

The operations are on the user-management endpoint. `mfaStatus`, `beginTotpEnrollment`, `confirmTotpEnrollment`, `regenerateRecoveryCodes` and `disableTotp` take the identity token as an argument (not in an `Authorization` header), not a tenant token. `verifyMfa` takes no token. The tenant-plane `setTenantMfaRequired` takes the tenant access token and needs `member:write` and an unscoped caller. `resetIdentityMfa` and the admin API's `setTenantMfaRequired` are on the admin API and need `user:write`:

| Operation | What it does |
|---|---|
| `mfaStatus` | Whether the factor is on, when it was set up and how many recovery codes are left. |
| `beginTotpEnrollment` | Starts setup: returns the `otpauth://` URI and the key. Needs the password. |
| `confirmTotpEnrollment` | Proves the app holds the key, turns the factor on, returns ten recovery codes **once** and a fresh sign-in (`auth`). Turning it on ends every session the account has, the caller's included: the identity token passed in stops working, so carry on with the returned `auth`. |
| `regenerateRecoveryCodes` | Replaces the codes. Needs the password and a code. |
| `disableTotp` | Turns the factor off and ends every session, the caller's included. Needs the password and a code. |
| `setTenantMfaRequired` | Requires the factor of a tenant's password sign-ins. On the tenant plane it needs `member:write` and cannot go below the tier's floor. On the admin API it names the tenant. |
| `resetIdentityMfa` | Admin API. Removes an identity's factor. Asks for `newPassword` while wrong codes are outstanding. |

`Membership.mfaRequired` and the member list's `mfaEnabled` tell a client what to expect. A sign-in into a tenant that requires the factor is refused with one of the error codes below.

### The error codes {#two-factor-error-codes}

The set is closed. A wrong code, a replayed code and a code refused because of a lock are all the same answer, "invalid code", with no code of their own, so the answer is no oracle.

| `extensions.code` | Where | Meaning |
|---|---|---|
| `MFA_CHALLENGE` | `login` | The password was right and a code is needed. The challenge is in `extensions`. |
| `MFA_CHALLENGE_EXPIRED` | `verifyMfa` | The challenge is unknown, expired, used up, or outdated by a password change. Sign in again. |
| `MFA_REQUIRED` | `selectTenant`, refresh | The tenant requires a second factor, this sign-in did not use one, and the account has one. Sign in again and enter the code. |
| `MFA_ENROLLMENT_REQUIRED` | `selectTenant`, refresh | The same, and the account has none. Set it up first with `beginTotpEnrollment`. |
| `MFA_ALREADY_ENROLLED` | `beginTotpEnrollment` | A factor is already on. Turn it off first. |
| `MFA_NOT_ENROLLED` | `regenerateRecoveryCodes`, `disableTotp` | There is no factor. |
| `MFA_RESET_NEEDS_PASSWORD` | `resetIdentityMfa` (admin API) | The account has outstanding wrong codes; send `newPassword` with the reset. |

The error for too many attempts carries no code, like the sign-in [backoff](#sign-in-backoff). `verifyMfa`, `beginTotpEnrollment`, `confirmTotpEnrollment`, `regenerateRecoveryCodes` and `disableTotp` each spend one of the request's [credential checks](#credential-checks-per-request), the password and the code together counting as one. `mfaStatus`, `setTenantMfaRequired` and `resetIdentityMfa` spend none. The C# SDK reports the challenge as `MfaRequiredException`; see [Two-factor authentication](../guides/two-factor-authentication.md#csharp).

## Request limits {#request-limits}

Every GraphQL endpoint refuses a request that is too large or does too much, before any of it runs.
The exceptions are the execution-time limit, which cancels work already running when the deadline passes, and
the limit on credential checks, which applies while the request runs (see
[Credential checks per request](#credential-checks-per-request)).

The limits are the same for every service, and you can change each one per service with the
environment variable shown. A value that is missing, not a number, or below 1 falls back to the
default: none of them can be switched off.

| Limit | Default | Variable | What is refused |
| --- | --- | --- | --- |
| Request body | 4 MiB | `DC_GRAPHQL_MAX_BODY_BYTES` | The whole HTTP body, including variables. Answered with HTTP 400. |
| Execution time | 60 seconds | `DC_GRAPHQL_EXEC_TIMEOUT` (whole seconds) | A query or mutation still running at the deadline is cancelled, and the database statement in flight with it; the response carries an error. Does not apply to subscriptions. A client must also deliver the request body within 30 seconds. |
| Query length | 100,000 bytes | `DC_GRAPHQL_MAX_QUERY_LENGTH` | The query string itself. |
| Nesting depth | 15 | `DC_GRAPHQL_MAX_DEPTH` | Selections nested deeper than this. |
| Root fields per query | 20 | `DC_GRAPHQL_MAX_QUERY_ROOT_FIELDS` | A query operation selecting more top-level fields than this. |
| Root fields per mutation | 5 | `DC_GRAPHQL_MAX_MUTATION_ROOT_FIELDS` | A mutation operation selecting more top-level fields than this. |
| Query cost | 100,000 | `DC_GRAPHQL_MAX_QUERY_COST` | An operation whose cost is above this (see [Query cost](#query-cost)). |
| Names for one field | 20 | `DC_GRAPHQL_MAX_FIELD_ALIASES` | An operation that selects one field under more names (aliases) than this at any one level. |
| Credential checks per request | 1 | `DC_GRAPHQL_MAX_CREDENTIAL_CHECKS` | Password checks in one request beyond this number (see [below](#credential-checks-per-request)). |

Apart from the body limit, the execution-time limit and the credential-check limit, a refused request gets HTTP 200 with a
single entry in `errors`, no `data`, and nothing executed. A request cancelled at the execution-time deadline had already started, so the response carries an error for the work that was cut off. The credential-check limit refuses only
the checks over it, each with its own error, and the rest of the request still runs. A root-field
refusal carries `extensions.code` set to `TOO_MANY_ROOT_FIELDS`:

```json
{
  "errors": [{
    "message": "mutation (anonymous) selects 6 root fields; the maximum is 5",
    "extensions": { "code": "TOO_MANY_ROOT_FIELDS" }
  }]
}
```

**Root fields are counted by response key:**

- Every alias counts as a field of its own.
- Fields reached through a fragment count as if they were written out.
- Repeating the same key is one field.
- `@skip` and `@include` are not evaluated, so a conditional field counts whether or not it runs.
- Every operation in the document is counted, not only the one `operationName` selects.
- The rule applies over WebSocket as well as HTTP.

The mutation limit is the tight one because mutation fields run one after another. Without it, a
single request could carry hundreds of aliased copies of an expensive mutation. The console, the
dashboard app, the SDKs, `dcctl` and the MCP server send one mutation field per request and at most
two query fields. The root-field limits count top-level fields only; work below the top level is
bounded by the query cost.

### Query cost {#query-cost}

Before it runs, every operation, subscriptions included, is given a cost. It is refused when the
cost is above `DC_GRAPHQL_MAX_QUERY_COST` (100,000 by default):

- Every selected field costs 1.
- Everything selected under a field that returns a page of results costs as many times over as the
  page holds. The page size is the one the request names, in the query or in its variables. A page
  size that is left out counts as the default the schema declares for it, or as 1,000 when it
  declares none. A page size that is not a positive number, or is above
  1,000, counts as 1,000.
- Everything selected under a lookup that takes a list, such as a list of tokens, costs as many
  times over as the list is long.
- The operation is costed as it runs. Fields reached through a fragment count as if they were
  written out, a selection that `@skip` or `@include` leaves out costs nothing, and fields that run
  as one field (the same name, alias and arguments, written twice or reached through several
  fragments) count once.

For example, a page of 100 devices with 5 fields each costs about 600. The costliest document the
console, the dashboard app, the SDKs, `dcctl` and the MCP server send costs about 72,000 at the
largest page size it can ask for.

A refusal carries `extensions.code` set to `QUERY_TOO_COSTLY`. An operation that selects one field
under more than `DC_GRAPHQL_MAX_FIELD_ALIASES` names (20 by default) at any one level is refused
with `TOO_MANY_ALIASES`. To fit under the cost limit, ask for smaller pages or fewer nested fields.
Each service counts the requests these limits and the root-field limits refuse in the
`devicechain_graphql_work_refused_total` metric, labeled `limit="root_fields"`, `"cost"` or
`"aliases"`.

### Size bounds on lists, inputs and aggregations {#size-bounds}

Separately from the request-shape limits above, some reads and inputs have a size bound. Except
for version-history paging and the error codes noted below, exceeding a bound is refused with
`extensions.code` set to `LIMIT_EXCEEDED`; narrow the request and send it again. Version-history
reads default to 1,000 results and clamp larger limits to 1,000. Sizes are counted in bytes, not
characters.

| Bound | Limit | Applies to |
| --- | --- | --- |
| Audit actor filter | 256 B | `actor` in `AuditEventSearchCriteria` (tenant plane) and `AdminAuditEventSearchCriteria` (admin plane). |
| Dashboard name search text | 256 B | `DashboardSearchCriteria.name` on `dashboards`, measured in UTF-8 bytes before any trimming. |
| Attribute key | 128 B | `setEntityAttribute` `attrKey`. |
| Attribute value | 64 KiB | `setEntityAttribute` `value`, whatever its declared type. |
| Rule definition | 256 KiB | `definition` of a detection rule, on create and update. |
| Rule authoring graph | 256 KiB | `authoringGraph` of a detection rule, on create and update. |
| Rules per validation | 1,000 | `validateDetectionRules` `rules`. Publishing a device profile with more than 1,000 enabled detection rules is refused the same way. |
| Version history | 1,000 per call | `deviceProfileVersions`, `entityGroupVersions`, `assetTypeVersions`: newest first. An omitted `limit` defaults to 1,000; a larger value is clamped to 1,000. Page with `offset` (default 0). A `limit` below 1 or a negative `offset` is refused with `INVALID_VALUE`. |
| Buckets per aggregation | 10,000 | `bucketedMeasurements`: the range divided by `intervalSeconds`, rounded up. |
| Rows per aggregation | 50,000 | `bucketedMeasurements`: the buckets multiplied by the measurement names returned. With a `name` filter that is one name; without one it is every distinct measurement name that matches the read's filters. |
| Keys per lookup | 1,000 | A list of tokens, external ids or alarm tokens passed to a `…ByToken`, `…ByExternalId` or similar batch query (device states, latest locations, commands, command batches, notification channels, policies and states). |
| JSON input size | 64 KiB | Each metadata, properties, configuration, payload or recipients value sent as JSON. Command payloads and metadata are refused with `PAYLOAD_TOO_LARGE` / `METADATA_TOO_LARGE` (see [Sending commands](../guides/sending-commands.md)). |
| Calculated-metric backfill statuses | 5 entries | `calculatedMetricBackfills` `statuses`, counting duplicates. Longer lists are refused before any query; accepted lists are de-duplicated. |
| Recipients per notification rule | 100 | The `recipients` list of a notification policy rule. |
| Rules per notification policy | 100 | One supplied `rules` list when creating or updating a policy. Updates that omit `rules` preserve the stored rule set. |
| OAuth client redirect URIs | 16 entries, 2,048 B each | `redirectUris` on `createOauthClient` and `updateOauthClient`. |
| OAuth client scopes | 16 entries, 64 B each | `scopes` on `createOauthClient` and `updateOauthClient`. |
| Tenant tiers | 100 tiers, 128 B per token | The tier catalog (`createTenantTier` refuses a 101st tier) and `orderedTokens` on `reorderTenantTiers`, which must name every tier. |
| Admin role and authority lists | 100 entries | `authorities` on `createRole` and `updateRole`; `systemRoles` on `createIdentity`; `roleTokens` on `setSystemRoles`, `addMembership` and `setMembershipRoles`. |
| Password | 72 B | `password` on `createIdentity` and `setPassword`: longer passwords are refused rather than silently truncated. |

`bucketedMeasurements` also requires `startTime`; `endTime` defaults to the current time.

A command key is limited to 128 bytes by the token grammar, which is also the longest command name
that can be enqueued.

### GraphQL syntax only {#graphql-syntax-only}

**Documents must use GraphQL's own syntax.** A document containing any of the following is refused
with a syntax error, and nothing runs:

- A `//` or `/* */` comment. Use `#` for comments.
- A backquoted string, or a single-quoted character.
- A block string whose closing `"""` directly follows a backslash (the `\"""` escape). That escape is
  valid GraphQL, but the server has never read it as the specification defines it, so send such text
  in a variable instead.
- A string directly followed by a quote, such as `"x""y"`. GraphQL reads it as two adjacent strings,
  and the server used to read it as the start of a block string. Only `"""` opens a block string.

The same rule applies over WebSocket, where a subscription the server cannot read gets the syntax
error rather than the [subscriptions-only message](#subscriptions-over-websocket).

### Count ceilings on device-management {#device-management-count-ceilings}

Two collections are read whole, so each has a ceiling on how many members it can hold. A write that
would take a collection past its ceiling is refused with `extensions.code` set to `LIMIT_EXCEEDED`,
and nothing is stored. Reads are never truncated: an owner already over a ceiling keeps every row
and every read returns all of them. Deleting rows makes room again.

| Ceiling | Limit | Applies to |
| --- | --- | --- |
| Tracked relationships per device | 256 | Relationships of a tracked relationship type whose source is one device, on `createEntityRelationship`, `createEntityRelationships` and `claimDevice`, and on `updateEntityRelationshipType` when it sets `tracked` to true and that would put any device over the ceiling. One `createEntityRelationships` call carries at most 1,000 relationships. Event resolution reads all of a device's tracked relationships for every event. |
| Definitions per device profile | 1,000 per kind | Metric definitions, command definitions and detection rules, each counted on its own, on `createMetricDefinition`, `createCommandDefinition` and `createDetectionRule`. |

The service exports `devicechain_devicemanagement_tracked_relationships_per_device` (observed each
time a device's tracked set is loaded from the database) and `devicechain_devicemanagement_profile_children`
(labelled by `kind`: `metric`, `command` or `rule`) as histograms of the sizes it reads, so you can
see how close real data comes to a ceiling.

### Credential checks per request {#credential-checks-per-request}

One request can have only a limited number of passwords checked, however it is written: one by
default. The `login` fields up to that number are evaluated as usual. Any further `login` in the same
request, such as another alias, is not evaluated: the password is not checked, nothing is looked up,
and nothing is recorded in the audit log. It gets its own error instead of a verdict on the password,
and the other fields in the request still return their data:

```json
{
  "errors": [{
    "message": "this request has already made its credential checks; send one sign-in per request",
    "path": ["a2"],
    "extensions": { "code": "TOO_MANY_CREDENTIAL_CHECKS" }
  }]
}
```

This does not depend on how the document is written, so it still holds for a document that gets past
the root-field limit. The refusal happens before the email address is looked at, so it is the same
whether or not an account exists. Every client DeviceChain ships sends one sign-in per request, so
none of them is affected.

`DC_GRAPHQL_MAX_CREDENTIAL_CHECKS` raises the number per service; like the other limits, it cannot
be switched off. Refusals are counted on `devicechain_usermanagement_credential_checks_total` with
`outcome="request_budget"`.

### Sign-in backoff {#sign-in-backoff}

Failed password sign-ins slow down further attempts on the same email address. This applies to
`login` and to the OAuth sign-in form.

- The first five failed attempts on an address are evaluated straight away.
- After that, the address waits 1 second before its next attempt is evaluated, then 2, then 4,
  doubling up to 5 minutes.
- A successful sign-in resets the count, and so does a quiet spell of 10 minutes after the last
  attempt that was evaluated.

The count belongs to the address that was typed, whether or not an account exists for it, so the
delay does not reveal which addresses are registered. It is shared by every replica of the service.

:::warning Someone who knows an address can keep its owner out
While someone keeps sending wrong passwords for an address, its owner is refused as throttled even
with the correct password. It ends when they stop: after at most one wait of up to 5 minutes, the
owner can sign in again. See [Holding an address at the backoff](#holding-an-address-at-the-backoff).
:::

#### Holding an address at the backoff {#holding-an-address-at-the-backoff}

The count is kept per address, not per address and network location, so that an attacker cannot get
a fresh allowance by spreading guesses across many machines. The cost is that anyone who knows an
email address can keep sending wrong passwords for it. While they keep that up, each evaluation slot
goes to them, and the owner is refused as throttled even with the correct password. It is not a
permanent lockout. The `devicechain_usermanagement_credential_checks_total` metric, with
`outcome="throttled"`, shows when an account is being held this way.

#### OAuth client secrets {#oauth-client-secrets}

**OAuth client secrets are not slowed down.** Client secrets created by the admin API are 256 random
bits, which no number of guesses will find, and a client ID is public: it appears in every
authorization URL. A backoff on client secrets would not protect them. It would let anyone hold a
confidential client, and so every sign-in through it, at the backoff. A client you seed from
configuration should have a secret just as strong. Public clients have no secret at all.

#### Attempts during the wait {#attempts-during-the-wait}

An attempt made during the wait is not evaluated at all: the password is not checked and nothing is
recorded in the audit log. It is reported as its own error rather than as a wrong password, because
the password may well have been right:

```json
{
  "errors": [{
    "message": "too many failed sign-in attempts; try again in 8 seconds",
    "path": ["login"],
    "extensions": { "code": "THROTTLED", "retryAfterSeconds": 8 }
  }]
}
```

If the service cannot reach the store that keeps these counts, it refuses to check passwords at all
rather than check them without counting. The `login` error then carries `extensions.code` set to
`UNAVAILABLE`. Treat it as an outage, not as a rejected credential. The OAuth token endpoint does not
use the store, so client authentication keeps working.

#### When the attempt store is full {#when-the-attempt-store-is-full}

The store has a fixed size, and every address that is tried takes a place in it for 10 minutes,
whether or not an account exists for it. Someone sending sign-ins for enough different addresses can
fill it.

When it is full, sign-in keeps working. Passwords are still checked and answered normally, but new
failures are not counted, so addresses that are not already waiting are not slowed down until old
entries expire. An address that is already waiting stays waiting, but only until that wait ends,
which is at most 5 minutes. After that its failures are not counted either, so an account that is
being attacked while the store is full is not protected by the backoff.

This is deliberate. Refusing every sign-in instead would let anyone who can fill the store lock every
user out of the instance. Guessing is still limited by the cap on fields per request and by the cost
of each password check.

Each attempt checked this way is counted by `devicechain_usermanagement_credential_checks_total`
with `outcome="store_full"`. When the chart's alerting rules are enabled, the
`CredentialAttemptStoreFull` alert fires when there are any. The user-management log also carries a
warning at most once a minute while it lasts.

When the alert fires, someone is most likely trying many addresses:

1. Find where the sign-in traffic comes from and block it upstream.
2. If the traffic is legitimate, raise `instance.config.infrastructure.nats.kvStateMaxBytes`. That
   size applies to every state bucket, so make sure the JetStream volume has room for the increase.

`SECRET_RESUPPLY_REQUIRED` means an update would send a stored credential to a different destination or present it differently. On `updateConnector`, `updateNotificationChannel` or `updateAiProvider`, supply `secret` again in the same request, or clear it with `secret: null`. For a connector rollback with a different binding, use `updateConnector` with the target configuration and its credential instead.

## Bulk change readiness {#fleet-operation-readiness}

In v1.10, device fleet operations are called **bulk changes**. Use `bulkChangeReadiness: BulkChangeReadiness!` and
`BulkChangeEnforcement`. The deprecated `fleetOperationReadiness` field and its
`FleetOperationReadiness` / `FleetOperationEnforcement` types keep working for v1.9 clients.
`dcctl fleet-op readiness` also keeps working and prints a one-line deprecation notice to stderr.

The device-management tenant data plane exposes `bulkChangeReadiness` to callers
with `fleet:operate`; scoped members are refused. It reports the build's writer protocol version,
fresh database enforcement state, executable operation kinds and a fresh count of orphaned
device attribute and generation rows in the caller's tenant (including soft-deleted attributes).
In v1.9 enforcement is `NOT_INSTALLED` and no kind is executable; this is expected until the
release that installs enforcement, which is v1.10: once an instance has finished upgrading to it,
enforcement reads `ENFORCED`. A failed catalog read reports `UNREADABLE` while preserving
the other facts. Only a trigger enabled `ALWAYS` counts as `ENFORCED`; ordinary, replica-only
and disabled triggers report `DISABLED`. Missing or mismatched enforcement reports `NOT_INSTALLED`.
The query counts rows, so treat it as a diagnostic to run when you need the answer, not something to poll. Readiness entered Preview in v1.9 and has been covered since v1.11.

Check `executableKinds` to see which operations are available. `startBulkChange` and `resumeBulkChange`
use the same checks.

- `config.set`, `facets.set` and `devices.setEnabled` require `ENFORCED` and an orphan count of zero.
- `commands.send` and `ota.assign` can still appear if those checks fail. Each depends on the service that carries it out.

The original bulk-change queries and mutations, including `planBulkChange`,
`createBulkChange` and `startBulkChange`, have been covered since v1.12.
See [Device bulk changes](../guides/bulk-changes.md).

The readiness command reports these facts and exits successfully only when enforcement is
`ENFORCED` and the orphan count is zero. The v1.9 non-zero exit is expected. Use the same login
and instance flags as `dcctl attr`. Set `DC_PASSWORD` to your sign-in password before running the examples.

```bash
dcctl bulk-change readiness --tenant acme --email ops@example.com --password "$DC_PASSWORD" -o json
```

## Fleet target snapshots {#fleet-target-snapshots}

Covered since v1.13. A fleet target snapshot is a frozen list of the devices in one device group.
The snapshot preserves the device identities it captured even if the source group later changes. A
whole-tenant reader sees the stored list. A scoped reader sees only devices in that list that still
exist and are currently readable within their scope. The device-management tenant data plane serves three operations for it, each
requiring `device:read`:

- `createFleetTargetSnapshot` reads the group and returns once every device has been stored, so the
  snapshot it returns is always complete. A dynamic group is read from a published version (the
  active one, or the one named in `groupVersion`), never from its editable draft; a static group is
  read from its current members.
- `fleetTargetSnapshot` returns one snapshot by token, or null when the tenant has no live snapshot
  with that token.
- `fleetTargetSnapshotMembers` returns the devices a page at a time, in a fixed order. Pass each
  page's `nextCursor` as `after`. Set `first` to a value from 1 to 5,000. With tenant-wide access,
  you see each stored device once. With limited access, the devices you can see may change between pages.

What a snapshot holds and how long:

- **Each device is stored with its id, incarnation and token.** The token alone does not identify a
  device: one registered later under the token of a deleted device has another id and incarnation,
  and is not the device in the snapshot.
- **The devices are those in the group while it was read.** A device that stays in the group
  throughout is stored exactly once. One that joins or leaves while the group is being read may or
  may not be included, and nothing changes the snapshot afterwards.
- **A snapshot is never cut short.** A group with more than 100,000 devices is refused with
  `TARGET_TOO_LARGE` and nothing is kept.
- **It expires 24 hours after it is created**, and is deleted soon after. A tenant holds at most 16
  live snapshots; one more is refused with `QUOTA_EXCEEDED`.

`complete` is false only for a snapshot whose creation stopped partway, for example because the
request was interrupted. Its devices are refused with `SNAPSHOT_INCOMPLETE` rather than returned as
though they were the whole group. Call `createFleetTargetSnapshot` again with the same `token` and
the same group and version to finish it; the same call on a complete snapshot returns it unchanged,
and another group or version under that token is a `CONFLICT`.

A scoped member can create and read a snapshot only of a group its access names. It gets only the
devices it can read now, whatever it could read when the snapshot was made, and `deviceCount` counts
those. A snapshot is created by a person under their own access token: an agent or a service
identity can read one and cannot create one (`AGENT_NOT_PERMITTED`).

Snapshot capability discovery through `bulkChangeSnapshotCapabilities` is covered from v1.18. Running `config.set` against a snapshot remains an opt-in Preview feature. Check `startActivated` before creating, starting or resuming the change. Command batches and update rollouts cannot target a snapshot.

## Fleet state summaries {#fleet-state-summaries}

Covered since v1.14. `fleetStateSummary` counts the devices of one target by one dimension, so you
can see what a set of devices looks like before you change it and after. It is served by the
device-management tenant data plane, requires `device:read` and writes nothing.

The target is exactly one of:

- `snapshotToken`: the devices frozen in a complete
  [fleet target snapshot](#fleet-target-snapshots).
- `groupToken`: the devices a device group contains now. A dynamic group is read from its active
  published version, or from the one named in `groupVersion`; a static group is read from its
  current members. A group with more than 100,000 devices is refused with `TARGET_TOO_LARGE`.

`groupBy` chooses the dimension:

- `DEVICE_TYPE` counts by the token of each device's type.
- `CONFIG_SYNC` counts by how the configuration each device last reported compares with the
  configuration **currently desired** of it, which is its newest configuration revision:

  | Value | The device |
  | --- | --- |
  | `IN_SYNC` | reported `APPLIED` for the current revision and its digest |
  | `PENDING` | has reported, but not a verdict on the current revision: the report is about an older revision, says `RECEIVED`, or carries another digest |
  | `REJECTED` | reported `REJECTED` for the current revision and its digest |
  | `NEVER_REPORTED` | has a desired revision and has reported on none |
  | `NOT_CONFIGURED` | has no configuration revision, so nothing is desired of it |

  A device that applied revision 1 is `PENDING`, not `IN_SYNC`, once revision 2 is desired, even
  though its last report still says `APPLIED`. A device that rejected an older revision is
  `PENDING` too: it has said nothing about the current one.

Reading the result:

- **`buckets` holds at most `first` values** (default 50, at most 200), largest first. A value no
  device has is not listed.
- **Nothing is dropped by the limit.** The devices of every value beyond `first` are added up in
  `otherCount`, and `truncatedBuckets` is true. The bucket counts plus `otherCount` always equal
  `deviceCount`.
- **An empty target is not an error.** It returns `deviceCount` 0 and no buckets.
- **Only devices you can read are counted.** A scoped member can name only a group its access
  names, or a snapshot made from one, and is counted only the devices it can read now. A snapshot
  device that has since been deleted is not counted, and neither is a device registered later
  under its token.
- **The count is not taken at one instant.** Devices are read in chunks; each is counted once, in
  the state it had when its chunk was read. `asOf` is when the count began.

A large target reads every device in it. Call it when you need the answer, and do not poll it.

`dcctl bulk-change state` reads the same summary with `--snapshot` or `--group`, and
`--by config-sync` (the default) or `--by device-type`. Set `DC_PASSWORD` to your sign-in password.

```bash
dcctl bulk-change state --snapshot nightly-fleet --tenant acme --email ops@example.com --password "$DC_PASSWORD"
dcctl bulk-change state --group field-sensors --by device-type --first 10 -o json --tenant acme --email ops@example.com --password "$DC_PASSWORD"
```

The table lists each value with its device count and, when values were left out by `--first`, one
`(other values)` row holding the rest. A refusal exits non-zero with the server's code first, for
example `SNAPSHOT_NOT_FOUND`, `SNAPSHOT_INCOMPLETE`, `GROUP_NOT_FOUND` or `TARGET_TOO_LARGE`.

## Fleet latest readings {#fleet-latest-readings}

On the device-state endpoint, call `fleetLatestMeasurement(target, name, maxAgeSeconds)` with `state:read` and `device:read`. Supply exactly one device group, device type or customer, the exact measurement name and a positive maximum age in seconds. The result contains summary statistics, a calculation time and coverage counts for contributing, stale and missing readings across the caller’s visible devices. With no contributing readings, count is zero and sum, average, minimum and maximum are null.

The request checks membership on every call. It refuses more than 20,000 visible devices, mixed or unknown units, or membership that cannot be verified. One aggregate can run per tenant at a time. Use the schema’s documented `extensions.code` values to handle refusals. During a rolling upgrade, an older device-state pod can reject the field.

For example, read the total power for a device group and check how many readings contributed.

```graphql
# schema: device-state
query FleetPower($group: String!) {
  fleetLatestMeasurement(target: { groupToken: $group }, name: "power", maxAgeSeconds: 60) {
    sum
    unit
    asOf
    coverage { visibleMembers contributing stale missing }
  }
}
```
