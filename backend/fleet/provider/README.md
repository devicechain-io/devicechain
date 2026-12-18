<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Fleet provider Preview

`fleet-provider` serves the project-scoped [OpenAPI contract](./openapi.yaml) over HTTPS. Inventory reads the operator's most recent Kubernetes observation. Adoption planning checks the registered enrollment and Instance incarnation before it returns a plan for review.

Released v2.0 Preview images can be installed through the [fleet chart](../../../deploy/helm/devicechain-fleet/README.md#install-the-provider-api). The chart uses an existing fleet database and serves its inventory. Use the following settings for a standalone deployment, including when running separate read-only cluster observers.

- Run the fleet [migration chain](../schema/migrations.go). Set `DC_PROVIDER_DB_DSN` to a connection with `search_path=fleet`. The process reads project grants and stores cluster observations.
- Register projects in `provider_projects`, grant principals `inventory:read` or `adoption:plan` through `provider_project_grants`, and register clusters in `provider_clusters`. Each grant names the issuer, the subject and the identity incarnation of a verified token. The incarnation is `auth.IdentityIncarnation` of the token's session epoch (`sep`), so a deleted and re-created identity with the same sign-in name holds none of the grants of the one it replaced. A password or second-factor reset, a disable and a sign-out-everywhere start a new incarnation too, and a token without an epoch or a sign-in id (`sid`) is refused. The actor carries the sign-in id too, so an approval can name the sign-in it was given under. As on the admin plane, the provider verifies the signature only, so a token already issued keeps its incarnation until it expires (the access-token lifetime). Set `registered_enrollment_uid` to the UID verified during registration. A new enrollment requires a new verification.
- Set `DC_PROVIDER_CLUSTER_READERS` to a JSON file containing an array of read-only client entries with exactly the fields `project`, `clusterId`, and `kubeconfig`. Use nonblank strings and supply each field once. All clients must load before any reader starts. Each client needs `get` on the cluster-scoped `ExecutorEnrollment` named `cluster` and `list` on `Instance`. The kubeconfigs stay on the provider host.
- Set `DC_PROVIDER_ISSUER` and `DC_PROVIDER_AUTH_PUBLIC_KEY` to the provider's own user-management issuer and the path to its RS256 public key in PKIX PEM format. Clients send an identity token from that user-management: a person's console sign-in. A token carrying an audience, an OAuth client, a scope or a proposal authority is refused.
- Set `DC_PROVIDER_RELEASE` to the tag that supplied the build. For a stable version (`vX.Y.Z`), the command resolves that release's four profiles. Adoption planning uses the Instance's recorded `spec.imageVersion`, resolved against the build's catalog when it is that release and against a frozen catalog for earlier releases (`v1.14.0`, `v1.15.0` and `v1.16.0` share the same tables). A prerelease tag enables inventory with catalog resolution unavailable. When the catalog is unavailable for the recorded release, planning returns HTTP 422 with `code: ReleaseCatalogUnavailable` and the recorded `release`. That Instance remains visible in inventory. Hosts embedding the handler can supply additional catalogs through `ResolveAreas`.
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

Management has no HTTP endpoint. This build has no instance-side issuer, so adopted instances
stay observe-only. Neither an executor release allowlist nor an operation approval grants management.

Before management can be enabled, an authenticated channel from the registered instance must
deliver an explicit decision by its local administrator. Only that channel may insert a row in
`provider_management_approvals`. Each decision needs a new, globally unique nonempty `id`, the
exact `instance_uid`, `enrollment_uid` and accepted `plan_digest`, and initially null `consumed_at`
and `revoked_at`. Never derive this record from a provider grant or a discovery observation.
The provider's separate `management:authorize` decision consumes it once.

On revocation, set `revoked_at` and remove the corresponding authorization in one transaction.
Keep the approval row permanently so repeated delivery of its ID cannot restore access.
Removing only the authorization also stops submission and leaves the approval spent.
Retire that approval before issuing a replacement for the same plan. A replacement requires
a new provider decision and a fresh requester preflight.

Fetch the contract at `/provider/v1/openapi.yaml`. Capabilities report an empty executable action list, and execution requests return `NotExecutableInThisBuild`.
