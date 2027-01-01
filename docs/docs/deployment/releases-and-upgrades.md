---
sidebar_position: 4
title: Releases & Upgrades
---

# Releases & Upgrades

Use the [installation guide](./bootstrap.md) to prepare the cluster with `dcctl install`
and create an instance with `dcctl bootstrap`. The [terminal installer](./install-terminal-ui.md)
walks you through the same steps. See [Rolling upgrades](#rolling-upgrades) to move an
instance to a new release.

:::warning Some versions cannot be upgraded into

- An instance built by **`v0.16.0` or any earlier release** cannot be upgraded onto a later one, because it recorded no declaration of what the instance is. See [Upgrading from an older release](#pre-declaration-recreate).
- **`v0.19.0`, for an instance whose event store holds more than 4,000,000 rows not yet compressed**, or a table of more than 500 chunks whose oldest events you cannot remove: its first start rebuilds the event store's keys over those rows and refuses above those bounds. Upgrading from `v0.17.x` or `v0.18.x`, read [its notes](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/docs/deployment/releases-and-upgrades.md#v0190-upgrade) first.

If you are on either, read the matching section before you do anything else.
:::

:::caution Upgrade through v0.23.0
Releases after `v0.23.0` write events in a form that `v0.22.0` and earlier cannot read. Coming
from `v0.22.0` or earlier, upgrade every instance to `v0.23.0` first, and only then to a later
release. See [The event wire format](#event-wire-format).
:::

## Release lines {#release-lines}

Each minor release starts a release line, and its patch releases belong to that line. The three most recent lines have their full notes below, newest first. Older lines have a short entry under [Older releases](#older-releases).

- **[v2.2](#v220-upgrade)**: [v2.2.0](#v220-upgrade)
- **[v2.1](#v210-upgrade)**: [v2.1.0](#v210-upgrade)
- **[v2.0](#v200-upgrade)**: [v2.0.0](#v200-upgrade)

## Versioning model

Every release is a single semantic-version git tag (`vX.Y.Z`). That one version covers
**everything together** — each service image, the operator, the Helm chart, and the
`dcctl` CLI are all published at the same version. There is no per-service version skew to
reason about: a deployment is one coherent number.

Two commands move all of it, and which one moves what follows the thing's **lifetime**.
The operator is one controller per cluster, shared by every instance on it, so
`dcctl install` moves it along with the rest of the cluster's prerequisites. The
configuration document, the chart release and the service images belong to one instance, so
`dcctl upgrade` moves those, one instance at a time. See
[Rolling upgrades](#rolling-upgrades) for the procedure.

- **Stable releases** are `vX.Y.Z` (e.g. `v1.2.0`). The `:latest` tag tracks the most
  recent stable release.
- **Pre-releases** are `vX.Y.Z-rc.N` (e.g. `v1.2.0-rc.1`). These never move `:latest`.

## Pre-1.0 stability {#pre-10-stability}

:::warning This section describes releases before v1.0.0

`v1.0.0` is the first stable release, and the [versioning and upgrade policy](./versioning-policy.md) applies from it. Until **v1.0.0**, any release — including a patch release — may change APIs, schemas, or
behavior without a compatibility shim. This is deliberate: while the data model is still
settling, we prefer a clean cutover to carrying a shim we would have to support forever.

**Every breaking change is called out at the top of that release's notes. Read them before
upgrading.** They are the authoritative list; the version number alone does not tell you
whether a release is safe for your deployment.

:::

Concretely, before v1.0.0 you should expect that a release may:

- **tighten validation**, so a request that previously succeeded is now rejected — usually
  because it was being silently accepted or silently discarded
- **change or remove a GraphQL field**, rather than deprecating it for a cycle
- **alter database schema** in ways that a downgrade will not undo
- **replace the migration baseline outright**, which removes the upgrade path entirely rather
  than merely making it one-way. When that happens the release notes say so at the top, and
  the only route forward is to recreate the instance. `v0.9.0` and `v0.10.0` are such
  releases
- **stop being upgradeable onto from an older instance** for a reason that is not the schema
  at all — the release after `v0.16.0` reads a record of what an instance is that earlier
  releases never wrote, and refuses rather than guessing one
- **refuse an in-place upgrade above a data-size bound** — `v0.19.0` refuses an event store
  holding more than 4,000,000 rows not yet compressed, or a table of more than 500 chunks, and
  says so at the top of its notes

The "upgrade in place with a rolling update" property above describes the *mechanics* of a
rolling upgrade. It is not a promise that your existing API calls keep the same meaning
across a pre-1.0 version bump.

From v1.0.0 this section is replaced by a semantic-versioning compatibility promise: breaking
changes only in a major version. See [Versioning and upgrade policy](./versioning-policy.md).

Because releases are frequent before GA, the **minor** version marks a milestone (a
significant feature or subsystem landing) and the **patch** version carries the ongoing
cadence of fixes and hardening. A patch release is not automatically a low-risk upgrade
during this period — again, the release notes are what tell you.

## Images

Images are published to the public GitHub Container Registry under
`ghcr.io/devicechain-io` — for example `ghcr.io/devicechain-io/device-management`. They are
multi-arch (`linux/amd64` and `linux/arm64`). Services use a distroless nonroot base, so they run
unprivileged with no shell and a minimal attack surface. The console runs nginx without privileges on Alpine.

Because the registry is public, no credentials are required to pull released images.

## Installing a specific version {#installing-a-specific-version}

Download the `dcctl` binary for the tag you want from the
[releases page](https://github.com/devicechain-io/devicechain/releases). Use that tag in
both commands. This example shows a local instance.

```bash
dcctl install local --compact --version "<version>"
dcctl bootstrap local devicechain --host localhost --no-tls --version "<version>"
```

The chart that `dcctl` installs is also published as an OCI artifact. Its chart tag
omits the leading `v` in the release and image tag.
[Artifact Hub](https://artifacthub.io/packages/helm/devicechain/devicechain) lists the
published chart versions, default values and templates.

## Upgrading an existing Helm installation {#chart-only-upgrade}

Use this procedure only for an instance already installed directly with Helm, and only to move
between v1 releases. For new instances, follow the [dcctl installation guide](./bootstrap.md).

`dcctl upgrade` requires an instance declaration and configuration written by
`dcctl`. For an existing Helm installation, keep its Helm release and values.

**Upgrade from v1.18 to v2.0 with `dcctl`.** An instance installed directly with Helm has no supported in-place upgrade to v2.0. Do not run `helm upgrade` to v2.0 against it: that neither stops the v1.18 services first nor creates the new database logins.

Before running `helm upgrade`, check the PostgreSQL connection budget for the rollout.
Starting with v1.16, budget one additional connection per AI inference or outbound connector
pod per PostgreSQL shard group for usage receipts. Add these connections to the live pool
capacity of all pods that can run concurrently, including old and new pods during the
rollout. Make sure the login connection limits and the server's `max_connections` both
have room for the resulting peak before starting the upgrade.

If an existing `full` release lacks the connection budget for `automation`, clear
`profile` and provide an explicit `enabledFunctionalAreas` list that omits `automation`
in the values you carry forward.

Use the chart from the target release. The example uses release `dc` in the `default` release namespace. Substitute the name
and release namespace of your existing Helm release.

```bash
helm get values dc -n default -o yaml > dc-values.yaml

helm upgrade dc deploy/helm/devicechain \
  -n default \
  -f dc-values.yaml \
  --set-string image.tag="<new-version>"

rm dc-values.yaml   # this file holds your instance's secrets
```

:::warning Carry the values forward — `--set image.tag=…` on its own will not work
Helm's rule is the trap. An upgrade that passes **no** values at all reuses the ones already
in the release. But the moment you pass *any* value — including the single `--set` that
changes the version, which is the whole point of an upgrade — Helm starts from the chart's
defaults instead, and everything you set at install time is gone. That includes the instance
root key, without which the stored secrets of a running instance cannot be read.

When Helm writes the configuration Secret, the chart refuses to render without the root key. For example, the v1.18 chart reports this error.

```
instance.config.infrastructure.secrets.rootKey is required when Helm writes Secret dci-devicechain-config entry instance. Supply a base64-encoded 256-bit key there so v1.11 pods can start, and keep the deployed key unchanged on upgrade.
```

`--reuse-values` also works, but it silently keeps stale entries when the chart's own
defaults move between versions, so prefer writing the values out and passing them with `-f`,
where you can see them.
:::

:::caution If the instance config comes from a Secret you manage
An install that mounts its instance config from a Secret the chart does not write — set with
`instance.existingSecret`, the pattern External Secrets and sealed-secrets produce — must pass the target chart's checks. If a check fails, `helm upgrade` **refuses to render** and leaves the release untouched.

- **The Secret must be named `dci-<instance.id>-config`**, in the instance's namespace. Any
  other name is refused, because `dcctl` reads the config back by exactly that name to decide
  whether an instance already exists, and treats a missing Secret as a fresh install — a
  re-run would mint a new root key and new database and broker credentials over a live
  instance. If your Secret is under another name, create it again under this one (an
  External Secrets `target.name`, a sealed secret's `metadata.name`) before you upgrade.
- **`instance.existingSecretChecksum` is required**: the sha256 of the document under the
  Secret's `instance-runtime` key, as 64 lowercase hex characters. During an upgrade Helm looks up both Secrets to check the root key, but checks only the format of the checksum. Changing the checksum restarts the pods so they pick up the new config. With a stale checksum, a credential change can succeed while the pods keep using the old credential. Recompute it whenever the document changes:

  ```bash
  kubectl get secret "dci-<instance.id>-config" -n "dci-<instance.id>" \
    -o jsonpath='{.data.instance-runtime}' | base64 -d | sha256sum | cut -d' ' -f1
  ```

- **`networkPolicy.externalConfigPorts` is required while `networkPolicy.enabled` is on**,
  with keys `nats` and `rdb` restating the broker and database ports your document names.
  The chart would otherwise take them from its own defaults, and a port that disagrees
  silently blocks the services' own egress — which presents as a broker or database outage.
- **`metrics.natsBrokerHost` is required while both `metrics.enabled` and `metrics.natsPodMonitor` are on** — the
  broker's hostname as your document names it (the short Service name for a broker in this
  instance's namespace, `<service>.<namespace>` for one elsewhere). It decides which
  namespace the PodMonitor watches; a default that does not match monitors nothing. Or set
  `metrics.natsPodMonitor=false`.
- **`instance.existingRootKeySecret` is required**: set it to `dci-<instance.id>-root-key`, a
  Secret in the instance's namespace whose `rootKey` entry holds the instance's original
  base64 256-bit key. Keep that same original key in the `instance` entry of the
  `dci-<instance.id>-config` Secret as well; the render is refused when the two differ or
  either is missing. Never replace the key on an upgrade.

- **Omit `infrastructure.secrets.rootKey` from the `instance-runtime` JSON.** Keep the original `instance` entry so v1.11 pods can still start.
- **Supply device-management's migration Secret.** `dci-<instance.id>-config-device-management-migrate` must exist before the upgrade, with the instance document reduced to `persistence.rdb` under the key `instance`. Set `instance.areaMigrateConfigChecksums.device-management` to the SHA-256 of that entry. Charts for v1.18 and earlier do not ask for it.
- **If you enable `automation`**, create its database login and set `instance.areaDatabaseSecrets.automation` to the login Secret's name. Put the reduced runtime config in `dci-<instance.id>-config-automation` and the database config alone in `dci-<instance.id>-config-automation-migrate`. Set `instance.areaConfigChecksums.automation` and `instance.areaMigrateConfigChecksums.automation` to the SHA-256 of each Secret's `instance` entry, respectively.

Match the target chart's configuration. Include `infrastructure.shutdown` and the token audiences the chart derives under `infrastructure.tokenAudience`. Omit `infrastructure.aiInference` if you do not deploy that area. Omit disabled tracing and empty `infrastructure.egress.devAllowedDestinations` too.
:::

<a id="zero-downtime-upgrades"></a>

:::caution Two more things for a chart-only install
- **With `instance.existingSecret`, create any `instance.configMountSecret` copy yourself.** The chart does not stage it, and `dcctl upgrade` does not apply to a chart-only install. Leave the value empty unless you have made a versioned copy named `dci-<instance.id>-config-mount-` followed by 16 lowercase hex characters.
- **Remove `DC_POD_UID`, event-management's `DC_REPLAY_WRITER_ROLLOUT` and notification-management's `DC_NOTIFICATION_ROLLOUT` from `extraEnv` before you upgrade.** The chart sets these variables itself, and a release that sets any of them fails to render and names the entry.
:::

## Rolling upgrades {#rolling-upgrades}

For each release, run `dcctl install` once for the cluster and `dcctl upgrade` for each instance. Advance one minor release at a time. Skipping one with `--allow-skipped-minor` is unsupported.

**Plan a service pause for [the upgrade from v1.18 to v2.0](#v200-before-upgrade).**

1. Use the approved v1.18 release on every instance. Go to v2.0 first, then to any later v2 release.
2. On v1.18, if Instance storage switched from `v1beta1` to `v1`, run `dcctl instances rewrite-storage --kube-context "<context>"` with that release’s `dcctl`. Check for proof that the rewrite finished or that storage started at `v1`.
3. Set `functionalAreas.user-management.unscopedClientCredentials` to `enforce` with v1.18 `dcctl`. Wait for all user-management replicas and all other services to finish updating on every instance before running v2.0 `dcctl install`.
4. Review the pause for each instance. Accept it at the prompt or pass `--accept-major-pause`.

:::warning Planned service pause
The API and console will be unavailable. Check interrupted writes before retrying.
Only publishes that reach the broker's bounded capture storage can be retained. A full buffer or leader change can lose acknowledged messages. MQTT QoS 0 is best effort. New connections and reconnects can fail.
HTTP ingest and LoRaWAN webhooks are not accepted or stored during the pause. The pause does not buffer LwM2M, external MQTT or Sparkplug.
:::

For rolling upgrades within a major release, check which services can stay available.
An area with multiple replicas can keep serving if its pods roll one at a time.
Notification management stops all old pods before starting their replacements. Notification
delivery and the notification API pause during that gap, even with multiple replicas.

Five other exceptions are documented below: the durable-ingest cutover, which is still an ordinary
upgrade but has a visible side effect; **`v0.9.0`, `v0.10.0` and any instance built by
`v0.16.0` or earlier, which cannot be upgraded into at all**; and **`v0.19.0` for an instance
whose event store holds more than 4,000,000 rows not yet compressed**, or a table of more than
500 chunks whose oldest events you cannot remove ([Check the row count](https://github.com/devicechain-io/devicechain/blob/v0.19.0/docs/docs/deployment/releases-and-upgrades.md#v0190-row-count)).
Check the release notes for the version you are moving to before running it:

```bash
dcctl install local --compact --version "<new-version>"
dcctl upgrade local devicechain --version "<new-version>"
```

Run both commands with the target release’s `dcctl`. An older cluster install blocks `dcctl upgrade`. Repeat the original install settings, such as `--ha` or `--compact`. While instances run, it refuses changes to those modes but allows `max_wal_size` changes because they only require a reload; see [Re-running install](./bootstrap.md#re-running-install).

On an existing cluster, both commands check the live Instance CRD, even with `dcctl upgrade --dry-run`. Before switching storage from `v1beta1` to `v1`, the v1 installer requires a verified control-plane snapshot receipt for that CRD's UID. If the declaration's image registry, image version, profile or extra areas change after planning, review the change and rerun the upgrade from the current declaration.

:::note What has been measured
The upgrade has been rehearsed by hand on a local cluster: an instance installed with `--ha` was upgraded
in place with MQTT traffic running (four devices publishing at QoS 1, 20 messages a second between them,
with `infrastructure.nats.mqttFailClosed` off, as it is by default), its broker rolled twice, and devices
reconnected after each roll. In one rehearsal every message the broker had acknowledged was still stored
afterwards (11,009 of 11,009). In another, 11 of 11,262 acknowledged messages were lost, all of them while a
broker server restarted and the MQTT capture stream changed leader. With `mqttFailClosed` off, expect a
short window of loss like this at every broker roll, at any rate of traffic; see
[MQTT, the platform broker](../reference/transport-matrix.md#mqtt--the-platform-broker). The rehearsals
are manual. The release gate also starts a bulk change before the upgrade and checks that it finishes successfully afterwards.

An upgrade under sustained production load, on a cluster of production size, has not been
measured, so DeviceChain does not promise an upgrade without interruption. Plan for a short
interruption in areas with a single replica, in notification management and at each broker restart.
Without `--ha` the single broker server restarts and the broker is unavailable meanwhile.
A device that sends while it is disconnected must retry.
:::

A release is one version across the service images, the chart, the operator and `dcctl`.
The two commands split it by what each thing belongs to:

**`dcctl install` moves the cluster.** The operator — its namespace, CRDs, RBAC and
controller — is applied from manifests embedded in `dcctl`. It is not part of the Helm
chart, so nothing inside the chart can reach it. The whole rendered stream is applied rather
than just the controller's image, because the CRDs are in it: a schema left at the version
the instance was bootstrapped at silently discards any field a later release added. This
command also moves the rest of the cluster's shared prerequisites; see
[Install the cluster](./bootstrap.md#install).

**`dcctl upgrade` moves one instance.** If you change alert routing, it also publishes the new routes to every instance in the cluster. For the instance you upgrade, it updates:

1. **the instance's infrastructure**: its message broker (NATS) and its event store, applied
   from the OpenTofu configuration this release ships, so a release that changes either reaches
   existing instances and not only new ones. See
   [What an upgrade applies to the infrastructure](#upgrade-infrastructure);
2. **the configuration document** every service reads its credentials and endpoints from,
   recomposed from this release's chart and written by `dcctl`, which owns it;
3. **the Helm release** that runs the services, which rolls them onto the new images and
   waits for each area to finish. The v1.18 to v2.0 upgrade stops all services first.

**Order matters, and the upgrade checks it.** The operator is what the instance's
declaration is defined by, so it has to be at the new release before an instance is moved
onto it. `dcctl upgrade` reads the operator the cluster is carrying and **refuses** an
instance whose cluster has no operator at all, or whose operator is identifiably a
different release's — naming the install command to run first. It does not apply the
operator itself: on a cluster holding several instances that would move every other
instance's controller as a side effect of upgrading one, silently.

There is one case the operator check lets through with a warning rather than refusing. `dcctl install`
stamps the definitions it applies with an identity; an operator put on the cluster **by hand**
carries none, and `dcctl` cannot tell a deliberate hand-install from one an older `dcctl`
overwrote. Rather than overrule a choice it cannot see, that check prints a note naming the
install command and continues. If you did not install the operator by hand, treat that note
as the refusal it would otherwise have been and run `dcctl install` before going further.
The separate install check still applies. An interrupted install can leave a record marked as in progress. Finish `dcctl install` before upgrading.

**The upgrade also checks the last completed install.** An operator's definitions can stay the same across a release while its controller changes, so the operator check alone cannot tell that `dcctl install` was skipped. `dcctl upgrade` therefore also reads the install record in the cluster, which names the `dcctl` version that last finished `dcctl install`, and **refuses** when that is older than the `dcctl` doing the upgrade, when an install started and did not finish, or when the cluster has no usable record. The refusal names the install command to run first and leaves the cluster unchanged. Running the upgrade again at the version that was installed is not refused, and neither is a cluster installed by a newer `dcctl`. Development builds without a release version skip this comparison. From this release, a plain `dcctl upgrade` with a newer patch release of `dcctl` also needs `dcctl install` first.

Run both commands with the target release's `dcctl`. Each refuses a different release in `--version`, even on a mirror, because it uses the chart and infrastructure configuration shipped with the binary. The install record identifies the binary that ran the install. **Downgrades are refused**, even with an older binary. Move forward to a fixed release or restore a backup with the current `dcctl`. Without `--version`, an upgrade starts from the declared version. It refuses a newer declaration and, from v1.16, replacing pinned images with tags (see [v1.16.0](#v1160-before-upgrade)). Neither refusal has an override. For v2, the target version and registry must match the release manifest in `dcctl` even if you omit `--version`.

Run either with `--dry-run` first to see what it would move. Check the context `dcctl upgrade` reports. It refuses a `--kube-context` that conflicts with the instance record. If the record is unreadable, supply the context explicitly. If both are absent, it guesses `kind-<instance>`.

:::warning Upgrade the platform before the edge agents
An edge agent on the [gateway uplink](./edge-services.md#gateway-identity) publishes in the gateway namespace. A platform whose `event-sources` does not know that namespace, running with `infrastructure.nats.mqttFailClosed` on, acknowledges those messages at the broker and drops them, and nothing on the agent shows it. Finish upgrading the cluster and every instance (every replica of `event-sources` and `device-management`, and the broker's grants) before you restart any agent on a version that uses it. An agent whose broker has not been upgraded cannot subscribe to its notices and does not report its uplink connected.
:::

:::tip Credentials an upgrade reuses
`dcctl upgrade` keeps what the instance is running on: the database owner passwords, the
broker's authority and individual logins, the cross-service secret, the secret-store root key, and —
where the cluster runs them — the monitoring dashboard's admin password and the in-cluster
backup store's credential. An upgrade can create database and broker logins and keys. It can also retire the shared broker login.

This is verified rather than asserted. An upgrade of a running instance was checked by
comparing a digest of every one of those credentials before and after, and the only thing
that had changed was the image tag — on every service, the console and the operator.
:::

:::warning An upgrade is not a way to rotate credentials
An upgrade keeps the root key. You can replace LwM2M keys and Sparkplug passwords by supplying new files. Several credentials still have no supported rotation procedure.
:::

:::note It moves a version, not an instance's shape
The profile, the topology and the enabled functional areas come from the instance's own
declaration — what `dcctl bootstrap` recorded in the cluster — not from flags typed here.
Changing what an instance *is* is a different question with different answers: raising the
replica count, for one, does not re-replicate messaging streams that were created at the old
one. To add a functional area to a running instance, use
[`dcctl enable-area`](./bootstrap.md#enable-area), which records it in that declaration.

Services run their own database migrations. The upgrade can create database roles and adjust connection limits. It keeps the existing JetStream and event store volume sizes.
:::

### Operator tuning is carried {#upgrade-tuning}

An upgrade does not change an instance's shape, but it does keep the tuning you gave it. A values file passed to `dcctl bootstrap --values` or `dcctl upgrade --values` is recorded on the instance and applied again by later upgrades until you replace it with another `--values` file; `--reset-values` removes it. See [Tuning an Instance](./tuning-an-instance.md).

The fail-closed MQTT acknowledgement is carried the same way: `--mqtt-fail-closed` on `dcctl bootstrap` or `dcctl upgrade` is recorded on the instance, and an upgrade that omits the flag keeps what was recorded, on or off. See [fail-closed MQTT](./observability.md#mqtt-fail-closed).

### Provisioned credentials are carried {#upgrade-provisioned-credentials}

Credentials you gave `dcctl` with a file, the [LwM2M pre-shared keys](./edge-services.md#lwm2m-identities) and the [Sparkplug broker passwords](./edge-services.md#sparkplug-sources), are kept in Secrets that `dcctl` writes itself, outside the Helm release. An upgrade reuses them unless you replace or withdraw them. It can read older keys from Helm values. The first upgrade of an instance provisioned with LwM2M keys by an earlier version moves them into their own Secret before the release changes; the earlier revisions in Helm's history still hold the old values, so rotate the keys afterwards if that matters to you. For `lwm2m-ingest`, `dcctl` carries forward `config.security.identities`. For `sparkplug-ingest` it carries forward `config.sources`. Both keep permitted `extraEnv` entries. Put other settings in a [values file](./tuning-an-instance.md) given with `--values`. Removing a key, or a whole Secret on a withdrawal, waits until the release has succeeded, so a failed upgrade never leaves a pod that is still running without a key it reads when its container restarts; if the release succeeds and only that cleanup fails, `dcctl` warns with the command that finishes it.

### What an upgrade applies to the infrastructure {#upgrade-infrastructure}

Before it moves the services, `dcctl upgrade` applies the instance's OpenTofu configuration,
the same one `dcctl bootstrap` applied when it built the instance. That configuration holds the
instance's NATS servers and its event store: the database's image, settings and placement, and
its backup and archive configuration. The upgrade plans first and prints what will change; with
`--dry-run` it prints the plan and stops. It needs `tofu` on `PATH`, as a bootstrap does, and
preparing the configuration asks the provider registry (or your mirror) for its providers; a
dry run does that too, in the local working directory it plans in.

It reuses credentials with the exceptions described above. The JetStream
volume and the event store's volume keep their sizes. When this release creates a different
size for new instances, the upgrade says so, and
[Event store volume](./bootstrap.md#event-store-volume) shows how to grow one yourself. The event
store keeps the path it archives under, and a store that was restored keeps the archive it was
restored from.

The following checks stop the infrastructure apply. Planning may already have updated local files.

- **The plan would recreate the broker or event store Helm release because its state is missing.** The configuration's state lives in
  `~/.devicechain/instances/<instance>/` on the machine that bootstrapped it. Run the upgrade
  there, or copy that directory first. It holds credentials, so keep it private (mode `0700`).
- **The plan would delete or replace a managed resource**, such as the broker
  or the event store. Replacing a `terraform_data` check only reruns the check. The refusal names the resource. The release notes explain how to
  move. This applies to the resources the configuration manages. Removing an object inside a managed resource
  appears as a change to that resource.
- **The plan would shorten the event store's recovery window, or stop declaring an analytics
  reader**, that nothing this upgrade reads declares. Those are values set by hand, and applying
  without them would prune backups or leave a reader's password unmanaged. Declare them as
  described below and run the upgrade again.
- **The plan would switch the event store's backups off.** No declaration gets this through:
  `dcctl` decides whether backups are on from how the cluster was installed. `--skip-infrastructure`
  skips the event store changes in the plan, subject to the restrictions below.
- **The broker or the event store is not healthy before it starts**, such as a server that is
  not ready or a store mid-failover. Bring it back first. If a broker update stalled between revisions, only an apply can change the target settings. The upgrade explains this in the plan, applies the settings and waits for the update to finish. A missing server on an otherwise uniform revision still blocks the upgrade. If you removed the StatefulSet to expand storage, the upgrade can recreate it once the pods and volumes pass readiness and expansion checks.
- **The plan changes the event store's image and its settings together** on a store of more
  than one instance, which the database operator refuses. The refusal gives the order to apply
  them in.

`--skip-infrastructure` skips the OpenTofu apply for the broker and event store. Certificate renewal still runs and can restart the broker. If MQTT is exposed, omit this flag or run a separate upgrade with `--mqtt-exposure none` first.

**Values you set on the configuration yourself.** An upgrade applies the configuration with
`dcctl`'s values, as a bootstrap does. A value is kept when it is declared in a
`terraform.tfvars` or `*.auto.tfvars` file beside the instance's state, in
`~/.devicechain/instances/<instance>/infra/instance/`, or in a `TF_VAR_<name>` environment
variable: OpenTofu reads both on every apply `dcctl` runs. A value passed by hand with `-var` is
not kept. The values operators are told to set this way include `backup_retention_tsdb`,
`timescale_analytics_readers` (see [SQL and BI access](../guides/sql-and-bi-access.md)) and the
broker's `nats_cpu_request`, `nats_memory_request` and `nats_memory_limit`. A broker request or
limit the upgrade would lower is printed as a warning with the plan.

This works only for a variable `dcctl` does not pass itself, because OpenTofu lets a `-var` on the
command line override those files and `TF_VAR_`. Examples include the following settings.

- **for an instance installed with `--compact`**, the broker's `nats_cpu_request` and
  `nats_memory_request`, and the sizes of its volumes. Setting those requests in
  `terraform.tfvars` has no effect on a compact instance. A size preset can supply both requests and `nats_memory_limit` unless you set them yourself.
- **from the cluster settings**, `enable_database_backups=false` when backups are off, `backup_snapshot_class` when set and database node placement on every apply. Use `dcctl install` to change these settings.

The upgrade's warnings and refusals say which case a value is in.

What a running instance sees:

- **NATS servers restart when their settings change.** Under `--ha` they restart one at a time;
  each is Ready before the next stops. Without `--ha` the single server restarts and the broker is unavailable
  while it does, usually about a minute. Services and devices reconnect on their own; publishes
  made meanwhile are refused. If the node has no room for the server's new requests, the server
  stays `Pending`: under `--ha` the other two keep serving, but without `--ha` the broker stays
  **down** until there is room, and the upgrade fails after up to 15 minutes saying so.
- **The device authentication callout is encrypted, and its keys move.** A device's password used to
  cross the broker in the clear to any service that listened for it. With authentication on, `dcctl upgrade` creates a
  Secret named `dci-<instance>-callout`. It passes the signing and encryption seeds to `device-management` alone through environment variables. The instance configuration keeps just their public halves. When encryption is pending, the upgrade applies the broker in two steps so devices keep
  connecting: the services roll first onto a responder that reads both encrypted and unencrypted
  requests, and only then is the broker applied again with encryption on. That second step is one
  more rolling restart of the NATS servers. Devices connected through the server that restarts
  reconnect on their own, within seconds under `--ha`; without `--ha` the broker is unavailable for
  the usual minute. If the second step fails, devices keep connecting, and running
  `dcctl upgrade` again finishes it.
- **Everyone signs in once more, and the sign-in state moves to an account of its own.** Refresh
  tokens, OAuth authorization codes, single sign-on records and the sign-in throttle used to live in
  the NATS account every service shares, where any service login could read them or copy them into a
  stream of its own. `dcctl upgrade` creates the login if needed and keeps its password in the Secret `dci-<instance>-identity`,
  which supplies `DC_NATS_IDENTITY_PASSWORD` only to `user-management`. The broker gets a separate
  `IDENTITY` account that only that login can enter and that shares nothing with the other account.
  The old buckets are **deleted, not copied**: their tokens were readable by every service, so
  carrying them over would keep the exposure alive. Every session from before the upgrade ends, so
  people sign in again in the console and dashboards, and MCP and OAuth clients authorize again.
  Access tokens already issued keep working until they expire, 15 minutes by default. While
  `user-management` rolls, a sign-in or token refresh that reaches a pod still on the previous release
  can fail with an error for a few seconds; it succeeds when retried. Nothing is lost
  silently: `user-management` logs the buckets it deleted the first time it starts, and `dcctl
  upgrade` says so when it finishes. The broker restarts once, one server at a time under `--ha`, to
  add the account. `user-management` refuses to start if the instance says the account exists and its
  password is missing, rather than fall back to the shared account.
- **Broker logins have separate permissions.** Until now every service signed in to the message
  broker with one shared login, so any pod could present, and any leak of its configuration exposed,
  the credential of all of them. With authentication enabled, `dcctl upgrade` creates separate logins for areas that use the broker, for administration and for replay. Each has a Secret named `dci-<instance>-nats-<principal>`. `mcp`, `ai-inference` and `automation` need no broker login. Replay uses `event-replay` and `event-replay-resolver`. Each login is held to what it uses, and no more: the streams it writes, the
  consumers it reads under (named exactly, so one area cannot rewrite, take messages from or
  acknowledge another's), the key-value buckets it opens, and its own reply
  subjects. A login can no longer publish into another area's streams, write another area's cache, or
  subscribe to another area's replies. The grants are generated from the same declarations the
  services are checked against, so they cannot fall behind what a service does. The shared login stays in place beside the new ones through this
  upgrade, with the permissions it always had, so services that have not restarted yet keep connecting;
  while the shared login remains in the configuration, a pod can still present it. **It still offers no protection against a compromised service.** Run `dcctl upgrade` again without `--skip-infrastructure` to retire it. The last run must have finished in `Ready`, all login Secrets and broker users must already exist and the deployed release must include the broker administrator Job. Only then does the upgrade remove the shared login from the broker and from the
  instance configuration, with one more broker restart, and its closing summary says which phase ran
  (or why it did not retire the login). A new instance never has a shared login. Once it is retired,
  rolling back to an earlier release is not supported: run the newer `dcctl upgrade` again instead. Two grants are wider by design: event-sources keeps update rights on the broker's MQTT
  stores, and user-management can purge a deleted tenant's data across every stream, except for the
  consumers event-sources keeps its acknowledged-message durability on. An installation that runs the chart without dcctl and
  brings its own broker can print the same grants with `dcctl broker permissions`. The broker
  restarts once, one server at a time under `--ha`, to add the users. An area refuses to
  start if the instance says the logins exist and its own is missing, rather than fall back to the
  shared one. Existing logins are never replaced: an upgrade creates only the ones that are absent.
- **Streams and buckets are now created by one administration login, before the services roll.** A
  stream's configuration decides what is stored under which subject, so letting every service create
  and change the streams it uses meant any one of them could reshape a stream to capture or forge
  messages. The chart now runs a job, `<instance>-broker-admin`, before every install and upgrade
  (a Helm pre-install and pre-upgrade hook). It signs in with the broker administration login, which
  no Deployment mounts, and does what every service used to do for itself at start: it creates what is
  missing, restores subjects, duplicate windows and discard policy, checks before lowering size limits and increases replication where needed. For the one capture stream an older release created with a different retention, it
  waits for its reader to drain it before recreating it as declared. That wait can take a few minutes.
  Each service checks that the streams and buckets it opens match the release.
  It refuses to start and names the stream and the difference if one
  is missing or wrong. If the job fails, the upgrade fails before any service rolls, and `dcctl upgrade`
  prints the job's log; the services of the previous release keep running. `dcctl broker reconcile
  <instance>` runs the same job again, which is also how to recover a stream or bucket deleted by hand.
  Area logins have limited management rights. event-sources manages the broker's own MQTT stores. user-management can delete the old sign-in buckets and manages the new ones in the dedicated account. event-processing's
  replays of the resolved-events stream (its catch-up after a restart, the live-gap fill and the rule
  preview) now read the stream by sequence, which creates no consumer on the broker, so no area holds a
  right over another area's consumers on a message stream; the administration job turns on the
  stream's direct reads for this. Two behaviours change with it. The cache buckets' lifetime is now fixed at five minutes, because the job creates them
  and no longer asks each service; the device-management cache time-to-live settings bound only how long a
  replica holds an entry in its own memory. And a replica count raised in the instance configuration takes
  effect when the job runs, at the next upgrade, rather than at every pod restart. A pod of the previous
  release that restarts after the broker was updated but before the job has run is refused when it tries
  to reconfigure a stream; roll forward and it starts. An installation that runs the chart without dcctl
  needs the namespace and the administration login's Secret in place before the first install, because
  the job runs before the chart creates anything; it can switch the job off with `brokerAdmin.enabled=false` and
  create the streams and buckets itself with the `dc-broker-admin` image.
- **The event store restarts when its pods change**, for example for a new image or placement.
  A settings-only change reloads without a restart. Under `--ha` the standbys restart first, then
  the primary role switches to one of them. Without `--ha` the one instance restarts and
  event-management cannot store events until it is back. The events wait on `resolved-events`. During a detected outage the writer leaves them unacknowledged until the store responds. Other retryable errors still have a delivery limit.
- **The two can restart at the same time.** They are applied together, and the upgrade waits for
  both to report healthy before it moves the services.

A release that changes the event store's image now reaches existing instances through this
step: their instances restart onto it. The release notes for such a release say what else it
needs.

#### The broker's leadership is evened out {#upgrade-broker-leadership}

Rolling the broker's servers leaves the one restarted last leading no streams or consumers while the others
lead everything, and at a measured load that roughly doubled publish acknowledgement latency. After the
services finish updating, `dcctl` compares the broker pod IDs before and after the upgrade. If they differ or it cannot verify them, it asks each eligible stream or
consumer leader to hand over to a replica that is up to date. It prints how many each server leads before and
after. Moves run one at a time, each waiting for the new leader to be current before the next. The step is bounded and best effort: if it cannot finish it warns and the upgrade still succeeds.
Streams that hold device data already acknowledged to the device are deliberately never rebalanced: the broker's MQTT streams, the device capture stream and every stream an ingest service writes. A leader change on them has lost messages that devices had been told were safe, so no latency gain is worth it and there is no option to include them. Their load can stay uneven even after a broker restart.
Before balancing, `dcctl` tries to put the resolved-events leader on a different server from the device capture, inbound and `$MQTT_msgs` leaders. Balancing alone could leave them together. The summary lists the leaders for these streams: the resolved stream reads "separated"; "SHARED" when no current replica sits on a free server (fewer servers than such streams, a free server that holds no replica of it as with five servers at three replicas, or replicas that are behind); "NOT CONFIRMED" when the move failed or was skipped. The capture, inbound and `$MQTT_msgs` leaders never move during balancing. The summary flags any that share a server. They can still share it after the next broker restart.
`dcctl broker rebalance <instance>` runs the same step on demand, for a broker restarted some other way.

### What else an upgrade checks {#upgrade-checks}

Two things ride along with it, because a version bump is the thing that reliably happens to a
live instance and a calendar is not.

**The broker's certificate.** The messaging broker serves a certificate valid for a year,
issued by an authority `dcctl` mints at bootstrap and keeps in the cluster. An upgrade
re-issues that certificate when it is inside its last 30 days, or when it no longer covers
every name the brokers dial each other by or the external MQTT hostname (`--mqtt-host`). Scaling up or adding a hostname can affect a
certificate that is otherwise still comfortably in date. The re-issue is under the **same**
authority, so nothing has to re-trust anything. When only the certificate changes, the broker
is **not** restarted: it swaps the certificate in place, and the upgrade then waits, up to five
minutes, until every broker reports the new certificate's expiry. If a broker has not switched
in that time, the upgrade warns and restarts the brokers so none is left serving the old
certificate. The brokers are restarted straight away when more than the certificate changed:
the authority, or the number of servers. When the upgrade also changes the broker's image or
configuration, the brokers are rolled by that change in any case. Outside those conditions the
check runs and does nothing.

That certificate is minted and renewed by `dcctl`, not by cert-manager, which issues the
instance's web certificates and has no part in the broker's. The broker's certificate is in
the `dc-nats-tls` Secret of the instance namespace, and `dcctl upgrade` is what rewrites it. A
broker handed a new certificate under the same authority serves it to new connections without
reloading its configuration, so the MQTT sessions it already holds are not dropped by the
certificate change. A restart the upgrade does make is an ordinary rolling restart, one broker
at a time, and reconnects devices the way any broker roll does.

An instance bootstrapped before `dcctl` kept that authority cannot have its certificate
re-issued in place. Recreating the instance mints a fresh authority and certificate. If the certificate lacks a required MQTT host and the signing authority is unavailable, the upgrade stops. Restore the signing authority or disable MQTT exposure with `--mqtt-exposure none` and retry.

**The root-key escrow.** After a successful version upgrade, `dcctl` compares the fingerprint in the escrow file with the fingerprint of the running root key. It can do this **without a passphrase** because the fingerprint is in the file header. Supply the passphrase to check that the file actually opens and recovers that key.

| What it finds | What it does |
|---|---|
| The fingerprint matches | Keeps the file. Reports whether it verified the key, lacked a passphrase or failed to open the file. If verification fails, check the passphrase or move the file aside and rerun with `--escrow-passphrase-file` |
| The fingerprint names a **different** key | Warns loudly. It most often belongs to an earlier instance of the same name, and restoring from it would recover a cluster that cannot read its own secrets |
| There is no artifact | Writes one, if you passed `--escrow-passphrase-file` (or set `DCCTL_ESCROW_PASSPHRASE`). Otherwise it warns that the only copy of the root key is inside the cluster |

This is how an instance first created with `--no-escrow` gains an escrow later. None of these
outcomes fails the upgrade: an escrow problem is about a future disaster and the upgrade in
front of it is about the running instance, and an operator who cannot upgrade will work around
the check rather than fix it.

:::note The instance half used to be a `helm upgrade`
The procedure was: write the current release's values to a file with `helm get values`, pass
them back with `-f` alongside the new image tag, delete the file because it held your
secrets, and then move the operator separately.

That dance existed only because the Helm release was where the instance's generated
credentials lived, and Helm starts from the chart's defaults the moment you pass it any value
at all — so an upgrade that did not carry them forward by hand lost them. `dcctl` owns the
configuration document now, the release no longer holds those credentials, and the step that
told you to write your secrets to a file simply goes.

The gap that form left open was an upgrade stopping after the `helm` half, leaving the new
services running against the controller the instance was first bootstrapped with —
indefinitely, and with no error to say so. That is what the refusal above closes: the two
commands are still two, because the operator belongs to the cluster and the release belongs
to the instance, but `dcctl upgrade` now reads which operator the cluster is carrying, and
says so — refusing where it can tell the two apart, and warning where it cannot.
:::

What makes the rollout safe:

- **Surge-before-terminate.** Deployments default to a `RollingUpdate` strategy with
  `maxUnavailable: 0` and `maxSurge: 1`, so a new pod must pass its `/readyz` readiness
  probe **before** an old pod is removed, and capacity never dips during the rollout. Four
  areas ship with `strategy: Recreate` and one replica instead, because only one of their
  pods may serve at a time: `event-processing` (the rule engine is a single writer), `mcp`
  (a client's session lives on the pod that opened it), `sparkplug-ingest` (one Sparkplug
  Host per pod) and `lwm2m-ingest` (one CoAP/UDP socket per pod). For those, every old pod
  stops before the new one starts, so a rollout has a brief gap by design — and the chart
  refuses `Recreate` with more than one replica. From v1.17, `notification-management` also
  always uses `Recreate`, at any replica count, so alarm notifications pause while it is replaced.
- **Graceful shutdown / connection draining.** When a pod is asked to terminate it first
  reports "not ready" (so the Service stops routing new requests to it), waits a short
  drain window for that change to propagate, and only then finishes in-flight work and
  shuts down. Configure the window with `shutdownDrainSeconds` (default `5`), kept safely
  under `terminationGracePeriodSeconds` (default `30`). The two are one budget and the
  services check it: the drain may take at most **half** the grace period, because the
  window only waits — finishing in-flight requests, draining the broker consumers and
  closing the database pool all happen after it, and the kubelet sends SIGKILL when the
  grace period expires whether or not that has finished. A larger window is refused when
  the service starts (and by `dcctl bootstrap` before it installs anything), not
  discovered when a pod is already shutting down. Set `shutdownDrainSeconds: 0` to skip
  the drain entirely, which suits a single-instance run with no Service to be pulled out
  of.
- **Coordinated schema migrations.** Services run database migrations under a database-level
  lock, so when several replicas start at once exactly one applies migrations and the rest
  wait — no races, no duplicate DDL.

:::tip Run at least two replicas in production
To keep serving during a rolling upgrade, run `replicas: 2` or more per area that supports it. The default `RollingUpdate` starts a replacement before stopping the old pod even with one replica. Allow for a gap if the old pod stops first. Set replicas globally with `--set replicas=2`, or
per area under `functionalAreas.<area>.replicas`. The four single-pod areas above are the
exception: `mcp`, `sparkplug-ingest` and `lwm2m-ingest` refuse more than one replica under
any strategy, and `event-processing` takes a second replica only as a warm standby, with
`strategy: RollingUpdate` alongside it. Otherwise the chart refuses to render and explains why. Override the global count for each enabled area that requires one replica. When `podDisruptionBudget.enabled` is true (the default), the chart creates a `PodDisruptionBudget` for each multi-replica area. The default `maxUnavailable: 1` limits voluntary evictions during node drains.

Rate ceilings are enforced by each replica separately, so two replicas of `event-sources`,
`outbound-connectors` or `ai-inference` can admit up to twice a tenant's ceiling. See
[Governance](../concepts/governance.md#per-replica).
:::

### The event wire format {#event-wire-format}

A device event normally travels through `inbound-events` as received and `resolved-events` after it is matched to a device. Broker MQTT capture adds `device-events-capture` before those streams. `infrastructure.messaging.wireFormat` in the
instance configuration sets how those messages are encoded:

| Value | Encoding |
| --- | --- |
| `compact` | **The default from `v0.24.0`.** Each time as a count of nanoseconds and each device credential's seal in binary. About a third smaller per message, which means less broker disk, network and retention used per event. |
| `legacy` | Each time as text and each seal in its text form, byte for byte what `v0.22.0` and earlier wrote. `v0.23.0` writes it by default. |

An empty string selects `compact`. Any unrecognized value, including `Compact`, is refused: the service does not start, and its log names the key. Set it in the mounted configuration, alongside the [log level](./observability.md#the-log-level). The `dcctl` values file accepts the envelope switches but excludes `wireFormat`.

- **Every release from `v0.23.0` on reads both.** Messages written in the `legacy` form before an
  upgrade stay on the retained streams and are read as before, including by the replay preview of
  a detection rule over a window that started before the upgrade.
- **Upgrade through `v0.23.0`, not straight from `v0.22.0` or earlier.** `v0.22.0` and earlier
  read only `legacy`: a service on one of them drops a `compact` message, or sets it aside as
  failed, so a rolling upgrade from one of them straight to a release that writes `compact` loses
  the events written while old and new pods run side by side. Upgrade every instance to `v0.23.0`
  first, wait until every pod runs it, and only then upgrade to the later release. On a chart
  install you can instead set `legacy` for the upgrade and remove it once every pod has rolled.
  `dcctl` has no option to set it.
- **Rolling back to `v0.23.0`** needs nothing for the wire format: it reads the `compact` messages
  a later release wrote.
- **Rolling back to `v0.22.0` or earlier** needs `legacy` set first, and the consumers to have
  drained every `compact` message from the streams.

### Event envelopes {#event-envelopes}

An event envelope carries several events of one tenant in a single message on the resolved-events
stream (and, for the events as received, on the inbound-events stream), in place of one message
each. It cuts the work the broker does per event. Two settings switch it, and **both are off by
default**: `infrastructure.messaging.envelopes.resolved` (device-management writes resolved events
as envelopes) and `infrastructure.messaging.envelopes.inbound` (event-sources writes inbound events
as envelopes, waiting at most `inboundLingerMillis`, default 5 and at most 10, for a second event
of a busy tenant). Set them in a values file under `instance.config.infrastructure.messaging.envelopes`,
see [Tuning an instance](./tuning-an-instance.md). Reading is not a switch: from `v1.1.0` every
service reads envelopes and single-event messages alike, whatever the settings; the settings
decide only whether a service writes them. Every rule below applies to either one, and to both.

- **When it is safe to turn on.** Once every pod of the instance runs `v1.1.0` or later, and not
  before. A pod on an earlier release cannot read an envelope and sets it aside as failed, and the
  events in it are lost to that pod. Upgrade first, wait until every pod has rolled, then set it.
- **What the detection engine does with a duplicate.** In rare cases, such as a lost
  acknowledgement during a retry, one event reaches the stream twice. Event storage and device
  state already absorb that. With either switch on, the detection engine remembers event identities for up to about ten minutes of broker time (the platform's redelivery span). It skips repeats and counts them on `devicechain_eventprocessing_detect_duplicate_events_skipped_total`. A sustained non-zero rate means duplicates keep reaching detection. Check for redelivery before assuming they were stored twice. With both switches off, the engine keeps no such memory. The identity
  is the one the event store uses, so two identical readings from one device at the same nanosecond
  are counted once by both.
- **What it costs.** At about 20,000 events a second the memory holds roughly 12 million
  identities, about 540 MB (extrapolated), in the detection leader only (a standby builds it when
  it takes over). Measured, it added about 190 MB at 6,000 events a second and about 300 MB at
  12,000, roughly 45 to 55 bytes for each identity held; at 5,000 events a second expect about 150 MB.
  With a switch on, size `event-processing` as described in
  [Service sizing](./bootstrap.md#service-sizing). Above about 25,000 events a second a cap applies and the
  memory covers less than ten minutes (about 2.7 minutes at 100,000 a second). After a restart or a
  change of leader the detection engine reads the last ten minutes of the stream again before it
  resumes, so that step takes longer on a busy stream; it is reported on
  `devicechain_eventprocessing_detect_guard_prime_seconds` and `devicechain_eventprocessing_detect_guard_prime_events_total`, and
  `devicechain_eventprocessing_detect_guard_prime_partial_total` counts the times the stream no longer reached back that far.
- **What it does not cover.** A repeat refreshes the time the engine remembers an event. Once the entry expires or the cache fills and drops it, a later copy can count twice in a counting or windowed rule. This can happen when an inbound consumer is recreated and starts reading from the beginning.
- **Turning it off.** Set both switches to `false` to stop the detection engine from filtering duplicates. Envelopes already on the streams stay until they expire or are consumed, and are still read.
- **Moving to a release below `v1.1.0`.** `dcctl upgrade` refuses release downgrades. It also checks for envelopes when moving from a release that reads them to a target below `v1.1.0` or an unknown target. It skips this check for the same tag. When you enable either switch, `dcctl` records it. When you disable both, it records the newest position on each stream. The check refuses to proceed if either switch is on, it cannot inspect the streams, or it finds an envelope in the oldest message or the newest 256 on either stream. Sampling can miss envelopes between them, including ones written outside `dcctl`. After recorded use, missing or unreadable positions or messages still at or below either position also block the move. Run `dcctl upgrade` again at the current version to record missing positions. Let both streams drain or wait for retention to expire. Check again before proceeding. `--allow-envelope-downgrade` bypasses only the envelope check and warns you. **An earlier service sets an envelope aside as failed and loses the events it contains.**

## Upgrading from an older release {#pre-declaration-recreate}

<a id="v090-baseline-squash"></a>
<a id="v0100-event-key"></a>

An instance bootstrapped by **`v0.16.0`, or by any release before it, cannot be upgraded onto a later release**. `dcctl upgrade` refuses rather than trying, and the refusal changes nothing: the Helm release, the operator and every row stay as they were. The same holds for the two earlier releases that could not be reached in place, `v0.9.0` (every service's migration chain replaced by one frozen baseline) and `v0.10.0` (a new primary key on the event tables): an instance old enough to need either is below this line.

`dcctl bootstrap` records a **declaration**, a cluster-scoped object saying what the instance is: its profile, topology, exposure and functional areas. `dcctl upgrade` reads it to know what to deploy. Releases up to and including `v0.16.0` wrote none, so there is nothing to read, and the refusal says so:

```
instance "devicechain" IS in this cluster — named by the DeviceChain Helm releases in this
cluster — and it carries no declaration, so it was built by a release older than the one
that began recording them.
```

There is no compatibility shim, and before `v1.0.0` there will not be one: a declaration invented after the fact would be a guess applied over a live instance. If a later release raises this line, its notes say so.

**To move onto a later release, recreate the instance and the cluster under it:**

```bash
# Export anything you need first — this discards the databases.
dcctl destroy local devicechain --without-state   # removes the instance; the old cluster goes next
kind delete cluster --name devicechain     # and the cluster the older release prepared
dcctl install local                        # prepares a fresh cluster
dcctl bootstrap local devicechain
```

For a cluster reached with `--kube-context`, which `dcctl` never deletes, pass that `--kube-context` to `destroy`, recreate the cluster with whatever created it, and pass it to `install` and `bootstrap` as well. `dcctl upgrade` prints this recipe when it refuses.

`dcctl` now keeps its local state under `~/.devicechain/instances/<instance>/`. Older releases kept it at `~/.devicechain/<instance>/`, which the new `dcctl` does not read, list or remove, so `destroy` guesses the cluster from the instance name and needs `--without-state`. Once the instance is gone, verify the exact path and remove that old directory yourself (`rm -rf ~/.devicechain/"<instance>"`; it holds the infrastructure state in cleartext) and leave `~/.devicechain/escrow/` alone. It holds the default escrow file, `<instance>-rootkey.escrow`. Preserve any file you chose elsewhere too. The root key still opens the instance’s database backups ([Disaster Recovery](./disaster-recovery.md#after-destroy)).

:::caution Export first — recreation discards your data
The [destroy guard](#data-durability) protects the databases from an ordinary `helm`
operation, not from a deliberate `dcctl destroy`. If the instance holds telemetry, device
definitions or dashboards you care about, dump them before you start.
:::

Once your release records a declaration, follow the [upgrade steps](#rolling-upgrades), including the [v1.18 to v2.0 checks and pause](#v200-before-upgrade).

## Recent releases {#recent-releases}

The three most recent release lines are documented in full, newest first. Within a line, a patch release's notes come before those of the release it patches.

### v2.2.0 — building plans, trials of outcome intents and reusable alarm rules {#v220-upgrade}

#### Before you upgrade to v2.2.0 {#v220-before-upgrade}

- **Alarm proposals from agents (preview) must be submitted again.** A proposal to acknowledge or clear an alarm now names the exact occurrence that was previewed. If the alarm changes before the final approval (it is raised again, acknowledged or cleared, or another rule raises it too or stops raising it), the proposal is refused and no alarm is changed. Proposals that were waiting before the upgrade do not name an occurrence, so approving one is refused: ask the agent to preview and submit them again after the upgrade. Pause approvals of alarm proposals until the upgrade has finished.
- **Back up both databases, the root key escrow and your values file.** If your instance runs a version older than v2.1.0, follow the [upgrade path to v2.1.0](#v210-before-upgrade) first. With the v2.2 `dcctl`, run [`dcctl install` once per cluster](#rolling-upgrades) with its original settings. Then run `dcctl upgrade` for each instance. The upgrade is rolling: no planned pause is needed.
- **A few requests can fail once while v2.1 and v2.2 pods run together.** v2.2 adds columns to existing tables. On each of its database connections, a v2.1 pod can fail the first time it repeats a query on such a table, with `cached plan must not change result type` (SQLSTATE `0A000`), and then works normally. This can affect:
  - setting or deleting a shared attribute that the device's profile declares as configuration (`setEntityAttribute`, for example): the change is not saved;
  - reading a device's configuration or its revisions (`deviceConfiguration`, `deviceConfigurationRevisions`);
  - reading or publishing a device profile (`deviceProfiles`, `publishDeviceProfile`);
  - reading a device's last location (`latestLocation`, `latestLocations`).

  No stored data is lost: retry the request.
- **Duplicate counter labels.** With event envelopes on, `jetstream_publish_duplicates_total` now counts a duplicate envelope under the `writer` that started it, `capture` or `resolution`. Before, some duplicates from `capture` were counted under `resolution`. Check any panel or alert that selects one of these labels. While old and new pods run side by side, both ways of counting appear.
- **Provider console (Preview).** Use v2.2.0 `dcctl fleet-manager provider upgrade` to upgrade from v2.1.0. Both databases must already have exactly the v2.1.0 migrations and runtime grants. Sign-in pauses during the upgrade. If you run v2.0.0, use v2.1.0 `dcctl` to upgrade to v2.1.0 first.
- **Wait until every pod runs v2.2 before enabling any new Preview.** Keep your existing settings in the [values file](./tuning-an-instance.md#changing) when you run `dcctl upgrade --values`.
- **[3D zones](./tuning-an-instance.md#tunable).** Wait until every pod runs v2.2 and all recovery tools support 3D zones. Then enable `zones3dPreview.enabled` in a separate upgrade.
- **[Configuration through an edge gateway](./tuning-an-instance.md#tunable).** Upgrade the participating edge agents to v2.2. Check that each broker storing a replica has 128 MiB free (16 MiB with `--compact`). Enable `gatewayConfigPreview.enabled` in a separate upgrade. Then set `childConfiguration` on the agents and restart them. If you upgraded with `--skip-infrastructure`, first run an upgrade without it, so that the broker has the permissions this needs.
- **[Time-window averages](../user-guide/calculated-metrics.md#time-window-averages).** Allow up to 1 GiB of extra disk space on the message broker. Enable `liveAveragesPreview.enabled` in a separate upgrade. `dcctl upgrade` checks that every pod runs v2.2 and that the broker has room.
- **[Automation packages](../user-guide/setting-up-a-solution.md#import).** Once the rollout finishes, set `automationPackagesPreview.enabled` to `true`.
- **[Outcome intents](./automation-area.md#enable).** Enable the automation area if needed: only the `full` profile installs it, and `dcctl enable-area` adds it. Wait for all automation and device-management pods to run v2.2. Enable `intentExecutionPreview.enabled` first, then `outcomeIntentsPreview.enabled` in a separate upgrade. Each tenant must [allow review](../guides/intents.md#intent-promotion-review). This release allows trials and reviews only.
- **[Building plans](../user-guide/buildings.md#enable).** Set up the instance object store for floor pictures. In a separate upgrade, turn on `fleetSnapshotScalePreview.enabled` and `buildingsPreview.enabled` together. Wait for all device-management pods to be replaced.
  - Use v2.2 `dcctl` for restores. Enable `buildingsPreview.v2Writes` for multiple floors only when every reader and recovery tool can read such plans. After it, enable `buildingsPreview.v3Writes` for equipment. Apply each switch in its own upgrade. For room alarms, enable `zones3dPreview.enabled` for 3D zones first, then `buildingsPreview.roomFences`.
  - **[Back up floor pictures separately](./disaster-recovery.md#object-store-backup).** Pause building edits before the database backup. Back up the object store next. Resume edits when the copy finishes.
  - Disable `roomFences` before or when you disable `v3Writes` or 3D zones. Existing room alarms still work. Turning off `v3Writes` keeps published plans with equipment visible but blocks saving or publishing such plans. Turning off `buildingsPreview.enabled` hides plans without deleting them. To stop a room alarm, remove the geofence from the rule and publish the profile. Turning off `v2Writes` blocks new multi-floor writes and keeps stored plans readable.

#### What is new in v2.2.0 {#v220-whats-new}

- **Automation packages (Preview).** `exportAutomationPackage` writes alarm rules of a published device profile to a file, `planAutomationPackage` shows what that file would add to another profile, with tested results for each alarm that nothing blocks, and `applyAutomationPackageRule` adds one reviewed rule to that profile's draft. The profile must require approval, and approving and publishing the draft stay separate steps. Off by default: after every pod runs this release, set `automationPackagesPreview.enabled` to `true`.
- **Export and import alarm rules in the Console (Preview).** Where automation packages are turned on, a published profile version offers **Export alarm rules**, and **Set up a solution** offers **Import from a file**: match the readings, see what every rule would do here beside the rules you have, and add one rule at a time to the draft. See [Import alarm rules from a file](../user-guide/setting-up-a-solution.md#import).
- **Averages over a time window in calculated metrics (Preview).** A formula can average one measured number over the last 1 minute to 24 hours, as in `window.avg(temp, "15m")`. **Average over time…** in the formula editor writes it for you, and you can try it there on a device's stored readings. In the API, `windowEstimate` explains those values, and `historyOnly` marks a metric that can be tried but not published.

  **Publishing is off by default.** Until the operator turns on `liveAveragesPreview.enabled`, such a profile can only be saved as a draft, and `dcctl product apply` refuses to publish it before writing anything; `--no-publish` saves the draft. With the setting on, a usable, on-time reading gives a new average when the window is complete. A late reading inside the window can affect later averages. Older readings are ignored. Stored averages stay as recorded. If a limit displaces a reading, averages pause until it leaves the window. Alarms use it at once; charts, history and latest values can be about 10 seconds behind. One window holds at most 1,024 readings, and the formula editor shows the limits and what your tenant uses. Rule previews and change reviews also calculate window averages from stored history.
- **In v2.2 you can write, try out and review outcome intents (Preview), but none can control equipment yet.** An outcome intent sets a target range for one reading on one device. The trial shows how one setting would change in small steps to keep the reading in range. Even after approval, the platform refuses every start request.
  - **Equipment limits.** The device profile maintainer sets the range, step size and wait times for the setting. Publishing checks the limits against the profile's metrics and configuration keys and fixes them for that version. `dcctl product` files include the limits. In the Console you set them on the **Outcome limits** tab; saving updates only the draft. With the Preview off you can still read saved limits, and the tab explains why you cannot save. Declaring limits grants no permission to change the device.
  - **Trial readings.** Publishing starts a trial that leaves the device as it is. Only readings the device sends as itself with its own login, certificate or credential count. Readings from gateways, integrations, Sparkplug or LwM2M do not count. After you replace the physical unit, readings sent with an ordinary MQTT login no longer count.
  - **Operate → Outcome intents** lists published intents, their status and trial progress. To create one, choose a device and a target range. You need a published profile with outcome limits, a published group containing only that device and a current device configuration with the setting. The Console fills in the rule from the profile and shows the check result before you publish.
  - Open an intent to see its limits, versions, trial decisions and reasons. The page shows what the trial still needs. You can request a review there or retire the intent.
  - **Review.** Review is off by default for each tenant. To enable it, someone with tenant-wide `intent:actuation-policy` calls `setIntentActuationPolicy(enabled: true)`. See [Review a published intent](../guides/intents.md#intent-promotion-review). Once the trial has 24 hours of sufficient evidence, you can request a review with tenant-wide `intent:write` and `device:read`.
  - **Approvals inbox.** Independent reviewers approve or decline the request using the evidence saved when you requested review. They need `intent:read`, `device:read`, `device:write`, `fleet:operate` and a recent second-factor check. Anyone with tenant-wide `intent:write` can withdraw the review at any time, even with the Preview off. If withdrawing returns `WITHDRAWAL_UNCONFIRMED`, automation has already withdrawn the review: withdraw again to get confirmation from device-management.
- **Building plans (Preview).** **Organization → Areas → Buildings** shows the floors of a building as a drawing with your devices on it, their readings and their active alarms. You draw the rooms over a PNG or JPEG of the floor, publish the plan in versions, copy an earlier version back into the draft, and place devices on the plan. Besides the flat plan there are two 3D views: all floors stacked, or the building with its walls. Members limited to some customers can open a building by its address and see only their own rooms and devices. A building that was published cannot be deleted. A published plan can also show pumps, fans, valves, tanks and pipes with the state their readings give them, in every view; `publishedBuilding` returns them as `equipment` and `pipes`. Where they stand needs the right to see installed positions, and saving plans with equipment has its own switch, off by default. The feature is off until an operator turns on `buildingsPreview.enabled` and `fleetSnapshotScalePreview.enabled` in an upgrade of its own; several floors also need `buildingsPreview.v2Writes`. See [Buildings](../user-guide/buildings.md).
  - **A building on a dashboard (Preview).** The new **Building** widget shows the rooms of a building with their devices, readings and alarms. The dashboard stores only a title and the building's ID, and each viewer sees only the rooms and devices they may see. It shows the current state, and a dashboard that holds one cannot get a public link. See [A building on a dashboard](../user-guide/buildings.md#dashboard).
  - **Reported positions in a building (Preview).** `buildingReportedPositions` places the last reported position of up to 100 devices in the rooms the caller may see. A floor is named only when the position has both `elevation` and `verticalAccuracy` and that range fits inside the floor.
  - **The error of a reported height.** A `Location` event can now carry `verticalAccuracy`, the error of `elevation` in metres. `latestLocations` returns it; the location history does not keep it. It is a string from 0 to 99999999; any other value counts as not reported, and the position is stored as before. See [Location](../guides/connecting-a-device.md#location).
  - **Alarms for a room (Preview).** A detection rule can raise an alarm when a device enters or leaves a room of a published building plan. In the building's editor, choose **Use in rules** beside a room; it gets a geofence that follows the plan, and a plan that changes such a room is published only after a person has confirmed the new shape. Off by default: an operator turns on `buildingsPreview.roomFences`, which also needs `buildingsPreview.v3Writes` and `zones3dPreview.enabled`, in an upgrade of its own after every pod runs this release. See [Alarms for a room](../user-guide/buildings.md#room-alarms).
  - **Room geofences (Preview).** With building plans enabled, you can still list, review and retire existing room fences after switching off room fences or 3D zones, and retire them after switching off plans with equipment. Tenant-wide building readers can see the building, room and floor on the geofence.
- **Draw 3D zones in the Console (Preview, off by default).** After upgrading all pods and recovery tools, enable `zones3dPreview.enabled` in a separate upgrade. Draw an alarm-only prism or corridor in local metres or type the coordinates, including a height for each waypoint. To save, a person with tenant-wide `device:write` and `location:read` reviews the stored shape and confirms it with a recent second factor. Other clients can use `reviewZone`. Turning Preview off preserves evaluation, history and deletion.
- **Local dwell grid and heat map (Preview).** Tenant-wide members with `location:read` can query `localDwellGrid` for up to eight devices over at most 24 hours. It reports estimated device-seconds per cell within a height band, coverage and excluded time by reason. The geofence page shows the heat map when `zones3dPreview.enabled` is on (off by default). The table lists only cells with counted time.
- **Configuration through an edge gateway (Preview).** A device behind an edge gateway can receive its configuration, and report on it, through that gateway. It is off by default; see [before you upgrade](#v220-before-upgrade) to turn it on. If you turn `childConfiguration` off again on an agent, reports from its devices still wait there: at most nine per device and 576 in all, and the oldest leave first. When it is on again, the agent reads the rest, but it drops a status that no longer matches a delivery it holds, for example one published after that delivery expired. After a long interruption, have each device send `sync` again and report the status of the current revision.
  - **JetStream storage for configuration through a gateway.** `gatewayConfigPreview.enabled` adds the `gateway-desired` stream, which reserves one Cold stream per replica (128 MiB by default, 16 MiB with `--compact`). While the setting is off, the stream is not created and the broker needs no more storage than in v2.1. Before you turn it on, check the size of the broker volume. At 10,000 events/s with a 15-minute runway, the minimum rises from 22Gi to 23Gi, or from 25Gi to 26Gi with fail-closed MQTT. If you turn it off again, the stream and its reservation stay.
- **Two npm entry points (Preview).** `@devicechain/widgets/scada` turns a reading into the state of a process symbol, by the same rules as the dashboard widget. `@devicechain/widget-sdk/thresholds` finds the severity band of a value. Neither needs React. See [npm packages](../reference/npm-packages.md).
- **Every widget in the Add widget menu can be reached with the mouse.** In the dashboard editor the menu ran past the lower edge of the screen and did not scroll. It now stays on the screen and scrolls with the mouse wheel or by touch. Other long menus in the console do the same.
- **Dashboard links open after single sign-on.** In the dashboard app, a link to a dashboard showed an "unauthenticated" error when you arrived through single sign-on, and you had to load the dashboard by hand. It now opens at once.
- **Value cards on a phone show the whole number.** With automatic headers, a short card can hide the device subtitle to leave room for the number and its unit, even on a desktop. The device selector on a dashboard is no longer cut at its lower edge.
- **Long names and long lists no longer push content out of reach on dashboards.** In an alarm table grouped by device type, many tabs now scroll within their strip and leave the alarms on screen. In a fleet table, a very long device name wraps instead of covering the readings. In the dashboard editor, a long list of layout findings scrolls instead of hiding the preview. In the dashboard viewer, you can scroll to the first tenant when you belong to many.
- **Full-page dashboards in the Console** open with focus on the dashboard so the first widget’s tooltip stays closed. The last row scrolls into view above the Exit full page button on desktop and phones.
- **Demo dashboards.** Run `dcctl sim run campus` on a `campuspulse` demo named `campus` to see the water main feed eight buildings in a flow diagram and compare their average flow through the day on a heat map. Run `dcctl sim run site --play-devices` on a `sitepulse` demo named `site` to replay a haul truck’s route on the new "Haul truck" dashboard.
- **The Console drops what it was showing when the person or their rights change.** When you sign out in
  one browser tab, or someone else signs in there, your other tabs end their session at once and show the
  sign-in page. When your roles, authorities or customer scope change, the page is read again under the new
  rights, and unsaved work on it is lost. An ordinary session renewal keeps your page and your unsaved work.
  The client package adds `viewerKey(claims)`, so an application you build can do the same.
- **Readings show °C instead of the code Cel.** A metric can name its unit with a standard code. Device pages, alarm lists, command forms and new boards made from a device profile now show the usual symbol for common codes, such as °C, °F, m² and m³. A unit that someone typed into a widget stays exactly as typed, so an older card that says Cel changes when you edit its unit.
- **You can read and reach long values in the Console.** Pickers and dropdown lists wrap long names and IDs instead of cutting them off or running off a phone screen. A long confirmation scrolls, so its buttons stay reachable on a desktop too. The pie chart legend scrolls. The search palette shows the whole ID of the selected result, and long errors, attribute values, group selectors and imported values are shown in full in their tables.
- **A dropdown in the Console no longer closes by itself when you move quickly from one to the next.** On a busy device, choosing in one searchable dropdown and clicking the next at once could close the second one again. The same happened after choosing in a menu or a simple list. Long menus also keep a small gap from the edge of the screen.
- **A refused change review says why.** When the Console cannot run a change review with what you entered, it now shows the server's reason as well, for example that a comparison window must end at least two minutes ago.
- **The failed rows file of a device import contains no access tokens.** It already left out passwords. Add the access tokens back from your own source before you import the corrected file.
- **ID masks on a narrow screen.** On a phone, or in a narrow window, each mask under **Admin Console > Settings** now shows the entity type and the mask on lines of their own. Before, the mask box was squeezed until its text could not be seen.
- **More Console texts say "ID".** The messages about ID masks, an unknown tier and an unconfirmed command batch no longer call a record's ID a token.
- **A geofence form that stays open starts again from the saved record.** A value that was changed back in the same visit used to look unchanged and was not sent. This was so for every kind of geofence.
- **Back from an instance's changes in the provider console.** The link back on the page with an instance's changes now opens that instance. Before, it opened the project selection.
- **Edge agents with `uplink.retireOn: accept` work off a backlog without stalling.** In v2.1, when the platform refused a device's events because the tenant was over its ingest ceiling, the agent kept sending at full speed and offered each refused event again after 30 seconds, so one busy device could hold up the others. The agent now slows down for that device only, and speeds up again as its events are accepted. It also no longer keeps whole events in memory while it waits for an answer. The agent retries refused events. If the spool fills, it still drops the oldest events first. No configuration change is needed. Agents with the default `puback` work as before.
- **The edge agent recovers when you free disk space.** If it cannot save events, it disconnects local devices, reports a health failure and counts the events it could not save. It resumes forwarding saved events automatically. Devices must reconnect.
- **Clearer answers to an assistant's proposals (Preview).** A refused `propose_intent` no longer tells how many devices the group holds: `targetCount` is 0. The review card of a dry run says when the impact is worked out on submission. See [Views](../concepts/mcp.md#views).
- **An acting intent says when the instance switch stops it (Preview).** While acting intents are off on the instance, `waitingCode` of an intent that was started now reads `INTENT_EXECUTION_OFF`; it used to keep the previous reason. See [Why nothing happens](../guides/intents.md#acting-intents-waiting).
- **A quiet device's event list reads only that device's events.** Before, the list for a device that had sent nothing for a while could read every newer event of the tenant, and it got slower as the tenant grew. The events returned and their order do not change. Lists that are also filtered by customer, area or asset, and lists read by a member limited to some customers, read as before. There is no schema change.
- **Update delivery during tenant cleanup.** If cleanup holds the lock needed to send an update, the platform makes up to four attempts. If the lock stays busy, the platform logs a warning and the update can still wait for the device to reconnect.
- **The sign-in address after an install includes the port.** On a local cluster that publishes
  HTTP or HTTPS on a port other than 80 or 443, the closing line of `dcctl bootstrap` named an
  address without the port. It now prints the same address as the Console line above it.
- **The local CPU check now says what a full-size install asks for.** It asks for about 6.4 CPUs,
  so `dcctl install local` without `--compact` now warns when Docker has 4 to 6 CPUs, where it
  passed before, because pods may stay Pending. Docker needs at least 7 CPUs for the full-size
  install; fewer than 4 is refused, as before. `--compact` is now checked against 2 CPUs.

### v2.1.0 — staged firmware rollouts, one page for approvals, and dashboards that answer more {#v210-upgrade}

#### Before you upgrade to v2.1.0 {#v210-before-upgrade}

- **Upgrade from v2.0.0 with v2.1's own `dcctl`.** Back up both databases, the root key escrow and your values file first. Then run `dcctl install` once for the cluster and `dcctl upgrade` for each instance, with the settings the cluster was installed with. This upgrade is rolling: it does not need the planned pause of the upgrade to v2.0. An instance on v1.18 must first move to v2.0.0; `dcctl` refuses to skip it. See [Rolling upgrades](#rolling-upgrades).
- **Use the new features when every pod runs v2.1.** Preview settings, staged and scheduled firmware rollouts, commands through a gateway and agent policies for bulk changes all need the new version everywhere. The entries below say what an older pod does with each.
- **A few requests can fail once while v2.0 and v2.1 pods run together.** v2.1 adds columns to existing tables. On each of its database connections, a v2.0 pod can fail the first time it repeats a query on such a table, with `cached plan must not change result type` (SQLSTATE `0A000`) in its log, and then works normally. No data is lost: retry the request. A device that renews its certificate at that moment can be refused with *Not authorized*, so check that your devices retry after that answer, as they must after any broker restart.
- **Create staged and scheduled firmware rollouts after the upgrade.** While a v2.0 pod still runs, it can answer a device that asks for its update without the maintenance window, and the device may then install outside that window. A v2.0 pod can also show a rollout that has a start time or a maintenance window with a negative device limit. The number is right again when the last v2.0 pod is gone.
- **Agent policies that name bulk changes or intents.** An agent policy that uses `tools.bulkChanges` or `tools.intents` is stored in the new format `v1alpha2`. Publish one only after the upgrade has finished: a v2.0 pod does not know the format and turns agent actions off in that tenant until it is replaced. Existing policies keep their format and allow neither kind.
- **Upgrade the platform before the edge agents.** A v2.1 edge agent reports its status to the platform. An older platform does not know the report and records each one as a failed message. If an agent has to go first, set `status.disabled` in its configuration until the platform is upgraded.
- **Commands through an edge agent: finish the upgrade first.** Wait until every `command-delivery` pod runs v2.1 before you rely on commands through a gateway: while a v2.0 pod still runs, it can take a command for a device behind the gateway, and that command then does not reach the device and ends as `TIMEOUT` with the outcome `UNKNOWN`. If you upgraded with `--skip-infrastructure` and the services have their own broker logins, the broker still lacks the permissions these commands need, and they go unanswered. Run the upgrade again without that flag before you use them.
- **Calculated metrics are on by default.** A tier that does not set **Calculated metrics per
  profile** (`calculatedMetricsPerProfile`) now allows 8 per profile instead of none. A tier set to
  `0` stays off, and a tier with its own number keeps it. Nothing is computed or stored until
  someone publishes a profile with a formula; each calculated metric then stores one more
  measurement for every reading it applies to, so size the event store for it. To keep them off,
  set the value to `0` on the tier before you upgrade.
- **Rule health follows `location:read`.** When and how often a rule that reads positions fired is now shown only to a caller that also holds `location:read`, as its alarms and live detections already are. For everyone else, `ruleHealth` returns null and a fire count of 0, and `message` says they are withheld.
- **`sslMode: verify-ca` may now check the database server's host name.** With no root certificate
  file for the connection, the PostgreSQL driver used to accept any publicly trusted certificate,
  whatever name it was issued to. It now also requires the name to match the host you connect to. If
  you use `verify-ca` this way, make sure the server's certificate names that host.
- **CSV exports have new column names.** The device list export now has the headers `ID` and `Type ID` instead of `Token` and `Type token`, and the exports of alarms and of a command batch have `ID` instead of `Token`. The device import accepts both. Adjust a script that reads such a file by its headers.
- **AI answers may be longer.** This matters only if you run the AI service. The default limit for one answer rises from 2,048 to 8,192 tokens, because a model that thinks first spends the same allowance on it. If your own model server accepts fewer, set `functionalAreas.ai-inference.config.maxOutputTokens` in your values file and pass it with `dcctl upgrade --values`.
- **Provider console permissions.** Nobody can change an instance from the console after this upgrade until you grant `management:authorize`, `operations:request` and `operations:approve`. A request to `POST /instances/{id}/operations` now needs `operations:request` instead of `adoption:plan`.
- **Database grants for a Fleet provider you run yourself.** This release adds tables to the Fleet database, for changes requested in the console and for collected usage. `dcctl` applies their grants to a provider it installed. If you manage the database logins yourself, keep this order: run the migrations, apply the new grants, and only then start the new provider API and console. Without the grants the new version does not start. Take them from the [fleet chart instructions](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api). A separate cluster observer with its own login needs the grants in the [provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider). A provider login that does not own the tables also needs the adoption key of each project it manages.
- **Permission to read collected usage.** The upgrade does not give anyone the new `usage:read` permission, and that includes the administrators a provider already has. Only the first administrator of a newly installed provider gets it by default. To grant it, use [`dcctl fleet-manager provider grant`](../reference/dcctl.md#dcctl-fleet-manager-provider-grant) with `--permission usage:read`. A built-in account also needs its current incarnation, which `dcctl fleet-manager provider resolve` prints. [Usage across instances](./kubernetes-operator.md#provider-usage) lists the flags that both commands need.

#### What is new in v2.1.0 {#v210-whats-new}

- **Set up a new kind of device in one go (Preview).** **Set up a solution**, under Devices, starts from a template (cold room, device detail or alarm watch) and creates a device profile, a device type, alarms and a dashboard as drafts. You change what does not fit, see every alarm tested on both sides of its limit, and approve exactly what is created. A setup that is cut short can be finished later without creating anything twice. Where the AI service is installed and allowed for the tenant, you can also describe the devices in your own words, and AI drafts the same form for you to check. See [Setting up a solution](../user-guide/setting-up-a-solution.md).
- **Staged firmware rollouts from the console, without an operator switch.** **New rollout** in the console can now update a canary group first, then growing shares of the devices, with an approval between the stages and a pause when the failure rate gets too high. A cohort in `createUpdateRollout` can now name a canary group with `groupToken` instead of listing its devices. The instance setting `infrastructure.updateManagement.rolloutSafety` has no effect, is deprecated, and is still accepted. See [In stages](../concepts/over-the-air-updates.md#stages).
- **A start time and a maintenance window for a firmware rollout.** A rollout can wait for a start time and work only inside weekly openings, with holidays, in one time zone or in each device's own (its `timezone` attribute, or that of its area). Set them in **New rollout** in the console, or in `createUpdateRollout`. A device that is downloading when the window closes finishes the download and waits for the next opening before it installs. The assignment carries the window in two new fields, `opensAt` and `closesAt`, that the device must respect: a device that ignores them installs as soon as the image is verified. Before it installs, the device asks with a `syncId` in its `sync` and waits for the assignment that repeats it. A device that refuses unknown fields, as the reference device of v2.0 does, refuses the update. Assignments and syncs without a window are unchanged. See [A start time and a maintenance window](../concepts/over-the-air-updates.md#rollout-windows).
- **Send a command to many devices as a bulk change (Preview).** Preview, start, pause, resume and abort one command across up to 10,000 devices, and see the result for each device. A command whose result is unknown is never sent again, and a sent command cannot be reversed. See [Send a command to many devices](../guides/bulk-changes.md#commands).
- **A dashboard by email, on a schedule (Preview, off by default).** **Monitor → Board reports** sends a published dashboard to members of the tenant, at most once a day, through one of its SMTP channels. The mail covers latest-value cards, gauges and time-series charts that show one device, and names the widgets it leaves out. It shows the lowest, average and highest value of each series and the change against the period before, with a PDF of the charts attached. The page also sends you a test, pauses a report, shows for 90 days who got each one and why somebody did not, and lets every recipient stop a report for themselves. A report is read with the rights its owner has when it is sent, and goes only to people who can then see the whole tenant. To switch it on, the operator lists the tenant in `functionalAreas.notification-management.boardReports.tenants` in the values file and runs `dcctl upgrade`. Give the people who set up reports the new permission `report:write`; only roles with `*` have it already. See [Board reports](../user-guide/board-reports.md).
- **Board reports through the API (Preview).** The notification API has `saveBoardReport`, `boardReport`, `boardReports`, `pauseBoardReport`, `deleteBoardReport`, `setBoardReportDelivery`, `testBoardReport` and `boardReportRuns`. Saving is refused with `BOARD_REPORTS_DISABLED` until the operator allows the tenant. When the mail server refuses a report, it is tried again for about an hour; a report more than 12 hours late is not sent. The PDF draws Latin, Greek, Cyrillic and Chinese text; a report with other characters, such as Arabic or Korean, is sent without it and says so. The upgrade creates one new Secret, `dci-<instance>-mint-board-report`, which only notification-management and user-management read.
- **A correlation chart for dashboards.** The new widget plots one measurement against another: for one device over the time range, or for many devices by their latest readings. It states how the two values of each point were paired in time and how many had no partner, and it can be read as a table. A dashboard viewer on an older release shows it as an unsupported widget, and a public link cannot carry it.
- **A fleet heat map for dashboards.** The new widget draws one row per device and one column per time bucket, colored by one measurement, for an anchor, a device group, a device type or a customer. It shows up to 50 devices, says how many it leaves out, and can be read with the keyboard. A dashboard viewer on an older release shows it as an unsupported widget, and a public link cannot carry it.
- **A flow diagram for dashboards.** The new widget shows where a total went over the time range: a main meter, the meters behind it, and what they leave unaccounted as a flow of its own. It adds up amounts, hourly rates or running totals, marks meters with missing readings, says when the parts exceed their parent, and can be read as a table. A dashboard viewer on an older release shows it as an unsupported widget, and a public link cannot carry it.
- **Compare a chart with past days.** A time-series chart of one measurement can shade the range from the lowest to the highest value at the same time on the past 2 to 7 days, and says how many days the range comes from. It is a comparison, not a forecast, and raises no alarm. The option is off by default; a public link and a dashboard viewer on an older release show the chart without the shading.
- **Trip playback on dashboard maps.** A map bound to one device can draw the path that device took over the dashboard time range, with a control to play it or move to any moment. The marker stands only on positions the device reported, and the line is broken where the device was silent. The option is off by default; a dashboard viewer on an older release shows the map without the path.
- **Notes on dashboard charts (Preview).** People can now pin short notes to a moment or a time range on a dashboard, such as "pump replaced", for the whole dashboard or for one device. Turn on **Mark notes** on a time-series chart to draw them, and choose **Add note** under the chart to write one. See [chart notes](../concepts/dashboards.md#chart-notes).
- **Floor-plan markers show a reading at once.** A marker on an image widget now starts with the device's last stored reading. Before, it said "No data" until the device sent its next one. The stored reading may be old; the marker's tooltip says how old.
- **Shared dashboards open on their own time range.** A new public link opens on the last hour, 6 hours or 24 hours, whichever is the shortest that covers the dashboard's range, instead of always the last hour. A longer range opens on the last 24 hours. Create a new link for a dashboard you shared before this update.
- **Comparison charts name what they show.** The legend uses the metric's name from the device profile, such as Water flow, and shows the key only when the metric has no name.
- **One inbox for approvals (Preview).** **Monitor → Approvals** now lists what waits for your approval, soonest deadline first: what AI agents asked for on alarms, devices, bulk changes and intents, automation change reviews, changes to publish protection, bulk changes of configuration, firmware or a command that are ready to start on a list of devices, rollouts stopped at a stage, and intent reviews. You review and decide each item there, with the same checks as before. The sidebar shows how many wait. What another person must approve is not listed, for example a proposal of your own agent when the policy does not let you approve it; the page of that proposal says why. A part of the platform that does not answer is named, so the page never looks empty by mistake. The list of all agent proposals has moved to its own page behind **All agent proposals**, for members who may read proposals. Members with `agent:admin` also find the switch for agent actions there. Links to a single proposal still open it. See [Approvals](../user-guide/approvals.md).
- **Queries for what waits for your approval (Preview).** `automationApprovalsWaiting` returns the automation change reviews and the changes to publish protection that the caller may approve now. `intentApprovalsWaiting` returns the open activation reviews of intents in which the caller may still vote, soonest deadline first. Both leave out what the caller may not decide, such as their own requests. `agentApprovalAccess` now also says whether callers may approve what their own agent proposed (`mayConfirmOwn`).
- **Favourites in the console (Preview).** Choose the star beside the title of a page, a device or a dashboard to pin it. **Favourites**, under **Home**, lists up to 10 pins, newest first. The list is private, belongs to your membership of the tenant and follows you to every browser. While an upgrade is running, the star can be missing and the list says that it is available after the upgrade.
- **Every Console page now works the same way.** Lists show a record by its name with the ID below it, and questions and messages name the record. A page or tab that could not load has a **Retry** button. A form is turned off when refreshing its record fails, so that a save cannot write back old values. An empty list says what belongs there and, where you may, offers to create the first record. A list with a filter set offers to clear it, and a record that no longer exists links back to its list. This covers the registry, dashboards, alarms, connections, updates, notifications and the admin console.
- **A question never acts in another tenant.** A confirmation that is still open when the tenant or the signed-in user changes now closes with "no".
- **Pages open when the browser reports an unusual language tag.** With a language such as `en-US@posix`, pages that show dates or numbers failed with "Something went wrong". The Console and the dashboard viewer now use the valid part of the tag.
- **Acting on many devices has its own place in the navigation.** The new **Operate** section holds **Bulk changes**, **Command batches**, **Updates** (artifacts, rollouts and signers), **Maintenance windows** and **Alarm maintenance**. They were under **Devices** and **Settings** before. Every address stays the same. The menu and the page titles use the same words, written the same way ("Device types").
- **Six tabs on a device's page instead of up to fifteen.** Configuration and updates are now sections of **Commands**; connectivity,
  credentials, sending data, gateway, eSIM and replacement are sections of **Connection**; and the basic fields, assignment and
  facets are sections of **Details**. **Events** is now called **Readings and events**. Saved links to a tab open its section.
- **Why is this device silent?** The page of a device that is offline or has never reported now checks the path of a reading:
  enabled, credential, connection, rejected events, discarded metric keys. It stops at the first problem and links to the place
  that solves it.
- **Create forms fill in the ID from the name.** The field and list column that the Console called "Token" are now called "ID", so that "token" comes to mean only a secret, such as an access token. The ID is filled in from the name as you type, follows your installation's pattern, and gets a number at the end if it is already taken. You can still type your own. Nothing changes in the API, `dcctl` or your existing records.
- **Each member has a page of their own.** Selecting a member on **Members**, or on a customer's **Users** tab, opens a page with
  their roles, what they can see and the actions for them, at an address you can share. Inviting still opens beside the list.
- **Shorter filter row on Devices.** Search, **Status** and **Device type** stay in view. The provisioning and eSIM filters
  open under **More filters**, which shows how many of them are in use. Saved links to a filtered list keep working.
  Each device is listed by name with its ID below it.
- **The top bar shows where you are.** It names the section, the list and the record that is open, instead of repeating the page title. The list is a link, and takes the place of the separate back link on the right. On a phone the bar shows the link to the list.
- **Values shown once all look and copy the same way.** The secret of a provisioning profile or a service account, the token of an integration and an invitation link each have a copy button beside the value and a clear warning that it is shown only once. Where the browser does not let the Console copy, the value is selected for you to copy by hand; this now works for an invitation link too.
- **A tenant's sign-in rules have their own tab.** On **Admin → Tenants → the tenant**, single sign-on and two-factor authentication moved from above the tabs into a **Security** tab. The page header shows a badge when either is required.
- **Smaller Console corrections.** A connector and an AI provider can also be deleted from their own page. A device's credentials are called an access token, an MQTT password or an X.509 certificate instead of their technical type. A screen reader names a permission's checkbox by the permission alone and reads its explanation after it. On a phone, the tenant in the top bar is one line with its name and the name column of a list keeps its width. The sidebar scrolls to the page you are on. The texts for system settings and self-registration limits are now translated into Spanish, German and Chinese.
- **Alarm maintenance works like the other pages.** The list shows when each window applies, and you choose what a window covers by name instead of typing an ID.
- **Adding a slot to a weekly maintenance window continues with the next day.** **Add slot** copies the last slot to the next day that has none, instead of adding the same Saturday again. Two equal slots are pointed out, and can still be saved.
- **The buttons of a narrow alarm table stay in view.** The Actions column of the Alarm table widget keeps its place at the right edge while the other columns scroll, and its buttons stand one above the other when the widget has little room.
- **Every widget in the Add widget menu can be reached with the mouse.** In the dashboard editor the menu ran past the lower edge of the screen and did not scroll. It now stays on the screen and scrolls with the mouse wheel or by touch. Other long menus in the console do the same.
- **Value cards on a phone show the whole number.** On a small card the value now comes first: the card leaves out the device name and shows the number and its unit at a readable size. The device selector on a dashboard is no longer cut at its lower edge. Cards on a desktop screen look as before.
- **Dashboard widgets speak German.** With the Console or a dashboard in German, the messages, buttons and table headings inside every widget are now in German too, as are the column headings of the files a widget exports.
- **Maps keep their path and markers.** A map no longer loses its markers, path or zoom when the tenant basemap arrives after the data, and a trip path is no longer left undrawn while the map is still loading its tiles.
- **`publishedDashboard` returns the dashboard's `id` (Preview).** A dashboard deleted and created again under the same token has another id, so an integration that keeps the id can tell the two apart.
- **AI agents can propose bulk changes (Preview).** An agent connected over MCP can propose one change over up to 1000 devices with the new `propose_bulk_change` tool. The platform plans the change itself, and a person approves that exact plan in the console, which then starts it as that person. If anything differs by then, nothing starts. An agent can never create or start a bulk change, and a policy must allow the proposals first. See [Proposing bulk changes](../concepts/mcp.md#proposing-changes).
- **AI agents can propose intents (Preview).** On an instance that runs the automation area, an agent connected over MCP can propose a new intent with the `propose_intent` tool. The platform checks the document and counts its devices, and a person approves it in the console. The intent is then created and published in `SHADOW`, where it only observes. If the devices changed in the meantime, nothing is created. A policy must allow the proposals first. See [Proposing an intent](../concepts/mcp.md#proposing-an-intent).
- **Review an assistant's proposal before you submit it (Preview).** In an assistant that supports MCP Apps, a dry run of `propose_alarm_action` or `propose_command` shows a card with what the platform checked: the action, every target, the values a command will send and the approvals it needs. **Submit for approval** sends exactly that, stores it once however often it is pressed, and is refused when the change is no longer the one that was checked; **Open in console** opens the page where people decide. Approving and rejecting stay in the console. See [Views](../concepts/mcp.md#views).
- **An assistant's proposal is exactly what was checked (Preview).** A dry run of `propose_alarm_action` or `propose_command` now returns `submit`: the exact arguments that store what the platform checked. If the change is no longer the same, the call is refused and nothing is stored. Stored proposals carry `reviewUrl`, the console page where people decide. See [Proposing actions](../concepts/mcp.md#proposing-actions).
- **Charts in your AI assistant (Preview).** An assistant that supports MCP Apps now shows `aggregate_measurements` results as a chart with the unit, the time range and visible gaps. Other assistants keep getting the same answer as text. See [Views](../concepts/mcp.md#views).
- **One question for how a device is doing (Preview).** The new MCP tool `get_device_status` answers in one call: connection state, latest readings and open alarms. A part that could not be read is named, not shown as empty. See [MCP](../concepts/mcp.md).
- **A device status card in your AI assistant (Preview).** An assistant that supports MCP Apps shows the answer of `get_device_status` as a card with a refresh button. It marks a connection state worked out from silence as inferred. See [Views](../concepts/mcp.md#views).
- **Trends that say what they cover.** The MCP tool `aggregate_measurements` now answers with the time range and interval it covers and with the unit each metric has now, so an assistant no longer has to guess either. See [MCP](../concepts/mcp.md).
- **Assistant sign-in in Chrome and Edge.** Allow and Deny on the consent page now return you to the assistant that asked for access. In Chrome, Edge and other Chromium browsers the page did not react before. Programs that complete the sign-in without a browser get the same redirect as before.
- **AI drafts say what went wrong.** A draft now tells apart an AI service that is busy, one that is not set up correctly, an answer that was cut off, a description the model declined, and a tenant that is not allowed to use AI. An answer that was cut off is no longer asked for a second time.
- **Intents that act on devices (Preview, off by default).** A tenant administrator can let one approved intent change its configuration key on the reviewed devices. It does so in bulk changes of up to 50 devices, at least 15 minutes apart, and stops by itself when too many devices fail or do not answer. `stopIntentExecution` stops it before the next device, and it also stops within five minutes when the automation area no longer confirms the approval. An approval can start an intent once. **It works only in a tenant that does not enforce control holds and claims**; elsewhere it is refused with `DESIRED_CONFIGURATION_CLOSED`. The operator enables it with `intentExecutionPreview.enabled` once every pod runs this version, then the administrator enables it for the tenant. `activationServed` is now true: this release can let an intent act, and none may until both are on. While automation pods of both versions run, they answer it differently. In a tenant that has used activation reviews, suspending, retiring, revoking an approval and publishing another version now check for an acting intent before they answer and can take up to five seconds longer when device-management does not answer, even while the feature is off. See [Let one approved intent act](../guides/intents.md#acting-intents).
- **Bulk changes under a control hold are recorded reliably.** In SHADOW mode, when a bulk configuration change writes to a device under a control hold, the journal now records much more reliably that the hold would have refused the write, instead of `UNKNOWN`. To do so, each line of a tenant that uses control holds can wait up to 100 ms before it is written. What is written does not change.
- **A command pulled right after it was held is recorded correctly.** In SHADOW mode, when a device pulls a command just after it became `HELD` because the device was away, and a control hold covers that command, the journal now records that the control hold would have refused it.
- **See your edge agents in the Console (Preview).** **Connect → Edge agents** lists every gateway with its agent's version, last contact, waiting events and waiting commands. The `edgeAgents` query returns the same. See [the agents in the Console](./edge-services.md#agent-status).
- **Commands to devices behind an edge agent (Preview).** A command to a device that is assigned to a gateway can now go through the edge agent at its site. It waits while the agent is offline, reaches the device at most once, and ends once. If the platform cannot know whether it arrived, it is shown as `TIMEOUT` with the outcome `UNKNOWN`, never as not delivered. Nothing changes for a gateway whose agent has not reported that it takes commands. Upgrade the platform first, then the agent, then set `commands.enabled` in the agent's configuration. A tenant that sends commands this way cannot turn on enforcement of control claims. See [commands to devices behind the agent](./edge-services.md#agent-commands).
- **Upgrade edge agents from the platform (Preview).** An edge agent can now take a new version as a signed over-the-air update of its gateway device, and it starts the previous version again if the new one does not connect. Turn it on per agent with `update.enabled`. The first move to this version is still by hand. See [upgrade the agent from the platform](./edge-services.md#agent-upgrade).
- **A certificate renewal can bring a new key (Preview).** With **Allow a renewal to change the device's key** on a certificate provisioning profile, a device replaces its certificate and its private key in one MQTT connection, with a proof signed by its current key. The old certificate stops working when the new one first connects. Off by default; see [renew with a new key](../guides/device-x509.md#renewal-new-key).
- **Devices can send events over HTTPS with a client certificate (Preview).** An HTTPS address of its own accepts events from a device that presents its registered certificate, with no token in the body. It is off until `eventSources.deviceHttps.secretName` names a TLS Secret in your values file. The address needs a cluster that gives `LoadBalancer` Services an address: without one, `dcctl upgrade` waits 10 minutes and then fails. A revoked certificate is refused after about 10 seconds. See [sending events over HTTPS](../guides/device-x509.md#https).
- **LwM2M devices can authenticate with a client certificate (Preview).** An entry of the `--lwm2m-identities` file can carry `certificateSha256` in place of a pre-shared key, and the service presents the certificate that `functionalAreas.lwm2m-ingest.serverCertificateSecret` names. The device's certificate must already be registered in DeviceChain; revoking it ends the device's registration at its next Update. Pre-shared keys work as before on the same port. Finish the upgrade to v2.1 first, then add certificate entries in a second `dcctl upgrade`: an LwM2M pod of an earlier version that restarts on a configuration with them does not start. See [LwM2M devices with a client certificate](./edge-services.md#lwm2m-certificates).
- **Certificate revocation lists can be fetched (Preview).** `setDeviceRevocationListSource` gives a trust anchor an address to fetch its CA's revocation list from, hourly by default. Each list passes the same checks as an uploaded one. An anchor's first source makes it refuse certificates once no current list is held; send `revocationMode: ENTRIES` to admit them instead. See [fetching a CRL](../concepts/device-certificates.md#crl-fetch).
- **Geofences with a height range (Preview).** A fence can carry a lowest and a highest height above the WGS84 ellipsoid, and `geo.inFence` checks both. A position that reports no height is skipped and counted, never treated as outside. Saving one is off by default: after every pod runs this release, set `areas3dPreview.enabled` to `true` in an upgrade of its own. See [Fences with a height range](../concepts/geofencing.md#height-range).
- **Local frames (Preview).** A local frame gives a site its own coordinates in metres, with a revision for every change. See [Local frames](../concepts/geofencing.md#local-frames).
- **Box geofences (Preview).** A geofence can now be a box in a local frame, and `geo.inFence` checks it in three dimensions. Saving one needs the same `areas3dPreview.enabled` setting as height ranges. See [Boxes in a local frame](../concepts/geofencing.md#boxes).
- **Gate crossing rules (Preview).** A new detection rule type finds when a device passes through a gate, a box geofence, between two positions, and in which direction. It needs the `areas3dPreview.enabled` setting. See [Gate crossings](../concepts/geofencing.md#gate-crossings).
- **Lap times (Preview).** The passages that gate crossing rules find are recorded for 90 days: a gate's **Crossings** tab and the new `gateCrossings` query list them with their times and speed. The times are for demonstration, not certified timing. See [Lap times](../concepts/geofencing.md#lap-times).
- **A device's path (Preview).** The new `devicePath` query returns where a device was over a span of time, optionally in metres of a local frame. See [Reading a device's path](../concepts/geofencing.md#device-path).
- **Failed events can be replayed (Preview, off by default).** Correct the cause, then write the failed events to history from **Ingest failures** in the Console or with `dcctl events failed replay`. Each event is stored once; alarms, commands and the last known state do not change. Switch it on with `dcctl upgrade <provider> <instance> --failed-event-replay`, which stops `device-management` and `event-management` for about 1 to 2 minutes. Only events that fail after the switch can be replayed. Events from gateways and integrations, and connect and disconnect events, cannot. See [Failed-event replay](../user-guide/ingest-failures.md#replay). While replay is on, each raw payload that goes through a payload decoder adds a small row to the event store, kept for about 80 days. If an instance still has the setting in its configuration document while replay is off, `devicechain_eventmanagement_failed_event_replay_unavailable` and `devicechain_devicemanagement_failed_event_replay_unavailable` now carry `reason="not_switched_on"` instead of `not_available_in_this_release`.
- **An alarm that returns during a restart is a new alarm.** An alarm that cleared and came back while device management was restarting could appear as one long alarm without a new notification. Device management now records two alarms and sends a notification for each. This covers alarms. A reading that itself reaches rule detection late, for example because device management stopped while handling it, is stored but does not raise an alarm on its own.
- **A firmware bulk change says when an outcome is unknown.** If you delete a device after its line was handed to the update service but before the answer arrived, the line now ends as `AMBIGUOUS` with the code `TARGET_ERASED`. Before, it ended as `SKIPPED`, although the update may have been assigned.
- **Review of a first alarm rule.** An automation review can now pass for the first alarm rule on a profile whose published version has no enabled rules. Before, such a review could not pass.
- **Three settings can now be changed with `dcctl upgrade --values`.** `fleetMembershipPreview.enabled` lets `groups.membership` bulk changes run (Preview). `delegatedAlarmAckPreview.enabled` lets a customer's members propose alarm acknowledgements (Preview). `functionalAreas.dashboard-management.shareLinks.epoch` ends every dashboard share link issued before, which is the step to take after restoring a backup. The two Preview switches stay off and the epoch stays as it is until you set them. See [Tuning an instance](./tuning-an-instance.md).
- **Publishing usage for a provider (Preview).** An instance can publish its sealed daily usage per tenant so that a provider can collect it with read-only Kubernetes access. It is off by default. Set `usageReports.enabled: true` in your values file, apply it with `dcctl upgrade --values`, and bind the new reader Role to the provider's identity. See [Letting a provider collect usage](./running-as-a-service.md#publishing-usage).
- **Upgrade an instance from the provider console (Preview).** The console can upgrade an adopted instance and enable or disable its areas. The instance's owner allows it first with `dcctl executor manage` and runs the changes with `dcctl executor run`. Each change is checked, approved after a fresh sign-in and followed to its real end, even when a process stops part way. See [Change an instance from the provider console](./kubernetes-operator.md#provider-changes).
- **Usage across instances (Preview).** The fleet provider collects the sealed daily usage of every enrolled instance that publishes it, and adds it up by instance, tenant and month, with a chart in the provider console and a CSV download. Missing days are listed and never counted as zero. Reading it needs the new `usage:read` project grant. See [Usage across instances](./kubernetes-operator.md#provider-usage).
- **Upgrade a provider console from v2.0.0 (Preview).** `dcctl fleet-manager provider upgrade` moves a console that v2.0.0 installed to v2.1.0. Sign-in is closed while it runs, and accounts and projects are kept. If it is interrupted, run the same command again. After a crash, dcctl first asks you to free its lock with `dcctl instances reclaim`. See [Fleet manager](./fleet-manager.md#rerun).
- **The Fleet provider can adopt v2.0.0 instances (Preview).** A v2.1 provider creates adoption plans for instances that run v2.0.0, and still accepts unexpired plans that a v2.0.0 provider issued.
- **The campus demo follows its water.** The `campuspulse` demo has a new dashboard, "Alderbank Campus water". It shows how much water each of the eight buildings is using, on the campus drawing, and opens a building on its own page beside the day before. A demo you already have gets it the next time you start the newer simulator on it; you do not need to create it again.
- **The campus demo has a new drawing.** The `campuspulse` energy dashboard shows the campus from above, with every building named and its status beside its roof. The library alarm is now called "Extra demand above agreed limit", because the value it shows is the amount above the limit. A demo you already have changes the next time you start the newer simulator on it.
- **A wall screen for the campus demo.** "Night desk" goes round the `campuspulse` campus by itself, from the drawing to the pool and the library, and turns to a building when an alarm is raised. A demo you already have gets it the next time you start the newer simulator on it.
- **The edge agent starts with a full store on a slow disk.** It used to give up when its stored events took more than 15 seconds to open, and then started over without end. It now waits up to 10 minutes and says in its log that it is still opening them.
- **An acting intent stops when its guide says it does (Preview, off by default).** Every minute, the platform now asks again whether the person who started the intent still holds all three permissions that starting it needs, and whether the intent's owner still qualifies. If either does not, the intent stops. If there is no answer, the approval is not renewed. An intent also stops when its group grows past the approved ceiling, and its bulk changes are never closer together than `reconcile.minIntervalSeconds` of the approved spec. A stopped intent needs a new review. See [What limits it](../guides/intents.md#acting-intents-limits).

### v2.0.0 — firmware in bulk changes, safer hardware replacement, and dashboards you can share {#v200-upgrade}

#### Before you upgrade to v2.0.0 {#v200-before-upgrade}

- **The upgrade from v1.18 to v2.0 is a planned pause: the whole instance stops.** `dcctl upgrade` shows the plan and asks you to accept it. In a script, pass `--accept-major-pause`. It then stops every service of the instance, moves the databases to v2.0 and starts the v2.0 services. The API and the Console are unavailable until it finishes. How long that takes depends on the size of your databases. Later upgrades within v2 stay rolling. Work in this order:
  1. **While still on v1.18, finish the preparations in this section**: Instance storage, the Gateway, OAuth scopes, `read committed`, hardware replacements, firmware rollouts, and open commands and campaign cycles.
  2. **Take a backup of both databases**, the relational store and the event store, and check that you can restore it. Keep the root key escrow and your values file with it. There is no way back to v1.18 without them. See [Disaster recovery](./disaster-recovery.md#two-tiers).
  3. **Run `dcctl install` with the v2.0 `dcctl`**, once for the cluster.
  4. **Run `dcctl upgrade <provider> <instance>`** for each instance. Add `--dry-run` first to see the plan without changing anything.
- **Telemetry sent during the pause may not be stored.** HTTP, LoRaWAN, LwM2M, Sparkplug and external MQTT messages are not accepted. MQTT messages from devices are kept only in the broker's limited buffer. Even acknowledged messages can be lost if it fills up or the broker changes its leader, and devices may be unable to connect. Choose a quiet time, and let devices send again afterwards if they can.
- **Clear what would stop the pause from starting.** The upgrade refuses, and leaves the instance on v1.18, if it finds your own workloads in the instance's namespace, a database session of your own, a paused Deployment, or a replica count of `0` in your values.
- **If the upgrade is interrupted, run the same command again** with the same options. If it stopped before the database migration began, dcctl either continues or returns the instance to v1.18. After that it only continues. If an earlier run still holds the cluster or left an unfinished Helm revision, dcctl prints the command to run first.
- **Upgrade from v1.18 to v2.0 with `dcctl`.** An instance installed directly with Helm has no supported in-place upgrade to v2.0. Do not run `helm upgrade` to v2.0 against it: that neither stops the v1.18 services first nor creates the new database logins.
- **Move every instance to v1.18.0 and prepare Instance storage.** Every instance declared in the cluster must run the released v1.18.0, with the rollout finished, before you run v2.0 `dcctl install`. An instance on an older release goes to v1.18.0 first.
  - If the Instance CRD still uses `v1beta1` for storage, have the snapshot owner verify recovery from an off-cluster Kubernetes control-plane snapshot. Before running v1.18 `dcctl install` to switch storage to `v1`, record the snapshot in the `dc-instance-storage-snapshot` ConfigMap in the operator namespace. Set `snapshotRef` to the snapshot reference, `crdUID` to the live Instance CRD's UID, and `restoreVerified=true`.
  - After the CRD switches to `v1`, run `dcctl instances rewrite-storage --kube-context <context>` to rewrite stored objects. Rerun it if the rewrite is incomplete. If the command reports `[v1]` without valid rewrite proof, follow its instruction to restore `v1beta1` to `status.storedVersions`, then rerun it. Verify `v1` is the storage version and the only entry in `status.storedVersions`. v2.0 also checks for a completed rewrite or a record that storage started at `v1`.
  - Set `apiVersion: core.devicechain.io/v1` in your Instance manifests. The versioning policy covers Instance `v1` starting in v2.0. Kubernetes continues to serve `v1beta1` throughout v2.x and returns a deprecation warning.
  - Complete the Gateway cutover and OAuth steps below and wait for all services to finish rolling out on v1.18. For a `dcctl` upgrade, the v1.18.0 images must be the published ones, pinned by digest. Use the published images for your v2.0 `dcctl` build. The v2.0 install checks the running releases and OAuth enforcement across all declared instances.
  - The Kubernetes identity running `dcctl install` or `dcctl upgrade` needs cluster-scoped `get` on `nodes`. The commands read each relevant Pod's Node to verify the running image digest against the image index for that Node's platform.
  - Before v2.0 `dcctl install`, reconcile any DeviceChain Helm release that lacks a live Instance declaration. Install stops if any lack one.
  - Once the preparations below are complete, run v2.0 `dcctl install`, then `dcctl upgrade` for each `dcctl`-managed instance. Finish the upgrade before enabling or disabling areas. If the upgrade stalls, follow the [pending release recovery procedure](#v1170-before-upgrade) to recover forward.
  - When adding device-state to an instance, set `functionalAreas.device-state.config.projection.deviceAffinity: 'off'` in the values file for that upgrade. With affinity enabled, the upgrade refuses to add device-state if its Deployment is absent.
  - If you maintain custom NATS permissions for MQTT 5 Preview, update them before upgrading. Allow the MQTT 5 listener to publish to `$DC.<instanceId>.mqtt5-policy.v1` and device-management to subscribe to it. Deny both on the legacy shared login if it is still present. `dcctl` updates these permissions on managed brokers.
  - If an upgrade reports missing MQTT 5 Preview login Secrets, restore them from backup before retrying. If first activation stopped before writing them, restore the broker configuration from before activation, then retry.
- **Choose the steps for your installation.** For a new instance, use `dcctl install` and `dcctl bootstrap`, or use their [terminal installer](./install-terminal-ui.md). An instance installed directly with Helm has no supported in-place upgrade to v2.0. See [Upgrading an existing Helm installation](#chart-only-upgrade).
- **Move traffic to the Gateway with v1.18 `dcctl`.** For a `dcctl`-managed instance still using Ingress routes, follow the [Gateway cutover guide](./ingress-cutover.md).
  1. Run `dcctl install <provider>` to prepare the cluster, then `dcctl upgrade <provider> <instance> --ingress-controller auto` for each affected instance. Use this step for Gateway class or hostname changes. Set `ingress.gateway.className` in the values file, edit the Instance's `spec.host` for HTTP, or pass `--mqtt-host` for MQTT.
  2. Wait for the Gateway to report `Programmed` and the GatewayClass and routes to report `Accepted`. Check TLS and traffic through the Gateway, then move DNS where applicable. On a local cluster where the old controller owns ports 80 and 443, use the Traefik `kubectl port-forward` command printed by `dcctl install`.
  3. Run `dcctl upgrade <provider> <instance> --drop-legacy-ingress` on v1.18 once traffic has moved. Before running it, confirm with `kubectl -n dci-<instance> get gateway devicechain` that the Gateway is `Programmed`. Run `kubectl -n dci-<instance> get httproute -o yaml` and check each instance route under `status.parents`. The entry for the `devicechain` Gateway must have `Accepted=True` and an `observedGeneration` that matches the route's `metadata.generation`. The v1.18.0 command checks certificate readiness and issuer for a Gateway using HTTPS. If you remove the routes with v2.0, the command also requires a `Programmed` Gateway, an `Accepted` GatewayClass, and the deployed chart's HTTPRoutes to be `Accepted` by that Gateway. The v2.0 command refuses missing or incomplete user-supplied HTTPS Secrets and warns if DNS still points to the old controller or cannot be verified.
  4. After the cutover, remove a `dcctl`-managed legacy controller with `dcctl install <provider> --remove-legacy-ingress`. This can also be done on v2.0. If `dcctl` manages the old controller but cannot verify its Helm release, install stops. A separately managed controller is left in place. For ownership checks with a separate OpenTofu state, see the [Gateway cutover guide](./ingress-cutover.md).
- **If you run your own ingress-nginx under the upstream release name (`ingress-nginx`).** `dcctl` reads ownership from its own state and never adopts or removes a controller it did not install. You have three options:
  1. Safest: finish the Gateway cutover on v1.18 first. Once the instance is served through the Gateway, the v2.0 `dcctl install` and `dcctl upgrade` leave your controller unchanged, and `--remove-legacy-ingress` finds nothing to remove. On a local cluster your controller keeps ports 80 and 443, so reach Traefik through its NodePort or `kubectl port-forward`.
  2. If the controller is already on the cluster before the v1.18.0 `dcctl install`, a plain `dcctl install` fails with `cannot re-use a name that is still in use` and leaves the cluster part-installed, and `dcctl upgrade` and `bootstrap` then refuse until the install completes. Run `dcctl install <provider> --remove-legacy-ingress` instead. It leaves your controller unchanged. It refuses, changing nothing, while any Ingress names the `nginx` class, including your own applications' Ingresses and an instance still served by Ingress objects.
  3. Otherwise uninstall your controller before the v1.18 step, so that `dcctl` installs and tracks its own. This interrupts every host that controller serves: plan a maintenance window.
- **v2.0 Gateway checks and settings.** The v2.0 chart no longer renders Ingress objects. An upgrade or sync that prunes them can remove routes still carrying traffic. The early `dcctl install` check stops before updating the operator, CRD or install record if an instance has attributable Ingresses and no live Gateway. A live Gateway satisfies that early check. Complete the traffic checks and cutover above before upgrading. List the instance’s live Ingresses with `kubectl -n dci-<instance> get ingress`.
  - The chart can detect legacy Ingresses only when it can list them, when they carry the release annotations or v1.18 names, and when `ingress.removeLegacyRoutes` is unset or false. Offline renders and client dry runs skip the live check. `dcctl` also checks the previous Helm manifest and sets `ingress.removeLegacyRoutes` after its drop checks pass.
  - `ingress.controller` accepts only `gateway`, and `dcctl` rejects `--ingress-controller nginx`. The chart no longer accepts `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` or `ingress.legacy`. In a `dcctl` values file, the CLI warns and ignores the first three if already recorded, and rejects new or changed values and any `ingress.legacy`. Removed settings from the previous release are dropped.
  - The `--drop-legacy-ingress` and `--remove-legacy-ingress` flags and `dcctl install --aws-nlb nginx` or `all` are deprecated and still work in v2.0.
- **Enforce OAuth scopes on every existing instance while it is still on v1.18.**
  - Update OAuth clients first. Since v1.2, naming a `resource` with a missing or blank `scope` in a `client_credentials` request has been deprecated. In v2.0, `/oauth/token` rejects it with `invalid_scope`. Send an explicit scope such as `read-only`, or omit `resource` if the client needs an unbound write token.
  - Set `functionalAreas.user-management.unscopedClientCredentials` to `enforce` in the values you carry forward.
  - For a dcctl installation, apply the values with v1.18 `dcctl upgrade`. Wait for every user-management replica to finish rolling out with enforcement enabled before running v2.0 `dcctl install`, which checks the v1.18 workloads of every declared instance.
  - In v2.0, `observe` logs a startup warning and the scope rule is enforced.
  - In queries for `devicechain_usermanagement_oauth_unscoped_client_credentials_total`, use `verdict="rejected"` in place of `verdict="would_reject"`.
- **Finish hardware replacements before you upgrade.** While you are still on v1.18, save the new unit's credentials and confirm that it can connect. The upgrade blocks `replaceDevice` and afterwards v2.0 refuses replacements until the writer census is on. **If you replaced devices on v1.18 and want to go on doing so, turn the census on** as described under "Prepare the writer census" below. **A device that was replaced on v1.18 cannot be replaced again on v2.0**: register its new hardware as a new device.
- **Finish or abort firmware rollouts before you upgrade.** v2.0 does not update the devices that a v1.18 rollout has not reached yet, and that rollout stays open. Abort it and start a new one after the upgrade.
- **Let commands for HTTP pull devices finish before you upgrade.** v2.0 does not hand out a command that v1.18 queued for a device on the HTTP pull channel, and it does not accept the device's acknowledgement or response to one. Let the devices collect and answer their commands first, or send the open ones again after the upgrade. MQTT devices are not affected.
- **Let campaign cycles finish before you upgrade.** A campaign plans each cycle up to 36 hours ahead. In a cycle that v1.18 planned, v2.0 skips every device that has not been sent its command yet, with the reason `DEVICE_REPLACED`. If such a cycle must run, delete the campaign and create it again after the upgrade.
- **After the upgrade, a retry reaches fewer devices.** Retrying a command batch or a campaign cycle leaves out devices that were refused the first time, and devices from a batch or cycle that was sent before the upgrade. Send those devices a new command.
- **If the upgrade stops at the replacement block,** fix the cause and run `dcctl upgrade` again. The log names the step that failed.
  - **A lock or connection timeout:** another session holds a lock that the migration needs, or the database has no free connection. The error names the table when the database reports it. End the blocking session.
  - **The block is not active:** it is missing, switched off or altered, for example after a manual change or a restore. Sign in to the relational database with the login in the Secret `dci-<instance>-rdb-dm-serve`. If it was only switched off, run `ALTER TABLE "device-management".device_replacements ENABLE ALWAYS TRIGGER block_unprepared_replacement;`. If its trigger or function is missing or changed, run `DELETE FROM "device-management".device_management_migrations WHERE id = '20270412000033';` and check that it reports exactly one deleted row. The next upgrade run installs the block again.
- **Use `read committed` for PostgreSQL writes.** Default PostgreSQL installations need no change. The database refuses changes to a device's `SHARED` attributes, and changes to a tenant's partition or pin, at any stricter isolation level.
  - Before the upgrade, run `SHOW default_transaction_isolation;` in the instance database with the instance's login. If it answers anything else, reset the server, database or login override to `read committed`, and restart any external connection pooler such as PgBouncer so that its connections pick up the new setting. Keep the setting after the upgrade.
  - `dcctl upgrade` checks each login that writes device attributes before it stops the services. If it refuses, follow the instructions it prints and run it again.
- **Deleting a tenant retires its token for good.** Stop reusing tokens of deleted tenants, and update provisioning scripts that do. A new token can no longer equal a deleted or live tenant's token, and a difference in capitalization alone does not count. The display name can stay the same, and existing tenants are not affected.
  - Before you upgrade, compare your tenants with your deletion history. A tenant that was created with a reused token can still be reached by a delayed deletion or message of the earlier one. Also look for live tokens that differ only in capitalization.
  - After a restore, reconcile the token history before you create tenants.
- **device-management and command-delivery sign in to the database with their own logins.** During the pause, `dcctl upgrade` moves each of the two schemas to a role of its own and gives the service a login that acts as that role: `<id>_dm-serve` and `<id>_cd-serve`. The instance's login `<id>` can no longer read or write these two schemas, so change any script or report that reads them with it.
  - The two logins take their connections from the instance's existing limit.
  - If you restore a backup taken before this change, `dcctl bootstrap` makes the move before it starts the services.
  - To rotate one of these passwords, delete only its Secret in the instance namespace and run `dcctl upgrade`. The Secrets are named `dci-<instance>-rdb-<area>-<purpose>`, with `dm` or `cd` and `serve`, `migrate` or `purge`. Rotating a `serve` password restarts that service's pods.
- **Only the services' own database logins can write device attributes, commands and the control records beside them.** PostgreSQL refuses any other login, a superuser included, with the error `writer below control protocol floor`. If you have a script that writes these tables, use the API instead.
- **Leave room for a few more connections.** Tenant deletion now uses a database login of its own, `<id>_tenant-purge`, which needs 4 more connections on the relational store for each instance. `dcctl upgrade` creates it with its Secret `dci-<id>-rdb-tenant-purge`, and refuses before it changes anything if the store has no room. User-management does not start without the login: if the Secret is deleted, run `dcctl upgrade` to create it again. If you limit NATS connections, allow one more for each `command-delivery`, `device-management` and `update-management` pod.
- **With update-management installed, device-management restarts once more at the end of the upgrade.** dcctl submits the Helm release a second time, which opens firmware rollouts. Until then they are unavailable. If dcctl is interrupted between the two steps, the next `dcctl upgrade` opens them. The upgrade also creates one more Secret, the credential device-management uses to reach update-management.
- **Devices that pull commands over HTTP must act only after an accepted acknowledgement.** The device already had to acknowledge a command before acting on it. It must now also wait for the `204` answer. On a timeout, `429` or a `5xx`, it must send the acknowledgement again. On `401`, it must refresh the credential first. On `403`, `404` or `409`, it must stop and discard the command. Check device firmware that acts without reading the answer. The C# SDK already throws on any answer other than `204`. See [HTTP command pull](../concepts/commands.md#http-command-pull).
- **Review LoRaWAN downlink webhooks before you upgrade.** Check both the draft and the latest published version of each connector. Remove any name in `headers` or `authHeader` that starts with `X-DC-` or is `Proxy-Authorization`, in any capitalization. For `authHeader`, use the default `Authorization` or another header your network server accepts. Enter the API token again, save and publish the connector. v2.0 marks affected commands as `UNSENT` and records the reason in the dead letters. To see them, run `dcctl dead-letters list` with `--kind command --source outbound-connectors`.
- **Before every later upgrade, return tenants that enforce control holds to `SHADOW`.** This does not concern the move from v1.18, where no tenant can enforce. It applies once you use [enforcement](../guides/enforcing-control-holds.md#upgrade) on v2.0, a release candidate included: return each tenant, wait until the return is `COMPLETE`, upgrade, wait for the rollout to finish, and request enforcement again. A tenant that still enforces when pods of another release start stops with `RECOVERY_REQUIRED`, and no commands are accepted or sent for it until you return it to `SHADOW`.
- **Remove duplicate JSON members from an instance configuration Secret that you manage.** Helm now rejects them in the Secret and in its mounted copy. Remove the duplicates before upgrading and keep the effective configuration. With `instance.existingSecret`, set `instance.existingSecretChecksum` to the SHA-256 digest of the updated `instance-runtime` document. With `instance.configMountSecret`, create a new versioned copy that contains both cleaned entries and point that value to it. Keep the existing root key in the dedicated Secret and the `instance` entry, and omit it from `instance-runtime`.
- **Remove variables the chart now sets.** The chart sets `DC_POD_NAME`, `DC_NODE_NAME` and `DC_COMMAND_RELEASE` for command delivery. Entries with these names in `functionalAreas.command-delivery.extraEnv` are ignored and can be removed.
- **Widget SDK imports.** In v2.0, import these names from `@devicechain/widget-sdk` instead of `@devicechain/widgets`: `pickSample`, `optBoolean`, `WidgetProps`, `WidgetComponent`, `WidgetFrame`, `WidgetSubjectProvider`, `WidgetSelectProvider`, `useWidgetSelect`, `WidgetTimeZoneProvider`, `useWidgetTimeZone`, `WidgetThemeRootProvider`, `useWidgetThemeRoot`, `WidgetCandidatesProvider`, `useWidgetCandidates`, `useFlashOnChange`, `flashTextStyle`, `flashBackgroundStyle`, `FlashValue`, `fitValueFont`, `useMeasurementStream`, `useAlarmStream`, `useCommandStream`, `useLocationStream`, `useDatasourceAvailability`, `useDashboardHub`, `useHubConnectionState`, `HubConnectionBadge`, `useResolvedBindings`, `useViewerBindings`, `useSlotCandidates`, `useCandidates`, `css`, `FlashDirection`, `WidgetFrameProps`, `WidgetSelect`, `WidgetCandidates`, `MeasurementStreamState`, `AlarmStreamState`, `CommandStreamState`, `LocationStreamState`, `CandidatesState`, `DatasourceAvailability`, `HubConnectionBadgeProps`, `ThemeVar`.
- **ECharts imports.** Import these names from `@devicechain/widget-sdk/echarts` instead of `@devicechain/widgets`: `EChart`, `buildLineOption`, `buildGaugeOption`, `resolveChartTheme`, `useChartTheme`, `EChartOption`, `LineChartOptions`, `GaugeChartOptions`, `ChartTheme`.
- **Other widget imports.** Use `BuiltinOptionIssue` from `@devicechain/widgets` in place of `OptionIssue`. Replace `WIDGET_CHANNEL[id]` with `builtinWidgetDescriptors[id].channel` and `WIDGET_BINDS_DATASOURCE[id]` with `builtinWidgetDescriptors[id].datasource.mode !== 'none'`. Replace `isTerminalStatus` with `isTerminalCommandStatus` from `@devicechain/dashboards`.
- **Exhaustive TypeScript switches.** If your code switches exhaustively over `DatasourceSelector['kind']` or `DatasourceSelectorKind` from `@devicechain/dashboards`, add `case 'fleet'`. Also handle `fleet-total` in exhaustive switches over `WidgetType`.
- **Prepare the writer census if you replace devices or plan to enforce control holds.** Both need it, and it is off by default. Turn it on with `claimReadinessCensus.enabled: true` in a `--values` file for `dcctl upgrade`. The file replaces the values recorded for the instance, so keep your other settings in it. To replace devices, you can turn it on at any time, also for tenants that already exist. To enforce control holds, turn it on before you create the tenants that should enforce later.
  - It needs Kubernetes 1.30 or newer and the release images that `dcctl` installs. The account that runs `dcctl` must be able to manage a Role and RoleBinding in `kube-node-lease`, read the `dc-<instance.id>-owner-tls` Secret in the instance namespace, and create a ClusterRole and ClusterRoleBinding for TokenReviews.
  - Leave `DC_OWNER_DM_ACCOUNT`, `DC_OWNER_CD_ACCOUNT` and `DC_OWNER_POD_NAME` out of `extraEnv`. If the chart creates the shared service account, choose a `serviceAccount.name` that differs from the dedicated accounts. The chart refuses these conflicts.
  - When you turn the census off again, run the upgrade without `--skip-infrastructure`, which removes the extra grants.
- **If you enabled the optional Fleet provider on v1.18.** You installed it with Helm, so upgrade it with [`helm upgrade` and your provider values file](https://docs.devicechain.io/deployment/fleet-manager#rerun). `dcctl fleet-manager install` refuses a release with `provider.enabled`, and `dcctl fleet-manager provider upgrade` only handles a provider that dcctl installed. Do this first:
  - Create a new database Secret with `ca.crt` and a `dsn` that uses `sslmode=verify-full` and a hostname that matches the server certificate. Set `provider.databaseSecretName` to it, and keep the old Secret until the rollout finishes.
  - If your values include `provider.console`, give each of its Secrets a name that no other provider or image-pull Secret uses (by default `fleet-standing`, `fleet-console-trust` and `fleet-browser`). Otherwise the upgrade fails with `providerIdentity requires dedicated Secret names`.
  - Keep adoption keys out of the PostgreSQL logs. For the fleet runtime login, set `log_parameter_max_length` and `log_parameter_max_length_on_error` to `0`, and `debug_print_parse`, `debug_print_rewritten` and `debug_print_plan` to `off`. If `auto_explain` is loaded, set `auto_explain.log_min_duration` to `-1`. Turn off parameter auditing, and keep the provider and dcctl away from proxies that log SQL. These settings apply at the next login, so reconnect the v1.18 pools and check with `SHOW` before you upgrade. If you cannot check, pause adoption. Keep the settings afterwards.
- **Scripts that run `dcctl install`.** Pass `--ui=plain` to keep plain text output and prompts, even on an interactive terminal. With the v2.0 default, runs without a terminal or with a redirected stream still use plain text.
- **.NET and Unity SDKs: readings older than about a year.** `EmitMeasurementsAsync` and `EmitLocationAsync` now throw `ArgumentOutOfRangeException` when `occurredTime` is more than 365 days and 23 hours in the past, before anything is sent. The platform refuses readings older than 366 days. Before, MQTT could confirm such a reading that the platform then discarded. If your app uploads old readings, handle the exception before you update the SDK.
- **Prepare for eSIM inventory if your devices report it.** DeviceChain can now record the eSIM of a device: its EID and its profiles. Reports only record inventory and never switch a profile.
  1. If PostgreSQL logs or samples statements, set `log_parameter_max_length = 0` for the device-management database login. Otherwise searches for an exact identifier and inventory writes can be refused.
  2. After the upgrade, grant `device:esim:identifiers:read` to roles that need full EIDs and ICCIDs or exact identifier filters. Others see the last four digits.
  3. Let devices publish `esim.inventory` over MQTT. Reports from before the upgrade must be sent again. An operator with tenant-wide `device:write` and `device:esim:identifiers:read` can enter a device's inventory with `seedDeviceEsim`, which returns `false` if the device has already reported.
- **eSIM reports for hardware that was replaced before the upgrade.** After the upgrade, reconnect the new unit and send its eSIM inventory again. If you saved the latest `replacement.id`, append `~{replacementId}` to its report topic and the unit is identified at once. On the usual topic, publish at QoS 0 or 1 more than 13 hours after the replacement, or after the last credential of the earlier hardware was disabled, deleted or moved, whichever is later. Reports refused for this reason count under `replaced_unit` and go to the device's dead-letter stream.
- **Publish outstanding intent drafts again after the upgrade.** This matters only if you plan to use intent promotion review (Preview). A version published on v1.18 has no recorded authors, so make a fresh edit and publish it before you request a review. Grant `intent:actuation-policy` to custom roles that decide whether a tenant uses reviews.
- **New public links are refused for chart settings they cannot show.** v1.18 accepted such charts, but the public view ignored the settings and drew bucket averages. v2.0 names the chart and refuses the link. To share a chart, use Line, turn off period comparison, group by measurement, choose Average and set the bucket width to Automatic. Publish the dashboard, then create the link. Boards with fleet totals cannot be shared.
- **After the upgrade, reload every open dashboard editor.** A v1.18 editor that is still open in a browser drops the new **Broadcast show** and **Depth** settings when it saves. It refuses to open a board that uses detail states, fleet inventory or view context in downloads.

#### What is new in v2.0.0 {#v200-whats-new}

- **These interfaces leave Preview in v2.0.** The [versioning policy](./versioning-policy.md) now covers them:
  - **Commands and approvals:** in-session `stepUp`, and `originClass` evidence on commands and batches.
  - **Backups:** stream and object backups, with verification and restore planning.
  - **Devices:** in-place X.509 renewal, and profile capability discovery and authoring with the lighting vocabulary.
  - **AI agents:** the MCP skill names, resource URIs and prompt names, and the MCP tools that read intent plans, details, version history, shadow reports, configuration counts and events.
  - **Intents, holds and usage:** the automation area's opt-in entry point and `automationInfo`, the GraphQL operations that observe, preview, draft and publish intents and read shadow results, the operations that record control holds and check what they would refuse, and the two admin usage queries. Those report daily lower bounds, in whole numbers.
  - **Commands of `dcctl`:** `setup` and `doctor` with their exit codes, `rollout-fence status`, the `intent` read and lifecycle commands including `preview`, `usage export` for daily event usage, and the observation-only `fleet-manager install` and `uninstall` with the `FleetManager` record and observer chart values.
  - **Console:** the German language.
- **Still in Preview:** control enforcement, pending holds, intent promotion review, intent activation, rollout-fence writes, the optional Fleet provider and `dcctl usage export --include-admissions`.
- **Install DeviceChain with `dcctl`.** Follow the [installation guide](./bootstrap.md) to prepare the cluster with `dcctl install` and create an instance with `dcctl bootstrap`. Both commands offer a [terminal installer](./install-terminal-ui.md). In v2.0, `dcctl install` opens it by default on an interactive terminal. It uses plain output in CI, when a stream is redirected, and with `--yes`, `--dev` or `--dry-run`. Use `dcctl upgrade` to update the instance. For an instance already installed with Helm, see [upgrading an existing Helm installation](#chart-only-upgrade).
- **Control holds can refuse (Preview).** A platform operator can switch one tenant at a time from `SHADOW` to `ENFORCE`. There, a live hold refuses the shared configuration writes and commands it covers with `CONTROL_HOLD`, except a person's own direct action. No tenant is switched by the upgrade: in `SHADOW` a hold is recorded at once and blocks nothing. See [Enforce control holds](../guides/enforcing-control-holds.md).
  - Only tenants created on v2.0 with the writer census on can be switched. The tenants you upgrade from v1.18 stay in `SHADOW`.
  - Only commands over MQTT 3.1.1 are covered, so HTTP command pull, desired configuration, MQTT 5 connections and firmware updates are closed for a tenant while it enforces.
  - The admin API requests enforcement, aborts a request, and returns a tenant to `SHADOW` after an operator has confirmed the holds that end with it. `tenantControlAdmissionReadiness` names what blocks a tenant.
  - If a command delivery process stopped while it was sending, enforcement stays blocked for every tenant. `blockedCommandPublishers` lists such processes. Once you have made sure that such a process is stopped for good, `assumeCommandPublisherSends` records that its commands may have been delivered. They are never sent again and end with an unknown outcome.
- **Replacing a device's hardware closes the old unit's work first.** Before the new unit takes over, the platform closes the commands and firmware updates meant for the old one and ends its connection. If a replacement stops part way, anyone who may change devices can continue it.
  - The history says whether everything was closed, or whether an operator confirmed what could not be ruled out. A tenant that does not enforce control holds always needs that confirmation.
  - Rules can still combine readings of both units.
  - Replacement needs update-management and the writer census. The default installation includes update-management, but the census is off by default. Without either one, `replaceDevice` is refused. See [how to turn the census on](../guides/enforcing-control-holds.md#census), which needs Kubernetes 1.30 or newer.
  - `DeviceReplaceResult.sessionsEnded` is new in the GraphQL schema. `false` means that the platform could not confirm that the old unit's sessions ended. The result still carries the new unit's one-time credential.
- **Reissue commands after replacing a physical unit.** From the console's command history or the Command Delivery API, you can reissue a finished command to the unit now in service. The new command links to the original. If the outcome is unknown, you must confirm that the original may already have run.
- **Rule commands keep working when a reading names no physical unit.** A rule that fires from ordinary MQTT readings, a group of devices or a silence that no reading started still sends its command: to the original device, and to a replacement only when the rule was triggered at least a minute after the replacement took over command delivery. For a silence, the time that counts is when the reading that started it was received, not when the rule fired. After a replacement, a reading that the old device sent with QoS 2, or that your own broker held back, can still start a rule for the new device.
- **Configure certificate renewal on the provisioning profile.** In the Console, members with `device:write` can enable in-place renewal, set a grace period (in hours or days) for renewal after expiry, and retire the old certificate when the replacement first connects successfully.
- **Firmware in Bulk changes.** Roll out an artifact to an ordered device list with rate and concurrency limits and an optional first-device canary. Review the sealed artifact digest and recorded signer before starting, and follow reservations and attempt outcomes from the change detail page.
- **Python device SDK (preview).** Install the [Python SDK](../reference/python-sdk.md) from `sdks/python` to send events and answer commands over MQTT with TLS. Python 3.10 or later is required. Devices can use an access token or an X.509 certificate. The SDK is a preview, and a live-broker interoperability check is pending.
- **Public dashboard share links.** When an instance operator enables them for a tenant, authorized members can create, copy and revoke links for published dashboards from the Console's Share drawer. Anyone with a valid link can view that published version and its eligible device readings without signing in. The view is read-only, and a link keeps showing its saved version after a newer one is published. Sharing stays off by default, and existing tenant allowlists carry forward.
- **Detail views and full-page dashboards.** Open device-specific detail views from a dashboard and return through its breadcrumbs. You author and preview them in the Console. Public links can show detail views within their device and measurement scope, up to 12 levels deep. Full page fills the viewport and keeps the board's look.
- **Depth for dashboards.** In the dashboard editor, choose **Depth** under **Board look** to add layered shadows or a glass finish. A panel rises only when it shows an alarm or a threshold reading at severity `major` or `critical`. Create a new public link to show the look on a dashboard you already shared.
- **Clearing Depth or a broadcast through the API.** `canvas.depth` and `broadcast` are kept when you replace a draft. To remove one, send `clearSettings` with `CANVAS_DEPTH`, `BROADCAST` or both, and the draft's current `expectedUpdatedAt`. Otherwise the server answers `DASHBOARD_SETTING_CLEAR_REQUIRED`.
- **Dashboard broadcasts.** Build a timed show from a dashboard and its widgets using **Broadcast show** in the dashboard editor, then open the published dashboard in kiosk mode. The show can cut to new alarms from devices used by the show and resume the scene. It shows feed problems on screen and follows the display’s reduced-motion setting. The on-screen previous, pause and next buttons fade after a few quiet seconds and return on pointer, touch or key activity, or when one of them is focused.
- **Dashboard template gallery.** Open **Dashboards → New dashboard** to preview eight starter layouts, including smart building, energy, cold chain, indoor air quality and an operations wallboard. See which devices each layout uses and choose a template to create a draft.
- **Fleet total widget and latest-reading API.** Summarize the latest readings of one measurement across a device group, device type or customer: sum, average, minimum, maximum or the number of reporting devices. The card covers the devices the viewer can access, shows when it was calculated and says how many devices contributed, for example 48 of 50 with two stale. Public links cannot show fleet totals.
  - The device-state API's `fleetLatestMeasurement` returns the same statistics and requires `state:read` and `device:read`. It refuses targets with more than 20,000 visible devices and results with unknown or mixed units, and returns an error code instead of a partial result.
  - The device-management API's `fleetMeasurementMembers` lists the visible members and requires `device:read`. Set `cap` from 1 to 20,000. If your access is scoped, query a group or customer within your scope.
- **Dashboard fleet inventory.** Enable inventory browsing on a device slot to page through devices, explore the asset hierarchy, or choose from static and published dynamic device groups. Picking a device updates the widgets bound to the slot.
- **Dashboard fleet maps.** Opt in to group nearby device fixes, browse cluster members by keyboard, and spot stale fixes. Add selected geofence boundaries to the map for viewers with access to them.
- **Interactive floor plans.** In a live dashboard, select an image hotspot to choose a device or room for linked widgets, or to open a published board. Hotspots can show names and live readings with units. Markers use threshold colors and have accessible threshold band names.
- **Time-series bars, areas and period comparison.** Plot bucket statistics as bars or an area, and compare the same statistic with an earlier window. Earlier data keeps its original dates in the chart and the CSV. Missing buckets are identified, and a bucket cut by the window is marked partial. The comparison is left out if the windows overlap or the shift is not a whole number of buckets. Bucketed windows and CSV exports now start and end on whole minutes. Existing charts keep their settings. Public links show line charts only.
- **The built-in world map follows your theme.** Map widgets and the geofence editor switch between light and dark without resetting the view, markers, or fence in progress. Maps using a tile provider continue to display that provider’s tiles.
- **Wallboard evidence.** Opt in to include the current selection, time range, and freshness in board ZIP downloads. Kiosk controls wrap above the board, and playlists retry a failed preload after a connection loss.
- **Dashboard widgets are easier to read and use.**
  - Alarm tables, timelines and chart legends use display names when available, with the alarm key as a fallback. Viewers can filter the loaded rows of an alarm table by severity or state.
  - Latest-reading cards, gauges and stat cards can show the active threshold label. Stat cards can color a decrease as an improvement, for example when consumption goes down.
  - Symbols, cards and counters that show a device can select it for other widgets on the board. The SCADA widget adds nine energy symbols.
  - Time ranges, selections and tooltips are now DeviceChain's own controls and work from the keyboard. Long labels wrap, scroll or are shortened instead of being cut off. Existing boards need no changes.
- **Dashboard commands are not sent twice.** Send stays disabled while a widget waits for a reply, and the second click of a double-click is ignored. If a reply is lost, a retry with the same device, command and payload reuses the submission token, so the server recognizes it. A custom host must pass on the `{ token }` it receives in the optional fourth argument of `WidgetActions.sendCommand` in `@devicechain/dashboards`.
- **Command widgets keep the newest actual state.** A reading that is observed earlier but delivered late no longer replaces a newer one.
- **Alarm timeline and presence transitions.** Both widgets now read up to 1,000 entries of a range instead of 100, continue from the last one when newer entries arrive, and reload with the board's Refresh button after a failed read. The timeline states that it shows only each alarm's latest cycle.
- **Dashboard saves preserve unfamiliar fields.** When the Console can open a dashboard, saving it or exporting its dashboard JSON keeps fields and widgets this editor version does not recognize. Exporting as a template omits unrecognized fields, widget options and widgets.
- **eSIM inventory.** The device's eSIM tab shows its inventory and where it came from, and authorized operators can record it there. The device list, its CSV export and GraphQL filter devices by inventory or connectivity provider. An EID or ICCID belongs to one device per tenant at a time. Exact identifier searches stay out of the URL, and MCP device tools respect the caller's identifier permission.
- **Console home.** Check active alarms, recent disconnects, bulk changes, rollouts and items waiting for your approval on one page. Your access determines which panels appear. An empty device registry shows steps for connecting your first device and checking that its data arrives.
- **Live demo on Console Home.** In a tenant with an empty device registry, start a 12-sensor cold storage demo and watch temperatures, door readings, and an alarm on a published dashboard. The demo runs in your browser tab. You can resume it after a reload or remove the demo resources from Home.
- **Device overview.** Under **Devices**, select a device and open **Overview** to see its connection status, latest readings, active alarms, location, pending work and recent activity. You can acknowledge alarms directly when you have permission.
- **Search from the console header.** Open Search or press Ctrl+K (⌘K on Mac) to jump to pages, look for devices, dashboards and other resources by name or token, open a new device or dashboard form, or switch between light and dark themes.
- **Filter the Devices list by status.** The new Status filter shows only online, offline or disconnected devices, with correct pages and totals across the whole fleet. The Online and Offline totals on Home open the list already filtered. Status replaces the other list filters and does not combine with them. In a `deviceStates` search, set the optional `presenceSource` field to `ASSERTED` or `INFERRED` to tell a reported disconnect from silence.
- **Start bulk changes in the Console.** Open **Bulk changes → Start a change** to review a shared setting change for a list of devices before starting it. You can follow progress and individual results, pause the change, preview a resume, abort, or create a reversal for separate approval. The Console shows the last retryable error, how many devices wait to retry, and why posting waits. GraphQL adds `BulkChange.lastErrorAt`, `BulkChangeLine.lastErrorAt` and `BulkChangeProgress.retrying`. The change-type filter marks the kinds that are still in Preview.
- **A more accessible console.** You can open every list row from the keyboard, wire rules in the canvas without a mouse, and jump past the navigation with **Skip to content**. Dialogs return focus to the control that opened them. Buttons, menus and messages have accessible names, and low-contrast texts were darkened in both themes.
- **The console works on phones and narrow screens.** Pages no longer scroll sideways, headings and actions wrap, wide tables scroll by touch or keyboard, and touch targets are larger. List filters and dashboard actions open from one button each. Date and time fields follow the console's theme and language.
- **Number fields in the console.** They keep the digits you type and do not change when you scroll. A form that would have saved the last valid number without notice now keeps its save button off, and says why, while a field holds text that is not a number.
- **A page that fails to load can be retried.** After an upgrade replaces the console files under an open tab, or when the connection drops, a page or panel that did not load showed an error whose **Try again** button did nothing. It now fetches the page again, and **Reload** is offered beside it.
- **Tenants are shown by name.** The sign-in picker, the tenant switcher, the admin console, the dashboard viewer and the OAuth consent page show the tenant's name with its ID, so you can tell tenants with the same name apart. A tenant without a name appears by its ID. Clients can request `tenantName` in the membership list and still select a tenant by ID.
- **`dcctl` accepts a tenant's name wherever it takes `--tenant`.** An exact ID wins. If two tenants share a name, dcctl lists their IDs. A command that changes something without a terminal needs the ID.
- **New tenants get a generated ID.** The Console generates a UUID and shows it with a copy button, and `createTenant` generates one when you omit the token. If an answer is lost, a retry with the same ID confirms the tenant instead of creating a second one, so an API client that may retry should save and send its own UUID. `dcctl tenant create` does the same, and `--resume` resends a saved request. You can still choose an ID through the API, and existing tenants keep theirs.
- **`dcctl` retries chart downloads after network failures.** During install, upgrade or recovery, it retries only when every reported error is a chart download network failure.
  - Up to three attempts are made, with waits of 5 and 15 seconds. A retry is scheduled only if its wait fits within ten minutes of the first attempt's start. Before applying again, `dcctl` checks that the cluster identity still matches and that it still holds the cluster lease. If retries run out, the error names the host and number of attempts. Rerun the same `dcctl install` command to resume an interrupted install.
- **`dcctl upgrade` checks the cluster lease before recording upgrade settings.** If another process takes over the lease while the command reads the Instance declaration, the original run now stops before recording its target version and settings.
- **Safer instance removal.** `dcctl destroy` stops if Helm reports an uninstall error other than a confirmed missing release, or if the release record remains. Infrastructure and database teardown wait until the release is confirmed gone.
- **Database schema verification at startup.** If a query times out, the pod log identifies the query and Kubernetes restarts the pod to retry. A lock or a busy database is a likely cause. During a retry, find the waiting session in PostgreSQL's `pg_stat_activity` and use `pg_blocking_pids(pid)` to identify blocking sessions.
- **Alarm history.** Device Management now records each cycle of an alarm. For alarms from before the upgrade it can recover only the latest stored cycle, and it skips cleared ones with identical raise and clear times. Cycles are removed 30 days after they clear. Change that with `functionalAreas.device-management.config.alarmCycleRetentionDays`. Open cycles and the alarm itself are kept.
- **Alarms are named the same way everywhere.** The Alarms page, the Alarms tab on a device, dashboards and Home show the alarm's authored name and the device's name. The alarm key and the device token show only when there is no name. GraphQL clients can request the alarm name, the metric and unit of the last reading, and the device's name. That needs tenant-wide `device:read` in addition to access to the alarm. Alarms from before the upgrade may lack these details until they are raised again.
- **Alarm notifications recover better.** Each destination gets its turn before failed ones are retried, and destinations that accepted the page are skipped. Another scheduler can take over an interrupted escalation tier, the final one included. Destinations that stay undelivered are named in a dead letter. A crash can still repeat a page.
- **Notification channel edits.** A channel's address and credential are now saved together, and each delivery reads the current pair just before sending and keeps it for all retries of that send. If saving a channel failed on v1.18, check its address and enter the credential again after the upgrade.
- **A command is checked again at the moment it is sent.** A command that expired, or whose device was disabled, while the platform waited for a database lock is no longer sent. The check a transport makes just before it acts now covers expiry and a disabled device too. A disabled device's command is `HELD` until the device is enabled. A command refused because it expired usually ends as `EXPIRED`, but it can still end as `TIMEOUT` if the expiry sweep reaches it before the refusal is recorded.
- **Lost command responses.** Before it marks a command as failed, command delivery now checks that the response belongs to the same device and the same dispatch. A response that lacks that proof stays visible in the dead letters and leaves the command unchanged.
- **Command recovery.** A stranded command is retried on an LwM2M wake only when both the recorded route and the device's current presence say LwM2M. Attempts without a recorded route stay `SENT` until they are settled or time out. The record shows which route DeviceChain chose, not what the device received.
- **Campaign retries keep their status.** If a retry was interrupted on v1.18 and left devices marked as refused, run the retry again. It corrects the cycle summary without sending their commands again.
- **Device updates.** A device receives a missed update offer when it next syncs, and finished updates no longer hide active ones for other components. A download is refused before any bytes are sent if its grant expires or its assignment is cancelled while the file is being opened. Two artifact uploads that start at the same moment can no longer be mistaken for one.
- **Intent promotion review (Preview).** Tenants can opt into reviewing an exact published intent after at least 24 hours of observing what its plan would do. Approval lasts seven days. Request renewal starting on the final day. It requires new independent votes on the same current plan, and cannot extend approval beyond 90 days from the original request. While renewal is pending, the previous approval remains visible until it expires. Intent activation is unavailable in this Preview.
- **Fleet provider console (Preview).** The optional Fleet provider now has a web console with its own sign-in. Users with a project grant can view the inventory and accept plans for observation. Accepting a plan records a review and changes nothing on the instance. Sign-in uses DeviceChain accounts and, if you want, an external OpenID Connect issuer.
  - To install it, [prepare the two provider databases](https://docs.devicechain.io/deployment/fleet-provider-databases), then use the `dcctl fleet-manager provider` commands: `bootstrap`, `install`, `enroll`, `finalize`, and `install` again to publish. `--dry-run` previews an install. The console stays private until dcctl has checked every endpoint over HTTPS. See [Publish the provider console](https://docs.devicechain.io/deployment/fleet-manager#provider-console).
  - `provider rotate` replaces a database password, the adoption key, the signing key or the issuer trust, and `--abort` undoes a rotation that has not switched anything yet. Plan a sign-in outage. See [Rotate a credential](https://docs.devicechain.io/deployment/fleet-provider-databases#rotate).
  - `provider uninstall` keeps the observer and the databases, so you can install the console again. `provider restore` brings back a matching pair of database backups. Some orders are not supported yet: after a restore or a reinstall you cannot upgrade or rotate, and after a rotation you cannot uninstall.
  - `provider upgrade` can only repair a console that already runs the same v2 release as dcctl. v2.0.0 has no approved path to a later release.
  - The identity that runs dcctl needs cluster-wide `get` on `nodes`. Do not use a v1.18 dcctl on a console installed by v2.0: its uninstall leaves routes, databases, keys and Secrets behind.
- **The Fleet provider can adopt v1.18.0 instances (Preview).** The v2.0 provider creates adoption plans for instances that run v1.18.0, and still accepts unexpired plans that the v1.18.0 provider issued.
- **Fleet observer changes use the dcctl cluster lock.** Install, upgrade and uninstall report who holds an active lock. Upgrade and uninstall stop if the Helm release changed after it was checked. On a new management cluster, dcctl creates the operator namespace to store the lock. An account that cannot create the operator namespace gets a warning and continues without the lock.
- **Client SDK session changes and request cancellation.** `@devicechain/client` accepts an `AbortSignal` in `RequestOptions.signal`. Setting a different access-token getter clears the schema cache. If your app keeps the same getter when users sign in, sign out or switch tenants, call `invalidateAuthSession()`. Use `getAuthSessionGeneration()` to read the current session generation and `subscribeAuthSession()` to watch for changes. When schema negotiation is enabled, authenticated schema discovery has a 15-second deadline.
- **A campus energy demo.** Run `dcctl sim create campus --manifest campuspulse`, then start `dc-simulator --handshake <file>` with the generated file. On the Alderbank Campus dashboard, see how much electricity eight buildings draw, compare hourly use with the previous simulated day, and track solar production and battery charge. Use the campus plan, building list or alarms to investigate a possible pool leak, a demand spike at the library or a solar inverter trip. Each simulated day takes 24 minutes.
- **A smart-office demo scenario.** Run `dcctl sim create office --manifest officepulse`, then start `dc-simulator --handshake <file>` with the generated file. The simulator provisions one building with two floors, eight rooms reporting temperature, humidity, CO2 and people, and electricity and water meters, on a compressed 24-minute day. It also publishes a dashboard with rooms by floor with floor plans, hourly electricity and water beside the previous period, band captions and alarms you can filter and open.
- **A city air-quality demo.** Create a simulation with `dcctl sim create airpulse --manifest airpulse`, then run `dc-simulator --handshake <file>` with the printed path. On the Brackenford air-quality dashboard, see which of the 12 outdoor stations are reporting and where alarms are active. Select a station on the district map or in the air-score ranking to compare its last simulated day of readings with demo limits. Each 24-minute day includes an afternoon ozone rise, a morning traffic peak, and a station that stops reporting.
- **Drone race simulator.** The `drone-race` simulator manifest runs a seeded eight-drone race with 3D telemetry and reference gate and lap times. For a `drone-race` handshake, run `dc-simulator --handshake <file> --race-output <new-directory>`. The output directory must be new. It receives `telemetry.ndjson` and `truth.json`. Board recordings preserve elevation when available.
- **A dead letter is no longer lost when the database or broker is down.** The notice of an exhausted delivery now waits and is retried until the dead letter is written. If a service cannot write a dead letter on its final delivery, the recorder can file it later while the original message is still kept. This recovers the record of the failure. The failed operation still needs separate recovery. `MaxDeliveryRecordsWaiting` can fire during such an outage and clears once the letters are written.
- **A device's last reading is no longer lost after repeated merge failures.** When the live-state merge for a reading failed on every delivery attempt, the reading was settled without being applied. Device state now repairs it, keeps a newer reading if one has already arrived, and tries again if the repair fails. When two replicas change the same device's state at once, the loser retries at once instead of waiting for redelivery.
- **Event persistence.** Event management waits for the broker to confirm failed-event reports before acknowledging their source messages. If publication fails, the broker can redeliver the source within its existing delivery limit.
- **Event rollups and daily usage.** Rollup refreshes and backfills keep their own time limits, retry an interrupted change and no longer affect the limits of other queries. The daily event usage keeps every hour of a day while it catches up after downtime, and a fast clock can no longer close an hour early.
- **Background jobs no longer stall on a leftover database lock.** In v1.18 a failed lock operation could leave a pooled connection holding the lock and delay tenant purges or attribute cleanup. A job now drops the connection when it cannot confirm that it took or released the lock. `devicechain_rdb_advisory_session_cleanup_failures_total{reason}` counts these cases and is expected to be zero. Concurrent device-management jobs also no longer stall each other when only two connections are available.
- **One tenant's failure no longer holds up the others.** Ownership and deletion updates, alarm classification, proposal expiry and update deadlines continue for other tenants when one tenant's work fails or piles up. Expiry now follows the database clock, so a replica with a fast clock cannot expire anything early.
- **A deleted tenant stays deleted.** Both databases keep refusing writes for a retired tenant ID after the deletion completes.
  - Events wait, unacknowledged, while a tenant's state cannot be verified. The new alert `EventPersistenceFenceConflict` tells operators to investigate.
  - During a purge, an LwM2M device that registers again gets `4.03 Forbidden`.
  - A restore stops before the services start if the recovered databases disagree on a deletion. See [Recover the instance](./disaster-recovery.md#recover).
- **Presence demotion reports partial progress.** If a publish fails, GraphQL reports how many events the broker acknowledged on that page and the last acknowledged cursor. `dcctl` prints that progress and says it is safe to rerun the command. Separate sessionless assertions now have distinct deduplication IDs.
- **Clearer NATS login errors.** Services report a permanent startup failure, such as a refused login, at once instead of only at the startup deadline, and keep credentials out of these messages. If a static NATS login lacks a permissions block, the configuration check names it. Correct it with the document that `dcctl broker permissions` generates.
- **HTTP integration credential rotation.** When a replica learns that a credential has been rejected, only pending device and decoder lookups using that credential return HTTP 503. Retry those requests with the current credential. Uplinks and acknowledgements already using the new credential can finish normally. A request already admitted before an integration is disabled can still finish.
- **Broker outages.** Services keep the existing reconnect buffer during interruptions shorter than one hour. After about an hour of continuous disconnection on the main or identity connection, the service closes that connection, discards pending messages and fails liveness, and Kubernetes restarts the pod. External MQTT messages have a separate local queue limit of about an hour, which can add to the outage.
- **Sign-in.** The OAuth token endpoint accepts a freshly issued code on every replica and answers `server_error` instead of `invalid_grant` when the code store does not respond. An invitation that expires while it is being accepted is refused. An interrupted single sign-on setup leaves no incomplete connection behind, and a default role cannot be deleted while it is being assigned. The dashboard viewer signs you out at once and warns you if the server has not confirmed within five seconds.
- **AI provider credentials.** A new provider and its key are now saved together, and an endpoint and its key are read together. Before, a rule draft or a provider test during an edit could send a new key to the previous endpoint. Model selection and key lookup share a five-second limit. If a slow database exceeds it, the draft or test fails without contacting the provider.
- **Bulk changes.** A bulk change that expires while its start request is being processed stays unstarted, and the request returns an expiry error. If you use the snapshot Preview, snapshot changes start again about 35 seconds after the upgrade, once every device-management pod has been seen running the same release. Until then a start or resume answers `BULK_CHANGES_NOT_ACTIVATED`: repeat it.
- **Concurrent device changes answer `STALE_WRITE`.** Creating, editing, moving or deleting credentials, provisioning resets, profile deletions, gateway assignment, device and device type changes and delegated alarm decisions now retry briefly when another write holds the same rows. If the conflict lasts, they answer `STALE_WRITE` and nothing was written: reload and repeat the call.
  - Registration with a provisioning key and secret over HTTPS answers `503 PROVISIONING_UNAVAILABLE` with `Retry-After: 1` when the device stays busy. Certificate registration over MQTT gets the usual connection refusal. The device can connect again.
  - A device import that stops reports how many devices it created. A repeat reports those rows as `EXISTS`.
- **A reused token no longer leads to the wrong record.** If a record is deleted and another one is created with the same token while a request is in flight, the request now leaves the new record alone.
  - A slower delete of a type, a maintenance window, or a notification channel or policy answers `false`. An edit of an inbound integration or a provisioning profile answers `NOT_FOUND`.
  - A retried batch or campaign refuses the reused device token with `RETRY_NOT_ELIGIBLE` instead of sending the old command to the new device. With `allowPartial`, the other devices are still retried.
  - Event lists, measurement summaries and calculated metric previews return the data of one device only. A recreated integration does not inherit frame samples, and event cleanup keeps what belongs to the new record.
- **List totals match their rows.** The member, invitation and service account lists and the notification lists now read a page and its total from one database snapshot.
- **Changes made at the same moment.** A published device profile captures its metrics, commands and rules from one draft state. A new alarm uses one consistent view of the device's owners to decide who can see it. An event or alarm that overlaps an edit uses the edited device, profile or scope. A disabled device stays disabled when an older enable arrives late, and its reports in flight no longer change its configuration state.
- **Deleted records stay deleted, and types and profiles are not left behind.**
  - A write that names a type, profile or other parent no longer brings that parent back if it was deleted a moment earlier. The write fails with "not found". Two gaps remain when a device is deleted while its claim is created or redeemed: the claim can still record that device, or an ownership link to it can remain.
  - Moving a device to another type, or a type or definition to another profile, answers `STALE_WRITE` when another request is changing the same rows. Nothing was written: reload and try again.
  - A type or profile in use cannot be deleted. Deleting a profile that keeps receiving writes gives up after about five seconds and deletes nothing.
- **Check once for records that v1.18 left behind.** After the upgrade, run this query against every database that holds device-management data. It only reads, and it should return no rows. A provisioning profile in the result is why registrations through it fail with `PROVISIONING_MISCONFIGURED`.

    ```sql
    BEGIN READ ONLY;
    SET LOCAL lock_timeout = '2s';
    SET LOCAL statement_timeout = '60s';
    SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
      FROM "device-management".provisioning_profiles c
      LEFT JOIN "device-management".device_types p
        ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'device_types', c.tenant_id, c.token
      FROM "device-management".device_types c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
    UNION ALL
    SELECT 'command_definitions', c.tenant_id, c.token
      FROM "device-management".command_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'metric_definitions', c.tenant_id, c.token
      FROM "device-management".metric_definitions c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL
    UNION ALL
    SELECT 'detection_rules', c.tenant_id, c.token
      FROM "device-management".detection_rules c
      LEFT JOIN "device-management".device_profiles p
        ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
      WHERE c.deleted_at IS NULL AND p.id IS NULL;
    COMMIT;
    ```

  Move each provisioning profile it lists to an existing type, or delete it. Point each device type at an existing profile, or clear its profile. Delete each definition. The query cannot find a parent that v1.18 brought back, because that parent exists again. Delete such a parent again.
- **Spanish and German console texts:** 11 labels with question marks in place of accented letters, mostly in the dashboard hotspot settings, are correct again. The German text on a finished tenant deletion now says that the tenant's token stays retired; it said the token could be used again. The Spanish and German texts shown just before the erasure starts no longer call it a data recovery.
- **Simplified Chinese console texts:** 21 labels that showed only question marks, such as the Filters button on a phone and the dashboard hotspot settings, now show their text.

## Older releases {#older-releases}

When a new minor release line is added, the oldest line documented in full moves here as a short entry. Each entry links to the full notes in the documentation for that version, as they stood at its release, while the site still publishes that version; the site keeps the four most recent releases, and a link to an older version opens that release's entry on this page instead. Each entry also links to its GitHub release. Every release is listed on [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

### v1.18.0 — the bridge to v2.0, bulk changes in the Console, and richer dashboards {#v1180-upgrade}

<ReleaseNoteAnchor id="v1180-before-upgrade" /><ReleaseNoteAnchor id="v1180-whats-new" />

Full notes: [v1.18 documentation](/1.18/deployment/releases-and-upgrades#v1180-upgrade). GitHub release: [v1.18.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.18.0).

### v1.17.0 — bulk changes enable devices and edit group membership {#v1170-upgrade}

<ReleaseNoteAnchor id="v1170-before-upgrade" /><ReleaseNoteAnchor id="v1170-whats-new" />

Full notes: [v1.17 documentation](/1.17/deployment/releases-and-upgrades#v1170-upgrade). GitHub release: [v1.17.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.17.0).

### v1.16.0 — Instance storage moves to v1 under a guarded rollout {#v1160-upgrade}

<ReleaseNoteAnchor id="v1160-before-upgrade" /><ReleaseNoteAnchor id="v1160-whats-new" />

Full notes: [v1.16 documentation](/1.16/deployment/releases-and-upgrades#v1160-upgrade). GitHub release: [v1.16.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.16.0).

### v1.15.0 — permission checks follow the sign-in, and the Instance API groundwork arrives as a Preview {#v1150-upgrade}

<ReleaseNoteAnchor id="v1150-before-upgrade" /><ReleaseNoteAnchor id="v1150-whats-new" />

Full notes: [v1.15 documentation](/1.15/deployment/releases-and-upgrades#v1150-upgrade). GitHub release: [v1.15.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.15.0).

### v1.14.0 — bulk-change evidence is signed for auditors, and dashboards can be shared by link {#v1140-upgrade}

<ReleaseNoteAnchor id="v1140-before-upgrade" /><ReleaseNoteAnchor id="v1140-whats-new" />

Full notes: [v1.14 documentation](/1.14/deployment/releases-and-upgrades#v1140-upgrade). GitHub release: [v1.14.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.14.0).

### v1.13.0 — control decisions are recorded in shadow, and intents can be followed as they change {#v1130-upgrade}

<ReleaseNoteAnchor id="v1130-before-upgrade" /><ReleaseNoteAnchor id="v1130-whats-new" />

Full notes: [v1.13 documentation](/1.13/deployment/releases-and-upgrades#v1130-upgrade). GitHub release: [v1.13.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.13.0).

### v1.12.0 — published intents run in shadow, and device-state writes are steadier under sustained load {#v1120-upgrade}

<ReleaseNoteAnchor id="v1120-before-upgrade" /><ReleaseNoteAnchor id="v1120-whats-new" />

Full notes: [v1.12 documentation](/1.12/deployment/releases-and-upgrades#v1120-upgrade). GitHub release: [v1.12.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.12.0).

### v1.11.0 — intents can be declared and previewed, and control holds record what they would refuse {#v1110-upgrade}

<ReleaseNoteAnchor id="v1110-before-upgrade" /><ReleaseNoteAnchor id="v1110-whats-new" />

Full notes: [v1.11 documentation](/1.11/deployment/releases-and-upgrades#v1110-upgrade). GitHub release: [v1.11.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.11.0).

### v1.10.0 — devices take bulk changes, metrics carry text, and install can be guided {#v1100-upgrade}

<ReleaseNoteAnchor id="v1101-upgrade" /><ReleaseNoteAnchor id="v1101-before-upgrade" /><ReleaseNoteAnchor id="v1101-whats-new" /><ReleaseNoteAnchor id="v1100-before-upgrade" /><ReleaseNoteAnchor id="v1100-whats-new" /><ReleaseNoteAnchor id="v1100-install-terminal-ui" />

Full notes: [v1.10 documentation](/1.10/deployment/releases-and-upgrades#v1100-upgrade). GitHub release: [v1.10.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.1), [v1.10.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.10.0).

### v1.9.0 — updates roll out in cohorts, and tools check what an instance serves {#v190-upgrade}

<ReleaseNoteAnchor id="v190-before-upgrade" /><ReleaseNoteAnchor id="v190-whats-new" />

Full notes: [v1.9 documentation](/1.9/deployment/releases-and-upgrades#v190-upgrade). GitHub release: [v1.9.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.9.0).

### v1.8.0 — maintenance windows hold alarm pages, and deliveries ride out outages {#v180-upgrade}

<ReleaseNoteAnchor id="v180-before-upgrade" /><ReleaseNoteAnchor id="v180-whats-new" />

Full notes: [v1.8 documentation](/1.8/deployment/releases-and-upgrades#v180-upgrade). GitHub release: [v1.8.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.8.0).

### v1.7.0 — deletions reach every service, and sessions ride out outages {#v170-upgrade}

<ReleaseNoteAnchor id="v171-upgrade" /><ReleaseNoteAnchor id="v171-before-upgrade" /><ReleaseNoteAnchor id="v171-whats-new" /><ReleaseNoteAnchor id="v171-rollout-identity" /><ReleaseNoteAnchor id="v170-before-upgrade" /><ReleaseNoteAnchor id="v170-whats-new" /><ReleaseNoteAnchor id="v170-deletion-announcements" /><ReleaseNoteAnchor id="v170-deleted-anchor-shares" /><ReleaseNoteAnchor id="v170-deleted-device-alarms" /><ReleaseNoteAnchor id="v170-deleted-device-commands" /><ReleaseNoteAnchor id="v170-deleted-device-state" /><ReleaseNoteAnchor id="v170-deleted-device-updates" /><ReleaseNoteAnchor id="v170-deleted-entity-anchors" /><ReleaseNoteAnchor id="v170-shard-groups" />

Full notes: [v1.7 documentation](/1.7/deployment/releases-and-upgrades#v170-upgrade). GitHub release: [v1.7.1](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.1), [v1.7.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.7.0).

### v1.6.0 — tighter authority checks and devices connected through broker reloads {#v160-upgrade}

<ReleaseNoteAnchor id="v160-before-upgrade" /><ReleaseNoteAnchor id="v160-values-commands" /><ReleaseNoteAnchor id="v160-broker-reload" /><ReleaseNoteAnchor id="v160-detection-stream-location" /><ReleaseNoteAnchor id="v160-solar-campaign-position" /><ReleaseNoteAnchor id="v160-action-authorities" /><ReleaseNoteAnchor id="v160-rule-ceiling" /><ReleaseNoteAnchor id="v160-review-deleters" /><ReleaseNoteAnchor id="v160-no-escalation" /><ReleaseNoteAnchor id="v160-device-relationship-refused" /><ReleaseNoteAnchor id="v160-new-relationship-event" /><ReleaseNoteAnchor id="v160-device-uplink-guessing" /><ReleaseNoteAnchor id="v160-http-credentials" /><ReleaseNoteAnchor id="v160-credential-resupply" /><ReleaseNoteAnchor id="v160-signing-key-follow" /><ReleaseNoteAnchor id="v160-nginx-snippets-off" /><ReleaseNoteAnchor id="v160-ops-port" /><ReleaseNoteAnchor id="v160-destroy-instance-name" /><ReleaseNoteAnchor id="v160-mcp-memory" /><ReleaseNoteAnchor id="v160-mcp-discovery" /><ReleaseNoteAnchor id="v160-api-checks" /><ReleaseNoteAnchor id="v160-command-holds" /><ReleaseNoteAnchor id="v160-campaign-planning" /><ReleaseNoteAnchor id="v160-tenant-fairness" /><ReleaseNoteAnchor id="v160-escalation-clock" /><ReleaseNoteAnchor id="v160-sparkplug-limits" /><ReleaseNoteAnchor id="v160-entity-attributes" /><ReleaseNoteAnchor id="v160-nats-shard-groups" /><ReleaseNoteAnchor id="v160-backup" /><ReleaseNoteAnchor id="v160-console-dashboards" /><ReleaseNoteAnchor id="v160-console-tab-session" /><ReleaseNoteAnchor id="v160-authoring-tools" /><ReleaseNoteAnchor id="v160-npm-deprecations" /><ReleaseNoteAnchor id="v160-decoder-redelivery-budget" /><ReleaseNoteAnchor id="v160-invalid-failures-name-the-device" /><ReleaseNoteAnchor id="v160-agent-metrics" /><ReleaseNoteAnchor id="v160-other-changes" /><ReleaseNoteAnchor id="v160-going-back" />

Full notes: [v1.6 documentation](/1.6/deployment/releases-and-upgrades#v160-upgrade). GitHub release: [v1.6.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.6.0).

### v1.5.0 — reviewed automation changes and sign-in-bound agent approvals {#v150-upgrade}

<ReleaseNoteAnchor id="v150-before-you-upgrade" /><ReleaseNoteAnchor id="v150-dcctl" /><ReleaseNoteAnchor id="v150-configuration" /><ReleaseNoteAnchor id="v150-input-limits" /><ReleaseNoteAnchor id="v150-tightenings" /><ReleaseNoteAnchor id="v150-automation-review" /><ReleaseNoteAnchor id="v150-agent-actions" /><ReleaseNoteAnchor id="v150-lorawan" /><ReleaseNoteAnchor id="v150-observability" /><ReleaseNoteAnchor id="v150-concurrent-edits" /><ReleaseNoteAnchor id="v150-other-changes" /><ReleaseNoteAnchor id="v150-going-back" /><ReleaseNoteAnchor id="v150-known-issues" />

Full notes: [v1.5 documentation](/1.5/deployment/releases-and-upgrades#v150-upgrade). GitHub release: [v1.5.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.5.0).

### v1.4.0 — confirmed LoRaWAN downlinks, a device's own payload over MQTT, and notifications that name the device {#v140-upgrade}

Full notes: [v1.4 documentation](/1.4/deployment/releases-and-upgrades#v140-upgrade). GitHub release: [v1.4.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.4.0).

### v1.3.0 — commands reach HTTP and LoRaWAN devices, and deliveries leave evidence {#v130-upgrade}

<ReleaseNoteAnchor id="v130-token-audience" />

Full notes: [v1.3 documentation](/1.3/deployment/releases-and-upgrades#v130-upgrade). GitHub release: [v1.3.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.3.0).

### v1.2.0 — payload decoders a tenant writes, and revocation that ends sessions {#v120-upgrade}

Full notes: [v1.2 documentation](/1.2/deployment/releases-and-upgrades#v120-upgrade). GitHub release: [v1.2.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.2.0).

### v1.1.0 — ingest costs less per event, and devices outside the cluster connect over MQTT {#v110-upgrade}

<ReleaseNoteAnchor id="v110-ingest" />

Full notes: [v1.1 documentation](/1.1/deployment/releases-and-upgrades#v110-upgrade). GitHub release: [v1.1.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.1.0).

### v1.0.0 — the first stable release: a database outage holds events, and Traefik is the default front end {#v100-upgrade}

Full notes: [v1.0 documentation](/1.0/deployment/releases-and-upgrades#v100-upgrade). GitHub release: [v1.0.0](https://github.com/devicechain-io/devicechain/releases/tag/v1.0.0).

<ReleaseNoteAnchor id="v0270-upgrade" /><ReleaseNoteAnchor id="v0260-upgrade" /><ReleaseNoteAnchor id="v0252-upgrade" /><ReleaseNoteAnchor id="v0251-upgrade" /><ReleaseNoteAnchor id="v0250-upgrade" /><ReleaseNoteAnchor id="v0240-upgrade" /><ReleaseNoteAnchor id="v0230-upgrade" /><ReleaseNoteAnchor id="v0220-upgrade" /><ReleaseNoteAnchor id="v0220-packages" /><ReleaseNoteAnchor id="v0211-upgrade" /><ReleaseNoteAnchor id="v0210-upgrade" /><ReleaseNoteAnchor id="v0200-upgrade" /><ReleaseNoteAnchor id="v0190-upgrade" /><ReleaseNoteAnchor id="v0180-upgrade" /><ReleaseNoteAnchor id="v0170-upgrade" /><ReleaseNoteAnchor id="v0160-upgrade" /><ReleaseNoteAnchor id="v0150-upgrade" /><ReleaseNoteAnchor id="v0120-upgrade" />

Releases before `v1.0.0` are not listed here. Their notes are on [GitHub Releases](https://github.com/devicechain-io/devicechain/releases) and in the repository at each release's tag.

## Data durability {#data-durability}

The database tier is intentionally **lifecycle-independent** from the application. Both
databases are provisioned as separate infrastructure with a destroy guard, so upgrading,
reinstalling or uninstalling the *application* never touches them. That is the common case
and it is safe.

:::caution Removing the database from the infrastructure configuration is a different act
The guard protects each database while it is *in* the infrastructure configuration. It does
not protect one that has been taken *out* of it: a resource removed from the configuration
is no longer covered by rules the configuration declares, and the removal plan will
succeed. The database clusters also own their volumes, so removing one takes its data with
it rather than leaving an unattached volume behind.

Do not edit the database out of the infrastructure configuration as a way of replacing it.

Upgrading an instance created before the databases moved onto the operator is the one case
where this comes up, and it is refused at plan time rather than left to chance. Dump both
databases first, then re-run `dcctl install` with `--allow-legacy-db-removal` for the
relational database, and the bootstrap with it for the event store — which asserts you have
handled the data, and verifies nothing. For a local instance, recreating it is simpler and
discards the data deliberately — destroy it, recreate the cluster, then install and
bootstrap, as described under
[Instances built by v0.16.0 and earlier](#pre-declaration-recreate).
:::

This is durability of the running volumes — it is not a substitute for scheduled backups and
point-in-time recovery, which are provisioned with the production infrastructure. See
[Deployment & Operator](./kubernetes-operator.md) for how the infrastructure and application
layers are separated.
