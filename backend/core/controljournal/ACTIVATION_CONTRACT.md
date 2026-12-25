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
| 20270410000021 | user-management | ABORTED readbacks from the two v2.0 owners |
| 20270413000051 | command-delivery | durable route exclusion records |
| 20270413000100 | device-management | durable route exclusion records |
| 20270415000001 | command-delivery | external grant history |
| 20270415000001 | update-management | issuer boot registry, fences, idle receipts and work tickets (supersedes the 2D reservation above) |
| 20270416000001 | command-delivery | HTTP_PULL claim closure |
| 20270420000305 | device-management | the route manifest each tenant's activation was staged with |
| 20270420000405 | command-delivery | the route manifest each tenant's activation was staged with |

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

`ActivationProof` adds a positive round and 32-byte SHA-256 census hash. UM locks tenant then request. The first receipt fixes the hash for (tenant, incarnation, epoch, round) regardless of producer. Changed census or expired precommit evidence requires advancing the round. Retain old observations but exclude them from fresh readiness decisions. An epoch decision freezes its proof round, even when the live inventory changes. A lease requires both the current worker and generation and uses database time. A takeover preserves the operation.

`ActivationReceipt` adds owner, kind, subject, signed evidence (1-65536 bytes), nonzero observed time and optional expiry after observation. Use database timestamps at PostgreSQL microsecond precision. UM derives SHA-256 of the envelope and stamps local creation. Replay must match every other column. A single UM RELEASE or ABORT is allowed per epoch across rounds. ValidShape checks structure only. Signature verification, phase eligibility, complete fresh evidence and release authorization belong to the coordinator.

| Owner | Allowed kinds |
| --- | --- |
| user-management | CENSUS, RELEASE, ABORT |
| device-management | STAGED, WRITERS_IDLE, ACK, RELEASED, ABORTED |
| command-delivery | STAGED, WRITERS_IDLE, GRANTS_CLEAR, HANDOFFS_CLEAR, ACK, RELEASED, ABORTED |
| update-management | STAGED, ISSUER_IDLE, GRANTS_CLEAR, RELEASED |

Subject is the process key ID for HANDOFFS_CLEAR, the pod UID for ISSUER_IDLE and `store` otherwise. The immutable receipt key is (tenant_id, incarnation, epoch, proof_round, owner, kind, subject). Keep DRAIN, release and abort evidence out of the legacy event table.

## Stored evidence and its keys

`SignActivationEvidence` and `VerifyActivationEvidence` define the stored envelope: version, key ID, Ed25519 signature, then the signed payload. The signature covers the purpose, so evidence made for one purpose never verifies for another. Persist it verbatim and verify those exact bytes. The purposes are fixed:

| Purpose | Signed by | Use |
| --- | --- | --- |
| `stored-receipt` | user-management | all observations, including ABORTED, except the two decision kinds |
| `abort-authorization` | user-management | its ABORT receipt, the bytes an owner stores with its tombstone |
| `release-authorization` | user-management | its RELEASE receipt, the bytes an owner stores with its release |
| `publisher-start` | command-delivery process key | one-time startup challenge, live container and original node |
| `publisher-decision-v1` | user-management | an operator's decision about the open sends of one command-delivery process that no review can clear |
| `key-endorsement` | user-management | an owner's per-boot key, at enrolment |
| `activation-binding` | user-management | a request to one owner process for one receipt (`OwnerOperation`) |
| `owner-operation` | an owner's per-boot key | the answer to that request (`OwnerReceipt`) |
| `placement-continuity` | user-management | protected interval, original proof, instance, route, current generation and optional floor pair |
| `released-continuity` | user-management | the same proof and both floors, issued only after verifying the durable RELEASE and both RELEASED receipts in the placement snapshot |
| `mqtt5-drain-challenge-v1` | user-management | exact CLOSED MQTT 5 binding, listener member and process key, fresh nonce and deadline |
| `mqtt5-drain-report-v1` | the listener boot's process key | digest of the exact signed challenge, observation time, whether the boot drained, whether the policy door answered |
| `floor-challenge` | user-management | fresh nonce, exact boot, signed continuity and any pending ABORT |
| `floor-response` | an owner's per-boot key | digest of the exact challenge, database time, primary floor, absence of erasure, catalog and undo checks |
| `identify`, `renew` | user-management | workload, nonce and deadline, with process key and released continuity required for renewal |
| `identified`, `renewed` | owner's process key | exact challenge digest, endorsement and protocol |
| `registered` | command-delivery process key | exact WRITERS_IDLE digest, signed receipt and complete ordered boot list |

user-management's `ActivationSigner` holds the only long-lived key, apart from the JWT keys. When enforcement is compiled on, a bounded startup pass opens the committed key or uses `Mint` before either owner has to answer. `Mint` creates the first key only when the census proves that the release catalogue attests every user-management pod (`Census.IssuerBlockers`). An older, unattested or leaving pod, or no catalogue, answers `USER_MANAGEMENT_RELEASE_UNPROVEN`. The proof holds for the moment of the census; a downgrade afterwards is not supported.

A start only reads the key. A missing or unreadable key blocks activation (`ACTIVATION_KEY_MISSING`, `ACTIVATION_KEY_UNREADABLE`) and never stops user-management. Nothing creates another key in its place. The private half is sealed under the instance root key and exists only while the key is active. The public half is committed to `iam_control_activation_signing_keys` in the same transaction, before its first signature. A database trigger refuses to delete or change it, because an owner database can hold a release that names it. A replacement instance root key needs the matching escrow restore, as for the JWT keys.

The signature does not name the instance. A database restored under another name must still verify its own receipts, so a copied database is the same trust domain as its original. Owner enrolment binds the instance on its own channel.

`iam_control_activation_signing_keys` has a `tenant_id varchar(128)` column that must be NULL. A v1.18 user-management pod refuses every tenant purge while the catalog holds a table it cannot classify, and an empty table counts. The column makes it classify this one, and its purge then matches no row. Every later instance-wide table needs the same column, or must not be created until no v1.18 pod runs. A trigger that refuses a delete must be FOR EACH ROW, so that a purge which matches nothing passes.

## Route-bound proofs (7a)

The signature envelope remains version 1. A route-bound round uses a
version 2 `RouteProof` containing the exact version 1 manifest, its SHA-256
and the three-area writer hash. The round's `CensusHash` is SHA-256 of
`devicechain/control-activation/census/v2`, one zero byte, the writer hash
and the manifest hash, in that order. Both hashes are 32 raw bytes. The
stored CENSUS signs the receipt columns and that proof. The issued
`RouteContinuity` signs the proof alongside placement. `RouteOperation`
signs the manifest hash, a fresh nonce and the complete owner operation
including the signed continuity. Its answer covers the exact signed request.
Renewing deadlines, nonces and live placement observations leaves the
manifest unchanged. Never substitute the live generation for the pin.

`RouteRequirements` is the complete ordered list for all nine public
codes. Use exactly one component per listed route, part and owner, in
that order. Every component binds a positive generation and evidence
digest plus the admission generation and qualified roster digest.
Only include verified, positive evidence. A digest alone cannot prove
who participated, continuous admission, a drain or prohibited startup.
Do not hash expiring envelopes or diagnostics into these digests.

* HTTP_PULL requires independent device type and command claim closures,
  with responses clear at the claim generation. Desired configuration
  requires publisher clearance at the device closure generation.
* MQTT5 requires the lease closure plus listener drain and policy
  verification at that generation on the same admitted listener roster.
* Command-delivery owns both command closures and all three adapters.
  Each adapter requires the same CLEAN history generation and digest,
  both command closures and its own qualified sender roster. Inventory
  counts from device-management qualify none of them.
* OTA requires update-management's positive readiness to fence and a
  verified issuer floor, even when zero. This does not establish idle or
  expiry. The old floor challenge covers only the two original owners.
  Without independent issuer discovery the manifest cannot be established.

### Readers during overlap

| Reader | Document without a manifest | Route-bound document |
| --- | --- | --- |
| `Authenticate` for CENSUS and `PinnedFloors` (both pod versions) | Accept the exact signed floor pair only. An earlier bare receipt fails. | Refuse |
| `PinnedRoutes` | Refuse, even with both legacy floors | Verify signature, columns, combined hash, manifest and original scope |
| Legacy continuity, floor challenge, owner and delivery readers | Keep their original checks and purposes | Refuse the new statement or request |
| `VerifyRouteContinuity`, `VerifyRouteOperation`, route receipt verification | Refuse | Require the exact current statement or request and its proof |
| Other stored observations, ABORT and RELEASE | Original signatures and shapes remain readable | Same shapes bind the combined census hash. Require the matching route CENSUS separately. |

A signature check alone does not select a format. Unknown fields, versions,
duplicate keys and noncanonical encodings fail the route readers. Never
retry a rejected route document with the legacy reader. The request's target
selects the format: the coordinator writes a route-bound CENSUS for ENFORCE
and the old one for a return. An old UM pod cannot authenticate a
new CENSUS. A new pod can read old history but cannot use it as route
proof. Keep issuance blocked during mixed participation. An older open
epoch with no independently provable pins stays fenced.

Before enabling, persist and compare owner pins under ordered route locks
through release, verify the issuer and its uninterrupted drain, and check
the frozen proof on takeover, delivery holds and return. Discovery uses
a pre-manifest challenge under the writer hash, because the floors are not
known yet. Never infer floors from a default struct. Match only outstanding challenges and consume each
once. Keep both durable holds after committed loss even if a later scan
looks clean.

### Building and pinning the manifest

Each owner reports `routeComponents` with its full readiness read, one for each
part it can prove, only while its closure stands and only once its writer floor
is at `WriterFloorProtocol`. `Census.RouteProof` adds the rosters user-management
qualified itself and the listener observation. A digest covers:

| Part | Generation and digest |
| --- | --- |
| CLOSED, TYPES_CLOSED, CLAIMS_CLOSED, LEASE_CLOSED | the owner's CLOSED record and its `closureDigest` |
| PUBLISHERS_CLEAR | the same record, reported only while no publish is unfinished |
| RESPONSES_CLEAR | the CLAIMS_CLOSED record: from CLOSED on, command-delivery refuses every acknowledgement |
| CLEAN | the tenant's one CLEAN history row |
| LISTENERS_CLEAR, POLICY_PROBED | the MQTT 5 closure the listeners answered for, equal to LEASE_CLOSED. The roster digest covers the listeners |

