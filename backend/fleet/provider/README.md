<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Fleet provider Preview

`fleet-provider` serves the project-scoped [OpenAPI contract](./openapi.yaml) over HTTPS. Inventory reads the operator's most recent Kubernetes observation. Adoption planning checks the registered enrollment and Instance incarnation before it returns a plan for review.

- Run the fleet [migration chain](../schema/migrations.go). Set `DC_PROVIDER_DB_DSN` to a connection with `search_path=fleet`. The process reads project grants and stores cluster observations.
- Register projects in `provider_projects`, grant principals `inventory:read` or `adoption:plan` through `provider_project_grants`, and register clusters in `provider_clusters`. Each grant pairs the issuer and subject from a verified token. Set `registered_enrollment_uid` to the UID verified during registration. A new enrollment requires a new verification.
- Set `DC_PROVIDER_CLUSTER_READERS` to a JSON file containing an array of read-only client entries with `project`, `clusterId`, and `kubeconfig`. Each client needs `get` on the cluster-scoped `ExecutorEnrollment` named `cluster` and `list` on `Instance`. The kubeconfigs stay on the provider host.
- Set `DC_PROVIDER_ISSUER`, `DC_PROVIDER_AUDIENCE`, and `DC_PROVIDER_AUTH_PUBLIC_KEY` to the trusted token issuer, provider audience, and path to its RS256 public key in PKIX PEM format. Clients send an identity bearer token for that audience.
- Set `DC_PROVIDER_RELEASE` to the release that supplied the compiled area catalog. The command resolves that release's four profiles. Hosts embedding the handler can supply additional catalogs through `ResolveAreas`.
- Set `DC_PROVIDER_TLS_CERT` and `DC_PROVIDER_TLS_KEY` to the HTTPS certificate and key paths. `DC_PROVIDER_LISTEN` defaults to `127.0.0.1:9443`.

Fetch the contract at `/provider/v1/openapi.yaml`. Capabilities report an empty executable action list, and execution requests return `NotExecutableInThisBuild`.
