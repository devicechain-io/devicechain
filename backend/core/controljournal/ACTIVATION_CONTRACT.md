# Claims activation proof and migration contract

This is the frozen contract the owner slices build against: device-management (2B),
command-delivery (2C) and update-management (2D). Use
`github.com/devicechain-io/dc-microservice/controljournal` (this package). The executable
contract is `activation_proof.go`, `activation_bridge.go` and `activation_proof_test.go`; this
file explains it. user-management stores these receipts directly. Storage stays private to each
area. Enforcement and the served policy setter are unchanged by slice 2A.

Scope for v2.0: claims enforce configuration writes (device-management) and commands
(command-delivery). Enforcement stays off until its remaining parts land. OTA enforcement (2D) is
one of them: the update-management vocabulary below is reserved now (the receipt table's producer
check already admits it), but nothing produces it yet. command-delivery never gets authority to
write device-management's permits; the final handoff between the two is a later slice (4), not part
of 2B or 2C.

## Migration allocation

The highest migration ID on `main` when this was frozen is `20270404000000` (fleet). The claims
block is `202704050001xx`. Recheck `main` before each owner slice merges: every ID must sort after
every ID already on `main`.

| IDs | Owner | Work |
| --- | --- | --- |
| 20270405000101-103 | user-management (2A) | requests, receipts, policy check |
| 20270405000104-105 | device-management (2B) | owner identities and releases, then policy and staged SHARED guard |
| 20270405000106-107 | command-delivery (2C) | owner identities and releases, then policy and enqueue, dispatch and coverage guards |
| 20270405000108 | update-management (2D) | issuer fences and issuer receipts |
| 20270405000109 | user-management | queued returns |
| 20270405000140 | user-management | activation signing key registry |
| 20270409000001 | command-delivery | instance-wide observations of stopped publishers |
| 20270410000011 | user-management | admission policy guard for open epochs |

Each migration owns its snapshot structs and frozen SQL. Never import live models (including the
types in this package) into DDL. Append, run in an explicit transaction with bounded lock waits,
verify the final catalog, and rerun individually after a lost marker. Preserve warm legacy
`SELECT *` shapes and old SHADOW writes. Use tenant-first keys with nonempty `tenant_id
varchar(128)`, ClassDirect hard deletion, purge drill seeds for both tenants, counts and justified
dormant API sweep entries. No inter-service FKs or migration ordering dependencies.

## Policy writes and rolling upgrades

An unfinished request freezes the tenant revision and the instance default. An ordinary
policy INSERT takes a lock that conflicts with the coordinator's policy table lock. The
trigger reads open requests after that wait. For REPEATABLE READ and SERIALIZABLE,
each opening also changes the version of one instance-wide row. A unique-key probe
raises a serialization failure if the opener is invisible to the writer's snapshot.
Before the first opening the probe rolls back its own insert. Legacy writers need
no session change. Only the coordinator appends during QUIESCE. It writes the matching
COMMIT event first and the trigger checks that the inserting backend still owns the
event's transaction ID. Both writes and the phase change commit together. A different
tenant can still append its own SHADOW policy. A change predating the guard is reported
as `POLICY_CHANGED`, including during `RECOVERY_REQUIRED`. Recovery checks both
revisions under the policy lock before collecting evidence or signing, releases the
lock for network calls and checks again before advancing.

Activation and owner-assisted recovery require writer protocol 3. Every owner replica
must pass the capability probe. The release catalogue must attest the census reader and
every user-management replica as the same build. Include all three areas in the census
hash and check the live writers again on each pass, even after COMMIT or key creation.
A blocked return can be retried after the old pods retire. Local SHADOW traffic needs no
owner census. Enforcement remains compiled off.

## Identity and proofs

