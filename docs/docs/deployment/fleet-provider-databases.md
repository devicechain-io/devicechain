---
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
title: Prepare provider databases
---

# Prepare provider databases {#fleet-provider-databases}

The optional provider console is a browser sign-in for the people who run a [fleet manager](./fleet-manager.md). It keeps its data in two PostgreSQL databases that you create and own: one for user identities and one for the fleet inventory. This page shows a database administrator how to prepare them before the installer takes over.

## Checklist {#checklist}

- Get the public provider plan from the Fleet Manager operator.
- Create two empty PostgreSQL 16 or 17 databases and four dedicated logins.
- Require TLS with hostname verification and password authentication.
- Set the pending comments for the exact plan.
- Provision the input Secrets in the observer namespace.
- Run the install dry run. Check all four database logins separately and close the test sessions.
- Agree on a paired backup and restore procedure.

The provider console is in Preview. It observes instances, and changes one only after its owner and the provider both agreed.
Install it through `dcctl fleet-manager provider install`.

## Confirm the plan {#plan}

Use the same public plan and release-matched `dcctl` as the installer. Match `Identity` and `Fleet` to their respective `Host`, `Port` and `Database` values. Use two distinct database names of at most 43 characters. Start and end each name with a lowercase letter or digit. Use only lowercase letters, digits and hyphens. Keep the generated login names distinct.

```sh
dcctl fleet-manager provider plan --kube-context management --namespace dc-fleet --plan provider.json
```

Use `Target` in the authorization Secrets. It binds the plan to the management cluster and database endpoints. Use `Realm` in the Fleet database comment and the exact built-in `Issuer` in the identity comment. Include `Managed` in the install plan. Write `"Managed": []` if no managed verification keys are known; leaving the key out is refused. Recompute the digests after any plan change.

## Create the databases and logins {#provision}

Run this in `psql` as a DBA connected to an administration database. Run each database creation outside a transaction. The example uses one server. If you use two servers, run each database's statements on its own server.
Substitute the names from the plan. The owner login has the same name as its database. The runtime login is `<database>_user-management` for the identity database and `<database>_fleet` for the Fleet database. Create from `template0` to avoid copying objects or extensions from `template1`.
Enter four unrelated random passwords, each at least 16 bytes, at the `\password` prompts.

```sql
CREATE ROLE identity LOGIN;
CREATE ROLE "identity_user-management" LOGIN;
CREATE ROLE inventory LOGIN;
CREATE ROLE inventory_fleet LOGIN;
\password identity
\password "identity_user-management"
\password inventory
\password inventory_fleet

CREATE DATABASE identity OWNER identity TEMPLATE template0;
CREATE DATABASE inventory OWNER inventory TEMPLATE template0;
REVOKE ALL ON DATABASE identity FROM PUBLIC;
REVOKE ALL ON DATABASE inventory FROM PUBLIC;
GRANT CONNECT ON DATABASE identity TO "identity_user-management";
GRANT CONNECT ON DATABASE inventory TO inventory_fleet;
```

| Login | Allowed use |
| --- | --- |
| `identity` | Owns the identity database. Used offline by `dcctl` for schema migrations, runtime grants and identity operations. |
| `identity_user-management` | Connects only to the identity database. After migration, it can read identity, OAuth, realm and audit records. It can complete and consume an existing enrollment. Its scoped writes cover sign-in and MFA state, sealed secrets, signing keys and audit events. The offline operator creates accounts and administers OAuth clients and project grants. |
| `inventory` | Owns the Fleet database. Used offline by `dcctl` for schema migrations, runtime grants, project and grant operations, and adoption policy setup. |
| `inventory_fleet` | Connects only to the Fleet database. After migration, it can read inventory, project grants, adoption key records and audit events. It can write browser state, append audit events, lock project grant and cluster rows, and set the inventory adoption flag. Under row-level policies it can read, create, consume or delete adoption plans and insert adoption receipts. Give any observation writer its own login. |