A missing part is the route's `_EXCLUSION_UNPROVEN` blocker for that tenant and
names the part. No activation opens with one, so none opens without a manifest
to pin. Nothing supplies the OTA part with the issuer floor yet, so every tenant
is blocked today. The adapters need no transport of their own: LORAWAN, LWM2M
and SPARKPLUG are proven by the CLEAN history row with both claim routes closed,
which a tenant born after the switch has from birth. Command-delivery must hold
MQTT only, and says so only in a build that enforces.

PREPARE asks both owners for their floors, then signs pin and manifest together
in the CENSUS. Later steps and a takeover read them from that receipt. Every
pass before COMMIT rebuilds the manifest from its own census: a missing part
stops the pass, and a changed one starts a new round. The census carries two
statements, `Continuity` for the registry read-back and delivery, and
`RouteContinuity`, signed for each step, for `Collect`. ACK and RELEASED accept
writers that changed since the round, because no new round can follow COMMIT.

A return to SHADOW has no route manifest, because a lost route is a reason to
return. Its round is bound to the writers alone. `Collect` sends every step of it
to the plain `operation` endpoint with the `Continuity` statement and the pinned
floors. The target alone selects the format, and `Collect` refuses the other one.

### The owner's stored round

An owner takes an ENFORCE step only as a `route-operation`. `AnswerControlOperation`
refuses it, except ABORT. `AnswerRoute` takes the pin and the manifest from the owner's
`control_activation_rounds` row, not from the request, and `CheckRound` compares
the row and the owner's own parts under the owner lock.

* The first STAGED has no row. The owner uses its own instance, partition and
  purge floor, and the closures it holds. The peer's parts and floor, the issuer
  floor and the incarnation come from user-management's signature: no owner can
  read them. STAGED writes the row in the transaction that creates the stage.
* Every later step must match the row in incarnation, epoch, proof round,
  request, combined census hash and manifest. Only STAGED of a later proof round
  replaces it, and only before COMMIT.
* Every step compares the parts again, at the pinned placement generation. It then
  reads the database clock again and refuses past the operation deadline, because
  the wait for the row may have outlived the request.
* ABORT has the plain placement statement and no manifest. It must work after a
  closure is lost, and at an owner that never staged the round.
* A recovery step finishes a committed round whose parts may be gone: ACK and
  RELEASED only, as version 3 of the same request. The row must still match.
  In place of the parts the owner requires its own open delivery hold on that
  activation. User-management signs one only after both owners acknowledged
  their holds. The hold outlives the release, and only the completed return to
  SHADOW lifts it.
* The row stays after release and ABORT, for replays. The next activation
  overwrites it and a purge sweeps it.

### Enablement blockers (route-bound proofs)

None of these affects a running system while enforcement is compiled off and
nothing calls the route protocol. Each must be closed before it is enabled.

* **Operation deadline.** A route operation may not outlive the placement
  statement it carries: `RouteOperation` refuses an operation deadline past
  the placement deadline, because only the operation deadline is persisted.
  Owners still compare both deadlines against their database clock.
* **LoRaWAN (6a).** Shared CLEAN history alone misses LoRaWAN's cross-placement
  exposure and the non-broker reservation vetoes. Qualifying that component
  must keep both checks.
* **OTA (7d).** The manifest already carries an issuer floor. OTA still needs
  its own operation format, or an extension of the boot area, floor matching
  and the ABORTED and ACK vocabulary. Today's validators and SQL exclude those
  outcomes.
* **SHADOW return (7e).** An ABORT before CENSUS needs an explicit path of its
  own.

A return from ENFORCE waits in PREPARE until an operator confirms that claims
stop holding commands back. The operator reads the live claims and their
generation from device-management through a signed look, and
`iam_control_return_confirmations` keeps who confirmed which generation of which
return, why and for which incident. Rows are only added. The coordinator reads
the generation before it opens a round, again once device-management is STAGED,
and again before COMMIT. A claim changed since is not confirmed, so the return
waits for another confirmation. A stage refuses changes of claims, so after
STAGED the generation the operator reads can no longer move. A lease that runs
out does not move it either: that claim holds nothing any more. Until the stage
is lifted by COMMIT or ABORT nobody can release or place a claim.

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
| collector, `VerifyReceipt` | the RELEASE inside RELEASED or the ABORT inside ABORTED | `CollectorKeys.Stored`: retired keys too |
| coordinator and journal | stored receipts | `ActivationSigner.Verify`: retired keys too |

The signature makes a request authentic, not applicable. The owner still compares tenant, placement, erasure floor, deadline and its own state under its exclusive lock, and returns the database time of that transaction. Evidence collected for COMMIT expires at the deadline. ACK, RELEASED and ABORTED do not expire.

| Receipt | device-management | command-delivery |
| --- | --- | --- |
| STAGED | stage and identity written together | the same, and no open attempt |
| WRITERS_IDLE | stage read back under the exclusive lock | the same. It never creates a stage |
| GRANTS_CLEAR | never | no SENT command or unresolved reservation behind the stage, with every registered boot covered by the signed request |
| HANDOFFS_CLEAR | never | this process has no open send or unresolved publish for this tenant after stage read-back |
| ACK | commit, then read back | the same, with the dispatch gate bound to device-management's purge floor |
| RELEASED | release stored, stage removed | the same |
| ABORTED | tombstone stored, prior identity restored, no matching stage | the same, prior dispatch gate intact |

A RELEASED request carries user-management's stored RELEASE evidence, and the owner stores those bytes. Its signer may be a rotated key that the owner cannot look up, so the signature on the request vouches for it. The owner checks that it states this operation, round and census.

**A lost RELEASED answer.** An epoch has one RELEASE, and an owner that stored it accepts no other bytes. The coordinator therefore sends the original RELEASE again, under its original round and census hash, with a fresh deadline and the process that is live now. It does so even if the operation has since moved to a later round. Both owners converge: the one that had finished reads its release back, the other applies it. A late answer to ACK or RELEASED, after the deadline of its request, is refused and settled by the same retry.

The owner transport is compiled off. No listener, mirror task or outbound RPC
runs in this build. Existing enrolment on 8444 and publisher registration
continue independently. Ship the required chart changes with the first
change that starts the transport.

POST binary evidence to `/internal/claims/v2/{identify,floor,operation,delivery,renew}`
or CD's `/registered` over TLS 1.3. Each call uses one direct connection,
a 3-second budget and a 65,536-byte limit each way. Verify the serving
key against the live endorsement and independently observed workload.
Only identify can discover the key ID. A successful response still needs
a fresh census and verification under the journal lock. CD brackets the
registry scan with authenticated stage readbacks. Compare every signed
row with the census before using it for clearance. Never drop old rows.

Each enabled owner watches placement independently of stream sharding.
An unsharded primary can report physical generation zero. The validated
mirror must still agree with signed continuity for the tenant's current
home route. Missing evidence blocks protected work. Only user-management
can establish uninterrupted placement history. An endpoint comparison
alone cannot detect a move away and back. The owner accepts renewals only
under `released-continuity`. An open lease can sign `placement-continuity`
with the same ENFORCE target and floors but cannot authorize delivery.
The command sender bounds its final start by the remaining lifetime on
the database clock, measured from before the query on a monotonic clock.

### Owner transport enablement blockers

| Boundary | Work still required before enforcement |
| --- | --- |
| Placement watch | Command-delivery has no placement read grant. Missing access leaves the mirror unknown and blocks protected work. Ship the grant and catalogue declaration with the first running watch. Limit consumer creation and deletion to that service's own consumer name. Verify on a real broker that it cannot disturb another watch, write a key, purge or delete data, including through response permissions and transitional logins. |
| Private chart transport | The release catalogue provisions the owners' pod-only port, same-instance ingress and named ServiceAccount reads for the census. The ordinary chart still permits public `service.port: 8445`. With the catalogue, that port is reserved for the owner on device-management and command-delivery. Qualify traffic in both directions on an enforcing CNI, including extra ports and overlapping policies. Check the Helm identity can grant the census Role when opting in. |
| Shutdown | Both owners stop the listener first and join every request it accepted before the boot row is retired and the database closes. A request that does not end fails the stop. The placement watch ends after the last writer, send and observation flush, just before the broker connection closes. Qualify both owner exits under the pod grace period. |
| Peer identity | Any reachable peer can handshake. Authenticate requests separately with the enrolled issuer, derive tenant scope from signed evidence and refuse system or conflicting scope. Verify the full workload tuple independently across account recreation, pod IP reuse, container restart and key turnover. Only identify may omit the process key. |
| Replay and clocks | A nonce binds the reply but is not consumed. Match outstanding requests and reverify under lock. Qualify same-boot retries, signer rotation and clock steps. A rollback can revive signed evidence and a slow host can refuse a full-lifetime challenge. Exercise expiry through real lock waits and paused sends. |
| Coordinator | Wire authenticated discovery, both owner adapters, collection, resume and periodic renewal to qualified boots. Verify hold and lift over the wire, including independent recovery with one peer absent. Refuse non-home placement before queuing a new return while preserving recovery of existing epochs. |
| Inventory and admission | Bound the registry scan before serialization. Reconcile every signed row with the live census, companion runtime pin and historical publishers, including replacement and retirement. A CD inventory cannot clear DM's outstanding desired publishes or other publisher boots. Protocol 3 is also reported by builds with `CanEnforce=false`. Require the positive writer admission described below. |
| Effect boundaries | Revalidate DM's cached activation at the write after later locks, preserving unit-generation lock order. Qualify CD verdict and reservation waits against expiry. Separate DM claim-seal settlement (`delivery=false`) from live renewal and review CD's historical exemption for Seal and Reopen. |
| Placement after return | A released SHADOW projection admits commands and SHARED writes without a placement check, like a tenant that never enforced, so a later move or a single database at physical generation zero does not strand it. The release, revision and erasure epoch are still checked. Readiness may use the physical floor instead of the pin. Non-home stores still need per-shard purge and migration guarantees. |

