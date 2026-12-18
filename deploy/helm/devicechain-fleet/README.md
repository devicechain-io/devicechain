# DeviceChain fleet manager chart (Preview)

This chart installs the **Preview** DeviceChain fleet manager on a management
cluster. In this release the fleet manager is **observation-only**: it records that a
fleet manager exists on the cluster and runs an observer of that record. It holds no
credentials, writes nothing, and does not create, change or remove any DeviceChain
instance.

It is separate from the `devicechain` instance chart and from the operator that
`dcctl install` puts on an instance cluster. Installing it changes neither.

## What it installs

| Object | Name | Notes |
| --- | --- | --- |
| CustomResourceDefinition | `fleetmanagers.core.devicechain.io` | From `crds/`. Helm installs it once and never changes or removes it. |
| FleetManager | `cluster` | The cluster's single record. `spec.namespace` is the release namespace and cannot be changed afterwards. |
| ServiceAccount | `devicechain-fleet-manager` | Used only by the Deployment. |
| ClusterRole and ClusterRoleBinding | `devicechain-fleet-manager` | `get`, `list` and `watch` on `fleetmanagers`. No other permission. |
| Deployment | `devicechain-fleet-manager` | One replica of the release's `operator` image, run with `--fleet-manager`. |

There is no Service, no ingress and no metrics endpoint. The pod's readiness probe
shows that the observer is running, not that any fleet operation succeeded.

## Install

The supported path is `dcctl fleet-manager install`, which supplies the image tag
and digest of the release it was built for:

```bash
dcctl fleet-manager install --kube-context <management-cluster-context>
```

Starting with v1.18, releases publish the chart to
`oci://ghcr.io/devicechain-io/charts/devicechain-fleet`. Before installing,
[verify the release](https://docs.devicechain.io/deployment/verifying-releases#script).
Use the verified release tag as `TAG` and the verified `sha256:...` digests for
`charts/devicechain-fleet` and `operator` as `FLEET_CHART_DIGEST` and `OPERATOR_DIGEST`.

```bash
helm install devicechain-fleet "oci://ghcr.io/devicechain-io/charts/devicechain-fleet@$FLEET_CHART_DIGEST" \
  --kube-context <management-context> --namespace dc-fleet --create-namespace \
  --set-string "image.tag=$TAG" --set-string "image.digest=$OPERATOR_DIGEST"
```

For a source checkout of the same release, use `deploy/helm/devicechain-fleet` as the chart path and supply the same image settings.

Only one fleet manager can be installed on a cluster: every object has a fixed name,
so a second release collides with the first and Helm refuses it.

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `image.registry` | `ghcr.io/devicechain-io` | Registry the `operator` image is pulled from, for a mirror. |
| `image.tag` | (required) | Release tag, for example `v1.17.0`. |
| `image.digest` | `""` | Optional `sha256:` digest to pin the image. |
| `image.pullPolicy` | `IfNotPresent` | Kubernetes image pull policy. |
| `imagePullSecrets` | `[]` | Pull Secrets in the release namespace. |
| `resources` | small requests and limits | CPU and memory requests and limits. |

Every other part of the workload — its mode, arguments, replica count and
permissions — is fixed by the chart. Unknown values are refused.

## Uninstall

```bash
helm uninstall devicechain-fleet --namespace dc-fleet
```

This removes the FleetManager record, the Deployment, the ServiceAccount and the
RBAC. Helm keeps the CustomResourceDefinition and the namespace.

## Compatibility

The fleet manager, this chart and its values are **Preview**: they may change in a
minor release, and any such change is listed in that release's notes.
