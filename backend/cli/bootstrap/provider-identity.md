<!-- Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0 -->

# Installing the provider console (Preview)

Use the version-matched dcctl on a trusted operator host. Install the observer
first. These operations prepare the state for the separately verified provider
Helm release. They never enable actions or change a managed instance. Keep the
identity endpoints closed until all UM replicas support the same provider
client, verify-only startup, enrollment and session revocation. Use `provider upgrade` for an installed console.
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

The DBA creates two empty PostgreSQL 16 or 17 databases, each owned by a dedicated
login named for that database. If the server's `template1` holds extensions,
create both from `template0`. Create separate runtime logins with CONNECT
only, named `<database>_user-management` and `<database>_fleet` respectively.
Revoke PUBLIC database privileges including TEMP, grant no role memberships
or administrative privileges, and use four unrelated random passwords.
Do not log SQL bind parameters on the fleet database while installing.
Require certificate verification. Disable parameter logging for both normal
and error statements. Before upgrading, verify `log_parameter_max_length = 0`
and `log_parameter_max_length_on_error = 0` on the Fleet owner login and existing runtime sessions,
including v1.18 pools. Verify that `debug_print_parse`, `debug_print_rewritten`
and `debug_print_plan` are all `off`. Drain and reconnect any unverified pool and check the
new sessions before overlap. Disable plan logging (`auto_explain.log_min_duration = -1`
when loaded), parameter auditing and SQL-logging proxies for provider and
dcctl connections. Keep those protections in place.
Set these initial database comments, replacing the
placeholders with the exact issuer and the Realm digest returned by plan.

- Identity uses `pending:devicechain-provider-identity:v1:<issuer>`.
- Fleet uses `pending:devicechain-provider-fleet:v1:<digest>`.

Before `provider bootstrap`, `provider resume` or `provider install` consumes
a marker, and again under the cluster lease, dcctl verifies all four logins
over TLS with password authentication and requires a pending database to be
empty. It refuses one whose emptiness it cannot establish.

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
- Supply immutable TLS keypairs in `fleet-identity-tls`, `fleet-tls` and
  `fleet-identity-broker-tls` for the login origin, console origin and
  `devicechain-fleet-identity-nats` respectively.
- Protect the local passphrase file and a one-time password file (24–72
  random ASCII characters) independently. Use restricted files, never shell
  arguments containing credentials. Transfer the temporary password only to
  the intended account owner.

## Private rollout and publication

Run `provider install` with the observer already installed. Include `Managed`
even when it is empty. Use a released dcctl with the five stamped images.
The cluster administrator must verify NetworkPolicy enforcement before adding
`devicechain.io/network-policy-enforced=true` to the observer namespace.
Provide one dynamic default StorageClass and a programmed
`fleet-login-gateway` in the same namespace with two dedicated listeners.
Use the exact hostnames and ports from the plan. Wildcards are refused.

- `fleet-console` uses TLS passthrough and accepts v1 TLSRoute.
- `fleet-issuer` terminates HTTPS with `fleet-identity-tls` and accepts v1
  HTTPRoute. Label the Gateway namespace and pods
  `devicechain.io/fleet-login-gateway=true`. Provide a v1 BackendTLSPolicy
  targeting the whole `devicechain-fleet-identity` Service. Set the validation
  hostname to the issuer hostname. Reference a single immutable ConfigMap with
  `ca.crt` identical to `--builtin-ca`. The controller must report current
  acceptance for this exact Gateway and, when specified, the issuer listener
  before the first public route can attach. The listener must reference only
  the local `fleet-identity-tls` Secret. dcctl checks this before offline writes.

Use a dedicated, single-stack namespace and the matching stamped observer.
Keep other Helm clients and workload writers out throughout the operation.
Allow dcctl to read GatewayClass, list routes and Ingresses across namespaces,
read workloads, Services, pods and EndpointSlices, forward pod ports, manage
Helm release Secrets and the private chart resources, and dry-run, create
and delete both routes. Do not precreate routes. Disable callback query logging.
Provide both CA bundles independently of the served certificates.

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request initial-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --temporary-file /private/first \
  --builtin-ca /private/login-ca.crt --console-ca /private/console-ca.crt --dry-run
