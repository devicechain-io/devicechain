# Tenant control activation runbook

Send these operations to user management at `/admin/graphql` with an operator identity token. Reads require `tenant:read` and changes require `tenant:write`. Agent, tenant access and service credentials cannot perform these operations. Wait for every user-management pod to finish upgrading before using the new fields. If a pod rejects an unknown field, verify rollout completion.

**This build always blocks enforcement.** The scope is shared configuration writes and commands. OTA stays in SHADOW. Upgrading alone never activates a tenant.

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
    requestId phase epoch revision requestedMode effectiveMode
    fenced active deviceAcknowledged commandAcknowledged
  }
}
```

A null activation means there is no durable operation for this tenant. Copy `activationRevision` to `expectedRevision` and `effectiveRevision` to `expectedEffectiveRevision`. Both are decimal strings. A zero effective revision needs an audited SHADOW policy before a later enforcement attempt. Keep a second tenant in SHADOW and check it separately.

## Request enforcement

```graphql
mutation Activate($request: ControlActivationRequest!) {
  requestTenantControlEnforcement(request: $request) {
    requestId phase epoch active fenced blockers { area code subject }
  }
}
```

Example variables for a tenant with both revisions at 1

```json
{"request":{"tenant":"acme","expectedRevision":"1","expectedEffectiveRevision":"1","requestId":"ops-642-enable","reason":"Reviewed writer rollout for change 642"}}
```

`BLOCKED` allocates no epoch. `ENFORCEMENT_UNAVAILABLE` requires a qualified build. Check the named pod, guard, policy revision, floor or verdict for other blockers. For a missing path observation, perform approved ordinary SHADOW traffic on the indicated path, including bulk configuration or campaign firing where applicable. Never waive the check. A clean readiness report alone cannot enable enforcement.

## Return explicitly to SHADOW

```graphql
mutation Return($request: ControlActivationRequest!) {
  returnTenantControlToShadow(request: $request) {
    requestId phase epoch revision active fenced
  }
}
```

Use the same variable shape with current revisions, a **new** request ID and the reason for returning. This operation requires no successful readiness check. An inherited SHADOW policy becomes explicit. An already explicit SHADOW needs no additional revision. During a transition, `QUEUED` records the return while the existing epoch finishes. A return from enforcement has its own epoch and requires both owners to release.

## Recover after a timeout or replica loss

Repeat the exact mutation with the same operator, request ID, revisions and reason after a lost reply. Reusing the ID for different input fails. Poll `Inspect` for durable progress. The coordinator resumes expired leases. A change in the writer census before commit starts a fresh proof round. During DRAIN, allow outstanding commands to settle and check all transport handoffs. Never delete grants, edit the journal or remove stages manually.

If progress stops, check user-management worker errors and owner availability. Keep writers fenced through partial acknowledgements or release. Confirm completion with `phase` equal to `COMPLETE`, `fenced` false and the intended effective mode. Only `active` true confirms enforcement. Before any binary fallback, verify SHADOW on every affected tenant.