`ActivationBinding` carries tenant, positive UM incarnation, known nonnegative placement group and epoch, local erasure epoch, positive operation epoch and revision, request ID and SHADOW or ENFORCE target. The UM incarnation is the tenant row ID. Erasure is the owner's last completed purge in Unix microseconds, zero initially and NULL only on UM receipts. Recheck both after asynchronous work. Verify lifecycle, placement and signed binding before applying an operation.

`ActivationProof` adds a positive round and 32-byte SHA-256 census hash. UM locks tenant then request. The first receipt fixes the hash for (tenant, incarnation, epoch, round) regardless of producer. Changed census or expired precommit evidence requires advancing the round. Retain old receipts but exclude them from decisions. A lease requires both the current worker and generation and uses database time. A takeover preserves the operation.

`ActivationReceipt` adds owner, kind, subject, signed evidence (1-65536 bytes), nonzero observed time and optional expiry after observation. Use database timestamps at PostgreSQL microsecond precision. UM derives SHA-256 of the envelope and stamps local creation. Replay must match every other column. A single UM RELEASE or ABORT is allowed per epoch across rounds. ValidShape checks structure only. Signature verification, phase eligibility, complete fresh evidence and release authorization belong to the coordinator.

| Owner | Allowed kinds |
| --- | --- |
| user-management | CENSUS, RELEASE, ABORT |
| device-management | STAGED, WRITERS_IDLE, ACK, RELEASED |
| command-delivery | STAGED, WRITERS_IDLE, GRANTS_CLEAR, HANDOFFS_CLEAR, ACK, RELEASED |
| update-management | STAGED, ISSUER_IDLE, GRANTS_CLEAR, RELEASED |

Subject is the process key ID for HANDOFFS_CLEAR, the pod UID for ISSUER_IDLE and `store` otherwise. The immutable receipt key is (tenant_id, incarnation, epoch, proof_round, owner, kind, subject). Keep DRAIN and release evidence out of the legacy event table.

## Stored evidence and its keys

`SignActivationEvidence` and `VerifyActivationEvidence` define the stored envelope: version, key ID, Ed25519 signature, then the signed payload. The signature covers the purpose, so evidence made for one purpose never verifies for another. Persist it verbatim and verify those exact bytes. The purposes are fixed:

| Purpose | Signed by | Use |
| --- | --- | --- |
| `stored-receipt` | user-management | every receipt in the journal except a release |
| `release-authorization` | user-management | its RELEASE receipt, the bytes an owner stores with its release |
| `key-endorsement` | user-management | an owner's per-boot key, at enrolment |
| `activation-binding` | user-management | a request to one owner process for one receipt (`OwnerOperation`) |
| `owner-operation` | an owner's per-boot key | the answer to that request (`OwnerReceipt`) |

user-management's `ActivationSigner` holds the only long-lived key, apart from the JWT keys. The first activation that must sign creates it. No migration and no start may. `Mint` creates the first key only when the census proves that the release catalogue attests every user-management pod (`Census.IssuerBlockers`). An older, unattested or leaving pod, or no catalogue, answers `USER_MANAGEMENT_RELEASE_UNPROVEN`. The proof holds for the moment of the census; a downgrade afterwards is not supported.

A start only reads the key. A missing or unreadable key blocks activation (`ACTIVATION_KEY_MISSING`, `ACTIVATION_KEY_UNREADABLE`) and never stops user-management. Nothing creates another key in its place. The private half is sealed under the instance root key and exists only while the key is active. The public half is committed to `iam_control_activation_signing_keys` in the same transaction, before its first signature. A database trigger refuses to delete or change it, because an owner database can hold a release that names it. A replacement instance root key needs the matching escrow restore, as for the JWT keys.

The signature does not name the instance. A database restored under another name must still verify its own receipts, so a copied database is the same trust domain as its original. Owner enrolment binds the instance on its own channel.

`iam_control_activation_signing_keys` has a `tenant_id varchar(128)` column that must be NULL. A v1.18 user-management pod refuses every tenant purge while the catalog holds a table it cannot classify, and an empty table counts. The column makes it classify this one, and its purge then matches no row. Every later instance-wide table needs the same column, or must not be created until no v1.18 pod runs. A trigger that refuses a delete must be FOR EACH ROW, so that a purge which matches nothing passes.

