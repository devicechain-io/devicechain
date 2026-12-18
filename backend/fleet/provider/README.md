<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Fleet provider Preview

`fleet-provider` serves the project-scoped [OpenAPI contract](./openapi.yaml) over HTTPS. Inventory reads the operator's most recent Kubernetes observation. Adoption planning checks the registered enrollment and Instance incarnation before it returns a plan for review.

Released v2.0 Preview images can be installed through the [fleet chart](../../../deploy/helm/devicechain-fleet/README.md#install-the-provider-api). The chart uses an existing fleet database and serves its inventory. Use the following settings for a standalone deployment, including when running separate read-only cluster observers.

- Run the fleet [migration chain](../schema/migrations.go). Set `DC_PROVIDER_DB_DSN` to a connection with `search_path=fleet`. The process reads project grants and stores cluster observations.
- Register projects in `provider_projects`, grant principals `inventory:read` or `adoption:plan` through `provider_project_grants`, and register clusters in `provider_clusters`. Each grant names the issuer, the subject and the identity incarnation. For browser sessions see below. For bearer tokens the incarnation is `auth.IdentityIncarnation` of the token's session epoch (`sep`), so a deleted and re-created identity with the same sign-in name holds none of the grants of the one it replaced. A password or second-factor reset, a disable and a sign-out-everywhere start a new incarnation too, and a token without an epoch or a sign-in id (`sid`) is refused. The actor carries the sign-in id too, so an approval can name the sign-in it was given under. As on the admin plane, the provider verifies the signature only, so a token already issued keeps its incarnation until it expires (the access-token lifetime). Set `registered_enrollment_uid` to the UID verified during registration. A new enrollment requires a new verification.
- Set `DC_PROVIDER_CLUSTER_READERS` to a JSON file containing an array of read-only client entries with exactly the fields `project`, `clusterId`, and `kubeconfig`. Use nonblank strings and supply each field once. All clients must load before any reader starts. Each client needs `get` on the cluster-scoped `ExecutorEnrollment` named `cluster` and `list` on `Instance`. The kubeconfigs stay on the provider host.
- Set `DC_PROVIDER_ISSUER` and `DC_PROVIDER_AUTH_PUBLIC_KEY` to the provider's own user-management issuer and the path to its RS256 public key in PKIX PEM format. Clients send an identity token from that user-management: a person's console sign-in. A token carrying an audience, an OAuth client, a scope or a proposal authority is refused.
- For a non-owner adoption login, set `DC_PROVIDER_ADOPTION_KEYS` to the JSON object mapping project IDs to their adoption keys. Follow the [fleet chart's key provisioning and policy activation steps](../../../deploy/helm/devicechain-fleet/README.md#install-the-provider-api). On upgrades, enable the policies once every serving provider pod has the new image and keys.
- Set `DC_PROVIDER_RELEASE` to the tag that supplied the build. For a stable version (`vX.Y.Z`), the command resolves that release's four profiles. Adoption planning uses the Instance's recorded `spec.imageVersion`, resolved against the build's catalog when it is that release and against a frozen catalog for earlier releases (`v1.14.0`, `v1.15.0`, `v1.16.0`, and `v1.17.0` share the same tables; `v1.18.0` is refused until its tag is compared). A candidate resolves its exact tag and the frozen earlier releases. For the corresponding final or a different candidate of that version, the refusal includes `reason: PrereleaseCatalogMismatch`. When the catalog is unavailable for the recorded release, planning returns HTTP 422 with `code: ReleaseCatalogUnavailable` and the recorded `release`. That Instance remains visible in inventory. Hosts embedding the handler can supply additional catalogs through `ResolveAreas`.
- Set `DC_PROVIDER_TLS_CERT` and `DC_PROVIDER_TLS_KEY` to the HTTPS certificate and key paths. `DC_PROVIDER_LISTEN` defaults to `127.0.0.1:9443`.

## Browser sessions

For the installed console, see the [chart settings](../../../deploy/helm/devicechain-fleet/README.md#browser-sign-in).
Standalone providers enable the same console by mounting the built fleet app at `/srv/fleet`
and setting all four environment variables below.

- `DC_PROVIDER_ORIGIN` is the console HTTPS origin, without a trailing slash.
- `DC_PROVIDER_OIDC_ISSUER` is the trusted OIDC issuer with discovery, RS256 and stable, non-reassigned subjects. DeviceChain user-management issues no ID tokens yet, so its accounts use the bearer API above, not the browser console.
- `DC_PROVIDER_OIDC_CLIENT_ID` is the public client registered for `<origin>/auth/callback` with code flow, S256 and scope `openid`.
- `DC_PROVIDER_SESSION_KEY` names a file containing 32 random bytes shared by replicas.

The provider redeems the code, verifies the ID token against the issuer's JWKS and discards
the upstream tokens. It creates a fresh sign-in ID and an encrypted HttpOnly cookie for
at most 15 minutes, bounded by ID token expiry. The browser fetches its session binding
from `/auth/session` into memory and sends it in `X-Fleet-Session` with project requests.
Signing out clears the local cookies. It does not end the upstream session. Rotate the
session key across all replicas to invalidate outstanding cookies.

Grant the exact verified `iss` and `sub` with incarnation `oidc1.<client-id>`.
For example, for client `fleet-console` and an independently verified subject:

```sql
INSERT INTO fleet.provider_project_grants (project_id, issuer, subject, incarnation, permission)
SELECT 'west', 'https://identity.example.com', 'operator-subject', 'oidc1.fleet-console', permission
FROM (VALUES ('inventory:read'), ('adoption:plan'), ('adoption:accept')) AS grants(permission);
```

Grant only the permissions needed. Revoking a project grant takes effect on the next request.
An email address, an issuer group or an existing bearer grant cannot substitute for this mapping.

Planning against a binding whose enrollment has since been replaced returns HTTP 409 `StaleBinding`.

To accept a plan, grant the same identity `adoption:accept` in that project and POST
`{"digest":"<plan digest>"}` to `/provider/v1/projects/{project}/instance-adoptions` within 15 minutes.
Plans issued by older pods have no stored receipt. Request a fresh plan if the receipt is missing.
Success returns 204 and inventory shows `observeOnly`.

A plan is accepted once, even if its adoption is removed before the plan would expire; adopting again needs a new plan.
Repeated acceptance returns 409 `StaleBinding` while the plan's receipt is stored. The first plan issued
in the project after the receipt expires removes it, and repeated acceptance then returns 404 `NotFound`,
the same answer as for a digest that was never issued or belongs to another project.

Management authorization is separate and has no HTTP endpoint.

Fetch the contract at `/provider/v1/openapi.yaml`. Capabilities report an empty executable action list, and execution requests return `NotExecutableInThisBuild`.