## Cancel an uncommitted epoch

The admin mutation `abortTenantControlActivation` requires a human identity with
`tenant:write`, the tenant, original request ID, `expectedIncarnation`, `expectedEpoch`
and an audit reason. Copy both positive decimal values from the original status.
Compare the incarnation before taking the lease and again under the tenant lock.
A recreated tenant can reuse both request ID and epoch.
The actor comes from the identity. Repeating the same request returns its outcome.
The coordinator may also decide ABORT on permanent precommit revision drift,
recording user-management as actor and POLICY_CHANGED as reason. Neither route is
available in this build. Enforcement remains compiled off.

Before recording a decision, `AbortTransport.Resolve` must independently confirm
that **every writer** in each store understands tombstones, including writers
that might receive delayed operations. Check the live inventory against a qualified
release catalogue, the final database catalogue and undo support for this binding.
Return one live boot with its current endorsement and authoritative purge floor per
store. Fail closed on mixed versions, an old stage without recoverable history,
unsupported operations or missing evidence. This is a read-only check. Never use an
abort as a capability probe. Never take the answer from the operator.

### Placement and qualification across rollouts

* UM freezes the authoritative generation at admission as this request's
  `PlacementEpoch`. A promoted return inherits the pin. All signed bindings,
  stages, gates, decisions and retries compare that epoch and group **exactly**.
  The live routing table can advance independently. Resolve this tenant again,
  require the same group and a table generation at least as new as the pin.
  Never substitute the latest global generation into the proof. A stale mirror,
  unknown route or changed group blocks delivery. Recheck after lock waits.
  Both owners must apply this rule to operation admission and readback, including
  any comparisons with live routing or floor evidence. A mirror advancing alone
  is no reason to discard a stage.
* UM serializes placement writes against admission and promotion on the config
  row. Refuse pin set/clear and reassignment of the tenant's current vpartition
  (override first, otherwise hash) while its request is unfinished. Other tenants
  may move or complete purge. Before arming, retire all writers that can bypass
  this interlock. For an older open binding, verify uninterrupted ownership at
  the original group and epoch from placement history and both owners' durable
  records before recovery. If continuity cannot be proved, keep it fenced.
* UM records that history in `iam_control_placement_intervals`: one row per
  uninterrupted route (effective vpartition and its group) an owner-assisted
  request relies on, opened or re-protected in the admission transaction after
  the config row. Triggers on the assignment and override tables, which every
  placement writer of any release goes through, refuse a move that touches a
  protected interval (SQLSTATE 55006, an ordinary statement error) and close
  any other interval they touch at the generation the move commits. A closed
  interval never reopens. Protection lasts until no request is open and the last
  completed request left the tenant in SHADOW, so a released ENFORCE cannot
  move. A purge that removes the pin after the tenant row closes the interval.
  Route changes need READ COMMITTED: a stricter snapshot could predate the
  interval it must refuse. Every placement writer, a SQL script included, locks
  the config row FOR UPDATE before it changes a route and bumps the generation
  after, all in one transaction. Admission holds that row FOR SHARE until its
  interval commits, so a writer that waited there sees the interval. The guard
  takes the row itself with NOWAIT, which never waits and so cannot invert that
  order: a writer that changed the route first is refused while anyone holds
  the row. The tenant purge runs its locked steps at READ COMMITTED whatever the
  database default, because completion removes the pin. UM's continuity
  predicate is the plain group and generation comparison plus an unbroken
  interval on the same route that began no later than the pin and the request's
  epoch; missing history is not continuity. Resume checks it in a preflight
  transaction that commits before the first owner call, so a request that was
  never continuous does not reach an owner. The transition after that call
  takes the request row FOR UPDATE and checks continuity again, so a move or
  purge between the two is refused there. Status reports a released ENFORCE
  active only when the release and every verified restoration after it sit on
  one unbroken interval of the tenant's current route; otherwise it stays
  fenced in SHADOW. For that request, and for any open request whose route is
  lost, status adds the user-management blocker `PLACEMENT_CHANGED`. A return
  promoted behind an ENFORCE keeps that request's pin and interval and opens
  none. The previous release's shard rig
  changed routes before it locked the config row: run against this schema, it
  is refused with 55006 while an admission holds that row.
* Resolve on **each attempt**, outside the transaction, against a fresh,
  complete deployment inventory including leaving writers. Require the exact
  container, process key and unexpired registry endorsement. Attest every
  eligible image and database schema for stage capture, undo, tombstones and
  refresh exclusion. Neither readiness nor a cached capability from a prior
  boot qualifies. Before decision require both stores, even when unstaged.
  Recheck membership after discovery. Discard results on turnover or expiry.
  A point-in-time probe alone cannot guarantee safety across a rollout. Gate
  admission of replacement writers on the same minimum protocol before they
  can write, including delayed work, until all stages and tombstones are gone.
  Refuse to arm without this guarantee. Never roll back to an unaware writer.
* Discover the floor from the owner's primary under its activation and purge
  fences. Use an authenticated read-only challenge bound to instance, area,
  boot, tenant, incarnation, placement, epoch, request, proof round/hash, fresh
  nonce and deadline. Verify the boot-signed response over that challenge,
  capability, stage undoability and exact floor. Discard replayed, expired,
  partial or contradictory replies. Zero requires verified absence of erasure.
  Check every earlier round's floors before deciding. Compare against the
  signed decision on retry and recheck locally under lock before applying.
  Never rebase across erasure.

### Continuity and discovery in this build

The coordinator signs a continuity statement for up to 30 seconds. Discovery
uses a statement without floors. Each probe shares the owner's activation
transaction through the purge, catalog, identity and undo checks. It performs
no writes. A lost ABORTED answer can instead be confirmed against the exact
tombstone. The response binds the full signed challenge, including its
random nonce. Only a response to this outstanding request can be used.
Both responses must still verify under the live registry after the coordinator
reacquires the request lock.

The first CENSUS receipt signs the two floors together with its immutable
columns and commits before either STAGED call. A new round checks every old
pair even if neither owner answered STAGED. An earlier cancellation pins the
pair in ABORT itself. A legacy CENSUS without the pair cannot qualify.
The collector gets fresh continuity with both floors to forward on owner
operations. For delivery, ReleasedContinuity uses the same snapshot and
eligibility checks as status. An owner compares the signed route to its own
placement mirror after waiting. Only the home database qualifies. The
command owner checks the live generation of primary observations and stores
floors and verdicts at the original placement epoch, with its own purge
epoch as incarnation and the device owner's as source epoch.

Both `OwnerOperation.Continuity` and `DeliveryOperation.Continuity` are
mandatory. An owner opens the statement with its current endorsement's
issuer. Apply and inventory readback require that process, the same boot
and the exact statement in the request. They check the original proof,
local floor and any device floor on the command gate. A discovery context
or an exact physical generation alone cannot authorize an owner step.
After lock waits the owner rechecks expiry against database time and
compares the live route with its mirror.

A SHADOW return from ENFORCE remains in RELEASE after both RELEASED
receipts are durable. A worker reconstructs the original bindings and
renews continuity under the open request lease. Only verified lift answers
from both live owners allow COMPLETE and release of the placement fence.
See [delivery holds](DELIVERY_HOLD.md) for retry and interval rules.

Both owners construct the transport and attach its mirror. With enforcement
compiled off they start neither the listener nor the watch. The coordinator
has no production owner adapters and issues no challenge or statement.
Each owner raises its writer admission floor when it starts, after its migrations
(`WriterFloor.Ensure`): its own login and the tenant deletion login are registered,
and no other login writes the guarded tables. A refused raise leaves the floor where
it was and readiness reports `WRITER_FLOOR_NOT_RAISED`.
Placement generation is separate from the route exclusion evidence below.

### Decision and delivery

User-management locks the tenant, policy, placement and request in that order.
Check incarnation, lifecycle, placement, worker, live lease generation and the
original binding. Only PREPARE, DRAIN or QUIESCE can abort. The COMMIT phase and
event for this tenant, incarnation and epoch are written atomically with policy.
Either rules out ABORT. A matching SHADOW revision and mode alone can come from
v1.18 and do not prove COMMIT. Also reject ACK, RELEASE or RELEASED in any round. The immutable
ABORT receipt **is** the pending marker. Insert it and release the lease together,
leaving the request unfinished. Never advance the round, COMMIT, or authorize a
release once it exists. Never put ABORT or ABORTED in the legacy events table.

The signed `AbortAuthorization` contains the original UM receipt with its binding,
round, census hash and observation time, the audit actor and reason, and both floors.
Use the frozen hash if a receipt already exists, otherwise the current census.
Only after commit, send each missing owner an `OwnerOperation` for ABORTED,
subject `store`. Supply its own erasure epoch and no release, cleared boots or
dispatch-gate floor. `BindAbort` carries the exact decision and registry public key
inside a new live-key signature for the selected boot and deadline. The owner trusts
that key only inside the verified outer request. The collector independently checks
the original signature against the registry, including retired keys.

Cross-clock comparisons use the single five-second `OwnerClockSkew` bound.
An observation may precede boot start, request creation or the ABORT decision
by that much, or lead the collector's clock by that much. Same-database ordering
remains strict. Never extend a deadline, endorsement, proof expiry or lease.
After waiting for locks, enforce the deadline on the owner's database clock
before writing or reading back. The observed time must precede the deadline even
for a nonexpiring receipt. Reject late replies and retry with a fresh envelope.

### Required owner transaction

1. At PREPARE, capture the previous released identity or explicit pristine SHADOW
   marker atomically with the stage. Preserve the previous command gate. A retry
   or round change must never overwrite this before-image. A pre-upgrade stage
   lacking it cannot be treated as pristine. Report undo unsupported unless an
   audited migration can reconstruct and persist the exact prior image and gate
   from independently verified immutable history under the same lock. Otherwise
   finish forward through the original protocol if safe, or keep it fenced for
   restoration or verified full purge. Never infer absence from an empty table.
   A missing image discovered after decision blocks that owner indefinitely
   until recovered. The other owner can still complete.