Before install, the runtime logins get only `CONNECT`. Give them no object ownership, schema creation rights or manual application grants. The installer applies the release's runtime grants. For all four logins, grant no role memberships, `SUPERUSER`, `BYPASSRLS`, `CREATEROLE`, `CREATEDB` or `REPLICATION`. Restrict each login to its database in the server's connection rules. Keep the owner credentials with the offline operators.

### The login for reading clusters {#cluster-reader}

You need this login only to [read several clusters](./many-clusters.md). You can create it later, before you add the first cluster. Its name is `<fleet database>_fleet_observer`:

```sql
CREATE ROLE inventory_fleet_observer LOGIN CONNECTION LIMIT 25;
\password inventory_fleet_observer
GRANT CONNECT ON DATABASE inventory TO inventory_fleet_observer;
```

Choose a password of at least 16 bytes that differs from the other four, and store it under the key `fleet-observer` in the `fleet-provider-operator` Secret. Give the login nothing else. `dcctl fleet-manager provider cluster add` grants it the right to record what the clusters report. The rules above for the other logins apply to it too.

### Set the pending comments {#markers}

Replace the example URL with the exact `Issuer` and `REPLACE_WITH_REALM_DIGEST` with the printed `Realm` value. Mark only newly created, empty databases. Leave user schemas, extensions, public objects and large objects out of both targets.

```sql
COMMENT ON DATABASE identity IS 'pending:devicechain-provider-identity:v1:https://login.example.org';
COMMENT ON DATABASE inventory IS 'pending:devicechain-provider-fleet:v1:REPLACE_WITH_REALM_DIGEST';
```

During preparation, the installer removes `pending:` from each comment before migrating that database. If install stops after preparation starts, keep the comments and data intact. Retry with the same plan, request ID and escrow.

## Configure TLS and Secrets {#tls-and-secrets}

Require TLS and password authentication for all four logins, for example with `hostssl` and SCRAM. Make each plan hostname match its server certificate. `sslmode=verify-full` verifies both the certificate chain and the hostname. Give the installer a PEM CA bundle that trusts both database endpoints. Point `PGSSLROOTCERT` at a local file whose bytes match `db-ca.crt` in the operator Secret. Disable SQL parameter logging on both databases during install, including for errors. Set `log_parameter_max_length` and `log_parameter_max_length_on_error` to `0`.

Provision these Secrets through the management cluster's secret store in the observer namespace. Restrict reads by Secret name.

| Secret | Keys and values |
| --- | --- |
| `fleet-provider-operator` | `plan` is the `Target` digest. `identity-owner`, `identity-runtime`, `fleet-owner` and `fleet-runtime` hold the four passwords. `db-ca.crt` and `broker-ca.crt` hold the database and broker CA bundles. `adoption-keys.json` maps the exact `Project` to one key of 32 independent random bytes encoded as hex. |
| `fleet-provider-finalizer` | `plan`, `identity-owner`, `identity-runtime`, `fleet-owner`, `fleet-runtime` and `db-ca.crt` use the same values. Grant access separately for `provider finalize`. |
| `fleet-identity-tls`, `fleet-tls`, `fleet-identity-broker-tls` | Immutable TLS Secrets with `tls.crt` and `tls.key` for the built-in issuer, console and `devicechain-fleet-identity-nats`, respectively. |

Keep the operator and finalizer Secrets out of workloads. `dcctl` creates the serving Secrets `fleet-identity-db` (`host`, `port`, `database`, `username`, `password`, `ca.crt`) and `fleet-db` (`dsn`, `ca.crt`). Those Secrets carry only runtime database credentials.

## Check before installing {#preflight}

Grant the Kubernetes identity running `dcctl` cluster-wide `get` access to `nodes` in the core API group. The operator’s ClusterRole does not grant this permission to the installer. Check with `kubectl --context management auth can-i get nodes` using the same credentials. Install, rotation, abort and upgrade need this access to verify platform-specific images, even when the current pods report only index digests. Replacement pods may run on different nodes.