## Owner enrolment

Each device-management and command-delivery process makes an Ed25519 key at start and keeps it only in memory. No table holds it. With the optional census and a release catalogue, the process enrols that key every 30 seconds over TLS 1.3 on port 8444. Where a NetworkPolicy is enabled and enforced, only those two areas can reach it. Everywhere else any pod can dial it, so the listener limits connections and requests per source address and in total, and refuses what it can before it reads the registry or asks Kubernetes. Its projected token has an audience of its own.

user-management asks Kubernetes to review the token, then reads the live pod: namespace, account, UIDs, labels, one container, and an image digest that the catalogue gives to that area. It answers a challenge that is good once, for 15 seconds, on that replica, for that token. After the proof of possession it reviews the workload again. The registry key then signs a statement that names the instance and the running container (`OwnerBoot`). It lasts two minutes at most and never outlives the token.

Enrolment never creates the registry key. Until the first activation makes one, the endpoint answers 503 before it reviews anything, and the owner treats that as normal. Nothing gates on enrolment. A verifier supplies the boot it expects from its own reading of the cluster, never from the statement.

## Owner operations

user-management asks for each receipt with a signed `OwnerOperation`. It names the round, the receipt, the one process that must answer (`OwnerBoot`) and a deadline at most 15 minutes ahead. `OwnerProcess.Answer` opens it with the registry key of the last enrolment, hands it to the service to apply, and signs an `OwnerReceipt` over the exact request with the process key. After a key rotation an owner refuses until it has enrolled again. `OwnerOperation.VerifyReceipt` is the collector's side.

Each caller has one registry lookup for each kind of evidence:

| Caller | Evidence | Lookup |
| --- | --- | --- |
| enrolment | its own endorsement, before it answers | `ActivationSigner.ActiveKey`: the active key. A key retired since the signature is refused and the owner enrols again |
| owner, `Answer` | the request | only the key of its last enrolment |
| collector, `VerifyReceipt` | the request and the owner's endorsement | `CollectorKeys.Live`: the active key. A retired key is refused, so after a rotation the collector signs a new request and waits for the owner to enrol again |
| collector, `VerifyReceipt` | the RELEASE inside a RELEASED request | `CollectorKeys.Stored`: retired keys too |
| coordinator and journal | stored receipts | `ActivationSigner.Verify`: retired keys too |

The signature makes a request authentic, not applicable. The owner still compares tenant, placement, erasure floor, deadline and its own state under its exclusive lock, and returns the database time of that transaction. A receipt given before COMMIT expires at the deadline. ACK and RELEASED do not expire.

| Receipt | device-management | command-delivery |
| --- | --- | --- |
| STAGED | stage and identity written together | the same, and no open attempt |
| WRITERS_IDLE | stage read back under the exclusive lock | the same. It never creates a stage |
| GRANTS_CLEAR | never | no SENT command or unresolved reservation behind the stage, with every registered boot covered by the signed request |
| HANDOFFS_CLEAR | never | this process has no open send or unresolved publish for this tenant after stage read-back |
| ACK | commit, then read back | the same, with the dispatch gate bound to device-management's purge floor |
| RELEASED | release stored, stage removed | the same |

A RELEASED request carries user-management's stored RELEASE evidence, and the owner stores those bytes. Its signer may be a rotated key that the owner cannot look up, so the signature on the request vouches for it. The owner checks that it states this operation, round and census.

**A lost RELEASED answer.** An epoch has one RELEASE, and an owner that stored it accepts no other bytes. The coordinator therefore sends the original RELEASE again, under its original round and census hash, with a fresh deadline and the process that is live now. It does so even if the operation has since moved to a later round. Both owners converge: the one that had finished reads its release back, the other applies it. A late answer to ACK or RELEASED, after the deadline of its request, is refused and settled by the same retry.