2. Use `OwnerProcess.Answer`. Before changing anything, verify the live boot and
   both signature purposes. Under the same exclusive lock as PREPARE and COMMIT,
   recheck deadline on the database clock, exact catalogue, tenant lifecycle,
   incarnation, placement, local purge floor, binding and canonical binding hash.
   Refuse conflicting epochs, mismatched stages, unavailable history and any
   COMMITTED or RELEASED state for this epoch. Refuse a PREPARED abort whose
   projection no longer matches the release it would restore. Restored, that
   release would refuse every send, and nothing repairs the projection. The
   recovery tests reach this with a projection written by hand (a SHADOW row
   with no activation epoch). That is a control, not a sequence a tagged release
   produces: a v1.18 refresh leaves activation_epoch set, and the v2.0
   constraint refuses that for SHADOW. Writer admission must still hold before
   an owner accepts PREPARE, not only before enforcement is armed, so that no
   writer that ignores the stage moves the projection while it is open.
3. In one transaction persist a tombstone keyed by tenant, incarnation and epoch
   with the original request ID, binding hash and exact ABORT bytes. For PREPARED,
   restore the before-image and remove only the matching stage. A never-staged
   owner must also store the tombstone, leaving its existing identity untouched.
   Preserve policy, claims, release history, high-water marks and the previous
   dispatch gate. A failed transaction leaves all of them unchanged.
4. Under that lock every later stage, COMMIT, ACK or release must check for a
   tombstone before writing. Reject delayed operations for this epoch, even after
   a new epoch begins. Retain tombstones until tenant erasure. Identical retries
   read back the tombstone without restoring or deleting anything again. Reject
   different bytes. Sign ABORTED only after commit, with the database time of the
   successful apply or readback and the digest of this fresh request.

### Observational refresh and recovery

For both owners, an observational policy refresh must read its remote source
outside the transaction. In the projection transaction take the shared side of
the very same tenant advisory lock as PREPARE, COMMIT, RELEASE and ABORT. DM uses
`hashtextextended('dm:control:' || tenant, 0)`, CD uses
`hashtextextended(tenant, 20270405000106)`. Read the stage after the wait at
READ COMMITTED. While **any** stage exists skip the entire upsert, including
timestamps. A lock or read failure cannot authorize a write. Only owner COMMIT
may install the staged revision. Test a delayed SHADOW refresh between UM COMMIT
and owner ACK after a queued return is promoted behind ABORT. ACK must still
advance the projection, and ordinary refresh must work again after stage removal.

The final command send check takes the shared owner lock, then the gate row
FOR UPDATE, then reads the activation and any delivery hold. The absolute
start deadline bounds connection checkout and all waits in this transaction.
It commits that check and writes afterwards, so an owner
step never waits on a device. Its attempt stays IN_FLIGHT until the holder settles
it after the write, and PREPARE and COMMIT require no open attempt. A hold stops
the sends that check after it. A send checked before it may still START until
its start deadline: the absolute instant fixed when command-delivery granted the
right. Every layer down to the transport carries that instant, or an earlier one
of its own, and never re-bases a duration on its own clock, so a sender paused
after the check gains nothing. Today the right never leaves command-delivery's
process. A remote client, if one is ever added, fixes the instant on its own
clock from the moment it sent the begin, deducts the clock uncertainty it can
bound from Remaining, and refuses a reply it cannot bound, so the reply's
transit time never extends the budget. The promise bounds the start of the write only.
Once the broker request has started, its PubAck has a separate wait of up to five
seconds. An HTTP pull answer is stricter: its write must also finish by the
instant, which is the connection's write deadline.
Every transaction that reads the activation under the fence opens at READ
COMMITTED itself, whatever the database default, because a snapshot taken
before the lock wait can predate the transition the fence admitted. A read
inside a transaction its caller opened at a stricter level defers instead.

A crash before decision commit requires another attempt. Afterwards, a replacement
worker verifies the journal and sends only missing requests with fresh envelopes,
even across boot and key changes. It verifies both signed replies and persists
each UM attestation separately. With both present it finishes ABORTED and promotes
a queued SHADOW return in one transaction using the actual locked tenant and
instance revisions. A crash in that transaction retries completion without owner
calls. No abort writes a policy revision.

After decision qualify only each missing area against its own fresh inventory
and the frozen proof. Continue with the other area if the first is unavailable.
Retain ABORTING with `ABORT_READBACK_PENDING` per missing owner. No timeout,
higher floor, empty deployment or operator assertion substitutes for a receipt.
Restore the original store and compatible writers to resume. Permanent loss
requires the separate full tenant purge and independent verification of every
store on its ledger. If erasure cannot be verified, leave the tenant fenced
and the token reserved. Purge never fabricates ABORTED or promotes a return.

Tenant status shows ABORTING ahead of a queued return. A retry of the queued
ID marks its predicted revision `revisionProvisional` until the predecessor
decides. Then read the current combined revision plus one and allocate under
the promotion locks. After a cancelled SHADOW return, show ENFORCE active only
for a matching verified release with both ACKs and RELEASED attestations and
both authenticated ABORTED readbacks for every intervening return. The aborted
request retains its own ID, epoch, revision and ACK fields.

## Command publisher boots

The command-delivery pod runs its own migration chain under the service migration lock. The first new replica applies the registry migration. Peers wait or find it recorded. The service's start inserts one instance row under the process key ID, before the broker consumers, the processor or the GraphQL server start. The database is already required at that point. Failure to insert stops startup, so that replica cannot serve, dispatch or become ready, and the next container start tries again. A process that fails before this point leaves no row. A start that fails after it, or that a shutdown interrupts, tries to remove its own row and normally does. It cannot if the process is killed or the database stays unreachable, and the row then remains. Endorsement remains asynchronous. In a stamped deployment with the census enabled, a separate startup challenge over the enrolment TLS channel checks the projected credential, the exact running image and container, and the node UID before and after proof of key possession. Only this check permits a not-yet-ready command pod. It issues no endorsement and uses no registry signing key. The process retries a refusal for 45 seconds within one startup, then exits. The process signs its own start time with the rest, and the companion row keeps it. The process reads its own full runtime ID from the Linux cgroup leaf. Both reviews must match that ID, even for containers that started in the same second. A private cgroup namespace that hides the leaf or an unrecognised runtime prevents startup in this mode. Qualify runtime visibility before enabling the census. The node UID comes from the TokenReview, which carries it from Kubernetes 1.30. dcctl refuses the census on an older cluster before it changes anything. The immutable companion row commits with the boot. It disappears with the parent and never backfills an old registration. The release column records the deployed image reference, including a per-area override.

PREPARE commits before DRAIN enumerates the registry. Match rows to the live census and require a separate signed HANDOFFS_CLEAR per key, including after a container restart under the same UID. Recheck the set before COMMIT. A later boot cannot win a staged claim because its first UPDATE follows its registration and takes the shared side of the stage lock in the trigger. Post-commit ACK relies on the authorized decision and the continuous stage fence. The v1.18 bridge needs no registration to deliver in SHADOW and independently blocks activation. Before arming, legacy publishers must also have retired.

Count from before the UPDATE through wire exit. An expired SENT row does not prove a buffered publish exited. Only a process that has joined every claimer, its GraphQL and pull requests included, with every barrier clear may remove its own row. A crash after registration, even when idle, can block all tenants. A stop that cannot remove its row retries for as long as the shutdown allows and then exits non-zero. Each such crash leaves one row and nothing removes it by age, because that process could have claimed. Restarting a pod with an unprovable send does not clear its former row. Neither tenant purge nor elapsed time clears it. This does not close the separate purge and token-reuse race.

### Observed clearance (internal only)

In a build that enforces, the `claims_publisher_recovery` task of every user-management replica drives these operations over the owner listener. No purge or ordinary readiness query may initiate clearance. Each step is a signed identify challenge, bound to one container and one deadline, and its answer is bound to that request. Never accept an operator-supplied verdict here. The task sends nothing for a pod that is gone: it logs that the boot keeps blocking until an operator decides (see below).

1. The command owner starts a look against the exact registration in the primary database. It returns a unique look ID. No lock spans remote calls. Each attempt has 30 seconds on the database clock. A missing result, including a crash during the attempt, invalidates the pair.
2. The census must read the registered node and confirm it is reachable and Ready, even when the pod UID is absent. Require a complete pod inventory, unambiguous pod termination, or a restart with a verified different live process key in the current container. Another registration alone cannot identify the live key. Derive the expected ordinals and pod UIDs from the stable dc-nats StatefulSet and its pods. Refuse missing permissions, uncertain membership or unhealthy nodes.
3. Device-management uses the census observer's own system connection. Match every expected ordinal to a distinct server and read its whole CONNZ list for the exact name `command-delivery/<boot ID>`. Pages overlap by connection ID, because a connection that leaves moves the later ones down and an offset alone can step over one. A missing or partial answer blocks clearance. Submit failures too, so a reconnect or an incomplete look resets the pair.
4. Wait at least one minute from the end of the first clean observation before starting the second. Repeat both checks. A change of node UID, broker pod UID or server ID resets the pair, and so does a node lease that was not renewed between the looks. The owner deletes only the locked registration and records both observations and database timestamps together as OBSERVED. A retry after a lost commit response leaves that audit intact.

Every step reads the committed registration under a row lock. A process that lost the answer to its insert adds the same key again and deletes it in one transaction: a review never sees that row, and each side waits for the other. A registration that reads differently from the one on record, for example after a release that describes it differently, restarts the pair. Records of processes that removed their own registration go when the next look starts. A node deleted for good cannot be read, so its boots stay blocked until an operator decides.

The internal observation sources are separate from ordinary readiness.