```

For external login, also supply `--external-ca` and `--external-pins`. The
pins JSON file names the HTTPS `DiscoveryURL`, `JWKSURL`, `AuthorizationURL`,
`TokenURL`, optional `UserinfoURL` and the exact console origin followed by
`/auth/callback/external` in `Callback`. Keep the trust files free of credentials.

dcctl trusts the external pins and CA exactly as you supply them. It does not
contact the external provider, and it does not require the endpoints to be on
the issuer's host, because some providers serve them elsewhere. A wrong pin
file with a matching wrong CA is therefore accepted, and whoever controls
those endpoints can sign in as any external account you grant. Confirm both
files before you install:

1. Get the issuer, endpoint URLs and CA fingerprint from the external
   provider's administrator, through a channel you already trust. Do not take
   them from the pin file or from whoever prepared it.
2. Compare the fingerprint of every certificate in the bundle. This command
   prints the first one, so split a larger bundle into single files first:
   `openssl x509 -in external-ca.crt -noout -subject -fingerprint -sha256`.
3. Read the discovery document with only that CA, for example
   `curl --fail --cacert external-ca.crt https://login.example.com/.well-known/openid-configuration`.
   Its `issuer` must equal `ExternalIssuer` in the plan, character for
   character. `jwks_uri`, `authorization_endpoint`, `token_endpoint` and
   `userinfo_endpoint` must equal the pins.
4. Question any endpoint on a host the administrator did not name.

To correct a mistake found after install started, see `--replace-pending-trust`
below. It works only until the first database marker is consumed.

The dry run checks the plan, cluster, file presence, external pins and callback,
and renders all four chart phases in memory. It reads no Secrets and makes
no changes. Confirm the observer release separately with
`helm status devicechain-fleet -n dc-fleet`. A kubeconfig credential helper
can still write its own cache. Remove `--dry-run` to verify operator authorization, certificates,
escrow and both database targets, then bootstrap the realm and enable and
verify adoption row security. Keep competing rollouts and runtime connections
stopped. Grant access to the cluster-wide dcctl Lease in the operator
namespace and allow namespace creation if it is absent. The installer
requires the provider Deployment, ReplicaSets and pods to be absent during
offline preparation.
The operator namespace can remain if taking the Lease fails.

The installer advances the observer Helm release through identity and broker,
then the private console. The provider reaches the built-in issuer directly
through the identity Service while retaining the issuer Host and TLS name.
Until enrollment and finalization are complete, each run stops with a private
rollout message, exit status 20 and one line on standard output:
`provider-install-outcome: awaiting-enrollment`. Any other failure, also one
that happens after that point, exits 1 without the line. No sign-in URL is
available yet.

1. Record the first account's incarnation with `provider resolve`. Have the
   owner use `dcctl fleet-manager provider enroll` with the management context,
   namespace, plan, `--subject`, `--builtin-ca` and private temporary file.
   Use new `--seed-file` and `--recovery-file` destinations on a trusted Unix
   terminal to keep credentials off the screen. If confirmation is uncertain,
   compare the incarnation again. A changed value calls for investigation
   before retrying. Use `provider recover` for lost codes and enroll again.
2. Have the separately authorized finalizer run `dcctl fleet-manager provider
   finalize` with the same plan and escrow and its own request ID. A lost
   reply can be retried. The receipt never recreates revoked grants.
3. Repeat install without `--dry-run` or `--temporary-file`. It authenticates
   the escrow, checks prepared markers, adoption isolation, the receipt and
   the enrolled account. It privately probes **every issuer and console
   endpoint** via an HTTPS port-forward to 9443, verifying hostname, chain
   and exact leaf. It checks issuer discovery, JWKS and the three remaining
   OIDC paths, and expects anonymous HTTP 204 on the console's
   `/auth/session`. This does not test a signed-in user's standing.

