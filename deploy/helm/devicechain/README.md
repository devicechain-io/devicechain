# DeviceChain Helm chart

This is the instance chart that `dcctl bootstrap` installs and `dcctl upgrade` updates.

[DeviceChain](https://devicechain.io) is an open-source, self-hosted IoT platform,
ready for AI agents: device management, MQTT / Sparkplug / LwM2M and LoRaWAN ingest,
TimescaleDB telemetry, a CEL rule engine with alarms and outbound connectors,
versioned dashboards, over-the-air updates, an optional MCP server for AI assistants,
and a web console. It is Apache-2.0 and multi-tenant — one shared set of services serves
every tenant, with isolation enforced in storage and messaging rather than by
per-tenant pods. Full documentation: [docs.devicechain.io](https://docs.devicechain.io).

This chart renders those workloads — one Deployment + Service per **enabled
functional area**, plus the instance and per-service config ConfigMaps.

## Install

Follow the [installation guide](https://docs.devicechain.io/deployment/bootstrap) to get
`dcctl` and prepare your cluster. For a local instance:

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

On an interactive terminal, `dcctl install` opens the
[terminal installer](https://docs.devicechain.io/deployment/install-terminal-ui). You can
also pass `--ui=tui` to `dcctl bootstrap` for the instance step.

To upgrade, use the `dcctl` from the target release and follow
[Rolling upgrades](https://docs.devicechain.io/deployment/releases-and-upgrades#rolling-upgrades).
If your instance was originally installed directly with Helm, see
[Upgrading an existing Helm installation](https://docs.devicechain.io/deployment/releases-and-upgrades#chart-only-upgrade).

## Chart reference

The chart deploys into `dci-<instance.id>`. The namespace prefix keeps instance
Secrets and workloads separate from cluster components. The instance ID also names
the database and its login, config objects, the ServiceAccount, the
`devicechain.io/instance` label and messaging subjects.

`dcctl` provisions infrastructure using OpenTofu. The chart consumes it through
`instance.config.infrastructure` and the persistence configuration. The broker and
event store run in the instance namespace. The relational database, ingress
controller and cert-manager are shared by instances on the cluster.

One release tag (`vX.Y.Z`) covers the CLI, operator, chart and public multi-arch images.
The chart is published at `oci://ghcr.io/devicechain-io/charts/devicechain`. Its OCI
tag omits the leading `v`, while `image.tag` retains it. See
[Verifying releases](https://docs.devicechain.io/deployment/verifying-releases) for
signature and provenance checks.

### Superuser Secret

There is no default superuser password. `dcctl bootstrap` generates the password and
writes it under `password` in the Secret `dci-<instance.id>-superuser` in the instance
namespace. The chart value `instance.superuserSecret` selects a different Secret name.

User management reads this Secret when it creates `superuser@devicechain.local` in
an empty identity table. If the Secret is missing, user management restarts and tries
again. After the account exists, change the password in the console.

## Choosing what to deploy

Set **either** a named `profile` **or** an explicit `enabledFunctionalAreas`
list (not both). An empty selection resolves to `default`.

| Profile | Functional areas |
|---|---|
| `default` | user-management, device-management, event-sources, event-management, device-state, dashboard-management, command-delivery, notification-management, event-processing, update-management |
| `full` | everything in `default`, plus `ai-inference`, `outbound-connectors`, `mcp`, `sparkplug-ingest`, `lwm2m-ingest`, `automation` |
| `telemetry` | user-management, device-management, event-sources, event-management, device-state, dashboard-management |
| `ingest-only` | user-management, device-management, event-sources |

Choose a profile with `dcctl bootstrap --profile`. See the
[bootstrap options](https://docs.devicechain.io/deployment/bootstrap#useful-flags)
for selecting functional areas.

The chart **fails the render** if the selection omits a required core area
(`user-management`, `device-management`) or an enabled area's hard dependency.
`user-management` and `device-management` are the required core; every other area in
the table above is optional — the eight `default` adds on top of the core, plus the five
only `full` ships. The one dependency between optional areas is `outbound-connectors`,
which requires `event-processing`; the rest can be enabled or left out independently.
(`values.schema.json` carries the authoritative area names; the dependency catalog
mirrors `backend/k8s/functionalarea`, the Go source of truth.)

### Secret-store root key

Every profile requires a base64-encoded 256-bit root key. User management uses it to
seal the token-signing key, and other areas use it to seal stored credentials.
On a fresh install, `dcctl bootstrap` generates the key and escrows it by default (`--no-escrow` turns that off), and `dcctl upgrade` reuses it.
Changing the key makes existing sealed secrets unreadable.

The dedicated Secret `dci-<id>-root-key` stores the key under `rootKey`. The chart
creates it from `instance.config.infrastructure.secrets.rootKey` for inline config,
or references it through `instance.existingRootKeySecret` if it is externally
managed. Each enabled area that opens the secret store or derives credential keys
mounts this Secret.

Cluster-connected chart renders compare the supplied key with the dedicated
Secret and the legacy `instance` entry. Keep the same key in both places. If you switch to
`instance.existingRootKeySecret` while Helm still writes the instance config, retain the
original inline key so older pods can restart during the rollout. The Helm identity needs
permission to read the two Secrets. If the named external key Secret is missing, Helm may
also need to list Secrets in the instance namespace to detect that it is rendering online.

Offline `helm template` cannot read the cluster and skips the live comparison.
`dcctl` checks the deployed key against the cluster before submitting its release.

### Supplying the instance config from a Secret the chart does not write

`instance.existingSecret` tells the chart which configuration Secret to mount.
`dcctl` writes this Secret and sets the associated values on the release. Change
instance configuration through `dcctl` so the pods pick it up.

That is not a style preference. The annotation that rolls the workloads hashes the
document Helm was given, not the one in the cluster, so a Secret edited by any other
route updates the file the pods have mounted and restarts nothing: every process goes
on serving the config it started with while `kubectl get secret` shows the new one.

The following checks apply to external configuration.

The self-managed `instance-runtime` document must be key-free. Omit
`infrastructure.secrets.rootKey` before creating it and computing its digest.
Cluster-connected Helm and `dcctl` refuse a deployed runtime document that contains this field. Keep the root key
in the dedicated Secret. In v1.12 keep the `instance` entry too, with the same key: the areas that use the root key mount it permanently, so removing it stops their next pod from starting. A later release will say when it can go.

| Value | Why |
| --- | --- |
| `instance.existingSecret` must be `dci-<instance.id>-config` | `dcctl` reads the config back by that name to decide whether the instance already exists, and reads a missing Secret as a **fresh install**. Any other name makes the next bootstrap re-run mint a new root key and new database and broker credentials over a live instance. |
| `instance-runtime` in `dci-<id>-config` and `instance.existingSecretChecksum` | Supply the instance JSON with `infrastructure.secrets.rootKey` omitted and set the checksum to that document's SHA-256. In v1.12 keep the `instance` document and its key as well, and keep both entries current: the areas that use the root key mount `instance` permanently, so a missing entry stops their next pod and a stale one leaves them on old configuration. A later release will say when `instance` can go. |
| `instance.existingRootKeySecret` must be `dci-<id>-root-key` | Supply the original base64-encoded key under `rootKey` in this Secret. |
| `instance.areaConfigChecksums.<area>` is **required** for each enabled area-bound area (`automation`), and the Secrets `dci-<instance.id>-config-<area>` and `dci-<instance.id>-config-<area>-migrate` must exist, with `instance.areaMigrateConfigChecksums.<area>` stating the second one's sha256 | An area-bound area mounts the first Secret's reduced copy of the instance document, which carries no shared credential, in place of the instance document; its migration Job mounts the second, the instance document reduced to the database configuration. The chart cannot render or hash them from an external Secret, so whoever writes the instance Secret writes these too (`dcctl` does) and states the first one's sha256. |
| `instance.areaMigrateConfigChecksums.device-management` is **required**. The Secret `dci-<instance.id>-config-device-management-migrate` must exist in the instance namespace. | Store the target release's instance document reduced to `persistence.rdb` under the `instance` key. Set the checksum to the SHA-256 of those exact bytes as 64 lowercase hexadecimal characters. The pre-upgrade Job refuses to connect if the document is missing or the digest differs. `dcctl` supplies both the Secret and the checksum. |
| `metrics.natsBrokerHost` is required when `metrics.natsPodMonitor` is on | The PodMonitor's target namespace is derived from the broker hostname in the config. The chart would otherwise use its own default and monitor a namespace this instance may not use — collecting nothing, silently. |
| `networkPolicy.externalConfigPorts` is required when `networkPolicy.enabled` is on | The egress rule's ports come from the config for the same reason. A port that does not match silently blocks the services' own egress, which presents as a broker or database outage. |

The device-management migration Secret name is reserved in `extraSecrets` for every profile.
If the current Helm release owns that Secret through `extraSecrets`, annotate the live Secret
with `helm.sh/resource-policy=keep` before removing its entry, then manage the Secret outside the
chart. The pre-upgrade Job needs Helm hooks enabled and two available database connections.

In a document you write yourself, use each JSON key only once per object: the chart's checks read the
last copy, while the services may combine both.

These checks read the live Secrets and require a cluster connection. Server-side
dry runs run the checks. Offline `helm template` and client-side dry runs skip them.

The chart also stops applying two transforms it normally performs while writing the
document: it injects `infrastructure.shutdown` from the top-level
`shutdownDrainSeconds` and `terminationGracePeriodSeconds`, and it removes
`infrastructure.aiInference` when that area is not deployed. **Both are yours to
reproduce.** Neither omission is invalid — a service will start on a document with a
grace period that disagrees with its pod, and then be SIGKILLed mid-drain — so the
document being accepted is not evidence that it is right. `dcctl` checks both before
installing.

`default` is the standard system. `full` is exhaustive — it ships **every** area this
build has, and a test enforces that, so "full" cannot drift back into meaning "most of
it".

The difference is the five areas `default` holds back. Each carries a decision an operator
should make deliberately rather than inherit — a paid provider key, an egress surface, an
agent-facing API, a customer broker topology or a device-facing DTLS port.
Get them with `--set profile=full`, or name them in an explicit
`enabledFunctionalAreas` set:

| Area | Purpose | Notes |
|---|---|---|
| `outbound-connectors` | outbound rule-action sink (webhooks, MQTT, Kafka, SNS/SQS) | hard-depends on `event-processing` and mounts the instance root-key Secret for its credential store |
| `mcp` | read-only MCP resource server | needs `resourceUrl` + `issuerUrl`, **derived from the ingress** when one is configured (override under `functionalAreas.mcp.config`). The OAuth AS it depends on is on whenever `user-management` has an issuer URL, which the chart **also derives from the ingress** (https or a loopback host; set `auth.issuerUrl` yourself to use another address, or to `""` to keep it off) |
| `ai-inference` | natural-language→rule authoring proxy | mounts the instance root-key Secret for provider keys. External routing needs `serviceAuth.secret` and `userManagement` and is per-tenant opt-in. |
| `sparkplug-ingest` | Sparkplug B host application ingesting from customer MQTT brokers | hard-depends on `device-management`; each source binds one broker connection to one tenant; single-owner — `replicas: 1` + `Recreate`, the render fails above one; a source may opt into the command downlink with `commands.enabled` (see `values.yaml`), which needs `command-delivery` and makes the chart set that area's `sparkplugCommands` flag itself — setting it by hand fails the render |
| `lwm2m-ingest` | OMA LwM2M over CoAP/UDP + DTLS for constrained devices | hard-depends on `device-management`; serves CoAPS on UDP 5684; single-owner — `replicas: 1` + `Recreate`, the render fails above one |
| `update-management` | over-the-air update artifacts and assignments | hard-depends on `device-management`; in the `default` profile. The artifact catalogue, signers, assignment to devices and groups, and the capability-gated download endpoint. Artifact content needs a configured object store; `functionalAreas.update-management.config.updates.objectStore: none` runs the area without one (artifact declaration and upload are refused) |

## Per-service configuration

Each service loads its typed config fail-closed — an unknown or invalid key is a
startup failure, not a warning. Override it
per area under `functionalAreas.<area>.config`; an unset config renders `{}` and
the service applies its own defaults:

```yaml
functionalAreas:
  device-management:
    config:
      deviceAuthMode: required   # disabled | optional | required
      maxEventFutureSkewSeconds: 300   # ceiling on device clock skew
  event-sources:
    replicas: 2
```

The skew ceiling bounds only how far a timestamp may run ahead. There is no past
setting: a reading dated more than 366 days before it arrives is refused, on every
transport. That limit is fixed.

Per-tenant rate ceilings are enforced by each replica separately: at `replicas: 2`,
event-sources, outbound-connectors and ai-inference can admit up to twice a tenant's
ceiling.

The five services on the event path request CPU sized from measurement, from
`functionalAreas.<area>.measuredRequests`: `device-management` 450m,
`event-management` 900m, `device-state` 950m and `event-sources` 1 core, what each
used at 6,000 events a second in an earlier GKE run, and `event-processing` 400m, a floor taken from a
heavier run rather than a measure of what keeping up needs. While
`useMeasuredRequests` is `true`, the default, a top-level `resources.requests.cpu`
does not reach these five; set the area's own
`functionalAreas.<area>.resources.requests`, which wins over both.
`dcctl install --compact` turns `useMeasuredRequests` off. These five also prefer
nodes running fewer of each other (`eventPathSpread`), and `device-management`,
`event-sources` and `event-management` prefer a node without the instance's
event-store primary (`avoidEventStorePrimary`). Both are preferences: a pod still
schedules when they cannot be met.

Areas can also expose extra ports beyond the shared 8080 graphql port via
`functionalAreas.<area>.extraPorts` (name ≤15 chars). event-sources ships with
its HTTP device-ingest port by default:

```yaml
functionalAreas:
  event-sources:
    extraPorts:
      - name: http-ingest
        port: 8081   # POST /{instanceId}/{tenant}/events
```

An area can serve Go runtime profiles (CPU, heap, goroutines, execution trace) for
measuring where it spends its time. This is off by default. When it is on, the
profiles are served on a separate listener, which is never a container port, a
Service port or an ingress route. The default address is the pod's loopback, so you
reach it with `kubectl port-forward`. Turning it on restarts that area's pods only:

```yaml
functionalAreas:
  device-management:
    profiler:
      enabled: true
      # address: "127.0.0.1:6060"   # default; an IP address and a port
      # blockRate: 0       # block/mutex profiles are empty unless sampling is on;
      # mutexFraction: 0   # set for a profiling run only (they cost CPU under contention)
```

The documentation's observability page, under "Profiling a service", explains how to
capture a profile.

`values.schema.json` validates the deployment-selection envelope (profile enum,
area names, image/instance shape) when the chart renders.

### Device client certificates

Devices can authenticate to the instance's MQTT broker with an X.509 client certificate
(MQTT username `{tenant}:@x509`, no password). The chart needs no switch for it: it is used
once a tenant adds a trust anchor. What it depends on lives outside the chart.

- **The broker must be DeviceChain's build, `dc-nats-server`,** which requests (but does not
  require) a client certificate on its MQTT listener. It is installed by the infrastructure
  (`nats_server_image_*` on the OpenTofu instance root), not by this chart, and `dcctl` pins it by
  digest. With the upstream NATS image, certificate devices are refused and
  `BrokerMqttClientAuthLost` fires; token and password devices are unaffected.
- **Registration of devices on their first connect** has two fixed settings, read when
  `device-management` starts, under that area's `config`:

  ```yaml
  functionalAreas:
    device-management:
      config:
        callout:
          jitMaxInFlight: 16        # registrations one replica works on at once, 1 to 128
          jitSourceTrusted: false   # true adds a per-client-address limit
  ```

  Turn `jitSourceTrusted` on only when the MQTT Service preserves client addresses
  (`externalTrafficPolicy: Local`, or a kind NodePort). Behind source NAT every device shares one
  address and one allowance. An unknown key or an out-of-range value stops the service at start.
- **Alerts** for chain failures, refused registrations, expiring trust anchors and a broker that
  stopped requesting certificates ship with the other PrometheusRules.

There is no CRL or OCSP, a CA with name constraints is refused, and certificates are not
accepted over HTTP or LwM2M. The documentation site's "Certificate Authentication" page covers
operating it.

## Object store

Opaque binaries that don't belong in Postgres (branding logos today; firmware/OTA +
exports later) go to a pluggable object store, configured under
`instance.config.infrastructure.blob`. Two backends:

- **`s3`** (recommended for production / multi-replica) — AWS S3 or any
  S3-compatible service (MinIO). No volume is needed. Credentials come from the
  standard AWS chain (env, IRSA, instance profile), **never** from values;
  set only `bucket` (+ `region`, or `endpoint`/`usePathStyle` for MinIO).

  ```yaml
  instance:
    config:
      infrastructure:
        blob:
          backend: s3
          bucket: dc-prod-blobs
          region: us-east-1
  ```

- **`filesystem`** (default) — writes under `blob.directory`. Because the pods run
  with a read-only root filesystem, that directory **must** be a writable mounted
  volume, wired via the top-level `blobStorage` block. The chart renders (and mounts)
  a `PersistentVolumeClaim` for it:

  ```yaml
  instance:
    config:
      infrastructure:
        blob:
          backend: filesystem
          directory: /var/lib/devicechain/blob
  blobStorage:
    persistence:
      enabled: true
      size: 10Gi
      # RWX + an RWX-capable class are REQUIRED when a consumer runs replicas > 1
      # (a filesystem store is per-pod otherwise); prefer the s3 backend at scale.
      accessModes: [ReadWriteMany]
      storageClass: efs-sc
  ```

  Use `blobStorage.persistence.existingClaim` to mount a PVC you provisioned
  out-of-band instead. Only the areas in `blobStorage.mountAreas` (default
  `user-management` and `update-management`) mount the volume. Leaving `blob.directory` empty and
  persistence disabled keeps the store "not configured" — logo upload/read return
  503 while inline/URL logos still work. The render **fails** on a mismatch
  (persistence enabled for the `s3` backend, a directory with no volume, or a
  `mountPath` that disagrees with `blob.directory`).

  The chart-created claim carries `helm.sh/resource-policy: keep`: it holds every stored
  object and nothing else has a copy, so a values change that disables persistence or switches
  the backend leaves the claim (and its objects) in place rather than letting Helm delete it.
  To remove it deliberately, delete the claim yourself:
  `kubectl -n <instance namespace> delete pvc dci-<instance id>-blob`.

  A `ReadWriteOnce` claim attaches to one node. With more than one pod mounting it, either use
  `ReadWriteMany` on a class that supports it, or set `blobStorage.persistence.colocate: true`,
  which schedules every mounting pod onto the same node (a required pod affinity on
  `kubernetes.io/hostname`). Colocation suits single-node clusters; elsewhere prefer
  `ReadWriteMany` or the `s3` backend.

  For the `s3` backend the access key is never an instance-config value. Name a Secret in
  the instance namespace holding `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` in
  `blobStorage.s3.credentialsSecret` and the chart projects it into the environment of the
  areas in `blobStorage.mountAreas`. The projection is read once, when a container starts, so
  also set `blobStorage.s3.credentialsChecksum` to a digest of the credentials: it is stamped on
  those pods, and changing it rolls them onto a rotated key. Leave `credentialsSecret` empty to
  use the pods' own AWS identity, for example an IAM role bound through
  `serviceAccount.annotations`. `dcctl bootstrap --object-store s3` sets all of this for you.

## Rolling upgrades

Most Deployments use `RollingUpdate` with `maxUnavailable: 0` / `maxSurge: 1`,
so a new pod must pass `/readyz` before an old one is removed. By default,
`event-processing`, `mcp`, `sparkplug-ingest` and `lwm2m-ingest` use `Recreate`,
which stops the old pod before starting its replacement. `notification-management` always uses
`Recreate`, whatever its `strategy` value and replica count: it migrates its tables at startup,
and an old pod still delivering must have stopped first. Its replicas are all replaced at once, so
notification delivery, reminders and its API pause during every rollout of that area; the durable
consumer keeps pending alarms for the new pods. On termination a pod flips `/readyz` to
503 first, waits `shutdownDrainSeconds` (default 5) for endpoint removal to
propagate, then drains in-flight requests — an app-side drain, since the
distroless images have no shell for a `preStop` hook. That window and
`terminationGracePeriodSeconds` (default 30) are one budget: both are rendered into
the instance configuration, and a service refuses to start if the drain would take
more than half the grace period, since the teardown after the drain is what actually
finishes in-flight work before the kubelet's SIGKILL. Database migrations run under a
Postgres advisory lock so concurrently-rolling replicas don't race on DDL.

For areas that support multiple replicas, set `functionalAreas.<area>.replicas: 2`
or more to keep serving through a rollout (`notification-management` still pauses, see above); a `PodDisruptionBudget` is rendered
for any area with more than one replica. `mcp`, `sparkplug-ingest` and `lwm2m-ingest`
are limited to one replica, and to a rollout that cannot surge: keep their shipped `Recreate`,
or pair `RollingUpdate` with `rollingUpdate.maxSurge: 0`. To give `event-processing` a warm standby, set both
its `replicas: 2` and `strategy: RollingUpdate`; only one replica runs detection.
Tune rolling updates via `rollingUpdate.maxUnavailable` / `rollingUpdate.maxSurge`.

Each `event-management` pod holds its own pool of 20 connections to the event store.
On an event store built from this repository's OpenTofu, set the instance root's
`event_management_replicas` to the same count, so the store keeps room for every pod's
pool during a rollout. `dcctl install --ha` (without `--compact`) runs two and sets both.

Per-tenant rate ceilings are enforced by each replica separately: at `replicas: 2`,
event-sources, outbound-connectors and ai-inference can admit up to twice a tenant's
ceiling.

## Bounding tenant egress (optional)

A tenant configures its own delivery destinations — a webhook URL, an SMTP relay, an MQTT
or Kafka broker, an SNS topic or SQS queue. DeviceChain refuses a destination that resolves
to a private, loopback, link-local, carrier-NAT or cloud-metadata address, and it does so
at the moment the connection is dialled rather than when the URL is saved, because a
hostname can resolve differently between the two.

That check covers every tenant path, on any cluster, whether or not this section is
enabled: webhooks, HTTP calls and SMTP, and the MQTT (including `ws://` and `wss://`),
Kafka and SNS/SQS connectors. For Kafka it covers every broker the cluster advertises in
its metadata, not only the addresses the connector names. For SNS and SQS it covers an
endpoint override. Proxy environment variables are not used on any of these paths. A
refused destination is final: the dispatch is dead-lettered as `blocked` and not retried.

Permitting a private destination is `instance.config.infrastructure.egress.allowedDestinations`,
one `/32` per address. An allowance applies to every tenant and every path. Destinations
that are private by construction — Amazon MSK brokers, Amazon MQ, SNS or SQS through an
interface VPC endpoint with private DNS — need an entry for each address, and an interface
endpoint has one per availability zone.

`networkPolicy.enabled=true` adds a second, independent layer: an egress `NetworkPolicy`
for `outbound-connectors` that permits DNS, the platform's own datastores and services, and
the public internet — and nothing else. It is defence in depth against a defect in the
in-process check, not what makes the boundary hold.

With the `automation` area enabled, the same switch also renders an egress `NetworkPolicy` for
it: cluster DNS, `user-management` (its public and internal ports), `device-management`'s public
port and the relational store, and nothing else. It has no broker rule and no internet rule,
because the area talks to the platform over HTTP only. Either area enabled is enough for the
switch to render; with neither, the chart refuses it.

**It only does anything if your CNI enforces NetworkPolicy.** The object is ordinary
Kubernetes API and every cluster accepts and stores it, so `kubectl get netpol` shows it
whether or not anything acts on it. Most production CNIs enforce policy; so does the one
`kind` installs by default, which means a development cluster is not a safe place to find
out you got a rule wrong.

**A denied connection hangs; it does not fail.** Traffic a policy drops produces a timeout
rather than a refusal, so a peer missing from the rules looks like an outage somewhere
else. The rules enumerate everything the service needs. Three ways to lose one:

1. **Check where your CNI evaluates egress.** The rules reach the datastores and
   `user-management` with namespace and pod selectors, which match pod addresses. A CNI
   that evaluates egress *before* kube-proxy's address translation sees a Service
   ClusterIP instead, matches nothing, and drops it — and the service then never becomes
   ready. Add your Service CIDR to `networkPolicy.additionalAllowedCidrs` if so.
2. **Check how DNS reaches your pods.** The rules permit DNS to pods in the namespace
   named by `networkPolicy.dnsNamespaceSelector`. If you run NodeLocal DNSCache — common
   on managed clusters — that selector may match nothing, every lookup is dropped, and
   nothing starts. Which address to permit depends on how the cache is deployed, and the
   two cases need different answers:

   - **kube-proxy in iptables mode (the usual deployment).** Pods keep the kube-dns
     Service ClusterIP in `/etc/resolv.conf`; the cache binds that address locally and
     intercepts the query without translating it, so what your CNI sees is the kube-dns
     ClusterIP — inside the blocked private ranges, matching no pod. Permit the kube-dns
     Service ClusterIP as a `/32`.
   - **IPVS mode, or any cluster where `--cluster-dns` was pointed at the cache.** The
     resolver really is the node-local link-local address. Permit that.

   To tell which you have, read `/etc/resolv.conf` in any running pod: the `nameserver`
   there is the address to permit.
3. **Replacing a namespace selector means clearing the default key, not just setting
   yours.** The keys hold a label map, and Helm MERGES a map rather than replacing it, so
   adding your label leaves the shipped one in place and the resulting two-label selector
   matches neither namespace. That is true of `--set`, `--set-json` and a values file
   alike — a values file is not the workaround, and an earlier version of this page said
   it was. Set the default key to `null` in the same values file as your own label:

   ```yaml
   networkPolicy:
     infrastructureNamespaceSelector:
       devicechain.io/component: null    # drop the shipped label
       my.org/role: datastores           # and select on yours
   ```

The address space the policy refuses is part of the chart, not a value you set. It has to
match what the platform refuses in code — a build check compares the rendered policy
against the compiled deny table and fails if they drift apart — so it is not a per-
deployment choice. To permit a specific destination use `networkPolicy.additionalAllowedCidrs`
below; there is deliberately no way to shrink the refused set from values, because doing so
would silently leave the network permitting what the code refuses.

**Three things the policy does not do**, all worth knowing before relying on it:

- The relational database rule permits the whole infrastructure namespace on the
  PostgreSQL port, not the database by name. So another datastore living in that namespace
  on that port is reachable even though only PostgreSQL is intended. Narrowing it needs a
  pod selector for the database, and a way to express the labels of bring-your-own
  infrastructure; until then, treat "the platform's database" as "that namespace, on that
  port". The broker is the instance's own and is selected by its pod labels in the
  instance's namespace, so it is not affected.

- It compares address prefixes, so it cannot look inside an IPv6 address that carries an
  IPv4 one. On a NAT64 or dual-stack cluster it does not refuse a tenant broker at a
  translated address that points at a private or metadata address. The in-process check
  does, on every path; closing it in this layer too needs the policy generated from your
  cluster's own translation prefix.
- It is a **ceiling** over `instance.config.infrastructure.egress.allowedDestinations`
  for the paths it covers — two controls in series rather than one. That setting permits
  specific addresses for the destinations checked in code, and an address permitted there
  is still dropped by the network unless it is also in `additionalAllowedCidrs`. A dropped
  connection hangs rather than reporting a refusal, so the delivery retries to its cap
  instead of failing usefully. Where both apply, put the address in both places.

  🔴 **But note WHICH paths, because an earlier version of this page got it wrong and told
  you to do this for a mail relay.** The policy selects `outbound-connectors` only, and
  mail is `notification-management`'s path — so nothing here affects SMTP, and adding a
  relay address to `additionalAllowedCidrs` does nothing for mail while needlessly opening
  the tenant connector paths toward it. For a relay the Go guard refuses, the knob is
  `egress.allowedDestinations` alone.

Prefer single addresses when you widen either boundary: in Kubernetes the smallest CIDR
that reaches one in-cluster service is often the whole Service range, and granting that
re-opens every private address for every tenant.

## What it renders

- A `Namespace` named `dci-<instance.id>` (toggle with `instance.createNamespace`), and
  every object below is written into it. **The instance's broker and event store live in
  this namespace too**, so uninstalling the release deletes them — and the event store's
  data — along with the services.
- `dci-<id>-config` — instance config mounted at `/etc/dci-config/instance`. (The
  `dci-` here is the object-name prefix these objects have always carried, not the
  namespace prefix; this Secret lives *in* `dci-<id>`, it is not named after it.)
- `dct-<id>-config` — per-area config mounted at `/etc/dct-config/<area>`.
- Per enabled area: a `Deployment` (with `/readyz` readiness + `/healthz`
  liveness probes) and a `Service` on the GraphQL port (plus
  any `extraPorts` for the area, e.g. event-sources' HTTP ingest on 8081).
- Optional (`blobStorage.persistence.enabled=true`, filesystem backend): a
  `PersistentVolumeClaim` (`dci-<id>-blob`) mounted into `blobStorage.mountAreas`
  at the store directory.
- The broker administrator (`brokerAdmin.enabled=true`, on by default): a chart
  **hook**. A `Job` named `<instance.id>-broker-admin` runs as a Helm `pre-install` and
  `pre-upgrade` hook, before any other object of the release is created or changed. It is
  the only workload that creates, updates or deletes the broker's streams and key-value
  buckets, and the only one that mounts the broker-administration login
  (`dci-<id>-nats-broker-admin`); the services only verify what they open and refuse to
  start, naming the difference, when it does not match. A failed Job fails the release and
  is kept so its pod log can be read; a successful one is removed. `dcctl broker reconcile
  <id>` runs it again. Because it runs before the release creates anything, a first install
  without dcctl needs the namespace and that Secret to exist already (and, under
  `instance.existingSecret`, the instance config Secret). Set `brokerAdmin.enabled=false`
  only if you create and reconcile the streams and buckets yourself with the
  `dc-broker-admin` image (`dc-broker-admin reconcile --areas <area>,...`).
- An area's migration Job (when `automation` is enabled): a `Job` named
  `<instance.id>-automation-migrate` (shortened with a digest when that exceeds 63 characters),
  also a `pre-install` and `pre-upgrade` hook, running `automation migrate` signed in as the
  instance's database login. It mounts `dci-<id>-config-automation-migrate`, the instance document
  reduced to the database configuration, never the instance document itself: with inline config the
  chart renders it as a hook-scoped Secret, and under `instance.existingSecret` it must exist before
  the install or upgrade (`dcctl` writes it), with its sha256 in
  `instance.areaMigrateConfigChecksums.automation`, or the chart refuses to render. A Secret that is
  missing or has no `instance` key anyway fails the Job at once, naming it. It applies the area's schema and grants the area's own login,
  `<id>_automation`, exactly the row privileges the area uses; the area's pods sign in as that
  login (from the Secret `dci-<id>-rdb-automation`, or the one `instance.areaDatabaseSecrets`
  names), issue no schema changes, and refuse to serve until the Job has run. Like the broker
  administrator's, a failed Job fails the release and is kept for its log. It does not depend on
  `brokerAdmin.enabled`. Without dcctl, the area's login and its Secret must exist before the
  install or upgrade, and `instance.areaDatabaseSecrets.automation` must name the Secret: with
  automation enabled and no Secret named, the chart refuses to render. `dcctl install` and
  `dcctl upgrade` create both and set the value.
- The replacement preflight: a `Job` named `<instance.id>-replacement-preflight`, a `pre-upgrade`
  hook only, running `device-management replacement-preflight` before any pod rolls. It applies
  device-management's schema and checks that the replacement journal's guard is in place. It
  mounts `dci-<id>-config-device-management-migrate`, the instance document reduced to the
  database configuration: with inline config the chart renders it as a hook-scoped Secret, and
  under `instance.existingSecret` it must exist before the upgrade (`dcctl` writes it), with its
  sha256 in `instance.areaMigrateConfigChecksums.device-management`, or the chart refuses to
  render. The Job compares the mounted document with that digest and stops, naming the Secret,
  before it connects when they differ. A failed Job fails the upgrade and is kept for its log.
- The web console (`frontend.enabled=true`, on by default): a static nginx
  `Deployment` + `Service` serving the Vite/React SPA. Disable for
  headless/ingest-only instances.
- Optional (`networkPolicy.enabled=true`): an egress `NetworkPolicy` for
  `outbound-connectors`, and one for `automation` when it is enabled. Requires a policy-enforcing CNI to do anything; see
  "Bounding tenant egress" above.
- Optional (`ingress.enabled=true`): the instance's routing on one host, as a Gateway API `Gateway`
  and `HTTPRoute`s for any conformant controller (the OpenTofu install registers Traefik's
  `GatewayClass`): `https://<host>/api/<area>/graphql` reaches each enabled area (the
  `/api/<area>` prefix is stripped), the console is served at `https://<host>/`, and the OAuth
  discovery route and the update-artifact upload and download routes are included. The `Ingress`
  objects for ingress-nginx are gone: an instance still served by them must finish its cutover to
  the Gateway with a v1.18 `dcctl` before it takes this chart. A cert-manager TLS `Issuer`
  (self-signed by default) is rendered. Requires the controller + cert-manager from
  [`deploy/opentofu`](https://github.com/devicechain-io/devicechain/tree/main/deploy/opentofu).

  What the nginx annotations used to do is the controller installation's job, not
  the chart's. For a controller you bring yourself, it must:
  - stream request bodies without buffering or capping them below the update-management
    artifact ceiling, and keep each request open long enough for the largest upload (the
    service authenticates before it reads the body, and enforces its own ceiling);
  - serve WebSockets (GraphQL subscriptions) without cutting an idle socket inside the
    service's 25 second ping interval;
  - bound the time to the first response byte at 60 seconds, as ingress-nginx's default did;
  - keep the query string of `/api/update-management/updates/download/` out of its access
    log (the request carries a bearer capability there);
  - replace any incoming `X-Forwarded-For` from an untrusted peer with the real peer, and
    list the pod range of the controller (and every other trusted hop) in
    `instance.config.infrastructure.http.trustedProxies` so the services read the device's
    address and not the proxy's. `dcctl` derives the pod range itself, but an explicit
    `--trusted-proxies` replaces the derived list, so it must then name the pod range AND
    the other hops. Never read `Forwarded` or `X-Real-Ip`: they are not sanitised by every
    controller;
  - send `Strict-Transport-Security` (the chart sets `max-age=31536000; includeSubDomains`
    on every https rule), which ingress-nginx did by default and no other part of the
    release sets.

  Two behaviours differ from ingress-nginx's by design: a Gateway API path match is
  case-sensitive and ends on a path-element boundary, so `/API/<area>` and `/api/<area>X`
  fall through to the console instead of reaching the area.

  With a real certificate (`ingress.tls.selfSigned: false`), an ACME
  `ClusterIssuer` must solve HTTP-01 through the Gateway API, not an Ingress: set
  `gatewayHTTPRoute` in its solver with a `parentRef` to the `http` listener of the Gateway
  named `devicechain` in the instance's namespace (`kind: Gateway`, `sectionName: http`). The
  https-redirect route is a less specific match than the solver's challenge path, so it does
  not intercept it.

## Values reference

Every value the chart's schema (`values.schema.json`) accepts, with its type, its default in
`values.yaml` and what it does. A `-` default means the key has no entry in `values.yaml`
(or, for a group, that its defaults are listed on the keys beneath it). The table is
generated from the schema; do not edit it by hand.

<!-- values:begin -->
| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `profile` | string | `""` | A named profile, or empty to use enabledFunctionalAreas (or fall back to the default profile). 'default' is the standard system; 'full' ships every area. |
| `enabledFunctionalAreas` | array | `[]` | Explicit set of functional areas; mutually exclusive with profile. |
| `extraSecrets` | array | `[]` | Extra Opaque Secrets an operator wants rendered into the instance namespace (templates/extra-secrets.yaml), projected into a functional area via its extraEnv secretKeyRef. Values are held by the Helm release, so prefer a Secret managed outside the chart for anything sensitive. The chart refuses the name of a Secret that holds the instance's configuration or root key, or an enabled area's configuration. dcctl does not use this. |
| `extraSecrets[].name` | string | - | Secret name, rendered in the instance namespace. |
| `extraSecrets[].stringData` | object | - | Verbatim key→value entries. |
| `instance` | object | - | Identity and configuration of this DeviceChain instance. |
| `instance.id` | string | `"devicechain"` | Instance id, 1 to 50 characters, a lowercase DNS-1123 label. It names the Helm release (dc-&lt;id&gt;), the instance's database and login on the shared relational store, the config objects (dci-&lt;id&gt;-config, dct-&lt;id&gt;-config), the blob claim (dci-&lt;id&gt;-blob) and the ServiceAccount (dc-&lt;id&gt;), and it is the first segment of every messaging subject, the device-plane MQTT topic and the HTTP ingest route. The instance's namespace is not the id: it is dci-&lt;id&gt;, so instance foo is deployed into namespace dci-foo, which keeps instance namespaces disjoint from the cluster's own (monitoring, cert-manager and so on). The 50-character cap comes from Helm's 53-character release-name limit applied to dc-&lt;id&gt;. |
| `instance.createNamespace` | boolean | `true` | Whether the chart renders the instance's Namespace object, i.e. dci-&lt;instance.id&gt;. Disable when that namespace is created and managed elsewhere; either way every object this chart renders is written into it. |
| `instance.existingSecret` | string | `""` | Name of a pre-created Secret holding the instance configuration. The Secret must be named dci-&lt;id&gt;-config. Supply key-free instance-config JSON under `instance-runtime` and keep the `instance` document too, and keep both current: in v1.12 the areas that use the root key mount `instance` permanently. Requires existingSecretChecksum and existingRootKeySecret. |
| `instance.existingSecretChecksum` | string | `""` | Required with existingSecret: the sha256 of the `instance-runtime` document in that Secret, as 64 lowercase hex characters. A change to the digest rolls pods onto the new configuration. |
| `instance.configMountSecret` | string | `""` | Optional, only with existingSecret: the versioned copy of that Secret for the pods to mount instead, dci-&lt;id&gt;-config-mount- followed by 16 lowercase hex characters. You create the copy and set the value yourself; dcctl upgrade does not stage it in this release. The canonical Secret keeps its name, both entries and the original root key, and dcctl still reads it. Empty mounts existingSecret itself. |
| `instance.existingRootKeySecret` | string | `""` | Name of a pre-created Secret holding the base64-encoded 256-bit instance root key under `rootKey`. Required with existingSecret. Use dci-&lt;id&gt;-root-key in the instance namespace. With inline config and an empty value, the chart creates this Secret from the legacy rootKey value. |
| `instance.superuserSecret` | string | `""` | Name of the Secret holding the superuser's seed password under key `password`, projected into user-management as DC_SUPERUSER_PASSWORD and read only to seed an empty identity table. Empty means dci-&lt;id&gt;-superuser, the Secret dcctl bootstrap generates per instance. There is no default password: an install made without dcctl must create this Secret before user-management first starts, or it refuses to seed the superuser. |
| `instance.calloutSecret` | string | `""` | Name of the Secret holding the device auth callout's seeds (keys issuerSeed and xkeySeed), projected into device-management ALONE as DC_CALLOUT_ISSUER_SEED and DC_CALLOUT_XKEY_SEED. Empty means dci-&lt;id&gt;-callout, the Secret dcctl writes. The pod reference is optional, so an instance with no callout starts; when the instance configuration says the broker runs one, device-management refuses to start without the seeds. |
| `instance.identitySecret` | string | `""` | Name of the Secret holding the password for the broker's identity account (key `password`), projected into user-management ALONE as DC_NATS_IDENTITY_PASSWORD. That account holds the sign-in buckets (refresh tokens, OAuth and single sign-on codes) where no other service login can read or copy them. Empty means dci-&lt;id&gt;-identity, the Secret dcctl writes. The pod reference is optional, so an instance whose broker has no identity account starts; when the instance configuration says the account exists, user-management refuses to start without the password. |
| `instance.areaMintSecrets` | object | `{}` | Area-bound mint credentials: a map of area name to the name of the Secret holding that area's service-token mint credential (key `credential`). Only areas that mint through the area-bound endpoint have one; each is mounted into that area ALONE and into user-management, which checks it, at /etc/dci-mint/&lt;area&gt;/credential. An area not listed uses dci-&lt;id&gt;-mint-&lt;area&gt;, the Secret dcctl writes. The area-bound endpoint enforces the area's authority ceiling on every token minted through it, and the area's pod mounts a reduced instance document that carries no shared credential, the shared service secret included. With update-management installed, the fleet-ota entry names the credential mounted only by device-management and user-management when its stamp is set. With command-delivery installed, the fleet-commands entry does the same for bulk command changes. With notification-management installed, the board-report entry names the credential mounted only by notification-management and user-management when its stamp is set. |
| `instance.areaDatabaseSecrets` | object | - | Names of Secrets holding relational-store logins (keys username and password). Serving logins use &lt;id&gt;_&lt;area&gt; and are projected into that area's Deployment as DC_RDB_USER and DC_RDB_PASSWORD. Automation uses its own serving login and its migration Job signs in as the instance's login. When device-state affinity is on, the chart requires the device-state and device-state-owner entries. dcctl creates the logins and Secrets and sets these values. With Helm alone, create the logins and Secrets before the install or upgrade and name them here. |
| `instance.areaDatabaseSecrets.device-state` | string | - | Secret for the &lt;id&gt;_device-state runtime login used by device-state pods when affinity is on. dcctl names it dci-&lt;id&gt;-rdb-device-state. |
| `instance.areaDatabaseSecrets.device-state-owner` | string | - | Secret for the &lt;id&gt;_device-state-owner schema owner used only by the device-state affinity bootstrap Job. This login needs CONNECT and CREATE on the instance database. dcctl names the Secret dci-&lt;id&gt;-rdb-device-state-owner. |
| `instance.areaDatabaseSecrets.dm-serve` | string | - | Secret for the &lt;id&gt;_dm-serve login, which device-management signs in as. The login acts as the role that owns the device-management schema. dcctl names the Secret dci-&lt;id&gt;-rdb-dm-serve. |
| `instance.areaDatabaseSecrets.cd-serve` | string | - | Secret for the &lt;id&gt;_cd-serve login, which command-delivery signs in as. The login acts as the role that owns the command-delivery schema. dcctl names the Secret dci-&lt;id&gt;-rdb-cd-serve. |
| `instance.areaDatabaseSecrets.tenant-purge` | string | - | Secret for the &lt;id&gt;_tenant-purge login, which user-management signs in as to erase deleted tenants and for nothing else. The login inherits the instance login's rights and cannot act as it. dcctl names the Secret dci-&lt;id&gt;-rdb-tenant-purge. |
| `instance.areaDatabaseLoginGenerations` | object | `{}` | Per-area generation of the area's own database login: a map of area name to a non-secret stamp that changes whenever that login's password does. It is written onto the area's pod template as devicechain.io/rdb-login-generation, so a new password rolls the pods still holding the old one. dcctl sets it from the stamp it writes on the Secret. |
| `instance.areaMintCredentialStamps` | object | `{}` | Stamp of each bound mint credential Secret: a map of mint subject to a non-secret stamp that changes whenever that Secret is re-created or its value is edited. It is written onto the pod template of every Deployment that mounts the credential (user-management and the caller) as checksum/area-mint-&lt;subject&gt;, so a new credential rolls the pods still holding the old one. dcctl sets it from the Secret's identity and version. |
| `instance.fleetOTAAdmission` | string | `""` | dcctl records preparation and opens admission after compatible workloads roll out. |
| `instance.areaConfigChecksums` | object | `{}` | Required under existingSecret for each enabled area-bound area (automation): a map of area name to the sha256 of the `instance` document in that area's own Secret, dci-&lt;id&gt;-config-&lt;area&gt;, as 64 lowercase hex characters. An area-bound area mounts that reduced document in place of the instance document, so its pods hold no shared credential; the chart cannot read the Secret, so this digest is what rolls the area's pods when it changes. dcctl writes both the Secret and this value. Ignored with inline config, where the chart renders the reduced document and hashes it itself. |
| `instance.areaMigrateConfigChecksums` | object | `{}` | Required under existingSecret for each enabled area whose migration Job mounts a reduced document (automation), and for device-management, whose replacement preflight Job mounts one and checks it against this digest before connecting: a map of area name to the sha256 of the `instance` document in dci-&lt;id&gt;-config-&lt;area&gt;-migrate, the instance document reduced to its database configuration, as 64 lowercase hex characters. The chart cannot create or read that Secret, so the release states it; without the value the chart refuses to render, naming the Secret. dcctl writes both the Secret and this value. Ignored with inline config, where the chart renders the document itself. |
| `instance.natsLoginSecrets` | object | `{}` | Per-area broker logins: a map of area name to the name of the Secret holding that area's login (keys `user` and `password`), projected into that area ALONE as DC_NATS_USER and DC_NATS_PASSWORD. An area not listed uses dci-&lt;id&gt;-nats-&lt;area&gt;, the Secret dcctl writes. mcp and ai-inference never open a broker connection and mount none. The pod reference is optional, so an instance whose broker has no per-area logins starts; when the instance configuration says they exist, an area refuses to start without its own. |
| `instance.config` | object | - | The instance configuration document (infrastructure, persistence, per-service settings), written into the dci-&lt;id&gt;-config Secret. The chart validates only the envelope and the few keys named below; each service validates its own part at startup. Under existingSecret this block is not the mounted document, but templates still read its defaults; restate the ports in networkPolicy.externalConfigPorts and the broker host in metrics.natsBrokerHost. |
| `instance.config.infrastructure` | object | - | Settings shared by every service in the instance: messaging, secrets and the HTTP edge. The chart validates only the keys named below; each service validates the rest at startup. |
| `instance.config.infrastructure.tracing` | object | - | Opt-in OpenTelemetry export to an operator-managed OTLP collector. No credentials or headers are accepted. |
| `instance.config.infrastructure.tracing.enabled` | boolean | `false` | Turn tracing on. Off by default; when off no exporter is created and messages are unchanged. |
| `instance.config.infrastructure.tracing.protocol` | string | `"grpc"` | OTLP transport to the collector: grpc (default, usually port 4317) or http (usually port 4318). |
| `instance.config.infrastructure.tracing.endpoint` | string | `""` | OTLP collector address: host:port for grpc, a full http(s) URL for http. Required when enabled; the services validate it at startup and refuse to start on a malformed one. |
| `instance.config.infrastructure.tracing.insecure` | boolean | `false` | Send to the collector without TLS. Off by default; set it only for a collector reached over a trusted in-cluster network. |
| `instance.config.infrastructure.tracing.samplingRatio` | number | - | Root trace sample ratio; absent uses 0.1 when enabled. Zero samples no roots; upstream sampling is respected. |
| `instance.config.infrastructure.http` | object | - | How the services' HTTP endpoints read the caller's address. |
| `instance.config.infrastructure.http.trustedProxies` | array | - | CIDR prefixes (IPv4 or IPv6) of the proxies whose X-Forwarded-For header an endpoint that keys on the caller's address may believe, in practice the ingress controller's pod or Service range. Empty or absent trusts no proxy, so such an endpoint keys on the connection's own peer, which behind an ingress is the ingress itself. Each entry must be in canonical masked form (10.42.0.0/16, never 10.42.0.7/16); the services re-check every entry at startup and refuse to start on a malformed one. |
| `instance.config.infrastructure.messaging` | object | - | How services write to and recover events from retained streams. |
| `instance.config.infrastructure.messaging.failedEventReplay` | boolean | - | Leave unset. Failed-event replay is switched on with dcctl upgrade --failed-event-replay. |
| `instance.config.infrastructure.messaging.envelopes` | object | - | Event envelopes: several events of one tenant in one message on the resolved-events stream. |
| `instance.config.infrastructure.messaging.envelopes.resolved` | boolean | - | Whether device-management writes resolved events as envelopes. False by default. Turn it on only once every pod runs a release that reads envelopes and carries the detection engine's duplicate guard (v1.1.0 or later). dcctl records when it is turned on and what the streams held when it is turned off, and refuses to move the instance to an earlier release while envelopes may remain. |
| `instance.config.infrastructure.messaging.envelopes.inbound` | boolean | - | Whether event-sources writes inbound events as envelopes (the capture hop and HTTP /events). False by default, with the same rule as resolved: turn it on only once every pod runs a release that reads envelopes (v1.1.0 or later). dcctl treats it like resolved when it records the switch and when it judges a move to an earlier release. |
| `instance.config.infrastructure.messaging.envelopes.inboundLingerMillis` | integer | - | How many milliseconds an inbound event may wait for a second one to share its envelope when its tenant's recent rate predicts one. 0 means 5. Values above 10 are refused. |
| `instance.config.infrastructure.mcp` | object | - | Switches for what AI agents may do through MCP. |
| `instance.config.infrastructure.mcp.commandProposals` | boolean | - | FIXED, default off. Turns on agent command proposals (Preview). Enable it in an upgrade of its own after the release rollout completes: pods from an earlier release refuse this key. While it is off, command-delivery refuses command proposals and approvals; rejecting, reading, expiry and the kill path keep working, and MCP offers propose_command only while it is on. |
| `instance.config.infrastructure.tokenAudience` | object | - | Which resource a token must be bound to. Every API plane checks the audience of the access token it is shown against the area it serves (or a registered MCP resource), and the authorization server checks the resource a client asks a token for. The chart derives areaBaseUrl and mcpResources itself and refuses a hand-set value for either; the other three keys are the operator's. |
| `instance.config.infrastructure.tokenAudience.enforcement` | string | - | Token audiences are always enforced. Leave unset or set to enforce. Governs the authorization-server resource check and the plane audience check together. |
| `instance.config.infrastructure.tokenAudience.unscopedClientCredentials` | string | - | Accepts observe only for shared-document compatibility. |
| `instance.config.infrastructure.tokenAudience.externalResources` | array | - | Resource servers outside the platform that validate DeviceChain tokens through the authorization server's JWKS endpoint. The authorization server may issue tokens bound to them; no DeviceChain plane accepts those tokens. Each entry is an https URL (http only for a loopback host) with a lowercase scheme and host, no query, fragment, percent-escape or trailing slash, that does not sit under the platform's own API address. |
| `instance.config.infrastructure.tokenAudience.areaBaseUrl` | string | - | Derived by the chart: the ingress origin plus /api, set only when the origin is https or a loopback host. Refused if set by hand. |
| `instance.config.infrastructure.tokenAudience.mcpResources` | array | - | Derived by the chart: the MCP area's resolved resource URL when that area is deployed. Refused if set by hand. |
| `instance.config.infrastructure.nats` | object | - | The message broker connection and the JetStream ceilings. The chart validates only the capacity keys named below; the services validate the rest at startup. |
| `instance.config.infrastructure.nats.shardGroups` | object | - | Optional NATS shard groups, off when absent. Splits each listed per-event stream into count groups that tenants are placed across. Needs 2-5 groups on R1 streams with at least three broker servers, and cannot be combined with ha. Each listed stream reserves its full byte ceiling in every group. Once set, carry the block forward in every replacement values file: an upgrade that drops it, lowers count or removes a suffix is refused, because the groups may hold data. |
| `instance.config.infrastructure.nats.shardGroups.count` | integer | - | Total number of groups, counting the existing group zero (2-5). It cannot be lowered on upgrade. |
| `instance.config.infrastructure.nats.shardGroups.suffixes` | array | - | Per-event streams to split into groups: inbound-events, resolved-events, or both. With event-processing deployed, resolved-events can be sharded only when the instance is first installed, and its group count then stays fixed. A stream cannot be removed on upgrade. |
| `instance.config.infrastructure.nats.shardGroups.placementTags` | object | - | Broker placement per group, keyed by group number (0 to count-1). Each value is a one-element list naming the dc-nats pod that holds the group, and it must be that group's own pod (group 1 on dc-nats-1). A group left out is placed on its own pod. |
| `instance.config.infrastructure.nats.shardGroups.seed` | object | - | Set by dcctl for a sharding level; do not set it by hand. How many of the placement table's 64 vpartitions each group starts with, group by group, applied once when the instance is first installed and never again. |
| `instance.config.infrastructure.nats.shardGroups.seed.weights` | array | - | Vpartitions per group, one entry per group, each at least 1, summing to 64. |
| `instance.config.infrastructure.nats.mqttDeviceUplinks` | boolean | - | Whether a device may publish its own payload to its raw-payload MQTT topic, for the decoder on its device type's profile to read. Off by default. Turn it on only after every event-sources and device-management replica runs a release that knows the topic. |
| `instance.config.infrastructure.nats.streamDesignRate` | integer | `0` | Events a second the whole instance is expected to ingest at its peak, across tenants. The streams that carry one message per event (inbound-events, resolved-events, the device capture stream) are sized to hold at least this rate for streamRunwayMinutes. It is the rate the disk is sized for, not a rate limit. 0 sizes them by streamMaxBytes alone. |
| `instance.config.infrastructure.nats.streamRunwayMinutes` | integer | `15` | Minutes of events at streamDesignRate the per-event streams are sized to hold. Between 10 (the alerts that warn the runway is running out need that long to fire before the platform stops accepting events) and 10080, the 7 days after which the broker discards a message whatever the ceiling. 0 means 15. |
| `instance.config.infrastructure.nats.streamMaxBytes` | integer | `1073741824` | Byte ceiling of each high-volume stream, and the floor under the runway sizing. |
| `instance.config.infrastructure.nats.streamMaxBytesCold` | integer | `134217728` | Byte ceiling of each control-plane stream. Must not exceed streamMaxBytes. |
| `instance.config.infrastructure.nats.streamMaxMsgs` | integer | `5000000` | Message-count ceiling of each stream; raised for the per-event streams to hold the runway. |
| `image` | object | - | Container image selection for the platform's services. |
| `image.registry` | string | `"ghcr.io/devicechain-io"` | Registry and organisation the service images are pulled from; each area image is &lt;registry&gt;/&lt;area&gt;:&lt;tag&gt; unless the area sets its own image. |
| `image.tag` | string | `""` | Image tag for every service. Empty uses the chart's appVersion, which a release sets to the release tag, so a packaged chart deploys the matching images with no override. |
| `image.pullPolicy` | string | `"IfNotPresent"` | Kubernetes imagePullPolicy applied to every container. |
| `service` | object | - | The Service exposed for each functional area. |
| `service.port` | integer | `8080` | Public HTTP port every service listens on. It serves the GraphQL API; /healthz, /readyz, /startupz and /metrics are on the separate ops port 8083, which no route targets. |
| `eventSources` | object | - | Settings that belong to the event-sources area alone. |
| `eventSources.ingestMetering` | string | `"legacy"` | How event-sources meters a message against its tenant's ingest ceiling. legacy is the gate as it has always run. lagCredit meters fresh traffic at pod time with a measured reader-lag credit, so a short platform stall cannot shed a tenant that stayed within its ceiling, measured per replica from the broker's own delivery metadata. Rendered as the EVENT_SOURCES_INGEST_METERING environment variable, not as an instance configuration key. |
| `eventSources.deviceHttps` | object | - | Preview. An HTTPS address on which a device authenticates with its client certificate. Off while secretName is empty. |
| `eventSources.deviceHttps.secretName` | string | `""` | A kubernetes.io/tls Secret in the instance's namespace, holding the certificate devices verify this address by. Setting it opens the address. |
| `eventSources.deviceHttps.loadBalancer` | object | - | Settings of the LoadBalancer Service. |
| `eventSources.deviceHttps.loadBalancer.annotations` | object | `{}` | Annotations on the LoadBalancer Service (cloud-specific, for example an internal balancer). |
| `eventSources.deviceHttps.loadBalancer.sourceRanges` | array | `[]` | CIDRs allowed to reach the balancer. Empty allows any source. |
| `eventEnvelopesEnabled` | boolean | `false` | Restates whether either event-envelope switch is on, for the event-processing memory floor. Under instance.existingSecret the chart cannot read instance.config.infrastructure.messaging.envelopes, so dcctl sets this from the document it wrote. |
| `failedEventReplayEnabled` | boolean | `false` | Not used. Leave false. Failed-event replay is switched on with dcctl upgrade --failed-event-replay. |
| `failedEventReplayActivation` | string | `""` | The number of the current failed-event replay activation, or empty when replay is off. dcctl issues it after stopping device-management and event-management; do not set it by hand. |
| `metrics` | object | - | Prometheus integration. Metrics are served on the same HTTP port as GraphQL, at /metrics. `enabled` renders a ServiceMonitor per area and requires the Prometheus Operator CRDs; the other keys here are ignored while it is false. See the individual keys for the dashboards, alert rules and PodMonitors it gates. |
| `metrics.enabled` | boolean | `true` | Render one ServiceMonitor per enabled functional area, scraping /metrics on the named ops port. Requires the Prometheus Operator CRDs; set false on a cluster without them. |
| `metrics.grafanaDashboards` | boolean | `true` | Render one ConfigMap per bundled operations dashboard (event-processing and command-delivery today), labelled for the Grafana sidecar to import. Each board is this instance's own copy with its own uid and title. Set false on clusters that have the Prometheus Operator but no Grafana sidecar. Ignored when metrics.enabled is false. |
| `metrics.alerts` | boolean | `true` | Render the PrometheusRules for the platform's own services: event-processing, dead-letter and command-delivery rules, among others. Requires the Prometheus Operator CRDs. The database and replication rules are gated separately because they describe infrastructure this chart does not install. Ignored when metrics.enabled is false. |
| `metrics.natsPodMonitor` | boolean | `true` | Render a PodMonitor scraping the NATS broker's own exporter sidecar, for broker-side cluster health (routes, JetStream RAFT). It targets the namespace in instance.config.infrastructure.nats.hostname. Safe to leave on when the sidecar is absent (no targets are generated); set false for a broker this chart should not monitor. Ignored when metrics.enabled is false. |
| `metrics.natsBrokerHost` | string | `""` | The broker's &lt;service&gt;.&lt;namespace&gt; hostname, restated for the PodMonitor. Needed only with instance.existingSecret, where the chart cannot read instance.config and would otherwise derive the target namespace from its own default. |
| `metrics.databaseBackups` | boolean | `true` | Render the WAL-archiving and base-backup alerting rules. It must track whether the infrastructure actually archives, which is decided outside this chart: dcctl sets it from the database_backups_enabled OpenTofu output, and a hand-run install against an instance with backups off should set false. Left true with archiving off the rules load but can never fire. Ignored when metrics.enabled or metrics.alerts is false. |
| `metrics.databaseBackupSnapshots` | boolean | `false` | Declare that the databases take their daily base backup as a CSI volume snapshot, with a weekly base backup still going to the backup store. Renders the snapshot rules and moves the base-backup alert from 36 hours to 8.5 days. Like databaseBackups it must match what the infrastructure does; dcctl sets it from the database_backup_snapshot_class output. Ignored unless databaseBackups is on. |
| `metrics.databaseNamespace` | string | `"dc-system"` | Namespace the CloudNativePG database Clusters run in, where their archiver and backup metrics are exported and where their volumes are reported. It is not the instance's own namespace (dci-&lt;id&gt;): a rule scoped to that would select no series and never fire. It also gates the database volume-fullness rules, which are not behind databaseBackups. |
| `metrics.cnpgNamespace` | string | `"cnpg-system"` | Namespace the CloudNativePG operator and the Barman Cloud plugin run in (the database control plane, distinct from the databases). Gates both the control-plane alert rules and a diagnostic PodMonitor over the operator. Empty disables both; dcctl sets it from the cnpg_namespace OpenTofu output, which is null when the operator was not installed. Ignored when metrics.enabled is false; the rules also need metrics.alerts. |
| `replicas` | integer | `1` | Default replica count for each functional area's Deployment; an area overrides it with functionalAreas.&lt;area&gt;.replicas. |
| `rollingUpdate` | object | - | Rolling-update strategy for the area Deployments. The defaults (maxUnavailable 0, maxSurge 1) bring a Ready replacement up before an old pod is removed, so an upgrade keeps full capacity. |
| `rollingUpdate.maxUnavailable` | integer or string | `0` | Maximum pods that may be unavailable during a rollout, as a count or a percentage. Default 0. |
| `rollingUpdate.maxSurge` | integer or string | `1` | Maximum pods above the desired count during a rollout, as a count or a percentage. Default 1. |
| `terminationGracePeriodSeconds` | integer | `30` | Graceful-shutdown window in seconds. Rendered into the pod spec and into the instance config, where the services validate it against shutdownDrainSeconds and refuse to start if the drain leaves no room for the teardown that follows it. |
| `nodeLossTolerationSeconds` | integer or null | `30` | Seconds a pod tolerates its node being NotReady/unreachable before eviction. null leaves Kubernetes' 300s default. MUST be a bare integer, not a duration: `30s` would coerce to 0, which evicts every pod the instant a node is tainted. |
| `shutdownDrainSeconds` | integer | `5` | Readiness-drain window in seconds before a service tears down, written into the instance config as infrastructure.shutdown.drainSeconds. It may take at most half of terminationGracePeriodSeconds, because the drain only waits for endpoint removal to propagate and the teardown after it finishes in-flight work; a larger value is refused at startup. 0 skips the drain, which suits a single-instance run with no Service to be pulled out of. |
| `goMemLimitPercent` | integer | `0` | GOMEMLIMIT as a percentage of each container's own memory LIMIT. Go derives GOMAXPROCS from the cgroup CPU limit but does NOT derive GOMEMLIMIT from the memory limit. This is a CEILING against an OOMKill during a live-heap spike, not a footprint reduction — measurement found no heap reduction — so it defaults to 0 (off) at the top level. An area's own goMemLimitPercent wins over it, and the five event-path areas ship 75 under functionalAreas. Capped below 100 deliberately: the cgroup limit also covers goroutine stacks and runtime bookkeeping outside the Go heap, so aiming at the full limit OOMKills instead of collecting. |
| `gogc` | integer | `0` | GOGC for every area that sets none of its own. 0 (the default) leaves Go's default of 100. The five event-path areas set 400 themselves under functionalAreas. |
| `goMemLimit` | string | `""` | An explicit GOMEMLIMIT for every area, bypassing goMemLimitPercent. Go's own syntax (e.g. "192MiB"). Prefer the percentage — a pinned value keeps throttling a service whose memory limit was later raised. |
| `resources` | object | - | Default container resources for every area; an area's own functionalAreas.&lt;area&gt;.resources is merged over it key by key. Requests are mandatory and must not be empty, so pods are Burstable or Guaranteed rather than BestEffort QoS. |
| `resources.requests` | object | `{"cpu":"100m","memory":"128Mi"}` | Default resource requests (cpu, memory); must not be empty. |
| `resources.limits` | object | `{"cpu":"500m","memory":"256Mi"}` | Default resource limits (cpu, memory). |
| `useMeasuredRequests` | boolean | `true` | Apply each area's functionalAreas.&lt;area&gt;.measuredRequests (its CPU use at 6,000 events/s; event-processing's at 6,800) over the top-level resources.requests. dcctl install --compact sets false, so the top-level requests reach every area. |
| `claimReadinessCensus` | object | - | Opt-in writer census for control-admission readiness. Uses a dedicated user-management ServiceAccount. |
| `claimReadinessCensus.enabled` | boolean | `false` | Allow user-management to list pods for readiness. With a release catalogue it can also get individual pods and the dc-nats StatefulSet in the instance namespace, get nodes and their leases in kube-node-lease, and create TokenReviews. Needs Kubernetes 1.30 or newer. |
| `claimReadinessCensus.release` | string | `""` | The candidate release's image catalogue (canonical JSON), written by dcctl from its stamped release record. Not an operator setting. Empty: the census recognises no pod by image digest. |
| `zones3dPreview` | object | - | Preview opt-in for prism and corridor zones. |
| `zones3dPreview.enabled` | boolean | `false` | Accept prism and corridor zones. Turn it on in an upgrade of its own, after every device-management and event-processing pod runs a release that has it. |
| `outcomeIntentsPreview` | object | - | Preview opt-in for outcome intents. |
| `outcomeIntentsPreview.enabled` | boolean | `false` | Enable outcome intents after upgrading automation and device-management. Requires acting intents. |
| `areas3dPreview` | object | - | Preview opt-in for three-dimensional areas. |
| `areas3dPreview.enabled` | boolean | `false` | Accept geofences with a height range. Turn it on in an upgrade of its own, after every service runs v2.1 or later. |
| `buildingsPreview` | object | - | Preview opt-in for building models: floor plans, placed devices and floor pictures. |
| `buildingsPreview.enabled` | boolean | `false` | Serve buildings and floor pictures. Grants device-management permission to list pods in the instance namespace to check writers before changes. Snapshot bulk changes have a separate switch. Requires the instance object store, which device-management then mounts too. Before you turn it off, delete the drafts you do not want, which also removes their pictures; to clean up later, turn it on again. |
| `buildingsPreview.v2Writes` | boolean | `false` | Allow multi-floor plan writes. Requires buildingsPreview.enabled. Enable in a separate upgrade after every reader and recovery tool supports v2. |
| `buildingsPreview.v3Writes` | boolean | `false` | Allow writes of plans with equipment. Requires buildingsPreview.v2Writes. Enable in a separate upgrade after every reader and recovery tool supports v3. |
| `buildingsPreview.roomFences` | boolean | `false` | Let alarm rules use rooms of a published plan. Requires buildingsPreview.v3Writes and zones3dPreview.enabled. Enable in a separate upgrade after every device-management and event-processing pod and every recovery tool runs a release that has it. |
| `intentExecutionPreview` | object | - | Preview opt-in for intents that act on devices. |
| `intentExecutionPreview.enabled` | boolean | `false` | Let approved intents change the reviewed devices, in tenants that also allow it. Turn it on in an upgrade of its own, after every device-management and automation pod runs v2.1 or later. If device-management's extraEnv already sets DC_INTENT_EXECUTION_PREVIEW_ENABLED, that entry takes precedence. |
| `fleetMembershipPreview` | object | - | Preview opt-in for bulk changes of device group membership. |
| `fleetMembershipPreview.enabled` | boolean | `false` | Run bulk changes of kind groups.membership. Turn it on in an upgrade of its own, after every device-management pod runs v2.0 or later. If device-management's extraEnv already sets DC_FLEET_MEMBERSHIP_PREVIEW_ENABLED, that entry takes precedence. |
| `alarmOwnersPreview` | object | - | Preview opt-in for alarm owners. |
| `alarmOwnersPreview.enabled` | boolean | `false` | Enable alarm owner lookups in device-management and user-management together. Turn it on in a separate upgrade after every pod of both services runs v2.3 or later. |
| `delegatedAlarmAckPreview` | object | - | Preview opt-in for delegated alarm acknowledgement. |
| `delegatedAlarmAckPreview.enabled` | boolean | `false` | Let a customer's members propose alarm acknowledgements for a second person to approve. Turn it on in an upgrade of its own, after every user-management and device-management pod runs v2.0 or later. If user-management's extraEnv already sets DC_DELEGATED_ALARM_ACK_ENABLED, that entry takes precedence. |
| `fleetSnapshotScalePreview` | object | - | Preview opt-in for 100,000-target snapshot bulk changes. Runs device-management under a dedicated ServiceAccount that may list the instance namespace's pods. |
| `fleetSnapshotScalePreview.enabled` | boolean | `false` | Lift the 256-target snapshot planner cap on device-management, once every device-management pod runs the same image digest. |
| `automationPackagesPreview` | object | - | Preview opt-in for automation packages. |
| `automationPackagesPreview.enabled` | boolean | `false` | Let people export alarm rules as a file and apply such a file to another profile. Turn it on after every device-management and event-processing pod runs a release that has it. |
| `consoleAssistantPreview` | object | - | Preview opt-in for the Console assistant. |
| `consoleAssistantPreview.enabled` | boolean | `false` | Offer the Console assistant to tenants. A tenant administrator also turns it on, and the tenant needs a model and external AI consent. Turn it on in an upgrade of its own, after every ai-inference pod runs v2.3 or later. If ai-inference's extraEnv already sets DC_ASSISTANT_PREVIEW, that entry takes precedence. |
| `consoleAssistantProposalsPreview` | object | - | Preview opt-in for alarm proposals from the Console assistant. |
| `consoleAssistantProposalsPreview.enabled` | boolean | `false` | Let a member propose acknowledging an alarm from an answer of the Console assistant, for another person to approve. Keep it off until every user-management and device-management pod runs a release that has it, and turn it on in an upgrade of its own. If user-management's extraEnv already sets DC_ASSISTANT_PROPOSALS, that entry takes precedence. |
| `gatewayConfigPreview` | object | - | Preview opt-in for device configuration through a gateway. |
| `gatewayConfigPreview.enabled` | boolean | `false` | Deliver configuration to a device through its gateway. Keep it off until every device-management pod and every participating edge agent runs a release that has it. Turn it on in an upgrade of its own, before childConfiguration is set on an edge agent. |
| `liveAveragesPreview` | object | - | Preview opt-in for publishing averages over a time window. |
| `liveAveragesPreview.enabled` | boolean | `false` | Let people publish profiles whose calculated metrics average over a time window. Turn it on in an upgrade of its own, after every pod runs v2.2 or later. Turning it off refuses the next publish; averages that are already published keep running. |
| `usageReports` | object | - | Preview. Publish the instance's sealed daily usage per tenant to ConfigMaps in its namespace, for a provider to collect. |
| `usageReports.enabled` | boolean | `false` | Run event-management under a dedicated ServiceAccount that may get and patch the 62 usage ConfigMaps, and create the reader Role for the provider. |
| `serviceAccount` | object | - | The ServiceAccount the area Deployments run as, in place of the namespace's default one. |
| `serviceAccount.create` | boolean | `true` | Render a dedicated ServiceAccount for the release. The data-plane services never call the Kubernetes API. |
| `serviceAccount.name` | string | `""` | ServiceAccount name. Empty uses dc-&lt;instance.id&gt;. |
| `serviceAccount.annotations` | object | `{}` | Annotations on the ServiceAccount, for an IAM-role-for-service-accounts or workload-identity binding. |
| `serviceAccount.automountToken` | boolean | `false` | Mount the ServiceAccount API token into the pods. Default false, since the services do not use it. |
| `networkPolicy` | object | - | Optional egress NetworkPolicies for outbound-connectors and, when it is enabled, the automation area (DNS, user-management, device-management and the relational store only, no broker): a network-level second layer over the egress guard every tenant connector already dials through. Off by default. It only has effect on a CNI that enforces NetworkPolicy, and traffic it denies is dropped rather than refused, so a missing peer shows up as timeouts. The blocked address space is fixed in the template; the old blocked-range keys are rejected, and additionalAllowedCidrs is the way to permit a destination. |
| `networkPolicy.enabled` | boolean | `false` | Render the egress NetworkPolicies for outbound-connectors and, when enabled, automation; at least one of the two areas must be enabled. Check that your CNI enforces policy before treating it as a control. |
| `networkPolicy.infrastructureNamespaceSelector` | object | `{"devicechain.io/component":"infrastructure"}` | Labels selecting the namespace that holds NATS and PostgreSQL. The OpenTofu-created infrastructure namespace carries the default pair. If you brought your own, set the labels it actually has; an empty selector is refused at render time. |
| `networkPolicy.dnsNamespaceSelector` | object | `{"kubernetes.io/metadata.name":"kube-system"}` | Labels selecting the namespace that serves cluster DNS. The default matches kube-system on any cluster that labels namespaces with kubernetes.io/metadata.name (Kubernetes 1.21 and later). |
| `networkPolicy.additionalAllowedCidrs` | array | `[]` | Extra destinations to permit, as CIDRs. Two reasons to need it: a CNI that evaluates egress before service load-balancing, so Service ClusterIPs match no pod selector and must be allowed by their Service CIDR (kubeadm default 10.96.0.0/12), and a tenant's broker or webhook on a private address such as a peered VPC. Each entry opens that range for every tenant connector, so keep it as narrow as you can. It does not affect mail, which is notification-management's path. |
| `networkPolicy.externalConfigPorts` | object | - | Only for instance.existingSecret deployments: restates the NATS and relational-database ports the egress rule would otherwise read from instance.config, which the chart cannot see there. Both keys required when set. |
| `networkPolicy.externalConfigPorts.nats` | integer | - | NATS port for the egress rule. |
| `networkPolicy.externalConfigPorts.rdb` | integer | - | Relational-database port for the egress rule. |
| `podDisruptionBudget` | object | - | PodDisruptionBudget per area, so a node drain cannot evict every replica at once. Emitted only for areas with more than one replica, since a budget on a single replica would block voluntary drains. Set exactly one of minAvailable and maxUnavailable. |
| `podDisruptionBudget.enabled` | boolean | `true` | Render the PodDisruptionBudgets. |
| `podDisruptionBudget.minAvailable` | integer or string | `""` | Minimum pods that must stay available, as a count or percentage. Leave empty when using maxUnavailable. |
| `podDisruptionBudget.maxUnavailable` | integer or string | `1` | Maximum pods that may be unavailable, as a count or percentage. Leave empty when using minAvailable. |
| `startupProbe` | object | - | Startup probe on /readyz, or on /startupz for an area that takes readiness holds (it answers as /readyz does but ignores them, so a hold never restarts a pod). It gives a slow cold start (identity keys, database) up to periodSeconds times failureThreshold to come up before the liveness probe can act. |
| `startupProbe.periodSeconds` | integer | `5` | Seconds between startup probe attempts. |
| `startupProbe.failureThreshold` | integer | `30` | Consecutive startup probe failures before the container is restarted. |
| `livenessProbe` | object | - | Liveness probe on /healthz. Readiness gates Service endpoints on /readyz separately. |
| `livenessProbe.failureThreshold` | integer | `6` | Consecutive liveness failures before the container is restarted; kept high so a transient blip does not kill a healthy pod. |
| `podSecurityContext` | object | see values.yaml | Pod-level securityContext. The hardened defaults run the workload as the non-root uid 65532 with the RuntimeDefault seccomp profile; relax them only if you build images that need to run as root. |
| `securityContext` | object | see values.yaml | Container-level securityContext. The hardened defaults drop all Linux capabilities, forbid privilege escalation and use a read-only root filesystem; the service images are static binaries that write nothing to the root filesystem. |
| `mqttExposure` | object | - | Exposure of the platform MQTT broker to devices outside the cluster. Off by default. Plaintext MQTT is never exposed: the broker terminates TLS itself, and both modes carry it through untouched on port 8883. |
| `mqttExposure.mode` | string | `"none"` | none exposes nothing. gateway renders a TLSRoute in Passthrough mode on the instance Gateway's 8883 listener, routed by the SNI name in host. loadbalancer renders a Service of type LoadBalancer for 8883 to the broker pods. |
| `mqttExposure.host` | string | `""` | The DNS name devices dial; the Gateway routes by it and the broker's certificate must carry it. Required unless mode is none. |
| `mqttExposure.brokerTLSConfirmed` | boolean | `false` | States that the broker terminates TLS. Required to expose MQTT when instance.existingSecret is set, because the chart then cannot read the broker's TLS setting; without it the chart refuses. dcctl sets it from the broker's own infrastructure outputs. Ignored without existingSecret, where instance.config.infrastructure.nats.tls.enabled decides. |
| `mqttExposure.loadBalancer` | object | - | Settings for loadbalancer mode. |
| `mqttExposure.loadBalancer.annotations` | object | `{}` | Annotations on the LoadBalancer Service (cloud-specific, for example an internal balancer). |
| `mqttExposure.loadBalancer.sourceRanges` | array | `[]` | CIDRs allowed to reach the balancer. Empty allows any source. |
| `mqttWebSocket` | object | - | MQTT over WebSocket on the instance Gateway. Preview: may change in a minor release. |
| `mqttWebSocket.enabled` | boolean | `false` | Route WSS on the exact path /mqtt to the private broker Service. Enable the broker listener first and set its origin to the instance HTTPS origin. |
| `ingress` | object | - | Optional routing + cert-manager TLS exposing the GraphQL/HTTP surface: a Gateway API Gateway with HTTPRoutes. Requires the OpenTofu controller + cert-manager. |
| `ingress.enabled` | boolean | `false` | Render the routing objects: the API, the well-known discovery route and the web console. Each enabled area is reachable at https://&lt;host&gt;/api/&lt;area&gt;/graphql and the console at https://&lt;host&gt;/. |
| `ingress.removeLegacyRoutes` | boolean | `false` | Acknowledge that this release can delete old Ingress objects. When false, an upgrade with live cluster access stops if it finds legacy Ingress objects. Renders without a cluster lookup, such as `helm template` and client-side dry runs, skip this check. A tool that prunes can still delete the old routes. Move traffic to the Gateway before applying with pruning. `dcctl upgrade --drop-legacy-ingress` sets this value after checking the Gateway. |
| `ingress.controller` | string | `"gateway"` | The front end that serves the host: gateway renders a Gateway API Gateway and HTTPRoutes for any conformant controller. It is the only front end; the Ingress objects for ingress-nginx were removed in v2.0. |
| `ingress.gateway` | object | - | The Gateway API front end. |
| `ingress.gateway.className` | string | `"traefik"` | GatewayClass the controller registered (the OpenTofu gateway_class). |
| `ingress.gateway.annotations` | object | `{}` | Annotations merged onto the Gateway, after the cert-manager issuer annotation. |
| `ingress.gateway.tlsSecretName` | string | `""` | The certificate Secret the Gateway's https listener names; empty is ingress.tls.secretName. |
| `ingress.host` | string | `"devicechain.local"` | Host name the routes serve. The chart renders the API (https://&lt;host&gt;/api/&lt;area&gt;/graphql), the well-known discovery route for OAuth and MCP, and the web console (https://&lt;host&gt;/). |
| `ingress.tls` | object | - | TLS for the Gateway, using cert-manager. |
| `ingress.tls.enabled` | boolean | `true` | Terminate TLS at the Gateway. |
| `ingress.tls.selfSigned` | boolean | `true` | Render a self-signed certificate authority (a cert-manager Issuer chain) in the instance namespace: browsers do not trust it, but clients can trust its CA, which is ca.crt in the certificate's Secret. For development. For real certificates set false and name a ClusterIssuer in clusterIssuer. |
| `ingress.tls.issuerName` | string | `"devicechain-selfsigned"` | Base name of the Issuers the chart renders when selfSigned is true. The Issuer named &lt;issuerName&gt;-signer signs the host certificate, and the Gateway names it for issuance. |
| `ingress.tls.clusterIssuer` | string | `""` | Name of an existing cert-manager ClusterIssuer (for example a Let's Encrypt ACME issuer) to request certificates from. Used when selfSigned is false. |
| `ingress.tls.secretName` | string | `"devicechain-tls"` | Name of the Secret that holds the TLS certificate. |
| `brokerAdmin` | object | - | The broker administrator: the pre-install/pre-upgrade hook Job that alone creates and reconciles the platform's JetStream streams and KV buckets. Services only verify them. |
| `brokerAdmin.enabled` | boolean | `true` | Run the broker administrator as a hook Job. Disable only if the installation creates and reconciles the broker's streams and buckets itself; services still verify them. |
| `brokerAdmin.image` | string | `""` | Full image reference for the broker administrator, overriding &lt;image.registry&gt;/dc-broker-admin:&lt;image.tag&gt;. |
| `brokerAdmin.activeDeadlineSeconds` | integer | `540` | How long the whole reconcile may take, including waiting for a stream created under an older retention to be drained before it is recreated. |
| `brokerAdmin.backoffLimit` | integer | `1` | How many times a failed attempt is retried before the Job, and so the release, fails. |
| `brokerAdmin.mqtt5Preview` | boolean | `false` | Set by dcctl when the MQTT 5 Preview is activated: the Job also creates and verifies the Preview's work queues, their readers and the worker heartbeat bucket, over its own login from the Secret dci-&lt;id&gt;-nats-mqtt5-ops. Do not set it by hand. |
| `brokerAdmin.allowCeilingShrink` | boolean | `false` | Let the administrator lower the byte or message ceiling of inbound-events, resolved-events or the device capture stream below what the stream holds. That discards its oldest messages at once, read or not, including replay history and events devices were told were accepted, so it is refused unless this is set. Set it for the one upgrade that deliberately shortens the runway, then unset it. |
| `brokerAdmin.resources` | object | see values.yaml | Resource requests and limits for the Job's container. |
| `areaMigration` | object | - | An area's migration Job: the pre-install/pre-upgrade hook that applies the schema of an area whose serving pods sign in as a login of their own (today automation), signed in as the instance's login, and grants that area's login exactly what it may do. Rendered only when such an area is enabled. |
| `areaMigration.activeDeadlineSeconds` | integer | `540` | How long the whole migration may take, including waiting for the relational store to accept connections. |
| `areaMigration.backoffLimit` | integer | `1` | How many times a failed attempt is retried before the Job, and so the release, fails. Every attempt re-applies only what is not applied yet. |
| `areaMigration.resources` | object | see values.yaml | Resource requests and limits for the Job's container. |
| `frontend` | object | - | The web console workload: a static nginx SPA served at the ingress root. Disable for headless/ingest-only instances. |
| `frontend.enabled` | boolean | `true` | Deploy the web console. Disable for headless or ingest-only instances. |
| `frontend.image` | object | - | Console image override. By default the image is &lt;image.registry&gt;/frontend:&lt;image.tag&gt;. |
| `frontend.image.repository` | string | `""` | Full image repository for the console, overriding the registry-derived default. |
| `frontend.image.tag` | string | `""` | Console image tag, overriding image.tag. |
| `frontend.replicas` | integer | `1` | Replica count for the console Deployment. |
| `frontend.resources` | object | see values.yaml | Container resources for the console, a small static nginx image. |
| `blobStorage` | object | - | Kubernetes volume wiring for the filesystem object store (instance.config.infrastructure.blob.backend set to filesystem). Creates and mounts the PVC that backs instance.config.infrastructure.blob.directory, which today holds branding logos. Enabling persistence with the s3 backend fails the render. |
| `blobStorage.s3` | object | - | Credentials for the s3 object store. |
| `blobStorage.s3.credentialsChecksum` | string | `""` | A digest of the credentials the Secret holds, stamped on the pods that read them so a rotated key rolls the pods (a secretKeyRef is read once, at container start). dcctl sets it. |
| `blobStorage.s3.credentialsSecret` | string | `""` | Name of a Secret in the instance namespace holding AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, projected into the environment of every area in mountAreas for the s3 backend. Empty leaves the AWS credential chain to the pod's own identity (IRSA, an instance profile). |
| `blobStorage.persistence` | object | - | The PersistentVolumeClaim that backs the filesystem object store. |
| `blobStorage.persistence.enabled` | boolean | `false` | Create a PersistentVolumeClaim for the filesystem store and mount it into the consuming areas. Requires the filesystem backend and a resolved mount path. |
| `blobStorage.persistence.existingClaim` | string | `""` | Name of a pre-created PVC to use instead of having the chart create one (for example an RWX claim provisioned elsewhere). When set, size, accessModes and storageClass are ignored and no PVC is rendered, but the volume is still mounted into mountAreas. |
| `blobStorage.persistence.mountPath` | string | `""` | Volume mount path; defaults to blob.directory (must match it). Set only when the instance config is supplied via instance.existingSecret and the chart cannot read blob.directory. |
| `blobStorage.persistence.accessModes` | array | `["ReadWriteOnce"]` | PVC access modes. ReadWriteOnce suits a single replica; for more than one replica of a consuming area use ReadWriteMany with an RWX-capable storage class, or the s3 backend. |
| `blobStorage.persistence.colocate` | boolean | `false` | Schedule every pod that mounts the claim onto one node (a required pod affinity on kubernetes.io/hostname), which a ReadWriteOnce claim needs when more than one pod mounts it. For single-node clusters; elsewhere use ReadWriteMany or the s3 backend. |
| `blobStorage.persistence.size` | string | `"5Gi"` | Requested PVC size. |
| `blobStorage.persistence.storageClass` | string | `""` | StorageClass for the PVC. Empty uses the cluster default; set an RWX-capable class for multi-replica use; "-" selects no storage class, for a statically provisioned volume. |
| `blobStorage.persistence.annotations` | object | `{}` | Extra annotations merged onto the PVC (for example a backup policy). |
| `blobStorage.mountAreas` | array | `["user-management","update-management"]` | Functional areas that mount the blob volume at the store directory (default: user-management and update-management). |
| `functionalAreas` | object | see values.yaml | Per-functional-area settings, keyed by area name (user-management, device-management, event-sources and so on). Only enabled areas are rendered. Every key an area may set is listed under functionalAreas.&lt;area&gt;. |
| `functionalAreas.<area>.parquetExport` | object | - | event-management only. Preview export to operator-approved storage. |
| `functionalAreas.<area>.parquetExport.enabled` | boolean | - | Enable only after every event-management pod runs a release with Parquet export. Off by default. |
| `functionalAreas.<area>.parquetExport.hosts` | array | - | Exact HTTPS hosts with optional ports. At least one is required when enabled. |
| `functionalAreas.<area>.serviceTokenCeilingMode` | string | - | user-management only. Startup mode for shared-secret service-token mints: observe counts all verdicts and preserves issuance; enforce refuses requests outside the caller's authority ceiling before signing. |
| `functionalAreas.<area>.unscopedClientCredentials` | string | - | Bridge setting for v1.18 user-management pods. Set enforce and finish the v1.18 rollout before upgrading to v2.0. v2.0 pods always refuse resource-bound client_credentials requests without a scope with invalid_scope. |
| `functionalAreas.<area>.evidenceSpoolMiB` | integer | - | device-management only. Size, in MiB, of the disk-backed emptyDir that a signed bulk-change evidence download is staged in before its first byte is sent (the root filesystem stays read-only). The 288 MiB minimum covers two 128 MiB downloads plus 32 MiB for filesystem overhead. Quota accounting counts unlinked files while they are open, and exceeding the emptyDir size limit can evict the pod. |
| `functionalAreas.<area>.smsPreview` | object | - | notification-management only. Preview settings for alarm text messages. |
| `functionalAreas.<area>.smsPreview.tenants` | object | - | Map of tenant tokens to an HTTPS provider origin and dailyLimit for the UTC day. Empty disables SMS. |
| `functionalAreas.<area>.smsPreview.tenants.<area>.origin` | string | - | Approved HTTPS provider address for this tenant, without a path or credentials. |
| `functionalAreas.<area>.smsPreview.tenants.<area>.dailyLimit` | integer | - | Maximum texts the tenant may reserve in one UTC day. |
| `functionalAreas.<area>.boardReports` | object | - | notification-management only. Opt-in settings for board reports (Preview): a published dashboard sent by email on a schedule. |
| `functionalAreas.<area>.boardReports.tenants` | array | - | Tenant tokens allowed to save board reports. An empty list leaves them off. notification-management and user-management both read the list. A tenant taken off it keeps its reports, and can still pause and delete them. |
| `functionalAreas.<area>.shareLinks` | object | - | dashboard-management only. Opt-in settings for public dashboard share links. |
| `functionalAreas.<area>.shareLinks.tenants` | array | - | Tenant tokens allowed to use public dashboard share links. An empty list leaves them off. If extraEnv already sets DC_DASHBOARD_SHARE_LINK_TENANTS, that entry takes precedence. |
| `functionalAreas.<area>.shareLinks.epoch` | string | - | Key epoch of the share links. A new value ends every link issued under the previous one, for example after restoring a backup. 1 to 16 characters of 0-9 and a-z; quote a number. Empty is the same as 1. If extraEnv already sets DC_DASHBOARD_SHARE_LINK_EPOCH, that entry takes precedence. |
| `functionalAreas.<area>.image` | string | - | Full image reference for this area, overriding &lt;image.registry&gt;/&lt;area&gt;:&lt;image.tag&gt;. |
| `functionalAreas.<area>.imageIndex` | string | - | Base64 of the exact image index bytes supplied by dcctl. The operator verifies them against the Pod image digest before accepting a platform manifest. |
| `functionalAreas.<area>.replicas` | integer | - | Replica count for this area, overriding the top-level replicas. |
| `functionalAreas.<area>.strategy` | string | - | Deployment rollout strategy for this area: RollingUpdate (the default) or Recreate, which stops every old pod before starting a new one. The template refuses Recreate above one replica, except for notification-management, which always uses Recreate whatever this value says: it migrates its tables at startup, so its old pods must stop before a new one starts, and every rollout of that area pauses notifications. event-processing ships with Recreate and is the one stateful single-owner area that may run more than one replica: the extras are warm standbys arbitrated by a partition lease, and running them means setting RollingUpdate as well. sparkplug-ingest, lwm2m-ingest and mcp are held at one serving pod regardless of strategy, because they own a broker session, a UDP socket or in-memory client sessions respectively. For those three the template also refuses RollingUpdate unless rollingUpdate.maxSurge is 0, since a surging rollout briefly runs two serving pods. |
| `functionalAreas.<area>.resources` | object | - | Container resources for this area, merged key by key over the top-level resources: set only the keys that differ (e.g. limits.cpu). A request above the merged limit is refused at render. |
| `functionalAreas.<area>.resources.requests` | object | - | Resource requests for this area, merged over the top-level requests. |
| `functionalAreas.<area>.resources.limits` | object | - | Resource limits for this area, merged over the top-level limits. |
| `functionalAreas.<area>.resources.claims` | array | - | Core-v1 resource claims (dynamic resource allocation) for this area's container. |
| `functionalAreas.<area>.goMemLimitPercent` | integer | - | GOMEMLIMIT as a percentage of this area's own memory LIMIT, overriding the top-level goMemLimitPercent (0 turns it off for this area). The five event-path areas ship 75. |
| `functionalAreas.<area>.memoryLimitFloor` | string or number | - | The chart's default memory limit for a service that needs more than the top-level one: used only when the merged limit is lower and the area sets no memory limit of its own. Shipped on device-management (768Mi) and event-processing (384Mi). |
| `functionalAreas.<area>.memoryLimitFloorWithEnvelopes` | string or number | - | A higher memory-limit floor that replaces memoryLimitFloor while either instance.config.infrastructure.messaging.envelopes switch (resolved, inbound) is on. Same rules as memoryLimitFloor. Shipped on event-processing (768Mi). |
| `functionalAreas.<area>.gogc` | integer | - | GOGC for this area only, overriding the top-level gogc (0 leaves Go's default of 100). The five event-path areas ship 400. |
| `functionalAreas.<area>.goMemLimit` | string | - | GOMEMLIMIT for this area only, overriding the derivation. Use for a service whose working set genuinely differs (e.g. event-processing holds more live state than the CRUD areas). |
| `functionalAreas.<area>.config` | object | - | This area's own configuration, written to the dct-&lt;id&gt;-config object and mounted at /etc/dct-config/&lt;area&gt;. Empty means the service applies its typed defaults; an unknown key stops the service at startup. |
| `functionalAreas.<area>.config.security` | object | - | lwm2m-ingest: the DTLS listener settings and the device identities. |
| `functionalAreas.<area>.config.security.identities` | array | - | lwm2m-ingest: one binding per pre-shared-key or certificate identity. dcctl writes these from --lwm2m-identities. |
| `functionalAreas.<area>.config.security.identities[].deviceTypeToken` | string | - | The device type stamped on a device that autoRegister creates. When set, it must be a valid token: a letter or digit, then letters, digits, hyphens or underscores. The service refuses any other value at startup. |
| `functionalAreas.<area>.config.alarmCycleRetentionDays` | integer | - | device-management only. Retain alarm history for this many days after clearance. Open cycles do not expire. Omitted or 0 uses 30. Requires v2.0 or later; v1.18 does not know this key. |
| `functionalAreas.<area>.config.ingestRateLimit` | object | - | event-sources, lwm2m-ingest and sparkplug-ingest: the platform-default per-tenant ingest ceiling. A tenant's tier overrides it. |
| `functionalAreas.<area>.config.ingestRateLimit.readingsPerSecond` | number | - | Sustained per-tenant ingest rate, in readings per second. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.ingestRateLimit.burst` | integer | - | Burst allowance for the ingest ceiling, in readings. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.ingestRateLimit.deviceShare` | number | - | event-sources only: the fraction of its tenant's ceiling one device may use on the platform broker, so one device cannot shed its tenant's other devices. Absent takes the service default of 0.5; 1 lets a device use the whole ceiling. Any value above 0 and up to 1; anything else is refused here and by the service at startup. Set it only once every event-sources pod runs a release that knows it. |
| `functionalAreas.<area>.config.defaultCommandTtlSeconds` | integer | - | command-delivery: the time-to-live, in seconds, stamped on a command created without one. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.heldCommandCeiling` | integer | - | command-delivery: the per-tenant bound on withheld commands when no tenant or tier ceiling applies. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.sweepIntervalSeconds` | integer | - | command-delivery: how often, in seconds, the expiry and delivery sweep runs. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.maxDispatchFailures` | integer | - | command-delivery: how many failed dispatches a command may accumulate before it is marked failed. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.deliveryMachineryReserve` | number | - | command-delivery: the fraction of the held-command ceiling reserved for the platform's own delivery. 0 or absent takes the service default; a negative value is refused here and by the service at startup. |
| `functionalAreas.<area>.config.deadLetters` | object | - | user-management: the stored dead-letter record's retention. Unset settings take the service defaults. |
| `functionalAreas.<area>.config.deadLetters.retentionDays` | integer | - | user-management: how many days a stored dead letter is kept. 0 or absent takes the service default (30); the service also refuses 1 to 7, since the dead-letter stream itself ages out at 7 days. A negative value, or one above 106751 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.deadLetters.sweepSeconds` | integer | - | user-management: how often, in seconds, the retention sweep runs. 0 or absent takes the service default (3600); a negative value turns the sweep off. A value above 9223372036 is refused here and by the service at startup. |
| `functionalAreas.<area>.config.tenantPurge` | object | - | user-management: the tenant-purge coordinator's timing. Unset settings take the service defaults. |
| `functionalAreas.<area>.config.tenantPurge.intervalSeconds` | integer | - | user-management: how often, in seconds, the tenant-purge coordinator runs a pass. 0 or absent takes the service default (60); a negative value turns the coordinator off. A value above 9223372036 (the longest a duration can hold) is refused here and by the service at startup. |
| `functionalAreas.<area>.config.tenantPurge.settleSeconds` | integer | - | user-management: how long, in seconds, every store must stay clean before a tenant purge completes. 0 or absent takes the service default (300); a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. The service also refuses a value that does not clear the broker's retained-message cache window. |
| `functionalAreas.<area>.config.tenantPurge.tokenHoldSeconds` | integer | - | user-management: how long, in seconds, the purge waits for pre-deletion credentials to expire. 0 or absent takes the service default (43200); a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.presence` | object | - | sparkplug-ingest: how a connected Host re-checks its asserted-active devices. Unset settings take the service defaults. |
| `functionalAreas.<area>.config.presence.probeSeconds` | integer | - | sparkplug-ingest: how often, in seconds, a connected Host re-checks its asserted-active devices. 0 or absent takes the service default (1800); the service also refuses a written value below 60. A negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.presence.probeWindowSeconds` | integer | - | sparkplug-ingest: how long, in seconds, a probe waits for a node to answer before declaring its still-silent devices disconnected. 0 or absent takes the service default (10); the service also refuses a written value below 5 or at or above the probe interval. A negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.auth` | object | - | user-management: authentication settings. Only the token-lifetime and signing-key keys below are checked here; the service checks the rest at startup. |
| `functionalAreas.<area>.config.auth.accessTokenTtlSeconds` | integer | - | user-management: how long, in seconds, an access token stays valid. 0 or absent takes the service default (900); a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.auth.refreshTokenTtlSeconds` | integer | - | user-management: how long, in seconds, a refresh token stays valid. 0 or absent takes the service default (604800); a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.auth.signingKeyMaxAgeDays` | integer | - | user-management: rotate the token signing key while running once it is older than this many days, after a 15-minute startup grace. Replicas follow new keys within 30 seconds. 0 or absent turns age-based rotation off; a negative value, or one above 106751, is refused here and by the service at startup. |
| `functionalAreas.<area>.config.auth.signingKeyRetentionDays` | integer | - | user-management: how many days a rotated-out signing key stays published so the tokens it signed keep verifying. 0 or absent takes the service default (8); a negative value, or one above 106751, is refused here and by the service at startup. With signingKeyMaxAgeDays above 0, a retention shorter than auth.refreshTokenTtlSeconds is refused by the service at startup. |
| `functionalAreas.<area>.config.updates` | object | - | update-management: the over-the-air update settings. Unset settings take the service defaults. |
| `functionalAreas.<area>.config.updates.sweepIntervalSeconds` | integer | - | update-management: how often, in seconds, the deadline sweep looks for stalled update attempts. 0 or absent takes the service default; a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.updates.deadlines` | object | - | update-management: how long, in seconds, each phase of an update may go without a device report. |
| `functionalAreas.<area>.config.updates.deadlines.acknowledgeSeconds` | integer | - | update-management: how long, in seconds, QUEUED and INITIATED attempts may wait for an offline device to return. 0 or absent takes the service default; a negative value, or one above 9223372036, is refused here and by the service at startup. |
| `functionalAreas.<area>.config.updates.deadlines.downloadSeconds` | integer | - | update-management: how long, in seconds, DOWNLOADING and DOWNLOADED attempts may go since the last progress report. 0 or absent takes the service default; a negative value, or one above 9223372036, is refused here and by the service at startup. |
| `functionalAreas.<area>.config.updates.deadlines.verifySeconds` | integer | - | update-management: how long, in seconds, VERIFIED attempts may go without a device report. 0 or absent takes the service default; a negative value, or one above 9223372036, is refused here and by the service at startup. |
| `functionalAreas.<area>.config.updates.deadlines.installSeconds` | integer | - | update-management: how long, in seconds, UPDATING attempts may go without a device report; silence becomes UNKNOWN rather than failure. 0 or absent takes the service default; a negative value, or one above 9223372036, is refused here and by the service at startup. |
| `functionalAreas.<area>.config.updates.deadlines.confirmSeconds` | integer | - | update-management: how long, in seconds, REBOOTING attempts may go without a device report; silence becomes UNKNOWN rather than failure. 0 or absent takes the service default; a negative value, or one above 9223372036, is refused here and by the service at startup. |
| `functionalAreas.<area>.config.deliverySeconds` | integer | - | notification-management: how long, in seconds, a single channel delivery attempt (one SMTP send or webhook POST) may take. 0 or absent takes the service default; a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.stateRetentionSeconds` | integer | - | notification-management: how long, in seconds, resolved per-alarm notification state is kept before the retention sweep prunes it. 0 or absent takes the service default; a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.attemptRetentionSeconds` | integer | - | notification-management: how long, in seconds, a delivery-ledger row recording one channel delivery attempt is kept before the retention sweep deletes it. 0 or absent takes the service default; a negative value, or one above 9223372036 (the longest a duration can hold), is refused here and by the service at startup. |
| `functionalAreas.<area>.config.retentionSweepSeconds` | integer | - | notification-management: how often, in seconds, the retention sweep runs. 0 or absent takes the service default; a negative value turns the sweep off. A value above 9223372036 (the longest a duration can hold) is refused here and by the service at startup. |
| `functionalAreas.<area>.config.escalationSweepSeconds` | integer | - | notification-management: how often, in seconds, the escalation scheduler checks open alarms for due re-notification. 0 or absent takes the service default; a negative value turns timed escalation off, so alarms re-page only on event transitions; notifications held for quiet hours or a suppression window, and pending clear notifications, are still sent on a one-minute check. A value above 9223372036 (the longest a duration can hold) is refused here and by the service at startup. |
| `functionalAreas.<area>.extraPorts` | array | - | Extra Service/container ports for this area beyond the 8080 graphql port (e.g. event-sources HTTP device ingest on 8081). Port names must be &lt;=15 chars per Kubernetes. |
| `functionalAreas.<area>.extraPorts[].name` | string | - | Port name; at most 15 characters, per Kubernetes. |
| `functionalAreas.<area>.extraPorts[].port` | integer | - | Port number, 1 to 65535. |
| `functionalAreas.<area>.extraPorts[].protocol` | string | - | Port protocol; defaults to TCP. lwm2m-ingest sets UDP for its CoAPS port. |
| `functionalAreas.<area>.credentialsChecksum` | string | - | A stamp, salted per instance and derived from the version of the credentials Secret dcctl writes for this area outside the release (sparkplug-ingest's broker passwords, lwm2m-ingest's pre-shared keys). It is set on the area's pod template so a rotated credential rolls the pods; the credential, or anything computed from it, is never a value. Set by dcctl. |
| `functionalAreas.<area>.serverCertificateSecret` | string | - | lwm2m-ingest, Preview: a kubernetes.io/tls Secret in the instance's namespace, with an ECDSA key, that the service presents to devices that authenticate with a client certificate. Empty serves pre-shared keys alone. |
| `functionalAreas.<area>.extraEnv` | array | - | Extra container environment variables for this area, passed through verbatim as core-v1 EnvVar entries. Used to project a Secret into an env var — e.g. sparkplug-ingest reads each per-tenant broker password from the env var its source's broker.passwordEnv names, so an operator sets an entry here with valueFrom.secretKeyRef. |
| `functionalAreas.<area>.extraEnv[].name` | string | - | Environment variable name. A name starting with DC_RDB_ is refused in every area: those variables carry an area's own database login, which the chart projects from that area's Secret. |
| `functionalAreas.<area>.extraEnv[].value` | string | - | Literal value. Use valueFrom instead to project a Secret. |
| `functionalAreas.<area>.extraEnv[].valueFrom` | object | - | Core-v1 EnvVarSource, for example a secretKeyRef. |
| `functionalAreas.<area>.measuredRequests` | object | - | CPU request: the area's measured use at 6,000 events/s (event-processing: at 6,800), applied over the top-level resources.requests while useMeasuredRequests is true. The area's own resources.requests wins over it. |
| `functionalAreas.<area>.measuredRequests.cpu` | string or number | - | CPU request, as a Kubernetes quantity or a number of cores. |
| `functionalAreas.<area>.avoidEventStorePrimary` | boolean | - | Prefer (never require) a node that is not running this instance's event-store primary. |
| `functionalAreas.<area>.eventPathSpread` | boolean | - | Prefer (never require) a node running fewer of this instance's event-path services: every area with this set counts. Shipped on device-management, event-management, device-state, event-sources and event-processing. Above one replica, also prefers a node not running another of this area's own pods; off keeps the cluster's default spread instead. |
| `functionalAreas.<area>.profiler` | object | - | Opt-in profiling listener for this area: Go runtime profiles (CPU, heap, goroutines, execution trace) on a port of its own, never on the Service or the ingress. Off by default. Turning it on restarts this area's pods only. |
| `functionalAreas.<area>.profiler.enabled` | boolean | - | Serve profiles from this area's pods. Default false. |
| `functionalAreas.<area>.profiler.address` | string | - | IP address and port the listener binds. Default 127.0.0.1:6060, the pod's loopback address, reachable only with kubectl port-forward. Any other address is reachable by anything that can reach the pod, without authentication. |
| `functionalAreas.<area>.profiler.blockRate` | integer | - | Turn on block-profile sampling for a profiling run: nanoseconds blocked per sampled event (1 samples every event). 0 (default) leaves the block profile off. Needs enabled: true. |
| `functionalAreas.<area>.profiler.mutexFraction` | integer | - | Turn on mutex-profile sampling for a profiling run: sample 1 in this many contended events. 0 (default) leaves the mutex profile off. Needs enabled: true. |
<!-- values:end -->

### Opt-in NATS shard groups

After this release has rolled to every service replica,
`dcctl upgrade ... --values shard-groups.yaml` can opt the ingest streams into tenant
placement. The setting is absent by default:

```yaml
instance:
  config:
    infrastructure:
      nats:
        shardGroups:
          count: 3
          suffixes: [inbound-events]
```

This install path supports 2-5 groups with R1 streams (`--ha` is refused). dcctl
provisions three or five broker servers and preserves the values on upgrades.
The chart derives placement tags `dc-nats-0`, `dc-nats-1`, and so on; group zero
keeps its existing stream and subject names. Each broker advertises its own
server name as a tag. Explicit placement tags must match those pod names.
An operator using OpenTofu directly sets `nats_shard_groups` in the instance root
(or `shard_groups` on the NATS module) and provisions at least that many servers.
The broker's default release name is `dc-nats`; a custom broker must supply
matching server tags and placement configuration itself.

Group streams reserve their full byte ceilings independently. Grow the JetStream
volume before enabling them if dcctl's reservation check refuses the setting.
Tenant placement must also be populated: an unplaced tenant's publish is refused.
Keep the block absent until all old service pods have finished rolling; older
builds reject the new configuration key.

The default profile currently supports sharding `inbound-events` only. Sharding
`resolved-events` is refused while device-state or event-processing is deployed:
those consumers still read only group zero. A deployment consisting of the
ingest-only profile plus event-management has group readers for both streams.