* UM keeps terminal and deleting pods in the raw inventory. It checks the registered node UID, Ready heartbeat and taints. The heartbeat can stay the same for five minutes, so the look also carries the renewal time of the node's lease in kube-node-lease, which must be fresh and must advance from one look to the next. It requires the exact container termination or a fresh identify answer from an endorsed same-pod successor. A termination counts only if it is later than the start of the registered process, and a successor only if its container started later than that. The times come from one node clock, and Kubernetes drops the fraction of a second, so equal times are refused. ContainerStatusUnknown, and a pod phase other than Running, Succeeded or Failed, never count as termination. If the node clock is set back between two containers, a blocked row can stay blocked. If it is set back by more than the time between that container's end and the new process start, the end can look later than the start and count for the new process, so node clocks must be corrected gradually, not in steps. CD matches that successor to its own registered container and start. Without authenticated runtime confirmation an absent UID stays blocked, even on a Ready node.
* UM brackets the broker scan with a stable StatefulSet, its owned, ready revision, and the ID and start of each server container. A server that restarts inside its pod after its last answer changes those. DM brackets CONNZ with per-server topology reports. Each system response must identify the expected pod UID from the downward API. Leaf connections, gateways, incomplete meshes and external routes block the look. Qualified publishers use the instance Service even on reconnect.
* DM answers an enrolment look with topology only. A clearance look asks for absence as well, and an old or unmarked response cannot establish it.

#### Operator decision

A decision is never automatic, and it is not evidence of clearance. A platform operator with a live sign-in states that the pod or its node was stopped or isolated. User-management accepts the decision only if the pod is gone, its node is gone, or the broker servers changed and the review can therefore never finish. It refuses if the process still answers, or if any server of a stable broker set still has its connection. It checks all of this directly before it signs the decision and calls command-delivery.

The signed decision names the instance, the exact boot and a digest of every tenant incarnation and workload that still has open sends. Command-delivery compares that digest under the registry lock and refuses any difference. It keeps the first signed decision for good, with the operator, reason, incident, checked evidence and database time. The same decision again changes nothing. Another decision for that boot is refused.

An open send can only end as assumed delivered (`OPERATOR_ASSUMED`). It is never sent again, and never recorded as confirmed or as not sent.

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

Run the TestClaimsV20 witnesses with `-tags integration,claimsfixture` and DC_IT_PGHOST=127.0.0.1 on both majors. The claims_journal stage is in migration-diff verify's replay partition. Test all 24 service orders, warm reads, interrupted replay, purge and recreation before cross-area signoff.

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
build supplies no positive production drain proof for these routes, and no
endpoint carries a closure yet. Only protocol tests simulate a tenant with
all exclusions established.

**Command-delivery's two routes have a durable record.**
`control_route_exclusions` holds one row per tenant and route, keyed by
generation and bound to placement group, placement epoch and erasure epoch.
Only a build that can enforce writes or reads it: with enforcement compiled
off, `CloseCommandRoute`, `SettleCommandRoute` and `ReopenCommandRoute` all
refuse with `ErrCommandRouteClosureUnavailable` before touching the table (an
off build must not settle or lift a closure its claims ignore), and a legacy claim issues exactly the statements it did before the record
existed, so a dormant build gains no dependency on the table.
`CloseCommandRoute` writes CLOSING under the route's exclusive advisory lock.
Each legacy claim takes the same lock shared, then reads the row in a later
statement under READ COMMITTED, before its UPDATE. Both waits are bounded
(500ms); a claim that cannot read the record in time fails closed with
`ErrCommandRouteBusy` and takes nothing. So when the closure returns, every
claim that took the route has committed, and every later one is refused with
`ErrCommandRouteExcluded`. `SettleCommandRoute` moves CLOSING to CLOSED only
when no command of the tenant is SENT, and stores a digest of what it
attests. The count is tenant-wide: a broker or HTTP pull delivery that is
SENT holds the settlement too, because the store cannot tell them apart. A
tenant whose commands keep flowing can therefore stay CLOSING, which refuses
the route and proves nothing. Settling needs a moment with nothing SENT:
every command answered, cancelled or reconciled by the stranded-command
pass, and none sent meanwhile. Readiness reports the route excluded only for
a CLOSED row whose digest matches and whose binding is the tenant's current
one. Settling a CLOSED row whose digest no longer matches returns
`ErrCommandRouteEvidenceInvalid`; closing it again restarts it CLOSING at a
new generation, so the refusal holds while it settles again. A purge sweeps the row. A stale row still refuses claims until it is
closed again at a new generation. `ReopenCommandRoute` also takes the owner
lock, after the route lock, and refuses while the tenant has a stage, an
outstanding delivery hold (a returned one is history), a policy other than plain SHADOW, or an identity not released
to SHADOW. So once the stage exists the closure holds through release.
PREPARE compares the record under the owner lock (see "The owner's stored
round"), so a reopen between the readiness scan and the stage refuses the stage. A
previous-release pod does not know the record. The census refuses
activation while one runs, and GRANTS_CLEAR at the stage still requires
every SENT row to settle. A caller may still hold a command it took before
the closure that has since left SENT. Nothing recalls it.

The record fences only `markCommandSent` and `confirmCommandDispatch`. It
does not touch the broker's own claims (sweep, nudge, publish retry, batch
members), HTTP pull and reclaim, MQTT 5 writes from a queue, or reserved
handoff. HTTP_PULL and MQTT5 keep their own exclusion requirements below,
and nothing in this record satisfies them.

**External grant history.** Command-delivery owns the LORAWAN, LWM2M and
SPARKPLUG exclusions. Device-management still describes configured openers
for the administrator. Those counts cannot clear a route. All three require
both command closures above, qualified senders and CLEAN history in the
same readiness snapshot. The writer census still checks every replica.
The broker's per-boot drain is independent.

With enforcement compiled off there is no history read or write. With the
fence enabled, a winning mark by token or confirmation records EXPOSED and advances the
generation in the claim transaction. A direct pull or its reclaim does not:
no adapter receives that command, and HTTP_PULL's own closure and drain
account for it. A terminal response, cancellation or expiry cannot
recall the grant. If the local capture is unknown, any CLEAN evidence for
that token in the store becomes UNKNOWN. Missing history is also UNKNOWN.

`control_external_route_history` uses tenant token, placement group and
epoch, and the completed local erasure epoch from the dispatch capture.
A later signed activation must bind that floor to the user-management
tenant row ID. Before anything may initialize CLEAN, user-management must
guarantee monotonic purge epochs for each token. Only tenant creation with
proof of qualified writers since the first generation may request
`CREATION_CLEAN`. Command Delivery commits CLEAN with both legacy closures
before signing its reply. A migration or a placement move cannot infer CLEAN
from current commands.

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

**LoRaWAN send fence (enforcing build only).** With enforcement compiled
off the outbound connector sends exactly as before. A build that can
enforce prepares the request (including its correlation ID) before it asks
command-delivery to confirm, uses one fresh HTTP/1 connection with no
request replay, and accepts only a confirmation that rotated the dispatch
nonce. A confirmed send that is lost, aborted or left unanswered is never
repeated and stays EXPOSED, and an eligible LoRaWAN history also needs no
conflicting external exposure and no retained reservation outside the
qualified MQTT site. Nothing here can establish CLEAN. Each item below must
close before LORAWAN is reported excluded:

* **Sender after closure (P0).** A sender may pause after its confirmation
  and resume after both command closures. Require continuously qualified
  senders, both command closures and positively established CLEAN history
  pinned through activation (`lpwan` adapter confirmation and send).
* **Unsent or untracked work outlives a terminal command (P0).** Queued,
  untracked or uncertain work survives a terminal command status. Keep it
  EXPOSED until independent server-side drain evidence exists.
* **Native reservations (P0).** Settlement reports HANDED_OFF at queue
  acceptance, not delivery. Keep native reservations disabled until their
  outstanding work takes part in durable eligibility accounting.
* **Placement and identity (P0).** Old placements and reused tenant
  identities can leave external work behind. Bind historical coverage to the
  authoritative incarnation, placement and monotonic purge evidence, which
  is the same condition as the purge-epoch requirement above.
* **Cross-transport rearming (P0).** A confirmed downlink awaiting its ACK
  can become stranded, and a dual-stack device's latest LwM2M event then
  permits parking and a fresh wake dispatch, because external exposure takes
  no part in the outstanding-reservation predicate. Keep the original
  transport and the unresolved physical delivery through recovery.
* **Closure can strand unsent work (P1).** Closing the route returns an error
  to the connector's confirmation, which leaves the message unacknowledged and
  the command SENT, and a command with no expiry can then block settlement
  indefinitely. Tell a definitive closure from an uncertain confirmation and
  retire work known to be unsent.
* **ACK recovery gap (P1).** A crash after the network server accepts a
  downlink and before the pending record is inserted leaves nothing to
  correlate, and the ACK feed drops the second unmatched delivery. The
  restart test starts after a successful insert.
* **Network-server retries (P1).** The network server may retry, expire or
  cancel independently of the connector. Qualify those semantics before any
  drain evidence is accepted.

### LwM2M and Sparkplug: enablement blockers

The LwM2M and Sparkplug adapters carry their route fences, compiled off. With
enforcement off they behave as before. These conditions hold the routes
closed to enforcement, and each needs its own qualification first.

