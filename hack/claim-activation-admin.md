# Tenant control activation runbook

Send these operations to user management at `/admin/graphql` with an operator identity token. Reads require `tenant:read` and changes require `tenant:write`. Agent, tenant access and service credentials cannot perform these operations. Wait for every user-management pod to finish upgrading before using the new fields. If a pod rejects an unknown field, verify rollout completion.

The scope is shared configuration writes and commands sent over MQTT. Firmware work is closed while a tenant enforces. Upgrading alone never activates a tenant. The public page `docs/docs/guides/enforcing-control-holds.md` has the preconditions.

## Read the tenant and the two revision counters

```graphql
query Inspect($tenant: String!) {
  tenantControlAdmissionPolicy(tenant: $tenant) {
    activationRevision effectiveRevision requestedMode
  }
  tenantControlAdmissionReadiness(tenant: $tenant) {
    prepared active blockers { area code subject }
  }
  tenantControlActivation(tenant: $tenant) {
    requestId incarnation phase epoch revision revisionProvisional requestedMode effectiveMode
    blockers { area code subject }
    fenced active deviceAcknowledged commandAcknowledged
  }
}
```

A null activation means there is no durable operation for this tenant. Copy `activationRevision` to `expectedRevision` and `effectiveRevision` to `expectedEffectiveRevision`. Both are decimal strings. A zero effective revision needs an audited SHADOW policy before a later enforcement attempt. Keep a second tenant in SHADOW and check it separately.

## Request enforcement

```graphql
mutation Activate($request: ControlActivationRequest!) {
  requestTenantControlEnforcement(request: $request) {
    requestId incarnation phase epoch active fenced blockers { area code subject }
  }
}
```

Example variables for a tenant with both revisions at 1

```json
{"request":{"tenant":"acme","expectedRevision":"1","expectedEffectiveRevision":"1","requestId":"ops-642-enable","reason":"Reviewed writer rollout for change 642"}}
```

`BLOCKED` allocates no epoch. `ENFORCEMENT_UNAVAILABLE` means a build that cannot enforce. Check the named pod, guard, policy revision, floor or verdict for other blockers. `USER_MANAGEMENT_RELEASE_UNPROVEN` names a user-management pod that the release catalogue does not attest: finish the rollout, or install the catalogue. `ACTIVATION_KEY_MISSING` means the sealed signing key is gone, so restore the database's secrets. `ACTIVATION_KEY_UNREADABLE` means it does not open, so check the instance root key. For a missing path observation, perform approved ordinary SHADOW traffic on the indicated path, including bulk configuration or campaign firing where applicable. Never waive the check. A clean readiness report alone cannot enable enforcement.

## Closing the command routes

A request blocked only by routes that can be closed answers `CONFIRM_ROUTE_CLOSURES`, one `ROUTE_WILL_CLOSE` blocker per route, and changes nothing. Repeat it with `"confirmRouteClosures": true` to close them. While the tenant enforces, each closure costs:

| Route | Cost to the tenant |
| --- | --- |
| `MARK_COMMAND_SENT` | transports that take commands with `markCommandSent` are refused |
| `CONFIRM_COMMAND_DISPATCH` | transports that confirm a send with `confirmCommandDispatch` are refused |
| `HTTP_PULL` | devices cannot pull commands over HTTP, and their acknowledgements are refused |
| `DESIRED_CONFIGURATION` | desired configuration is not pushed to devices |
| `MQTT5` | MQTT 5 device connections stop |
| `OTA` | firmware updates and downloads are refused |

`CLOSING_ROUTES` means a route is still draining: repeat the same request. A device type on the `HTTP_PULL` command channel, or a command history that does not show that no outside transport holds a command, refuses the closure (`ROUTE_CLOSURE_REFUSED`). To withdraw at any point, send `returnTenantControlToShadow`; it reopens every route a request closed. `tenantControlActivation` names routes still closed, also when no request is running. If a reopening fails, repeat the same return.

`OTA` closes only when no update is unfinished and no download is open. It reopens only in SHADOW: a tenant whose requested mode is `INHERIT` must first be set to `SHADOW` before a reopen.

## Closing the command routes

A request blocked only by routes that can be closed answers `CONFIRM_ROUTE_CLOSURES`, one `ROUTE_WILL_CLOSE` blocker per route, and changes nothing. Repeat it with `"confirmRouteClosures": true` to close them. While the tenant enforces, each closure costs:

| Route | Cost to the tenant |
| --- | --- |
| `MARK_COMMAND_SENT` | transports that take commands with `markCommandSent` are refused |
| `CONFIRM_COMMAND_DISPATCH` | transports that confirm a send with `confirmCommandDispatch` are refused |
| `HTTP_PULL` | devices cannot pull commands over HTTP, and their acknowledgements are refused |
| `DESIRED_CONFIGURATION` | desired configuration is not pushed to devices |
| `MQTT5` | MQTT 5 device connections stop |
| `OTA` | firmware updates and downloads are refused |

`CLOSING_ROUTES` means a route is still draining: repeat the same request. A device type on the `HTTP_PULL` command channel, or a command history that does not show that no outside transport holds a command, refuses the closure (`ROUTE_CLOSURE_REFUSED`). To withdraw at any point, send `returnTenantControlToShadow`; it reopens every route a request closed. `tenantControlActivation` names routes still closed, also when no request is running. If a reopening fails, repeat the same return.

