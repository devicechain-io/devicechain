# DeviceChain fleet manager chart (Preview)

This chart installs the **Preview** DeviceChain fleet manager on a management
cluster. By default it installs a FleetManager record and an observer of that record.
The optional provider API serves project-scoped inventory over HTTPS. Both workloads
are observe-only.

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

The default installation has no Service or ingress. The observer pod's readiness
probe shows that the observer is running.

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

### Optional provider identity runtime

Set `providerIdentity.enabled` to `true` independently of the API. Supply
`issuer` (a dedicated HTTPS origin), `imageDigest` for `user-management` and
`brokerImageDigest` for `dc-nats-server` under `providerIdentity`. Both use the
release registry and tag. The runtime starts without managed instances, tenants
or accounts. Only the fleet provider can reach its HTTPS Service on port 9443
under the supplied NetworkPolicy. This Preview exposes `GET /oauth/jwks` only.
It answers `503` when the signing keys cannot be confirmed against the database.
Browser login, account bootstrap and fleet grants are separate work. The realm's
accounts are its own: each signs in with its own password and second factor, and
a link to an external identity provider neither replaces nor blocks that.

Prepare an empty PostgreSQL database with its own owner and a token-safe name
such as `identity`. The owner runs the user-management migrations. Set a database
comment matching the issuer exactly, for example
`COMMENT ON DATABASE identity IS 'devicechain-provider-identity:v1:https://login.example.org'`.
Never mark an instance or fleet database. Use a cluster with NetworkPolicy
enforcement and a default storage class for the single 2 GiB broker volume.
A broker outage interrupts authentication.

Create five independent Secrets in the release namespace. Pass only their
names in Helm values. Keep the root key in separate escrow alongside backups
of the identity database, which holds the sealed signing key.

| Setting under `providerIdentity` | Secret keys |
| --- | --- |
| `databaseSecretName` | `host`, `port`, `database`, `username`, `password`, `ca.crt` for TLS server verification |
| `rootSecretName` | `root-key` containing the base64 text of 32 fresh random bytes |
| `tlsSecretName` | `tls.crt` and `tls.key` for `devicechain-fleet-identity` |
| `brokerSecretName` | Independent random `app-password` and `identity-password`, plus the broker CA in `ca.crt` |
| `brokerTlsSecretName` | `tls.crt` and `tls.key` for the DNS name `devicechain-fleet-identity-nats` |

### Install the provider API

Starting with the v2.0 Preview, use Helm with `provider.enabled: true` to add the
`devicechain-fleet-provider` Deployment and ClusterIP Service. The chart supplies
HTTPS on port `9443`. Use direct Helm management for a provider-enabled release.