| Priority | Route and adversarial schedule | Required activation condition |
| --- | --- | --- |
| P0 | **Both: outstanding grant.** Pause after the last successful confirmation or mark, expire the row, settle the closure, resume the sender. The old grant remains usable. | Require both closures, continuously qualified senders and a positively established CLEAN history pinned through activation. Exposure recording has no production CLEAN initializer yet. |
| P0 | **LwM2M: unknown outcome and takeover.** A physical write succeeds but its response is lost, the stranded pass parks it, and another leader wins a fresh grant on an open route. NON stops local retransmission, not this second actuation. | Distinguish a definitive no-send from possible exposure, durably. Never re-arm an indeterminate physical operation automatically. |
| P0 | **Sparkplug: live, BIRTH and operator rebirth.** Production has no reservation client when enforcement is on, and command-delivery rejects adapter reservations at reserve and begin. | Qualify tenant-aware legacy SHADOW delivery through command-delivery's two fenced claims, keeping denial for excluded tenants. Prove startup and peer delivery in an enforcing build. |
| P0 | **Sparkplug: automatic rebirth.** A missed BIRTH, a sequence gap or an unknown alias loses telemetry. A reconnect loses command addressing, a failed registration cannot recover, and a missed death can leave a node falsely online. Gap detection leaves `rebirthPending` set after a refusal, so a duplicate NBIRTH can reset state. | Grant one authenticated, short-lived, closure-serialized repair NCMD per tenant, incarnation, source, boot, group and node, bound to the exact `Node Control/Rebirth=true` payload at QoS 0 without retain. Account for exposure, reject replay and restore the pending state on a definitive refusal. |
| P0 | **LwM2M: blockwise.** The session-wide switch breaks large Block2 reads and Observe notifications, can leave Block1 registrations incomplete, and removes segmentation for writes and executes up to 8 KiB. | Keep registration and telemetry reassembly. Isolate command exchanges and authorize each outbound block or continuation, bound to the same session, request, block number and payload. Reject unsupported sizes before sending. |
| P1 | **LwM2M: sleeping wake and multi-GET.** A closure after the mark or between GETs correctly stops the next operation. A lost confirmation or a session change after rotation can strand an unsent command, and later commands can overtake it. | Restore known-unsent claims using the latest confirmed nonce, keep ordering, and reconcile ambiguous confirmations without replaying an uncertain operation. |
| P1 | **LwM2M: old nonce, restart and standby.** Stale and echoed nonces are rejected and a replacement must claim again. A former leader paused after its final confirmation still passes its local connection check. Registration harvest issues its own GETs and retries. | Qualify overlapping leaders and retired sessions. Classify automatic harvest as permitted telemetry, or fence its GETs separately. |
| P1 | **Sparkplug: old nonce, unknown publish and recovery.** KV restoration settles without resending and a refused begin blocks publication. The legacy claimer accepts a non-empty echoed nonce, and takeover tests stop the original leader first. | Require fresh nonce rotation and qualify a simultaneous predecessor and replacement, an indeterminate publication, session replacement and closure after the grant, against the real command-delivery service. |

**Device-management's routes have a durable record.**
`control_route_exclusions` holds one row per tenant and route, keyed by
generation and bound to placement group, placement epoch and erasure epoch.
Only a build that can enforce writes or reads it: with enforcement compiled
off, `CloseDeviceRoute`, `SettleDeviceRoute` and `ReopenDeviceRoute` all
refuse with `ErrDeviceRouteClosureUnavailable` before touching the table,
and every write below issues exactly the statements it did before the record
existed. This build can close three routes, those whose every opener passes
a fence here: HTTP_PULL (a device type created or moved onto the channel),
DESIRED_CONFIGURATION (every delivery, its fence held through the
publish) and MQTT5 (every answer `DownlinkMode` gives a listener). `CloseDeviceRoute` writes CLOSING under the route's exclusive
advisory lock. Every such write takes the same lock shared, then reads the
row in a later statement under READ COMMITTED; both waits are bounded to
500ms (`ErrDeviceRouteBusy` past that, with nothing written). A delivery's
transaction runs on a context its caller cannot cancel, with a deadline a
margin past the publish's own, because the broker writer ignores the
caller's cancellation and would otherwise publish after the fence was
released. No device-management write saves a parent it read before the
write as an association: a device, claim or credential (whose device was
read with its type), and an area, asset, customer, definition or
provisioning profile, all write the parent's id alone, so a type deleted
meanwhile cannot return past the fence. A provisioning profile's type, a
device type's profile, and a command, metric or detection-rule definition's
profile, have no foreign key. So the write holds the parent FOR SHARE from a
recheck by id to its commit (a device type re-point instead locks the old and
the new profile FOR NO KEY UPDATE in the review guard, which refuses a new
profile that is gone and skips only an old one that is, so a type left naming
a deleted profile can still be cleared or re-pointed. Gone means not a live
profile of the type's tenant. The review trigger looks a profile up by id
alone, so where a soft-deleted or another tenant's row is still stored, the
guard takes that row FOR SHARE (not FOR NO KEY UPDATE) in the same id order and, if it carries a protection
policy, journals the change as a break-glass with a fixed reason. The update also requires
the type to still name the profile it read, so a re-point that lost a race to
another re-point is refused with `ErrDeviceTypeProfileMoved` rather than have
the review trigger lock, after the type, a profile the guard never ordered;
a device re-type likewise holds its old type FOR SHARE after the guard's
profile and updates only from that type, refusing with `ErrDeviceTypeMoved`
if the type or the device moved, or if the source was deleted once it had, so
every one of these takes profile, then type, then device),
and only a write that actually moves the row
assigns the column: an update that restates the parent it already has writes
nothing there, since the id it read may be one the row has since been moved
off and that has since been deleted. `DeleteDeviceType` takes the type, and
`DeleteDeviceProfile` the profile, FOR NO KEY UPDATE, and only then counts
(types and profiles) or deletes (definitions) what names it. Whichever comes
second either refuses, finds the parent gone, or removes the row with it.
A tenant purge takes rows in the order of its own plan: every device first,
command and rule definitions and automation reviews before profiles,
provisioning profiles and trust anchors before types. So a write never waits
for one of those while it holds the parent. A definition, provisioning
profile or review create writes its row first and takes the parent last. A
device re-type and a definition reparent take their existing row NOWAIT under
the parent, and refuse with a retryable stale-write error, having written
nothing, if another transaction holds it. A type re-point, the repair of a
dangling profile included, takes the devices it stamps the same way: all of
them NOWAIT in id order, under the type, and it stamps exactly those. A device type create keeps the
profile first, which is the purge's order too.
Neither lock conflicts with a foreign-key check's KEY SHARE, so no insert of
either release waits on a delete's lock while holding something the delete
needs. PostgreSQL grants a new FOR SHARE past a waiting FOR NO KEY UPDATE, so
`DeleteDeviceProfile` bounds its wait (statement_timeout, 5s) and returns
`ErrDeviceProfileBusy`, having deleted nothing, rather than wait for
overlapping writers without end. An automation review is inserted in a READ
COMMITTED transaction that then takes its profile FOR SHARE and, under that
lock, checks that the baseline activation it was computed from is still
stored. The baseline's contents are not read or compared again. A profile
deleted meanwhile, or deleted and written back by a v1.18 pod without its
activations, rolls the review back. A review a v1.18 pod wrote after that delete
names a profile no listing resolves and cannot be consumed; the query below
does not look for it.

