---
title: Fleet manager
---

# Fleet manager {#fleet-manager}

The fleet manager runs on a **management cluster**, separate from the clusters that run your
DeviceChain instances. In this release it is **observation-only**: it records that a fleet manager
exists on the cluster and runs an observer of that record. It holds no credentials, writes nothing,
and does not create, change or remove any instance.

Changing instances takes separate Preview parts that this install does not turn on. You enroll an
instance cluster with the [in-cluster executor](./kubernetes-operator.md#in-cluster-executor).
The optional fleet provider's console can then
[upgrade an instance or change its areas](./kubernetes-operator.md#provider-changes), once the
instance's owner allows it. The provider cannot create instances.

The observer, its chart values and `dcctl fleet-manager install` and `uninstall` are covered by the
[versioning policy](./versioning-policy.md#compatibility-surfaces). The optional fleet provider and
its settings and commands are still in Preview.

## What is installed {#what-is-installed}

`dcctl fleet-manager install` installs the `devicechain-fleet` Helm chart carried inside `dcctl` as
the Helm release `devicechain-fleet`:

| Object | Name | Notes |
| --- | --- | --- |
| CustomResourceDefinition | `fleetmanagers.core.devicechain.io` | Installed once. Never changed or removed by the release. |
| FleetManager | `cluster` | The cluster's single record. `spec.namespace` is the release namespace and cannot be changed afterwards. |
| ServiceAccount | `devicechain-fleet-manager` | Used only by the Deployment. |
| ClusterRole and ClusterRoleBinding | `devicechain-fleet-manager` | `get`, `list` and `watch` on `fleetmanagers`. No other permission. |
| Deployment | `devicechain-fleet-manager` | One replica of the release's `operator` image, run with `--fleet-manager`. |

There is no Service, ingress or metrics endpoint. The pod runs as a non-root user with a read-only
root filesystem and no added capabilities. Its readiness shows that the observer is running; it is
not evidence that any fleet operation succeeded.

None of this touches an instance cluster. The operator that `dcctl install` puts on an instance
cluster installs neither the `FleetManager` kind nor the fleet-manager mode.

## Prerequisites {#prerequisites}

- A Kubernetes cluster to act as the management cluster, and a kube-context for it.
- Permission to create a namespace, a CustomResourceDefinition, a ClusterRole and a
  ClusterRoleBinding on that cluster.
- The released `dcctl` for the version you want to install.

## Install {#install}

[Verify the release](./verifying-releases.md#script) before installing. The released `dcctl`
includes the fleet manager chart and pins the operator image to that release's digest.

```bash
dcctl fleet-manager install --kube-context <management-context>
```

`--kube-context` is required: the command never falls back to your current context. The release and
its workload go in the `dc-fleet` namespace unless you pass `--namespace`. To see what would be
installed without changing anything, add `--dry-run`.

| Flag | Meaning |
| --- | --- |
| `--kube-context` | The management cluster's kube-context. Required. |
| `--namespace` | Namespace for the release and its workload. Default `dc-fleet`. |
| `--registry` | Pull the operator image from a mirror. The tag and digest stay those of this release. |
| `--image-tag`, `--image-digest` | Install another operator image instead of this release's, for a development build of `dcctl`. |
| `--dry-run` | Check the cluster and render the release without changing anything. |

If you built `dcctl` from source, set `TAG` to the operator image tag and `OPERATOR_DIGEST`
to its verified `sha256:...` digest. Use the `dcctl` build that matches that version.

```bash
dcctl fleet-manager install --kube-context <management-context> \
  --image-tag "$TAG" --image-digest "$OPERATOR_DIGEST"
```

## Check it {#verify}

```bash
kubectl --context <management-context> get fleetmanager cluster
kubectl --context <management-context> -n dc-fleet get deployment devicechain-fleet-manager
```

The fleet manager writes a log line each time it observes the `FleetManager` record.

## Run it again {#rerun}

To upgrade an observer-only installation, run `dcctl fleet-manager install` with the `dcctl`
binary for the target version and the same context and namespace you used to install it.
For a provider enabled on v1.18 through the Helm chart, use `helm upgrade` and pass your provider
values file again, including `provider.enabled: true` and the provider image digest for the target
release. Add `ca.crt` to the provider's database Secret first, as the v2.0 upgrade notes describe; the Secret's `dsn` needs `sslmode=verify-full` and a host matching the server certificate.

For a console installed with dcctl, use [provider upgrade](../reference/dcctl.md#dcctl-fleet-manager-provider-upgrade)
from the target release. Back up both databases together. Keep the operator Secret,
`PGSSLROOTCERT`, original plan, escrow and trust files available. Exclude other
writers to the release. Choose a fresh request ID. For external login, also
pass the original `--external-ca` and `--external-pins` files.

```sh
dcctl fleet-manager provider upgrade --kube-context management --namespace dc-fleet \
  --plan provider.json --request maintenance-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

Sign-in pauses while dcctl closes both routes, migrates identity then Fleet as
their respective owners and verifies the migration records and runtime grants.
It waits for the private workloads and checks every endpoint before publishing
the issuer and then the console.
The observer keeps running. Inventory may lag. Managed instances are unchanged.

Use the same release to reconcile. A forward patch or move to the next minor
requires a pair qualified by the target release. **v2.3.0 accepts upgrades only from v2.2.0.**
Before the upgrade, both databases must have exactly the v2.2.0 migrations and grants.
If you run an earlier release, upgrade to v2.2.0 first, one minor at a time, each with
its own dcctl. Unknown builds, downgrades and skipped minors are refused before writes.
Exit 0 reports completion after Gateway HTTPS checks. After an interruption or
exit 1, check the receipt and routes. Retry with the **same request ID and inputs**.
If a route UID is uncertain, block traffic externally and verify ownership in
the API audit log. Never force a rollback or delete a pending Helm revision.

`dcctl fleet-manager install` refuses the following before changing anything:

- a `FleetManager` that does not belong to a `devicechain-fleet` Helm release;
- a fleet manager installed in another namespace (pass that `--namespace`, or uninstall it first);
- a release with an operation still in progress or interrupted;
- a move to an older release than the one installed;
- an existing `fleetmanagers.core.devicechain.io` definition that this release cannot use.

Only one fleet manager can run on a cluster.

## Publish the provider console {#provider-console}

Browser sign-in is optional. Install the observer first, then
[prepare the two provider databases and input Secrets](./fleet-provider-databases.md).
Use [`dcctl fleet-manager provider install`](../reference/dcctl.md#dcctl-fleet-manager-provider-install)
with the released binary for the installed observer.

In the observer namespace, configure a programmed `fleet-login-gateway`.
Use the exact hostnames and ports from the plan and keep them off other routes.

- `fleet-console` uses TLS passthrough and accepts v1 TLSRoute.
- `fleet-issuer` terminates HTTPS with `fleet-identity-tls` and accepts v1 HTTPRoute.
  Label the Gateway namespace and pods `devicechain.io/fleet-login-gateway=true`.
  Configure an accepted v1 BackendTLSPolicy for the whole `devicechain-fleet-identity` Service.
  Use the issuer hostname for verification and a single immutable ConfigMap with `ca.crt`
  matching `--builtin-ca`.

Run the same install command without `--dry-run` to prepare the databases and stage the
workloads privately. The command then stops with exit status 20. Complete `provider enroll`
and `provider finalize` separately.
Repeat install with the same plan, request and escrow. The installer displays the
sign-in address after endpoint checks and Gateway HTTPS verification.

For an external issuer, register the exact console origin followed by
`/auth/callback/external`. Startup cannot verify the remote registration. Test an
external sign-in before relying on it. If the issuer refuses the client, use the
error code on the sign-in page to check the client ID and redirect URI.

## Uninstall and reattach a provider {#provider-uninstall}

After an upgrade, use only the new dcctl for the provider console.

If you installed the provider with dcctl, use the dcctl release that matches the provider's currently installed version. For a v1.18 provider installed with Helm, [continue with Helm](#rerun). Pause automation and other writers. Use the original plan, escrow and trust files, including `--external-ca` and `--external-pins` when configured. Allow deletion of owned chart resources and both routes, and reads of all pods, ReplicaSets and the broker claim. List BackendTLSPolicy objects in the namespace and read the issuer CA ConfigMap referenced by the policy.

```sh
dcctl fleet-manager provider uninstall --kube-context management --namespace dc-fleet \
  --plan provider.json --request remove-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

dcctl withdraws both routes, checks Gateway closure, removes the provider workloads and verifies that the controllers, pods, Services, policies, ServiceAccount and broker configuration are gone. It leaves the observer running and lists the retained namespace, Helm history, identity and Fleet databases, broker PVC, escrow, generated Secrets and both ownership records. An ordinary observer uninstall refuses provider state. If interrupted, keep traffic blocked. Retry with the same context, namespace, plan and request. Before withdrawing either route, dcctl checks both route UIDs and verifies that the operator, TLS, generated and Helm revision Secrets, broker PVC and both ownership ConfigMaps have no owner references. Resolve any conflict before retrying.

To reconnect the same realm, reuse the plan and files with a new request. Omit the enrollment password, also with `--dry-run`. Each request is used once: dcctl refuses any request that has already run, including an earlier uninstall or reattachment. dcctl authenticates the retained state and stages privately before checking the endpoints and publishing. Each reattachment uses a new browser key and a fresh session directory on the retained broker volume. Check available space first. Users sign in again.

After a dcctl upgrade, wait for publication to finish and use the installed release of dcctl. If interrupted, finish the upgrade with its original request. Uninstall and reattachment refuse any rotation history, including an aborted rotation. Upgrade and rotation remain unavailable after reattachment or an offline restore.

Keep older dcctl automation stopped. Helm shows `pending-upgrade` from the first uninstall write through reattachment, including while only the observer runs. This blocks a v1.18 uninstall started during that interval. It cannot stop one that already passed its status check. Leave the revision in place.

The `v3/` pin covers immutable Secret UIDs and data, so metadata edits alone do not restart pods. For an older receipt or pin, block traffic externally and verify route UIDs and owner references against audit records before manual removal.

If a route creation was never acknowledged, matching names, labels and settings do not prove ownership. While that route exists, dcctl leaves both routes alone. Block traffic externally and verify the creation UID in the Kubernetes API audit log before removing a route by hand. Finish the interrupted request.

Repeating `provider install` on a published console rechecks it. If dcctl reads something that contradicts the publication, such as a pod or endpoint it did not verify, a wrong BackendTLSPolicy or another signer, it closes the routes it owns. Fix the cause and repeat the install. If a check cannot finish because of a lost connection, a timeout, an unreadable object or a database that does not answer, both routes stay open and dcctl reports the cause. The console is then unverified. Repeat the install until it passes, or uninstall the provider. dcctl checks the escrow, receipt, Secrets and databases before it takes the cluster lease. A failure found there leaves the routes as they are, even if adoption isolation is broken. Use `provider uninstall` to close them.

Closing routes needs the API server and the cluster lease. If dcctl reports that it could not close them, or the uninstall checks fail too, block both hostnames at the load balancer, firewall or DNS in front of the Gateway. Compare the UIDs of HTTPRoute `devicechain-fleet-issuer` and TLSRoute `devicechain-fleet-console` with `fleet-provider-lifecycle` or the API audit log, and delete only the routes that match. Then fix the cause and repeat the same uninstall request.

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request attach-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

### Manual retirement

1. Complete provider uninstall. Verify the [paired backups](./fleet-provider-databases.md#backup-and-restore) and record the plan, Helm revision and object UIDs from `fleet-provider-lifecycle`. Stop on missing or conflicting ownership evidence. Use UID and resource version preconditions for deletions.
2. Have the DBA retire only the verified provider schemas, grants and markers. This removes accounts, keys, project history and permissions. Leave customer databases and logins in place.
3. Removing the verified broker claim retires its session storage. Check the backing volume, reclaim policy and snapshots with the storage owner first. Removing the listed generated Secrets retires workload credentials, trust, browser keys and the intent seed.
4. Remove the reservation and lifecycle ConfigMaps last in the namespace. This ends dcctl resume and ownership tracking. Keep the observer unless separately retiring its verified release and history. Leave the Gateway, certificates, input Secrets, shared CRDs and unrelated objects alone. Retire escrow separately under the retention policy only when encrypted backups no longer need it.

## Uninstall {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

This removes the `FleetManager` record, the Deployment, its ServiceAccount and its permissions. The
CustomResourceDefinition and the namespace are kept. With no release in the namespace it does
nothing and succeeds.
