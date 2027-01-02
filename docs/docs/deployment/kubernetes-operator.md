---
sidebar_position: 3
title: Deployment & Operator
---

# Deployment & Operator

DeviceChain deploys in two layers, and a `dcctl` command puts each one in place:

- **`dcctl install`** prepares the **cluster**. It installs the prerequisites every instance
  shares, plus the Kubernetes **operator** (built with controller-runtime) and its resource
  definitions. It knows nothing about any particular instance.
- **`dcctl bootstrap`** creates an **instance**. It writes a cluster-scoped **`Instance`**
  resource declaring what it is about to build, and the **Helm chart** renders that instance's
  workloads.

The operator watches the `Instance` resource. Tenants are not part of its work: they are
control-plane database records (see [Custom resources](#custom-resources)).

:::note Status
Available: the Helm chart renders the per-service workloads and config, and `dcctl bootstrap`
and `dcctl upgrade` drive an instance's lifecycle. The operator observes the `Instance`
resource and writes what it observes of the instance's workloads into the resource's
[status](#instance-status). Its one other job is on a cluster installed with
[`--backup-snapshot-class`](./bootstrap.md#snapshot-base-backups): every ten minutes it deletes
the databases' volume-snapshot base backups that have left their recovery window, which
CloudNativePG does not do. Planned, not started: per-environment Kustomize overlays.
:::

`kubectl get dci` answers "is it up, and at which version" without reading the workloads:

```text
NAME   PROVIDER   CLUSTER           PROFILE   REQUESTED   OPERATION   READY   RUNNING   AGE
prod   local      kind-devicechain  default   v1.0.3      Ready       True    v1.0.3    12d
```

## Using dcctl {#deploying-with-helm}

Follow the [installation guide](./bootstrap.md) to prepare your cluster and create an
instance. The [terminal installer](./install-terminal-ui.md) guides you through the
same commands.

```bash
dcctl install local --compact
dcctl bootstrap local devicechain --host localhost --no-tls
```

The chart at `deploy/helm/devicechain` renders:

- one Deployment and Service per enabled functional area;
- the per-service config ConfigMaps;
- the instance config Secret. It carries persistence credentials, which is why it is a Secret
  rather than a ConfigMap.

Each pod exposes `/healthz` (liveness) and `/readyz` (readiness), so a service that isn't ready
is held out of rotation.

You choose which services to run with either a named profile or an explicit set:

| Profile | Functional areas |
|---|---|
| `default` | user-management, device-management, event-sources, event-management, device-state, dashboard-management, command-delivery, notification-management, event-processing, update-management — the standard system, and what an unset profile resolves to |
| `full` | everything this build ships: `default`, plus `ai-inference`, `outbound-connectors`, `mcp`, `sparkplug-ingest`, `lwm2m-ingest`, `automation` — the areas held back from `default` because each carries a decision to make deliberately (a paid provider key, an egress surface, an agent-facing API, a Sparkplug B or LwM2M device transport that binds its own inbound port, opt-in intent management) |
| `telemetry` | user-management, device-management, event-sources, event-management, device-state, dashboard-management |
| `ingest-only` | user-management, device-management, event-sources |

### The secret-store root key {#root-key}

Every profile requires the instance's **secret-store root key**. `user-management`, which every
profile runs, seals the key that signs sign-in tokens under it. The areas that store
integration credentials seal those under it too. Without it, the chart fails the render rather
than letting `user-management` crash-loop.

On a fresh install, `dcctl bootstrap` generates the key and escrows it by default (`--no-escrow` turns that off), and `dcctl upgrade` reuses it.
Changing the key makes stored secrets unreadable and prevents sign-in.

The chart stores the key in `dci-<id>-root-key`. Only enabled areas that open the secret
store or derive credential keys mount that Secret. The chart can render the Secret from
`instance.config.infrastructure.secrets.rootKey`. An external key uses
`instance.existingRootKeySecret=dci-<id>-root-key`, with `immutable: true` and the original
base64-encoded 32-byte key under `rootKey` in the instance namespace.

The chart needs a cluster connection to compare the supplied key with the deployed copies.
Argo CD, `helm template | kubectl apply`, and client-side `--dry-run` skip that comparison.
The chart and dcctl create the dedicated Secret as immutable, so the Kubernetes API rejects
changes to its key even when applying an offline render. The legacy configuration is a separate
Secret and can still change. Switch from an inline key to an external root-key Secret using
dcctl or cluster-connected Helm. An offline switch can drop the legacy copy that v1.11 pods need
to restart. If Helm still manages the configuration, retain the original inline value.

If you also set `instance.existingSecret`, add `instance-runtime` to `dci-<id>-config`.
Store the instance JSON there with `infrastructure.secrets.rootKey` omitted, and set
`instance.existingSecretChecksum` to the SHA-256 of that document. In v1.12, keep both entries
current: the areas that use the root key still mount `instance` permanently, so removing it
stops their next pod from starting, and leaving it stale keeps them on old configuration. A
later release will say when `instance` can go.

When dcctl or Helm manages `dci-<id>-config`, it keeps the two entries in sync. If you edit
the shared Secret by hand, apply the same configuration changes to both entries. Areas that
use the root key read `instance`, and the other areas that mount the shared Secret read
`instance-runtime`, which contains the same configuration with the root key omitted. An area
with its own reduced config Secret, such as `automation`, is configured separately. A manual
edit does not restart pods, so restart the affected Deployments. For configuration managed by `dcctl`,
use `dcctl upgrade` to re-render both entries and roll the pods.

### Released versions {#released-version}

Choose a release using the [installation steps for a specific version](./releases-and-upgrades.md#installing-a-specific-version).

For upgrades, see [Rolling upgrades](./releases-and-upgrades.md#rolling-upgrades). If you originally installed the instance directly with Helm, see [Upgrading an existing Helm installation](./releases-and-upgrades.md#chart-only-upgrade).

### Service selection rules {#selection-rules}

`user-management` and `device-management` are the required core. `event-management`,
`device-state` and `command-delivery` are independently optional. The chart **fails the
render** if a selection omits a required core service or an enabled service's hard dependency,
so a broken topology is caught at install time, not after pods crash-loop. Values are
validated against the chart's `values.schema.json` at apply time.

## In-cluster executor (Preview) {#in-cluster-executor}

`dcctl install` adds the Preview `ExecutorEnrollment` and `InstanceOperation` definitions.
Deploying the executor requires explicit enrollment. It accepts upgrades and area changes while
[a runner is connected](#executor-runner), for instances and releases the owner approved. It
refuses every other valid request as `NotExecutableInThisBuild`. As with every release, an older dcctl refuses a cluster whose
definitions a 1.9 `dcctl install` has moved.

A provider administrator can enroll an owner and an image pinned by SHA-256 digest. Enrollment
requires an escrow artifact whose fingerprint matches the deployed root key for **every**
Instance in the cluster (`OwnerOffline`).
The default is the existing dcctl escrow directory; `--escrow-dir` selects another directory
containing the same `<instance>-rootkey.escrow` files. Re-running `dcctl bootstrap` reconciles
escrow and writes a missing artifact. A mismatch must be investigated before replacing the file.

```bash
dcctl executor enroll --owner platform --image "$EXECUTOR_IMAGE" --kube-context prod
dcctl executor status --kube-context prod
dcctl executor unenroll --kube-context prod
```

Set `EXECUTOR_IMAGE` to a full `ref@sha256:<64 lowercase hex digits>`. Enrollment installs
the `dc-executor-system` namespace, ServiceAccount, pinned Deployment and executor RBAC,
an unbound requester ClusterRole, and `ExecutorEnrollment/cluster`. It writes no Secret,
credential file or kubeconfig. Its privilege pre-check is advisory, not a guarantee; an apply
failure reports each object's result. Enrollment waits up to five minutes for rollout and a
current Ready observation of the pinned image. `--dry-run` performs the checks and prints
the plan without applying it. Status shows the declaration, capability, conditions and
non-terminal InstanceOperations; an unenrolled cluster is a successful status result.

Unenrollment leaves instances, operation history and resource definitions in place. It refuses
outstanding operations unless `--force` first marks them `Refused/Unenrolled`. This explicit
administrator recovery action is the one non-executor writer of operation status: it closes
requests before removing their executor, using resource-version checks to preserve concurrent
terminal verdicts. Unenrollment waits for the executor namespace to disappear.

Enrollment labels its namespace `app.kubernetes.io/managed-by: dcctl-executor`. Both enrollment
and unenrollment refuse an existing `dc-executor-system` namespace without that label before
changing anything, including when using `--force`. Namespace deletion uses its observed UID
as a precondition. With no enrollment and no owned namespace, unenrollment reports "not enrolled"
and makes no changes. Changing an existing enrollment's `owner` or `escrowDelivery` also refuses
before apply; unenroll first, then enroll again with the new values.

### Approved releases {#executor-approved-releases}

The executor refuses a Bootstrap or Upgrade request as `ReleaseNotAllowed` unless the request
names its release (`spec.release`) and that release is approved on the enrollment. Approve a
release with the `dcctl` of that release:

```bash
dcctl executor releases allow --kube-context prod
```

A released `dcctl` carries the digest of its release's chart and of every image the release
published; `dcctl version` shows the digest of that list on its `manifest:` line. Approval
records them on `ExecutorEnrollment/cluster` under `spec.approvedReleases`. The executor checks
those approvals when validating requests. A development build of `dcctl` carries no release
digests and refuses to approve releases. An approval cannot be edited or removed: approving
the same release again with the same digests changes nothing, with different digests it is
refused. To start over, unenroll and enroll again. Re-enrolling keeps the approvals.

Executors before 1.15 speak executor protocol 1, which has no approvals. An enrollment made by
a 1.15 `dcctl` declares protocol 2, so an older executor image reports it `ProtocolUnsupported`
and decides nothing; enroll the executor image of the same release. An enrollment's protocol
never goes down, and an approval needs protocol 2: the cluster refuses a lower protocol. An
earlier release's `dcctl executor enroll` is refused at the enrollment, but it may already have
pointed the executor at its own image, which then reports `ProtocolUnsupported`; run this
release's `dcctl executor enroll` again to put it back.

`bootstrap`, `upgrade`, area changes, `destroy`, `instances release` and `instances reclaim`
stop for conflicting InstanceOperations even without enrollment. Only `Refused`, `Failed` and
`Succeeded` on protocols 1 and 2 count as terminal, and only when the executor protocol stamped
on the verdict is also 1 or 2. `dcctl install` is not exempt: it replaces prerequisites that
every instance shares, so it stops for a conflicting InstanceOperation on any instance and for
any instance whose infrastructure state the target holds. Stop dispatch before unenrolling.
`dcctl executor unenroll --force` can refuse only requests on those protocols with an empty
or `Pending` phase. For a newer protocol or target-owned infrastructure state, use the matching release.

If the executor is permanently gone, follow `dcctl executor unenroll --help`. Prevent restarts,
verify all work has stopped and reconcile state before retiring an orphan. Archive the operation
and require its UID and resourceVersion on deletion. Lease expiry alone cannot prove work stopped.

These commands also read the `dcctl-infra-custody` ConfigMap in the operator namespace
(`dc-k8s-system`). No release writes it yet. Its format is `version: "1"` plus one
`instance.<name>: target` entry for each instance whose infrastructure state the target holds.
An absent ConfigMap changes nothing. If it lists the instance, or names a version, key or owner
this release does not know, carries `binaryData`, or cannot be read, the command stops. Do not
create or edit it by hand.

A cluster with no `InstanceOperation` definition passes these checks only once dcctl has
confirmed the definition is absent, which needs `get` on `customresourcedefinitions`. If the
definition exists but this dcctl's API version is not served, or the confirmation cannot be
read, the command stops.

### Run approved requests {#executor-runner}

A provider can change your instance only after you allow it, and only while your runner is
connected. The runner is `dcctl` on a machine that already manages the instance: it uses the
instance's infrastructure state and escrow there, and neither leaves that machine.

```bash
dcctl executor manage prod --plan "$PLAN" --kube-context prod
dcctl executor run local --kube-context prod
```

- `dcctl executor manage` allows the enrolled provider to request changes to one instance, under
  the adoption plan whose digest (`sha256:` and 64 characters) the provider gave you, here in `$PLAN`.
  `dcctl executor unmanage` withdraws it.
- `dcctl executor run` performs the accepted requests one at a time until you stop it. Each one is
  rehearsed first and has the same checks as the command you would type. A runner deploys only the
  release of its own `dcctl`, so before an upgrade to a new release run `dcctl install`,
  `dcctl executor enroll` and `dcctl executor releases allow` with that release.

A request ends as `Succeeded` or `Failed`, and its reason says whether anything was changed. When a
runner stops during a change, the next runner reads how the change ended from the instance itself.
If the change was cut off part way, it ends as `Interrupted`: release the stopped run's lock with
`dcctl instances reclaim`, then request the change again.

### Bootstrap requests {#executor-bootstrap-requests}

A Bootstrap request states what it would install in a closed block, `spec.bootstrap`: a
`profile` (`default`, `full`, `telemetry` or `ingest-only`), a `size` (`base`, `compact`,
`perf-12k`, `perf-16k` or `perf-20k`, the names `dcctl bootstrap --size` takes) and optional
`extraAreas`, functional areas added to the profile, at most 32 and each named once. Nothing
else can be stated: no Helm values and no instance configuration. The block needs executor
protocol 2, belongs to a Bootstrap only, and like the rest of the request cannot be changed
once created.

The executor checks the block after the release: a Bootstrap whose release is missing or not
approved is refused as `ReleaseNotAllowed` first. It then refuses a Bootstrap with no block, or
with a profile, size or area it does not know or a combination of areas the catalogue refuses, as
`BootstrapInputInvalid`. Every area resolved from the profile and `extraAreas` must also have an
image in the approved release, or the request is refused as `BootstrapInputInvalid` too. It records the
digest of the accepted choices in `status.inputDigest`, which never changes once written. A
request may state the digest it expects in `spec.bootstrapDigest`; when that is the digest of
other choices, the executor refuses it as `BootstrapDigestMismatch`; `status.inputDigest` then gives the digest the executor computed for the submitted choices. The order of `extraAreas`
does not change the digest. No runner performs a Bootstrap in this Preview, so a request whose block is
accepted still ends `NotExecutableInThisBuild`.

### Executor metrics {#executor-metrics}

The executor has three counters. The deployment in `dc-executor-system` disables its metrics
endpoint with `--metrics-bind-address=0`. To collect the counters, change that argument to
`--metrics-bind-address=:8080` and configure Prometheus to scrape the executor pod.
The chart's Prometheus skips that namespace by default. The counters have no `devicechain_`
prefix and no instance or operation labels.

| Metric | Means |
| --- | --- |
| `dc_executor_decisions_total{verdict,reason}` | Counts each verdict written to an `InstanceOperation`, including `Pending` with reason `Accepted` while waiting for a runner. For `Refused` verdicts, the `reason` label identifies a failed check, such as a stale enrollment or target (`StaleEnrollment`, `InstanceExists`, `InstanceNotFound`, `StaleTarget`), a release that fails [approval checks](#executor-approved-releases) (`ReleaseNotAllowed`), or a failed [Bootstrap input check](#executor-bootstrap-requests) (`BootstrapInputInvalid`, `BootstrapDigestMismatch`). Requests that no connected runner can perform receive `NotExecutableInThisBuild`. |
| `dc_executor_operations_skipped_total{reason}` | Operations the executor left untouched because the request specifies a newer protocol (`protocol`) or an unknown action (`action`). |
| `dc_executor_status_writes_total{kind,result}` | Attempts to write status on an `InstanceOperation` or `ExecutorEnrollment` (`kind`), by `result`: `success`, `conflict` (another writer got there first; the executor retries at once) or `error`. Occasional conflicts are normal. A sustained `error` rate means the executor cannot write status, so operations stay without a verdict; check the executor's log and its RBAC. |

## Custom resources {#custom-resources}

`dcctl install` defines four cluster-scoped custom resources:

- **`Instance`** (`instances.core.devicechain.io`, short name `dci`) — one per installation,
  declaring the instance identity and configuration.
- **`InstanceConfiguration`** (`instanceconfigurations.core.devicechain.io`, short name `dcic`)
  — a resource that can hold an instance configuration document. The definition is installed,
  but `dcctl bootstrap` does not create one and the operator does not watch it. Each pod reads
  the instance configuration from the instance config Secret mounted into it. **Deprecated:**
  the API server warns when one is read or written, and a later major release removes the
  definition.

- **`ExecutorEnrollment`** (`executorenrollments.core.devicechain.io`, `dce`) — the singleton executor owner, pinned image and capability observation.
- **`InstanceOperation`** (`instanceoperations.core.devicechain.io`, `dcop`) — an immutable operation request and its verdict. This Preview accepts a request only while a runner is connected (`dcctl executor run`), for an instance and a release the owner approved.

Two fields of an `Instance` declaration are **deprecated**, and a later major release removes them.
Nothing changes for an instance carrying them:

- `spec.grafanaSSO` has no effect. Grafana's login is configured for the whole cluster, not per
  instance.
- `spec.compact` is replaced by `spec.size: compact`. **Keep both fields; do not remove `compact`.**
  dcctl writes both, still reads `compact`, and refuses a declaration whose `size` is `compact`
  while `compact` is not set, so removing it by hand blocks every later bootstrap and upgrade. No
  action is needed.

Install is a cluster-level request: `spec.instance` and `spec.instanceUID` are forbidden.
Every other action requires `spec.instance`; Upgrade and Teardown also require `spec.instanceUID`,
while Bootstrap may omit it because its target does not yet exist. Every request requires the
current `spec.enrollmentUID`. A terminal verdict includes `Decided=True` with its reason in
`status.conditions`. The terminal phase, reason, message and decision time remain immutable;
conditions may change independently so their timestamps can be maintained. Unenrollment only
deletes cluster-scoped RBAC carrying `app.kubernetes.io/managed-by: dcctl-executor`, using a UID
precondition, and reports objects it skips.

[`dcctl install`](./bootstrap.md#install) installs all four definitions together with the
controller itself. They are cluster-scoped in every sense: one copy per cluster, shared by
every instance on it, and versioned with the cluster rather than with any one instance. That is
why the command that prepares a cluster is the command that moves them.

`dcctl bootstrap` and `dcctl upgrade` only read the definitions. They refuse a cluster with no
definitions, or with ones identifiably from a different release, and name the install command
to run. Definitions installed by hand carry no record of which release put them there, so those
are let through with a note naming the same command rather than refused.

### Instance status {#instance-status}

The operator writes an `Instance`'s `status` from its Deployments, ReplicaSets and Pods. Watches
on these workloads let the status follow a rollout as it happens. One operator discovers
instances as their namespaces are created. Its Pod and ReplicaSet permissions are cluster-wide
`list` and `watch`. The informers select instance-labelled objects, and status reads are
limited to each instance's namespace.
The operator's service account can list Pods and ReplicaSets cluster-wide, including full Pod specs.

| Where | What it says | Who writes it |
|---|---|---|
| `status` | what the operator **observed** of the workloads | the operator only |
| annotations (`core.devicechain.io/phase`, `last-applied-by`, `last-applied-at`) | what the last `dcctl` run **intended** or did; the `OPERATION` column | `dcctl` |
| the `dcctl` Lease in the operator's namespace | who is operating on the cluster **right now** | `dcctl` |

`OPERATION` can say `Upgrading` while `READY` says `True`. Workload conditions follow the
cluster observations. The operator also reads the published certificate dates and alert routing summary.

| Field | Meaning |
|---|---|
| `status.observedGeneration` | the spec generation this status was computed from |
| `status.conditions` | `Ready`, `WorkloadsAvailable`, `RolloutComplete`, `BrokerCertificateValid`, `AlertsRouted`, `Progressing`, `Degraded` and `UpgradeInProgress` |
| `status.version.requested` | `spec.imageVersion` |
| `status.version.running` | the tag observed in running main containers, `mixed` when several tags are running, or empty when the version is unknown |
| `status.version.runningVersions` | sorted distinct tags observed in running main containers, including both tags during a rolling upgrade |
| `status.areas[]` | one row per known functional area. `enabled` reflects the profile and extra areas. `present` reports whether the Deployment exists. `ready` reports whether it wants replicas and all are ready. Each present row also reports replica counts, the Deployment image and revision, and the observed running version when available. |
| `status.lastUpgrade` | the most recent observed version transition, including `from`, `to`, `result` and the participating area revisions. `startedAt` and `completedAt` are observation times. `completedAt` is present for terminal results. |

An enabled area without a Deployment has `enabled: true`, `present: false` and `ready: false`.
It blocks readiness and upgrade completion. A present Deployment scaled to zero counts as
present and has no availability requirement. Condition messages use catalog area names and
release versions. Custom tags remain visible in the structured version fields. The `Running` and `Progressing`
columns are visible with `kubectl get dci`. Read the full status with `kubectl get dci <name> -o yaml`.

`Progressing=True` uses `RolloutInProgress` while workloads converge. False uses
`RolloutIdle` or `ProgressDeadlineExceeded`. `Degraded=True` reports missing enabled areas
(`AreaMissing`), unavailable workloads, a stalled rollout, or an expired broker certificate.
`Degraded=False` uses `NoDegradationObserved`. If Pods become unavailable after their revision
completed, `Degraded` reports the loss and `Progressing` stays False.

`UpgradeInProgress=True` uses `UpgradeObserved` when the operator sees a version rollout.
Changing `spec.imageVersion` alone leaves the condition False with `NoUpgradeObserved` before
any observed upgrade. An attempt succeeds when the participating Deployments converge and their
Pods run their target versions. An area pinned to another version can leave the aggregate running
version at `mixed` after the upgrade succeeds. A stalled rollout or a rollback marks the attempt
`Failed`. A new revision can start another attempt for the same target. Terminal conditions use
`UpgradeSucceeded` or `UpgradeFailed`. Both served versions expose these fields.

| Condition | Reason | Status | Meaning |
|---|---|---|---|
| `WorkloadsAvailable` | `AllAreasAvailable` | True | every area that wants pods has all of them available |
| | `NoWorkloads` | False | no area Deployment exists (not rendered yet, or removed), or every area is scaled to zero |
| | `AreaMissing` | False | an enabled area has no Deployment |
| | `AreaUnavailable` | False | at least one area wants pods and has none available |
| | `AreaDegraded` | False | every wanting area has a pod available, but at least one has fewer than it wants |
| `RolloutComplete` | `RolloutComplete` | True | every Deployment has converged on its current template and the running version is the requested one |
| | `NoWorkloads` | False | no area Deployment exists |
| | `AreaMissing` | False | the enabled Deployments are incomplete |
| | `AreaUnavailable` | False | availability fell after a revision completed |
| | `RolloutInProgress` | False | an area has not converged: old pods remain, or the Deployment controller has not observed the latest template |
| | `ProgressDeadlineExceeded` | False | a Deployment reports that its rollout has stopped progressing |
| | `VersionMismatch` | False | converged, but on a different version from `spec.imageVersion` |
| | `VersionUnknown` | Unknown | converged, but the running version cannot be derived (images pinned by digest alone) |
| `BrokerCertificateValid` | `CertificateValid` | True | the broker's TLS certificate and the authority that signed it have more than 30 days left |
| | `CertificateExpiringSoon` | True | one of them expires within 30 days; `dcctl upgrade` renews the certificate, but never the authority, which means rebuilding the instance |
| | `CertificateExpired` | False | one of them has expired: the broker refuses TLS connections until the certificate is renewed (or, for the authority, the instance rebuilt) |
| | `CertificateNotPublished` | Unknown | no expiry has been published for the instance (it was last touched by a `dcctl` from before this existed) |
| | `CertificateUnreadable` | Unknown | the published expiry is not an RFC 3339 time |
| `Ready` | `Ready` | True | `WorkloadsAvailable` and `RolloutComplete` are both True, and the broker certificate has not expired |
| | (the reason of the first condition that is not True) | False / Unknown | |

An absent workload is always reported with a reason; it is never read as healthy. `Ready` is the
settled state: it is False while a rollout is under way even though pods keep serving, so read
`WorkloadsAvailable` to ask whether the instance is serving.

#### Broker certificate expiry {#broker-certificate-expiry}

The broker's TLS certificate is valid for a year and is renewed only when `dcctl upgrade` runs,
inside the certificate's last 30 days. An instance that is never upgraded would therefore lose
broker TLS on the anniversary of its bootstrap with nothing saying so. `BrokerCertificateValid`
is that warning on the `Instance` itself.

The operator has no access to Secrets, so it does not read the certificate. `dcctl` publishes
when the certificate and its authority expire, as two annotations on the `Instance`: the dates of
the certificate in the broker's Secret, written once the broker serves it (`dcctl bootstrap`, and
every `dcctl upgrade`, including one that renews nothing, so an older instance gets them on its
next upgrade). If a renewal restarts the broker and the restart does not finish, the older date
stays, so the condition errs on the pessimistic side:

| Annotation | Value |
|---|---|
| `core.devicechain.io/broker-certificate-not-after` | when the broker's certificate expires, RFC 3339, UTC |
| `core.devicechain.io/broker-ca-not-after` | when the certificate authority that signed it expires |

The operator compares those dates with its own clock, so the condition changes as time passes
with nothing else in the cluster changing: it re-checks at each boundary and at least hourly. The
message names the date, so it does not change from one check to the next.

`Ready` follows only the False case. A certificate that is merely close to expiry leaves `Ready`
alone, because the instance is serving and a status that went unready for a renewable date would
teach readers to ignore it; an expired one means TLS to the broker fails, which is what `Ready`
exists to say. `Unknown` never changes `Ready`. When workloads are also unhealthy, `Ready` keeps
the workload reason, since that is the first thing to fix.

Instances with monitoring enabled also get the `BrokerCertificateExpiringSoon` and
`BrokerCertificateExpiryCritical` alerts, which read the expiry from the certificate the broker
is serving rather than from these annotations (see the [alert
runbook](./observability.md#broker-client-certificates)). The condition is what covers an instance with
monitoring off, and the only thing that covers the certificate authority.

`Instance` is a supported API. New status fields, condition types and reasons may be added;
nothing is removed or changes meaning. A reader must treat a condition type or reason it does not
recognise as Unknown.

Tenants are **not** custom resources. They are control-plane database records, created through
the instance admin API and the `/admin` console, and they share the instance's services (see
[Multi-Tenancy](../concepts/multi-tenancy.md)).

```bash
kubectl get instances      # platform
```

## The instance declaration {#instance-declaration}

`dcctl bootstrap` writes an `Instance` object for the instance it is about to build. It
then reads the object back and works from what came back, not from the flags that produced it.
That makes the cluster, not the machine the command was typed on, the record of what the
instance is:

- which provider and cluster it belongs to;
- the profile and image version it runs;
- whether its databases were recovered from an archive;
- which `dcctl` build last wrote it;
- what the last run was trying to do.

An operator on a second machine can therefore read the instance with no local state at all:

```bash
kubectl --context <kube-context> get instances
kubectl --context <kube-context> get instance <id> -o yaml
```

Part of the spec is **immutable** once written. The cluster binding matters most, because
rewriting it would point `dcctl destroy` at a different cluster. Both layers refuse such an
edit:

- The CRD carries the rules as validation expressions, so the API server rejects a hand edit
  made with `kubectl`.
- `dcctl` compares the same fields against the declaration already in the cluster before it
  writes.

### Recovery policy references {#recovery-references}

Starting in v2.0, Instance `v1beta1` is deprecated and remains served throughout v2.x. Use `core.devicechain.io/v1` in Instance manifests. Kubernetes returns a deprecation warning on `v1beta1` requests. The operator watches `v1`, the sole storage version.

Both versions accept optional `spec.recovery.backupPolicyRef` and `spec.recovery.escrowPolicyRef`. Each reference has a `name` and a `version` that identify a policy revision. The fields record references only. Install the updated Instance CRD and use the `dcctl` from this release before setting them: `dcctl` preserves the block when it rewrites the declaration, but the `dcctl` of the previous release refuses declaration writes, including those made during bootstrap and upgrade, when the declaration contains `spec.recovery`.

### Provider inventory and adoption planning (Preview) {#provider-inventory}

The project-scoped fleet provider serves inventory and adoption plans, and its console can [change an instance](#provider-changes) once both sides agreed. Its contract is at `/provider/v1/openapi.yaml`. Each inventory item reports `desiredGeneration`, `ready`, `stale` and, when an observation exists, `observedAt` and `observationAgeSeconds`. `ready` is `Unknown` when there is no current readiness observation for the declared generation, and the stock provider treats an observation older than 45 seconds as stale.

For adoption planning, the stock provider supports Instances whose recorded release exactly matches the provider's build, including the same release candidate. It also supports these prior releases when they are older than the provider's build: `v1.14.0`, `v1.15.0`, `v1.16.0`, `v1.17.0`, `v1.18.0` and `v2.0.0`. Planning for any other release returns HTTP 422 with `ReleaseCatalogUnavailable`. A candidate build returns that error for another candidate of the same version or for its eventual final release.

Starting with v2.0, the Preview ships as the signed `fleet-provider` image. Follow the [fleet chart installation steps](https://github.com/devicechain-io/devicechain/tree/main/deploy/helm/devicechain-fleet#install-the-provider-api) to enable the HTTPS API.

A request carries an identity token from the provider's configured issuer, and the identity needs a project grant such as `inventory:read` or `adoption:plan`. A token without a `sid` claim is refused with HTTP 401, including when a custom verifier's actor omits it. A grant names the identity's current incarnation, so grant access again after the account is deleted and re-created, disabled and re-enabled, signed out everywhere, or has its password or second factor set or reset. A token issued before the change keeps its earlier incarnation and works until it expires.

Under `/provider/v1/projects/{project}`, use `POST /placements` with `placements:write` after verifying the local tenant on a ready, adopted Instance. Send its inventory `instanceId`, full `binding`, permanent platform `id`, local `token` and observed `https` and `mqtt` origins. With `inventory:read`, reconcile a lost reply using `GET /placements/{id}` or page through `GET /placements` with `limit` and `after` (`nextAfter` from the previous page). `POST /placements/{id}/retire` requires `placements:write`. Entries with `retiredAt` are historical. For the steps and their limits, see [Tenants across several clusters](./many-clusters.md).

For a new tenant, post the same fields plus `name`, `tier` and a unique `requestId` to `POST /placements/reserve`, then have the cell operator run `dcctl tenant create` on that Instance with `--id` set to the local `token`, `--name` and `--tier` (use `--resume` after a lost reply). After checking the active local record, repeat the exact body at `POST /placements/confirm` to publish the origins, or use `POST /placements/{id}/abandon` for an unused reservation.

A pending reservation or active entry holds the local `token` on that Instance. Retirement and abandonment release it. Use a new directory `id` and, for a reservation, a new `requestId`. Retrying the original registration or reservation returns its historical entry.

### Usage across instances (Preview) {#provider-usage}

The provider can collect the sealed daily usage of every enrolled instance and add it up by instance, tenant and month. The owner of each instance has to [publish the figures](./running-as-a-service.md#publishing-usage) and give the provider's Kubernetes identity access to them. The cluster observer then reads them every ten minutes with the kubeconfig it uses for the inventory, and keeps them in the provider's database after the instance has dropped them.

The endpoint in that kubeconfig must always reach the same cluster. Do not put a load balancer or a DNS name in front of several clusters there. The provider notices when the endpoint moves to another cluster, but it cannot notice an endpoint that sends each request to a different one, and could then store the usage of a same-named instance on the wrong cluster.

Reading usage needs the `usage:read` project grant. A new provider gives it to its first administrator. An upgrade gives it to nobody, not even to the administrators a provider already has. To grant it to a built-in account, run `dcctl fleet-manager provider resolve --subject <email>`, which prints the account's current incarnation. Then run [`dcctl fleet-manager provider grant`](../reference/dcctl.md#dcctl-fleet-manager-provider-grant) with `--permission usage:read`, `--issuer`, `--subject` and that `--incarnation`. For a user of an external identity provider, run only `grant`, without `--incarnation`. Both commands also need `--kube-context`, `--plan`, `--escrow`, `--passphrase-file` and a `--request` ID, a new one for each command.

In the [provider console](./fleet-manager.md#provider-console), open your project and choose **View usage**. The page shows the month's totals, a chart by day and a table of instances. Select an instance to see its tenants, and a tenant to see its days and corrections. A missing day is hatched in the chart, and a day that some instances have not sealed yet is drawn lighter. Two buttons download the month as CSV.

The console reads the same API that your own tools can use:

| Request under `/provider/v1/projects/{project}` | Returns |
|---|---|
| `GET /usage?month=2027-05` | The month by instance and by day |
| `GET /usage/tenants?month=2027-05&cluster=…&instance=…` | One instance's month by tenant, 50 tenants to a page (`limit` allows up to 100). While the answer has a `nextAfter`, send it as `after` to get the next page |
| `GET /usage/tenant?month=2027-05&cluster=…&instance=…&tenant=…` | One tenant's days, with corrections. If the tenant's row in the list above has a non-empty `epoch`, add `&epoch=…`: its ID was used before by a tenant that was deleted, and without `epoch` you get that tenant's figures or HTTP 404 |
| `GET /usage/export?month=2027-05&rows=month` | CSV, one line per tenant. With `rows=day`, one line per tenant and day |

How to read the figures:

- Only sealed days count. A total comes with its `sealedDays` and `missingDays`. It is `null` when no day is sealed, and never a zero in place of a missing figure. Yesterday stays missing until the instance has sealed and published it.
- Registered devices are counted at the end of each day. Their monthly sum is `registeredDeviceDays`: one device registered for the whole of June makes 30.
- A tenant's day is `absent` when the instance reported the day and the tenant was not on it. That is neither missing nor zero.
- If the instance changes a sealed figure later, the new figure replaces the old one. The tenant's `corrections` keep both.
- When an instance cannot be read, its last figures stay. `ageSeconds` is the time since the last complete collection and `problem` says what is wrong: `off` (the instance publishes nothing), `denied`, `unreachable`, `unverified` (the cluster answers, but its enrollment is not the registered one or is not verified) or `damaged`.
- `damaged` means that some reports are missing or were refused. The others were stored. A report is refused if its day is still open, if it is dated in the future by the provider's clock, if it holds more than 10,000 tenants, or if the day would then hold more than 100,000, including deleted ones that the provider still keeps.
- AI calls, connector dispatches and stored bytes are listed under `notAvailable`, because instances do not seal them.

An instance keeps 62 days. If the provider was away for longer, the days in between stay missing. An instance is identified by its cluster ID and its name, so one that you restore in a cluster registered under another ID counts as a second instance.

Deleting a tenant on its instance does not remove usage that the provider has already collected. The provider keeps the tenant ID with its daily figures and corrections, so past months stay correct.

### Change an instance from the provider console (Preview) {#provider-changes}

The console can upgrade an instance and enable or disable its areas. Adoption alone allows none of
this. First, once for each instance:

1. In the console, accept the instance's adoption plan. The instance's page then shows a
   `dcctl executor manage` command.
2. The instance's owner runs that command on the instance's cluster, and starts
   [a runner](#executor-runner).
3. In the console, a person with the `management:authorize` permission confirms management.

The owner can withdraw the approval at any time. The provider then cannot request anything until
the owner approves again.

For each change:

1. Choose the change and check it. The console names what stands in the way, such as an instance
   that is not ready, a release the owner has not allowed or a runner that is not connected.
2. Request it. This needs the `operations:request` permission.
3. Another person approves it, with the `operations:approve` permission and a sign-in
   with a one-time code from the last five minutes. A recovery code is not enough. When nobody else can approve, the requester can, after a wait and by typing a phrase.
4. Follow it. The console shows the current step and how the change ended.

Nobody has these permissions by default. Grant them with `dcctl fleet-manager provider grant`.

A change that cannot be sent within 15 minutes fails, and nothing was changed. A change that was
sent is followed until the instance's cluster reports its end. If the provider can no longer learn
the outcome, the console says so and leaves the change open. Look at the instance, then stop tracking
the change.

The console itself holds no credential for your clusters. Changes are sent by the process that
observes a cluster, and only when its entry for that cluster sets `"operate": true` and its
kubeconfig has the `dc-executor-requester` role. See the
[provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider#changes).

### Reading the OPERATION column {#phase}

`kubectl get instances` prints an **OPERATION** column, read from the declaration's
`core.devicechain.io/phase` annotation. `dcctl instances list` reads the same annotation and
renders it as words in its STATUS column. It works only on the machine that bootstrapped the
instance, from that machine's local records.

:::warning The operation is intent, not health
It records what the **last `dcctl` run was trying to do**. Nothing that writes it has looked at
a pod, which is why `dcctl instances list` never says `running`. Whether the workloads are up is
the **READY** column, which the operator computes from the Deployments (see
[Instance status](#instance-status)).
:::

| OPERATION | `dcctl instances list` STATUS | What it means |
|---|---|---|
| `Bootstrapping` | `bootstrap started, not finished` | `dcctl bootstrap` wrote the declaration and has not yet written a final phase. This is also what a healthy bootstrap running right now in another terminal looks like. |
| `Upgrading` | `upgrade started, not finished` | The same, for `dcctl upgrade`. |
| `Ready` | `declared ready` | The last bootstrap or upgrade finished. It says nothing about the pods today. |
| `Failed` | `last run failed` | The last bootstrap or upgrade returned an error. |
| `Destroying` | ``PART-WAY DESTROYED — re-run `dcctl destroy` `` | `dcctl destroy` started and did not finish. It writes this **before** deleting anything, so a destroy killed at any later point is visible here. |
| *(blank)* | `declared, phase not recorded` | The declaration was written by a `dcctl` from before the annotation existed. |

Before acting on `Bootstrapping` or `Upgrading`, check whether the run is still going. A live
run rewrites the phase to `Ready` or `Failed` when it ends, including when it is interrupted
with Ctrl+C. Only a run that never got to write its ending leaves one of these behind — a
machine that lost power, a terminal that was killed. Neither value blocks anything: `dcctl
bootstrap` and `dcctl upgrade` run over them without complaint. The one phase value the
commands act on is `Destroying` (see [below](#finalizer)).

Beside the phase, one other annotation is acted on.
`core.devicechain.io/bootstrap-unfinished: "true"` marks an instance whose first bootstrap has
not yet ended successfully. While it is there, and the phase
is not `Ready`, `dcctl bootstrap` runs over the instance to finish it even though its
configuration document exists. The bootstrap or upgrade that ends successfully removes it in
the same write that records `Ready`. Do not add it by hand: on a running instance whose phase is
not `Ready`, it lets a bootstrap re-run through over that instance.

A row that reads `declared, unknown phase "…"` was written by a newer `dcctl` than the one
listing it.

`dcctl instances list` checks a few things before it reaches the phase. Each gets its own words
rather than a healthy one:

| STATUS | When |
|---|---|
| `PART-WAY DESTROYED` | From this machine's own destroy marker, even when the cluster cannot be reached |
| `cluster gone — stale local state` | The cluster is gone |
| `no record — destroy will guess the cluster` | An instance bootstrapped before the cluster was recorded |
| `cluster present, no declaration` | The cluster exists but holds no declaration |
| `declaration marked for deletion` | See [below](#finalizer) |
| `could not check: …` | A probe failed or timed out |

### `kubectl delete instance` does not complete {#finalizer}

A declaration carries a **finalizer**. Deleting it by hand leaves the object in place, marked
for deletion, until `dcctl` clears it:

```bash
kubectl delete instance prod    # does not return; the object stays, now terminating
```

That is deliberate, and it protects two different things:

- **The instance.** A declaration deleted by hand would orphan a live instance: namespaces,
  databases, volumes and workloads all still running, with nothing in the cluster recording
  what they belong to.
- **The cluster binding.** The immutability rules work by comparing the new version of the
  object against the old one. A recreated object has no old version to compare against, so
  delete-then-re-apply would repoint the cluster binding in two steps that each look
  legitimate on their own.

**`dcctl destroy` clears the finalizer itself**, as its last step in the cluster: once the
namespace is gone and before the local state is removed. In the ordinary case there is nothing
to do by hand. `destroy` never deletes the cluster itself, so this is the step that removes the
declaration.

A destroy that fails leaves the declaration behind on purpose, unless it fails only while
removing the local state, after the declaration is already gone. The declaration left behind:

- still records which cluster the instance lives in, which is what a re-run needs;
- reads `Destroying` rather than `Ready`, so the next reader can tell they are looking at a
  teardown in progress.

:::note Bootstrap and upgrade refuse a half-destroyed instance
`dcctl bootstrap` and `dcctl upgrade` over such a declaration both refuse rather than
building half a new instance on top of half an old one. To resume the teardown, run
`dcctl destroy <provider> <id>`. If you are certain nothing of the instance remains,
drop the declaration with `dcctl instances release <id>`, which destroys
nothing.
:::

### Removing a declaration without destroying anything {#release}

```bash
dcctl instances release <id> --kube-context <kube-context>
```

This clears the finalizer and deletes the declaration. **It destroys nothing.** The namespaces,
databases, volumes and workloads are all still running afterwards, and `dcctl` no longer has a
record of what they belong to. That is why the command makes you confirm explicitly that this
is what you want. It exists because a finalizer whose remover is gone would otherwise leave the
cluster holding an object nobody can delete.

It first checks the cluster's DeviceChain operator. A cluster whose operator is not the one
this `dcctl` was built for is refused: run the release from the `dcctl` that matches the
cluster, or pass `--force` to release anyway, with a warning. A cluster with no operator at all
is let through, because a declaration left without one is what the command is for. It changes
only the finalizer list (a patch, not an update of the whole declaration), so it needs `get` and
`patch` on `instances.core.devicechain.io`, `delete` on it, and `get` on
`customresourcedefinitions`.

It prints what it is about to do and asks you to type the instance name back; `--yes` skips
that prompt for scripted use. `--kube-context` is needed from any machine that did not
bootstrap the instance, since that is what tells `dcctl` which cluster holds the declaration.

To remove the **instance**, run `dcctl destroy` instead.

## Separation of concerns

DeviceChain deliberately gives each layer to one tool:

| Layer | Tool | Responsibility |
|---|---|---|
| Infrastructure | **OpenTofu** | NATS, TimescaleDB, namespaces, ingress, TLS |
| Workloads | **Helm chart** | Deployments, Services, and the per-area config ConfigMaps |
| Lifecycle | **Operator** | watches the `Instance` resource and its Deployments and writes the observed [status](#instance-status); prunes volume-snapshot base backups to their recovery window |
| Instance identity + config | **`dcctl`** | writes the `Instance` declaration and the instance config Secret the workloads mount |
| Business configuration | instance admin API / `/admin` console, and each tenant's own API / console | tenants, and each tenant's own settings (such as branding) |

Each layer runs at a different point:

- **OpenTofu** runs when a cluster is installed (`dcctl install`, for the prerequisites every
  instance shares) and when an instance is bootstrapped (for that instance's own broker and
  event store).
- **`dcctl install`** also applies the operator and its definitions, from manifests embedded
  in the CLI rather than through either of the other two layers.
- **The chart** renders the workloads.
- **The operator** watches the `Instance` resource and the instance's Deployments (see
  [Instance status](#instance-status) for what it writes).

Cluster bootstrapping never lives in application or operator code; it is the infrastructure
layer's job. The OpenTofu modules live in
[`deploy/opentofu`](https://github.com/devicechain-io/devicechain/tree/main/deploy/opentofu).
They provision the database tier with retention guards so it survives application teardown
(see [Releases & Upgrades](./releases-and-upgrades.md#data-durability)).