No endpoint carries a request yet, and both services refuse one while enforcement is compiled off.

## Command publisher boots

The command-delivery pod runs its own migration chain under the service migration lock. The first new replica applies the registry migration. Peers wait or find it recorded. The service's start inserts one instance row under the process key ID, before the broker consumers, the processor or the GraphQL server start. The database is already required at that point. Failure to insert stops startup, so that replica cannot serve, dispatch or become ready, and the next container start tries again. A process that fails before this point leaves no row. A start that fails after it, or that a shutdown interrupts, tries to remove its own row and normally does. It cannot if the process is killed or the database stays unreachable, and the row then remains. Enrolment remains asynchronous. The release column records the deployed image reference, including a per-area override.

PREPARE commits before DRAIN enumerates the registry. Match rows to the live census and require a separate signed HANDOFFS_CLEAR per key, including after a container restart under the same UID. Recheck the set before COMMIT. A later boot cannot win a staged claim because its first UPDATE follows its registration and takes the shared side of the stage lock in the trigger. Post-commit ACK relies on the authorized decision and the continuous stage fence. The v1.18 bridge needs no registration to deliver in SHADOW and independently blocks activation. Before arming, legacy publishers must also have retired.

Count from before the UPDATE through wire exit. An expired SENT row does not prove a buffered publish exited. Only a process that has joined every claimer, its GraphQL and pull requests included, with every barrier clear may remove its own row. A crash after registration, even when idle, can block all tenants. A stop that cannot remove its row retries for as long as the shutdown allows and then exits non-zero. Each such crash leaves one row and nothing removes it by age, because that process could have claimed. Restarting a pod with an unprovable send does not clear its former row. Neither tenant purge nor elapsed time clears it. This does not close the separate purge and token-reuse race.

### Observed clearance (internal only)

The operator census is not connected to these operations yet. No timer, purge or ordinary readiness query may initiate clearance. The next slice must authenticate the caller and both sources, bind responses to each fresh look, and supply the live Kubernetes observations. Never accept an operator-supplied verdict. Until then a crash still leaves a blocking row.

1. The command owner starts a look against the exact registration in the primary database. It returns a unique look ID. No lock spans remote calls. Each attempt has 30 seconds on the database clock. A missing result, including a crash during the attempt, invalidates the pair.
2. The census must read the registered node and confirm it is reachable and Ready, even when the pod UID is absent. Require a complete pod inventory, unambiguous pod termination, or a restart with a verified different live process key in the current container. Another registration alone cannot identify the live key. Derive the expected ordinals and pod UIDs from the stable dc-nats StatefulSet and its pods. Refuse missing permissions, uncertain membership or unhealthy nodes.
3. Device-management uses its existing system connection. Match every expected ordinal to a distinct server and read its whole CONNZ list for the exact name `command-delivery/<boot ID>`. Pages overlap by connection ID, because a connection that leaves moves the later ones down and an offset alone can step over one. A missing or partial answer blocks clearance. Submit failures too, so a reconnect or an incomplete look resets the pair.
4. Wait at least one minute from the end of the first clean observation before starting the second. Repeat both checks. A change of node UID, broker pod UID or server ID resets the pair. The owner deletes only the locked registration and records both observations and database timestamps together as OBSERVED. A retry after a lost commit response leaves that audit intact.

Every step reads the committed registration under a row lock. A process that lost the answer to its insert adds the same key again and deletes it in one transaction: a review never sees that row, and each side waits for the other. A registration that reads differently from the one on record, for example after a release that describes it differently, restarts the pair. Records of processes that removed their own registration go when the next look starts. A node deleted for good cannot be read, so its boots stay blocked until a ruling says what evidence replaces it.

The next slice must also guarantee what these operations cannot check:

