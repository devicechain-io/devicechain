---
title: Enforce control holds
---

# Enforce control holds

From v2.0 a platform operator can switch a tenant from `SHADOW`, where a [control hold](./control-holds.md) only records, to `ENFORCE`, where it refuses. Enforcement is in [Preview](../deployment/versioning-policy.md#preview-interfaces), is off for every tenant until an operator asks for it, and is switched on one tenant at a time. An upgrade never switches it on.

While a tenant enforces, a live hold refuses the shared configuration writes and commands it covers, with the code `CONTROL_HOLD`. A person's own direct write or command still goes through. Batches, bulk changes, campaigns, rules, agents and service accounts are refused. A command that is already queued is not sent while a hold covers it.

:::warning A hold is not a physical interlock

A command that has already reached the broker or the device cannot be recalled, and a device that has already downloaded an update may still install it. Never use a hold in place of a physical lockout.

:::

## What a tenant gives up {#costs}

Only commands sent to devices over MQTT 3.1.1 are checked against holds up to the moment they are sent. The other ways to reach a device are closed for a tenant while it enforces, and open again when it returns to `SHADOW`:

| Closed route | What stops |
| --- | --- |
| `MARK_COMMAND_SENT` | Transports that take commands with `markCommandSent` are refused. |
| `CONFIRM_COMMAND_DISPATCH` | Transports that confirm a send with `confirmCommandDispatch` are refused. |
| `HTTP_PULL` | Devices cannot pull commands over HTTP, and their acknowledgements are refused. |
| `DESIRED_CONFIGURATION` | Desired configuration is not pushed to devices. |
| `MQTT5` | MQTT 5 device connections stop. |
| Firmware updates | New assignments, rollout steps and downloads wait until the tenant returns to `SHADOW`. |

A device that pulls commands over HTTP must act on a command only after its acknowledgement is answered with `204`. A device that acts sooner can act on a command that the platform then refuses to it.

## Before you start {#before}

- **Kubernetes 1.30 or newer, and release images installed by `dcctl`.** Local builds and custom registries or tags have no verified image list, and without it no tenant can enforce.
- **The update-management area.** The `default` and `full` profiles include it. On a reduced profile, enable it first.
- **No MQTT 5 listener.** On an instance that runs the Preview MQTT 5 listener, tenants stay in `SHADOW`. Readiness lists `MQTT5_EXCLUSION_UNPROVEN`.
- **A tenant created on v2.0 with the writer census on.** Turn the census on before you create the tenants that should enforce later. A tenant created without it, or before v2.0, can never enforce, and a request answers `TENANT_CREATION_HISTORY_UNAVAILABLE`. Holds in such a tenant keep recording.
- **A tenant whose commands go over MQTT.** A device type on the `HTTP_PULL` command channel, or a command that was once handed to a LoRaWAN, LwM2M or Sparkplug transport, keeps the tenant in `SHADOW`.
- **No unfinished firmware update.** The firmware route closes only when the tenant has no unfinished update and no open download. Let updates finish or cancel them first, and abandon an update whose state is `UNKNOWN`. Until then, `blockers` lists `OTA_EXCLUSION_UNPROVEN`.
- **A pause in automated work.** Commands that were queued before the switch are judged again and can be refused.

## 1. Turn the writer census on {#census}

Enforcement is safe only when every process that can write to the tenant is known. The census lets user-management look at the pods of the instance. [Replacing a device](../user-guide/devices.md) needs it too, and works for tenants created before you turned it on. Add this to your values file and apply it with `dcctl upgrade <provider> <instance> --values <file>`, without `--skip-infrastructure`:

```yaml
claimReadinessCensus:
  enabled: true
```

`dcctl` checks the Kubernetes version first and supplies the image list itself. Wait until user-management, device-management and command-delivery have finished rolling out. To enforce, create the tenant after that.

If the census is on but not ready, creating a tenant is refused. Correct the cause and create it again with the same ID.

## 2. Put the tenant in SHADOW explicitly {#shadow}

Use an instance administrator identity token on the admin GraphQL endpoint of user-management, `/api/user-management/admin/graphql`. Reads need `tenant:read` and changes need `tenant:write`. Read the current policy, and set `SHADOW` with its `activationRevision`:

```graphql
query Inspect($tenant: String!) {
  tenantControlAdmissionPolicy(tenant: $tenant) {
    requestedMode effectiveMode activationRevision effectiveRevision
  }
  tenantControlAdmissionReadiness(tenant: $tenant) {
    prepared active blockers { area code subject }
  }
  tenantControlActivation(tenant: $tenant) {
    requestId incarnation epoch phase effectiveMode active fenced blockers { area code subject }
  }
}
```

```graphql
mutation Shadow($tenant: String!, $revision: String!) {
  setTenantControlAdmissionPolicy(
    tenant: $tenant
    requestedMode: "SHADOW"
    expectedRevision: $revision
    reason: "Prepare for enforcement, change 642"
  ) {
    activationRevision effectiveRevision
  }
}
```

## 3. Use each path once {#observe}

Within the seven days before the switch, while the tenant is in `SHADOW`, do each of these once:

1. Change a shared attribute of one device.
2. Change a shared attribute with a bulk change.
3. Send a command to one device.
4. Run a campaign that sends a command to at least one device.

Use a test device that answers, or give the commands a short `expiresAt`. A command that nothing answers stays `SENT` until it expires, after seven days unless you set less, and step 4 waits for it. The commands must really be sent. Readiness lists `PATH_OBSERVATION_MISSING` with the path that is still missing.

## 4. Request enforcement {#enforce}

Run `Inspect` again. Copy `activationRevision` to `expectedRevision` and `effectiveRevision` to `expectedEffectiveRevision`, and choose a new `requestId`:

```graphql
mutation Enforce($request: ControlActivationRequest!) {
  requestTenantControlEnforcement(request: $request) {
    requestId phase active fenced blockers { area code subject }
  }
}
```

```json
{
  "request": {
    "tenant": "acme",
    "expectedRevision": "1",
    "expectedEffectiveRevision": "1",
    "requestId": "ops-642-enforce",
    "reason": "Reviewed for change 642",
    "confirmRouteClosures": false
  }
}
```

| `phase` | What to do |
| --- | --- |
| `BLOCKED` | Nothing changed. Correct what `blockers` names, then send a new request. |
| `CONFIRM_ROUTE_CLOSURES` | Nothing changed. Read the routes that would close and what each costs, then repeat the request with `confirmRouteClosures: true`. |
| `CLOSING_ROUTES` | A route is still finishing earlier work. Closing waits until no command of the tenant is `SENT`: pause automated sends, and let sent commands finish or expire. A command that is `SENT` cannot be cancelled. Repeat the same request. |
| `COMPLETE` | The tenant enforces when `active` is true and `fenced` is false. |

Repeat the same request with the same values if an answer is lost. Do not request enforcement and a return to `SHADOW` for one tenant at the same time: the request can end blocked with its routes closed. A return to `SHADOW` repairs that.

If a request makes no progress, the user-management log gives the reason. To give it up, call `abortTenantControlActivation` with its `tenant`, `requestId`, `incarnation` as `expectedIncarnation`, `epoch` as `expectedEpoch`, and a `reason`; the call can take up to a minute. A return to `SHADOW` only waits in line behind a request that has not taken effect, and the closed routes stay closed until that request is aborted or complete.

Then place a hold on a test device and send it a batch command. The batch reports that device as refused with `CONTROL_HOLD`, and `controlClaims` answers `enforced: true`.

A hold that covers a command on its way to the broker waits for that command. `placeControlHold` then answers with an error that says to retry. Repeat it with the same `requestId`. `pendingControlHold` shows a hold that is waiting, and `cancelPendingControlHold` withdraws it.

## Return to SHADOW {#return}

```graphql
mutation Return($request: ControlActivationRequest!) {
  returnTenantControlToShadow(request: $request) {
    requestId phase active fenced blockers { area code subject }
  }
}
```

Use the same variables with the current revisions, a new `requestId` and your reason. No readiness check has to pass. The return waits with the blocker `CLAIMS_UNCONFIRMED` until you confirm that the tenant's holds stop having effect, even when it has none:

```graphql
query Claims($tenant: String!, $after: String) {
  tenantControlClaims(tenant: $tenant, after: $after) {
    generation live incarnation requestId epoch confirmed nextAfter
  }
}

mutation Confirm($request: ControlClaimsConfirmationRequest!) {
  confirmTenantControlClaims(request: $request) {
    requestId phase active blockers { area code subject }
  }
}
```

Read every page of `tenantControlClaims`. Then send `tenant`, `requestId`, a `reason` and an `incident`, with `incarnation` as `expectedIncarnation`, `epoch` as `expectedEpoch` and `generation` as `claimGeneration`. If a hold changes in between, read and confirm again.

The return reopens every route that the request closed. If `tenantControlActivation` still names a closed route, repeat the same return.

Return every enforcing tenant to `SHADOW` before you turn the census off.

## Before an upgrade {#upgrade}

Before you upgrade the instance to another release:

1. Return every enforcing tenant to `SHADOW`, and wait until each return is `COMPLETE`.
2. Upgrade the instance, and wait until the rollout has finished.
3. Request enforcement again for each tenant.

If a tenant still enforces when pods of another release start, its enforcement stops with `RECOVERY_REQUIRED`. The platform then neither accepts nor sends commands for that tenant until an operator returns it to `SHADOW`.

Applying changed values with `dcctl upgrade` on the same release does not need this, as long as every restarted pod of user-management, device-management and command-delivery is ready again within five minutes.

Command-delivery starts only once user-management and device-management answer it. When all of them restart together, commands of every tenant resume a little after device-management is back. For about half a minute after a new command-delivery pod starts, also during a rolling restart with several replicas, some commands of an enforcing tenant can be refused with an answer that says to retry. Send them again.

If a device already has a command waiting, for example because it was offline, further commands to it are sent by the delivery sweep, every 30 seconds by default, until its queue is empty. This is the same for every tenant. Under a steady stream of commands to one device it can last as long as the stream. Waiting does not repeat a command, but one that expires before its turn is not sent.

## When a tenant cannot be switched {#blockers}

| Blocker | Meaning |
| --- | --- |
| `TENANT_CREATION_HISTORY_UNAVAILABLE` | The tenant was created before v2.0 or without the census. It stays in `SHADOW`. |
| `PATH_OBSERVATION_MISSING` | One of the four actions above has not been seen in the last seven days. |
| `WRITER_UNVERIFIED`, `LIVE_OLD_WRITER` | The named pod cannot be verified, or runs an earlier release. Finish the rollout or remove the pod. |
| `USER_MANAGEMENT_RELEASE_UNPROVEN` | The named user-management pod is not in the verified image list. |
| `ROUTE_CLOSURE_REFUSED` | A route cannot be closed. The subject says why, for example a device type on the `HTTP_PULL` channel. |
| `MQTT5_EXCLUSION_UNPROVEN` | The instance runs an MQTT 5 listener, or its absence cannot be shown. |
| `OTA_EXCLUSION_UNPROVEN` | The firmware route is still open, usually because the tenant has an unfinished update. Finish, cancel or abandon it, then repeat the request. |
| `RECOVERY_REQUIRED` | A service of an enforcing tenant stopped confirming that it enforces. Return the tenant to `SHADOW`, then request enforcement again. |
| `ACTIVATION_KEY_MISSING`, `ACTIVATION_KEY_UNREADABLE` | The signing key is gone, or the instance root key does not open it. Restore the secrets. |

A command-delivery process that stopped while it was sending can block every tenant. `blockedCommandPublishers` lists such processes. When you are sure that a process can never come back, `assumeCommandPublisherSends` records that its sends may have been delivered. They are never sent again, and the decision cannot be undone.
