---
sidebar_position: 10.5
title: Tuning an Instance
---

# Tuning an Instance {#tuning-an-instance}

:::note Sizing figures assume fail-closed off
The throughput figures in [Measured throughput](./bootstrap.md#measured-throughput) were taken with the [fail-closed MQTT acknowledgement](./observability.md#mqtt-fail-closed) off, the default. Without it, sustained MQTT overload past the capture stream's margin drops the oldest acknowledged events (an [accepted gap](../concepts/security-model.md#accepted-gaps)). If that matters to you, turn it on with `--mqtt-fail-closed` and size below its lower ceiling.
:::

You tune an instance — replica counts, CPU and memory, an area's own configuration — with a
values file. You give it to `dcctl bootstrap` or `dcctl upgrade` with `--values`, and `dcctl`
**records it on the instance**, so every later `dcctl upgrade` applies it again without being
asked. Without that record, an upgrade rebuilds the instance's settings from its declaration
and your tuning is reverted.

```yaml title="tuning.yaml"
functionalAreas:
  device-management:
    replicas: 3
    resources:
      limits:
        cpu: "3"
  event-sources:
    config:
      capture:
        publishWindow: 512
```

```bash
# At bootstrap
dcctl bootstrap local my-instance --values tuning.yaml

# On a running instance
dcctl upgrade local my-instance --values tuning.yaml

# Every later upgrade keeps applying it; nothing to repeat
dcctl upgrade local my-instance --version <new-version>
```

## Ingest metering {#ingest-metering}

To reduce shedding of a tenant's compliant traffic after a short platform stall, opt in to
lag-credited metering. The default remains `legacy`; `lagCredit` has not yet been through a
production-scale test. Add this setting to your tuning file.

```yaml title="tuning.yaml"
eventSources:
  ingestMetering: lagCredit
```

Apply it with `dcctl upgrade <provider> <instance> --values tuning.yaml`. Enable it after
upgrading event-sources to v1.4. Older releases refuse this mode.
The chart sets `EVENT_SOURCES_INGEST_METERING` on event-sources pods. This is not a key under
`instance.config` or `functionalAreas.event-sources.config`. Unknown modes are refused. To
return to the previous metering, change the value to `legacy` and apply the overlay again.
Later dcctl upgrades retain the recorded overlay.

The gate measures reader lag separately for the platform broker's capture and store streams.
Fresh gateway traffic, external MQTT and broker presence share an allowance at the pod's clock;
HTTP and inbound integrations keep their existing separate limiters. Message and decoded-reading
ceilings still apply, as do contention shedding and [per-replica limits](../concepts/governance.md#per-replica).
This does not change MQTT acknowledgement guarantees: a message shed after acknowledgement is lost.

Credit covers at most the time the tenant's burst allows (`burst / rate`), capped at five seconds.
It does not cover an arbitrarily long outage or permit a sustained rate above the ceiling.
Broker clock correction is capped at two seconds. A pod starting inside a stall before learning
the broker's clock offset can still under-credit traffic when the broker clock is ahead; keep
node clocks synchronized. Watch reader lag, append skew and shed causes in
[Ingest monitoring](./observability.md#external-mqtt-owner), and use the
[IngestShedBeyondLagCredit](./alert-runbook.md#ingestshedbeyondlagcredit) and
[IngestAppendSkewLarge](./alert-runbook.md#ingestappendskewlarge) runbooks.

## How the overlay combines with what dcctl sets {#precedence}

Three layers, each over the one before:

1. The chart's defaults.
2. The values `dcctl` computes from the instance's declaration: images, credentials, endpoints,
   the profile and areas, and the sizing a preset such as `--compact` or `--ha` implies.
3. Your overlay.

Maps merge key by key, so you set only the keys you want to change. A list or a single value
replaces what is under it. Repeat `--values` to layer several files; later files win.

The overlay is applied to the same values the chart renders the instance configuration from, so a
setting such as `shutdownDrainSeconds` reaches the configuration document as well as the pods.

## What you can set {#tunable}

The table lists common overlay settings. `dcctl` accepts some more, for example `claimReadinessCensus.enabled`, `buildingsPreview.enabled` and `usageReports`. It refuses any setting it does not accept.

| Values | What they control |
| --- | --- |
| `replicas`, `rollingUpdate`, `terminationGracePeriodSeconds`, `nodeLossTolerationSeconds`, `shutdownDrainSeconds`, `podDisruptionBudget`, `startupProbe`, `livenessProbe` | Scale and rollout for every area |
| `resources`, `useMeasuredRequests`, `goMemLimitPercent`, `gogc`, `goMemLimit` | CPU and memory, and Go's memory behaviour, for every area |
| `functionalAreas.<area>.replicas`, `.strategy`, `.resources`, `.measuredRequests`, `.goMemLimitPercent`, `.memoryLimitFloor`, `.memoryLimitFloorWithEnvelopes`, `.gogc`, `.goMemLimit`, `.avoidEventStorePrimary`, `.eventPathSpread` | The same, for one area |
| `functionalAreas.<area>.config` | That area's own configuration. An unknown key stops the service at startup |
| `functionalAreas.user-management.serviceTokenCeilingMode` | `enforce` (the default) or `observe`: whether user-management only records a shared-secret service-token request that asks for more than its caller may hold, or refuses it (the area-bound mint always refuses) (see [Production hardening](./production-hardening.md#service-token-ceiling)). user-management only |
| `functionalAreas.user-management.unscopedClientCredentials` | Bridge setting for v1.18 user-management pods. Use `enforce` to refuse requests that name a resource without a scope during the rollout. v2.0 pods always refuse such requests with `invalid_scope`. Earlier pods ignore this setting. The chart accepts `observe` and `enforce` on user-management only, at this path. |
| `functionalAreas.device-management.evidenceSpoolMiB` | Size, in MiB, of the scratch volume a signed bulk-change evidence download is staged in (288 to 65536, default 320). device-management only |
| `functionalAreas.event-management.parquetExport.enabled` | [Parquet export](./parquet-export.md) (Preview). Off by default. Enable it in a separate upgrade after every event-management pod supports it. |
| `functionalAreas.event-management.parquetExport.hosts` | Exact HTTPS hosts, optionally with ports. Supply at least one when enabled. Omit schemes, paths and wildcards. Defaults to `[]`. |
| `functionalAreas.dashboard-management.shareLinks.tenants` | The tenant tokens allowed to use public dashboard share links, as a list. Empty (the default) leaves them off. Enable them only after an upgrade to the release that brings them has finished on every pod. dashboard-management only |
| `functionalAreas.dashboard-management.shareLinks.epoch` | The key epoch of the share links, 1 to 16 characters of `0-9` and `a-z` in quotes. Empty (the default) is the same as `"1"`. A new value ends every link issued before, which is the step to take [after a restore](../user-guide/dashboards.md#public-dashboard-share-links). dashboard-management only |
| `functionalAreas.<area>.profiler.enabled`, `.blockRate`, `.mutexFraction` | The diagnostic profiling listener, off by default (see [Observability](./observability.md)). Its `address` is not tunable |
| `frontend.replicas`, `frontend.resources` | The console's pods |
| `metrics.alerts`, `metrics.grafanaDashboards` | Alerting rules and dashboards |
| `ingress.gateway.className`, `ingress.gateway.annotations`, `networkPolicy.additionalAllowedCidrs`, `serviceAccount.annotations` | How the ingress is fronted and who may reach the pods |
| `mqttExposure.loadBalancer` | The cloud settings of the MQTT load balancer, such as an internal balancer and allowed source ranges |
| `instance.config.infrastructure.nats.streamDesignRate`, `.streamRunwayMinutes`, `.streamMaxBytes`, `.streamMaxBytesCold`, `.streamMaxMsgs` | The outage runway the event streams are sized for, and their byte and message ceilings. The reservation is checked against the broker's volume before anything is written |
| `instance.config.infrastructure.nats.mqttDeviceUplinks` | Opt-in raw-payload MQTT uplinks. A choice recorded with `--mqtt-device-uplinks` takes precedence; a fresh conflicting overlay is refused. Change the recorded choice with the flag |
| `instance.config.infrastructure.tracing` | Distributed tracing (OpenTelemetry), off by default; see [Observability](./observability.md). Enable it in an upgrade of its own after the release rollout completes: pods from an earlier release refuse this key |
| `zones3dPreview.enabled` | Whether prism and corridor zones may be saved (Preview), off by default; see [Geofencing](../concepts/geofencing.md). Enable it in an upgrade of its own after every pod runs a release that has it |
| `areas3dPreview.enabled` | Whether geofences with a height range and boxes in a local frame, and gate crossing rules, may be saved (Preview), off by default; see [Geofencing](../concepts/geofencing.md#height-range). Enable it in an upgrade of its own after every pod runs v2.1 or later |
| `buildingsPreview.enabled` | Whether building models are served: floor plans, the devices placed on them and their floor pictures (Preview), off by default. It gives device-management permission to list pods in the instance namespace. device-management then uses the instance object store too, so a store on a ReadWriteOnce volume needs all of its pods on one node. Enable it in an upgrade of its own after every pod runs a release that has it |
| `buildingsPreview.v2Writes` | Whether building plans with several floors may be saved and published (Preview), off by default. It needs `buildingsPreview.enabled: true`, or the upgrade is refused. Enable it in a later upgrade of its own; see [Switching buildings on](../user-guide/buildings.md#enable) |
| `buildingsPreview.v3Writes` | Whether building plans with equipment may be saved and published (Preview), off by default. It needs `buildingsPreview.v2Writes: true`, or the upgrade is refused. Enable it in a later upgrade of its own; see [Equipment](../user-guide/buildings.md#equipment) |
| `buildingsPreview.roomFences` | Whether alarm rules may use the rooms of a building plan (Preview), off by default. It needs `buildingsPreview.v3Writes: true` and `zones3dPreview.enabled: true`, or the upgrade is refused. Enable it in a later upgrade of its own after every pod runs a release that has it; see [Alarms for a room](../user-guide/buildings.md#room-alarms) |
| `intentExecutionPreview.enabled` | Whether approved intents may change devices (Preview), off by default; the tenant administrator must allow it too, see [Let one approved intent act](../guides/intents.md#acting-intents). Enable it in an upgrade of its own after every device-management and automation pod runs v2.1 or later |
| `fleetMembershipPreview.enabled` | Whether `groups.membership` [bulk changes](../guides/bulk-changes.md) may run (Preview), off by default. Enable it in an upgrade of its own after every device-management pod runs v2.0 or later |
| `delegatedAlarmAckPreview.enabled` | Whether a customer's members may propose [alarm acknowledgements](../reference/graphql-api.md) for a second person to approve (Preview), off by default. Enable it in an upgrade of its own after every user-management and device-management pod runs v2.0 or later |
| `outcomeIntentsPreview.enabled` | Outcome intents (Preview) are off by default. Enable only after all automation and device-management pods run v2.2 or later and acting intents are on. They need the [automation area](./automation-area.md#enable), and each tenant must also [allow review](../guides/intents.md#intent-promotion-review). After you turn it off, open permits end within about five minutes. Leave it off at least that long before you turn it on again. Otherwise an outcome that was already started may continue without a new review and start. Changes already sent may still take effect. |
| `instance.config.infrastructure.messaging.envelopes.resolved`, `.inbound`, `.inboundLingerMillis` | Whether events are written as envelopes, off by default |
| `instance.config.infrastructure.tokenAudience.enforcement`, `.unscopedClientCredentials`, `.externalResources` | Token audiences are always enforced. Leave enforcement unset or set it to `enforce`; `v1.4` refuses `observe`. If you set `unscopedClientCredentials` here, use `observe`. `externalResources` lists resource servers outside the platform. The chart derives `areaBaseUrl` and `mcpResources`. |
| `instance.config.infrastructure.mcp.commandProposals` | FIXED, default off. Turns on agent command proposals (Preview). Enable it in an upgrade of its own after the release rollout completes: pods from an earlier release refuse this key. While it is off, command-delivery refuses command proposals and approvals; rejecting, reading, expiry and the kill path keep working, and MCP offers `propose_command` only while it is on. |
| `automationPackagesPreview.enabled` | Whether people may export alarm rules of a published profile as a file and apply such a file to another profile (Preview), off by default. Enable it after every pod runs a release that has it |
| `consoleAssistantPreview.enabled` | Whether tenants may turn on the read-only Console assistant (Preview), off by default. A tenant administrator turns it on for the tenant. Enable it in an upgrade of its own after every ai-inference and user-management pod runs v2.3 or later |
| `consoleAssistantProposalsPreview.enabled` | Whether a member may propose acknowledging an alarm from an answer of the assistant, for another person to approve (Preview), off by default. Keep it off until every user-management and device-management pod runs a release that has it, then enable it in an upgrade of its own. While it is off, the assistant still answers questions |
| `gatewayConfigPreview.enabled` | Whether device-management delivers a device's configuration through the gateway it is assigned to (Preview), off by default. Keep it off until every pod and every participating edge agent runs a release that has it. Enable it in an upgrade of its own, then set `childConfiguration` on the edge agents. On, it adds the `gateway-desired` stream, which reserves 128 MiB of JetStream storage on each broker server that holds a replica (16 MiB with `--compact`): the [sizing table](./observability.md) row for 10,000 events a second then needs 23Gi. Turned off again, the stream and its reservation stay |
| `liveAveragesPreview.enabled` | Whether a profile whose calculated metric averages over a time window can be published (Preview), off by default. Enable it in an upgrade of its own, after every pod runs v2.2 or later: `dcctl upgrade` refuses it while an older pod runs, or when the message broker's volume has no room for the stream it adds (up to 1 GiB). Turning it off refuses the next publish; averages that are already published keep running, and the stream and its reservation stay |
| `eventSources.ingestMetering` | Opt-in lag-credited ingest metering; see [Ingest metering](#ingest-metering). Default `legacy` |
| `eventSources.deviceHttps` | The HTTPS address for [devices with a client certificate](../guides/device-x509.md#https) (Preview): the TLS Secret that opens it, and its load balancer's annotations and allowed source ranges. Off by default |
| `brokerAdmin.allowCeilingShrink` | Lets one upgrade lower a stream ceiling below what the stream holds. Set it for that upgrade and remove it after |

`functionalAreas.event-management.replicas` is not tunable even though the rest of that area is:
`--ha` sets it, and the event store's connection reserve is sized to it.

Some values inside a tunable subtree are refused too, because they are security switches or
wiring rather than capacity:

- In an area's `config`: `deviceAuthMode` (device-management), the `auth` block
  (user-management), `resourceUrl` and `issuerUrl` (mcp), `updates.allowUnverifiedArtifacts` and
  `updates.downloadBaseURL` (update-management), `eventSources` (event-sources), `sources`
  (sparkplug-ingest), any area's `tsdbConfiguration`, and `rdbConfiguration.sqlDebug`. Keys are
  matched without regard to case, the way the services read them.
- `ingress.className`, `ingress.annotations`, `ingress.uploadMaxBodySize` and `ingress.legacy` no longer exist:
  the chart renders no Ingress objects. A value for them is refused in a run, and dropped with a warning
  when the instance recorded it earlier.

`serviceAccount.annotations` is accepted because it is where a cloud identity (workload identity,
or an IAM role for service accounts) is bound for the s3 object store. Every service pod of the
instance shares that service account, so all of them hold a role bound there: grant it no more
than the bucket needs.

Everything `dcctl` owns is refused: images and versions, credentials and the secret-store root
key, broker and database endpoints, the ingress host and TLS, the profile and the set of areas
(`dcctl enable-area` changes that), object-store settings, security contexts, and the LwM2M
settings that `dcctl` carries from one release to the next on its own. The
list is an allowlist on purpose: a value the chart gains in a later release stays refused until
it is added here, instead of becoming settable by accident.

A refusal names every offending key, and the file it came from, before anything is changed:

```text
--values tuning.yaml sets values dcctl does not let an overlay set, so nothing has been changed:
  image.tag: this is not an operator-tunable value: dcctl or the chart owns it (images, credentials, endpoints, exposure, the area set, security contexts)
```

The overlay is also checked against the chart's values schema, and rendered with the instance's
other values, before anything is applied. A value of the wrong type, a request above its limit, or
a combination the chart refuses stops the run with nothing changed.

## Sizing the event store {#event-store-sizing}

The event store is the one volume whose growth is set by traffic, so size it for these quantities.

- **Bytes per stored event.** Use **756 bytes per stored event** as the canonical sizing figure:
  the `events` and `measurements` tables together, indexes included, before compression, measured
  on Google Kubernetes Engine (GKE). It covers one event with its measurement row. GKE round 31
  measured 756 B and round 32 measured 755 B; use 756 B for planning. This excludes the
  write-ahead log (WAL), which needs separate space on the same volume.
  The event store compresses chunks older than `lifecycle.compressAfterDays` (7 by default) in
  `event-management`'s config, losslessly. Size the newest window as uncompressed data and measure
  your compression ratio before counting on savings for older data.
- **Extra measurement rows.** Each [calculated metric](../user-guide/calculated-metrics.md) that
  applies to a profile adds one measurement row per reading, not another whole event. Measure the
  incremental bytes per measurement row for your data and add that cost separately; the 756 B
  figure does not establish that increment. The tier ceiling `calculatedMetricsPerProfile` is
  8 by default and at most 32 (0 turns them off); actual cost depends on the formulas used.
- **Retention.** `lifecycle.retentionDays` is 0 by default, which keeps data forever. Set a
  retention window for indefinite operation and account separately for compressed history and
  the uncompressed window within that retention period.
  The per-minute measurement aggregates behind charts age out with it, one chunk interval
  later (rounded up to a day).

The uncompressed base data needs events per second × 756 B × 86,400 seconds × days.
At 10,000 events/s: 10,000 × 756 × 86,400 = 653,184,000,000 B, or about **653 GB/day**;
seven days is 4,572,288,000,000 B, or about **4.57 TB** (decimal units).
Add the extra measurement rows from calculated metrics and any compressed history. Leave a
quarter of the volume free for WAL, maintenance and growth; increase that allowance if your
configured WAL budget requires more space.

Event list reads stop after 60 seconds (15 seconds for a scoped caller naming an anchor); for large histories, narrow the time range or filter on a device to avoid timing out on the exact count performed for every page.

Three alerts watch the volume, in the order you want to hear them: `DatabaseVolumeFillsWithinDay`
(on course to fill within 24 hours), `DatabaseVolumeFillingFast` (within the hour) and
`DatabaseVolumeCritical` (95% full). If the database stops taking writes anyway,
`EventStoreRefusingWrites` fires and `event-management` holds the events it could not store
instead of dropping them (see [When the event store cannot take
writes](./observability.md#event-store-down)).

### Checkpoints, chunk size and compression at higher rates {#event-store-checkpoints}

Three settings decide how the event store behaves once the rate climbs past a few thousand
readings per second.

- **Checkpoints.** The first change to each page after a checkpoint writes the whole 8 KB page to
  the write-ahead log, so checkpoints that arrive too often multiply the log. The event store
  logs compressed page images (`wal_compression = lz4`) and sets `checkpoint_timeout` to 15
  minutes and `max_wal_size` to a fifth of the volume (6.4 GiB on the default 32Gi), so a store
  taking a few thousand readings per second checkpoints on the clock instead of whenever the log
  fills. Both are applied by reload, with no restart. The cost is crash recovery: after an unclean
  stop the database replays the log written since its last checkpoint, up to about 30 minutes of it, since a checkpoint is spread over most of its interval.
  Raise `timescale_max_wal_size_mib` and lower `timescale_checkpoint_timeout` together when you
  size the store for a higher rate: to keep checkpoints on the clock, `max_wal_size` wants to be
  at least three times the log written per checkpoint interval. The log lives on the data volume,
  so that figure has to fit inside it.
  **Sizing rule.** Postgres requests a checkpoint, ahead of the timer, once the log written since
  the last one reaches about `max_wal_size` / (1 + `checkpoint_completion_target`), roughly
  `max_wal_size` divided by 1.9. To keep the event store's checkpoints on the clock, set
  `max_wal_size` to at least 1.9 × `checkpoint_timeout` (900 seconds by default) × the log rate in
  bytes per second. Measure the rate on your own store (`wal_bytes` in `pg_stat_wal`, over a
  window); it depends on row width and indexes. Worked example from a GKE benchmark: with the
  13 GiB limit used in the test, the event store checkpointed on the clock at 8,000 MQTT events a second
  (9.4 MB/s of log), but at 12,000 a second (15.3 MB/s) it requested a checkpoint instead of
  waiting for the timer, because 15 MB/s writes about 7 GB in under eight minutes. MB/s here
  means 10^6 bytes a second. At 15.3 MB/s the rule gives 1.9 × 900 × 15.3 MB/s = 26.2 GB, which is
  24.4 GiB, so set about 25 GiB at 12,000 a second. Scaling the measured rate to 20,000 a second
  (about 25.5 MB/s) gives about 40.6 GiB, so about 41 GiB there; that second figure is an
  extrapolation, not a measurement. Round up in both cases and measure your own rate. The log lives
  on the data volume, so size the volume for that limit as well as for the data. The factor of three above is the margin to
  keep on top of this minimum.
  These settings tune the event store only. The relational database keeps its own defaults
  (`max_wal_size` of 1 GB and a five-minute `checkpoint_timeout`); in the same benchmark it requested
  3 to 6 checkpoints in every 7.5-minute window at 4.5 to 7 MB/s of log, which is expected there and
  is not a sign that the event store is mistuned.
  An upgrade applies this to an existing store too, at its current volume size. If that volume
  is already close to full, run `dcctl upgrade local my-instance --event-store-max-wal-mib 1024` to keep the previous 1 GiB (replace `local` and `my-instance` with your provider and instance name; OpenTofu users set `timescale_max_wal_size_mib` to 1024).
- **Chunk interval.** `lifecycle.chunkIntervalHours` is 24 by default and only affects chunks
  created after it changes. A chunk's indexes should fit in memory while it is being written, and
  the active chunks' indexes should fit in about a quarter of the database's RAM. At 1,000
  readings per second a daily chunk is tens of gigabytes and the default is right. At
  10,000 and above, use 1 to 6 hours.
- **Compress-after.** `lifecycle.compressAfterDays` is 7 by default, which keeps a week of data
  uncompressed. At 10,000 readings per second that is several terabytes of hot data. If you
  do not read raw data older than a day or two, set it to 1 and size the volume for that.

### Expanding the volume online {#event-store-expand}

On a StorageClass that allows volume expansion, raise the size on the event store's Cluster. The
database operator resizes each instance's claim in place, with no restart:

```bash
kubectl -n <instance namespace> patch cluster dc-tsdb --type merge \
  -p '{"spec":{"storage":{"size":"48Gi"}}}'
kubectl -n <instance namespace> get pvc -w
```

If the database pod was already crash-looping on a full disk,
delete that pod once its claim has grown so it restarts on the larger filesystem. The held events
and the backlog behind them are then stored, and the alerts clear as the free fraction rises. Also set `timescale_storage` to the new size in the install's OpenTofu configuration. The Cluster is applied from that value: Helm's three-way merge keeps a hand-patched size only while the configured value is unchanged, a smaller configured value makes the database operator refuse the shrink and fails a direct apply (`dcctl upgrade` itself keeps the volume's live size and never shrinks it), and a disaster-recovery rebuild comes back at the configured size. A StorageClass without expansion cannot grow a
volume: the only ways out are to shorten retention (which frees space as chunks are dropped) or to
restore into a larger cluster.

### When the resize does not reach the volumes {#event-store-expand-pvc}

The database operator applies a new `spec.storage.size` to the claims only while it reconciles the
Cluster, and an unhealthy Cluster may not. In the full-volume incident behind these notes both
standbys were crash-looping on `No space left on device`, and patching the Cluster did not change
the claims within about three minutes; patching the claims directly did. If `kubectl get pvc` still
shows the old capacity a few minutes after you patched the Cluster, grow the claims yourself. The
same applies to the relational database (Cluster `dc-rdb`, claims `dc-rdb-N`), which
`DatabaseVolumeFillingUp`, `DatabaseVolumeAlmostFull` and `DatabaseVolumeCritical` watch as well as
the event store.

1. Check that the StorageClass allows expansion. Without it the patch is refused, and the only ways
   out are shortening retention (which frees space as chunks are dropped) or restoring into a larger
   cluster:

   ```bash
   kubectl -n <instance namespace> get pvc dc-tsdb-1 -o jsonpath='{.spec.storageClassName}{"\n"}'
   kubectl get storageclass <that class> -o jsonpath='{.allowVolumeExpansion}{"\n"}'   # must print true
   ```

2. Patch every claim of the Cluster to the same size (`dc-tsdb-1`, `dc-tsdb-2`, `dc-tsdb-3`). A claim
   can only grow:

   ```bash
   for pvc in dc-tsdb-1 dc-tsdb-2 dc-tsdb-3; do
     kubectl -n <instance namespace> patch pvc "$pvc" --type merge \
       -p '{"spec":{"resources":{"requests":{"storage":"48Gi"}}}}'
   done
   ```

3. Keep the Cluster's `spec.storage.size` and the `timescale_storage` setting at the same size, as
   described above, so the operator and the next apply agree with what you did.

Verify before you call it done:

- `kubectl -n <instance namespace> get pvc` shows the new capacity under `CAPACITY` for every
  member. A claim left with a `FileSystemResizePending` condition grows its filesystem when its pod
  restarts: delete the pod, one member at a time, waiting for it to be ready again before the next,
  and the primary last.
- `df -h` inside the database container (`kubectl -n <instance namespace> exec dc-tsdb-1 -c postgres
  -- df -h /var/lib/postgresql/data`) reports the larger filesystem.
- The alerts clear as the free fraction rises: `DatabaseVolumeCritical` and
  `DatabaseVolumeAlmostFull` first, then `DatabaseVolumeFillingFast` and
  `DatabaseVolumeFillsWithinDay`. `CNPGClusterNotReady` and `EventStoreRefusingWrites` clear once
  the standbys have restarted and `event-management` has stored what it held;
  `JetStreamDurableFallingBehind` clears when the backlog on `resolved-events` has drained. In the
  incident the backlog drained in about 70 seconds once the volume had grown, and every event
  was stored exactly once.

## Replicas and the database's connection budget {#connections}

Each instance's database login is limited to the connections its services can open: a full pool
for every pod, doubled to cover a rollout. An overlay that raises the replicas of an area that
uses the relational database, or that area's pool
(`functionalAreas.<area>.config.rdbConfiguration.maxOpenConnections`), raises that limit, and
`dcctl` asks the shared database for the larger limit before it changes anything. If the cluster's
connection budget cannot give it, the run stops with nothing changed: lower the overlay, or raise
the budget by re-running the `dcctl install` the cluster was installed with, adding `--max-connections` with a larger value (for example `dcctl install local --max-connections 1000`, plus `--kube-context`, `--ha` or `--compact` if it was installed with them). Removing the overlay gives the connections back.

## Changing or removing the overlay {#changing}

`--values` on `dcctl upgrade` **replaces** the recorded overlay as a whole; it does not merge into
it. To add a key, put it in the file beside the ones already there. To remove the overlay and
return the instance to the values `dcctl` computes:

```bash
dcctl upgrade local my-instance --reset-values
```

`--values` and `--reset-values` cannot be combined. `dcctl enable-area` and an upgrade given
neither flag keep the recorded overlay as it is.

## See what would change first {#dry-run}

`--dry-run` prints the difference between the recorded overlay and the one the run would leave:

```text
  Overlay: changes to the recorded tuning:
    ~ functionalAreas.device-management.replicas: 3 -> 4
    + gogc: 400
    - functionalAreas.device-state.replicas: 2
[dry-run] would record the values overlay in the instance declaration
```

`+` is added, `-` removed and `~` changed.

## Where the overlay is kept {#where}

The overlay is stored on the instance's declaration, in the cluster, as the
`core.devicechain.io/values-overlay` annotation. Any machine that can reach the cluster upgrades
with it; nothing is kept in a file on the machine that bootstrapped. Destroying the instance
removes it.

Anyone who can read the instance declaration can read the overlay. It cannot set credentials, but
an area's `config` is free-form, so keep secrets out of it.

## When an upgrade refuses the recorded overlay {#stale}

A new release can rename a value or tighten what it accepts. An upgrade checks the recorded overlay
against the release it is moving to, before changing anything, and stops with the key named if it
no longer fits. Fix it with `--values <fixed-file>`, or remove it with `--reset-values`.

If the recorded overlay cannot be read at all, an upgrade given neither flag stops rather than
running without it; `--values` or `--reset-values` replaces it.

## What applying it does {#rollout}

An overlay is applied through the same release as every other setting, so a change that alters a
pod's settings or an area's `config` rolls that area's pods; running pods do not re-read it. Tuning that moves load between services, such
as replica counts on the event path, is worth rehearsing with `--dry-run` and rolling out when the
instance is quiet.
