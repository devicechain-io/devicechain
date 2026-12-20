<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Preparing a provider realm (Preview)

Use the version-matched dcctl on a trusted operator host. Install the observer
first. These operations prepare the state for the separately verified provider
Helm release. They never enable actions or change a managed instance. Keep the
identity endpoints closed until all UM replicas support the same provider
client, verify-only startup, enrollment and session revocation. During an
upgrade, close the endpoints first. Before reopening, check that the identity
Deployment has finished rolling out and every selected pod, including any
terminating pod, has been replaced by a ready replica of the verified release.
Do not roll back to an image that ignores the revocation records. The
`revoke-session` command needs permission to list identity pods and a released
dcctl with the matching signed image index. It refuses an empty, unready,
mixed or unrecognized set of replicas and checks again after commit. A failed
second check means the record committed but enforcement is uncertain. Keep
access closed and use `revoke-all` with a fresh request ID to rotate the
account epoch. Both checks are snapshots. Pin the verified release throughout
operation and prevent rollback to older replicas.

## Targets

Create a public plan file, for example `provider.json`.

```json
{
  "ClusterUID": "replace-with-kube-system-namespace-uid",
  "Namespace": "dc-fleet",
  "Project": "operations",
  "First": "first@example.org",
  "Issuer": "https://login.example.org",
  "Client": "fleet",
  "Callback": "https://fleet.example.org/auth/callback/builtin",
  "Identity": {"Host": "postgres.example.org", "Port": 5432, "Database": "identity"},
  "Fleet": {"Host": "postgres.example.org", "Port": 5432, "Database": "inventory"},
  "Managed": []
}
```

Use the console HTTPS origin followed by exactly `/auth/callback/builtin`, with no query or fragment. For external
login also set `ExternalIssuer` and `ExternalClient`. Supply known managed verification keys as a deny list in the
`Managed` array, with an `Issuer` and a `Kids` array of signing-key
thumbprints per entry. `provider install` requires the array, and an empty
one states that no managed keys are known. The other commands also accept a
plan without it. Adding it later changes the Target digest. Use independent issuer,
signing and TLS trust roots for managed instances. The portable Realm digest binds escrow to the realm, client, project and
database names. The Target digest also pins the cluster UID, database hosts
and ports and managed verification list for authorization and resume.

```sh
dcctl fleet-manager provider plan --kube-context management --namespace dc-fleet --plan provider.json
```

The DBA creates two empty PostgreSQL databases, each owned by a dedicated
login named for that database. If the server's `template1` holds extensions,
create both from `template0`. Create separate runtime logins with CONNECT
only, named `<database>_user-management` and `<database>_fleet` respectively.
Revoke PUBLIC database privileges including TEMP, grant no role memberships
or administrative privileges, and use four unrelated random passwords.
Require certificate verification. Disable parameter logging for both normal
and error statements. Set these initial database comments, replacing the
placeholders with the exact issuer and the Realm digest returned by plan.

- Identity uses `pending:devicechain-provider-identity:v1:<issuer>`.
- Fleet uses `pending:devicechain-provider-fleet:v1:<digest>`.

The bootstrap operation consumes these markers and runs the two migration
chains as the respective owners. Only runtime credentials go to the workloads.
The Fleet role covers the inventory API and observe-only adoption. Provision
observation writers separately.

## Custody and deployment

Provision the following inputs through the management cluster's secret store.
Restrict Secret reads by name. Use a separate authorization for finalization.
Treat access to either owner credential set as DBA authority. Exclude Secret
bodies and enrollment bodies from request logs, audit payloads and traces.

- `fleet-provider-operator` contains `plan` (the Target digest, including host, port and cluster UID), `identity-owner`,
  `identity-runtime`, `fleet-owner`, `fleet-runtime` (passwords),
  `db-ca.crt`, `broker-ca.crt` and `adoption-keys.json` (one entry for the
  project, 32 independent random bytes encoded as hex). Point PGSSLROOTCERT
  at the same database CA file. The separately authorized
  `fleet-provider-finalizer` needs the digest, database passwords and DB CA.
  Neither Secret goes to any serving pod.
- Supply TLS keypairs in `fleet-identity-tls`, `fleet-tls` and
  `fleet-identity-broker-tls` for the login origin, console origin and
  `devicechain-fleet-identity-nats` respectively.
- Protect the local passphrase file and a one-time password file (24–72
  random ASCII characters) independently. Use restricted files, never shell
  arguments containing credentials. Transfer the temporary password only to
  the intended account owner.

```sh
dcctl fleet-manager provider bootstrap --kube-context management --namespace dc-fleet \
  --plan provider.json --request initial-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --temporary-file /private/first
```

After an interruption, check for the `fleet-provider-intent` Secret and
have the DBA verify both database comments. Keep the original request, plan,
escrow, passphrase and temporary password files.

- If the `.publishing` lock persists, stop all retries and check every host
  and job sharing the escrow directory. Only after confirming that no
  publisher is running, both markers are pending and no ticket or escrow
  exists, remove just the empty lock file (for this example,
  `rm -- /vault/provider.escrow.publishing`). Retry `bootstrap` with the
  original inputs. Never remove a lock on age alone. If unsure, stop.
- If escrow was published but the ticket is absent and **both** comments
  still have the `pending:` prefix, retry **`bootstrap`** with those same
  files. It opens the existing escrow and publishes the ticket. Never
  replace the escrow. If either comment has changed, stop and investigate.
