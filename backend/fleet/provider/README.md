<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Fleet provider Preview

`fleet-provider` serves the project-scoped [OpenAPI contract](./openapi.yaml) over HTTPS. Inventory reads the operator's most recent Kubernetes observation. Adoption planning checks the registered enrollment and Instance incarnation before it returns a plan for review.

The [provider identity contract](./identity-contract.md) defines the claims, trust roots and project grants for the optional built-in and external browser sign-in paths.

Released v2.0 Preview images can be installed through the [fleet chart](../../../deploy/helm/devicechain-fleet/README.md#install-the-provider-api). The chart uses an existing fleet database and serves its inventory. Use the following settings for a standalone deployment, including when running separate read-only cluster observers.

- Run the fleet [migration chain](../schema/migrations.go). Set `DC_PROVIDER_DB_DSN` to a connection with `search_path=fleet`. The process reads project grants and stores cluster observations.
- Register projects in `provider_projects`, grant principals `inventory:read`, `usage:read` or `adoption:plan` through `provider_project_grants`, and register clusters in `provider_clusters`. Each grant names the issuer, the subject and the identity incarnation of a verified token. The incarnation is `auth.IdentityIncarnation` of the token's session epoch (`sep`), so a deleted and re-created identity with the same sign-in name holds none of the grants of the one it replaced. A password or second-factor reset, a disable and a sign-out-everywhere start a new incarnation too, and a token without an epoch or a sign-in id (`sid`) is refused. The actor carries the sign-in id too, so an approval can name the sign-in it was given under. As on the admin plane, the provider verifies the signature only, so a token already issued keeps its incarnation until it expires (the access-token lifetime). Set `registered_enrollment_uid` to the UID verified during registration. A new enrollment requires a new verification.
- Set `DC_PROVIDER_CLUSTER_READERS` to a JSON file containing an array of read-only client entries with the fields `project`, `clusterId`, and `kubeconfig`, and optionally `"operate": true` ([Changes](#changes)). Use nonblank strings and supply each field once. All clients must load before any reader starts. Each client needs `get` on the cluster-scoped `ExecutorEnrollment` named `cluster` and `list` on `Instance`. The kubeconfigs stay on the provider host. To collect usage, each client also needs `get` on the usage ConfigMaps of the instances that publish them. The owner of each instance grants it by binding the instance's `dc-<instance>-usage-reader` Role.
- A separate observer with its own non-owner database login needs these grants to keep collected usage:

  ```sql
  GRANT SELECT, INSERT, UPDATE ON fleet.provider_usage_sources, fleet.provider_usage_reports,
      fleet.provider_usage_days TO fleet_observer;
  GRANT SELECT, INSERT ON fleet.provider_usage_corrections TO fleet_observer;
  GRANT USAGE ON SEQUENCE fleet.provider_usage_corrections_id_seq TO fleet_observer;
  ```
- Set `DC_PROVIDER_ISSUER` and `DC_PROVIDER_AUTH_PUBLIC_KEY` to the provider's own user-management issuer and the path to its RS256 public key in PKIX PEM format. Clients send an identity token from that user-management: a person's console sign-in. A token carrying an audience, an OAuth client, a scope or a proposal authority is refused.
- For a non-owner adoption login, set `DC_PROVIDER_ADOPTION_KEYS` to the JSON object mapping project IDs to their adoption keys. Follow the [fleet chart's key provisioning and policy activation steps](../../../deploy/helm/devicechain-fleet/README.md#install-the-provider-api). On upgrades, enable the policies once every serving provider pod has the new image and keys.
- Set `DC_PROVIDER_RELEASE` to the tag that supplied the build. Adoption planning resolves the Instance's recorded `spec.imageVersion` against the build's catalog for that exact tag, including prerelease tags, or against a frozen catalog for supported earlier releases. The exact releases from `v1.14.0` through `v1.18.0` share the same frozen tables. When the catalog is unavailable for the recorded release, planning returns HTTP 422 with `code: ReleaseCatalogUnavailable` and the recorded `release`. That Instance remains visible in inventory. Hosts embedding the handler can supply additional catalogs through `ResolveAreas`.
- Set `DC_PROVIDER_TLS_CERT` and `DC_PROVIDER_TLS_KEY` to the HTTPS certificate and key paths. `DC_PROVIDER_LISTEN` defaults to `127.0.0.1:9443`.

Planning against a binding whose enrollment has since been replaced returns HTTP 409 `StaleBinding`.

To accept a plan, grant the same identity `adoption:accept` in that project and POST
`{"digest":"<plan digest>"}` to `/provider/v1/projects/{project}/instance-adoptions` within 15 minutes.
Plans issued by older pods have no stored receipt. Request a fresh plan if the receipt is missing.
Success returns 204 and inventory shows `observeOnly`.

A plan is accepted once, even if its adoption is removed before the plan would expire; adopting again needs a new plan.
Repeated acceptance returns 409 `StaleBinding` while the plan's receipt is stored. The first plan issued
in the project after the receipt expires removes it, and repeated acceptance then returns 404 `NotFound`,
the same answer as for a digest that was never issued or belongs to another project.

## Management

Adoption is observe-only. An instance can be changed only after two separate decisions:

1. The instance's owner runs `dcctl executor manage <instance> --plan sha256:<plan digest>` on the
   instance's own cluster. The provider's role there cannot write the enrollment that holds it.
2. An identity with `management:authorize` posts `{"digest":"<plan digest>"}` to
   `/instances/{id}/management` from the console's built-in sign-in. A bearer token and an
   external sign-in are refused here and on every change below: their standing cannot be checked.

`GET /instances/{id}/management` shows where both stand. Neither a release allowlist nor an
operation approval grants management.

The observer copies the owner's entries from the verified enrollment into
`provider_management_approvals`, only for an instance that cluster listed under that enrollment.
The provider's decision spends an approval once. When the owner withdraws an entry
(`dcctl executor unmanage`) or replaces it, the next observation revokes the approval and deletes
the authorization in one transaction. The approval row stays, so its ID can never restore access:
the owner approves again, which is a new ID, and the provider confirms again. The instance's executor
checks the owner's entry itself, so a withdrawal holds even while the provider is not observing.

## Changes

With the console's own sign-in, a person can upgrade a managed instance or change its areas.
`/instances/{id}/preflight` says what stands in the way. `POST /instances/{id}/operations`
(`operations:request`) journals the request. `POST .../approvals` (`operations:approve`) needs a
sign-in with a one-time code from the last minutes. A recovery code signs in and approves nothing. A requester may be the only approver, after a wait and by typing a
phrase. Nobody receives these permissions automatically: grant them with
`dcctl fleet-manager provider grant`.

The API process has no cluster credential. An observer started with `"operate": true` for a cluster
sends its approved changes as `InstanceOperation` objects. That entry's kubeconfig also needs the
`dc-executor-requester` ClusterRole, and the process needs `DC_PROVIDER_ADOPTION_KEYS` and a
database login that, beside the inventory, can write the operation tables and lock (`UPDATE`)
`provider_adoptions` and the two management tables. Use another login than the API's. Row security is on for the management and
operation tables from their migration: a login that does not own them sees and writes only the
project whose adoption key it holds, and an observer without that key records no approval and sends no change: its log names the project,
and preflight answers `DeliveryOff`. Removing the entry, or the field, stops new
changes. A change is written once: the reservation is in the database before the write.

- A change that could not be sent within 15 minutes fails as `NotSubmitted`. Nothing ran.
- A change that was sent is followed until the instance's executor reports its end, however long
  that takes. A crash of the console, the observer or the runner never makes it a success or a failure.
- When the provider cannot learn the outcome, `progress.attention` says why. After looking at the
  instance, a person ends the tracking with `POST .../close`. That stops nothing on the cluster.

Fetch the contract at `/provider/v1/openapi.yaml`. Launch, and changes on a provider without the
console, return `NotExecutableInThisBuild`. Capabilities keep reporting an empty action list: use the
preflight.

## Browser sessions

Use the [console setup and rotation procedure](../../../deploy/helm/devicechain-fleet/README.md#enable-the-provider-console).
The public PKCE client keeps a pending sign-in in a sealed cookie for ten
minutes. Starting sign-in writes no database rows. The optional `returnTo`
is a local path of up to 2,048 ASCII bytes without queries or fragments.
After exchange, Fleet inserts the session under the unique flow ID. Logout
can claim that ID first to cancel an in-flight callback. Logout also ends
the presented Fleet session, including copies of its cookie. The issuer
session stays open. Rows are collected on completion or logout once the
database clock has passed both the flow and session expiries.

The console uses a secure HttpOnly cookie and an in-memory binding. Built-in
sessions expire within five minutes and require current provider identity
standing on every request. A refused session ends immediately. An unavailable
check denies access with HTTP 503 and allows retry. External sessions expire
within fifteen minutes. Both lifetimes are capped by ID token expiry. Every
project request checks current Fleet grants. Grant external users by exact
issuer, immutable subject and `oidc1.` followed by the registered client ID.
Planning and accepting an observation update Fleet records only.