A claim has no foreign key to its device and takes no lock on it here, so a
redemption racing a device delete can still write an ownership edge for the
deleted device. Ordering claim opening and redemption against the device is
the unit-admission change (#4571), which locks the device before the claim
write; this contract does not rely on claims until it lands. The deleted-parent
test deletes the device from a separate session with a bounded lock wait. When
the write holds the device (claims and credentials, once that change locks
them), the test lets the write finish, judges it as a write on a live device,
deletes the device through `DeleteDevice`, and requires its credentials and
relationship edges to have gone with it.

That guarantee needs both sides on this release. A v1.18 provisioning-profile
or definition write, and a v1.18 type create, take no lock on the parent. A
v1.18 type re-point does lock the old profile it read and the new one, but
does not check that the type still names the old one. A v1.18 type delete
counts before it locks. So while v1.18 pods run, either pairing can still
leave a row naming a deleted parent, and a stale v1.18 re-point can still
deadlock: it holds the type when its trigger asks for the type's actual old
profile, which a writer of this release may hold while it waits for the type.
PostgreSQL ends that cycle with 40P01 for one of the two, not always the
v1.18 one. The victim's transaction writes nothing. The survivor commits,
which can be the stale assignment. A v1.18 type update that only restates the
profile it read takes part in the same cycle: v1.18 assigns the column anyway
and skips its own guard, so if the type was re-pointed since, its trigger asks
for the actual old profile while it holds the type. The cycle can also close
between two writers of this release when a v1.18 definition create writes a
deleted profile back: a repair that found the profile gone holds the type and
its trigger waits for the restored row, while a re-type of one of the type's
devices holds that row and waits for the type. This is an accepted limit of the
overlap. PostgreSQL aborts one of the two, and a device type update or device
update of this release that is the victim returns the retryable `STALE_WRITE`,
having written nothing. This says nothing of other cycles. After the last v1.18 pod is gone, run this query on every
database that holds the device-management schema. It is read-only, takes no
row locks, and its lock and statement timeouts make it give up rather than
wait behind DDL, so it is safe on a live instance. It lists every row naming
a parent missing or soft-deleted in its own tenant, and should return nothing:

```sql
BEGIN READ ONLY;
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '60s';
SELECT 'provisioning_profiles' AS tbl, c.tenant_id, c.token
  FROM "device-management".provisioning_profiles c
  LEFT JOIN "device-management".device_types p
    ON p.id = c.device_type_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
  WHERE c.deleted_at IS NULL AND p.id IS NULL
UNION ALL
SELECT 'device_types', c.tenant_id, c.token
  FROM "device-management".device_types c
  LEFT JOIN "device-management".device_profiles p
    ON p.id = c.profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
  WHERE c.deleted_at IS NULL AND c.profile_id IS NOT NULL AND p.id IS NULL
UNION ALL
SELECT 'command_definitions', c.tenant_id, c.token
  FROM "device-management".command_definitions c
  LEFT JOIN "device-management".device_profiles p
    ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
  WHERE c.deleted_at IS NULL AND p.id IS NULL
UNION ALL
SELECT 'metric_definitions', c.tenant_id, c.token
  FROM "device-management".metric_definitions c
  LEFT JOIN "device-management".device_profiles p
    ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
  WHERE c.deleted_at IS NULL AND p.id IS NULL
UNION ALL
SELECT 'detection_rules', c.tenant_id, c.token
  FROM "device-management".detection_rules c
  LEFT JOIN "device-management".device_profiles p
    ON p.id = c.device_profile_id AND p.tenant_id = c.tenant_id AND p.deleted_at IS NULL
  WHERE c.deleted_at IS NULL AND p.id IS NULL;
COMMIT;
```

A provisioning profile it names is repaired by moving it to an existing type
or deleting it; a device type by pointing it at an existing profile or
clearing its profile (the guard passes over an old profile that is gone,
soft-deleted or another tenant's for exactly this); a definition by deleting it. The query cannot detect a
parent that a v1.18 write re-inserted after its delete (the association
upsert this release removes): that parent exists again, so nothing dangles,
and it is repaired by deleting it again. It does not cover claims. Activation
relies on none of these until the rollout is complete.
`SettleDeviceRoute` requires that no device type of the tenant is on
HTTP_PULL, and stores a digest on CLOSED; settling a CLOSED row counts
again, so it agrees with readiness when a type came back. DESIRED_CONFIGURATION has nothing
to count, because the closure waited for every delivery in flight and a
stored revision is only sent through the fence. A document already handed
to the broker may still arrive. Readiness reports a route excluded only for
a CLOSED row whose digest matches and whose binding is current, and for
HTTP_PULL only while its own read finds no such type, so a type written by a
previous-release pod after settlement shows as a blocker again. Settling a
CLOSED row whose digest no longer matches returns
`ErrDeviceRouteEvidenceInvalid`; closing it again restarts it CLOSING at a
new generation. A purge sweeps the row; a stale row still refuses until it
is closed again at a new generation. `ReopenDeviceRoute` takes the owner
lock after the route lock and refuses while the tenant has a stage, an
outstanding delivery hold (a returned one is history), a policy other than
plain SHADOW, or an identity not released to SHADOW. PREPARE compares
the record under the owner lock, so a reopen between readiness and the stage
refuses the stage.

The other device routes cannot be closed by this build, and
`CloseDeviceRoute` refuses them with `ErrDeviceRouteNotClosable`; readiness
names what opens them and never reports them excluded, a record for one
included. OTA keeps its evidence in update-management. LWM2M and SPARKPLUG commands are admitted against the active
published profile version, not the draft definitions, and a device whose
published vocabulary is empty accepts any command key, an `lwm2m.` or
`sparkplug.` one included: no count of definitions shows either route shut.
A LORAWAN downlink goes out through a connector outbound-connectors
publishes, keyed by the source a device already reported through, so
deleting the inbound integration leaves it. Each needs a fence at its own
send boundary before it can be closed.

HTTP_PULL needs both device-management's device type exclusion and
command-delivery's claim fence. A poll may already have passed the channel
check. The served `pullCommands` mutation checks only `command:claim`.
With route enforcement enabled, command-delivery takes the shared route
lock for each page, then again for each conditional claim or reclaim.
The winning UPDATE repeats selection under that lock. It rejects a changed
closure generation, placement or completed purge epoch. The lock is never
held over the response. The companion table `control_http_pull_exclusions`
has the same close, settle and reopen protocol as the two routes above.

Command-delivery reports OPEN, CLOSING with the sum of attempts on SENT and
PARKED pull commands, or CLOSED. A stale binding or bad digest gives UNKNOWN.
The state alone is diagnostic: device-management's exclusion is the other half.

Terminal status cannot recall an earlier response, so CLOSED does not try to.
A device may act on a command only after its acknowledgement is accepted, and
`withPullAck` refuses every one from CLOSED on, under the route's shared lock. A
copy that arrives late, from a stopped replica or a proxy, is therefore never
acted on. No clock takes part. A device whose acknowledgement was accepted before
CLOSED may still act later, as an MQTT device that holds its command may. A
ONEWAY command recorded as done by such an acknowledgement becomes FAILED with
outcome UNKNOWN if the device asks again. Firmware that acts without reading the
answer is outside this proof, and so is a v1.18 command-delivery pod, which
answers without the lock. A v1.18 writer can still
claim and reclaim during closure without recording exposure. Writer
admission and a continuous qualified census must exclude such writers,
and a period of unqualified grants cannot establish clean history.

When the fence is enabled, a later claim error returns earlier winners
even without a backlog scan. With enforcement off, a pull without a scan
still discards a partial answer on error and the committed attempts stand.

A stale binding or a digest that does not match gives UNKNOWN. An attempt
count that is not positive on a SENT pull command is an error, never zero:
settlement refuses it, the readiness scan fails, and the route cannot reach
CLOSED. One thing this closure does not cover, owed before the route can be
reported excluded:

* **Reserved pulls skip the selection comparison.** The draft reservation
  path takes the route lock for its claim, but its request carries no
  closure generation, so it does not compare the generation the page was
  selected under. Qualify that site, or carry the generation in the
  request, before the reserved pull is enabled.

DESIRED_CONFIGURATION's settlement proves the fence covered every delivery,
not that each delivery left this process. A publish that times out returns
while the broker connection may still hold the document in its reconnect
buffer, to be sent when the connection comes back, after the route settled.
Before enforcement, a delivery whose handoff is not acknowledged keeps the
route from settling (or the publish moves to a path that confirms it, or
drops the buffered message on timeout); until then a settled
DESIRED_CONFIGURATION is not relied on.

LORAWAN covers every type of inbound integration, because a webhook
`lorawan_downlink` connector may name any of them. The edge agent's command
inbox is a reviewed exemption: the cloud does not route commands to devices
behind a gateway. It needs a route of its own before it does.

Check exclusions at request, commit and takeover, including acknowledgement
and release. Enforcing owners refuse legacy claims and excluded handoffs
even if the route is configured later. A route the coordinator does not
recognize, or one reported by the wrong owner, blocks as `ROUTE_UNRECOGNIZED`.

Before COMMIT, lost exclusion stops ENFORCE. A queued return waits for
exclusion to be proved again or for a signed ABORT and both readbacks.
After COMMIT, loss of exclusion or writer participation fences the tenant
even if ENFORCE already completed. A route that opened and closed again reads
excluded, so user-management also compares both owners' parts with the frozen
manifest. A new admission generation counts only until the activation completes:
it moves with the writer floor and opens no route. Only the committed operation can finish
under [both durable delivery holds](DELIVERY_HOLD.md), with qualified
writers and its original proof and RELEASE. A queued SHADOW return then
runs under the same placement fence. Both SHADOW releases and both verified
lifts are required to clear it.

Only an answer can show such a loss. While a user-management replica hears from
neither owner, it records nothing and tries again: it may be the one that is cut
off. Its releases are not renewed meanwhile, so they expire. A replica that is
only busy still answers the capability probe, so that is a retry too.

A writer that stays silent while others answer may be a pod that is starting. Its
silence is a loss only when the same pod was silent in two reviews of that tenant
at least five minutes apart, with no answer and no other pod in its place between
them. A renewed release is such an answer. An area that lists no pod counts in the same way. The times are in memory,
so a restart of user-management only delays the record. A writer that answers with
its guard off, an old release and an unqualified pod are recorded at once.

The MQTT 5 listener asks device-management for the tenant's mode before it
writes a downlink. It may use one answer for `MQTT5DownlinkPolicyLease`.
A staged tenant gets no SHADOW answer, and a socket write ends with the
answer or the grant, whichever ends first. So clearing evidence for MQTT5 has
to wait that long after STAGED.

The MQTT5 route record closes the same gap before the stage. `DownlinkMode`
takes the route's fence before it reads the policy, so a tenant whose route
is closing or closed gets no answer at all, and its listeners close the
session at the next downlink that needs a fresh answer. An answer it did give
was read under the shared lock, before the closure's exclusive lock and so
before `ClosingAt`. The listener starts the lease on its own monotonic clock
before it sends the question, keeps that expiry for every downlink it
authorizes from the cached answer (a packet dequeued behind a PUBACK
included), and caps each socket write at it. The Preview's JetStream queues
carry uplinks only. `SettleDeviceRoute` therefore refuses MQTT5 with
`RouteLeaseDrainingError` until `ClosingAt` plus `MQTT5DownlinkPolicyLease`
plus `MQTT5DoorClockSkew`, and readiness counts no devices for a CLOSED MQTT5
route. A CLOSED record is judged by its own two times and not by the clock, by
a repeated settle and by readiness alike: one whose `ClosedAt` is short of that
wait is no evidence, and one that waited stays closed if the clock moves back.

A CONNECT is fenced at both ends in a build that can enforce. Device-management
takes the same route fence before it grants a session (`CheckMQTT5Session`).
A grant it issued just before the closure can still be waiting in the listener,
or come from a pod that does not fence, so the listener needs its own current
SHADOW answer after authorization: it checks that answer again under the lock
that registers the session, and no successful CONNACK is written past it. A
session therefore opens only while an answer given before `ClosingAt` holds,
which is inside the wait that settling already takes. Sessions opened before
the closure stay connected until their next downlink or their grant's expiry;
they get no downlink, but nothing here ends or counts them. Ending them, and a
signed report from every listener that none is left, is owed before enforcement.

Three things this record cannot see, all owed before enforcement:

* **The bound is conditional on the database clock.** Settling compares two readings of the PostgreSQL wall clock, while the lease runs on the listener's monotonic clock. A constant offset between them cancels out, but a forward step of the database clock during the wait, or a rate difference beyond the allowance, satisfies `ClosingAt` plus the wait while a listener can still write. `MQTT5DoorClockSkew` bounds request deadlines between listener and responder; it says nothing about elapsed time. Before CLOSED counts as proof, either demonstrate the bound for the deployment (a database clock that is slewed, never stepped, and checked) or replace it with listener drain acknowledgements bound to the closure's generation.
* A listener that does not recheck writes downlinks without asking: one from v1.18, or one from a build with enforcement compiled off. The closure proves a drain only once every listener replica is one that rechecks, which needs listener admission like the writer admission below.
* A device-management pod that does not fence answers the question without reading the record. A v1.18 pod does not answer it (it drops the question); a v2.0 pod from a build that cannot enforce answers SHADOW. Writer admission must cover the answering pods too.

### MQTT 5 listener reports

`MQTT5Challenge` names one closed tenant (instance, tenant, user-management's row ID, closure generation,
placement and erasure coordinates, digest) and one listener boot (its session-control member and process
public key), with a nonce and a deadline of at most ten seconds. A listener opens it only with the
instance's activation issuer key, drains the tenant with its local fence, asks one policy question through
the deployed policy door once drained, and signs an `MQTT5Report` over the digest of the exact challenge.
`Drained` is false while the SHADOW lease the seal waits out has not elapsed or any local work remains.
`PolicyAnswered` is false when the policy door did not answer, which is how a broker that lacks the
listener's policy grant shows even though CONNECT health answers. A listener that cannot drain (a build
with enforcement compiled off), a challenge for another boot or instance, and any failure give no report.
A v1.18 listener never answers. Silence is the blocker.

user-management's `Census.CollectMQTT5Drain` is the preflight collector. Each attempt resolves the closure and
the complete qualified roster (retiring listeners included) from an inventory independent of the answers,
challenges every boot, then resolves both again and requires them identical. It accepts only when each boot's
report verifies under its inventoried key and says `Drained` and `PolicyAnswered`, before the earliest expiry
(ten seconds overall, three per listener). `ReadinessBlockers` keeps the `MQTT5_EXCLUSION_UNPROVEN` blocker
for any tenant without a current observation for its own row ID (`ForIncarnation`). `RouteBlockers` does not
apply it, so a committed round never reads an old preflight as a lost exclusion. No transport to a listener
is wired, so an instance that runs one stays blocked; a v1.18 listener, an empty roster without the proof
below, an incomplete roster, a stale lease and a failed policy probe each leave the blocker.

An empty roster is accepted only with the inventory's positive no-listener proof (`MQTT5Absence`), which must
hold on both reads and expires with the drain lifetime. It is derived anew from the namespace's pods and the
qualified manifest: a manifest and a device-management pod must be present, no non-terminal pod may be
listener-named or carry a listener variable or Secret, and device-management's policy door (without which no
listener can open a session) must not be switched on or sourced from anything unreadable. The broker's own
login configuration is the better fact but user-management cannot read it; a hand-provisioned login with
the door enabled outside the pod spec stays uncovered.