The proof is bound to the workload: exact pod template hash, image digests
and the immutable Secret and ConfigMap versions. A pod that joins between
the proof and publication is acceptable only if it comes from the same
verified template; any other member stops publication, or, if seen after
it, withdraws both routes. Pod UIDs identify probe targets only. Ordinary
restarts of that template do not invalidate the proof. Network plugin
annotations and topology labels on pods are allowed. Other added pod labels
are refused.

The issuer's operations check alone did not verify the serving leaf or the
discovery document. The console's OpenAPI probe did not authenticate TLS
or check issuer trust. The installed issuer now verifies its pinned leaf
and issuer over loopback HTTPS on readiness checks. The console loads the
pinned key pair, checks issuer and projected trust, verifies discovery
and keys at startup and requires fresh, unblocked keys for the built-in
issuer and an unexpired leaf for session readiness. An outage of the external
issuer stops external sign-in only. Keep inputs immutable and prevent deletion,
replacement or admission mutations with cluster permissions. These are
point-in-time checks during install and recheck. dcctl does not watch the
cluster after it exits.

dcctl checks both hosts at every advertised Gateway address. The closed
console must close the connection or return a verified plain-text Gateway
404 (`404 page not found`). The issuer must return that verified miss while
private, and always for POST to `/provider/enroll` and `/private/fleet/standing`.
The issuer HTTPRoute opens only exact discovery, JWKS, authorize, token
and userinfo paths. After checking these, dcctl attaches the console TLSRoute.
Only current route acceptance and verified Gateway HTTPS yield the sign-in
address. This checks the inspected Kubernetes routing boundary. Independently
exclude other proxies, custom routing APIs, host networking and external
load balancers. Test real browser sign-in before relying on access.

### Ownership and interrupted operations

Give the installer permission to get, create and update the
`fleet-provider-lifecycle` ConfigMap, and to get and create the immutable
`fleet-provider-reservation` ConfigMap. Restrict writes to lifecycle operators.
Both live in the observer namespace. Keep both with the installation. The
reservation pins the receipt UID, so a missing or replaced receipt stops
installation. The backlink does not authenticate the contents. Anyone with
write access to the lifecycle receipt can alter creation records. Restrict
that access as carefully as Secret deletion and audit all writes. Do not
recreate either ConfigMap by hand.

The receipt identifies the cluster and namespace by UID, both database
destinations, project, Realm, escrow fingerprint, Helm release and revision.
It records the kinds, names and UIDs of the generated Secrets, private chart
resources, broker claim and both public routes. The Gateway, PKI, supplied
Secrets and observer resources stay under their original ownership. The
receipt contains no credentials and cannot replace the encrypted escrow or
either database backup.

There is no provider import or adoption procedure. Only an observer with
no existing provider outputs can start without a receipt. A changed UID,
missing receipt or conflicting release stops the operation. Investigate the
named object against the original inventory and backups.

Install, upgrade, uninstall, standalone bootstrap (including resume) and offline restore share
one request record. It tracks the command, request ID, Target and phase.
Resume the named operation with the original inputs. A different request
cannot take over when the Lease is released between attempts. Enrollment,
account recovery and separately authorized finalization remain available
during the private pause.

Observer install and uninstall refuse an open provider request, even before
the first provider revision. Repeat the command named in the error with the
original request. Both observer commands check Helm history for the exact
observer chart and manifest, even without the FleetManager record. As in
v1.18, dcctl treats an identical observer installed directly with Helm as
its own. It can upgrade or uninstall that observer. A live install also
checks namespace ownership. Never use an instance namespace, including the
reserved `dci-` prefix. A dry run does not check namespace labels.

**Run one command at a time.** Pause automation and exclude other writers.
Observer commands take no instance Lease. They recheck the deployed and
latest revisions at dispatch, but another writer could still change the
release before Helm reads it.

