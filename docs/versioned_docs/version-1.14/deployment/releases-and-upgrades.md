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

- **[v1.14](#v1140-upgrade)**: [v1.14.0](#v1140-upgrade)
- **[v1.13](#v1130-upgrade)**: [v1.13.0](#v1130-upgrade)
- **[v1.12](#v1120-upgrade)**: [v1.12.0](#v1120-upgrade)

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

An explicit `--version` is held to the same rule, in both directions, for `dcctl upgrade` and `dcctl install`. A release **older** than the `dcctl` running it is refused, because its chart and infrastructure configuration are its own release's and would be planned around images that have never seen them; to go back, where that release's notes allow it, use the `dcctl` of the older release. A release **newer** than the `dcctl` running it is refused as well, and installing it with this `dcctl` would not help: the install record names the `dcctl` that ran the install, not the `--version` it was given. Get the `dcctl` of the newer release, run `dcctl install` with it, then upgrade. `--version` equal to the running `dcctl`'s release, and a tag on a registry of your own (`--registry`) are unaffected. An upgrade with no `--version` is refused only when the instance is declared at a release newer than the `dcctl` running it. Neither refusal has an override.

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
  refuses `Recreate` with more than one replica.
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

### v1.14.0 — bulk-change evidence is signed for auditors, and dashboards can be shared by link {#v1140-upgrade}

#### Before you upgrade to v1.14.0 {#v1140-before-upgrade}

- **Signed bulk-change evidence needs a staging disk and an initialized issuer.** The evidence routes and a disk-backed staging volume are installed by default, but downloads are refused until the instance operator has initialized the evidence issuer, and that call is an identity-token API that `dcctl` reaches only over HTTPS. Before first use, check that the cluster can give device-management's pods the disk: the chart mounts a `320Mi` emptyDir in device-management only (the root filesystem stays read-only), and `functionalAreas.device-management.evidenceSpoolMiB` sets its size between 288 and 65,536 MiB. The 288 MiB minimum covers two 128 MiB downloads plus 32 MiB for filesystem overhead. Both `dcctl bootstrap --values` and `dcctl upgrade --values` accept this key. Then initialize the issuer, grant `device:read` and `fleet:export-evidence` to the members who need them, and give auditors the trust document and issuer ID.
- **device-management and event-management now always listen on TCP 8082.** The port serves dashboard share links and is opened whenever those services are deployed, whether share links are on or off. Their Services gain a matching `internal-share` port. With `networkPolicy.enabled`, the chart admits it only from pods in the instance namespace, but an `extraPorts` entry for TCP 8082 would open it to every source, so check for one. If you run your own network policies, a service mesh or a port inventory, allow dashboard-management to reach 8082 on both services before you enable share links; a policy that blocks it makes share links fail.
- **Share-link readers are limited to the instance namespace.** With `networkPolicy.enabled`, the
  chart now also renders a NetworkPolicy for device-management and event-management that admits
  their share-link reader port (8082) only from pods in the instance namespace, as it already does
  for user-management's internal port. Their public, operations and `extraPorts` ports stay open
  as before; a custom `extraPorts` entry for TCP 8082 admits every source on that port.
- **Turn dashboard share links on after the upgrade, for named tenants.** Share links are off by
  default. Turn them on only after the upgrade to v1.14 has finished on every pod, not in the same
  upgrade, because a v1.13 dashboard-management pod that re-saves a dashboard's audience can
  silently end its links. Then enable them for named tenants: with `dcctl`, set
  `functionalAreas.dashboard-management.shareLinks.tenants` to a YAML list of tenant tokens in a
  file passed to `dcctl upgrade --values`; with Helm directly, set the same value, or keep
  setting `DC_DASHBOARD_SHARE_LINK_TENANTS` (a comma-separated list of tenant tokens) in
  `functionalAreas.dashboard-management.extraEnv`, which takes precedence when both are set. On
  `dcctl upgrade`, `--values` replaces the overlay recorded on the instance, so include every
  existing tuning value you want to keep in the file you pass. Enabling sharing also requires
  trusted proxies and reaches device-management and event-management on TCP 8082; see the
  separate notes on both. After restoring a backup, set `DC_DASHBOARD_SHARE_LINK_EPOCH` to a new
  value (for example `2`) before reopening links, to end every link that existed in the backup.
  Set it with Helm through `functionalAreas.dashboard-management.extraEnv`; the `dcctl --values`
  overlay does not accept `extraEnv`.
- **dashboard-management now mounts the instance root key.** It derives the share-link signing key from it, so, like the other areas that use the key, its pods mount the dedicated `dci-<id>-root-key` Secret and the full `instance` document, whether share links are on or off. If you keep an inventory of the workloads that can read the root key, add dashboard-management to it. If you manage `dci-<id>-config` yourself, keep its `instance` entry, which dashboard-management now reads.
- **Public dashboard share links require trusted proxies.** When
  `DC_DASHBOARD_SHARE_LINK_TENANTS` names any tenant, dashboard-management refuses to start
  unless `infrastructure.http.trustedProxies` is set, because without it the public viewer's
  per-source request allowance on each replica is keyed on the ingress proxy's address, so every
  viewer arriving through the same proxy shares one allowance. The list must cover the ingress controller and any proxy
  in front of it that forwards the client address. `dcctl` uses an explicit `--trusted-proxies`
  first, and keeps that list on later upgrades; otherwise it sets the list from the cluster's pod
  range, and when it cannot read one it falls back to the list already recorded for the instance,
  or else needs `--trusted-proxies`. With Helm directly, set
  `instance.config.infrastructure.http.trustedProxies` to your ingress controller's CIDR ranges
  before enabling share links. Instances that do not enable share links are not affected.
- **dcctl refuses an ambiguous instance configuration document.** `dcctl bootstrap` and `dcctl upgrade` now read the instance configuration Secret's `instance` entry, and its `instance-runtime` entry when present, key by key before they change the instance's configuration, and stop when either entry repeats a key within one object, spells `infrastructure.messaging.failedEventReplay` more than one way (the services match keys without regard to case), or gives that setting a value that is not a JSON boolean. A setting of `true` is refused too: failed-event replay remains locked off in this release. `dcctl upgrade --dry-run` makes the same check. `dcctl bootstrap --dry-run` does not, because it reads an existing Secret only on a best-effort basis; a real `dcctl bootstrap` makes the check after it has taken its cluster claim and may have built local images, so a refusal there does not come at once. `dcctl backup` runs the same check; the HA helper decodes the `instance` entry directly and does not. A document dcctl wrote never has any of these; only a hand-edited or externally supplied Secret can. Remove the repeated key or the extra spelling, remove a non-boolean replay setting or set it to JSON `false`, and run the command again.

#### What is new in v1.14.0 {#v1140-whats-new}

- **`dcctl backup` rides out a consumer leader election on a clustered broker.** On a clustered broker, the broker answers a stream export by asking each of the stream's consumers for its state, and gives up after two seconds if a consumer has no reachable leader, for example while its leader is re-elected during a broker pod roll. `dcctl backup` used to fail outright with `snapshot status: 500 failed to get consumer state`. It now asks again for up to ten seconds, and only while nothing of that stream's archive has been written. The same retry covers the clustered broker's `stream assignment not present in clustered mode` refusal, which a restored stream can give for a moment before its assignment attaches. Any other refusal, or one that comes after archive bytes, still fails the backup, and a snapshot attempt already under way can run longer than ten seconds.
- **`dcctl bulk-change evidence` exports and verifies signed evidence (Preview).** `export TOKEN --out FILE --tenant TENANT` downloads one bulk change's signed evidence over HTTPS (it refuses plain HTTP; pass `--tls`, or use `--instance` to take the setting from the instance's declaration) and writes `--out` only once the file has arrived complete and names your tenant and that change. `verify FILE --trust TRUST.json --issuer ID --tenant ID [--change TOKEN]` checks a file offline, reading local files only, and prints what it verified only after every check passed. For the instance operator, `initialize` creates the evidence issuer and `trust --out FILE` writes the public trust document to hand to auditors; both sign in with an identity token, select no tenant and also require HTTPS. See [signed evidence](../guides/bulk-changes.md#signed-evidence).
- **Evidence downloads refuse a request body and check the grant again before sending.** A `GET` to `/api/device-management/bulk-change-evidence` that declares a body is refused with HTTP 400 and, over HTTP/1, the connection is closed. `dcctl` and ordinary HTTP clients send no body and are unaffected. A member who loses `device:read` or `fleet:export-evidence` while their file is being prepared now receives `forbidden` instead of the file. A malformed change token is refused before any membership check is made, and so is a download the replica can already see it would refuse as busy (one already in progress for the tenant on that replica, or two in progress there). That early look reserves nothing: a download that passes it can still be refused as busy after its membership check, if another download took the place meanwhile. Each tenant's membership checks are limited to two at a time per device-management replica. `dcctl bulk-change evidence verify` also rejects a file whose signing time is earlier than its capture time.
- **Signed bulk-change evidence can be downloaded (Preview).** A person with a whole-tenant membership who holds `device:read` and `fleet:export-evidence` can download one bulk change's evidence as a single signed file, for an auditor to verify offline. The `bulkChangeEvidenceExport(token)` query on device-management checks the caller's standing and the change's evidence state. It returns null for a token that names no bulk change in your tenant; for a change that cannot be exported, `ready` is false, `code` says why and there is no download route; otherwise it returns the download route, `/api/device-management/bulk-change-evidence?token=…`. Its `ready` flag is advisory, because the download separately checks that the issuer is initialized and that the staging disk is available and not busy. The file is captured from one consistent database view, signed and staged in full before its first byte is sent, so an interrupted download never looks complete. Agents, services and scoped members are refused, and so is a member whose grant was removed after their token was issued. `fleet:export-evidence` was reserved in the previous release and is now checked. A role holding every authority (`*`), such as the built-in tenant administrator, already has it; grant it to anyone else who needs it.
- **The instance operator owns the evidence issuer.** device-management now serves an admin API at `/api/device-management/admin/graphql`, which accepts identity tokens only. `initializeBulkChangeEvidenceIssuer` (needs `settings:write`) creates the instance's evidence issuer and signing key, and downloads are refused until it has run. `bulkChangeEvidenceTrust` (needs `settings:read`) returns the issuer ID and the public trust document a verifier checks files against. Give both to auditors through a channel of your own, and fetch the trust document again after any key change or restore. `@devicechain/client` adds `device-management/admin` to `AREAS`, and calls it with the identity token.
- **Public dashboard share links (Preview).** A tenant administrator can give anyone a
  read-only link to one published version of a dashboard, showing the device readings of one
  customer the dashboard is already shared with, without signing in. Links are created, listed and
  revoked through the GraphQL API (the console does not show them yet) and opened in a browser
  at `/dash/share.html`; see the public dashboard viewer note. A link shows only latest
  values and bounded history (the last hour, six hours or day) of the devices and measurements
  the version names explicitly, and only from about the moment the customer came to own each
  device: the cutoff is the start of the device's current ownership plus the instance's
  `maxEventFutureSkewSeconds` allowance, so a backlog uploaded after a transfer by a device whose
  clock ran ahead can still appear, and lowering that setting moves the cutoff earlier. A link
  expires after at most seven days (one day by default). It is rejected on the next request after
  it is revoked, after the dashboard is deleted or stops being shared with the customer, and after
  the person who created it loses the required authorities. Versions that use alarms, commands,
  maps, tables, groups, relationships or slots without a fixed device are refused. The GraphQL
  operations are `createDashboardShareLink`, `dashboardShareLinks`, `revokeDashboardShareLink` and
  `revokeDashboardShareLinks`; they require `dashboard:write` and `member:write` held by an
  unscoped member. The credential is returned once and stored only as a keyed digest; viewers
  call `POST /api/dashboard-management/public/graphql` with it as a bearer token. Share links are
  **off by default**; the Before you upgrade section explains how to turn them on.
- **A share link that has used up its allowance answers HTTP 429.** The public viewer endpoint
  limits each link's request allowance and the number of requests it serves at once across all
  links. A request over either limit is refused with status `429` and `request limit exceeded`,
  so a client that receives it should wait before retrying.
- **Public dashboard viewer (Preview).** Anyone holding a share link can now open a published
  dashboard in a browser without signing in. Create the link through the dashboard API, then send
  the recipient your instance's address followed by `/dash/share.html#` and the link's credential.
  The page is read-only, cannot be embedded in another site, and removes the credential from the
  address bar once it has read it, so reloading the page needs the original link. **Refresh**
  reads the latest values and checks the link again: a revoked or expired link shows as
  unavailable. A link keeps showing the version it was created for, so to stop sharing a widget
  after republishing, revoke the link.
- **device-state stops cleanly at shutdown.** When shutdown began while an inactivity sweep was still running, a sweep that was already queued could start after the shutdown signal. The inactivity monitor now checks for shutdown first and does not begin another sweep.
- **Documentation version history.** The version menu shows recent releases and Next. Links to archived versions, which are no longer in the menu, open the matching page in the latest release, or that language’s documentation home if the page has been removed.
- **MQTT capture loss alerts tolerate isolated in-bounds reads.** A settled incident that meets this test is now recorded with reason `deficit_grew` and counts toward `MqttCaptureGapUnestimated` (the reason is on the incident metric; the alert reads the aggregate counter) when the latest read and at least two-thirds of reads in a window spanning at least 10 seconds put the deficit above the recovery upper bound plus tolerance. A read back within bounds stops the incident from being confirmed at that sample, and the same incident can still qualify on a later read; a rise that drains remains covered by the estimate.
- **The pinned base image and the default in-cluster MinIO image moved to newer builds.** The base image of the DeviceChain service images (those built with `ko`; the frontend image has its own base) and the default image of the in-cluster object store used for backups are both pinned by digest, and both pins now point at newer upstream builds. The cluster's object store takes the new image when the v1.14.0 `dcctl install` applies the cluster prerequisites, which the upgrade already requires before `dcctl upgrade`; the cluster root offers no override for it.
- **A hold that expires while a command is being claimed is still recorded as a refusal.** When a matching control hold verdict expires between a device claiming a command and the claim being journaled, the `SHADOW` journal now records `WOULD_REFUSE` / `CONTROL_HOLD`.
- **A pulled command under a standing hold is recorded as a refusal even while other control evidence changes.** When a device pulled a command while a hold was in force and command delivery received newer control evidence during that claim, the dispatch was sometimes journalled `WOULD_DEFER` / `FLOOR_STALE`. It is now journalled `WOULD_REFUSE` / `CONTROL_HOLD` when the evidence command delivery already holds still proves the hold at the moment of the claim. This fallback applies only when the control evidence's revision changed during the claim; a claim without a hold, or with evidence that is out of date, is still journalled `WOULD_DEFER` / `FLOOR_STALE`, and other cases can be journalled `FLOOR_UNINITIALIZED` or `VERDICT_EXPIRED` or take the current decision. No extra evidence is read.
- **Up to two token checks per tenant at once.** Before resolving an event, device-management confirms
  that the sending device still holds its token. Each pod ran at most one such database read per
  tenant at a time, so under load a busy tenant's events queued behind that read. A pod now runs
  up to two per tenant, and its reads across all tenants are capped by its resolver count and by the
  headroom in its database connection pool. The guarantee is
  unchanged: every check is answered by a read that started after the check was made, so an event
  from a deleted or retokened device is still refused, and a read that fails or times out never
  confirms a token. There is no setting to change.

### v1.13.0 — control decisions are recorded in shadow, and intents can be followed as they change {#v1130-upgrade}

#### Before you upgrade to v1.13.0 {#v1130-before-upgrade}

- **Internal service-token mints are now enforced by default.** `functionalAreas.user-management.serviceTokenCeilingMode` now defaults to `enforce`: user-management refuses a shared-secret service-token request outside its caller's authority ceiling, with wildcard authority, or from an unknown caller, with HTTP 403 `SERVICE_TOKEN_CEILING_VIOLATION` and no token. Every DeviceChain service, v1.12 ones included, stays inside its ceiling, so a stock instance needs nothing for the upgrade. If anything else mints with the instance's shared secret (a modified service, or an area duplicated under another name), check `devicechain_usermanagement_service_token_checks_total{caller,verdict}` on v1.12 first: any increase for `over_ceiling`, `wildcard` or `unknown_caller` is a mint v1.13 refuses. To keep the v1.12 behaviour, set the value to `observe` in your values overlay. An instance that already sets the value explicitly keeps it.
  - The mode (`observe` or `enforce`) is now an operator-tunable value, so `dcctl bootstrap` and `dcctl upgrade` accept it in a `--values` overlay instead of refusing the file.
  - If a dcctl values overlay includes `functionalAreas.user-management.serviceTokenCeilingMode`, set it explicitly to `observe` or `enforce`. An empty or `null` value now stops the command before it can change the instance.
- **Shared PostgreSQL connection budget.** Allow three additional connections per instance when you upgrade with `dcctl`. The rollout fence reserves two for concurrent operator commands and one for the registrar login.
- **Adding device-state during an upgrade.** Keep `projection.deviceAffinity` set to `off` when adding device-state to an existing instance, including an `ingest-only` instance. The affinity bootstrap hook requires device-state to have been provisioned already on upgrades, so an older user-management pod can continue to purge tenants during the rollout.
- **GraphQL subscription allowances can now be set per tenant tier.** After all pods are upgraded, set a positive integer `subscriptionsPerTenant` in the tier's settings via the admin GraphQL API. The instance setting `infrastructure.graphql.maxSubscriptionsPerTenant` is deprecated and continues to supply the fallback for tiers without an allowance or when a lookup fails. The built-in fallback is 20,000. Lookup failures are logged and counted in `devicechain_graphql_subscription_allowance_failures_total`. With chart alerts enabled, `GraphQLSubscriptionAdmissionUnshared` warns when replicas admit subscriptions using local counts because the shared occupancy store is unavailable.
- **Command batches during the rollout.** During a rolling upgrade, a command-delivery replica from v1.12 can report `cached plan must not change result type` on the first command batch request that reuses a database statement prepared before the migration. Retry the batch with the same token or send it to an upgraded replica. The token preserves idempotency.
- **Known issue: sustained ingest above about 14,000 events per second per device-management deployment is not yet verified.** In v1.12.0 every ingested event was checked against the device's current token with its own database query, which held a single device-management deployment to about 14,000 events per second in our measurements. In v1.13.0 the checks that are waiting at the same moment share one read (see [What is new](#v1130-whats-new)), which removes most of that database work, but sustaining 20,000 events per second has not yet been verified on a deployment. Until it has, plan capacity for sustained rates above 14,000 events per second as you would for v1.12.0.
- **Known issue: `dcctl backup` can fail on a clustered broker while a consumer changes leader.** On a clustered broker, `dcctl backup` can fail with `snapshot status: 500 failed to get consumer state` if a consumer is changing leader at that moment, for example while a broker pod restarts. Nothing is lost; run the backup again. The next release retries this automatically.

#### What is new in v1.13.0 {#v1130-whats-new}

- **Control decisions are recorded in shadow.** Command enqueue, dispatch, campaign firing, and committed attribute writes record the control admission decision alongside the effect outcome. Recording is on by default, and every tenant remains in shadow mode, so nothing is refused. Dispatch evidence is refreshed before dispatch when available. The floor alert identifies shards with missing or stale evidence. Attribute writes record an unknown decision when freshness cannot be verified at the time of the write.
  - A placer's own batch and retry now record `WOULD_REFUSE` when their hold covers the command.
  - Platform administrators can inspect and update the instance default for control admission in the admin GraphQL API. The default is `SHADOW`. Device configuration writes and command dispatch continue while the platform records claim decisions for review. The admin GraphQL API reports an error if the instance policy contains an unsupported mode.
  - Journals retain up to seven days of records and shed new evidence at the storage limit. Each tenant on a shared database shard has its own limit of 100,000 shadow receipts. When a tenant reaches that limit, the journal checks for expired receipts in that tenant's history before deciding whether to drop new receipts.
  - Enqueue requests with a deadline keep part of that time for the enqueue itself. If the time runs out before fresh evidence can be read, the journal records `BUDGET_EXHAUSTED`. Campaign recovery preserves the decision and writer recorded when the batch was created.
  - Command delivery refreshes each queued command's dispatch verdict before it lapses, so a hold that is still in force is recorded as a refusal rather than as `WOULD_DEFER` / `VERDICT_EXPIRED`. When a verdict cannot be refreshed in time, for example with a very large backlog of queued commands or a slow device management, the dispatch is still recorded as a deferral, which is the safe outcome. For a tenant that has had a hold, each command-delivery replica reads claim evidence from device management about once a second per queued command.
- **Intent event feed (Preview).** Pull lifecycle, evaluation status, and owner-standing changes through GraphQL or the MCP `list_intent_events` tool. Use `dcctl intent status TOKEN --watch` to follow an intent. The feed offers up to seven days of replay and a 24-hour resume lease.
  - `dcctl` provisions the cursor key and replaces it after a relational database restore. Start a new feed read after a restore. To use the feed with a direct Helm installation, supply a Secret named `dci-<instance>-automation-intent-events` in the instance namespace with a randomly generated 32-byte key encoded as hex in `intent-event-keys`. Keep the Secret across upgrades.
- **Intent configuration counts (Preview).** Compare desired records with the last accepted configuration reports for a published intent's group or current profile using GraphQL, `dcctl intent counts`, or MCP. Counts expire after ten minutes. An unavailable observation can show a labelled last-good snapshot.
- **Intent plans and intent skills for assistants (Preview).** The MCP server adds `list_intent_plans`, which reads an intent's recorded shadow evaluations a page at a time, under the caller's own token with the same `intents` scope and `intent:read` permission as the other intent tools. Counts come from the desired configuration record, and a count that was not read is returned as null, never zero. Two new skills use the intent tools: `intent-shadow-review` explains what a published intent would change and what blocked it, and `draft-intent-spec` writes an intent file for a person to preview, create and publish with `dcctl intent`. Neither can change an intent.
- **Rollout fence (Preview, dormant).** Use `dcctl rollout-fence status --instance ID` to inspect protocol floors, process evidence, and blockers for each area's next level. Use `--output json` or `-o json` for machine-readable output with stable reason codes and separate messages. Status exits with 0 on success, 1 on an operational failure, and 2 on invalid arguments. No feature reads a protocol floor yet, and the command that raises a floor is hidden. Instances keep running exactly as before, and pods from the previous release run unchanged beside it: `dcctl bootstrap` and `dcctl upgrade` create the fence's logins but nothing in the instance database. The first raise creates the fence's tables and database routines, once no pod of the previous release remains. Until then, status reports the fence as not activated.
  - Status recognizes confirmed container exits after a restart within the same Pod and completed Pods left behind by any controller. It checks the replacement's own heartbeat and evaluates heartbeat freshness at the database snapshot time.
  - Status shows the pending epoch and target while a protocol floor is being raised. The hidden raise command resumes the same epoch on retry and returns exit code 6 if the database write guards have not acknowledged it.
- **Less database work for the per-event token check.** In v1.12, device-management checked on every inbound event that the device still held its token, with its own database read per event. At 20,000 events per second this check used about half of device-management's CPU and doubled the relational database's load, which capped sustained throughput at about 14,000 events per second on the reference perf shape. Every event is still checked, against a read that starts after the event arrived, but the checks that are waiting at the same moment now share one read, so under load device-management issues a fraction of the statements. A deleted device's events are refused exactly as before; nothing is cached.
- **Read device token quarantine from dcctl.** Use `dcctl device token-quarantine <token>` to read the deletion generation for `recover-token` and the earliest ordinary reuse time when known. GraphQL `TOKEN_QUARANTINED` errors also include the deletion generation when available, alongside the existing `availableAt` retry timestamp.
- **Certificate retirement survives device deletion.** A retired device certificate stays blocked for enrollment in the same tenant after the device is deleted and its token quarantine ends. Use a different certificate to enroll again.
- **Device state stores long STRING readings in a separate table.** Latest readings longer than 1,024 bytes now store their text in a separate table. This avoids rewriting PostgreSQL TOAST data on the main readings table when devices repeatedly report changing text up to the 4,096-byte limit. Repeating the same long value leaves the stored text untouched while the latest reading timestamp can advance. Text that changes on every report is still written each time, now to the separate table, so plan its storage as you did before. GraphQL, MCP, and dashboards continue to return the full text. Device-state pods running v1.12 can read the new layout during a rolling upgrade. In v1.13, queries report an error if the referenced text is missing or its digest differs from the one on the reading.
- **Cross-batch coalescing in device-state stays off by default.** `projection.coalesceWindowMillis` still defaults to `0`. In sustained-load measurements a coalescing window did not reduce database writes per event and admitted fewer events, so the default is unchanged.
- **The inactivity sweep no longer deadlocks with device-state writers.** Under heavy event load the periodic sweep that marks silent devices offline could, rarely, form a lock cycle with a batch of device-state writes, and PostgreSQL aborted one of the two after a one-second stall (`deadlock detected` in the device-state log). The sweep now takes its rows in the same order the writers do, so the cycle cannot form. Nothing to do: while older device-state pods are still running during the upgrade, their sweeps keep the old behaviour until they are replaced.
- **Device-state affinity: groundwork, off by default.** This release ships the first parts of single-writer device affinity for device-state behind `projection.deviceAffinity`, which stays `off`. With it off, nothing changes: device-state serves exactly as before, its new tables are created empty and never used, and no broker grants, logins, Secrets or bootstrap Job are added. Keep it `off` in v1.13: turning it `on` is not supported for serving. An `on` device-state pod verifies its database logins and broker feeds, then refuses to start serving, because the per-bucket writers are not in this build. Migrating an existing instance to affinity is also not available yet. What is in place for when it is on: `dcctl` (or the operator) creates the separate runtime and schema-owner database logins and Secrets, which the device-state pods do not provision themselves, and Helm runs the owner's bootstrap Job before device-state starts; the relay routes each resolved event to one of 16 bucket feeds in source order and stops a source with `ProjectionRelaySourceDataLoss` if a record disappears before it is checkpointed (only a recorded tenant erasure lets it pass the gap); tenant deletion fences and erases device-state data through the instance database login; and the JetStream capacity check counts the bucket feeds. For a broker you manage yourself, `dcctl broker permissions --instance-id <id> --device-state-affinity` prints the affinity grants, and such a broker needs a `max_payload` at least 1 KiB above the resolved-event streams' maximum message size. See [Before you upgrade](#v1130-before-upgrade) when adding device-state to an existing instance.
- **The bulk-change readiness check is several times faster on large tenants.** Before a tenant's intents may change devices in bulk, device-management checks that no device attribute is left over from a deleted device. That check now compares the tenant's attributes with the tenant's devices in a single pass instead of looking up one device per attribute row, so a tenant with 500,000 devices is answered in under a second in our measurements rather than taking several seconds and running into the readiness time limit. The upgrade adds one index on the devices table, built without blocking writes.
- **A large static group can be targeted right after it is imported.** Fleet target snapshots and the target pages of a group command read a static group's members in two simple steps (the group's member ids, then those devices) instead of one combined query. Before, a group of tens of thousands of devices imported in bulk and targeted before the database had refreshed its table statistics could get a query plan that compared every device with every member link, so the snapshot or the command never finished. The pages, their order and the cursors are unchanged.
- **Device profile capability roles (Preview).** Bind lighting capabilities to declared configuration keys and metrics in a profile draft. Publishing freezes those bindings into a version, and rollback restores the selected version's bindings. GraphQL can discover the bindings on a device's active profile version. After all device-management replicas have upgraded, enable `profileCapabilitiesEnabled` in the device-management configuration and enable the DeviceChain lighting pack in the tenant's semantic context.
- **MQTT capture accounting tracks observed leader changes, and an incident it cannot bound says so.** In fail-open mode, the capture gap around a capture leader change the sampler observes is now tracked as an incident from start to finish, and interruptions are reported, with an estimate when the checkpoints support one. An incident whose loss the estimate cannot bound ends without one and raises `MqttCaptureGapUnestimated`. The accounting measures loss only around a capture leader change: if capture stops storing with no leader change, or more than 30 seconds after one, it is not estimated. With `infrastructure.nats.mqttFailClosed` enabled, QoS 1 ingest avoids this capture gap.
  - One sampler per broker account keeps the pre-election checkpoint through failed reads and resumes an open incident after a lease handover. The existing `devicechain_eventsources_mqtt_capture_gap_estimated_total` counter still counts the conservative lower bound. Ingest uses the separate `devicechain_eventsources_mqtt_capture_gap_incident_sequences` series for the latest committed lower bound, midpoint and upper bound. `MqttCaptureAccountingUncovered` warns when event-sources is serving on a clustered broker and fail-open accounting has been uncovered for five minutes.
  - A capture leader change whose recovery never settles, which happens most often on an overloaded broker, used to end with no estimate and no alert. It now raises the new `MqttCaptureGapUnestimated` warning, is shown on the Ingest dashboard as an incident without an estimate, and exports `devicechain_eventsources_mqtt_capture_gap_unestimated_timestamp_seconds` and, when a read after the change was usable, the deficit it saw in `devicechain_eventsources_mqtt_capture_gap_unestimated_observed_sequences`. Each such incident also increments `devicechain_eventsources_mqtt_capture_gap_unestimated_total` when it is recorded, and the alert reads that counter, so an incident that ends long after it began still warns. Recovery also tolerates the capture lag wandering as much as it did before the change, so fewer incidents end that way.
  - A settled incident keeps narrowing for 30 seconds while a newly elected leader applies the writes it had in flight; `devicechain_eventsources_mqtt_capture_gap_estimated_total` and `MqttCaptureGapSuspected` now follow its final lower bound, about 30 seconds after the change.
  - A broker disconnect or a sampler handover that hides the capture leader's elections is itself treated as an incident: estimated when a checkpoint brackets it, settled at zero when the MQTT store stored nothing across it, and reported as `advisory_interrupted` otherwise. An election with no checkpoint before it on an idle broker, as in the first minutes after an upgrade, settles at zero instead of warning.
  - A settled incident whose deficit rises above its own upper bound and has not come back down 10 seconds later, because capture either stopped storing after the reads that settled it or fell more than 10 seconds behind and had not caught up, ends without an estimate with the reason `deficit_grew`, instead of being counted at its lower bound. The reported upper bound is never below a deficit the sampler has read.
  - An incident whose recovery evidence is unusable reports itself as unestimated instead of settling at zero. On an overloaded broker capture can be far behind when the checkpoint before a leader change is read, and the reads after the change then put the deficit below that checkpoint, as if capture had stored more than the MQTT store accepted. A read that puts the deficit further below the checkpoint than the capture lag had wandered before it is unusable. When every read during recovery is unusable, or one is while the estimate narrows, the incident ends without an estimate, with the reason `recovery_unusable` and no observed deficit, and fires `MqttCaptureGapUnestimated`.
  - A settled estimate still narrowing when the sampler changes hands keeps narrowing and is counted. The handover window itself is still reported as `advisory_interrupted` when it cannot be bracketed.
  - During the v1.12 to v1.13 roll, `MqttCaptureGapSuspected` fires from either the old per-pod counter increases or the committed lower bound. Scope queries to one instance namespace. Use `max(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` as a conservative gap signal during the roll. Multiple pods can report the same incident, so a mixed-version interval has no deduplicated cumulative total. For windows wholly after the roll, use `sum(increase(devicechain_eventsources_mqtt_capture_gap_estimated_total[15m]))` to include increments from successive lease holders.
- **Bursty MQTT load tests.** The simulator reports complete and broken bursts and applies `--min-offered-ratio` to the share of complete bursts as well as to overall load. It rejects invalid burst settings before provisioning devices. The optional projection ratio is unavailable when any device-state scrape target lacks two samples of either counter in the measurement window.
- **The edge agent waits up to 30 seconds for its embedded broker at start.** The agent's first stream creation on the embedded broker syncs to disk, and on a slow or busy disk, such as a slow SD card, it could outlast the previous 5-second limit and make the agent exit at boot with `bootstrap capture stream: context deadline exceeded`, then restart in a loop. The embedded broker's JetStream calls now allow 30 seconds. No configuration change is needed. A device whose disk is slower than that still fails to start, with the same error.
- **Failed-event replay stays locked off.** This release ships the groundwork for a reworked failed-event replay: a per-tenant reading budget shared by live ingest and replay, held in the event-management database, and a separately authenticated connection that ingest services use to draw on it. It is dormant. Nothing in this release can turn it on: every activation request is refused, ingest keeps its existing rate limits, and failed-event replay stays unavailable as it was in v1.12. The upgrade adds empty event-management tables for the budget; no configuration change is needed.
  - The release also carries an alert for sustained broker permission denials on the replay resolver's dedicated connection. It has nothing to report while replay is locked off.
- **`fleet:export-evidence` is reserved.** The tenant authority `fleet:export-evidence` is now part of the authority vocabulary, so a role can name it. It is reserved for signed bulk-change evidence export, a later Preview feature, and grants nothing in this release. It is added now so that roles naming it are accepted by every replica during the upgrade that turns the feature on.
- **Messaging stream restore: experimental, not supported in this release.** `dcctl` contains the first parts of a restore for the instance's messaging streams, held behind `DCCTL_EXPERIMENTAL_STREAM_RESTORE=1`. Without that variable nothing changes: restore does not touch streams, and the hidden `dcctl backup --checkpoint` option is refused. The experimental path is not documented as a recovery procedure, has not passed its disaster-recovery rehearsal, and still refuses to resume an instance after restoring streams because a safeguard it needs is not built yet. Do not use it on an instance you depend on. Keep restoring the database and the root-key escrow as described in the backup documentation.

### v1.12.0 — published intents run in shadow, and device-state writes are steadier under sustained load {#v1120-upgrade}

#### Before you upgrade to v1.12.0 {#v1120-before-upgrade}

- **The instance root key has a dedicated Kubernetes Secret.** `dcctl upgrade` copies the existing key into `dci-<id>-root-key` before rolling the workloads. In v1.12, areas that use the key mount both the dedicated Secret and the full `instance` document so v1.11 pods can still restart during the rollout. v1.12 binaries prefer the dedicated Secret. Areas that use shared configuration without the key mount `instance-runtime`. A later release will switch the key-using areas to the key-free document once supported upgrade baselines can read the dedicated Secret. If you manage your Secrets, put the original base64-encoded key in `dci-<id>-root-key` under `rootKey` in namespace `dci-<id>`, and set `instance.existingRootKeySecret=dci-<id>-root-key`. Keep the same key in `instance`. If you also manage `dci-<id>-config`, supply `instance-runtime` as a copy of the instance JSON with `infrastructure.secrets.rootKey` omitted and set `instance.existingSecretChecksum` to that copy's SHA-256.
- **Keep the deployed instance root key.** The chart needs a cluster connection to compare the deployed copies. Argo CD, `helm template | kubectl apply`, and client-side `--dry-run` skip that check. The chart and dcctl create the dedicated Secret as immutable, so Kubernetes rejects changes to its key even when applying an offline render. Switch from an inline key to an external root-key Secret with dcctl or cluster-connected Helm. An offline switch can drop the legacy copy needed by v1.11 pods. If Helm still manages the instance config, keep the original inline value. Keep self-managed `instance-runtime` documents free of `infrastructure.secrets.rootKey` and remove references to the dedicated key or legacy `instance` from `extraEnv` in areas that do not use the root key. Escrow verification refuses to certify recovery when the deployed copies disagree.
- **Reusing a deleted device token.** Creating or automatically registering a device with a recently deleted token can return `TOKEN_QUARANTINED`. Ordinary reuse opens when a cleanup pass removes the deletion record after verifying live retention. With strict MQTT delivery, the retention window starts after queued messages drain. For routine certificate re-enrollment, reset the certificates on the existing device. Operators with device write access can request an audited early recovery for a deleted token.
  - Early token recovery requires the deletion generation returned by `deviceTokenQuarantine`. With dcctl, supply it as `--deletion-generation`. Recovery still waits for session shutdown and any required strict MQTT drain.
  - After early token recovery, queued telemetry from the deleted device is refused and the replacement can sync its configuration on first connect. A certificate reset preserves token and password credentials and keeps retired certificates blocked when renewal is disabled.
- **Confirm the broker refuses anonymous clients before upgrading an instance that runs the automation area.** The area holds no broker login, so it relies on the broker authenticating every client, and in v1.12 intent evaluation also depends on that: a pod that cannot show the broker refuses a connection with no credential claims no intent and evaluates nothing. `dcctl bootstrap`, `dcctl upgrade` and `dcctl enable-area` already refuse to deploy automation onto a broker without authentication. Run `dcctl doctor --instance ID` first and check that `broker-anonymous` passes, then confirm after the rollout that the automation pods are Ready and check the 15-minute maximum for each pod in the instance using `max_over_time(devicechain_automation_broker_probe_total{result="open"}[15m])`. Any value above zero is the condition that fires [`AutomationBrokerAcceptedAnonymousClient`](./alert-runbook.md#automationbrokeracceptedanonymousclient). A fresh `dcctl bootstrap` with automation and a `--values` overlay or a filesystem object store now passes its early chart render, so a refusal there is a real broker-authentication problem.
- **Device-state's default projection writers drop from ten to four per replica.** An instance that never set `projection.writers` in the `device-state` configuration runs four writers per replica after the upgrade, with no other change. Before upgrading, check whether your configuration sets it: an explicit value is kept as written. If you sized the instance around ten writers, expect each replica to hold fewer database connections for the projection. After the upgrade, watch `devicechain_devicestate_state_handoff_depth` and the age of live state under your normal peak load. Raise `projection.writers` only after measuring sustained throughput and latency: in sustained-load tests, ten writers backed up waiting on the same device rows and throughput collapsed, while four kept up at 20,000 events per second across two replicas. The value must stay below `rdbConfiguration.maxOpenConnections`.
- **Remove `infrastructure.messaging.failedEventReplay` from operator-owned configuration Secrets.** Remove the key in any capitalization from both `instance` and `instance-runtime` before upgrading to v1.12. A v1.11 pod that restarts during the rollout rejects the key even when its value is false.
- **Grant `intent:read` to the roles and agents that read intents.** No built-in role carries `intent:read`, and neither does the read-only baseline every member receives; tenant administrators holding `*` already satisfy it. In v1.12 it is also required to read `Intent.status`, including in the response of an intent mutation, so a role that holds only `intent:write` can publish an intent but cannot select `status` on the result. Before or right after upgrading, add `intent:read` to the custom roles of people and tools that read intents, such as dashboards and `dcctl intent list`. For AI assistants over MCP, the intent tools need two things: the client's consent must include the new `intents` scope, which is separate from `read-only`, and the signed-in user must hold tenant-wide `intent:read`. Existing MCP clients keep their current scopes and do not gain `intents` on their own, so they must be authorized again to use these tools. The authority is already known to v1.11 user-management pods, so granting it does not have to wait for the rollout to finish.
- **How long a deleted token stays quarantined.** The wait follows the ingest streams' retention and can last up to about 21 days by default. Any retry time shown with `TOKEN_QUARANTINED` is an estimate based on cached retention. The refusal may omit that estimate.
- **Known limitation.** After explicit token recovery, an inventory report the deleted device sent before deletion can still update the new device's OTA inventory. Recover the token only after the old device has stopped reporting.
- If you use an external broker, apply the current per-area grants before upgrading device-management. Token quarantine needs permission to read the capture stream retention settings and, with strict MQTT delivery, to confirm that queued messages have drained. Without these permissions, deleted tokens remain quarantined indefinitely.

#### What is new in v1.12.0 {#v1120-whats-new}

- **Automation bootstrap.** A fresh `dcctl bootstrap` with the automation area enabled now passes the early chart render when you use a `--values` overlay or a filesystem object store.
- **Lower command enqueue latency for tenants that have never held a control claim.** Command delivery limits background refreshes and can reuse evidence for up to two seconds from the time it was requested. On expiry, an enqueue with time to spare asks device-management for current evidence. If no answer is available within that time, the evidence fields are left empty. Operators can monitor refresh attempts, outcomes, in-flight requests, and cache expiry. In v1.12, DeviceChain records control claims for observation only. Enforcement is disabled.
- **The platform board has a Database pools row.** It charts each service's connection pool: connections in use against the limit, saturation, how often and how long callers wait for a connection, and connections closed at their maximum lifetime. See [Grafana boards](./grafana-boards.md).
- **In-place device certificate renewal.** Enable renewal on a certificate provisioning profile with the Preview GraphQL mutation `setProvisioningProfileRenewal`. A device reconnects over MQTT with a later-expiring certificate that uses the same common name, public key and trust anchor. The profile can allow a renewal grace period or retire the old pin on the first successful grant. Inspect credentials and renewal history with GraphQL or `dcctl device credentials`. Revoking the original pin after a key compromise also withdraws its renewals. A later-expiring certificate can supersede a replacement that has never connected. A deleted pin can be restored only by explicit operator enrollment. During an upgrade, a staged pin is refused until a new callout confirms its admission through the broker. Early retirement disconnects sessions identified by the old credential generation. Sessions established by older callouts expire on their existing schedule.
- **Optional cross-batch coalescing for live device state.** Set `device-state`'s `projection.coalesceWindowMillis` to a positive value to fold a device's events across batches within one replica and reduce database writes. The default is `0` (disabled).
- **Device-state now defaults to four projection writers per replica, down from ten.** At sustained high event rates, more writers contended for the same rows and throughput collapsed. Instances that explicitly set `projection.writers` keep their configured value. On large instances, measure throughput and latency under sustained load before raising the setting above four.
- **Failed events now record the principal kind, target device and processing stage.** View provenance with `dcctl events failed --provenance`. Failures recorded before or during the rolling upgrade may have no provenance. Those records show `unknown`.
- **The failed-event replay Preview is planned for a later release.** This release adds groundwork only; replay is not available. Continue to list and inspect failed events with the console or `dcctl events failed`.
- **Fleet state summaries (Preview).** `fleetStateSummary` and `dcctl bulk-change state` count the
  devices of a fleet target snapshot or a device group by device type or by configuration sync:
  `IN_SYNC`, `PENDING`, `REJECTED`, `NEVER_REPORTED` or `NOT_CONFIGURED`. Configuration sync
  compares each device's report with the revision currently desired of it, so a device that
  applied an older revision counts as `PENDING`. Values beyond the bucket limit are added up in
  `otherCount` rather than dropped, and a scoped member is counted only the devices it can read.
  See [Fleet state summaries](../reference/graphql-api.md#fleet-state-summaries).
- **Instance rollout status.** Use `kubectl get dci` to see whether workloads are progressing. Missing enabled Deployments block readiness and upgrade completion. Upgrade results follow the revisions that change, including a new target that supersedes an active upgrade. Pinned areas can keep their versions and a new revision can retry a failed target. Availability drops after a completed rollout appear as degradation. A literal `mixed` image request matches only workloads all running that tag. Condition messages use generic wording for tags outside the release catalogue. Structured status still shows the observed tags.
- **The automation area evaluates published intents (Preview).** Every 15 seconds each automation pod claims the published intents that are due and evaluates each one, at most two at a time per pod. An evaluation only reads device-management (the members of the target group and what they hold, whether the intent's owner still qualifies, and whether a bulk change could start in the tenant) and records what the intent would do in the automation area's own database. No intent acts on a device in this release.
  - **A pod that does not hold the broker boundary evaluates nothing.** While it cannot show that the broker refuses an anonymous client, every pass is skipped: it claims no intent and asks device-management nothing. Evaluation resumes by itself.
  - **During an upgrade from v1.11**, the automation pods of v1.11 evaluate nothing: evaluation starts once a pod of this release is running. An intent published under v1.11 is evaluated from then on and does not need to be published again.
  - **New metrics.** `devicechain_automation_intent_evaluations_total{outcome,code}` counts every evaluation by how it ended, and `devicechain_automation_intent_reconciler_passes_total{outcome}` counts the passes (`skipped` is a pass on a pod that does not hold the boundary). `devicechain_automation_intent_seam_calls_total` now also counts the calls evaluations make, under the operations `page`, `preview`, `standing` and `readiness`. All are listed in the metrics reference under Automation.
  - **Five alerts ship when the automation area and chart alerts are enabled.** `AutomationBrokerAcceptedAnonymousClient` is critical when a nonzero anonymous-admission counter has been scraped in the last 15 minutes. `IntentReconcilerBoundaryNotHeld` tracks pods that keep skipping passes. `IntentEvaluationClaimsLost` tracks repeated losses of evaluation leases. `IntentEvaluationsStalled` tracks evaluations that fail more often than they complete. [`IntentReconcilerBacklogged`](./alert-runbook.md#intentreconcilerbacklogged) tracks a persistent backlog of overdue evaluations. The [alert runbook](./alert-runbook.md) covers all five.
  - **An automation pod that finds the broker accepting an anonymous client when it starts refuses to start**, as before, but first serves its metrics port, not ready, for 90 seconds, so the admission is scraped and `AutomationBrokerAcceptedAnonymousClient` is raised. It then logs the reason and exits. It keeps restarting while the broker admits its startup probe.
  - The automation area's database gains one column on upgrade (`intent_runtime.status_epoch`); the migration only adds it. The two tables that hold evaluations, `intent_runtime` and `intent_plans`, were added empty in v1.11 and are written from this release.
- **An intent's recorded plans and its shadow report are served (Preview).** Two queries on the automation GraphQL API read what an intent's evaluations recorded. Both need `intent:read`, write nothing and ask device-management nothing.
  - `intentPlans(token, criteria)` lists the intent's recorded plans, newest first, across its published versions: the devices in the target by outcome, the size of the bulk change the intent would have created, and the devices that joined or left the target. A plan is recorded only when an evaluation observes something different from the last one.
  - `intentShadowReport(token, from, to)` sums a window given as RFC 3339 timestamps, `from` included and `to` excluded (by default, now): the plans recorded, the bulk changes the intent would have created and the devices they would have carried, each time its status became `BLOCKED` by code, the time it held each status (the times add up to the window), each change of its owner's standing, and how long it has been in `SHADOW`. A window that does not parse or does not end after it begins is refused `INVALID_WINDOW`, and one holding more than 20,000 of the intent's recorded status and lifecycle changes is refused `WINDOW_TOO_LARGE`.
  - Every count is from the desired record: the configuration DeviceChain holds for each device, not what the device has reported. Nothing in a report was done to a device.
  - **In dcctl (Preview)**, `intent status TOKEN` shows the current evaluation status and epoch, `intent plans TOKEN --page-number N --page-size N` reads one page of recorded plans, and `intent shadow-report TOKEN --from TIME [--to TIME]` shows the report. Each supports table and JSON output.
  - **During an upgrade from v1.11**, an automation pod of v1.11 does not serve `Intent.status`, `intentPlans` or `intentShadowReport`, and answers a query naming them with an error that the field is not defined. Ask again once the upgrade has finished.
- **An intent's status is served (Preview).** `Intent.status` on the automation GraphQL API reports what a published intent would be if it acted: a state (`SATISFIED`, `CONVERGING`, `PARTIAL` or `BLOCKED`), a code that says why when there is one, whether the latest evaluation could read what it needed, whether the intent's owner still qualifies, and the evaluation it rests on (`plan`, null until one has been recorded): the number of devices in the target, how many hold the intended value, how many do not, how many cannot take it, how many a bulk change would carry, and how many joined or left the target. It needs `intent:read`. Nothing is changed on a device in this release.
  - **Every count is from the desired record:** the configuration DeviceChain holds for each device, not what the device has reported. A drifted count of 0 means the record matches the intent, not that devices applied it.
  - **`status` is null when there is nothing to report,** and null never means satisfied. An intent has no status while it is a draft, suspended or retired, and from the moment it is published, rolled back or resumed until the first evaluation after that has completed.
  - **A first evaluation that cannot read the target is reported, not hidden.** If device-management cannot be reached when an intent is first evaluated after being published, rolled back or resumed, the status is `BLOCKED` with the code `DEPENDENCY_UNAVAILABLE` and `plan` is null, because no evaluation has been recorded yet. `plan` is also null for the other statuses that are known before anything is recorded: `OBSERVATION_UNSTABLE`, `NOT_ACTIVATED`, `OWNER_NOT_QUALIFIED` and `OWNER_STANDING_UNKNOWN`.
  - **Recorded evaluations are pruned.** Once an hour each automation pod deletes an intent's recorded evaluations beyond its newest 5,000 and those older than 90 days. The evaluation an intent's status rests on is never deleted, so an intent that has not changed for longer than that keeps its status. `devicechain_automation_intent_plans_pruned_total` counts the deletions.
  - **A count is null when it was not measured.** When the target was refused, or had more devices than the intent's ceiling, no device was read: the counts by outcome are null, never 0.
  - A refused target is reported by its code alone. `effectiveIntervalSeconds` is set when a slow intent is being evaluated less often than it asked.
- **Compatibility for larger intents (Preview).** v1.12 prepares automation and device management to read larger intents. Admission stays at 10,000 devices per intent in v1.12, including after a rolling upgrade from v1.11. `automationInfo.limits.maxDevicesPerIntent` reports the admission ceiling. A later release can raise it after all automation and device-management pods can read larger intents. Once the instance stores a larger intent, run releases that can read it. `dcctl` blocks upgrades to earlier releases.
- **Read automation intents through MCP (Preview).** Assistants can list intents by lifecycle, inspect an intent and its current published version number, read its version history, and request a shadow report for a time window with `get_intent_shadow_report`. The report summarizes what the intent would have done based on the desired configuration record. Enable the automation area and authorize the MCP client for `read-only intents`. The caller needs `intent:read` permission.
- **MQTT capture gap estimate.** The Ingest dashboard shows an estimated sequence gap around capture stream leader changes in fail-open mode. `MqttCaptureGapSuspected` warns when the estimate increases.
- **Opt-in enforcement for internal service-token mints.** `functionalAreas.user-management.serviceTokenCeilingMode` defaults to `observe`, which keeps issuing tokens and counting verdicts. Before switching to `enforce`, watch `devicechain_usermanagement_service_token_checks_total{caller,verdict}` on each user-management replica during GKE traffic and the v1.11-to-v1.12 upgrade drill. Verify an increase in `within_ceiling` for every caller and investigate any `over_ceiling`, `wildcard`, or `unknown_caller` increase. Enable enforcement once that evidence confirms legitimate callers are within their ceilings and all serving mint replicas run v1.12. Enforcement rejects these non-within requests with HTTP 403 and `SERVICE_TOKEN_CEILING_VIOLATION`.
- **Shadow intent evaluation (Preview).** Reading intent status requires `intent:read`, including on mutation responses. Shadow reports count bulk changes only when the evaluation found them eligible, and show the start of retained journal coverage. During a rolling upgrade, `dcctl` asks you to retry when it reaches pods that serve intents but lack the Preview status, plans, or shadow report fields.
- **Shadow intent scheduling (Preview).** On PostgreSQL, suspended and retired intents no longer take up evaluation slots needed by shadow intents.
- **Bulk-change checks stay bounded as data grows, including on PostgreSQL 17.** Bulk changes use more targeted PostgreSQL queries for readiness, admission, and retries, reducing the work these checks do as other tenants and settled history grow.

## Older releases {#older-releases}

When a new minor release line is added, the oldest line documented in full moves here as a short entry. Each entry links to the full notes in the documentation for that version, as they stood at its release, while the site still publishes that version; the site keeps the four most recent releases, and a link to an older version opens that release's entry on this page instead. Each entry also links to its GitHub release. Every release is listed on [GitHub Releases](https://github.com/devicechain-io/devicechain/releases).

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
