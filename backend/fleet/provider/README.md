<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Fleet provider Preview

`fleet-provider` serves the project-scoped [OpenAPI contract](./openapi.yaml) over HTTPS. Inventory reads the operator's most recent Kubernetes observation. Adoption planning checks the registered enrollment and Instance incarnation before it returns a plan for review.

- Run the fleet [migration chain](../schema/migrations.go). Set `DC_PROVIDER_DB_DSN` to a connection with `search_path=fleet`. The process reads project grants and stores cluster observations.
- Register projects in `provider_projects`, grant principals `inventory:read` or `adoption:plan` through `provider_project_grants`, and register clusters in `provider_clusters`. Each grant names the issuer, the subject and the identity incarnation of a verified token. The incarnation is `auth.IdentityIncarnation` of the token's session epoch (`sep`), so a deleted and re-created identity with the same sign-in name holds none of the grants of the one it replaced. A password or second-factor reset, a disable and a sign-out-everywhere start a new incarnation too, and a token without an epoch is refused. Set `registered_enrollment_uid` to the UID verified during registration. A new enrollment requires a new verification.
- Set `DC_PROVIDER_CLUSTER_READERS` to a JSON file containing an array of read-only client entries with `project`, `clusterId`, and `kubeconfig`. Each client needs `get` on the cluster-scoped `ExecutorEnrollment` named `cluster` and `list` on `Instance`. The kubeconfigs stay on the provider host.
- Set `DC_PROVIDER_ISSUER`, `DC_PROVIDER_AUDIENCE`, and `DC_PROVIDER_AUTH_PUBLIC_KEY` to the trusted token issuer, provider audience, and path to its RS256 public key in PKIX PEM format. Clients send an identity bearer token for that audience.
- Set `DC_PROVIDER_RELEASE` to the release that supplied the compiled area catalog. The command resolves that release's four profiles. Adoption planning uses the Instance's recorded `spec.imageVersion`, resolved against the build's catalog when it is that release and against the frozen catalog of the previous release (`v1.14.0`) otherwise. If neither applies, the provider returns HTTP 422 with `code: ReleaseCatalogUnavailable` and the recorded `release`. That Instance remains visible in inventory. Hosts embedding the handler can supply additional catalogs through `ResolveAreas`.
- Set `DC_PROVIDER_TLS_CERT` and `DC_PROVIDER_TLS_KEY` to the HTTPS certificate and key paths. `DC_PROVIDER_LISTEN` defaults to `127.0.0.1:9443`.

Fetch the contract at `/provider/v1/openapi.yaml`. Capabilities report an empty executable action list, and execution requests return `NotExecutableInThisBuild`.
