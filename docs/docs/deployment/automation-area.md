---
title: Running the automation area
---

# Running the automation area

The automation area holds [declared intents](../guides/intents.md): each one names a configuration value a published group of devices should hold. An intent is observed and reported on, and the area itself does not write to devices. This page is for the person who runs the instance: how to turn the area on, what it needs, how to check its safety controls, what the bulk-change alert means, and how to turn the area off and on again.

Shadow drift counts compare the intent with DeviceChain's desired records. Use `dcctl intent counts TOKEN` or `intentConfigurationCounts` to see counts based on both desired records and the last accepted device reports. These counts require tenant-wide `intent:read` and `device:read`. Use `dcctl intent status TOKEN --watch` or `intentEvents` to follow lifecycle and evaluation changes.

The `automationInfo.limits.maxDevicesPerIntent` field reports the admission ceiling. v1.12 keeps it at 10,000 devices per intent throughout the rollout and after it completes. A later release can raise the ceiling after all automation and device-management pods can read larger intents.

## What the area does in this release {#what-it-does}

- It stores intents, their draft specs and their published versions, and checks an intent against device-management when it is published.
- It evaluates every published intent in `SHADOW`: every 15 seconds each pod reads the targets of the intents that are due from device-management, at most two at a time, and records what each intent would change in the area's own database. The [intents guide](../guides/intents.md#shadow-evaluation) describes the status, plans and shadow report it serves. A pod that cannot show the broker refuses an anonymous client evaluates nothing until it can. The chart ships five automation alerts when alerts are enabled. The [alert runbook](./alert-runbook.md) covers `AutomationBrokerAcceptedAnonymousClient`, `IntentReconcilerBoundaryNotHeld`, `IntentEvaluationClaimsLost`, `IntentEvaluationsStalled` and [`IntentReconcilerBacklogged`](./alert-runbook.md#intentreconcilerbacklogged).
- It does not write to devices or create bulk changes. A published intent sits in `SHADOW`. When a tenant administrator lets [one approved intent act](../guides/intents.md#acting-intents), a Preview that is off by default, this area confirms the approval to device-management every minute, and device-management decides and makes each bulk change. This works only in a tenant that does not enforce control holds and claims.
- The [alert below](#canary) tells you at once if a bulk change carries an intent's name without that permission.
- Configuration intents are managed through GraphQL and `dcctl intent`, and not through the console. Outcome intents (Preview) are on the Console page **Operate > Outcome intents**.

## Turning the area on {#enable}

The `full` profile deploys the area. The `default`, `telemetry` and `ingest-only` profiles do not, and `dcctl enable-area` adds it to any of them:

```bash
dcctl enable-area local my-instance automation --dry-run
dcctl enable-area local my-instance automation
```

A v1.18 `full` instance already runs this area, so upgrading to v2.0 does not add it; count its connection pool on the shared relational store when you budget connections for the rollout. The upgrade checks the store's connection budget before it changes anything, and is refused, naming the area, if there is no room. For a `dcctl`-managed instance, raise the cluster's database connection budget by rerunning its original `dcctl install` command with a larger `--max-connections`, then retry `dcctl upgrade`. See [Adding a functional area later](./bootstrap.md#enable-area).

Enabling the area deploys it without granting access. Reading intents requires `intent:read` and most changes require `intent:write`. No role grants either by default. To preview, publish or roll back an intent, you also need `device:read`. You can suspend an intent with either `intent:write` or `alarm:write`. Grant the permissions you need to a role in the tenant before using `dcctl intent`.

The area refuses to run on a message broker that does not authenticate its clients, and `dcctl` refuses to deploy it onto one. The reason is below.

## What the area holds on its own {#credentials}

The area is given less than other areas, deliberately:

| What | Name | Notes |
| --- | --- | --- |
| Database login | `<id>_automation`, in Secret `dci-<id>-rdb-automation` | Owns nothing and may only read and write the rows the area uses. The pods sign in as this login, never as the instance's. They check their own privileges at startup and refuse to serve if the login can do more. |
| Mint credential | Secret `dci-<id>-mint-automation` | Lets the pod obtain service tokens. At least 32 characters. |
| Configuration | Secret `dci-<id>-config-automation` | A cut-down copy of the instance configuration with no shared credential in it. A pod given the full instance document, or any key outside the reduced set, exits at startup naming the keys. |
| Migration configuration | Secret `dci-<id>-config-automation-migrate` | Read only by the migration Job. |
| Intent event cursor keys | Secret `dci-<id>-automation-intent-events` | The Deployment mounts `intent-event-keys` if present. |

`dcctl` manages all five Secrets. If you manage them yourself, set `instance.areaDatabaseSecrets.automation` to the name of the database login Secret. The mint Secret defaults to `dci-<id>-mint-automation`. To use another name, set `instance.areaMintSecrets.automation`. If you use `instance.existingSecret`, supply both reduced configuration Secrets and set `instance.areaConfigChecksums.automation` and `instance.areaMigrateConfigChecksums.automation` to the SHA-256 checksums of their respective `instance` documents. Set `instance.areaDatabaseLoginGenerations.automation` to a new value whenever the login's password changes, so the pods restart onto it.

The area has no broker login. With `networkPolicy.enabled`, its egress is cluster DNS, user-management, device-management and the relational store, plus any ranges in `networkPolicy.additionalAllowedCidrs`.

### The migration Job {#migration-job}

The area's schema is applied by a Job, `<id>-automation-migrate`, that runs before every install and upgrade. It signs in as the instance's login, creates the schema and grants the area's login exactly what it may do. The release waits for it.

If it fails, the release fails and nothing is rolled forward; `dcctl` prints the Job's log. Fix what the log names and run the upgrade again: the Job applies only what is not applied yet. Its time limit and retries are `areaMigration.activeDeadlineSeconds` and `areaMigration.backoffLimit`. To read it yourself:

```bash
kubectl -n dci-my-instance get job my-instance-automation-migrate
kubectl -n dci-my-instance logs job/my-instance-automation-migrate
```

## The broker-boundary check {#broker-boundary}

The area holds no broker login, so its safety rests on the broker authenticating every client. At start and every 60 seconds the area opens one connection that presents no credential of any kind and closes it as soon as the broker answers.

- **If the broker lets that connection in at start,** the area does not start, and its log says to turn broker authentication on.
- **If the broker starts letting it in later,** the pod leaves its Service endpoints (`/readyz` answers 503). The area rejects changes that require this check and returns `BOUNDARY_NOT_HELD`. You can still suspend or retire an intent, retire an outcome intent, revoke an approval or turn off actuation. The pod is not restarted. The same happens when a check cannot tell, for example on a TLS mismatch, or when no check has completed for three minutes.
- A connection the network refuses before the broker answers, as an egress policy does, counts as refused.
- Both clear once a later check is refused again.

Each check is counted in `devicechain_automation_broker_probe_total`, labelled by `result` (`open`, `refused`, `unreachable` or `inconclusive`). A recent `refused` or `unreachable` result satisfies the boundary check. `refused` means the broker rejected the connection. `unreachable` means the network denied it before the broker answered, as can happen with an egress policy. **Any increase of `result="open"` means the broker admitted a client that presented nothing.** Turn broker authentication on, then confirm the counter stops rising and the pod is back in its Service endpoints.

## The bulk-change alert {#canary}

A bulk change may name an intent only when device-management made it for an [acting intent](../guides/intents.md#acting-intents). device-management counts the other stored bulk changes whose initiator starts with `intent:`, in any dispatch state and across all tenants, in `devicechain_devicemanagement_bulk_change_intent_initiated`. The critical `BulkChangesIntentInitiated` alert fires immediately when the count is above zero. It needs the chart's alert rules (`metrics.enabled` and `metrics.alerts`).

Treat a firing alert as a safety event, not as noise:

1. **Find the bulk change.** Read the bulk changes in each tenant and look at the initiator, which names the intent.
2. **Preserve evidence.** Keep the bulk change as it is, and keep the logs of the automation pods and the device-management pods.
3. **Pause any running bulk change involved,** using the bulk change controls described in [Bulk changes](../guides/bulk-changes.md).
4. **Suspend or retire the named intent** with `dcctl intent suspend` or `dcctl intent retire`, and look at who created the bulk change and what access they held.
5. **Take the area out** with `dcctl disable-area`, below, until the cause is understood. This keeps its data.

The same text is in the [alert runbook](./alert-runbook.md#bulkchangesintentinitiated). The alert does not clear by itself while such a bulk change exists.

## Turning the area off and on again {#disable}

`dcctl disable-area` takes the area out of a running instance and keeps its data:

```bash
dcctl disable-area local my-instance automation --dry-run
dcctl disable-area local my-instance automation
```

- It takes the same options as `dcctl enable-area`: `--kube-context`, `--dry-run` and `--escrow-file`. It needs `tofu` and the machine that holds the instance's state, and it refuses when your `dcctl` is from a different release than the instance.
- It is refused for an area the instance's profile deploys. On a `full` instance the area is part of the profile, so the command names that and changes nothing; use a profile that omits it, or leave it on and suspend or retire intents instead.
- It removes the area's Deployment and migration Job, then the failed migration Jobs and pods kept for reading, the area's database login, and the five Secrets above. The login is dropped only if it owns nothing; if it owns any object the command names the objects and drops nothing.
- **The area's schema and rows are not touched.** Intents, versions and events are still there, and a tenant purge still clears them.
- While the area is off, `dcctl intent` reports that the instance does not serve intents, and the intents are neither observed nor changed.
- The next `dcctl upgrade` does not bring the area back. Run `dcctl enable-area local my-instance automation` to do that: it makes a new login and new credentials over the same data.
- A run that was interrupted or refused part-way is finished by running the command again. After a database restore, `dcctl upgrade` makes the area's login and Secrets again if the area is still enabled.

See [Taking an area out again](./bootstrap.md#disable-area) for the full behaviour.

## Not in this release {#not-in-this-release}

An intent cannot send commands, cannot act in a tenant that enforces control holds and claims, and cannot act without a person starting it after a review. `ACTIVE` is not used.