With the [Fleet Manager observer](./fleet-manager.md#install) in place, run the install dry run. Set up the [console Gateway](./fleet-manager.md#provider-console) with the cluster operator. Use restricted files for the escrow passphrase and the one-time enrollment password. Use 24–72 random ASCII characters for the one-time password. The escrow destination must be in an existing directory.

```sh
dcctl fleet-manager provider install --kube-context management --namespace dc-fleet \
  --plan provider.json --request initial-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --temporary-file /private/first \
  --builtin-ca /private/login-ca.crt --console-ca /private/console-ca.crt --dry-run
```

The dry run checks the plan, management cluster, required files and any supplied external pins. It renders four install phases in memory. It reads no Secrets and makes no database connections. A kubeconfig credential helper can still write its own cache.

| Dry-run refusal | Fix |
| --- | --- |
| Public plan, realm, client, HTTPS origins, callback or managed-key inventory | Use the documented plan fields. Supply the canonical `First` email, lowercase `Project`, valid `Client`, distinct HTTPS origins and the exact console origin followed by `/auth/callback/builtin`. Use DNS for the console host. Include `Managed`. |
| Invalid or conflicting database targets | Check both hosts, ports and names. Use two distinct database names and four distinct login names. |
| Management context, cluster UID, namespace or observer ownership | Select the intended kube-context. Match the live `kube-system` namespace UID and the active observer namespace to the plan. Check cluster read access and the observer's ownership record. |
| NetworkPolicy, storage or Gateway | Confirm NetworkPolicy enforcement before annotating the namespace `devicechain.io/network-policy-enforced=true`. Provide one usable dynamic default StorageClass and a programmed `fleet-login-gateway` with the `fleet-console` TLS passthrough listener for the exact console host and port. The listener must admit v1 TLSRoute. |
| Request, escrow or required files | Use a unique lowercase request ID for the first attempt and keep it for retries. Use a valid escrow path and readable, nonempty input files. For external login, set `ExternalIssuer` and `ExternalClient`. Supply `--external-ca` and `--external-pins` with the correct HTTPS endpoints and `/auth/callback/external` callback. |
| Stamped release, images or chart | Use the released `dcctl` with its matching manifest, images and intact embedded chart. |

Separately, connect from the installer host as each of the four logins. Substitute the host, port, database and login from the plan and role table. Enter each password when prompted.

```sh
psql -X -W "host=postgres.example.org port=5432 dbname=identity user=identity sslmode=verify-full sslrootcert=/private/db-ca.crt"
```

```sql
SELECT current_database(), session_user, shobj_description(oid, 'pg_database') AS marker
FROM pg_database WHERE datname = current_database();
```

Check the returned database, login and exact pending marker. Close all test sessions and keep provider workloads and other runtime clients offline. The live install verifies the four logins, markers and role isolation before preparing the databases.

## Resolve live database refusals {#refusals}

The installer can report `provider database preflight failed: check TLS, role isolation, database markers and grants`. It withholds database diagnostics and connection details. Use these checks to isolate the cause.

| Condition | Fix |
| --- | --- |
| Wrong server, database or login, or unsupported PostgreSQL version | Check the endpoint and the returned database and login. Use PostgreSQL 16 or 17. If a runtime login cannot connect, grant it `CONNECT` on its own database only. If a login cannot read PostgreSQL catalogs, check connectivity and standard catalog access. |
| Invalid CA, TLS or password authentication | Check network access, certificate validity, chain and hostname. Use the same PEM bundle for the Secret and `PGSSLROOTCERT`. Check that each login has the matching password and the server requires it. Replace missing, short or reused passwords. |
| Wrong owner, elevated privileges, role membership, or runtime `CREATE`, `TEMP` or ownership | Give each database to its dedicated owner. Remove elevated attributes, direct or indirect memberships and extra grants, including grants through `PUBLIC`. Ensure neither runtime login owns any database objects. After migration, check the release's schema grants for drift. |
| Wrong marker or a pending database with objects | Compare the comments to the exact issuer and Realm. For a fresh install, use newly provisioned empty targets. If a marker was consumed, recover the original plan, request and escrow before retrying. Leave consumed markers intact. A completed bootstrap cannot be resumed as a new bootstrap. |
| Competing session, unavailable activation lock or provider writers present | Stop runtime clients and competing installers. Ensure the provider Deployment, ReplicaSets and pods are absent during offline preparation. Confirm any failed process and its database work have stopped before retrying. |
| Authorization, Secret or escrow refused | Check the cluster UID, namespace, Secret read access and `plan` value. Check the CA and TLS inputs and the one adoption key for the plan's project. Restore the escrow bound to the original request if interrupted. Preserve the install intent. |
| Migration or adoption isolation failed, or adoption proof pending | Check markers, owner rights, schema prerequisites, release grants, row-level policies and the original adoption key. Keep workloads offline. After resolving the cause, repeat install with the same request and escrow. |

## Rotate a credential {#rotate}

Stop all v1.18 dcctl jobs before starting. From just before dcctl opens the
rotation in its receipt until just after it records completion, dcctl keeps the
provider's latest Helm revision `pending-upgrade`, so a v1.18 uninstall started
in that interval refuses. It does not protect the checks that run before, and an
uninstall that already passed its Helm check can still remove the provider.

If a run is interrupted, retry with the same request and inputs. If Kubernetes
created a route or staged Secret and dcctl never received the creation reply,
manual cleanup may be required. For a route, close traffic externally. Check the
Kubernetes API audit log for the creation UID and owner, and remove the object
only after verifying its ownership and that it is safe to remove. Then retry the
original request. Never recreate a route by hand: a different UID stops recovery.

Once the receipt says complete, retrying only reconciles Helm status. If the
Helm status update lost its reply, repeat the same request. Verify service
availability separately. Leave pending Helm status for dcctl to reconcile.

If dcctl reports a missing route after a rotation or abort, schedule another
sign-in outage before upgrading. Run a normal rotation with a fresh request ID
and current inputs, for example `--credential signing` if you intend to replace
the signing and browser keys. It withdraws any surviving route, verifies the
workloads and inputs and republishes both routes. Check sign-in afterward.

**Before upgrading or rotating**, set `log_parameter_max_length = 0` and
`log_parameter_max_length_on_error = 0` for the Fleet owner and runtime logins and any
runtime login whose password you rotate. Set `debug_print_parse`,
`debug_print_rewritten` and `debug_print_plan` to `off`. Set
`auto_explain.log_min_duration = -1` when loaded. Exclude these logins from
parameter auditing and SQL-logging proxies on both provider and dcctl paths.
dcctl names unsafe PostgreSQL settings. It cannot check every extension or proxy.

Verify the effective values with `SHOW` in existing serving sessions, including
v1.18 pools. Role defaults apply at login. If you cannot verify every session,
pause adoption, drain the pools, reconnect and verify the new sessions before
allowing old and new pods to serve together. Keep these controls in place.

A new rotation lists any Secret without an acknowledged create reply and stops
before writing. This can happen with an old receipt or a lost reply. Check the
Kubernetes API audit log for each UID. Use `--confirm-origin NAME=dcctl` or
`--confirm-origin NAME=foreign` only to open the request. Omit the flag when
resuming an open request or using `--abort`. Both answers leave the old Secret
in place after replacement and release it from the receipt. Treat its contents
as known to its creator. Retain it until you independently verify the UID,
ownership and absence of consumers before arranging manual cleanup.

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
  Disable SQL parameter logging on success and failure. dcctl ends every other
  session of the runtime login when it changes the password. After the change
  commits it keeps ending them for the server's `authentication_timeout` (one
  minute by default) plus a margin, so a login begun with the old password
  cannot complete, then proves none remains. Owner passwords remain under DBA control.
