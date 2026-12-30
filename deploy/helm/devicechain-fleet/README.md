# DeviceChain fleet manager chart

This chart installs the DeviceChain fleet manager on a management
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
release registry and tag. With the console off, only the fleet provider can reach its HTTPS
Service on port 9443 under the supplied NetworkPolicy. Use a cluster with
NetworkPolicy enforcement and a default storage class for the single 2 GiB
broker volume. A broker outage interrupts authentication.

Use the [provider bootstrap guide](https://github.com/devicechain-io/devicechain/blob/main/backend/cli/bootstrap/provider-identity.md)
to prepare the dedicated database offline. The serving login must be the
restricted runtime role. Startup verifies the migrations and privileges.
For a seeded realm set `providerIdentity.login.clientId` and
`providerIdentity.login.callback` to the exact plan values. This enables the
private enrollment and OpenID routes. Without `login`, only public keys are
served and any registered client prevents startup. Keep the seeded provider off until you complete the console setup below.

Create five independent Secrets in the release namespace. Pass only their
names in Helm values. Keep the root key in separate escrow alongside backups
of the identity database, which holds the sealed signing key.

| Setting under `providerIdentity` | Secret keys |
| --- | --- |
| `databaseSecretName` | `host`, `port`, `database`, `username`, `password`, `ca.crt` for TLS server verification |
| `rootSecretName` | `root-key` containing the base64 text of 32 fresh random bytes |
| `tlsSecretName` | `tls.crt` and `tls.key` covering the issuer hostname |
| `brokerSecretName` | Independent random `app-password` and `identity-password`, plus the broker CA in `ca.crt` |
| `brokerTlsSecretName` | `tls.crt` and `tls.key` for the DNS name `devicechain-fleet-identity-nats` |

### Install the provider API

Starting with the v2.0 Preview, `provider.enabled: true` adds the
`devicechain-fleet-provider` Deployment and ClusterIP Service. The chart supplies
HTTPS on port `9443`. Install a new provider with `dcctl fleet-manager provider install`;
the steps below describe the chart's inputs and the grants it expects, not a separate
install path. Upgrade that console only with [`dcctl fleet-manager provider upgrade`](https://docs.devicechain.io/deployment/fleet-manager#rerun).
dcctl retains the running observer image and verifies both databases and all endpoints.
A provider enabled on v1.18 through this chart keeps upgrading with `helm upgrade` and its
values file; add `ca.crt` to its database Secret first.

1. Prepare a separate PostgreSQL database with the release's
   [fleet migration chain](https://github.com/devicechain-io/devicechain/blob/main/backend/fleet/schema/migrations.go)
   applied by your database administrator. Provision the project and identity grants
   using the [provider setup notes](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider).
   Use a dedicated, non-owner login. After running the migrations, apply these grants
   as the database administrator, replacing `fleet_provider` with the provider login.
   The provider records every change of a tenant's placement in `audit_events`. dcctl
   creates that table, so its statements change nothing where it already exists.

   ```sql
   CREATE TABLE IF NOT EXISTS fleet.audit_events (
       id bigserial PRIMARY KEY, occurred_time timestamptz NOT NULL, tenant_id text,
       category text NOT NULL, actor text, table_name text, operation text NOT NULL,
       entity_pk text, entity_label text, rows_affected bigint,
       client_id text, session_id text, on_behalf_of text, proposal text);
   CREATE INDEX IF NOT EXISTS idx_audit_tenant_time ON fleet.audit_events (tenant_id, occurred_time DESC);
   GRANT USAGE ON SCHEMA fleet TO fleet_provider;
   GRANT SELECT, INSERT ON fleet.audit_events TO fleet_provider;
   GRANT USAGE ON SEQUENCE fleet.audit_events_id_seq TO fleet_provider;
   GRANT SELECT ON fleet.provider_project_grants, fleet.provider_clusters,
       fleet.provider_instances, fleet.provider_adoption_plans, fleet.provider_adoption_keys TO fleet_provider;
   GRANT SELECT ON fleet.provider_usage_sources, fleet.provider_usage_reports,
       fleet.provider_usage_days, fleet.provider_usage_corrections TO fleet_provider;
   GRANT UPDATE (adoption_lock) ON fleet.provider_project_grants, fleet.provider_clusters TO fleet_provider;
   GRANT INSERT (digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at),
       UPDATE (consumed_at), DELETE ON fleet.provider_adoption_plans TO fleet_provider;
   GRANT INSERT (plan_digest, project_id, cluster_id, enrollment_uid, instance_id, instance_name,
       instance_uid, generation, actor_issuer, actor_subject, actor_incarnation, actor_sid, accepted_at)
       ON fleet.provider_adoptions TO fleet_provider;
   GRANT SELECT ON fleet.provider_adoptions, fleet.provider_management_approvals,
       fleet.provider_management_authorizations TO fleet_provider;
   GRANT UPDATE (consumed_at) ON fleet.provider_management_approvals TO fleet_provider;
   GRANT INSERT ON fleet.provider_management_authorizations TO fleet_provider;
   GRANT UPDATE (adopted) ON fleet.provider_instances TO fleet_provider;
   GRANT SELECT, INSERT, UPDATE, DELETE ON fleet.provider_browser_states TO fleet_provider;
   GRANT SELECT, INSERT (project_id, id, token, pending, request_id, instance_id, name, tier, pinned_https, pinned_mqtt,
       cluster_id, enrollment_uid, instance_name, instance_uid, https, mqtt, registered_at, registered_by),
       UPDATE (retired_at, retired_by, pending, https, mqtt, confirmed_at, confirmed_by) ON fleet.provider_placements TO fleet_provider;
   GRANT SELECT, INSERT ON fleet.provider_instance_operations, fleet.provider_instance_operation_events,
       fleet.provider_instance_operation_approvals, fleet.provider_instance_operation_dispatches TO fleet_provider;
   GRANT UPDATE (state, state_reason, last_progress_at, expires_at) ON fleet.provider_instance_operations TO fleet_provider;
   GRANT UPDATE (consumed_at) ON fleet.provider_instance_operation_approvals TO fleet_provider;
   GRANT SELECT ON fleet.provider_instance_operation_deliveries TO fleet_provider;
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

   Before upgrading, set `log_parameter_max_length = 0` and
   `log_parameter_max_length_on_error = 0` for the Fleet owner and runtime logins.
   Set `debug_print_parse`, `debug_print_rewritten` and `debug_print_plan`
   to `off`. Verify all five settings on existing sessions, including v1.18 pools.
   Role defaults apply at login. Drain and reconnect unverified pools and
   check the new sessions before versions overlap. Disable plan logging
   (`auto_explain.log_min_duration = -1` when loaded), parameter auditing and
   SQL-logging proxies on both provider and dcctl connections. Keep these
   protections in place. New pods check core logging and `auto_explain` before
   binding adoption keys and suppress error parameters in that transaction.
   Older pods lack those checks. A multi-project provider pod holds all its configured keys,
   so access to the pod can expose those keys. RLS limits misuse of the database
   login without the matching project keys. See [PostgreSQL logging settings](https://www.postgresql.org/docs/16/runtime-config-logging.html).
2. In the release namespace, create the three Secrets below from your credential
   store or files. The issuer must exactly match the `iss` claim of the provider's
   identity tokens. Use the provider identity issuer's RSA verification key and a
   TLS certificate valid for the hostname clients will use.

   | Example Secret name | Required keys |
   | --- | --- |
   | `fleet-db` | `dsn` contains the PostgreSQL connection string with `sslmode=verify-full`. Supply the database CA bundle as `ca.crt` for `PGSSLROOTCERT`. |
   | `fleet-auth` | `public.pem` contains the issuer's RS256 public key in PKIX PEM format. `adoption-keys.json` maps adoption-enabled project IDs to their keys. |
   | `fleet-tls` | `tls.crt` contains the HTTPS certificate chain and `tls.key` its private key. |

   Set `sslmode=verify-full` in `dsn` to verify the PostgreSQL server certificate
   and hostname. The `ca.crt` bundle supplies the trusted CA. Use a database
   hostname that matches the server certificate.

   When upgrading from v1.18, create a new database Secret with both keys before
   upgrading the chart. Set `provider.databaseSecretName` to the new Secret in
   the chart upgrade so the new pod starts with the CA and the matching DSN.
   Keep the old Secret in place until the rollout finishes.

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

   The management and operation tables have the same policies, enabled by their
   migration. Managing an Instance therefore needs the project's key from the start.

The API pod runs without a mounted Kubernetes API token or target cluster
credentials. Use the private Service from the management cluster, or port-forward
it for local access and verify TLS against the certificate's hostname. The OpenAPI
contract is at `/provider/v1/openapi.yaml`. Project requests need a console identity
token with a session epoch and sign-in ID, and a grant for the requested action.
Adoption records a review and keeps the Instance observe-only. Without the console,
authorized instance-creation and operation requests return HTTP 501. With it, a managed
Instance can be changed through an observer that is allowed to
[operate its cluster](https://github.com/devicechain-io/devicechain/tree/main/backend/fleet/provider#changes). Prerelease images serve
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
| `provider.databaseSecretName` | `""` | Required when enabled. Secret containing `dsn` and `ca.crt`. |
| `provider.authSecretName` | `""` | Required when enabled. Secret containing `public.pem` and `adoption-keys.json` for adoption-enabled projects. |
| `provider.tlsSecretName` | `""` | Required when enabled. Secret containing `tls.crt` and `tls.key`. |

Every other part of the workload — its mode, arguments, replica count and
permissions — is fixed by the chart. Unknown values are refused.

## Uninstall

For a console installed by dcctl, use v2.0 dcctl and follow
[Remove a provider](https://github.com/devicechain-io/devicechain/blob/main/backend/cli/bootstrap/provider-identity.md#remove-a-provider).
An observer uninstall alone cannot retire the routes, databases, Secrets or storage.

For an observer or a directly managed Helm release:

```bash
helm uninstall devicechain-fleet --namespace dc-fleet
```

This removes the FleetManager record, the workloads, the ServiceAccount and the
RBAC, along with the provider Service if enabled. Helm keeps the
CustomResourceDefinition and the namespace. The pre-provisioned Secrets and
database remain under their owners' control.

## Compatibility

The `FleetManager` resource, the observer chart and its observer values are covered by the
[versioning policy](https://docs.devicechain.io/deployment/versioning-policy#compatibility-surfaces).
The optional provider and its chart settings remain in Preview.

## Enable the provider console

Install the console on a new provider with `dcctl fleet-manager provider install`. These steps
describe the chart that dcctl renders. Use `dcctl fleet-manager provider upgrade` for that console.
A provider enabled on v1.18 through this chart keeps its `helm upgrade` steps.

Leave `provider.console` absent for the bearer-only API. Upgrade the Fleet
database and apply the runtime grants first. Bootstrap the dedicated identity
realm and configure `providerIdentity.login` from the seed plan. The prepared
`fleet-auth` marker deliberately prevents serving a seeded realm in PEM mode.
For an existing API rollout keep its existing credentials until the switch.

1. Upgrade the images with the console off. Start identity first on a new
   installation. Prepare a Gateway named `fleet-login-gateway` in the release
   namespace with a TLS passthrough listener named `fleet-console` on the
   console port. The Gateway must support Gateway API v1 TLSRoute. The
   provider certificate must cover the console hostname. Keep the browser
   origin off existing routes, including any route to the API Service.
2. Route the issuer’s exact `/oauth/authorize`, `/oauth/token`, `/oauth/jwks`,
   `/oauth/userinfo` and `/.well-known/openid-configuration` paths through your
   HTTPS gateway to `devicechain-fleet-identity:9443` over verified TLS.
   Label both the gateway namespace and its pods
   `devicechain.io/fleet-login-gateway=true`. Keep `/private/fleet/standing` and
   enrollment off public routes. Fleet connects directly to the identity Service
   for standing, verifying the issuer hostname. The issuer must also resolve from
   Fleet during staging. Disable query logging for callbacks.
3. Use the bootstrap Secrets `fleet-browser` (`cookie-key`) and `fleet-standing`
   (`credential`), each containing distinct base64 text encoding 32 random bytes.
   The console's `keySecretName` and `standingSecretName` select these Secrets. Both
   services use the same standing reference. The console's `trustSecretName` selects
   a dedicated `fleet-console-trust` Secret with `builtin.crt` (the issuer
   CA bundle) and `managed.json` (the bootstrap plan's Managed array, with exact
   `Issuer` and `Kids` fingerprint lists, or `[]` for an empty inventory).
   Update it before adding or rotating managed issuers. Fleet reads it at each
   key refresh. Use the same issuer on both workloads.
4. Stage sign-in by adding the following under `provider`, using the signed frontend image digest.
   Omit the default HTTPS port. Set `providerIdentity.login.clientId` to the same
   client and `providerIdentity.login.callback` to
   `https://fleet.example.org/auth/callback/builtin` exactly.

   ```yaml
   console:
     replicasReady: false
     origin: https://fleet.example.org
     clientId: fleet
     frontendDigest: <frontend-sha256-digest>
   ```

5. Wait for both rollouts to finish. Check that each provider endpoint returns
   HTTP 204 for an anonymous `GET /auth/session` over HTTPS. Only then does dcctl set
   `provider.console.replicasReady: true` in the publication revision. This
   publishes the console TLSRoute to `devicechain-fleet-provider:9443`.
   Check that the Gateway accepted the route before directing users to it.

For an optional external public PKCE client, register the exact
`https://fleet.example.org/auth/callback/external` redirect with the issuer.
Set `provider.console.external.issuer` and `.clientId` and add `external.crt`
and `external.json` to the trust Secret. Supply exact HTTPS pins named
`DiscoveryURL`, `JWKSURL`, `AuthorizationURL`, `TokenURL`, `UserinfoURL`
(omit if absent) and `Callback` in that JSON object. Fleet checks the installed
callback and discovery pins before serving. Test an actual external sign-in before relying on it. If the issuer refuses
the client, check the error code on the sign-in page and the registered redirect. The issuer must never reassign subjects.

### Rotate the cookie key

1. Create a fresh Secret with a new `cookie-key`. Keep `keySecretName` on the
   old Secret (default `fleet-browser`) and set `previousKeySecretName` to the
   new Secret. Wait for rollout completion. Every pod can now read either key.
2. Swap those two Secret names and roll again. Only the current key seals new
   cookies. Keep the old key for at least 15 minutes after the last old writer
   stops before removing `previousKeySecretName`.
