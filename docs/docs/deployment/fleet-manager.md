---
title: Fleet manager (Preview)
---

# Fleet manager (Preview) {#fleet-manager}

The fleet manager runs on a **management cluster**, separate from the clusters that run your
DeviceChain instances. In this release it is **observation-only**: it records that a fleet manager
exists on the cluster and runs an observer of that record. It holds no credentials, writes nothing,
and does not create, change or remove any instance. Enrolling instance clusters and running
operations on them come in later releases.

The fleet manager, its chart and the `dcctl fleet-manager` commands are **Preview**: they may change
in a minor release, and the release notes say when they do (see the
[versioning policy](./versioning-policy.md#preview-interfaces)).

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
- A released `dcctl`, or Helm with OCI support for a direct chart install. `dcctl` installs the
  operator image from its own release by digest.

## Install {#install}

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

Starting with v1.18, releases publish the fleet chart to
`oci://ghcr.io/devicechain-io/charts/devicechain-fleet`. [Verify the release](./verifying-releases.md#script)
before installing it. Set `TAG` to the verified release tag (for example, `v1.18.0`) and
`FLEET_CHART_DIGEST` and `OPERATOR_DIGEST` to the verified `sha256:...` digests for
`charts/devicechain-fleet` and `operator`, respectively.

```bash
helm install devicechain-fleet "oci://ghcr.io/devicechain-io/charts/devicechain-fleet@$FLEET_CHART_DIGEST" \
  --kube-context <management-context> --namespace dc-fleet --create-namespace \
  --set-string "image.tag=$TAG" --set-string "image.digest=$OPERATOR_DIGEST"
```

For a source checkout of the same release, use `deploy/helm/devicechain-fleet` as the chart path and supply the same image settings.

## Check it {#verify}

```bash
kubectl --context <management-context> get fleetmanager cluster
kubectl --context <management-context> -n dc-fleet get deployment devicechain-fleet-manager
```

The fleet manager writes a log line each time it observes the `FleetManager` record.

## Run it again {#rerun}

For an observer-only installation, rerun `dcctl fleet-manager install` to upgrade the same release.
For a provider-enabled release, use `helm upgrade` and pass your provider values file again,
including `provider.enabled: true` and the provider image digest for the target release.

`dcctl fleet-manager install` refuses the following before changing anything:

- a `FleetManager` that does not belong to a `devicechain-fleet` Helm release;
- a fleet manager installed in another namespace (pass that `--namespace`, or uninstall it first);
- a release with an operation still in progress or interrupted;
- a move to an older release than the one installed;
- an existing `fleetmanagers.core.devicechain.io` definition that this release cannot use.

Only one fleet manager can run on a cluster.

## Publish the provider console {#provider-console}

Browser sign-in is optional. Use Helm for the provider release. Prepare the dedicated
identity service, the seeded client, the trust and session Secrets, and the signed
frontend image digest. The issuer must be reachable during setup. In the release
namespace, configure the Gateway `fleet-login-gateway` with a TLS passthrough listener
named `fleet-console`. Keep the console hostname off other routes.

1. Configure `provider.console` with `origin`, `clientId` and `frontendDigest`. Leave
   `replicasReady` false. Wait for the identity and provider rollouts to finish. Check
   that an anonymous `GET /auth/session` returns HTTP 204 on every provider endpoint.
2. In a second upgrade, set `provider.console.replicasReady` to `true`. This publishes
   the TLSRoute. Check that the Gateway accepted it, then sign in.

For an external issuer, register the exact console origin followed by
`/auth/callback/external`. Startup cannot verify the remote registration. Test an
external sign-in before relying on it. If the issuer refuses the client, use the
error code on the sign-in page to check the client ID and redirect URI.

## Uninstall {#uninstall}

```bash
dcctl fleet-manager uninstall --kube-context <management-context> --yes
```

This removes the `FleetManager` record, the Deployment, its ServiceAccount and its permissions. The
CustomResourceDefinition and the namespace are kept. With no release in the namespace it does
nothing and succeeds.