* Membership comes from the StatefulSet during rollouts and partitions too, never from who answers a PING.
* Every publisher connects to those servers directly and is listed there under its own name. Refuse an instance with a leaf node or an external route, where a publisher could sit behind another connection.
* The node is the one the boot ran on. The registration stores only its name, and a node can be replaced under the same name.
* Pod evidence names the exact container instance. The present census drops terminal pods, so it cannot supply that yet.
* Reading nodes and the one named StatefulSet stays opt-in and belongs to the census account alone.

These are point-in-time observations. A command issued before switch-on may still arrive just after it. No observation authorizes enforcement or tenant-token reuse.

## Owner state

* DM and CD use `control_activation_identities` keyed by tenant and `control_activation_releases` keyed by tenant, incarnation and epoch with unique tenant, incarnation and request ID. PREPARED installs the matching stage and binding hash atomically. COMMITTED installs policy and invalidates stale decisions while retaining the stage. ACK requires readback of identity, projection and exact final catalog. RELEASED requires verified UM authorization, immutable release proof and removal of that exact stage together. Missing or mismatched proof defers. Return through a fresh epoch, retaining the released high-water mark.
* SHADOW requires requested INHERIT or SHADOW, NULL activation epoch and revision >= 0. ENFORCE requires requested ENFORCE, explicit non-NULL positive epoch and positive revision. Check both images on tenant changes.
* OTA uses `control_issuer_fences` and `control_issuer_receipts`. FENCED -> QUIESCED -> COMMITTED -> RELEASED. Key idle evidence by tenant, incarnation, epoch, round and issuer UID. Wait at least 15 minutes from verified complete issuer quiescence. Changed membership invalidates that round. Require signed release before opening.

## Bridge qualification

`BridgeTriggersV20(owner)` pins raw pg_proc.prosrc SHA-256, relation, function, mask, enablement and usage exceptions. The six migration files checked by `TestActivationBridgeContract` match the published v1.18.0 tag. **The catalog built by the tag's own migrations also matches on PG16 and PG17.** The mixed-writer cluster drill is still owed. To repeat the comparison run `bash hack/check-claim-bridge.sh 16` and `bash hack/check-claim-bridge.sh 17`. Each run must match both owners after the tag's migrations and reject the disabled DM trigger. Stop on drift for review. Never broaden the allowlist automatically.

Under migration locks, compare the entire predecessor or the entire owner-specific final catalog. Require the existing GuardContract.Inspect ARMED checks plus all companions, settings, validated checks, keys and side table shapes described in the core package. Refuse dormant, partial or mixed catalogs and marker defaults. Keep ArmGuardV118 and old readiness frozen.

* DM requires ALWAYS mask 31 on control, protocol and origin triggers.
* CD requires ALWAYS mask 23 on both dispatch v2 and coverage with the armed body, the disabled mask 23 legacy companion, and the existing statement usage trigger. The historical dispatchWriterSource is never an installed predecessor.
* OTA has no predecessor claims guard. Unknown owner names fail closed.

Run all five TestClaimsV20 witnesses with integration tags and DC_IT_PGHOST=127.0.0.1 on both majors. The claims_journal stage is in migration-diff verify's replay partition. Test all 24 service orders, warm reads, interrupted replay, purge and recreation before cross-area signoff.

### Command routes

Direct commands, batches, campaigns, rules and agent proposals enqueue work.
The dispatcher sweeps, handles nudges and resumes devices through the same
broker path. Only that path enters the per-boot SHADOW send counter. A
broker acknowledgement says nothing about a downstream adapter's queue.

Every route below has its own `_EXCLUSION_UNPROVEN` blocker. The full
readiness scan reads the tenant's command and device stores. The subject
names a setting and how many objects hold it, dormant definitions and
disabled devices included. It never names one of them: an operator without
the tenant's read authorities sees it. A count of zero cannot establish that
already issued responses, packets or download capabilities have drained. This
build supplies no positive production drain proof for these routes.
Only protocol tests simulate a tenant with all exclusions established.