`WithMQTT5Absence` supplies that inventory to every scan of an enforcing build. The closure is the
LEASE_CLOSED part of the same scan, with its admission generation, for the tenant row that holds the token.
The absence and the row are read twice; device-management rereads the closure under its lock before it signs.
When the proof fails, the `MQTT5_EXCLUSION_UNPROVEN` blocker carries the reason, for example that a listener
may be deployed. The census must be enabled with the release catalogue, or the absence cannot be proven.

The listener answers through `AnswerMQTT5Drain`; no transport carries a challenge to it yet, so nothing
asks. The seal outlives the observation: a sealed tenant stays refused by that boot until it restarts.

Two known limits:

* The mode question has a versioned subject of its own (`messaging.MQTT5PolicySubject`) and its own responder slots (eight per device-management replica, shared by both door generations). A CONNECT door drops a request with a non-empty `policyTenant`, and the policy route drops one without. A v1.18 device-management pod subscribes only to the CONNECT and health doors, so during a rolling upgrade a question reaches only a current pod, and a CONNECT burst cannot take its slots. The retained shared `dc_service` login is denied the subject both ways once the Preview is activated; before that no login is granted the subject, so it has no one to ask or overhear, and a Preview-off render names no MQTT 5 subject. While the route is dormant, a broker that will not confirm it is logged and leaves the CONNECT doors up; a build that can enforce refuses to start the Preview without it.
* Before a listener that can enforce is enabled, the broker must carry both effective grants and a policy round trip must succeed. Rolling device-management first is not enough. The Preview render extends device-management's APP grant with the subscription, but the listener brings its own APP login, whose publish grant (`natsauth.MQTT5FrontendPermissions`) is provisioned separately, and `--skip-infrastructure` leaves the broker on its existing configuration. The listener's readiness probes the CONNECT health route only, so it can report ready while every question fails, and then it closes each session at its next downlink that needs a fresh answer. Enforcement needs a readiness check that asks the policy route, the size of the policy slots measured under a fleet's worth of tenants (a failed answer is not cached, so failures are re-asked at every downlink), and the drops it counts as `policy-busy` and `policy-late` watched.
* Route evidence is one scan. It carries no stage, epoch or expiry, and a route can change between the scan and COMMIT, ACK or release. Clearing evidence has to be a fenced receipt from the owner, bound to the stage and held through release.

Review new call sites in `TestEveryActuationPathConsultsControlClaims` and
new reservation sites in `TestCommandHandoffSiteInventory`.

Also before enforcement is switched on:

* Design and build clearing evidence for every command route above. Nothing in this build can clear one, so every activation stops at readiness. Each route needs proof that earlier sends have drained and that it cannot reopen.
* Prove DESIRED_CONFIGURATION's handoff. A publish that timed out may still sit in the broker connection's reconnect buffer (see Command routes); settlement must wait for an acknowledged handoff, or the buffered message must be dropped on timeout, before a settled closure is relied on.
* Implement and qualify both owner transactions above, including recovery from an earlier PREPARE and rejection of delayed writes. Require the coordinator checks in the [owner transport table](#owner-transport-enablement-blockers) before allowing an abort.
* Guarantee that every device-management and command-delivery writer takes the stage interlock on policy refresh, through a rolling upgrade and for as long as stages or tombstones remain. A pod from the previous release refreshes without it, so arming needs writer admission gated on the protocol, not a point-in-time probe. The interlock for that is installed in both stores (`dc_admit_control_writer`). Each owner raises its floor at startup, only as the login dcctl gave the area while every older pod was stopped, so an older pod has no login that can write. A later raise must name a protocol the previous release already speaks (`WriterFloorProtocol`), because its pods still serve during a rolling upgrade. The raise is one transaction that first takes ACCESS EXCLUSIVE on `control_writer_admission` with a short `lock_timeout`, and retry: a backup or tenant purge that has used the table holds the lock back, and above floor 0 every writer queues behind the raise meanwhile. The first raise also locks every guarded table without waiting, and fails while one is being written: retry it, or lock the tables beforehand in the same transaction with a short `lock_timeout`. The database refuses a raise without the floor lock, and a raise before every table has its guard. It only counts the enabled guards, so the raise tool must also run the full catalog check in the same transaction: a guard whose condition is always false is counted. A snapshot taken before the raise, imported or older than the interlock included, is refused afterwards. It must hold before an owner accepts PREPARE, because an ABORT cannot restore a projection that a writer ignoring the stage moved. Until then, an owner commits a SHADOW return that such a pod already copied into the projection at exactly the staged revision, so the return does not stall. Any other projection ahead of the stage still refuses COMMIT.
* Give an open operation a way to end without a COMMIT. A v1.18 user-management pod could change policy before the database guard was installed. Every later step then refuses (`POLICY_CHANGED`), so nothing commits, but the operation stays open and a queued return waits behind it. user-management must not close it alone: an owner that staged it refuses every later epoch until it releases that stage, and today only a COMMIT leads to a release. User-management decides and signs that ABORT in this build, and both owners apply it to a PREPARED stage and return a signed ABORTED readback. It stays unreachable until the coordinator has production owner adapters.
* **Publisher clearance blocker: broker generations before the first look.** The two looks show that a dead publisher has no connection to the servers running now. They do not show which servers ran while it was alive. If a broker pod was replaced before the first look, a message that the publisher handed to the old server has no evidence here. Record the broker's StatefulSet, pod and server identities when a publisher registers, and require either the same servers at clearance or proof that the old one ended and its streams were taken over. Nothing in this build clears a row in production, so no row can be lost to this yet.
* Keep the census unavailable in dcctl until all enablement blockers close. Qualify node clock steps, runtime ID visibility, observer credential removal and broker continuity on the deployment targets. Only the dedicated observer may request route, gateway and leaf reports.
* Clear the rows of crashed publishers with a check at the broker. GRANTS_CLEAR carries every boot ID in one signed request, and about 970 of them exceed the 64 KiB evidence limit. Send a digest of the set, or clear old rows first.
* Run the published v1.18 command-delivery image against the migrated schema, beside a v2.0 pod, for an unprotected tenant: direct and batch insert, claim, settlement, cancel and expiry. The 2C tests use this build's own calls in their place.
* Run a direct insert whose token equals one a batch derives, while an activation step waits. Either the calls succeed or one caller gets the retryable contention error, and nothing is half-written. 2C pins the error and the rollback with an injected 40P01, not with that race.

## OTA issuer fence: storage in place, enablement blockers

update-management ships the issuer fence storage (registry, fences, receipts, work tickets) with
enforcement compiled off. Only the direct assignment path calls it: its write transaction asks for
admission and its publication after commit takes a reservation. With enforcement off both return
before any statement or lock, and trace tests pin the statements of a direct assignment, a rollout
step and a cancel. A startup test pins that startup writes no issuer row. These items must close
before enforcement is switched on. None of them can occur while it is off.

| Blocker | What goes wrong | Needed |
| --- | --- | --- |
| Purge and reuse erase proof of live work | A purge deletes the fence, receipts and tickets of a tenant. A holder that took a ticket before the purge can still mint, publish or stream after the tenant is reused, while the reused tenant reaches QUIESCED with zero tickets. After a backward clock step a later purge can carry a lower wall-clock epoch than an earlier one, and the completed-floor lookup then picks the older, higher epoch. | A non-reusable incarnation supplied by the owner protocol, and external work joined or revoked before a purge forgets it. |
| Restart loses the monotonic witness | The drain wait needs the process-local monotonic clock as well as the database clock. A restart of the witness holder loses it, and a fresh observation starts a full wait. The monotonic part cannot be serialized (a stored `time.Time` falls back to wall time). The ten-second allowance also assumes bounded minting and redemption clocks. | Qualify takeover and restart with a real clock step, and bound the allowance. |
| 6d2 and 6d3 (admission and tickets) | The existing tables carry basic admission and tickets. Receipts and rollout effects are not yet guarded in their own write transactions. Their publication carries no pinned scope, so with enforcement on it is refused and the assignment stays committed; sync publication refuses the same way, and nothing can repair that delivery. Cancel publication, grant and mint delivery have no reservation. Downloads need admission before headers (HEAD and Range included) and cancellation and join until the stream ends. A work row has no durable placement epoch, no recoverable effect identity or outcome, and `finish` is not idempotent after a lost reply. | A guard in every effect transaction, a fresh reservation for each post-commit effect, and additional storage (or a proven external source) for recovery. |
| 7d (owner protocol) | There is no authenticated boot enrolment or retirement, no complete shard and legacy coverage, no signed decision and readback evidence, and no active-fence record that lets an authorized ABORT or SHADOW return preserve history. The binding rejects a different operation, admission counts every historical fence row, a replacement after COMMITTED blocks RELEASE and readback while `close` refuses to refresh it, and the owner protocol has no OTA boot, floor or required phase receipt. | Durable enrolment and retirement, signed evidence, and an active-fence record. |
