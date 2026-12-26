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

- **[v2.0](#v200-upgrade)**: [v2.0.0](#v200-upgrade)
- **[v1.18](#v1180-upgrade)**: [v1.18.0](#v1180-upgrade)
- **[v1.17](#v1170-upgrade)**: [v1.17.0](#v1170-upgrade)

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
multi-arch (`linux/amd64` and `linux/arm64`) and built on a distroless nonroot base, so
they run as an unprivileged user with no shell and a minimal attack surface.

Because the registry is public, no credentials are required to pull released images.

## Installing a specific version {#installing-a-specific-version}

Download the `dcctl` binary for the tag you want from the
[releases page](https://github.com/devicechain-io/devicechain/releases). Use that tag in
both commands. This example shows a local instance.

```bash
dcctl install local --compact --version <version>
dcctl bootstrap local devicechain --host localhost --no-tls --version <version>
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
  --set image.tag=<new-version>

rm dc-values.yaml   # this file holds your instance's secrets
```

:::warning Carry the values forward — `--set image.tag=…` on its own will not work
Helm's rule is the trap. An upgrade that passes **no** values at all reuses the ones already
in the release. But the moment you pass *any* value — including the single `--set` that
changes the version, which is the whole point of an upgrade — Helm starts from the chart's
defaults instead, and everything you set at install time is gone. That includes the instance
root key, without which the stored secrets of a running instance cannot be read.

Nothing is corrupted when it happens, because the chart refuses to render without the root
key:

```
Error: UPGRADE FAILED: execution error at (devicechain/templates/instance-config.yaml:21:4): instance.config.infrastructure.secrets.rootKey is required: every instance seals its token-signing key under it, along with any integration credentials it stores, and user-management cannot start without it. Set it to a base64 256-bit key (openssl rand -base64 32); dcctl bootstrap mints one automatically.
```

`--reuse-values` also works, but it silently keeps stale entries when the chart's own
defaults move between versions, so prefer writing the values out and passing them with `-f`,
where you can see them.
:::

:::caution If the instance config comes from a Secret you manage
An install that mounts its instance config from a Secret the chart does not write — set with
`instance.existingSecret`, the pattern External Secrets and sealed-secrets produce — now has
to satisfy five conditions, and `helm upgrade` **fails the render** rather than proceeding
when one is not met. Nothing in the release changes when that happens; the refusal is the
whole effect.

- **The Secret must be named `dci-<instance.id>-config`**, in the instance's namespace. Any
  other name is refused, because `dcctl` reads the config back by exactly that name to decide
  whether an instance already exists, and treats a missing Secret as a fresh install — a
  re-run would mint a new root key and new database and broker credentials over a live
  instance. If your Secret is under another name, create it again under this one (an
  External Secrets `target.name`, a sealed secret's `metadata.name`) before you upgrade.
- **`instance.existingSecretChecksum` is required**: the sha256 of the document under the
  Secret's `instance-runtime` key, as 64 lowercase hex characters. The chart cannot read your Secret,
  so this is what rolls the pods when the config changes; without it a rotated credential
  would apply cleanly, restart nothing and report success. Recompute it whenever the document
  changes:

  ```bash
  kubectl get secret dci-<instance.id>-config -n dci-<instance.id> \
    -o jsonpath='{.data.instance-runtime}' | base64 -d | sha256sum | cut -d' ' -f1
  ```

- **`networkPolicy.externalConfigPorts` is required while `networkPolicy.enabled` is on**,
  with keys `nats` and `rdb` restating the broker and database ports your document names.
  The chart would otherwise take them from its own defaults, and a port that disagrees
  silently blocks the services' own egress — which presents as a broker or database outage.
- **`metrics.natsBrokerHost` is required while `metrics.natsPodMonitor` is on** — the
  broker's hostname as your document names it (the short Service name for a broker in this
  instance's namespace, `<service>.<namespace>` for one elsewhere). It decides which
  namespace the PodMonitor watches; a default that does not match monitors nothing. Or set
  `metrics.natsPodMonitor=false`.
- **`instance.existingRootKeySecret` is required**: set it to `dci-<instance.id>-root-key`, a
  Secret in the instance's namespace whose `rootKey` entry holds the instance's original
  base64 256-bit key. Keep that same original key in the `instance` entry of the
  `dci-<instance.id>-config` Secret as well; the render is refused when the two differ or
  either is missing. Never replace the key on an upgrade.

Each `helm` error names the value it wants and why. The two transforms the chart normally
applies while writing the document — the `infrastructure.shutdown` block, and the removal of
`infrastructure.aiInference` when that area is not deployed — remain yours to reproduce, as
before.
:::

<a id="zero-downtime-upgrades"></a>

:::caution Two more things for a chart-only install
- **With `instance.existingSecret`, create any `instance.configMountSecret` copy yourself.** The chart does not stage it, and `dcctl upgrade` does not apply to a chart-only install. Leave the value empty unless you have made a versioned copy named `dci-<instance.id>-config-mount-` followed by 16 lowercase hex characters.
- **Remove `DC_POD_UID`, and event-management's `DC_REPLAY_WRITER_ROLLOUT`, from `extraEnv` before you upgrade.** The chart sets both itself, and a release that sets either fails to render and names the entry.
:::

## Rolling upgrades {#rolling-upgrades}

Upgrading takes **two commands**. Run the first for the cluster and the second for each instance.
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
dcctl install local --version <new-version>
dcctl upgrade local devicechain --version <new-version>
```

Run both with the dcctl of the release you are moving to: a dcctl installs and upgrades only to its own release, and `dcctl upgrade` refuses when the cluster's install was made by an older one. Give `dcctl install` the same settings the cluster was installed with, such as `--ha` or `--compact`. It refuses to change them while an instance runs on the cluster; see [Re-running install](./bootstrap.md#re-running-install).

On an existing cluster, `dcctl install` and a regular, non-dry-run `dcctl upgrade` check the live Instance CRD and the installer's permissions. Before install switches an existing CRD from `v1beta1` to `v1` storage, it requires a verified control-plane snapshot receipt for that CRD's UID. If the declaration's image registry, image version, profile or extra areas change after planning, review the change and rerun the upgrade from the current declaration.

:::note What has been measured
The upgrade has been rehearsed by hand on a local cluster: an instance installed with `--ha` was upgraded
in place with MQTT traffic running (four devices publishing at QoS 1, 20 messages a second between them,
with `infrastructure.nats.mqttFailClosed` off, as it is by default), its broker rolled twice, and devices
reconnected after each roll. In one rehearsal every message the broker had acknowledged was still stored
afterwards (11,009 of 11,009). In another, 11 of 11,262 acknowledged messages were lost, all of them while a
broker server restarted and the MQTT capture stream changed leader. With `mqttFailClosed` off, expect a
short window of loss like this at every broker roll, at any rate of traffic; see
[MQTT, the platform broker](../reference/transport-matrix.md#mqtt--the-platform-broker). The rehearsals
are manual. The automated upgrade check that gates a release runs with no traffic.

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

**`dcctl upgrade` moves one instance**, and moves nothing that is shared:

1. **the instance's infrastructure**: its message broker (NATS) and its event store, applied
   from the OpenTofu configuration this release ships, so a release that changes either reaches
   existing instances and not only new ones. See
   [What an upgrade applies to the infrastructure](#upgrade-infrastructure);
2. **the configuration document** every service reads its credentials and endpoints from,
   recomposed from this release's chart and written by `dcctl`, which owns it;
3. **the Helm release** that runs the services, which rolls them onto the new images and
   waits for each area to finish.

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
The install check below is separate and still applies: a cluster `dcctl install` never finished
has no install record, so an upgrade of it is refused until `dcctl install` has run.

**The upgrade also checks that the install ran, and only moves to its own dcctl's release.** An operator's definitions can stay the same across a release while its controller changes, so the operator check alone cannot tell that `dcctl install` was skipped. `dcctl upgrade` therefore also reads the install record in the cluster, which names the `dcctl` that last finished `dcctl install`, and **refuses** when that is older than the `dcctl` doing the upgrade, when an install started and did not finish, or when the cluster has no usable record. The refusal names the install command to run first and changes nothing. Running the upgrade again at the version that was installed is not refused, and neither is a cluster installed by a newer `dcctl`. A `dcctl` built from source is not compared. From this release, a plain `dcctl upgrade` with a newer patch release of `dcctl` also needs `dcctl install` first.

An explicit `--version` is held to the same rule, in both directions, for `dcctl upgrade` and `dcctl install`. A release **older** than the `dcctl` running it is refused, because its chart and infrastructure configuration are its own release's and would be planned around images that have never seen them; to go back, where that release's notes allow it, use the `dcctl` of the older release. A release **newer** than the `dcctl` running it is refused as well, and installing it with this `dcctl` would not help: the install record names the `dcctl` that ran the install, not the `--version` it was given. Get the `dcctl` of the newer release, run `dcctl install` with it, then upgrade. `--version` equal to the running `dcctl`'s release, and a tag on a registry of your own (`--registry`) are unaffected. An upgrade with no `--version` is refused when the instance is declared at a release newer than the `dcctl` running it, and, from v1.16, when it would replace the instance's pinned release images with tags (see [v1.16.0](#v1160-before-upgrade)). Neither refusal has an override.

Run either with `--dry-run` first if you want to see what it would move. `dcctl upgrade`
takes the target cluster from the instance's own record rather than guessing, and says
which.

:::warning Upgrade the platform before the edge agents
An edge agent on the [gateway uplink](./edge-services.md#gateway-identity) publishes in the gateway namespace. A platform whose `event-sources` does not know that namespace, running with `infrastructure.nats.mqttFailClosed` on, acknowledges those messages at the broker and drops them, and nothing on the agent shows it. Finish upgrading the cluster and every instance (every replica of `event-sources` and `device-management`, and the broker's grants) before you restart any agent on a version that uses it. An agent whose broker has not been upgraded cannot subscribe to its notices and does not report its uplink connected.
:::

:::tip It reads every credential and mints none
`dcctl upgrade` keeps what the instance is running on: the database owner passwords, the
broker's authority and logins, the cross-service secret, the secret-store root key, and —
where the cluster runs them — the monitoring dashboard's admin password and the in-cluster
backup store's credential. A version change cannot become a credential change.

This is verified rather than asserted. An upgrade of a running instance was checked by
comparing a digest of every one of those credentials before and after, and the only thing
that had changed was the image tag — on every service, the console and the operator.
:::

:::warning An upgrade is not a way to rotate credentials
Because it keeps them by design, it rotates nothing. If you need to change a credential, an
upgrade will not do it — and for several of them there is no supported procedure today.
:::

:::note It moves a version, not an instance's shape
The profile, the topology and the enabled functional areas come from the instance's own
declaration — what `dcctl bootstrap` recorded in the cluster — not from flags typed here.
Changing what an instance *is* is a different question with different answers: raising the
replica count, for one, does not re-replicate messaging streams that were created at the old
one. To add a functional area to a running instance, use
[`dcctl enable-area`](./bootstrap.md#enable-area), which records it in that declaration.

One thing is deliberately outside this command as well: it does not touch the databases' data
beyond letting the services run their own migrations, and it never resizes a volume.
:::

### Operator tuning is carried {#upgrade-tuning}

An upgrade does not change an instance's shape, but it does keep the tuning you gave it. A values file passed to `dcctl bootstrap --values` or `dcctl upgrade --values` is recorded on the instance and applied again by every later upgrade; `--reset-values` removes it. See [Tuning an Instance](./tuning-an-instance.md).

The fail-closed MQTT acknowledgement is carried the same way: `--mqtt-fail-closed` on `dcctl bootstrap` or `dcctl upgrade` is recorded on the instance, and an upgrade that omits the flag keeps what was recorded, on or off. See [fail-closed MQTT](./observability.md#mqtt-fail-closed).

### Provisioned credentials are carried {#upgrade-provisioned-credentials}

Credentials you gave `dcctl` with a file, the [LwM2M pre-shared keys](./edge-services.md#lwm2m-identities) and the [Sparkplug broker passwords](./edge-services.md#sparkplug-sources), are kept in Secrets that `dcctl` writes itself, outside the Helm release. An upgrade leaves them alone and reads nothing secret out of the release. The first upgrade of an instance provisioned with LwM2M keys by an earlier version moves them into their own Secret before the release changes; the earlier revisions in Helm's history still hold the old values, so rotate the keys afterwards if that matters to you. Settings you put on the `lwm2m-ingest` block of the release by hand are no longer kept across upgrades (only the identities and their projection are); put them in a [values file](./tuning-an-instance.md) given with `--values`. Removing a key, or a whole Secret on a withdrawal, waits until the release has succeeded, so a failed upgrade never leaves a pod that is still running without a key it reads when its container restarts; if the release succeeds and only that cleanup fails, `dcctl` warns with the command that finishes it.

### What an upgrade applies to the infrastructure {#upgrade-infrastructure}

Before it moves the services, `dcctl upgrade` applies the instance's OpenTofu configuration,
the same one `dcctl bootstrap` applied when it built the instance. That configuration holds the
instance's NATS servers and its event store: the database's image, settings and placement, and
its backup and archive configuration. The upgrade plans first and prints what will change; with
`--dry-run` it prints the plan and stops. It needs `tofu` on `PATH`, as a bootstrap does, and
preparing the configuration asks the provider registry (or your mirror) for its providers; a
dry run does that too, in the local working directory it plans in.

It keeps what the instance is running on. Every credential is kept, as above. The JetStream
volume and the event store's volume keep their sizes. When this release creates a different
size for new instances, the upgrade says so, and
[Event store volume](./bootstrap.md#event-store-volume) shows how to grow one yourself. The event
store keeps the path it archives under, and a store that was restored keeps the archive it was
restored from.

It refuses, and changes nothing, when:

- **This machine has no state for the instance.** The configuration's state lives in
  `~/.devicechain/instances/<instance>/` on the machine that bootstrapped it. Run the upgrade
  there, or copy that directory first. It holds credentials, so keep it private (mode `0700`).
- **The plan would delete or replace something the configuration manages**, such as the broker
  or the event store. The refusal names what. The release notes for such a release say how to
  move. This judges the resources the configuration manages; an object dropped from inside one
  of them is shown as a change to that resource.
- **The plan would shorten the event store's recovery window, or stop declaring an analytics
  reader**, that nothing this upgrade reads declares. Those are values set by hand, and applying
  without them would prune backups or leave a reader's password unmanaged. Declare them as
  described below and run the upgrade again.
- **The plan would switch the event store's backups off.** No declaration gets this through:
  `dcctl` decides whether backups are on from how the cluster was installed. `--skip-infrastructure`
  moves the services and leaves the event store as it is.
- **The broker or the event store is not healthy before it starts**, such as a server that is
  not ready or a store mid-failover. Bring it back first. The one exception is a broker whose last
  roll did not finish, with some servers already on new settings and one of them not ready. Only
  an apply can change the settings it is rolling to, so the upgrade applies over it, says so with
  the plan, and waits for the new settings to roll out. A broker short of a server on the settings
  every server already runs, for example after losing a node, is still refused.
- **The plan changes the event store's image and its settings together** on a store of more
  than one instance, which the database operator refuses. The refusal gives the order to apply
  them in.

`--skip-infrastructure` moves only the services, as upgrades before this release did, and the
upgrade ends by saying what it left.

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
command line override those files and `TF_VAR_`. `dcctl` passes, on every apply:

- **for an instance installed with `--compact`**, the broker's `nats_cpu_request` and
  `nats_memory_request`, and the sizes of its volumes. Setting those requests in
  `terraform.tfvars` has no effect on a compact instance. `nats_memory_limit` is not among them.
- **from how the cluster was installed**, whether database backups are on
  (`enable_database_backups`), the snapshot class (`backup_snapshot_class`) and the databases'
  node placement. Change those through `dcctl install`, not in this file.

The upgrade's warnings and refusals say which case a value is in.

What a running instance sees:

- **NATS servers restart when their settings change.** Under `--ha` they restart one at a time;
  each is Ready before the next stops. Without `--ha` the single server restarts and the broker is unavailable
  while it does, usually about a minute. Services and devices reconnect on their own; publishes
  made meanwhile are refused. If the node has no room for the server's new requests, the server
  stays `Pending`: under `--ha` the other two keep serving, but without `--ha` the broker stays
  **down** until there is room, and the upgrade fails after up to 15 minutes saying so.
- **The device authentication callout is encrypted, and its keys move.** A device's password used to
  cross the broker in the clear to any service that listened for it. `dcctl upgrade` creates a
  Secret named `dci-<instance>-callout` that holds the callout's signing seed and a new encryption
  seed and is mounted into `device-management` only; the instance configuration keeps just their
  public halves. The first upgrade that does this applies the broker in two steps so devices keep
  connecting: the services roll first onto a responder that reads both encrypted and unencrypted
  requests, and only then is the broker applied again with encryption on. That second step is one
  more rolling restart of the NATS servers. Devices connected through the server that restarts
  reconnect on their own, within seconds under `--ha`; without `--ha` the broker is unavailable for
  the usual minute. If the second step fails, devices keep connecting, and running
  `dcctl upgrade` again finishes it.
- **Everyone signs in once more, and the sign-in state moves to an account of its own.** Refresh
  tokens, OAuth authorization codes, single sign-on records and the sign-in throttle used to live in
  the NATS account every service shares, where any service login could read them or copy them into a
  stream of its own. `dcctl upgrade` creates a new login and a Secret named `dci-<instance>-identity`
  that holds its password and is mounted into `user-management` only. The broker gets a separate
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
- **Every area gets a broker login of its own.** Until now every service signed in to the message
  broker with one shared login, so any pod could present, and any leak of its configuration exposed,
  the credential of all of them. `dcctl upgrade` creates one login per area that uses the broker, and
  one for broker administration, and stores each in a Secret named `dci-<instance>-nats-<area>` that
  is mounted into that area's pod only. `mcp` and `ai-inference` never open a broker connection and
  mount none. Each login is held to what its area uses, and no more: the streams it writes, the
  consumers it reads under (named exactly, so one area cannot rewrite, take messages from or
  acknowledge another's), the key-value buckets it opens, and its own reply
  subjects. A login can no longer publish into another area's streams, write another area's cache, or
  subscribe to another area's replies. The grants are generated from the same declarations the
  services are checked against, so they cannot fall behind what a service does. The shared login stays in place beside the new ones through this
  upgrade, with the permissions it always had, so services that have not restarted yet keep connecting;
  until the next upgrade it is still in the configuration every pod reads, so a pod can still present it, and
  this is not yet a boundary against a compromised service. Run `dcctl upgrade` once more to retire it. When every
  area already runs its own login and the previous upgrade finished, that upgrade removes the shared login from the broker and from the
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
  missing, puts back the subjects, duplicate window, discard policy, size ceilings and replica count of
  what exists, and, for the one capture stream an older release created with a different retention,
  waits for its reader to drain it before recreating it as declared. That wait can take a few minutes.
  A service no longer creates or changes anything: it checks that every stream and bucket it opens
  matches what its release declares, and refuses to start, naming the stream and what differs, when one
  is missing or wrong. If the job fails, the upgrade fails before any service rolls, and `dcctl upgrade`
  prints the job's log; the services of the previous release keep running. `dcctl broker reconcile
  <instance>` runs the same job again, which is also how to recover a stream or bucket deleted by hand.
  Area logins no longer hold the right to create, update or delete a stream or bucket, with two
  exceptions that stay by design: event-sources keeps its rights on the broker's own MQTT stores, and
  user-management keeps the right to delete the old copies of the sign-in buckets. event-processing's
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
  event-management cannot store events until it is back. Those events wait in the ingest stream
  and are retried, and one is given up on only after about four minutes of failed retries.
- **The two can restart at the same time.** They are applied together, and the upgrade waits for
  both to report healthy before it moves the services.

A release that changes the event store's image now reaches existing instances through this
step: their instances restart onto it. The release notes for such a release say what else it
needs.

#### The broker's leadership is evened out {#upgrade-broker-leadership}

Rolling the broker's servers leaves the one restarted last leading no streams or consumers while the others
lead everything, and at a measured load that roughly doubled publish acknowledgement latency. After the
services have rolled, an upgrade that touched the broker asks the leader of each over-loaded stream and
consumer to hand over to a replica that is up to date, and prints how many each server leads before and
after. Moves run one at a time, each waiting for the new leader to be current before the next. The step is bounded and best effort: if it cannot finish it warns and the upgrade still succeeds.
Streams that hold device data already acknowledged to the device are deliberately never rebalanced: the broker's MQTT streams, the device capture stream and every stream an ingest service writes. A leader change on them has lost messages that devices had been told were safe, so no latency gain is worth it and there is no option to include them. Their imbalance clears at the next broker roll, or on its own.
Before the balancing, the stream that carries every resolved event is kept off the server that leads the device capture or the inbound stream, which the balancing alone could leave sharing one server. The summary ends with where those streams are led: the resolved stream reads "separated"; "SHARED" when no current replica sits on a free server (fewer servers than such streams, a free server that holds no replica of it as with five servers at three replicas, or replicas that are behind); "NOT CONFIRMED" when the move failed or was skipped. The capture and inbound streams are never moved, so when one server leads both the line says so as information, and it clears at the next broker roll.
`dcctl broker rebalance <instance>` runs the same step on demand, for a broker restarted some other way.

### What else an upgrade checks {#upgrade-checks}

Two things ride along with it, because a version bump is the thing that reliably happens to a
live instance and a calendar is not.

**The broker's certificate.** The messaging broker serves a certificate valid for a year,
issued by an authority `dcctl` mints at bootstrap and keeps in the cluster. An upgrade
re-issues that certificate when it is inside its last 30 days, or when it no longer covers
every name the brokers dial each other by — which is what scaling an instance up does to a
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
re-issued in place. The upgrade says so and continues rather than failing; recreating the
instance is what mints a fresh authority and certificate.

**The root-key escrow.** Every upgrade checks that the escrow artifact for this instance
still protects the key the instance is actually running on. That check needs **no
passphrase** — the artifact records a fingerprint of the key it protects, so matching it
against the running one opens nothing.

| What it finds | What it does |
|---|---|
| The artifact protects the running key | Says so, and leaves it alone |
| The artifact protects a **different** key | Warns loudly. It most often belongs to an earlier instance of the same name, and restoring from it would recover a cluster that cannot read its own secrets |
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
To keep serving through a rollout, run `replicas: 2` (or more) for each area that can serve from more
than one pod, so the rollout always has a live pod serving traffic. A single replica still
has a brief gap while its one pod is replaced. Set it globally with `--set replicas=2`, or
per area under `functionalAreas.<area>.replicas`. The four single-pod areas above are the
exception: `mcp`, `sparkplug-ingest` and `lwm2m-ingest` refuse more than one replica under
any strategy, and `event-processing` takes a second replica only as a warm standby, with
`strategy: RollingUpdate` set alongside it — the render fails and says why otherwise. A
`PodDisruptionBudget` is rendered automatically for any area with more than one replica, so
node drains can't evict every replica at once.

Rate ceilings are enforced by each replica separately, so two replicas of `event-sources`,
`outbound-connectors` or `ai-inference` can admit up to twice a tenant's ceiling. See
[Governance](../concepts/governance.md#per-replica).
:::

### The event wire format {#event-wire-format}

Every event a device sends crosses the broker twice as a message on a retained stream: once as
received, and once resolved against its device. `infrastructure.messaging.wireFormat` in the
instance configuration sets how those messages are encoded:

| Value | Encoding |
| --- | --- |
| `compact` | **The default from `v0.24.0`.** Each time as a count of nanoseconds and each device credential's seal in binary. About a third smaller per message, which means less broker disk, network and retention used per event. |
| `legacy` | Each time as text and each seal in its text form, byte for byte what `v0.22.0` and earlier wrote. `v0.23.0` writes it by default. |

Anything else, including `Compact`, is refused: the service does not start, and its log names
the key. It is part of the mounted configuration, like the [log level](./observability.md#the-log-level),
and is set the same way.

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
  state already absorb that. With the setting on, the detection engine also remembers the identity
  of every event it has applied for about the last ten minutes of broker time (the platform's own
  redelivery span), skips a second copy and counts it on `detect_duplicate_events_skipped_total`.
  A sustained non-zero rate means something upstream is storing events twice. With the setting off
  the detection engine keeps no such memory and its cost and behavior are unchanged. The identity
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
  `detect_guard_prime_seconds` and `detect_guard_prime_events_total`, and
  `detect_guard_prime_partial_total` counts the times the stream no longer reached back that far.
- **What it does not cover.** A copy that arrives more than ten minutes after the first, for
  example when an inbound consumer is recreated and redelivers from its start, is applied by the
  detection engine a second time, which can count it twice in a counting or windowed rule.
- **Turning it off.** Set the value to `false`. Envelopes already on the stream stay until they
  expire or are consumed, and are still read.
- **Moving to a release below `v1.1.0`.** `dcctl upgrade` records when the setting is turned on,
  and when it is turned off records the position of the newest message of the inbound and resolved
  streams. A move below `v1.1.0` is refused while the setting is on, while either stream still
  holds a message from before the setting was turned off, while the record of when it was turned
  off is missing (run `dcctl upgrade` once more at the current version to make it), and when an
  envelope is found in a sample of the streams (the oldest retained message and the newest 256 of
  each, which also catches a setting changed outside `dcctl`). It also refuses when it cannot
  check, or when the target is not a release tag. A run that moves no version is never refused.
  `--allow-envelope-downgrade` skips the refusal, with a warning: a service on the earlier release
  sets an envelope aside as failed and the events in it are lost to that service.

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

`dcctl` now keeps its local state under `~/.devicechain/instances/<instance>/`. Older releases kept it at `~/.devicechain/<instance>/`, which the new `dcctl` does not read, list or remove, so `destroy` guesses the cluster from the instance name and needs `--without-state`. Once the instance is gone, remove that old directory yourself (`rm -rf ~/.devicechain/<instance>`; it holds the infrastructure state in cleartext) and leave `~/.devicechain/escrow/` alone: the root-key escrow artifact lives there and still opens that instance's database backups ([Disaster Recovery](./disaster-recovery.md#after-destroy)).

:::caution Export first — recreation discards your data
The [destroy guard](#data-durability) protects the databases from an ordinary `helm`
operation, not from a deliberate `dcctl destroy`. If the instance holds telemetry, device
definitions or dashboards you care about, dump them before you start.
:::

Once you are on a release that records a declaration, ordinary in-place upgrades resume.

## Recent releases {#recent-releases}

The three most recent release lines are documented in full, newest first. Within a line, a patch release's notes come before those of the release it patches.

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

### v1.18.0 — the bridge to v2.0, bulk changes in the Console, and richer dashboards {#v1180-upgrade}

#### Before you upgrade to v1.18.0 {#v1180-before-upgrade}

- **Upgrade with v1.18's own `dcctl`.** Download the `dcctl` of the v1.18 release you are moving to, run `dcctl install` with it, then run `dcctl upgrade <provider> <instance> --version <tag>`. A v1.17 `dcctl` refuses the newer target. To verify the release, run `hack/verify-release-signatures.sh` from the same tag: the script shipped with v1.17 checks only one chart, and v1.18 publishes two. See [Verifying releases](./verifying-releases.md).
- **Recover a stalled Helm upgrade forward at any version.** Leave `--atomic` off. If a release is left pending, follow **A Helm release left pending is recovered forward, never rolled back** in the [v1.17 upgrade instructions](#v1170-before-upgrade). This procedure supersedes the rollback advice in the v1.16 notes.
- **Executor requests now stop maintenance.** The executor still runs no actions. `dcctl destroy`, upgrades, area changes and manual release or reclaim now stop for conflicting operations, even without enrollment. `dcctl install` now checks the whole cluster for unfinished operations and target-held infrastructure state, so pause executor requests before you run it. Grant operators permission to list InstanceOperations and read the `dcctl-infra-custody` ConfigMap in the operator namespace. Grant the installer permission to list InstanceOperations and read `dc-k8s-system/dcctl-infra-custody`. If an executor API is unavailable, grant `get` on its CustomResourceDefinition so dcctl can verify that it is absent. If the target owns infrastructure state, use the matching release to hand it back first. If the API version or executor protocol is newer, use a matching dcctl even for older requests. Custody records with binary data also stop maintenance. `dcctl executor unenroll --force` can refuse only unstarted protocol 1 or 2 requests. If the executor is gone, follow `dcctl executor unenroll --help` to verify all work has stopped and recover safely.
- **Send a scope with each OAuth resource.** From v1.18, you can set the Helm value `functionalAreas.user-management.unscopedClientCredentials` to `enforce` to refuse `client_credentials` requests that specify a `resource` without a `scope`. You can set it during the upgrade to v1.18 or later. It takes effect as each user-management pod is replaced with a v1.18 pod, so refusal is reliable only after every serving user-management replica enforces. Tokens already issued stay valid until they expire. Keeping user-management on an older image, or rolling it back, restores issuance. The setting is kept on the instance in its cluster, so pass your values file again when you restore to a fresh cluster. Update callers now in preparation for the planned change to enforce by default in v2.0. In the default `observe` mode, track the remaining requests with `devicechain_usermanagement_oauth_unscoped_client_credentials_total` and find each `client_id` in the warning log. To turn refusal off again, set `observe`; do not remove the value.
- **Check `extraSecrets` for an area's configuration Secret.** If you use the Helm chart directly with the `automation` area enabled, the chart now refuses an `extraSecrets` entry named `dci-<instance.id>-config-automation` or `dci-<instance.id>-config-automation-migrate`. Remove the entry before you upgrade. With `instance.existingSecret` set, those Secrets are yours to write outside the chart. If your release created one from the entry, first run `kubectl -n dci-<instance.id> annotate secret <name> helm.sh/resource-policy=keep` on it. Otherwise Helm deletes the Secret during the upgrade, and the next automation pod cannot start.
- **Ownership of devices that have not reported yet.** An ownership change that reaches the live device state before a device's first report is now kept apart from the live state until that report arrives, so the previous release's pods keep processing first reports normally while the upgrade rolls. If a previous-release pod handles the ownership change or the device's first report during the upgrade, the device shows the owners its report carried, which can be its former owner, until the next periodic reconciliation applies the newer ownership (every ten minutes). Until then, users scoped to the former owner can still read that device's live state and latest readings, and the reconciliation cannot undo a read already served, so avoid transferring device ownership while old and new device-state pods run together. That reconciliation runs only when `infrastructure.serviceAuth.secret` and the device-management and user-management endpoints are configured, which `dcctl` does for you. If you install the chart yourself, check that they are set before you upgrade: without it, device-state logs `Orphan sweep disabled` and such a device can keep the earlier owners until it reports again.
- **Bulk changes with explicit device lists.** When creating a `config.set` change, pass an exactly representable `LONG` value. A new request that previously rounded the value now returns `INVALID_REQUEST`. Bulk changes created before the upgrade still replay as recorded. When `fleetSnapshotScalePreview.enabled` is set, an opted-in replica pauses all bulk-change posting, including explicit lists, until its pod census allows snapshot starts. Check `bulkChangeSnapshotCapabilities.startActivated` after enabling the Preview.
- **Striped counters for snapshot bulk changes are off by default.** Leave `DC_FLEET_STRIPED_ACCOUNTING` unset until **every device-management replica runs this release** and no older process can access the database. Then, on installations with the 100k snapshot preview enabled, set it to `true` to use stripes for new snapshot plans after the pod census converges. Each new snapshot plan then checks the running pods again and is refused, with nothing created, if any of them is from another release. That check cannot see an older pod that starts just after it, or an older process that runs outside the cluster, and an older process would read zero counts for a striped operation. Never start an older release against this database once the setting has been on. Existing operations keep their original counters, even if you later turn the setting off. Explicit device lists always use the original counters.
- **Fleet provider (planned for the v2.0 Preview).** When you deploy the v2.0 Preview provider, apply the fleet migration and updated provider grants, then provision one adoption key per project. Enable PostgreSQL row-level security once all serving provider pods have the new image and keys. If you pre-created the Helm chart's PostgreSQL login with SELECT-only grants, apply the fleet migrations and the grants in the chart README before upgrading the provider: the role needs them to issue and accept observe-only adoption receipts. Follow the [fleet chart installation instructions](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api).

#### What is new in v1.18.0 {#v1180-whats-new}

- **Prepare for v2.0.** In v1.18, `dcctl upgrade` (including `--dry-run`) warns if the instance still uses ingress-nginx, user-management has observed `client_credentials` requests with a resource but no scope, or migration to v1 Instance storage cannot be verified. Follow the suggested steps before upgrading to v2.0. These warnings never block the upgrade.
- **Safer retries for `dcctl install` and `dcctl upgrade`.** Install now stops if a DeviceChain Helm release is pending and explains how to recover forward. Upgrade checks again under the cluster lock before writing local infrastructure files. A dry run plans in a temporary directory. If planning fails, the message identifies files that may have changed and reports whether the saved plan was removed.
- **An interrupted `dcctl upgrade` keeps the settings you gave it.** `dcctl upgrade` now records the version, your `--values` overlay, `--dev-allow-egress` and `--ingress-controller` on the instance in one write. Before, a run stopped between those writes could leave the new version recorded without the new settings, and a repeat without flags then deployed the old ones.
- **Install checks keep running.** If Docker or the Kubernetes cluster stops responding, `dcctl install` reports which check timed out, finishes the remaining checks and prints the summary. This also applies to `--dry-run`. On Windows and macOS, install preflight reports a warning and continues if the host volume stops responding during the disk space check.
- **Bulk-change compatibility clarified.** The original bulk-change GraphQL operations and `dcctl bulk-change` commands have been covered by the compatibility policy since v1.12. Readiness has been covered since v1.11, fleet target snapshots since v1.13, fleet state summaries since v1.14 and signed evidence since v1.16. Snapshot capability discovery is covered from v1.18. Running `config.set` against a snapshot remains an opt-in Preview feature. The `facets.set`, `devices.setEnabled` and `groups.membership` kinds also remain in Preview.
- **Bulk changes in the Console.** Whole-tenant members with device read access can browse and filter bulk changes and inspect execution status, evidence status, the contract, operation totals, and line outcomes. When a change has a sealed wave plan, the Console shows its planned target counts.
- **Snapshot bulk changes.** On installations that have opted in to 100k snapshot bulk changes and whose pod census has converged, replicas now divide first attempts and retries among themselves by target range and pick up the work of a replica that has gone away. The opt-in and its activation requirements are unchanged, and no new settings are needed.
- **Claim activation readiness.** A writer capability probe that times out gets one retry. Pods identified as writers for the other service still block readiness if they share database credentials.
- **Identity provider discovery approvals.** If a refresh replaces the discovery endpoints while an administrator is approving them, the approval is refused even if the refresh reuses the stored timestamp.
- **Failed-event replay preflight (Preview).** `dcctl replay preflight` is a hidden diagnostic that reports blockers to activation. Failed-event replay stays disabled in v1.18.
- **Fleet manager chart (Preview).** v1.18 publishes the `devicechain-fleet` Helm chart for the fleet manager observer. The signed `fleet-provider` image and its HTTPS API are slated for the v2.0 Preview.
- **Fleet provider adoption (planned for the v2.0 Preview).** With the `adoption:accept` project grant, you will be able to accept an unexpired plan at `POST /instance-adoptions`. The instance stays in inventory as `observeOnly`. Adoption grants no permission to run operations.
- **Dashboard navigation.** Authors can add a device picker filtered by device type and link table rows, map markers and latest-value cards to published detail boards. Console and dashboard viewers carry the chosen device and time range to the detail board and can return to the previous board.
- **Dashboards: exact readings and period changes.** Authors can start charts and KPI widgets with exact readings, choose the statistic and resolution for chart history, and show changes from the previous period on latest-value and stat cards. These options are opt-in. Comparison charts now show exact-reading query errors and identify partial results when a historical search reaches its page limit. Opt-in widgets explain when their data source cannot provide exact readings or comparison history. Latest-value and stat cards use the correct previous-period boundary.
- **Dashboards: command review.** Authors can require a confirmation before command buttons, sliders, steppers, and toggles send a command. They can also bind a telemetry measurement to show the device's last observed state alongside command delivery.
- **Dashboards: fleet tables and device details.** Fleet tables can show and sort by presence, last activity, device type, installed location, areas, and selected metadata. Existing boards keep their current columns. Dashboard hosts can register the `devicechain/entity-info` card to show those details for a single device.
- **Dashboard distribution views.** Add a histogram of raw readings or a daily calendar heatmap for one device measurement. The histogram flags partial results when the board range contains more rows than the scan limit. The calendar labels days in UTC and distinguishes zero from missing readings.
- **Dashboards: incident review.** Authors can enable a keyboard-operable time brush on single-device charts that follow the board's time range. Apply the selection to the board and use its fixed-window link to share the incident. The Event log widget shows pages of recorded events for the selected device and time window.
- **Dashboards: incident history.** Add an alarm timeline for the latest cycle of each alarm and a presence strip for recorded connect and disconnect events. Both widgets follow the selected device and dashboard time range and flag incomplete reads.
- **Dashboards: maps.** Maps can color device markers by a measurement band, active alarm severity or presence. Turn on heading arrows and measurement labels as needed, and add a layer of markers for visible asset positions and area boundaries.
- **Live floor plans and Markdown.** Place hotspots on a dashboard image to see equipment readings and highlight warning values. Use the Markdown widget to add operating notes with HTTPS links.
- **Dashboard wallboards.** Download a ZIP of the visible widgets' CSV data and chart images from the viewer. The viewer shows when data was last updated and warns when a refresh fails. A playlist can recover if it starts during a connection loss.

### v1.17.0 — bulk changes enable devices and edit group membership {#v1170-upgrade}

#### Before you upgrade to v1.17.0 {#v1170-before-upgrade}

- **Stopping agent commands during an upgrade.** Finish upgrading command-delivery before relying on recovery across replicas. The receiving replica immediately stops dispatching agent-proposed commands. Other upgraded replicas stop at their next successful backlog check, normally within a second. A failed check or an older replica can extend the delay to 30 seconds. Ordinary commands are unaffected. Upgraded replicas refuse agent dispatch until the broker provides the shared record of stop requests. They attempt to record each stop request before applying it and can recover a recorded request after the original message expires (after seven days) or is evicted (at the 1 MiB limit). Older replicas do not consult this record. If recording fails, another replica can take over only while the broker can still deliver the request. Repeat the kill if the message is lost or the last holder stops. Repeat every agent kill issued while command-delivery pods of both versions were running once the rollout finishes: if an old replica gave up on its final delivery, upgraded replicas are not told and keep dispatching.
- **AI inference.** If you set `inferenceRequestsPerMinute`, check that the rate stays positive when converted to requests per second. The service now rejects rates that round to zero at startup. Ordinary fractional rates and defaults are unchanged.
- **AI provider edits.** Editing a description preserves a concurrent disable. Failed key rotations leave the provider settings and version unchanged. When two administrators clear the same model assignment, only the one who removes it gets `true`.
- **Enable or disable devices in bulk (Preview).** `devices.setEnabled` requires the existing fleet permissions for bulk changes, writer enforcement and a verified zero orphan count. No separate feature switch is required. List device tokens explicitly and set `devicesSetEnabled.enabled` to `true` or `false`. Devices already in the requested state are skipped. Each committed change records `SERVER_APPLIED` without waiting for a device report. During a rolling upgrade, use upgraded endpoints to create changes and check progress. A v1.16 endpoint may incorrectly indicate that a device report is required.
- **Static group membership in bulk (Preview).** Leave this feature off until every device-management pod has been upgraded and all older pods have stopped. Older pods can delete groups without taking the membership lock. Then set `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED=true` on device-management and check `bulkChangeReadiness` on each pod. Use `groups.membership` with explicit device tokens, `groupsMembership.groupToken` naming a static device group that is not an access scope, and an `action` of `ADD` or `REMOVE`. Unchanged devices are skipped. Committed changes record `SERVER_APPLIED` without waiting for a device report.
- **Static group membership Preview.** Leave `DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED` unset or empty, or set it to `false`, until every device-management pod has been upgraded and all older pods have stopped. Only `true` enables it. Any other value prevents startup. Before accepting a new change, the service verifies that the database enforces the device attribute write protocol and that no orphaned device attributes remain.
- **Command batch cancellation during a rolling upgrade.** Wait until all command-delivery pods run v1.17 before relying on cancellation to prevent retries. A v1.16 pod can still requeue and resend a command after cancellation. Upgraded pods refuse new claims for cancelled batches. For the first 24 hours after cancellation, their delivery sweeps cancel queued, held or parked commands in those batches only if no delivery was recorded. These cancellations count toward `devicechain_commanddelivery_batch_cancel_commands_total{disposition="reconciled"}`. Cancellation cannot recall a command already sent.
- **Command delivery.** Before upgrading, check `defaultCommandTtlSeconds`. Values above `9223372036` now prevent startup because they can cause commands to expire at the wrong time or never expire. Zero still selects the seven-day default.
- **Command usage metering.** The upgrade installs database triggers in command-delivery that count accepted commands, including commands written by older pods during the rollout. If long-running command writes prevent the migration from taking its locks after five short attempts, let the blocking transactions finish and retry the upgrade.
- **Concurrent admin edits no longer undo each other.** Avoid concurrent edits until user-management and notification-management have finished upgrading. Updating a role, an OAuth client's registration details or an identity provider connection now rejects your save if another administrator changed the record between the service reading it and writing your change; reload and apply your change again. Before, your save quietly overwrote their changes with the values you had loaded. GraphQL clients can also send `expectedUpdatedAt` to `updateRole` to detect any change since the role was opened. Approving an identity provider's discovery document is refused the same way if the document changed in between. Editing a notification policy and renaming a notification channel now write only what you changed, so another administrator's change to other fields stays. If the item was deleted while you edited it, saving reports it as not found instead of bringing it back. Enabling or disabling an OAuth client changes only its enabled flag and reports not found if the client was deleted; concurrent changes to that flag are not rejected.
- **Control admission stays in SHADOW.** The upgrade enables database triggers in device-management and command-delivery. If long-running writes prevent the migration from taking its locks after three short attempts, let the transaction finish and retry the upgrade. During the roll, an older readiness check can report `DATABASE_GUARD_INCORRECT` for the upgraded device-management guard. Check again after all pods have updated. PostgreSQL session names for these services and for update-management, when enabled, identify the build, pod and pool when attribution is available; otherwise they use `unattributed`.
- **PostgreSQL settings.** Before upgrading, remove database and role defaults for `devicechain.control_write` and `devicechain.attr_purge_tenant`. Check server settings and connection startup options too. Inheriting a nonempty value for either marker can stop the control guard migration.
- **Shutdown settings.** Services now reject `infrastructure.shutdown.drainSeconds` at startup if it overflows the timer or exceeds half of `terminationGracePeriodSeconds`, even for very large values. The defaults are unchanged.
- **Stream migration.** If the broker loses the reply to a stream creation request, a migration retry now rejects a replacement with a conflicting first sequence or subject list. Check the expected values in the error before retrying.
- **Dashboard sharing.** If public links are enabled, set `infrastructure.deviceManagement.hostname` to a DNS name or bare IP address. An invalid host now prevents dashboard-management from starting. Concurrent revocations count and audit each link once. Saving or rolling back a draft now returns a not-found error if another dashboard has taken its token.
- **Check the backup identity before restoring objects.** `dcctl restore --plan --force-foreign` still allows a different instance or tenant identity. Even with `--force-foreign`, `--apply --only object-store` now requires a whole-instance backup (`tenant: "*"`) from the target instance. All other restore checks, including coverage, still apply.
- **LwM2M upgrades.** Reordering `--lwm2m-identities` no longer swaps keys between devices when old pods restart. If `dcctl` warns that the rollout is still in progress, rerun the upgrade with the same file after the rollout finishes to remove unused keys.
- **Tenant deletion.** `dcctl tenant-deletion status --wait` follows the first deletion it finds even if another tenant takes the same token between polls.
- **Stream recovery and checkpoints.** If `dcctl` cannot confirm it still holds the cluster lock, it stops before the next write and names the blocked step. Check cluster connectivity and which operator holds the lock before retrying.
- **Turning off delegated alarm acknowledgement.** Before setting `DC_DELEGATED_ALARM_ACK_ENABLED=false`, check pending invitations and member roles. While Preview is off, invitations with delegation permissions cannot be accepted. Remove those permissions before assigning the roles, expanding a member’s scope or reactivating the membership.
- **Delegated alarm acknowledgement (Preview).** The device-management GraphQL schema adds operations to preview and submit a proposal for one customer, read your receipts, and review, approve or reject another person's proposal. Submission leaves alarms unchanged. Keep `DC_DELEGATED_ALARM_ACK_ENABLED=false` (the default) until all user-management and device-management replicas have upgraded. To opt in, set it to `true` on all user-management replicas, then have an administrator who holds `alarm:write` and `role:write` grant `alarm:propose-delegated-ack` or `alarm:review-delegated-ack` explicitly on tenant-owned roles. Participants need an eligible customer-scoped console session and `alarm:read` for the target alarms. A review must come from a different person with second-factor verification from the last 15 minutes, and both people must remain eligible. Wildcards and service accounts cannot propose or review. Disabling the switch blocks review even for pending proposals.
- **Device event timestamps.** Before upgrading, reduce `maxEventFutureSkewSeconds` if it exceeds 9,223,372,036 seconds. Larger values can overflow and disable the limit on future timestamps. Device management now rejects them at startup. Omit the setting to use the 300-second default.
- **Device ownership.** Updated device-state pods keep ownership changes pending if the database is still unavailable during recovery. They also apply valid changes when the dead letter cannot be saved. During a rolling upgrade, older pods can still consume and acknowledge recovery notices without applying the change. Wait until all device-state pods are updated before relying on this protection.
- **Device state.** When the service secret and the device-management and user-management endpoints are configured, updated pods reconcile device ownership at startup and every ten minutes. These checks can repair a missed transfer even if the device stays silent. A concurrent ownership change can defer a repair to a later pass. Finish the device-state rollout before relying on this recovery path.
- **LONG attribute values must be exact.** Setting a `LONG` attribute, importing a `LONG` facet value or creating a configuration bulk change with a `LONG` value, from an explicit device list or a snapshot, now refuses a value that cannot be stored without changing it, such as `9007199254740993.0` (stored before as `9007199254740992`), `1e-400` (stored as `0`) or `-9223372036854775809` (stored as `-9223372036854775808`). Exact spellings are accepted and stored as before, including `3.0` and `1e3` (stored as `3` and `1000`); values already stored are unchanged, and bulk changes created before the upgrade still replay as they were created. While old and new pods overlap during the rolling upgrade, a write served by an old pod can still be rounded. To correct a value that was rounded, write the intended value again through an upgraded pod.
- **Bulk change history.** The upgrade builds a new index on retained bulk change lines. Writes to those lines pause while the index builds. Allow extra time if you keep a large history.
- **Cached reads during the upgrade.** When v1.17 adds columns, v1.16 pods may report `cached plan must not change result type` (SQLSTATE `0A000`) on the first reuse of each affected statement per database connection, and again after a later schema change in the same upgrade. This can affect bulk change headers, lines and runtime state, tenants and tiers, outbound connector lists and publishing, and downlinks awaiting a device acknowledgement in LoRaWAN.
  For this error, retry a read-only request once. The connection discards the stale plan, but a retry can reach another connection. A failed transaction must be rolled back and retried as a whole. If the error recurs, wait for the rollout to finish. Do not resubmit a bulk change or repeat a write based on this error alone. Later scheduled runs retry interrupted bulk change processing, expiry, retention or settlement.
- **Fleet provider Preview.** Before upgrading, check that `DC_PROVIDER_CLUSTER_READERS`, if set, names a file containing a JSON array. Each entry must contain exactly `project`, `clusterId` and `kubeconfig`, each once with a nonblank string. An invalid entry or kubeconfig now stops startup before any reader starts. Newer providers can also plan adoption of Instances running v1.15.0 or v1.16.0. Instance creation and operation execution remain unavailable in this build.
- **Group membership status on older endpoints.** When a group membership bulk change is queried through an endpoint that cannot report server-applied counts, `dcctl` shows those counts as unavailable instead of a number. Query again against an upgraded endpoint.
- **Alarm notifications pause while notification-management is replaced.** From v1.17, `dcctl upgrade` and Helm deploy `notification-management` with the `Recreate` strategy, overriding a `RollingUpdate` setting, on this upgrade and on every later rollout of that area: every old replica stops before any new one starts, and your replica count is kept. Deliveries in flight get their shutdown time to record escalation and throttling state. Delivery, reminders and the area's API pause during the replacement; the new replicas then process the alarms left pending, within the stream's retention and redelivery limits. Schedule the upgrade for a time when no policy's quiet hours and no alarm suppression window end. Until it finishes, do not change alarm severities, quiet hours or notification policies, and do not save an enabled policy: until the old replicas have stopped, a v1.16 replica can send a held notification twice if the policy changes during delivery. If an old pod is stuck terminating, confirm its process has exited before you force-delete it. If you set `DC_NOTIFICATION_ROLLOUT` in `functionalAreas.notification-management.extraEnv`, remove that entry before upgrading: the chart now refuses to render with it. A `notification-management` pod started outside the chart must set `DC_NOTIFICATION_ROLLOUT=Recreate` to start; start it only after every pod of the previous release has stopped.
- **If the v1.17 upgrade is interrupted, recover forward.** There is no downgrade: once v1.17 has migrated a database, v1.16 pods must not run against it. Do not run `helm rollback`, and do not upgrade with `--atomic`, which rolls back on failure; a rollback can also bring back the old rollout settings while the database may already have moved. If the rollout failed or stalled, fix the cause and re-run `dcctl upgrade` (on a chart-only install, re-run `helm upgrade` without `--atomic`). If `dcctl` refuses because the release was left pending, follow **A Helm release left pending is recovered forward, never rolled back** at the end of this section.
- **Alarm severity after the upgrade.** Upgraded workers check the live severity in batches when an escalation is eligible, even if the stored values agree. A confirmed clear stops reminders. If the alarm service cannot supply a usable answer, reminders use the stored severity, subject to the usual interval and the policy's escalation limit (`maxEscalations`), and the next check happens only when another escalation is eligible; an alarm already at its limit may not be checked again. The `unverified_escalations_total` counter distinguishes decisions from successful claims and reports whether the lookup was unavailable, the alarm was missing or the answer was invalid. Upgraded pods respect sends already in progress, and when an alarm clears while its first notification is being recorded, recipients now receive the clear message if the policy enables it.
- **Check MCP URL ports before upgrading.** If `resourceUrl` or `issuerUrl` specifies a port, it must be between 1 and 65535 for MCP to start. MCP now rejects pending or existing proposal submission results without a stored proposal token, lookups that return a different token, and proposal pages missing the results array or total record count. The configuration counts tool preserves resolver errors and only reports an older automation version when schema validation rejects the field.
- **Membership and role changes.** Until all user-management pods have upgraded, avoid editing a member and the permissions of their roles at the same time. Operators and tenant administrators now make changes one at a time for the same member. Before saving, the service rechecks the current membership and which roles you may grant. If a concurrent change makes your request invalid, reload the member and review their roles and access scope before retrying.
- **Database migrations.** If a service runs migrations at startup and its database pool has `maxOpenConnections` set to `1`, raise it to at least `2` or use `0` for the default before upgrading. Startup now reports a configuration error instead of hanging. The migration lock needs one connection and the migration statements need another.
- **Tenant and tier revisions are opaque.** Pass back the `revision` GraphQL returned, unchanged. Updated pods now detect an intervening edit made by an older pod even when that edit leaves the database revision counter unchanged, and reject the stale write with `CONFLICT`. Continue to avoid concurrent tenant and tier edits while the rollout runs. Until every user-management pod is upgraded, the console retries an edit without its revision when an older pod answers it, so a concurrent edit to the same tenant or tier can be overwritten without `CONFLICT`.
- **Daily AI and connector usage (Preview).** Operators with `usage:read` can query
  `tenantInferenceUsage` and `tenantConnectorUsage` on the respective admin APIs with an identity
  token. Counts are lower bounds by UTC receipt date, even on days that show zero. During a rolling
  upgrade, treat a missing query or endpoint as unavailable coverage.
- **Confirmed LoRaWAN downlinks.** A v1.17 outbound-connectors pod saves a device acknowledgement or a confirmed drop before transmission (`NOT_DELIVERED`) so it can retry publishing the result. Older pods cannot time out a result saved this way. Keep upgraded pods running to finish retries. If a v1.16 pod handled the report and publication failed, check the network server’s records before resending a command.
- **Connector changes.** Avoid renaming and deleting the same connector concurrently until all outbound-connectors pods have upgraded. A v1.17 rename protects a published connector’s history and credentials from a v1.16 delete. If deletion reports a conflict, refresh the list and verify the connector before retrying.
- **Alarm notification tables.** The upgrade stores the end of a notification hold separately from the delivery lease expiry. It also records the order of severity changes, the alarm cycle they belong to and whether the severity needs verification.
- **Bulk change storage.** The upgrade adds tracking for plan revisions, control claims and their verdicts, and posting rate limits. Redacted lines omit the control verdict, including lines redacted before the upgrade.
- **Tenant and tier revisions.** The upgrade adds server-side revision tracking for tenant and tier edits. Existing records, and records created by older pods during the rollout, get an initial revision automatically.
- **Command usage index.** Command delivery builds an index on the daily usage counters while command admissions continue. If an interrupted build leaves an invalid index, running the migration again drops and rebuilds it.
- **Control admission tables.** The upgrade adds tables for activation history, staged changes and limits on control actions. Admission stays in `SHADOW` mode.
- **Delegated alarm decisions.** The upgrade stores the final decision for each reviewed proposal separately from its original receipt.
- **Bulk change planning storage.** Device management gains a planning specification, a verification checkpoint and a pending-cleanup marker on bulk changes. Existing plans keep their previous behavior, and this migration does not enable snapshot execution.
- **Fleet provider storage.** The upgrade adds tracking for the delivery attempts of each operation dispatch. Operation execution remains unavailable in this release.
- **Outbound connector tables.** The upgrade adds a frame counter for LoRaWAN acknowledgements, an index for retries and a lease for downlinks confirmed as unsent. A new reference links a connector rename to a specific version.
- **Usage storage.** The upgrade adds storage for daily device inventories, completed inventory cutoffs and imported usage totals, and for accepted command counts. Command usage processing records its progress so it can resume after an interruption.
- **Service endpoint hostnames.** Before upgrading, replace any infrastructure service hostname that contains only whitespace with the correct hostname. Such a value now counts as a missing endpoint, so a service that needs that peer can refuse to start or leave the dependent feature disabled. This includes LwM2M and Sparkplug ingestion.
- **Registered devices and accepted commands in tenant usage.** The operator query `tenantEventUsage` can now return `registeredDevices`, the registry balance at UTC day-end including silent and disabled devices, and `commandsAccepted`, the commands admitted that UTC day. A batch counts one command per admitted device. An idempotent replay or delivery attempt adds nothing. After upgrading all serving pods, use `dcctl usage export --include-dimensions` to append both fields to CSV or JSON, after the `--include-admissions` columns when both options are used. Unavailable days appear as blank CSV fields or JSON `null`. Measured zeroes appear as `0`. The device balance requires a verified midnight snapshot, so a missed cutoff remains unavailable. Command totals start with the first fully metered day. `complete=true` still means all 24 hourly event rollups are final. Events stored after their hour was finalized are excluded. Tenant purge erases these figures along with event usage.
- **Fleet snapshot tier limits during the rollout.** Wait until both the user-management and frontend rollouts finish before editing the five new tier limits (`fleetTargetsPerOperation`, `fleetUnpostedLines`, `fleetEvidenceOpenLines`, `fleetRetainedLines` and `fleetAttemptsPerSecond`), then reload any console tab opened before or during the upgrade. A v1.16 pod rejects any submitted `config` that contains one of these keys, even if its value is unchanged; if that happens, reload the tier after the rollout and retry. An edit to an existing tier saved by a v1.16 pod keeps the latest values of these five limits, including any you cleared. A console tab opened before the upgrade can still submit its old settings to a v1.17 pod, which replaces them as a whole, and a v1.16 save racing a tier deletion can recreate the deleted tier with its old limits. Do not delete tiers until the rollout finishes.
- **Tenant and tier edits.** Avoid concurrent edits to the same tenant or tier until both the user-management and frontend rollouts finish. Then reload every console tab that was open before or during the upgrade, and reopen any tenant or tier you are editing. A v1.16 pod can write a stale row, and a record loaded from an older pod lacks the revision needed to detect a conflicting save, so an old tab can resend unchanged fields, even when you only rename a tenant.
- **`dcctl upgrade` keeps profiling settings.** Unsetting the bootstrap variables no longer removes `pg_stat_statements` from the event store or restarts PostgreSQL for that change. After profiling, explicitly set `TF_VAR_timescale_statement_stats=false`, `TF_VAR_nats_profiling_port=0` and `TF_VAR_nats_profiling_block_rate=0` on upgrade. The broker profiler requires no authentication. Upgrades also preserve broker resource settings, route compression, event store tuning and backup schedules. To change a setting, supply its new value in the environment or the instance's variable files.
- **Admission counts in `dcctl usage export` (Preview).** Add `--include-admissions ai`,
  `--include-admissions connectors` or `--include-admissions ai,connectors` to include daily
  counts by UTC receipt date. Each count has `LOWER_BOUND` quality, even when `complete`
  is true for events. Each selected service requires `usage:read`. If a requested report
  is unavailable during an upgrade, the export fails without publishing. The default CSV
  and JSON output stays unchanged.
- **Usage metering after the upgrade.** The daily device count can briefly delay registry writes around midnight UTC. If the count misses the cutoff, that day’s closing balance is unavailable. Finalizing accepted command counts can also briefly delay command writes. Both tasks have time limits.
- **Check the OAuth issuer before upgrading.** If you set `auth.issuerUrl`, include a hostname or IP address. Omit the port or specify a value from 1 to 65535. User management now rejects invalid values at startup.
- **Tenant deletion.** If another purge pass finds late data, the tenant token stays reserved through the new waiting periods. Wait for the purge to finish before deleting the tenant’s tier.
- **Single sign-on.** Concurrent edits to the same tenant’s group mappings on one connection now replace the entire set. Avoid overlapping edits until all user management pods have upgraded.
- **A Helm release left pending is recovered forward, never rolled back.** This replaces the earlier advice to roll a pending release back with `helm rollback`: do not run `helm rollback`, and do not use `--atomic`, for a stalled upgrade at any version. From v1.17 a rollback can bring back the old `notification-management` rollout settings while the database may already have moved. `dcctl upgrade`, `dcctl enable-area` and `dcctl disable-area` refuse a release left `pending-upgrade`, `pending-install` or `pending-rollback` at the start, before they change anything, and ask again once they hold the cluster lock. A refusal at that second check changes nothing in the cluster, but by then an upgrade may have planned the infrastructure, and the message names the local files that planning may have rewritten. To recover, first make sure no other `dcctl` run is applying the release. If the earlier run was abandoned, delete the stuck revision's record, the Secret `sh.helm.release.v1.<release>.v<revision>` in the namespace the message names, through the kube context the instance runs in. This leaves the last deployed revision, if there is one, in place. The message prints the exact `kubectl --context=... delete secret` command only when every part of it is plain letters, digits and `-`, `_`, `.`, `:` or `@`, which common shells (POSIX shells, Git Bash, PowerShell) pass on unchanged. Otherwise, for example for a context with a `/` such as an EKS ARN, it names the Secret in words and prints no command. Then resolve what stopped the earlier run and rerun the same `dcctl` command with the same arguments and flags.

#### What is new in v1.17.0 {#v1170-whats-new}

- **AI provider grants.** When two requests grant the same AI provider to a tenant or tier at the same time, both now succeed. If two requests revoke the same grant, only the one that removes it returns `true`.
- **Automation configuration counts.** Refreshes now discard results if the tenant becomes inactive while waiting for a lock. Snapshots whose profile counts contradict the group totals are marked `MALFORMED_SNAPSHOT`.
- **Intent configuration counts.** If a refresh loses its lease while waiting for a database lock, Automation now discards the result and keeps the previous snapshot, if any.
- **Bulk device state changes.** Disabling a device queues a request to disconnect its session. A line can show `SERVER_APPLIED` while disconnection is still pending. Re-enabling the device republishes its latest configuration.
- **Disabling static group membership Preview.** Once Preview is off on every pod, membership bulk changes cannot start, resume or apply more changes. Use `abortBulkChange` to free dispatch slots held by running or paused operations. Changes already applied stay in place. Unstarted plans still expire, and the usual retention rules still apply.
- **Undoing bulk changes.** Bulk reversal covers only `config.set` changes from an explicit device list; it is unavailable for `facets.set`, `devices.setEnabled`, `groups.membership` and snapshot-based changes. To undo an applied change, submit a new operation that restores the previous device state, group membership, facet or configuration value.
- **Bulk change deadlines.** If the service cannot interpret the evidence for one line, it leaves that line open for another check. It can still process later lines when their deadlines arrive.
- **`@devicechain/client`.** Use the new `outbound-connectors/admin` area for connector usage queries. It uses the identity token by default. To stop requests after sign-out or a tenant switch, pass an optional `RequestOptions.ownsSession` callback that returns `true` only while the original session is current. The client checks it before each fetch, including schema discovery and retries after HTTP 401. Returning `false` stops that fetch with `session changed`.
- **Command control readiness.** If active commands for the same device disagree on which controls apply, the readiness check now reports their verdicts as stale. Enforcement remains off.
- **Command delivery.** Devices that acknowledge a two-way command over HTTP no longer receive it again when their last event came over LwM2M. Once all command-delivery pods are upgraded, cancelling a batch while a delivery attempt fails or a device is unreachable also keeps the affected commands out of the delivery queue.
- **Command delivery rejects inconsistent device identities.** When device management answers an identity lookup with a device token that was not requested, or the same token twice, command delivery refuses the whole answer instead of using part of it. This protects single and batch command submissions and the reconciliation of held commands from acting on inconsistent device information; the command is rejected or retried rather than sent to the wrong device.
- **Command proposals.** Each page of command proposals now shows a total that matches the list at the same point in time, even if another proposal arrives while the page loads.
- **Command delivery.** If the transport confirms a dispatch before the broker acknowledgement times out, the command stays `SENT` and can receive the device's response. The timeout no longer triggers a duplicate dispatch or marks the command as undelivered.
- **Command polling.** Control admission stays in `SHADOW` in v1.17. Keep using the usual polling and acknowledgement process. The new behavior for admission checks is inactive in this release. It limits each poll to the backlog present when the scan starts and returns commands already claimed even if a later claim fails or is deferred.
- **Accepted commands in daily usage.** After a gap in usage reads, command delivery now catches up in batches. Previously finalized days remain available while processing continues. If a recent day is missing, repeat the query to continue the catch-up.
- **Concurrent connector deletion.** If two requests delete the same connector, the second can finish without further changes. If another connector has taken the token, the second request reports a conflict.
- **Console.** If you select another tenant before a switch finishes, only your latest choice can take effect. During a rolling upgrade, switching tenants or signing out also cancels a rule save retry waiting for a token refresh.
- **Console.** During a rolling upgrade, the console stops retrying a rule save if you switch tenants or sign out. Signing out while a tenant switch is in progress now keeps you signed out even if the switch finishes later.
- **Command control readiness.** Repeated timeouts when checking one kind of queued command no longer stop command-delivery from refreshing the control verdicts for the tenant's other kinds of queued command, so the control readiness evidence for those kinds stays current. Enforcement remains off.
- **Control admission preview.** The tenant readiness check reports `prepared` and `active` separately. The existing `ready` field mirrors `prepared`. Evidence for each writer now includes `writerProtocol`, `canEnforce` and `transports`. A complete writer census is optional for upgrading. This release’s writers still report that enforcement is unavailable, so a complete census alone cannot make a tenant prepared. Enforcement stays off and `active` stays false.
- **Dashboard sharing.** If a dashboard is deleted and another takes its token while a sharing request is being validated, the request now returns `NOT_FOUND`. The new dashboard keeps its audience and share links.
- **`dcctl` help now shows boolean flags as `--flag[=true|false]`.** As before, `--flag` means `--flag=true`. Use `--flag=false` to turn it off. Existing commands and scripts keep working.
- **Tenant deletion status in `dcctl`.** If the server returns an empty `purgeEpoch` for a tenant being deleted, `dcctl tenant-deletion status` now fails instead of reporting a previous tenant’s deletion.
- **Delegated alarm acknowledgement limits.** Each proposal can cover up to 100 alarms. Each membership can submit up to 10 proposals in an hour. Check the expiry time on the receipt and complete the review before then. Proposals expire within an hour of submission.
- **Delegated acknowledgement receipts.** If you can no longer see any one of the target alarms, the receipt sets `targetsWithheld` to `true` and returns `null` for `requestId`, `rationale` and `digest`.
- **Delegated alarm acknowledgement (Preview).** If you lose the response or are still waiting for it, retry the same request in the same session with the original request ID and preview digest. If you still have permission to submit, the retry returns the original receipt even if an alarm reactivates or a device changes customers after submission. The receipt shows only targets you can still see. If you lose `location:read`, refresh your access token to continue reviewing alarms that do not reveal a location.
- **Tenant role editor.** The console shows delegated alarm acknowledgement permissions as checked only when explicitly granted, even on roles with `*`. After you turn off Preview, you can still see and remove existing grants. You cannot add them again while Preview is off.
- **Concurrent `dcctl destroy` runs.** When two runs target the same instance on one machine, the run refused by the cluster lock now leaves the other run’s local marker intact. If teardown stops partway through, the marker continues to block bootstrap and upgrade.
- **A device's remembered decoder plan is never served past its staleness bound.** When
  device-management cannot be asked, event sources keep serving a device's last authenticated
  decoder plan for a bounded time. A plan that crossed that bound while device-management was
  being asked was still served; the bound is now judged when the answer is given.
- **Device alarms.** Deleting a device while a rule raises an alarm no longer leaves an active alarm for the deleted device. The fix takes full effect once all device-management replicas have been upgraded.
- **Reusing a device token.** Upgraded device-state pods apply a delayed deletion only to the device registration it names, so a replacement device that reuses the token keeps its live state, readings and location. During a rolling upgrade, an older pod can still apply the deletion to the replacement until it is replaced.
- **Device state reconciliation.** Device state keeps the affected page of records intact when a reconciliation lookup returns an unexpected or duplicate device token.
- **Device state.** If a device changes owner before it first reports, device state does not record that change. The device first appears with the owners its first report carries. Until the next ownership check corrects them, those owners, even a former owner, can see the device's state, readings and location. The check runs every ten minutes when ownership reconciliation is configured, and a concurrent change or a failed lookup can defer the correction to a later pass. Earlier releases behave the same way. Previous-release pods that are still running during a rolling upgrade read and write these devices normally.
- **Device state.** If a pod stops during a database outage on the last delivery of an ownership change, its replacement can recover the change from the broker when the recovery record is available. The former owner then loses access without waiting for the device to report again. Device state also rejects device registration identifiers outside the supported range before updating stored readings.
- **Device ownership.** Delayed ownership updates respect confirmed transfers and apply only to the device they name, so live readings stay with the correct device and the owner of a replacement device sees only the replacement's readings. Ownership changes alone no longer make a device appear inactive during a rolling upgrade.
- **Confirmed LoRaWAN downlinks.** On each retry pass, the service processes device acknowledgements already on file before checking overdue commands for timeouts.
- **Event history.** Deleting an entity now removes stale links to earlier events even when a concurrent event write finishes after the initial cleanup.
- **Event processing resumes after a stream reset.** If rebuilding the consumer fails after a stream is recreated, the next leader retries so new events can trigger rules without waiting for the stream to reach its old position. A leader that loses its lease while publishing the last detection leaves the checkpoint for its successor.
- **Lower startup memory for event processing.** Large fleets use less memory during startup and leadership changes. Event processing streams device membership and checks lifecycle records only for devices with detection state.
- **Automatic repairs in event processing.** If a repair fails partway through, the live rule engine still picks up saved changes to the device list and threshold values. It retries rule changes and removals that failed to load, without replacing a newer active profile version. When a repair detects a deleted device, it clears that device’s detection state so a replacement using the same token can trigger alarms again.
- **Fleet manager chart.** When rendering `devicechain-fleet` directly, set `image.tag` even if you supply `image.digest`. You can also configure `image.registry`, `image.pullPolicy`, `imagePullSecrets`, `resources.requests` and `resources.limits`.
- **Fleet manager install (Preview).** `dcctl fleet-manager install --kube-context <context>` puts the fleet manager on a management cluster from the `devicechain-fleet` chart carried inside `dcctl`: the `FleetManager` definition, the cluster's single `FleetManager` record, and one replica of this release's operator image, pinned by digest, that observes that record and nothing else. It runs under a management-cluster service account with read-only access to `FleetManager` resources; it needs no credentials for managed instances, makes no instance changes and executes no fleet operations. Re-running it upgrades the same release; `dcctl fleet-manager uninstall --kube-context <context> --yes` removes it and keeps the definition and the namespace. If you installed in a nondefault namespace, include `--namespace <namespace>` when uninstalling. The chart is not published to a chart registry in this release. Instance clusters and the operator `dcctl install` manages are unchanged. See [Fleet manager](./fleet-manager.md).
- **Fleet manager install options.** Add `--dry-run` to check the cluster and render the release without changing it. Use `--namespace` for the installation namespace and `--registry` for a mirror. To choose an operator image, pass a release tag with `--image-tag`. You can pin that tag with `--image-digest`.
- **Bulk changes from snapshots (Preview).** The GraphQL schema adds `snapshotToken`, `snapshotKeys` and `snapshotWaves` to the input for `createBulkChange`; a snapshot-based change sends an empty `deviceTokens` list. Snapshot discovery through `bulkChangeSnapshotCapabilities` remains in Preview, and the review contract now allows up to 16 configuration keys. During a rolling upgrade, v1.16 pods report `contractVersion: 1` and `maxKeys: 1`, while v1.17 pods report `contractVersion: 2` and `maxKeys: 16`. Unless the fleet-scale Preview below is turned on and active on the replica that answers, that replica reports `maxTargets: 256` and `startActivated: false`, and you list device tokens explicitly as before. Since v1.16, `createFleetTargetSnapshot` can capture up to 100,000 devices without any setting; the v1.17 opt-in controls only building and running a bulk change from that snapshot.
- **Fleet-scale bulk changes (Preview).** On a test installation, add `fleetSnapshotScalePreview.enabled: true` (default `false`) to your values overlay and apply it with `dcctl upgrade --values`; the file replaces the overlay recorded on the instance, so include your other recorded values in it. The tenant’s tier must allow the requested size, up to 100,000 devices: without tier limits, a snapshot change is limited to 10,000 devices, 20,000 unposted lines and 50 attempts per second, so first raise `fleetTargetsPerOperation` and `fleetUnpostedLines` (and `fleetAttemptsPerSecond` for faster posting). Each opted-in device-management replica gets read-only permission to list pods in its namespace. It waits for 30 seconds of checks showing all device-management replicas running the same image with Preview enabled. Until then, `bulkChangeSnapshotCapabilities.startActivated` stays false on that replica and it posts no bulk changes, including explicit lists. Preview opens only when the container runtime reports a registry digest (`…@sha256:…`) for the device-management image; an image loaded onto nodes without one keeps it closed. After enabling, check that `startActivated` turns true, or disable Preview again.
- **Posting rate: no 100,000-device performance claim in v1.17.** This release does not qualify fleet-scale bulk changes for performance; it ships them as an opt-in Preview at the rate measured so far. The default request is 10 attempts per second, or less if the tier requires it. With higher rates, test clusters posted about 60–130 lines per second for a single change (13–28 minutes for 100,000 devices), depending on the cluster and telemetry load. On a single-replica cluster ingesting 1,500 events per second, the 99th-percentile MQTT publish acknowledgement time rose from 16.4 ms to 27.6 ms (+68%) during posting. A posting target of 300 lines per second is planned for v1.18.
- **Drain bulk changes before disabling Preview.** Stop submitting new work, let outstanding changes finish or abort them, and wait for in-flight posts to complete. During a rolling enable or disable, some replicas can briefly use the original pacing rules while others use the fleet-scale rules. A post already in progress can commit after the pod census withdraws activation. The census cannot see a process that survives force deletion of its pod. Check for such processes before enabling Preview. While it is enabled, only force-delete a device-management pod once its process has stopped or lost database access until it stops. With Preview off, a tenant's own bulk-change budgets count explicit device lists only, so snapshot work left behind does not block new explicit-list changes; the instance-wide budgets still count everything. Mid-rollout, a replica with Preview on and one with it off can answer the same create request differently.
- **Fleet snapshot budgets (Preview).** Once the user-management and frontend rollouts have finished and console tabs opened earlier have been reloaded, operators can set tier limits for targets per operation, unposted lines, lines awaiting evidence, retained lines and posting attempts per second. The new `tenantGovernance` fields return null for omitted limits. Setting tier limits alone does not enable snapshot bulk changes, which need the fleet-scale Preview opt-in, and does not change the limits for explicit device lists.
- **Snapshot tier limits.** The maximum is 100,000 each for `fleetTargetsPerOperation`, `fleetUnpostedLines` and `fleetEvidenceOpenLines`, 500,000 for `fleetRetainedLines` and 400 for `fleetAttemptsPerSecond`.
- **Group relationships.** Adding or removing a relationship now coordinates with group deletion. If the group or device has already been deleted, the request to add the relationship fails, preventing a dangling reference.
- **Held alarm notifications.** When a hold ends, a failure to save one policy’s retry no longer prevents the service from recording successful deliveries for other policies. This avoids sending those notifications again when their leases expire.
- **Alarm reminders.** If severity drops while the first notification is on hold, later reminders follow the lower severity. A reminder whose severity changes during scheduling waits for the next pass. Policies sharing an alarm keep their retries when all their eligible destinations were skipped.
- **Integration uplinks.** When an integration credential is rejected, a pending lookup can no longer put an obsolete decoder plan back in the cache and affect how later uplinks are routed or how many readings count toward the tenant’s quota.
- **Integration requests.** When a device lookup detects that an integration is disabled, pending authentication checks for the same token now return HTTP 403 instead of 401. Rotating one integration’s token no longer clears cached decoder plans or interrupts decoder refreshes for other integrations in the same tenant.
- **Integration requests.** Once device management rejects a credential, a pending authentication check can no longer restore it to the cache. If a decoder lookup fails after the cached plan reaches its 15-minute limit, the sender now receives HTTP 503 and can retry.
- **Revocations, re-parenting and role edits at scale.** Revoking a provisioning profile's devices, disabling a trust anchor, moving an asset with many direct children under a new parent, and changing a tenant role's authorities or a member or role in a large tenant now process large sets in batches. These operations no longer fail when they reach more than 65,535 devices, direct children or members; before, they failed and changed nothing.
- **Control admission readiness.** The admin check now recognizes ledger support for control claims. Admission stays in SHADOW mode. Holds still record what would have been refused, and existing bulk changes continue to run.
- The MCP `get_proposal` tool now reports an error if Device Management or Command Delivery returns no proposal or omits its token. Previously, the lookup could appear to succeed with an empty proposal.
- **Minute rollups.** New chunks span seven days instead of 70, so retention can reclaim disk space sooner. Existing chunks keep their original size.
- **Alarm notifications.** A delayed severity decrease from a previous alarm cycle no longer suppresses escalation when the alarm is raised again. Notification retries stop as soon as the service detects that the tenant has been deleted.
- **Alarm notifications.** Late severity changes no longer redirect reminders to an outdated route. A channel timeout no longer costs another held notification a retry when no send was attempted. Once all notification-management pods are upgraded, editing quiet hours preserves sends already in progress. Notifications held by older versions may wait until their original release time.
- **Rollout status.** The operator now rechecks `RolloutComplete` when only the image index digest in a Pod’s specification changes. An unreadable Node triggers a 30-second retry only when the operator needs its platform to verify the running image.
- **Device updates.** When two operators assign different updates to the same device component at
  once, the losing request now returns `UPDATE_IN_PROGRESS`. A repeated final report that contradicts
  the recorded result no longer triggers a correction to the installed-version record.
- **Outbound connectors.** If a connector is renamed while you delete it, the delete can now report a conflict. Refresh the list before retrying. Deletion also removes versions published just before the delete. For confirmed LoRaWAN downlinks, the service keeps the device acknowledgement available for retry if publishing the result fails. Deleting an unrelated connector during link discovery no longer hides a second matching destination. Until every outbound-connectors pod is upgraded, a delete answered by an older pod can still remove a connector that was never published if it is renamed at the same moment, along with the credential of the renamed one, or a new connector that took the old name. Do not rename and delete the same connector at the same time while the rollout runs.
- **Connector rollback** returns the connector it updated even if another connector takes its token.

- **Connector renames** now reject a stale request if the original connector has changed tokens. A successful rename returns the connector it updated even if another connector immediately takes the new token.
- **Confirmed LoRaWAN downlinks** keep their `NOT_DELIVERED` outcome when the network server confirms it dropped the downlink before transmission and publishing the response needs a retry.
- **Outbound publishing.** A blocked connector lookup now times out before the broker can redeliver the message. The worker sends nothing on that attempt. If the lookup times out on the final attempt, the dispatch goes to the dead-letter list.
- **Dashboard share links.** Moving a server’s clock back no longer resets its local request allowance for a link. Requests over the limit can return HTTP 429.
- **Direct writes to SHARED attributes.** Before locking the device, a direct write waits up to 100 ms for control evidence. The service records the SHADOW verdict, such as `ADMITTED` or `MANUAL_OVER_HOLD`. Late, unavailable, invalid or expired evidence can yield `UNKNOWN`, as can an unresolved scope. Bulk changes and imports still check without waiting. The SHADOW verdict does not block the write.
- **Database snapshots.** When choosing a backup for recovery at the start of the retention window,
  the operator now skips backups already being deleted. If the window is too large to represent,
  the operator reports `SnapshotRetentionInvalid`, keeps all snapshots for that schedule and leaves
  the last successful check time unchanged.
- **Maintenance windows take effect more reliably.** A replica now applies a window it creates
  to the next matching alarm, even if another evaluation was in progress. A replica with cached
  windows detects replacements on the next alarm. If it last found no windows for a tenant, it
  checks again only every five seconds, so a window created on another replica can take up to
  five seconds to take effect there. Replicas running the previous version keep the previous
  behavior until upgraded.
- **Tenant deletion and event capture.** If a transaction rollback restores the write restriction on a tenant being deleted, the service now refuses subsequent writes for that tenant in the same transaction. If JetStream times out while creating a stream during a retention change, the migration stops unless the replacement stream's starting sequence and subjects match the request.
- **Concurrent tenant changes.** Adding a member and deleting the same tenant can no longer both succeed. This protection takes full effect once all user-management pods are upgraded.
- **Tenant deletion.** A delayed purge stops when another replica has completed the deletion, protecting messages sent by a new tenant using the same token. If a purge cannot save a sweep result, the next clean sweep restarts both the settling period and the token hold.
- **Tenant and tier edit conflicts.** After the rollout, when another operator saves first, the console keeps your tenant or tier form draft and asks you to review the latest settings before retrying. This protects changes such as a new two-factor authentication requirement when someone else edits a tier limit. A conflicting tier reorder reloads the current order instead. GraphQL clients can send the record’s `revision` as `expectedRevision` or the original tier order as `expectedOrder` when reordering. A mismatch returns `CONFLICT`. Omitting these checks leaves the update unconditional.
- **Concurrent tier edits.** Once all user-management pods are upgraded, tier edits that omit `config` preserve concurrent limit changes. The updated console omits unchanged fields on tier edits. An accepted edit that supplies `config` replaces the settings as a whole; an edit whose `expectedRevision` is stale is rejected. Tenant updates that omit `tierToken` preserve concurrent reassignments. Governance queries and the admin tenant list read each tenant and its tier together.
- **Unreadable events and deleted tenants.** Updated event-management pods check the tenant's deletion state before reporting an unreadable event. If writes for that tenant are already blocked by its deletion, no event archive is created. If the state cannot be read, for example during a database outage, the failure is recorded with metadata only. Reports already queued, and reports processed by older pods during the upgrade, keep the previous behaviour. Readable events are stored as before.
- **Device updates.** If the database commits an upload but its confirmation is lost, the verified content stays available. If retirement commits before dispatch, direct assignments are refused and rollouts pause with `ARTIFACT_NOT_ASSIGNABLE`.
- **Device updates.** When an update is in `UNKNOWN`, a delayed inventory report can no longer mark it as `UPDATED` or `FAILED` if the platform has already recorded a newer observation for that device and component. The fix takes full effect once all update-management replicas have been upgraded.
- **Reading labels in the demo viewer.** You can now tell preview readings from live data and replays. The board identifies the recorded simulation by date and run ID. Embedded replays indicate when timestamps have been shifted to the present.
- **Signed webhooks.** The bearer credential and signing key lookups now share one timeout. A slow credential lookup leaves less time to retrieve the key.
- **Control claim readiness tolerates a briefly busy evidence read.** When the command relay and command-delivery's corrective sync hold both evidence slots, the readiness check now retries that busy refusal for up to 100 ms inside its existing time budget instead of reporting the evidence unavailable. When evidence is still unavailable, the device-management log names the error class (for example `command_evidence_busy` or `deadline_exceeded`) without database detail.
- **Known issue: a hold's SHADOW record can have a gap.** When several tenants send scheduled commands to held devices in the same second, device-management can refuse an evidence read because it is busy. The decision is then recorded as `UNKNOWN` with the reason `CLAIM_STORE_UNAVAILABLE` instead of `WOULD_REFUSE`, and the device-management log says `command evidence reader is at capacity`. The command is sent as usual, because control admission stays in SHADOW in v1.17. Treat such a row as missing evidence, not as a sign that no hold applied. Earlier releases do the same.
- **Optional Docker Hub mirror for local kind clusters.** When `DCCTL_KIND_DOCKERIO_MIRROR` is set to a registry host, such as `mirror.gcr.io`, the kind cluster that `dcctl` creates pulls `docker.io` images through that host first and falls back to Docker Hub. It is unset by default and then changes nothing. The value must be a bare host name, optionally with a port; `dcctl` refuses anything else, and prints the mirror it uses when the variable is set.
- **Requiring MFA or single sign-on for a tenant is all or nothing.** The change and the reload of the tenant that follows it now happen in one transaction. If the tenant cannot be read back after the write, for example because it was purged at the same moment, the change is rolled back and the request fails, instead of reporting a failure for a change that had been saved.

## Older releases {#older-releases}

When a new minor release line is added, the oldest line documented in full moves here as a short entry. Each entry links to the full notes in the documentation for that version, as they stood at its release, while the site still publishes that version; the site keeps the four most recent releases, and a link to an older version opens that release's entry on this page instead. Each entry also links to its GitHub release. Every release is listed on [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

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