1. Prepare a separate PostgreSQL database with the release's
   [fleet migration chain](https://github.com/devicechain-io/devicechain/blob/main/backend/fleet/schema/migrations.go)
   applied by your database administrator. Provision the project and identity grants
   using the [provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider).
   Use a dedicated, non-owner login. After running the migrations, apply these grants
   as the database administrator, replacing `fleet_provider` with the provider login.

   ```sql
   GRANT USAGE ON SCHEMA fleet TO fleet_provider;
   GRANT SELECT ON fleet.provider_project_grants, fleet.provider_clusters,
       fleet.provider_instances, fleet.provider_adoption_plans, fleet.provider_adoption_keys TO fleet_provider;
   GRANT UPDATE (adoption_lock) ON fleet.provider_project_grants, fleet.provider_clusters TO fleet_provider;
   GRANT INSERT (digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at),
       UPDATE (consumed_at), DELETE ON fleet.provider_adoption_plans TO fleet_provider;
   GRANT INSERT (plan_digest, project_id, cluster_id, enrollment_uid, instance_id, instance_name,
       instance_uid, generation, actor_issuer, actor_subject, actor_incarnation, actor_sid, accepted_at)
       ON fleet.provider_adoptions TO fleet_provider;
   GRANT UPDATE (adopted) ON fleet.provider_instances TO fleet_provider;
   ```

   PostgreSQL requires an UPDATE privilege for row locks. The two `adoption_lock`
   columns are generated constants so the role can lock grant and cluster rows
   without editing their data. Plan issuance also deletes expired plan receipts.
   Set `search_path=fleet` in the connection string and configure PostgreSQL TLS
   with server identity verification. A project without observations has empty inventory.
   Use a login without `BYPASSRLS`, membership in a database owner role, or write
   access to `provider_adoption_keys`.

   The `UPDATE (adopted)` grant on `provider_instances` applies across projects,
   even after enabling adoption row-level security (RLS). The database login can
   change another project's observe-only inventory marker and interfere with
   legitimate adoption or management checks. Adoption receipts and management
   authorizations still require their own checks and privileges.

   The provider sends adoption keys as bind parameters. When logging fleet
   database statements, set `log_parameter_max_length = 0` and
   `log_parameter_max_length_on_error = 0` to keep those parameters out of
   PostgreSQL logs. A multi-project provider pod holds all its configured keys,
   so access to the pod can expose those keys. RLS limits misuse of the database
   login without the matching project keys. See [PostgreSQL logging settings](https://www.postgresql.org/docs/16/runtime-config-logging.html).
2. In the release namespace, create the three Secrets below from your credential
   store or files. The issuer must exactly match the `iss` claim of the provider's
   identity tokens. Use the provider identity issuer's RSA verification key and a
   TLS certificate valid for the hostname clients will use.

   | Example Secret name | Required keys |
   | --- | --- |
   | `fleet-db` | `dsn` contains the PostgreSQL connection string. |
   | `fleet-auth` | `public.pem` contains the issuer's RS256 public key in PKIX PEM format. `adoption-keys.json` maps adoption-enabled project IDs to their keys. |
   | `fleet-tls` | `tls.crt` contains the HTTPS certificate chain and `tls.key` its private key. |

   The provider logs a startup warning if `adoption-keys.json` is missing or
   empty. Inventory remains available. After RLS activation, adoption requests
   without a valid project key are refused.

   Generate a distinct key for each project using `openssl rand -hex 32`. Put
   the key in `adoption-keys.json` as a JSON string value under its project ID.
   Keep these keys separate from the database login. Hash each exact key string
   as UTF-8 with SHA-256, without a trailing newline. As database owner, insert
   the project ID and hash using this statement with the two placeholders
   replaced.

   ```sql
   INSERT INTO fleet.provider_adoption_keys (project_id, key_hash)
       VALUES ('<project-id>', decode('<sha256-hex>', 'hex'));
   ```

   For rotation, insert the new hash first, update the Secret, and restart the
   provider pods. Delete the old hash once all serving pods have the new key.

3. Use the signed release manifest to obtain the `operator` and `fleet-provider`
   image digests. Save the tag, digests, issuer and Secret names in `fleet-values.yaml`.

   ```yaml
   image:
     tag: v2.0.0
     digest: <operator-sha256-digest>
   provider:
     enabled: true
     imageDigest: <fleet-provider-sha256-digest>
     issuer: https://identity.example.com
     databaseSecretName: fleet-db
     authSecretName: fleet-auth
     tlsSecretName: fleet-tls
   ```

4. Install the fleet chart from the matching release, whose OCI chart version is
   the release tag without the leading `v`. The following example assumes `dc-fleet`
   already exists and holds the Secrets.

   ```bash
   helm install devicechain-fleet oci://ghcr.io/devicechain-io/charts/devicechain-fleet \
     --version 2.0.0 --kube-context <management-cluster-context> \
     --namespace dc-fleet --values fleet-values.yaml
   ```

5. Enable the adoption policies as the table owner. On a fresh installation you
   can do this as soon as the grants and keys are provisioned. On an upgrade,
   apply the migration and grants first, provision the keys, and complete the
   provider rollout before running this block. Check that every serving pod is
   on the new image and has the keys. Until activation, both pod versions can
   handle adoption under the previous database grants. Complete this step before
   relying on PostgreSQL project isolation. Once enabled, planning and acceptance
   require a valid key for the requested project.

   ```sql
   BEGIN;
   ALTER TABLE fleet.provider_adoption_plans ENABLE ROW LEVEL SECURITY;
   ALTER TABLE fleet.provider_adoptions ENABLE ROW LEVEL SECURITY;
   COMMIT;
   ```

The API pod runs without a mounted Kubernetes API token or target cluster
credentials. Use the private Service from the management cluster, or port-forward
it for local access and verify TLS against the certificate's hostname. The OpenAPI
contract is at `/provider/v1/openapi.yaml`. Project requests need a console identity
token with a session epoch and sign-in ID, and a grant for the requested action.
Adoption records a review and keeps the Instance observe-only. Capabilities list
zero executable actions, and authorized instance-creation and operation requests
return HTTP 501. Prerelease images serve
inventory with release catalog resolution unavailable. Restart the provider pods
after replacing the DSN, verification key, adoption keys or serving certificate.

## Values

| Value | Default | Meaning |
| --- | --- | --- |
| `image.registry` | `ghcr.io/devicechain-io` | Registry the `operator` image is pulled from, for a mirror. |
| `image.tag` | (required) | Release tag, for example `v1.17.0`. |
| `image.digest` | `""` | Optional `sha256:` digest to pin the image. |
| `image.pullPolicy` | `IfNotPresent` | Kubernetes image pull policy. |
| `imagePullSecrets` | `[]` | Pull Secrets in the release namespace. |
| `resources` | small requests and limits | CPU and memory requests and limits. |
| `provider.enabled` | `false` | Deploy the provider API and private HTTPS Service. |
| `provider.imageDigest` | `""` | Required when enabled. The `fleet-provider` image's release digest. The provider shares `image.registry`, `image.tag` and `image.pullPolicy` with the observer. |
| `provider.issuer` | `""` | Required when enabled. Expected identity token issuer. |
| `provider.databaseSecretName` | `""` | Required when enabled. Secret containing `dsn`. |
| `provider.authSecretName` | `""` | Required when enabled. Secret containing `public.pem` and `adoption-keys.json` for adoption-enabled projects. |
| `provider.tlsSecretName` | `""` | Required when enabled. Secret containing `tls.crt` and `tls.key`. |

Every other part of the workload — its mode, arguments, replica count and
permissions — is fixed by the chart. Unknown values are refused.

## Uninstall

```bash
helm uninstall devicechain-fleet --namespace dc-fleet
```

This removes the FleetManager record, the workloads, the ServiceAccount and the
RBAC, along with the provider Service if enabled. Helm keeps the
CustomResourceDefinition and the namespace. The pre-provisioned Secrets and
database remain under their owners' control.

## Compatibility

The fleet manager, this chart and its values are **Preview**: they may change in a
minor release, and any such change is listed in that release's notes.
