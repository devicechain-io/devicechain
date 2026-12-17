---
sidebar_position: 4
title: Releases & Upgrades
---

# Releases & Upgrades

DeviceChain ships as a set of prebuilt, versioned container images plus a Helm chart.
You do **not** need to build anything to run it — pull a released version, install the
chart, and upgrade in place with a rolling update.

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

- **[v1.17](#v1170-upgrade)**: [v1.17.0](#v1170-upgrade)
- **[v1.16](#v1160-upgrade)**: [v1.16.0](#v1160-upgrade)
- **[v1.15](#v1150-upgrade)**: [v1.15.0](#v1150-upgrade)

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

## Installing a specific version

Pin the image tag to the release you want:

`DC_ROOT_KEY` below is the instance's secret-store root key — required by every
profile, generated once with `openssl rand -base64 32`, and passed unchanged on every
install and upgrade. See
[Deploying with Helm](./kubernetes-operator.md#deploying-with-helm) for why.

Substitute a real released tag for `<version>` — the
[releases page](https://github.com/devicechain-io/devicechain/releases) lists them, and an
unreleased value fails at the pull rather than at install time.

```bash
helm install dc deploy/helm/devicechain \
  --set instance.id=devicechain \
  --set instance.config.infrastructure.secrets.rootKey="$DC_ROOT_KEY" \
  --set image.tag=<version>
```

The Helm chart itself is also published as an OCI artifact, so you can install it without a
checkout of the repository. The chart version is the release version without its leading `v`
— `--version 0.16.0` installs release `v0.16.0` — so there is no separate number to look up;
`helm show chart oci://ghcr.io/devicechain-io/charts/devicechain` prints the latest, and
`--version` refuses anything that was never published:

```bash
helm install dc oci://ghcr.io/devicechain-io/charts/devicechain \
  --version <chart-version> \
  --set instance.id=devicechain \
  --set instance.config.infrastructure.secrets.rootKey="$DC_ROOT_KEY" \
  --set image.tag=<version>
```

The chart is also listed on
[Artifact Hub](https://artifacthub.io/packages/helm/devicechain/devicechain), which
shows every published version alongside its default values and rendered templates.

### Upgrading a chart-only install {#chart-only-upgrade}

An instance installed with `helm install` rather than `dcctl bootstrap` is upgraded with
`helm upgrade`, and it keeps a trap the `dcctl` path does not have.

`dcctl upgrade` does not apply to it. That command reads an instance's declaration and its
configuration document back out of the cluster, and a chart-only install has neither.

Before running `helm upgrade`, check the PostgreSQL connection budget for the rollout.
Starting with v1.16, budget one additional connection per AI inference or outbound connector
pod per PostgreSQL shard group for usage receipts. Add these connections to the live pool
capacity of all pods that can run concurrently, including old and new pods during the
rollout. Make sure the login connection limits and the server's `max_connections` both
have room for the resulting peak before starting the upgrade.

The release name below is `dc` because that is the name the `helm install` above chose. An
instance installed by `dcctl bootstrap` carries a release named after the instance —
`devicechain` installs as `dc-devicechain` — so any `helm` command aimed at one of those
needs that name instead.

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
to satisfy four conditions, and `helm upgrade` **fails the render** rather than proceeding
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

Upgrading is **two commands** — one for the cluster, then one for each instance on it — and
the chart and services are built to roll forward one pod at a time, so an area with more than one
replica keeps serving while it rolls. Five
exceptions are documented below: the durable-ingest cutover, which is still an ordinary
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
interruption wherever a pod is replaced: an area with a single replica, and each broker server.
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

### v1.16.0 — Instance storage moves to v1 under a guarded rollout {#v1160-upgrade}

#### Before you upgrade to v1.16.0 {#v1160-before-upgrade}

- **Stop older `dcctl` processes before reclaiming the cluster lock.** An older process can resume dropping an area's database login, replace credentials created by the new holder, or overwrite alert routing. The updated CLI checks the lock before each of these writes, creates area credentials only when absent, and refuses conflicting changes to the Alertmanager Secret or an Instance's routing annotation. A request already in flight can still finish.
- If you deployed a prerelease build that supports `facets.set`, upgrade `dcctl` and complete the device-management rollout before planning or creating new facet bulk changes. Older writers can round LONG inputs, and older clients can trim facet keys before sending them. You can retry existing creates with their original tokens after the upgrade.
- **Helm writer census.** `claimReadinessCensus.enabled` defaults to `false`. If you enable it, Helm creates a dedicated ServiceAccount, `dc-<instance.id>-claim-readiness`, for user-management and grants it permission to list pods in the instance namespace. When the chart also creates the shared ServiceAccount, choose a different `serviceAccount.name`. Remove any `DC_CLAIM_READINESS_CONFIG_SECRET` entry from `functionalAreas.user-management.extraEnv` before enabling the census. Helm sets that variable to the instance config Secret name and refuses an override.
- **`dcctl upgrade` now takes the cluster lock before it writes anything, and `dcctl install` and `dcctl upgrade` stop if they lose it.** An upgrade refuses to start when it cannot take the lock, and says that nothing has been changed. If another `dcctl` run is still alive, stop that process first: a live run keeps renewing the lock and cannot be reclaimed. If a run was killed and left the lock behind, run `dcctl instances reclaim`: it asks you to type the holder back, waits one lease duration to confirm the holder is no longer renewing, then takes the lock and releases it at once. Then rerun the command that was interrupted. Both commands re-confirm they still hold the lock before each batch of cluster writes, so a run that was reclaimed by another operator stops before its next write. A write already in flight is not cancelled. A dry run takes no lock.

- **`dcctl upgrade` rechecks the install record and records the outcome.** After taking the cluster lock, the command rereads the install record. If it changed since the plan was built, the command stops. Rerun the upgrade to plan from the new record. If the run fails after marking the Instance `Upgrading`, `dcctl` attempts to record `Failed` while it still holds the lock. If the lock is lost before the final outcome can be recorded, `dcctl upgrade` exits with a nonzero status even if the rollout succeeded.
- **`helm upgrade` refuses an `instance.configMountSecret` that names a missing Secret.** When the chart can read the instance config Secret from the cluster but the copy named by `instance.configMountSecret` does not exist, the upgrade now stops with a message naming the copy, instead of rolling out pods that wait on a Secret that is not there. An offline render (`helm template`) is unchanged. Before you upgrade, either create the copy from the Secret named by `instance.existingSecret` or remove the value. The root-key check on a runtime config now also recognizes key names that match under Unicode case folding.
- **The `instance.configMountSecret` copy is checked like the instance config Secret.** When `instance.configMountSecret` names a copy of the instance config Secret, `helm upgrade` now refuses the copy unless its `instance-runtime` entry omits the root key and its `instance` entry holds the deployed root key, which are the checks the canonical Secret already gets. Before you upgrade, make sure the copy holds the same two entries as the Secret named by `instance.existingSecret`.
- **Multi-platform release images.** For releases with a schema 2 manifest, `dcctl` pins published images to their multi-platform index digests. The v1.18 bridge check requires those pins and accepts either the index digest or the child digest for the node's platform. A flagless upgrade keeps the pins of the release the instance is declared at, even when a newer `dcctl` runs it, so an instance can be repaired on its pinned release after the shared operator has moved on. An upgrade stops instead of replacing pins with tags: when the instance's release pins another release (an upgrade that did not finish, including one left as a failed Helm revision), or when its broker is pinned and the instance's release is missing, or when the broker still runs another release's digest (after an upgrade with `--skip-infrastructure`). To stay on the declared release, use its `dcctl`. To move, use the target release's `dcctl` and pass that release as `--version`; `--version` must match the `dcctl` running it.
- **`dcctl destroy` now requires the cluster lock.** If the cluster is unreachable or another operation holds the lock, deletion stops. Restore access or wait for the operation to finish, then rerun `dcctl destroy`. Before reclaiming an abandoned lock, stop all older `dcctl` processes that could still write to the cluster.
- **The operator uses the v1 Instance API.** For a `dcctl`-managed upgrade, run this release's `dcctl install` before upgrading instances. The operator now watches Instances and writes their status through `core.devicechain.io/v1`. Both API versions remain served; the same `dcctl install` switches new Instance writes to `v1` storage.
- **Concurrent Instance edits during an upgrade.** On a conflict, `dcctl upgrade` retries its write using a fresh Instance declaration, preserving unrelated edits. If conflicts persist, the Instance is deleted or replaced, or its image source, profile or extra areas change, the command stops. Rerun the upgrade to start with a fresh read.
- **`dcctl install` switches new Instance writes to `v1` storage.** The Instance CRD still serves both `v1` and `v1beta1` with identical schemas, so operators and executors from the previous release keep working through `v1beta1` while the rollout overlaps. Existing Instances are not rewritten; each is stored as `v1` the next time it is written, and Kubernetes keeps `v1beta1` in the CRD's `status.storedVersions` on upgraded clusters.
- **`dcctl install` on an existing cluster and `dcctl upgrade` check the live Instance CRD after they take the cluster lock and before they apply the release.** They refuse, with the fix in the message, when the CRD is missing, not established, being deleted, not using `None` conversion, or not serving exactly `v1` and `v1beta1`; when it does not have exactly one storage version; or when `status.storedVersions` does not match that storage version (`v1beta1`, optionally with `v1`, for `v1beta1` storage; `v1`, optionally with `v1beta1`, for `v1` storage). Neither command asks for the storage rewrite's permissions: neither writes the CRD's status, an upgrade writes no storage checkpoint, and the only one an install writes is the record that a CRD it created on a new cluster stores `v1` from the start. An install also refuses, before it applies anything, when the Instance CRD it checked was deleted or replaced while it prepared. A dry-run upgrade checks the CRD without taking the cluster lock, an upgrade that enables or disables an area does not check it, and an install with no completed install record accepts a missing CRD.
- **Record a verified control-plane snapshot before you run `dcctl install`.** When `dcctl install` finds an existing Instance CRD that still uses `v1beta1` storage, it refuses to switch storage to `v1` until a verified snapshot receipt exists. A fresh install, a dry run, and a reinstall over a CRD that already stores `v1` do not need one. Have the snapshot owner verify that the cluster's control plane can be restored from an off-cluster snapshot, then create the ConfigMap `dc-instance-storage-snapshot` in the operator namespace, normally `dc-k8s-system`. Set `snapshotRef` to the recovery artifact's identifier, `restoreVerified` to the string `true`, and `crdUID` to the output of `kubectl get crd instances.core.devicechain.io -o jsonpath='{.metadata.uid}'`.
- **`dcctl upgrade` checks for MQTT 5 Preview state even when the Preview is off.** Before applying changes, it checks the Preview login Secrets, broker configuration and Helm release history. It checks Jobs, Deployments and Pods when neither Helm nor the broker shows activation. If a required read fails, the upgrade stops with a message ending in "Nothing has been changed". Restore access or repair the named object, then retry.
- **Single sign-on account linking.** If you still have an account-linking URL started before v1.15, start the link again in the browser that will complete it. Links started on v1.15 can finish during the v1.16 rollout in that same browser within the usual ten-minute window.
- **Single sign-on code redemption.** A sign-in code is rejected if it carries only one of its two bindings, the account link and the session epoch. Before issuing a token, user-management checks the current identity and its system roles. A removed system role is omitted from the new token, and an identity that now holds a system role cannot redeem a code through a tenant SSO connection.
- **Concurrent edits to an Instance can require a fresh upgrade plan.** If the declaration's image registry, tag, profile, or extra functional areas change while `dcctl upgrade`, `dcctl enable-area`, or `dcctl disable-area` is preparing its update, the command stops before applying the plan. Review the concurrent edit and rerun the command so it checks and applies the updated declaration.
- **`dcctl upgrade` refuses a Helm release left pending, before it changes anything.** If an earlier run stopped while Helm was applying the instance's release (`pending-upgrade`, `pending-install` or `pending-rollback`), the upgrade now refuses at the start. Previously Helm refused only at the release submit, after the upgrade had already rewritten credentials and infrastructure. The refusal suggests `helm rollback`, which is right only in some cases. First make sure no other `dcctl` run is applying the release. Then read `helm history <release> -n <namespace>`. If an earlier revision of the same DeviceChain release as the instance's declaration is there, roll back to it with `helm rollback <release> <revision> -n <namespace>` and rerun the upgrade. Never roll back to a revision of an earlier DeviceChain release: there is no downgrade. If there is no such revision, for example a `pending-install` at revision 1, do not roll back; follow [disaster recovery](./disaster-recovery.md). **From v1.17 this advice is superseded:** do not roll back, at any version; recover forward as described under [Before you upgrade to v1.17.0](#v1170-before-upgrade).
- **Concurrent changes to upgrade settings require a fresh plan.** If the values overlay, shard groups, development egress allowance, front-end choice or envelope record changed after planning, `dcctl upgrade` stops before applying the plan and asks you to rerun it.
- **The cluster lock is checked at more points during an upgrade.** It is checked before the Helm release is submitted, before each retry of a declaration annotation write, and once the database admission lock is acquired.
- **`dcctl instances reclaim` takes the lock only from the holder you confirmed.** If the lock changed hands after you typed the holder back, the reclaim refuses and asks you to run it again. If the reclaimed lock cannot be released afterwards, the command now reports an error instead of printing that the lock is free.
- **PostgreSQL connections for usage receipts.** For AI inference and outbound connectors, `dcctl` now budgets one extra PostgreSQL connection per pod for usage receipts, including rollout surge. Each pod opens its receipt connection lazily, once per PostgreSQL shard group it writes receipts to, against that group's database login, so a sharded deployment needs one per group. If the managed upgrade precheck reports insufficient capacity, increase the cluster's connection budget with `dcctl install <provider> --max-connections <count>`, against the same cluster, before retrying the upgrade. For a chart-only install, check headroom under both the database login limits and the server's `max_connections` before `helm upgrade`. See [upgrading a chart-only install](#chart-only-upgrade) for what to count.
- **Rolling upgrade of device state and notification policies.** Upgrade in place from v1.15 using the normal rolling procedure. The migrations install two-way synchronization and copy existing inactivity alarm timestamps and notification policy device-type tokens into replacement columns. The device-state backfill takes locks in v1.15 writer order and retries lock conflicts for up to 12 passes, with five seconds between passes. If contention persists, let the active writes finish and retry the upgrade. Device state also installs trigger guards that skip synchronization on updates when both timestamps stay the same. During the rollout, both versions see committed writes and clears. The deprecated `DeviceState.inactivityAlarmTime` and `NotificationPolicy.deviceTypeToken` fields and the `deviceTypeToken` policy search filter retain their behavior. The policy schema now describes the stored values the field can return. `DeviceState.inactivityTimeout` still returns 600 seconds. Leave the legacy columns and synchronization triggers in place.
- **Fleet operation reads during the rollout.** The device-management migration adds nullable Fleet snapshot-planning columns. A v1.15 device-management pod can return `cached plan must not change result type` when a database connection first reuses a Fleet operation read prepared before the migration. Retry the read or send it to an upgraded replica. The same migration then adds Fleet counters, an index and a backfill. While those steps run, Fleet reads continue but bulk-operation writes wait, so on a busy installation schedule the upgrade for a period of low bulk-operation activity.
- **Prepare an existing installation for a future v2.0 upgrade.** Before running the v2.0 `dcctl install` on the cluster, complete the approved v1.18 rollout for every v1.x Instance. The first `dcctl upgrade` to v2.0 checks that the target Instance has completed the approved v1.18 rollout, including Pods still terminating. Both commands require the Instance CRD to store `v1` and report `status.storedVersions: [v1]`, with a completed rewrite record or a valid record that the CRD was created with `v1` storage. If the cluster previously stored `v1beta1`, run `dcctl instances rewrite-storage --kube-context <context>` before upgrading. The checks run during dry runs and repeat under the cluster lock on live runs. `--allow-skipped-minor` cannot bypass them. An upgrade retry with a matching entry record rechecks storage proof and accepts Pods running either the approved v1.18 image or the target image.
- **Outbound connectors.** Wait until all outbound connector pods have upgraded before changing destinations. Older pods can still send a credential to the wrong destination. After the upgrade, publish destination changes promptly. While a draft and its published version have different credential destinations, delivery retries and may reach the dead-letter queue. Old pods running during the rollout can leave a credential that does not match its destination. If a connector was edited while the rollout was in progress, save it again once the upgrade has finished.
- **Held notifications can arrive during the upgrade.** If you set `escalationSweepSeconds` to a negative value, upgraded pods check once a minute for notifications held during quiet hours or suppression windows and for pending alarm clear notifications. They can send eligible notifications queued before the upgrade. Timed escalations stay off.
- **Re-check membership edits made while the upgrade was rolling out.** While older and upgraded user-management pods run side by side, an operator's edit and a tenant administrator's edit of the same membership are not serialized with each other in either direction:
  - An operator narrows a member's scope on an older pod while the tenant's administrator saves that member's previous, wider scope again on an upgraded pod. The wider scope can stay in place.
  - An operator edits or removes a membership on an upgraded pod while the tenant's administrator changes it on an older pod. The operator's edit can be judged against the membership as it was before the administrator's change.

  Once every pod runs the new release, both kinds of edit are serialized, and an operator's edit is judged against the membership it actually changes. If you changed a member's scope or roles while the upgrade was rolling out, confirm them after the upgrade completes.
- **Tenant purges during the upgrade from v1.15.** A tenant purge that runs while instances are moving from v1.15 to v1.16 can fail once with a database deadlock error. The purge either completes or changes nothing, and the purge reconciler retries it automatically, so no action is needed. To avoid the error entirely, wait until the rollout has finished before starting tenant purges.
- **Cross-tenant event envelopes are reported without their contents once every event-management pod is upgraded.** An event envelope whose tenant does not match its subject is refused for storage and reported on the failed-events list of the subject's tenant. Upgraded pods now report the refusal with no payload and with an error that names neither tenant. Pods still on the previous release keep the envelope's contents in the report until the rollout completes. Such an envelope should never occur. If your logs show an envelope refused for a tenant mismatch during the upgrade, review that tenant's failed events from the rollout window.

#### What is new in v1.16.0 {#v1160-whats-new}

- **Agent proposals.** Each `agentProposals` response now reads the total and the page from the same snapshot, even when another proposal arrives during the query. During a rolling upgrade, older pods can still return a page that disagrees with its total.
- **Bulk facet changes reject invalid inputs before creating an operation.** Pass facet keys without leading or trailing whitespace and write large LONG values as plain signed 64-bit integers. Keys or values containing a literal NUL are refused. A facet change does not count against the evidence-open line limits, because the server settles each line as it writes it. When a target uses the facet in its active device configuration, admission also checks the resulting configuration for type compatibility and size, including the finite double-precision range for JSON numbers. An attribute-only JSON facet retains its original text. During a rolling upgrade, `dcctl bulk-change status` reports the server-applied count when available and flags facet evidence counts that require an upgraded endpoint.
- **Bulk changes can set a device facet.** Use `facets.set` to set one declared shared facet on an explicit list of devices. An identical value is skipped. A committed write records `SERVER_APPLIED` immediately. The bulk change requires writer enforcement and a verified zero orphan count. During a rolling upgrade, use upgraded endpoints to inspect facet progress.
- **Bulk change readiness.** `bulkChangeReadiness` reports the answering service’s driver protocol and whether each known kind is available for an explicit device list. The executable kinds are `config.set` and `facets.set`.
- **Snapshot bulk change discovery.** `bulkChangeSnapshotCapabilities` reports the answering service's snapshot planning protocol, supported kinds, and effective limits. Starting a snapshot bulk change remains unavailable.
- **Removing a password now requires a usable single sign-on connection.** Updated pods refuse `clearPassword` when the identity's only eligible SSO connection is disabled or lacks an approved discovery document. During a rolling upgrade, older pods can still clear the password if that connection is enabled but lacks approval, leaving the identity without a way to sign in. Verify that the linked connection can start a sign-in before clearing the password during the rollout.
- **Combined member-access reductions follow the scope-only rule.** When the role set stays the same, `setMemberAccess` can keep or narrow the member's scope under the same rules as `setMemberScope`. Changing the role set still requires permission to assign the requested roles. Widening the scope while retaining a delegated alarm acknowledgement grant still requires `alarm:write` and `role:write`.
- **Second-factor re-authentication metric.** A re-authentication stopped because the sign-in ended before its code was checked is now counted in `credential_checks_total` with the outcome `error`. It was previously counted as `success`.
- More of dcctl's writes now stop when another operator takes over the cluster lock. This covers the database drop in `dcctl destroy`, the rollout fence's database setup, and a bootstrap that waited for another instance's admission to the shared database. A takeover during a failed upgrade's final stamp is now reported alongside the rollout error. A routine operator status update between reading the instance and recording the outcome no longer leaves a successful upgrade marked as upgrading: the outcome is read again and recorded. When a credentials Secret could not be removed because it changed, the warning now gives only the dcctl command to run again, never a delete by name.
- **Safer cluster lock takeovers.** `dcctl install` and `dcctl upgrade` recheck the cluster lock when retrying database setup and before each alert-routing publication. Cleanup checks the identity and revision of the objects it removes, and upgrade finalization preserves a concurrent teardown. Saved-plan cleanup failures now produce a warning while preserving the upgrade result.
- **Command dispatch receipts.** Command delivery retries audit writes that encounter a tenant's journal capacity lock. Each retry group has its own deadline, and due retries get a turn even when dispatch traffic is continuous. Each process holds up to 64 pending retry groups. An audit record beyond that limit is not retried and is counted under `queue_full`; the command itself is unaffected.
- **Control journal capacity.** Only new journal rows consume additional capacity. Rows that repeat an existing receipt key consume no extra capacity. The journal can make one final write attempt in a short grace window after the capacity-lock retry deadline.
- **Event access after a device leaves a customer or group.** New events use current customer assignments and access-group memberships for live and historical visibility. Once all device-management pods from the previous release have stopped, removing an assignment or membership takes effect on the next event resolved after the change. An event already being resolved when the change commits, whose device lookup ran before it, can still carry the earlier access. The existing device lookup checks the cached access data, so warm events still need zero additional database queries. Previously recorded events keep their original access.
- **`dcctl` help.** `dcctl --help` now explains how scripts should match HTTP status or GraphQL error codes. The upgrade help explains chart-only upgrades and MQTT 5 Preview preflight. The usage export help explains why exports are refused while a tenant is being purged.
- Device management is now connected to user management's authority check for delegated alarm acknowledgements. Each proposal is checked with the proposer's own sign-in, and is refused whenever user management does not confirm live authority. User management also adds the Preview queries `delegatedAlarmAckProposalAuthority` and `delegatedAlarmAckReviewAuthority`: the first checks a proposer's live membership for a customer, and the second checks a reviewer's own sign-in, current second factor and both live memberships. This is groundwork only: no served API submits these proposals yet, and the check stays off by default in user management. A proposal, once it can be made, records a receipt and does not change any alarm.
- **A narrower hint when approving an executor release.** `dcctl` suggests running this release's `dcctl install` when Kubernetes returns a BadRequest with the diagnostic `unknown field "spec.approvedReleases"`.
- **Executor decisions use live Kubernetes reads.** When an operation needs the target `Instance`, the executor reads it directly from the API server. Before recording a decision, the executor also checks the live `InstanceOperation`. If the live operation already has a terminal outcome, the executor leaves its status as recorded and records no additional decision in `dc_executor_decisions_total`.
- **FleetManager (Preview): an opt-in observer in the operator.** The operator binary gains a `--fleet-manager` mode and a cluster-scoped `FleetManager` kind in `core.devicechain.io/v1alpha1`. In this mode the operator only watches `FleetManager` resources and logs each one it observes; it acts on nothing. The mode cannot be combined with `--executor`. The default operator manifests install neither the CRD nor the mode, so an instance you install or upgrade is unaffected unless you deploy them yourself.
- **Release build toolchain.** The release builds use Go 1.27.5 and `golang.org/x/net` v0.64.0.
- **MFA changes and invitation redemption.** Before starting MFA enrollment, replacing recovery codes, or disabling MFA, user-management rechecks the identity and refuses the change if the identity no longer exists, is disabled, or its session epoch has changed. Invitation redemptions, system-role grants, and membership additions by an operator now check the current identity under the same lock before writing. If a concurrent redemption sets the account's password first, an operator's role grant or membership addition is refused. Concurrent requests also resolve cleanly in more cases: removing a password and unlinking a sign-in connection are checked one after the other, so they cannot both succeed and leave the account with no way to sign in; removing a member and that member accepting an invitation no longer conflict; two tenants inviting each other's members at the same time both succeed; and an invitation redemption no longer replaces a password another request has just set.
- **`dcctl install` writes the Instance CRD only as it checked it.** The operator apply now writes the Instance CRD only if it has the same UID and `resourceVersion` as the storage recheck. When the check found no CRD, the apply only creates one. If the CRD was replaced or edited after the check, or one was created in the meantime, the install stops before applying anything else and asks you to rerun it, which checks the CRD again. The install also confirms that it still holds the cluster lease before each object of the operator apply, not only once before it starts.
- **`dcctl instances rewrite-storage --kube-context <context>` finishes the Instance storage move.** After `dcctl install` has switched new Instance writes to `v1`, the command rewrites every Instance stored before the switch through the `v1` endpoint, checks a fresh listing of all Instances, and only then removes `v1beta1` from the Instance CRD's `status.storedVersions`. It needs the same verified `dc-instance-storage-snapshot` receipt the install required, holds the cluster lock while it runs, and waits a minute after it first sees `v1` storage before rewriting, to give every API server time to pick up the switch; Kubernetes reports no per-server storage version, so this wait is a margin, not a proof. A change to the CRD's generation between runs restarts the wait. Rerun it to resume an interrupted rewrite, including one stopped after `v1beta1` was retired. A CRD that `dcctl install` created on a new cluster stores `v1` from the start and is recorded as needing no rewrite. Both Instance API versions stay served. While `v1beta1` remains in `status.storedVersions`, the command checks the permissions needed for the rewrite before migration writes, including Instance updates, access to the checkpoint ConfigMap and CRD status updates. The cluster lock page lists these permissions.
- **MQTT 5 Preview.** The listener refuses to start if the broker denies either the session kick or the listener’s control subscription. A later denial closes active connections and keeps the listener unready. Restore both permissions and restart the listener. Preview remains off by default.
- **User-management's `tenantGovernance` adds an `incarnation` field.** It is the tenant's creation time, so it changes when a tenant token is reused. Device-management reads it to tag MQTT 5 Preview sessions that may later be offered QoS 1 uplinks. QoS 1 stays off in every shipped profile. While user-management pods from the previous release are still running, the field may be missing; affected devices connect with QoS 0 only. The same holds whenever user management cannot give a complete answer: the session is admitted at QoS 0, without the tag, subject to the usual authentication checks. A tenant that user management confirms does not exist, or has been deleted, is refused.
- **MQTT 5 Preview process configuration.** The `dc-mqtt5-frontend` listener reads `DC_MQTT5_PREVIEW_GENERATION` and `DC_MQTT5_LISTENER_PASSWORD` for QoS 1. The event-sources handoff reads the same generation and its own `DC_MQTT5_WORKER_PASSWORD` and `DC_MQTT5_HANDOFF_APP_PASSWORD`. If any of a process's settings is supplied, that process refuses to start unless its full set is present and the generation is a positive integer without leading zeros. Leave these settings unset to keep the listener at QoS 0 and the handoff off.
- **Rollout status for multi-platform images.** When `dcctl` pins an area image to an index, the operator now recognizes the running version whether the runtime reports the index digest or the platform manifest digest that index lists for the node's own OS and architecture. An unrelated digest, a manifest for another platform, or no runtime image ID keeps the upgrade in progress. To read each node's platform, the operator's ClusterRole gains `get` on `nodes`.
- **Device updates.** Once every update-management pod has been upgraded, a delayed assignment can no longer supersede a replacement device’s current assignment. If a database error interrupts canary dispatch, the canary stays pending for retry and later groups wait.
- **Quieter receipt-failure logs and shared event-access refills.** When a batch of usage receipts cannot be written, AI inference and outbound connectors still count every receipt that was not written in their receipt metrics, but log the warning at most once a minute per service process instead of once per failed batch. Separately, device-management now shares one database load among concurrent event-access cache refills for the same key and graph version, which reduces database load during refill bursts.
- **Release image index validation.** `dcctl` can read release manifests that verify the published image index digest and its Linux amd64 and arm64 entries without contacting the registry. Existing release manifests remain readable.
- **Failed-event replay validation.** `dcctl replay preflight` reports a blocker if a workload that needs only `instance-runtime` can read `rootKey` from the dedicated `dci-<id>-root-key` Secret through a volume or an environment variable. Replay manifest verification also rejects signed approval statements with duplicate JSON keys, including keys that match under Unicode case folding.
- **Service-token ceiling.** The ceiling now allows `event-management` to request `usage:read` in preparation for future usage reports.
- **Area token metrics.** `devicechain_usermanagement_area_mint_requests_total` now includes series with `area="fleet-manager"`. They are initialized to zero and stay at zero in an instance deployment.
- **Tenant claims readiness query (advisory).** `tenantControlAdmissionReadiness` on the admin GraphQL API, with `tenant:read`, reports per tenant the blockers that would stop claims from being enforced: old writers, missing observations, stale policy or dispatch evidence, and database guards. It is a read-only advisory. The writer census it depends on is off by default: with `claimReadinessCensus.enabled: false`, user-management has no credential to list pods, so every tenant reports `WRITER_INVENTORY_UNAVAILABLE` and `STORE_EVIDENCE_UNAVAILABLE` for device-management and command-delivery, and the query cannot identify old writers. Setting `claimReadinessCensus.enabled: true` in the Helm chart gives user-management alone a dedicated ServiceAccount that may list the pods in the instance namespace. The query probes reachable writers with short-lived credentials bound to the tenant, area and Pod, and uses at most one verified full store-evidence response per area. It also considers nonterminal Pods that reference known shared credential Secrets, regardless of their labels, and reports writers it cannot verify as blockers. No tenant reports ready in v1.16, because enforcement needs ledger support this release does not include. Do not wait for it to clear. Claims continue to run in SHADOW throughout v1.16, including when a hold would have refused a command or shared-attribute write.
- **Safer `dcctl upgrade` retries.** The upgrade publishes the broker certificate expiry only after every broker reports the expiry in the Secret. If a previous run skipped the restart and brokers still serve the old certificate, restart the broker StatefulSet and retry the upgrade. After a failed Helm release, `dcctl` confirms it still holds the cluster lease before each recovery restart of a service Deployment.
- **Usage receipt metrics.** When deployed, AI inference and outbound connectors record best-effort usage receipts in the background. Each service counts, by reason, the receipts it could not write. Receipt flushing has a bounded time budget that it shares across tenants. Receipts queued before a tenant's erasure completed are not written, and are counted under `tenant_purged`. `dcctl usage export` continues to report event usage.
- **Usage receipt queue capacity.** Inference and outbound connector pods cap each tenant at half of their pending receipt queue, and reserve the final 256 pending slots for tenants with no pending receipts, so that one tenant's backlog leaves room for others when writes fall behind. Upgraded pods count the receipts they could not write by `tenant` and `reason` in the new `ai_inference_usage_receipts_lost_by_tenant_total` and `connector_usage_receipts_lost_by_tenant_total` counters. The first 256 tenants with such receipts get their own `tenant` label; later tenants share `tenant="__overflow__"`. The reason-only counters continue to report totals across tenants.
- **Dashboard token reuse.** If a dashboard is deleted and its token reused, a pending viewer request can no longer show a historical version of the new dashboard, and a pending deletion leaves the new dashboard intact. Deletion also waits for any publication holding the dashboard lock. These protections apply to reads and deletions handled by updated pods during a rolling upgrade.
- **Event processing.** Late rule publications blocked by a tenant purge no longer reactivate detection. If a repair saves rules but cannot reload the active profile version, the next reconciliation retries installation without a restart.
- **Automation configuration counts.** Counts now continue to refresh for other tenants when an inactive tenant has many pending requests or a published intent cannot be read.
- **AI providers.** If a destination change fails because of a concurrent edit or a database write error, the provider keeps its original API key. Inference now checks the model assignment and access grants against the same database snapshot.
- **`dcctl destroy` stops if the instance changed after you confirmed.** Destroy asks for confirmation before it takes the cluster lock. If another operator destroys or rebuilds the instance in between, destroy now stops before it removes anything and asks you to run it again. A destroy that stops because another operation holds the lock no longer leaves the local marker that made `dcctl bootstrap` and `dcctl upgrade` refuse the instance.

### v1.15.0 — permission checks follow the sign-in, and the Instance API groundwork arrives as a Preview {#v1150-upgrade}

#### Before you upgrade to v1.15.0 {#v1150-before-upgrade}

- **Upgrade the cluster first, with this release's dcctl.** For a `dcctl`-managed instance, run `dcctl install` with your cluster settings using the v1.15.0 `dcctl`, then `dcctl upgrade` for each instance, as described in [rolling upgrades](#rolling-upgrades). For a chart-only install, follow [upgrading a chart-only install](#chart-only-upgrade).
- **Safer dcctl error output.** When signing in or making GraphQL requests, dcctl no longer repeats server-supplied error text, which could echo request contents such as credentials. An HTTP failure reports the endpoint and the HTTP status. A GraphQL refusal reports the error codes DeviceChain serves, with a fixed description for the ones dcctl recognises, and a generic refusal for an unknown or absent code. A script that matched a server's message in dcctl's output should match the error code or the HTTP status instead.
- **Executor (Preview): approved releases and executor protocol 2.** The in-cluster executor now refuses a Bootstrap or Upgrade request as `ReleaseNotAllowed` unless the request names its release in the new `spec.release` field and that release is approved on the enrollment. `dcctl executor releases allow` approves the release of the `dcctl` you run it with. It records the digests of the release's chart and images under the new `spec.approvedReleases` field of `ExecutorEnrollment/cluster`. An approval cannot be edited or removed. A released `dcctl` now reports the digest of its release's artifact list on a new `manifest:` line of `dcctl version`. This release's `dcctl executor enroll` declares executor protocol 2, so enroll this release's executor image with it: an executor image from an earlier release reports the enrollment `ProtocolUnsupported` and decides no requests. An enrollment's protocol never goes down, and an approval needs protocol 2, so the cluster refuses a previous release's `dcctl executor enroll`. That command normally stops before changing anything, because the cluster's operator is not the one it expects; where the operator carries no identity, it can point the executor at its own image before the cluster refuses the enrollment, and running this release's `dcctl executor enroll` again puts it back. The executor still executes no operations in this Preview.
- **An instance that uses `instance.existingSecret`: `dcctl upgrade` does not stage a mount copy of the configuration Secret for you.** This release adds the optional chart value `instance.configMountSecret` (see below), but `dcctl upgrade` only reads the external `dci-<id>-config` Secret, refusing it if the `instance` entry cannot be parsed or the `instance-runtime` entry is invalid; it does not create a versioned mount copy of it, and it never sets that value. Keep the Secret current as before: it needs the `instance` and `instance-runtime` entries, and `instance.existingSecretChecksum` must be the sha256 of `instance-runtime`, as 64 lowercase hex characters. Leave `instance.configMountSecret` empty unless you have created a copy yourself.
- **Before setting `spec.recovery`.** Install the updated Instance CRD and use the `dcctl` version from this release. The previous release of `dcctl` refuses to write declarations containing the recovery field, including writes made during bootstrap and upgrade, to preserve the policy.

- **Device state and notification policies during the rollout.** A device-state or notification-management replica from v1.14 can report `cached plan must not change result type` on a read of device state or notification policies that reuses a statement prepared before the migration; each such statement fails once on each database connection and is then prepared again. Retry the request or send it to an upgraded replica.
- **Prepare for the v2.0 upgrade.** If ingress-nginx serves your instance, follow the [Gateway cutover guide](./ingress-cutover.md) and verify the existing hosts through the Gateway before removing the controller. If a client credentials request sends `resource`, update the client to send an explicit `scope` granting the permissions it uses. For backups, move credentials out of `endpointUrl` into the provider's separate credential settings and use an endpoint URL without userinfo, query or fragment. Test backup and restore with the updated settings before upgrading to v2.0.
- **A first install with more than one device-management replica no longer hangs at startup.** In v1.14 and earlier, two service pods starting together could each wait for the other forever: one pod holds the schema migration lock and builds an index without blocking writes, which waits for every older open statement in the database, including the other pod's wait for that same lock. The pods then restarted on their startup probe again and again, and a fresh high-availability install of v1.14 could show device-management pods crash-looping. A pod now waits for the migration lock by retrying without holding a statement open, so the index build waits on it for no longer than one short lock attempt. A pod of this release that holds the lock also cancels a pod of an earlier release that is holding up an index build that way; that older pod restarts, possibly more than once while the builds run, and starts normally once the migration is done. A pod of this release that is still waiting for the lock does the same. Cancelling another session depends on the permissions of the database role the service connects as: PostgreSQL lets a superuser cancel any session, and any other role only sessions of non-superuser roles it is a member of (or through the `pg_signal_backend` role). Where the role lacks that permission, the pod logs that it could not cancel the waiter and carries on, and an upgrade started while two v1.14 pods are stuck this way does not clear by itself: use the one-replica workaround below. If the database session holding the migration lock ends while the migration runs, for example on a database failover, the pod now cancels the migration within a few seconds, fails its start and retries, rather than carrying on beside the pod that takes the lock next. **On v1.14**, if device-management pods crash-loop on a first install, scale device-management to 1 replica until its migration completes and the pod is ready, then scale it back up.
- **MQTT 5 Preview broker login hashes must use a bcrypt cost of 04 through 31.** The MQTT 5 listener is Preview code that this release does not deploy, and the chart value `brokerAdmin.mqtt5Preview`, which only sets up broker topology, is off by default; an install or upgrade that leaves it off is not affected. Devices keep using the platform broker endpoint. If you set the OpenTofu input `nats_mqtt5_preview` yourself, the run stops if one of its login hashes uses a cost outside this range. Hashes generated by dcctl already meet this requirement. If you supplied a hash with an unsupported cost, re-hash the existing login password at a cost from 04 to 31 before setting that input again. Replacing only the hash with one for a different password locks out the pods that still hold the current password.
- **Malformed broker login hashes are refused at install or upgrade.** The per-area broker login hashes are now checked as complete bcrypt hashes (`$2a$`, `$2b$` or `$2y$`, a cost from 04 to 31 and 53 further characters) instead of by their `$2` prefix alone, because the broker cannot authenticate a login whose stored hash is not a usable bcrypt hash. Hashes written by `dcctl` already pass, so a valid instance needs no action; a hand-supplied `nats_login_password_bcrypts` value that is not a complete bcrypt hash now stops the run with a validation error. Replace it with the output of `dcctl`.
- **Two environment variable names are now set only by the chart.** A functional area's `extraEnv` may no longer set `DC_POD_UID`, in any area, or `DC_REPLAY_WRITER_ROLLOUT`, in `event-management`. The chart sets both itself, from the pod's own UID and from the Deployment's update strategy, and a later entry with the same name would replace them. A release that sets either one fails to render and names the entry: remove it before upgrading. No earlier release set `DC_POD_UID`, so `dcctl upgrade` drops an entry with that name from the `lwm2m-ingest` and `sparkplug-ingest` values it carries forward, and prints the entry it dropped. It refuses instead, before changing anything, when an LwM2M identity's `pskEnv`, a Sparkplug source's `passwordEnv` or another `extraEnv` entry (through `$(DC_POD_UID)`) reads `DC_POD_UID`, because the identity or source would then receive the pod's UID instead of its credential. A `--sparkplug-source` file whose `broker.passwordSecretRef` reads the instance root key (the root key Secret, or the `instance` entry of the instance config Secret or of a Secret named like one of its copies) is also refused before anything changes, including under `--dry-run`: point it at the Secret that holds the broker password. To upgrade, supply the identities again with `--lwm2m-identities` or the sources with `--sparkplug-source`, or withdraw them with `--withdraw-lwm2m-identities` or `--withdraw-sparkplug-sources`. An `extraSecrets` entry named like a versioned mount copy (`dci-<id>-config-mount-` followed by 16 lowercase hex characters) is still accepted, unless the Secret by that name is a copy `dcctl` staged or the one `instance.configMountSecret` selects. An `extraEnv` reference to the `instance` entry of a Secret with such a name is refused in every render, because a render without cluster access, such as `helm template` or Argo CD, cannot tell that Secret from a staged copy, which holds the instance root key. On `dcctl upgrade`, where the reference is carried in `lwm2m-ingest` or `sparkplug-ingest`, supply the identities or sources again (or withdraw them): `dcctl` then writes that area's `extraEnv` itself.
- **An automation-review approval is now tied to the account that gave it.** When someone approves an automation review, DeviceChain records which account approved, and a protected publish checks that the same account still qualifies. The approval still counts after the approver signs out. It stops counting when that account's sessions are all ended: the email is deleted and created again, the password or second factor is set or reset, the account is disabled, or an administrator signs it out everywhere. If that happens while a review it approved is still waiting for other approvals, the person can approve it again, and the new approval replaces the earlier one. Approvals given before the upgrade are checked as they were before. During the upgrade, approving a review can be refused as unavailable until every user-management pod runs the new release; approve again once the rollout has finished. For the same reason, publishing a protected profile on an approval given under this release can be refused with `REVIEW_UNAVAILABLE` while an upgraded device-management still reaches a user-management pod of v1.14; nothing is published and the review is not consumed, so retry the publish once every user-management pod runs the new release.
- **Linking a single sign-on account is bound to the browser that started it, and an invitation password must sign in again first.** `beginSsoLink` now sets a short-lived, HttpOnly cookie on its answer, and the identity provider's return links the account only in the browser that holds that cookie: an address started in one browser and opened in another is refused with `error=link_browser_mismatch` and links nothing. Call `beginSsoLink` from the browser that will visit the address it returns; a client that calls it from somewhere else and hands the address to a browser can no longer complete a link. An account whose password was set by accepting an invitation must also give its password again to link, and a code from its authenticator, or a recovery code, when it has a second factor: `beginSsoLink` takes the new optional `password` and `mfaCode` arguments, and refuses without them with `SSO_LINK_STEP_UP_REQUIRED` or `SSO_LINK_MFA_REQUIRED` (`SSO_LINK_STEP_UP_FAILED` for a wrong password or code). The console asks for both when the server does. A browser holds one link under way at a time: starting a second replaces the first's binding, and the first then returns with `error=link_browser_mismatch`. **During the rolling upgrade:** a pod of the previous release neither binds a link nor asks for the step-up, so a link started and returned on such pods completes as it did before, for an account whose password came from an invitation too: the step-up holds once no pod of the previous release serves the API, and the browser binding up to 10 minutes after that, as below. A link started on a pod of the previous release and returned to an upgraded pod is completed without the binding, unless the account's password came from an invitation, which is refused with `error=link_step_up_required` and must be started again; this lasts up to 10 minutes after the last pod of the previous release stops. A link started on an upgraded pod and returned to a pod of the previous release links nothing: that pod does not recognize it, and the person starts the link again. The console, when its request to start a link with the password reaches a pod of the previous release, shows "The service is being upgraded. Try linking again in a moment." A link returned in the wrong browser to a pod of the previous release still uses the link up, at any address, where an upgraded pod leaves it for the right browser; the person starts the link again. The next minor release is planned to refuse any link that is not bound.
- **Single sign-on during the rolling upgrade.** A pod of the previous release shares the sign-in code store with upgraded pods but does not write or check the new link and session-epoch fields. A sign-in code written or redeemed by such a pod is therefore not tied to the exact identity link it was resolved through, and is not ended by a session revoke in the minute before it is redeemed. The window closes 60 seconds, plus 10 seconds of grace, after the last pod of the previous release stops; no code without those fields can be redeemed after that. Connection administration stays available for the whole rollout, so if you delete a connection or change its tenant list while pods of both releases run, check that connection's managed memberships once the rollout has finished and correct any that are wrong. Confirming a second-factor enrollment can also deadlock between a pod of the previous release and an upgraded pod; PostgreSQL aborts one side and the person sees a failure. Confirm again; if that fails too, confirm once the rollout has finished.

#### What is new in v1.15.0 {#v1150-whats-new}

- **Export daily tenant event usage with `dcctl usage export`.** Choose a UTC date range of up to 366 days and export CSV or JSON for every registered tenant or one exact tenant token. If a selected tenant's purge has begun, before or during the export, the export fails and writes nothing. The export includes each tenant’s current tier. A row with `complete=true` has all 24 hourly rollups finalized; an event stored after its hour was finalized is not counted, so the figure is final for the rollup but not a guarantee that every stored event is included. Export billing history before purging a tenant.
- **A bulk-change evidence download is tied to the sign-in it comes from.** Before it sends anything, the download now checks that the sign-in behind the caller's token is still open, as well as the caller's membership and grants. Once a person signs out, or their account's sessions are ended, an evidence download or export check made with a token from that sign-in is refused, even while the token has not yet expired. Signing in again restores access.
- **Executor (Preview): a Bootstrap request states what it would install.** An `InstanceOperation` for a Bootstrap now carries a closed `spec.bootstrap` block: a profile, a size and optional extra functional areas, and nothing else. Once the release check passes, the executor refuses a Bootstrap with no block or with a choice it does not know as `BootstrapInputInvalid`, refuses a block whose profile and extra areas resolve to an area that has no image in the release approved on the enrollment, as `BootstrapInputInvalid`, records the digest of the accepted choices in the new `status.inputDigest`, which is fixed together with the verdict and cannot change afterwards, and refuses a request whose optional `spec.bootstrapDigest` is the digest of other choices as `BootstrapDigestMismatch`. The block needs executor protocol 2 and cannot be changed once the request is created. The executor still executes no operations in this Preview.
- **Failed-event replay is still locked off in this release.** The release publishes the replay manifest artifacts that a later release will use to activate replay, but publishing them does not turn replay on. Replay stays unavailable: `dcctl` and the chart refuse to enable it, the services ignore the `infrastructure.messaging.failedEventReplay` setting of the instance configuration (`dcctl` refuses a value of `true` at install and upgrade, and the chart value `failedEventReplayEnabled` is reserved and must stay `false`), and the GraphQL `replayFailedEvents` mutation is refused; the `failedEventReplay` query still reads the status of existing replay jobs. Leave both settings off or unset; no action is needed. Failed-event provenance (`dcctl events failed --provenance`) is unaffected.
- **Sign-in standing for the provider (Preview).** The instance administration API adds `identitySessionStanding`, which reports whether an identity token's sign-in can still be used: it has not been signed out or expired, and the identity has not been deleted, disabled or signed out everywhere since. Only the fleet manager's own service token can call it, and only with the exact query the fleet manager is given. That token can call no other administration operation. Every other caller is refused, including a superuser.
- **A chart value for a versioned mount of an externally supplied instance configuration Secret.** The chart has a new optional value, `instance.configMountSecret`, used only beside `instance.existingSecret`. It names a versioned copy of the `dci-<id>-config` Secret, `dci-<id>-config-mount-` followed by 16 lowercase hex characters, that the pods mount instead of the original. You create the copy and set the value yourself; `dcctl upgrade` does not stage it in this release. The original Secret keeps its name, both entries and the original root key, and `dcctl` still reads it to find the instance. Left empty, nothing changes.
- **Instance API Preview.** Both Instance API versions accept optional versioned backup and escrow policy references under `spec.recovery`. The provider Preview can show inventory and review an observe-only adoption plan. It runs as the standalone `fleet-provider` command, which is not among this release's artifacts and is not yet packaged for installation; to try it, build it from the source tree and follow the README beside it. Each inventory item reports whether its readiness observation matches the current declaration and, once it has been observed, when it was observed and how old the observation is. The preview exposes no executable actions. Adoption plans resolve an Instance recorded at this release or at v1.14.0. A provider request must carry an identity token that names its sign-in (the `sid` claim) as well as the identity's incarnation; a token without a sign-in ID is refused with HTTP 401, and so is a custom verifier's actor that omits it. Every identity token user-management issues carries one, so no token it issued is newly refused. A provider grant names the identity's current incarnation as well as its sign-in name, so it stops applying to tokens issued after the identity is deleted and re-created, disabled, signed out everywhere, or has its password or second factor set or reset. A token issued before the change keeps working until it expires. Grant it again after any of these.
- **A sign-out takes effect at once on replicated messaging.** When the messaging layer runs with more than one replica, a sign-out now takes effect on the very next token refresh, tenant selection or session check, without waiting for every replica to apply it. Before, one of those checks could still be answered by a replica that had not yet applied the sign-out, so a credential of the ended sign-in could be accepted for a short time. Sign-in checks are now read from the replica that leads the sign-in store. Each check makes one small read on that replica; nothing needs to be configured.
- **A recovery code spent to re-authenticate is journalled, and a link refused in the wrong browser names its account.** A recovery code accepted when a person gives their password and a code again inside a session (to link a single sign-on account, replace their recovery codes, or remove their authenticator) now writes an `mfa_recovery_code_used` audit row labelled `reauth`, as a code spent to sign in already did (unlabelled). The `sso_refused` row written when a single sign-on link returns in a browser that did not start it now names the account the link was started for. On an upgraded pod, a link's return delivered in the wrong browser no longer uses up the link at any address, and a callback that cannot read its connection from the database answers with a 503 and leaves the sign-in or link to be retried, instead of using it up as an invalid one.
- **Relinking a single sign-on account no longer revives the sessions an unlink ended.** Removing a person's link to an identity provider has always ended the sign-ins made through it. Until now, linking the person on the same connection again, to the same external account or a different one, let a sign-in from before the unlink refresh and count as an open session again while its token had not expired. A single sign-on is now tied to the specific link it was made through, so after an unlink the person must sign in again through the new link. Sign-ins made before the upgrade are ended by a relink as well. Two other effects follow once every pod is upgraded. A single sign-on whose link is removed, or whose connection is deleted or becomes unusable, while it is updating the person's managed memberships is refused as link-required or connection-unusable; the update of the tenant it was on is rolled back, but tenants it had already updated keep theirs; the person signs in again once the connection is usable. And a sign-in that has ended can no longer confirm a second-factor enrollment; the person signs in again first.
- **Tenant event usage is read as one consistent snapshot.** The usage totals and the flag that marks a day complete are now read together, so a request that overlaps the final hourly rollup of a day can no longer show earlier totals marked complete. No setting changes and nothing needs to be done when upgrading.

## Older releases {#older-releases}

When a new minor release line is added, the oldest line documented in full moves here as a short entry. Each entry links to the full notes in the documentation for that version, as they stood at its release, while the site still publishes that version; the site keeps the four most recent releases, and a link to an older version opens that release's entry on this page instead. Each entry also links to its GitHub release. Every release is listed on [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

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