`OTA` closes only when no update is unfinished and no download is open. It reopens only in SHADOW: a tenant whose requested mode is `INHERIT` must first be set to `SHADOW` before a reopen.

## Return explicitly to SHADOW

```graphql
mutation Return($request: ControlActivationRequest!) {
  returnTenantControlToShadow(request: $request) {
    requestId incarnation phase epoch revision revisionProvisional active fenced
  }
}
```

Use the same variable shape with current revisions, a **new** request ID and the reason for returning. This operation requires no successful readiness check. An inherited SHADOW policy becomes explicit and the request is `COMPLETE` at once. An already explicit SHADOW needs no additional revision.

Repeat the exact mutation with the same operator, request ID, revisions and reason after a lost reply. Reusing the ID for different input fails. `control admission policy revision has changed` means another write landed first. Read the revisions again and send a new request.

## Confirm the claims before a return from enforcement

A return from ENFORCE waits in `PREPARE` with the blocker `CLAIMS_UNCONFIRMED`. Once it completes, claims no longer hold any command back. Read every live claim first, passing `nextAfter` as `after` until it is null:

```graphql
query Claims($tenant: String!, $after: String) {
  tenantControlClaims(tenant: $tenant, after: $after) {
    generation live incarnation requestId epoch confirmed nextAfter
    claims { token holder scopeKind scope reason expiresAt }
  }
}
```

All pages must show the same `generation`. If it moved, start again. Then confirm exactly that generation for that return:

```graphql
mutation Confirm($request: ControlClaimsConfirmationRequest!) {
  confirmTenantControlClaims(request: $request) { requestId phase blockers { area code } }
}
```

Copy `requestId`, `incarnation`, `epoch` and `generation` from the query. Give the reason and the incident. The operator, both texts and the time are kept for as long as the tenant exists. Repeating the same confirmation changes nothing. If a claim changes before device management has staged the return, the return waits again: read `tenantControlClaims`, and when `confirmed` is false, look at the claims again and confirm the new generation. `CLAIMS_UNCONFIRMED` is shown only until the first confirmation, so always check `confirmed`. While the return is staged, holders cannot place, renew or release a claim. If you do not want to go on, abort the return.

This build always refuses both operations, because it cannot reach the owning services.

## Abort before COMMIT

```graphql
mutation Abort($request: ControlActivationAbortRequest!) {
  abortTenantControlActivation(request: $request) {
    requestId incarnation epoch phase effectiveMode active fenced blockers { area code }
  }
}
```

Save the original request ID, tenant, `incarnation` and `epoch`. Send the two
positive decimal strings as `expectedIncarnation` and `expectedEpoch` with a new
audit reason. Retry with the same identity and original values. Never substitute
a newly observed incarnation. A recreated tenant may have reused the request ID
and epoch. A QUEUED return has no epoch yet. Its revision is an estimate while
`revisionProvisional` is true. Inspect the predecessor by retrying its exact
request. Wait for completion before changing this tenant's placement.
ABORTING means the decision is durable and ABORTED means
both stores confirmed it. A committed epoch can only return through SHADOW.
Aborting that return can restore ENFORCE. Check effective mode, active and fenced.

`ABORT_READBACK_PENDING` names each owner still owing a signed answer. Restore
its original store, verify placement and purge floor, and bring up compatible
writers. Recovery retries automatically in a build with owner delivery enabled.
For permanent store loss, retiring the entire tenant requires a separate,
authorized full purge with verified erasure for every store in the purge ledger.
If verification is impossible, leave the tenant fenced and its token reserved.
Never mark the store erased by hand or manufacture a receipt.

## RECOVERY_REQUIRED

As a blocker on an enforcing tenant, `RECOVERY_REQUIRED` means that one of its services stopped confirming that it enforces. Recovery is not automatic: return the tenant to SHADOW, then request enforcement again.

As a phase it comes only from a build that cannot enforce. Such a build cannot finish or undo the recorded operation, and a request it answers recorded nothing. Do not edit the journal or the policy rows, and do not delete grants. Finish the rollout to a release that enforces. Before any binary fallback, verify SHADOW on every affected tenant.

## Sends that nobody can settle

A command-delivery process that crashed and whose pod is gone can leave sends open. They block activation for every tenant, and no review can end them. List the processes, one page at a time:

```graphql
query Blocked($after: String) {
  blockedCommandPublishers(after: $after) {
    nextCursor
    publishers { bootId podName podUid nodeName cause scopeHash openSends tenants { tenant incarnation sender openSends } }
  }
}
```

Leave `UNDER_REVIEW` alone: the automatic review can still finish it. If its node will never return, delete the node object first. For `POD_GONE`, `NODE_GONE` or `BROKERS_CHANGED`, make sure that the pod or its node is stopped or cut off for good. A pod that is no longer listed can still run on a node that lost its connection. Then decide:

```graphql
mutation Assume($request: CommandPublisherDecisionRequest!) {
  assumeCommandPublisherSends(request: $request) { state tenant reason }
}
```

The sends end as assumed delivered and are never sent again. This cannot be undone. Repeat the same request if the answer is lost or is `PENDING`. After `REFUSED`, read `reason`, list the process again and send its new `scopeHash`.