| Route | Delivery boundary |
| --- | --- |
| MARK_COMMAND_SENT | A caller takes a command in the mutation response and sends it elsewhere. |
| CONFIRM_COMMAND_DISPATCH | A caller confirms a retained dispatch nonce before sending. |
| HTTP_PULL | A pull consumer claims or reclaims commands and writes the HTTP response. |
| LORAWAN | The outbound connector enqueues a downlink at the network server. |
| LWM2M | The adapter sends immediately or when a sleeping device wakes. |
| SPARKPLUG | The adapter publishes a command metric immediately or after BIRTH. Automatic rebirth requests repair protocol state. |
| OTA | Assignment, rollout and sync can publish an update. Grants, grant publication and download redemption can continue it. Cancellation remains available. |
| MQTT5 | CONNECT authorizes a session. A live write or PUBACK can deliver a command or desired state queued earlier. |
| DESIRED_CONFIGURATION | A new revision, sync or re-enable can publish desired state. |

LORAWAN covers every type of inbound integration, because a webhook
`lorawan_downlink` connector may name any of them. The edge agent's command
inbox is a reviewed exemption: the cloud does not route commands to devices
behind a gateway. It needs a route of its own before it does.

Check exclusions at request, commit and takeover, including acknowledgement
and release. Enforcing owners refuse legacy claims and excluded handoffs
even if the route is configured later. A route the coordinator does not
recognize, or one reported by the wrong owner, blocks as `ROUTE_UNRECOGNIZED`.

A return to SHADOW is not unconditional. Once an activation is released, a
lost exclusion does not stop the return. While the activation is still open it
does: the coordinator refuses every further step, and the requested return
waits behind that operation. It starts only when every exclusion is proven
again, or through the signed ABORT that is still missing (see below).

The MQTT 5 listener asks device-management for the tenant's mode before it
writes a downlink. It may use one answer for `MQTT5DownlinkPolicyLease`.
A staged tenant gets no SHADOW answer, and a socket write ends with the
answer or the grant, whichever ends first. So clearing evidence for MQTT5 has
to wait that long after STAGED.

Two known limits:

* The mode question travels on the CONNECT authorization subject. A v1.18 device-management pod drops it, so a listener that can enforce closes the session at its next downlink. The question needs a versioned subject with its own capacity before any listener depends on it.
* Route evidence is one scan. It carries no stage, epoch or expiry, and a route can change between the scan and COMMIT, ACK or release. Clearing evidence has to be a fenced receipt from the owner, bound to the stage and held through release.

Review new call sites in `TestEveryActuationPathConsultsControlClaims` and
new reservation sites in `TestCommandHandoffSiteInventory`.

Also before enforcement is switched on:

* Design and build clearing evidence for every command route above. Nothing in this build can clear one, so every activation stops at readiness. Each route needs proof that earlier sends have drained and that it cannot reopen.
* Give an open operation a way to end without a COMMIT. A v1.18 user-management pod could change policy before the database guard was installed. Every later step then refuses (`POLICY_CHANGED`), so nothing commits, but the operation stays open and a queued return waits behind it. user-management must not close it alone: an owner that staged it refuses every later epoch until it releases that stage, and today only a COMMIT leads to a release. It needs a signed ABORT that an owner applies to a PREPARED stage.
* Clear the rows of crashed publishers with a check at the broker. GRANTS_CLEAR carries every boot ID in one signed request, and about 970 of them exceed the 64 KiB evidence limit. Send a digest of the set, or clear old rows first.
* Run the published v1.18 command-delivery image against the migrated schema, beside a v2.0 pod, for an unprotected tenant: direct and batch insert, claim, settlement, cancel and expiry. The 2C tests use this build's own calls in their place.
* Run a direct insert whose token equals one a batch derives, while an activation step waits. Either the calls succeed or one caller gets the retryable contention error, and nothing is half-written. 2C pins the error and the rollback with an injected 40P01, not with that race.