- Once the ticket exists, use **`resume`** with the same inputs. Its
  immutable Target digest must still match, even if operator authorization
  has since changed. A lost
  transaction response does not authorize a second seed.

Use only Secret names in the provider release. Mount `fleet-identity-db` and
`fleet-identity-root` (root-key) in UM, `fleet-identity-broker` in UM and the
broker. Reserve `fleet-standing`, `fleet-db`, `fleet-auth` and `fleet-browser`
for the separately verified Fleet release. Keep the immutable
`fleet-provider-intent` receipt out of workloads. Retain the public plan with
the verified release manifest. For the example plan set these values in the
Fleet chart along with the signed image digests and dedicated Secret names.

```yaml
providerIdentity:
  enabled: true
  issuer: https://login.example.org
  login:
    clientId: fleet
    callback: https://fleet.example.org/auth/callback/builtin
  databaseSecretName: fleet-identity-db
  rootSecretName: fleet-identity-root
  tlsSecretName: fleet-identity-tls
  brokerSecretName: fleet-identity-broker
  brokerTlsSecretName: fleet-identity-broker-tls
```

Keep `provider.enabled` off until the provider console and key trust are
configured. Fleet refuses the prepared authentication Secret in API-only
mode. Stage browser sign-in privately before publishing the console route.
Use a trusted administrative connection to the private identity service for
enrollment, preserving TLS hostname and certificate verification.

Use `dcctl fleet-manager provider install --dry-run` to check a staged plan
with a released dcctl. Include `Managed` explicitly, using an empty array
when there are no managed signing keys. The cluster administrator must
verify NetworkPolicy enforcement in the observer namespace before adding the
`devicechain.io/network-policy-enforced=true` annotation. The dry run
checks that input files exist, compares the external callback when supplied
and renders the chart in memory. It reads no Secrets, so confirm the
observer's Helm release separately with `helm status devicechain-fleet`.
Database verification, trust publication, enrollment and rollout remain separate steps.

## Enrollment and grants

Use `dcctl fleet-manager provider enroll`, or another trusted client that
works as follows. It sends two direct HTTPS JSON POST requests to UM at
`/provider/enroll`. The first supplies `Email` and `Temporary`, receives
`seed` and provisions the authenticator privately. The second supplies the same
fields plus a different `Password` (12–72 bytes) and a six-digit `Code`.
Store the returned `recovery` codes immediately in private custody. Never
print responses or retain them in logs. The temporary password expires in
15 minutes, and a pending factor in 10. Confirmation consumes the temporary
hash. Remove the temporary file from secure custody. If enrollment expires,
use resolve and recover with a fresh temporary password.

Use the same common flags (context, namespace, plan, escrow, passphrase file
and a unique request ID) for subsequent operations.

- `finalize` requires the finalizer authorization. It grants the first
  enrolled identity the three Preview permissions once. Repeating it does
  not repair revoked permissions.
- `create` takes `--subject` and `--temporary-file`. Use `resolve --subject`
  for the current incarnation, including on a disabled account. Pin that
  value with `--incarnation` for `disable`, `revoke-all`, `revoke-session`
  (also `--session-file`), `reset` and `recover` (also `--temporary-file`).
  Both reset paths require reenrollment. Rotating the epoch invalidates
  prior built-in grants. Individual revocation requires every identity
  replica to enforce the session record.
- `grant` and `revoke` take `--issuer`, `--subject`, `--permission` and
  the exact built-in `--incarnation`. Use one of `inventory:read`,
  `adoption:plan` and `adoption:accept`. For external users omit the
  incarnation and supply the exact external subject. The configured client
  determines its namespace. A repeated mutation ID is rejected. Check the
  audit records before retrying a lost reply with a new ID.

## Disaster recovery

Back up both databases together, including database comments, role grants,
sealed secrets, audit records, adoption authorizations and receipts. Protect
the escrow, passphrase, provider credentials, adoption keys, plan, PKI and
release manifest separately. Never restore broker volumes or browser keys.

Restore the databases offline to isolated infrastructure with matching
database names and privileges. Verify post-backup account changes and
revocations, including external grants, before reopening access. Prepare
a fresh management cluster and observer, update the plan's cluster UID and
database addresses, update the authorized Target digest and supply the input
Secrets. Run `restore` with the original escrow and a new request ID. Keep
both services offline and repeat that ID after interruption. The command
checks the signing key, factor seeds, existing Fleet project and adoption
verifier. It quarantines external grants before rotating the signer and
invalidating built-in grants, sessions and pending enrollments.

For a backup taken after preparation but before `finalize`, use `resolve` and
`recover` for an unfinished enrollment, complete enrollment privately and
run `finalize` with the separate authorization. A finalized backup retains
its receipt. Review each built-in account, resolve its new incarnation and
use `grant` for each approved permission.

Review `fleet.provider_quarantines` against the external directory and
post-backup revocations. Leave unapproved tuples there. For each approved
tuple run `dcctl fleet-manager provider regrant` with the common flags, a
fresh request ID and the exact `--issuer`, `--subject` and `--permission`.
The plan fixes the external client. The command records the operator,
request and tuple in `fleet.provider_grant_actions` in the transaction
that releases that permission. Ordinary `grant` refuses quarantined tuples.
Keep browser and external login closed in this build. A future rollout
requires fresh broker storage, new browser and standing credentials and
fresh sign-ins.