- dcctl suppresses the SCRAM verifier in PostgreSQL errors when a password change
  is refused. Audit extensions and SQL-logging proxies can still record it, as can
  terminating the session during the nested `ALTER ROLE`. Exclude the runtime login
  from those logs and treat any recorded verifier as a credential.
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

A holder of a leaked credential cannot quietly survive a compromised rotation.
If you already deleted the console's routes, dcctl accepts their absence, but
any route of the same name it did not create still stops it. If a database
administrator already set the runtime login's password to the candidate, dcctl
accepts that and uses it. If the database refuses both the current and the
candidate password, for example because the holder changed it first, dcctl stops
before any change. Have a database administrator set the runtime login's
password to the candidate and end that login's sessions, then retry the same
request. A runtime login may end its own sessions, so a holder that already has
a session can keep ending dcctl's. dcctl then stops and says so, without proving
the change complete. Have a database administrator end the runtime login's
sessions as a superuser, then retry the same request. The Gateway must stay
programmed: dcctl proves the console is closed through it before switching.

Rotation and upgrade share one record of the installation, so either may
follow the other. Every request ID either one has used stays used.

Keep the candidate file or Secret unchanged until dcctl reports completion. A
retry is bound to it, and until the switch the console stays offline unless the
same candidate is supplied again, or until you [abort it](#rotate-abort). If a database password
candidate is lost after staging, the staged replacement Secret named in the
lifecycle receipt holds the same password. Recreate the candidate from it on
the operator host, never in shell history or a log. After success, delete the
candidate Secret or file. The staged Secret now holds the credential.

dcctl withdraws both routes, stages immutable Secrets, stops both workloads
and verifies the replacement before retiring the old generation and reopening.
Allow updates to the two Deployments and deletion of retired Secrets. On failure
keep traffic closed and retry the same request with unchanged inputs. After
success update the separately managed operator and finalizer inputs and backups
before further operations. Preserve the current Secret names from the lifecycle
receipt. Never roll back to a previous Helm revision.

### Abort an unfinished rotation {#rotate-abort}

Before aborting `trust`, block traffic externally. Restore the issuer serving
certificate and Gateway `BackendTLSPolicy` if needed so both work with the
original CA. An abort can restart the console, so for external login the live
IdP must pass discovery and JWKS checks from the operator host with the
original CA and endpoint pins before any abort writes anything, whichever
credential it undoes.

Until a credential has switched, a rotation can be undone instead of finished.
Run the same command with `--abort`:

```sh
dcctl fleet-manager provider rotate --kube-context management --namespace dc-fleet \
  --plan provider.json --request rotate-01 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase --builtin-ca /private/login-ca.crt \
  --console-ca /private/console-ca.crt --abort
```

Use the same request, plan and escrow, and the current CA and pin files, not
replacement ones. Omit the candidate flags. `--credential` is optional. Keep
`PGSSLROOTCERT` set: before it records anything, dcctl proves that both runtime
logins still accept their current passwords, that the current adoption key still
verifies and that the signing key was not replaced. It records the abort while
holding the database lock that a dcctl password or adoption key change holds
until it commits, so no other dcctl run can switch that credential meanwhile.
The lock does not stop a change made outside dcctl, such as a runtime login
changing its own password, so dcctl proves the credentials once more before it
deletes anything. It then deletes only the staged Secrets that the lifecycle
receipt records, restarts both workloads with the current credentials and
reopens both routes. If interrupted, follow the recovery steps above and repeat
the same abort command.

dcctl refuses to abort once a credential has switched, and whenever it cannot
prove that none has. A database that no longer accepts the current credentials
gives that refusal, and it does not say why. Finish the rotation with the same
request and candidate instead. If another database session holds the switch
lock, the abort says so instead. A dcctl switch may be committing, so retry. If
the refusal persists, find the session holding the lock in `pg_locks`. For a
runtime password it holds an `advisory` lock in that provider database. For the
adoption key it holds a lock on the `provider_projects` table in the fleet
provider database, usually from a transaction left open (see `pg_stat_activity`,
state `idle in transaction`). Make sure that session is not a dcctl run still in
progress, end it with `pg_terminate_backend`, and retry.

The lock binds only dcctl. Keep every change made outside dcctl to these
credentials quiet until the abort reports success: no `ALTER ROLE` on the
runtime logins and no hand edit of the adoption key. dcctl proves the
credentials again after recording the abort, but a change that lands after that
last proof, while dcctl deletes staged Secrets or restores the workloads, is not
seen. The workloads then cannot connect, and neither the abort nor the forward
run can finish. To recover, have the database administrator set the changed
credential back to its current value, the one this abort uses, and repeat the
same `--abort` command.

dcctl never deletes a staged Secret whose creation reply was lost, because it
cannot prove that it created that object: the abort names the Secret. Check the
Kubernetes audit log, delete the Secret only if dcctl created it, and repeat the
command. Run one open rotation with one dcctl build from start to finish. Mixing
builds is not supported. If the rotation was started by an earlier build, the
abort names every staged Secret the same way and deletes none of them. A staged
Secret that someone else already deleted is forgotten. Another object in its
place stops the abort. If a database password or adoption key switch already
landed, the abort refuses, and running the same request without `--abort` stages
the missing Secret again from the same candidate. If that run is interrupted
too, repeat it. A signing key rotation
interrupted after it ended browser sessions, but before it replaced the key, can
still be aborted, but those sessions stay ended and their users sign in again.
A compromised rotation cannot be aborted. After an abort the request stays used,
so start the next rotation with a new request ID. While an abort is unfinished,
a run of the same request without `--abort` continues only if dcctl finds that a
switch landed after all. It then stages the Secrets again and finishes the
rotation.

## Back up and restore the pair {#backup-and-restore}

Back up both databases as one recovery set. Quiesce writers across both databases or use a coordinated backup that preserves a common recovery point. Keep the database comments, role definitions and grants, sealed secrets, audit records, adoption authorizations and receipts. Protect the escrow, passphrase, provider credentials, adoption key, public plan, PKI and release manifest separately.

While writers are stopped, have the DBA save any existing schema comments. Set the comment on schema `user-management` in identity and schema `fleet` in Fleet to the same `dcctl-backup-v1:REALM:PAIR` value. Substitute the exact Realm digest and a new random 16-byte value in 32 lowercase hex digits for PAIR. Use PostgreSQL `COMMENT ON SCHEMA` as each owner, quoting the schema name. Capture both backups including schema comments, then reinstate the original comments on the source before allowing writes. Keep database comments unchanged. Never reuse a pair ID or add it after restoring. The marker attests to this coordinated backup procedure. dcctl cannot independently establish simultaneity.

Verify the backups and their markers on isolated hosts. Provide a fresh observer namespace with no provider workloads, routes, generated Secrets or volumes. Missing or mismatched markers, an incorrect escrow or a different pair on retry stop restore before it records the operation. Every install after a restore, later reattachments included, checks both markers and the Fleet restore record again before staging and before publication, including on retry. If either database no longer matches, for example because it was restored again from another backup, install stops before staging or publishing. Do not edit the markers. Find out which backup each database holds. The marker is a label the DBA writes, not proof of origin. Anyone who can comment on either schema can make two unrelated backups match, so choose the two backups from your backup system's own records and integrity checks, never from the marker alone.

Restore both backups offline to isolated database infrastructure. Preserve the database names, owners, privileges and consumed comments. Use a fresh management cluster and observer with fresh broker storage and browser credentials. Keep the original namespace name. Update the plan's cluster UID and database endpoints. Recompute the Target digest and provision the input Secrets on the new cluster. Preserve the realm fields and confirm the Realm digest matches.

After the database restore, have the operator run [the offline provider restore command](../reference/dcctl.md#dcctl-fleet-manager-provider-restore) with the original escrow and a fresh request ID. Reuse that ID if interrupted. It verifies both databases, rotates the signer, invalidates built-in grants, sessions and pending enrollments, and quarantines external grants. Review changes and revocations since the backup before approving any access. Keep browser and external login closed after the offline restore.

```sh
dcctl fleet-manager provider restore --kube-context management --namespace dc-fleet \
  --plan provider.json --request recover-1 --escrow /vault/provider.escrow \
  --passphrase-file /private/passphrase
```

Keep access closed until you finish the review. Use `resolve` and `grant` for approved built-in access and `regrant` for reviewed external permissions. Then follow [the private installation steps](./fleet-manager.md#provider-uninstall) with the updated plan, trust files and **the same restore ID** (`recover-1` here). Omit `--temporary-file`. For unfinished enrollment use `recover`, enroll privately and finalize before publication.