For a Helm-managed provider (`provider.enabled` with no dcctl receipt),
keep using [`helm upgrade` with your provider values file](https://docs.devicechain.io/deployment/fleet-manager#rerun).
dcctl cannot adopt, upgrade or uninstall that provider.

Use v2.0 dcctl for a dcctl-managed console. Rotation keeps the latest Helm
revision pending from before the opening receipt write through completion.
Repeat the same request if interrupted at either boundary, even after a lost
Helm update reply. After completion this reconciles Helm status only. It does
not verify availability. Missing routes are reported and left closed. Helm
and the receipt must agree on both UIDs and every surviving route must match.
To restore service before upgrading, schedule a new rotation with a fresh ID
and current inputs. It withdraws remaining routes, runs the private workload
and input checks and republishes both routes.

Stop v1.18 automation before starting, since an uninstall may already have
passed its pending check. A v1.18 uninstall can remove the workloads and Helm
history of a deployed provider. Both PostgreSQL databases, the signing keys,
provider Secrets and both routes survive. The published console TLSRoute
has `helm.sh/resource-policy: keep` and the issuer HTTPRoute is outside Helm.
Close traffic immediately if that happens. Do not reinstall over
this state. Reconcile the inventory and backups before manual retirement.

### Upgrading the console

For a console installed with dcctl, use `provider upgrade`
from the target release. Back up both databases together. Keep the operator Secret,
`PGSSLROOTCERT`, original plan, escrow and trust files available. Exclude other
writers to the release. Choose a fresh request ID. For external login, also
pass the original `--external-ca` and `--external-pins` files.

```sh
dcctl fleet-manager provider upgrade --kube-context management --namespace dc-fleet \
  --plan provider.json --request maintenance-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

Sign-in pauses while dcctl closes both routes, migrates identity then Fleet as
their respective owners and verifies the migration records and runtime grants.
It waits for the private workloads and checks every endpoint before publishing
the issuer and then the console. The observer keeps running. Inventory may lag.
Managed instances are unchanged.

Use the same release to reconcile. A forward patch or move to the next minor
requires a pair qualified by the target release. v2.0.0 has no earlier eligible
source. Unknown builds, downgrades and skipped minors are refused before writes.
Exit 0 reports completion after Gateway HTTPS checks. After an interruption or
exit 1, check the receipt and routes. Retry with the **same request ID and inputs**.
If a route UID is uncertain, block traffic externally and verify ownership in
the API audit log. Never force a rollback or delete a pending Helm revision.

### Retrying install

Repeat the install command with the same request, plan, trust and credential
files. Never switch to standalone bootstrap or resume for an install request.

If publication or withdrawal was interrupted, a live retry first checks
cluster-wide permission to get nodes. If denied, use provider uninstall
to withdraw the routes without that permission. The install request stays
open. With permission, retrying the original context, namespace and request
deletes acknowledged routes under the Lease
before checking files, images, storage, network policy or database access.
This applies even if Helm marked the revision deployed just before the
interruption. Only a completed receipt permits verification in place.
The receipt and its immutable reservation must still match. Even if normal
preflight then fails, verify both routes are gone and keep traffic closed
until Gateway convergence is confirmed. A dry run never withdraws routes.

After private rollout starts, retries use Helm history and skip offline
bootstrap. On an interrupted publication dcctl first withdraws the matching
request's routes, returns to private values and repeats verification.
Publication stays pending through the final check. The receipt records the
operation ID and both hostnames before either create. Each acknowledged
route UID goes into the receipt before the Helm update. dcctl refuses a
route with a different UID. If a crash prevented UID recording, keep traffic
closed externally. Provider uninstall can recover the UID for withdrawal
only after checking the expected name, owner, publication attempt and spec.
If ownership is uncertain, check the named route in the API audit log and
have its owner resolve the conflict. Finish the original request afterward.
Withdrawal intent is recorded before either delete. UID and resource version
preconditions protect against replacement or edits after the read.

Provider Kubernetes writes have a five-second deadline and require a
15-second reserve on the 60-second renewable Lease. A successor waits a full request window and
reads live history and route state again. A request already accepted by
the API server can commit after cancellation. Stale updates and deletes
cannot overwrite a newer version, and a committed create either conflicts
with an existing name or is rechecked against the pending operation on retry.
This relies on the API server and admission chain completing writes within
the recovery window. Client deadlines cannot fence an indefinitely delayed
server commit. If that bound is uncertain, keep traffic closed externally,
wait for outstanding writes to drain and inspect both names before retry.
Gateway data-plane changes can also lag successful route deletion.

A failed publication retains the private workloads, PVC, Secrets, grants,
databases, escrow and customer Gateway. If the lease is lost, a route was
replaced, or closure is unconfirmed, restrict traffic at the customer
boundary immediately. Verify the old process has stopped before recovering
the lease and retrying. Inspect both routes and Helm history. Never roll back
or delete a pending record to force progress. A completed publication is
rechecked in place. dcctl waits up to a minute for pods that are being
replaced. A recheck that then fails has one of two results:

- **It read something that contradicts the publication.** Examples are a
  serving pod, image, template or endpoint that is not the published one, a
  wrong BackendTLSPolicy, an enrollment or standing path that answers through
  the Gateway, another signer or an overlapping route. dcctl closes the routes it
  owns. Fix the cause and repeat install to publish again.
- **It could not find out.** Examples are a lost connection, a timeout, a
  cancelled run, an object the API server would not return, a workload that is
  not ready, a 5xx answer or a database that does not answer. dcctl leaves both
  routes in place and reports the cause, because a lost connection from the
  operator host must not sign users out. This result does not say that the
  console is sound. Repeat install until the recheck passes, or close the
  console with provider uninstall. A refused operator file, a wrong adoption
  key and a change to the first operator's own account are reported this way
  too.

The recheck stops at the first check that fails, so a later one may not have
run. dcctl opens the escrow, matches the receipt and Secrets and verifies the
databases before it takes the cluster lease. **A failure found there leaves the
routes as they are, whatever it is.** That includes adoption row security that
is off, an unexpected policy and, after an upgrade, an absent finalization
receipt. Close the console with provider uninstall in that case, or by hand as
described below if uninstall stops on the same failure. A missing route makes dcctl close
its peer and publish both again. A run that fails before the receipt records
completion tries to close what it published.

Closing is best effort. It needs the API server and the cluster lease, so
losing either can leave a route open. dcctl reports what it could not close.

Use provider uninstall to withdraw both routes by recorded UID. Uninstall runs
its own checks first, and a cause such as an unreachable API server or a
conflicting object can stop it as well. Then close the console by hand:

1. Block both hostnames at the load balancer, firewall or DNS in front of the
   Gateway. This needs neither dcctl nor the receipt.
2. Compare the UID of HTTPRoute `devicechain-fleet-issuer` and TLSRoute
   `devicechain-fleet-console` with the receipt in ConfigMap
   `fleet-provider-lifecycle`, or with their creation in the API audit log.
   Never delete a route by name alone.
3. Delete each route whose UID matches. Leave any other route to its owner.
4. Fix the cause and repeat the same uninstall request. It accepts routes that
   are already gone.

Before publishing a new escrow, dcctl flushes and reopens the encrypted
temporary file. It records the fingerprint in the immutable `fleet-provider-intent`
Secret before the final file appears. The Secret also holds the seed for
broker passwords, the browser key and the standing credential. Restrict its
readers to bootstrap operators. Never mount it in a workload.

- If intent exists, restore the original escrow from the publishing host.
  If publication stopped before the file appeared, preserve the encrypted
  `.escrow-*.tmp` files in that directory. Once all publishers have stopped,
  pass the original verified temporary file as `--escrow`. dcctl checks the
  fingerprint before proceeding. Keep the matching file in permanent secure
  custody. Never delete intent to generate another key.
- If `/vault/provider.escrow.publishing` persists, stop retries and check all
  hosts and jobs sharing that directory. Only if no publisher is running,
  both database markers are pending and neither intent nor escrow exists,
  remove just the empty lock with `rm -- /vault/provider.escrow.publishing`
  and repeat install. Never infer abandonment from age alone.
- After publication, dcctl creates immutable `fleet-console-trust` with
  `builtin.crt`, `managed.json` and, if configured, `external.crt` and
  `external.json`. To correct a bundle before bootstrap, rerun the same
  `dcctl fleet-manager provider install` command with corrected trust files
  and `--replace-pending-trust`. This requires delete permission on that
  Secret. dcctl checks both databases are empty and pending under the Lease,
  then replaces only this request's checked Secret. Once either marker has
  been consumed, installation cannot replace trust. For a published console use `provider rotate --credential trust`. Investigate any other conflict.
- If the first account was seeded, use the original unexpired temporary
  password. If it was lost or expired, run offline `provider resolve` and
  `provider recover` as described below with separate new request IDs.
  Retry install with its original request and the recovered temporary file.

Lease loss cancels the active work. dcctl rechecks the Lease and operation
record before provider writes and database commits, including restore,
activation and probe cleanup. Each provider migration chain runs in one
transaction with its schema creation and runtime grants under the database
migration lock. A Kubernetes check
cannot be atomic with PostgreSQL COMMIT or undo a commit already in flight.
After loss or a failed release, confirm that the old process and database
work have stopped before recovering the Lease. Keep workloads offline and
retry even if activation reported `enabled, proof pending`. The final
session check is a snapshot. Continue excluding other logins through rollout.

Preserve all nine generated Secrets, including `fleet-provider-intent`, `fleet-console-trust`,
`fleet-identity-root`, `fleet-identity-db`, `fleet-identity-broker`,
`fleet-db`, `fleet-auth`, `fleet-browser` and `fleet-standing`. Operator,
finalizer and TLS Secrets are separate administrator inputs.

### Standalone bootstrap

The lower-level commands remain available for manual preparation.
They do not install console trust or activate adoption row security.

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

## Rotate a credential {#rotate}

Schedule a sign-in outage for a published dcctl installation. Use matching dcctl,
the original plan and escrow, and a new request ID per credential. Keep other
writers out. The observer stays up. Managed instances receive no writes.
Existing v1.18 chart installations keep their documented `helm upgrade` procedure.

```sh
dcctl fleet-manager provider rotate --kube-context management --namespace dc-fleet \
  --plan provider.json --request rotate-01 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt --credential identity-db \
  --candidate-file /private/next-password
```

Supply the current CA files and, for external login, `--external-ca` and
`--external-pins`. Keep `PGSSLROOTCERT` set to the operator database CA.

- `identity-db` and `fleet-db` change the respective runtime login's own password.
  Use 24 or more independent random printable ASCII characters without spaces.
  Disable SQL parameter logging on success and failure and stop other runtime connections.
  Owner passwords remain under DBA control.
- `adoption` takes the same single-project JSON as `adoption-keys.json`, with a
  fresh 32-byte random key encoded as hex. Preserve the exact file for recovery.
- For these three choices use a private Unix file (0400 or 0600), or replace
  `--candidate-file` with `--candidate-secret NAME`. Provide an immutable Secret in
  the management namespace containing only `plan` (Target digest), `request`
  and `candidate`. Never put a password or key on the command line.
- `trust` uses the replacement issuer CA or external pins in the corresponding
  files. Omit candidate flags. Verify the new trust independently. The issuer,
  client and callback stay fixed. Replace the entire affected CA bundle without
  retaining old roots. Arrange customer PKI and Gateway changes under an external
  traffic block first. The new CA must already verify the serving Secret and match
  the backend policy. dcctl checks external discovery and JWKS from the operator host.
- `signing` needs no candidate. It creates a sealed key offline and removes the
  old verification key. Browser sessions end and users sign in again.

For suspected compromise block both public hosts immediately at the customer
boundary. Add `--compromised` to the affected rotation. This also replaces the
signer and browser key, ends sessions, invalidates pending enrollment and changes
built-in account incarnations. Require fresh sign-in. Review permissions and
use `resolve` and `grant` for approved accounts. Keep the external block until
replacement is verified. Permit dcctl's Gateway probes from the operator host.

dcctl withdraws both routes, stages immutable Secrets, stops both workloads
and verifies the replacement before retiring the old generation and reopening.
Allow updates to the two Deployments and deletion of retired Secrets. On failure
keep traffic closed and retry the same request with unchanged inputs. After
success update the separately managed operator and finalizer inputs and backups
before further operations. Preserve the current Secret names from the lifecycle
receipt. Never roll back to a previous Helm revision.

Until a credential has switched, `--abort` with the same request, plan and
escrow, the current CA and pin files and no candidate undoes the rotation.
For a trust abort restore the issuer certificate and Gateway BackendTLSPolicy
as needed. Every abort restarts the console, so for every credential the
external issuer must pass live discovery and JWKS checks with the original CA
and pins before the abort writes anything. Every abort requires both
PostgreSQL parameter logging limits set to zero on the Fleet owner and runtime logins,
and names them when it refuses.
Under one held lease dcctl first proves, reading only, that nothing switched
(both runtime logins accept their current passwords, the current adoption key
verifies, the signer has no record of the request). It then records `aborting`
while the database excludes every switch by a cooperating dcctl writer: it
holds, without waiting, the advisory lock a dcctl password change or the
project row lock a dcctl adoption change holds until it commits, so a dcctl
change still committing refuses the abort (as lock contention, named apart
from a changed credential). A signing abort takes a bounded ROW SHARE lock on
`provider_realms` before reading the signer and holds it across the decision
and the second proof. An open signing writer holds EXCLUSIVE and blocks the abort. Every later dcctl writer checks the receipt and the
lease under its own lock. The hold does not bind a change made without the
lock (the runtime role can ALTER its own password), and PostgreSQL releases it
if the hold's session dies, which the hold reports. So after `aborting` the
abort proves the credentials again before the first deletion; a switch found
then leaves `aborting` for the forward run. A change made outside dcctl after
that last proof is not seen: the operator keeps such changes quiet until the
abort reports success, and recovers from one by setting the credential back to
its current value and repeating the abort.
The abort deletes the staged Secrets with the receipt's UIDs and
resourceVersions as delete preconditions. A staged Secret whose create reply
was lost is marked unacknowledged in the receipt and never deleted: the abort
names it for the operator. Only this build marks lost replies, and it sets
`Rotation.Marked` on the rotations it starts; for a receipt without it, every
staged Secret is treated as unacknowledged. One open rotation is run with one
dcctl build. A recorded staged Secret confirmed absent is forgotten under the
same exclusion; after a landed password or adoption switch the forward run
stages it again from the same candidate instead. What that forward run owes
follows from the receipt alone (every staged name its generation implies,
recorded or not, and a pending create with no object), so an interrupted
re-staging is found again by the next run. The abort then records
`restoring` with the original generation, drains a Deployment whose template no
longer matches the restored one (an input Secret recreated with a new UID) and
waits out any drain under way until the old pods have exited, reconciles the
workloads and republishes with the original signer, completing as `aborted`.
The receipt stores UIDs from create replies in `Created`. Recovered UIDs and
operator answers never enter it. A new rotation names any unproven Secrets before its first write.
Check the API audit log by UID, then open with `--confirm-origin NAME=dcctl`
or `NAME=foreign`. Both answers put the Secret in `Rotation.Retain` for this
request only. Omit the flag on resume and abort. Retirement releases retained
Secrets without deleting them. Independently verify ownership and consumers
before manual cleanup. A legacy open rotation lacking both a reply and a
retention decision stops at retirement with the deletion intent pending.
A signing rotation interrupted between ending browser sessions and replacing
the signer leaves those sessions ended. The request stays used.
Compromised rotations and rotations whose switch is recorded are refused. A
forward run of an aborting rotation continues only if its own database pass
finds a switch in place: it restages and returns to `draining`.

## Disaster recovery

Back up both databases together, including database comments, role grants,
sealed secrets, audit records, adoption authorizations and receipts. Protect
the escrow, passphrase, provider credentials, adoption keys, plan, PKI and
release manifest separately. Never restore broker volumes or browser keys.

While writers are stopped, have the DBA save any existing schema comments. Set the comment on schema `user-management` in identity and schema `fleet` in Fleet to the same `dcctl-backup-v1:REALM:PAIR` value. Substitute the exact Realm digest and a new random 16-byte value in 32 lowercase hex digits for PAIR. Use PostgreSQL `COMMENT ON SCHEMA` as each owner, quoting the schema name. Capture both backups including schema comments, then reinstate the original comments on the source before allowing writes. Keep database comments unchanged. Never reuse a pair ID or add it after restoring. The marker attests to this coordinated backup procedure. dcctl cannot independently establish simultaneity.

Verify the backups and their markers on isolated hosts. Provide a fresh observer namespace with no provider workloads, routes, generated Secrets or volumes. Missing or mismatched markers, an incorrect escrow or a different pair on retry stop restore before it records the operation.

```sh
dcctl fleet-manager provider restore --kube-context management --namespace dc-fleet \
  --plan provider.json --request recover-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase
```

Restore the databases offline to isolated infrastructure with matching
database names and privileges. Verify post-backup account changes and
revocations, including external grants, before reopening access. Prepare
a fresh management cluster and observer, update the plan's cluster UID and
database addresses, update the authorized Target digest and supply the input
Secrets. Run `restore` with the original escrow and a new request ID. Keep
both services offline and repeat that ID after interruption. Remove the provider controllers and wait for all provider
and broker pods, including terminating pods, to disappear. dcctl lists pods
and ReplicaSets without selectors and permits only the observer's replicas.

dcctl checks again before writing and before transaction commit. The command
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


Keep access closed until you finish the review. Use `resolve` and `grant` for approved built-in access and `regrant` for reviewed external permissions. Then follow [the private installation steps](#provider-uninstall) with the updated plan, trust files and **the same restore ID** (`recover-1` here). Omit `--temporary-file`. For unfinished enrollment use `recover`, enroll privately and finalize before publication.

## Remove a provider

### Provider uninstall

Use the matching v2.0 dcctl for a published dcctl installation. For a v1.18 provider installed with Helm, [continue with Helm](https://docs.devicechain.io/deployment/fleet-manager#rerun). Pause automation and other writers. Use the original plan, escrow and trust files, including `--external-ca` and `--external-pins` when configured. Allow deletion of owned chart resources and both routes, and reads of all pods, ReplicaSets and the broker claim. Allow listing BackendTLSPolicy objects and reading the issuer CA ConfigMap.

After an upgrade, use only the new dcctl for the provider console. Finish any upgrade before uninstall. Any rotation history, including an abort, prevents uninstall and reattachment. Leave the latest Helm revision in `pending-upgrade` while detached. Only dcctl should complete it after verifying the reattached console.

```sh
dcctl fleet-manager provider uninstall --kube-context management --namespace dc-fleet \
  --plan provider.json --request remove-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

dcctl withdraws both routes, checks Gateway closure, removes the provider workloads and verifies that the controllers, pods, Services, policies, ServiceAccount and broker configuration are gone. It leaves the observer running and lists the retained namespace, Helm history, identity and Fleet databases, broker PVC, escrow, generated Secrets and both ownership records. An ordinary observer uninstall refuses provider state. If interrupted, keep traffic closed and repeat the same request. Investigate any UID mismatch before continuing.

To reconnect the same realm, reuse the plan and files with a new request. Omit the enrollment password. dcctl authenticates the retained state and stages privately before checking the endpoints and publishing. Each reattachment uses a new browser key and a fresh session directory on the retained broker volume. Check available space first. Users sign in again.

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request attach-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt
```

### Manual retirement

1. Complete provider uninstall. Verify the [paired backups](#disaster-recovery) and record the plan, Helm revision and object UIDs from `fleet-provider-lifecycle`. Stop on missing or conflicting ownership evidence. Use UID and resource version preconditions for deletions.
2. Have the DBA retire only the verified provider schemas, grants and markers. This removes accounts, keys, project history and permissions. Leave customer databases and logins in place.
3. Removing the verified broker claim retires its session storage. Check the backing volume, reclaim policy and snapshots with the storage owner first. Removing the listed generated Secrets retires workload credentials, trust, browser keys and the intent seed.
4. Remove the reservation and lifecycle ConfigMaps last in the namespace. This ends dcctl resume and ownership tracking. Keep the observer unless separately retiring its verified release and history. Leave the Gateway, certificates, input Secrets, shared CRDs and unrelated objects alone. Retire escrow separately under the retention policy only when encrypted backups no longer need it.
