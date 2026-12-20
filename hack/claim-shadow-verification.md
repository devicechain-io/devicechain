<!-- Copyright The DeviceChain Authors -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Claim enforcement verification

## Harborpulse East Quay

Run the following command from the candidate worktree with kind, Docker,
kubectl, jq, ko, and the Go toolchain available.

```bash
DC_HPRIG_CONTROLS=claim-stage-missing,intent-plan-posted,intent-group-off-by-one-zone,intent-manual-edit-skipped,intent-shadow-report-wrong bash hack/harborpulse-rig.sh all
```

Use the rig's isolated kind context. It builds the candidate images from the
worktree when `DC_HPRIG_VERSION` is unset. The clean run must pass
`east-quay-hold`, `intent-shadow-observes`, and `intent-no-effect` along with
the existing day checks. The hold run queues an HTTP pull batch before the
holds, waits for the new dispatch verdict before starting the sim, and rehearses
the night dim, a pump REACT command, the queued pull, and a real bulk write. The
verifier joins decisions to the winning effect IDs and checks
`WOULD_REFUSE / CONTROL_HOLD` with `SHADOW / CONTINUE`. The pre-hold enqueue
must retain its original `ADMITTED` decision. The intent check counts all bulk
posts and lines except the one identified operator rehearsal, which the hold
check accounts for independently.

The planted missing dispatch record must fail only `east-quay-hold`. The
intent fixture's real bulk create must fail only `intent-no-effect`. The three
other intent controls must each fail only `intent-shadow-observes`.

## Command-delivery hot path

The draft PR's VM run measured evidence overhead of +0.653 ms at single
serial p99, +1.481 ms at batch-1000 p50, +0.310 ms at nonce rotation p99, and
+0.257 ms at two-caller p99. MarkSent and batch-100 met the +0.2 ms budget.
The Go gate can run unit tests. The latency harness also needs two Go test
binaries and PostgreSQL, so the changes below are compared by application
SQL statement count. These counts exclude transaction control, tenant fence
callbacks and the asynchronous journal worker.

| Successful path | Draft PR | Candidate |
| --- | ---: | ---: |
| Single enqueue (serial or per concurrent caller) | 3 | 3 |
| Batch enqueue, 100 commands | 5 | 5 |
| Batch enqueue, 1,000 commands | 6 | 6 |
| MarkSent | 1 | 1 |
| ConfirmDispatch (nonce rotation) | 2 | 1 |

Single enqueue does a replay read, a ceiling count and an insert. Batch
enqueue adds an advisory lock and a batch insert, then writes commands in
chunks of 500. The rotation UPDATE already checks for a cancelled batch, so
the separate cancellation write now runs only after a lost rotation. Warm
never-held enqueues carry one shared proof and journal decision per request,
eliminating three per-device maps on the ordinary cache-hit path. Every
cached command still validates the proof before stamping its evidence.

## v1.11 to v1.13 rolling drill

The old command-delivery write in step 4 is `createCommandBatch`. Its v1.11
replay probe (`liveBatchByToken`) issues `SELECT *` against
`"command-delivery".command_batches` before the INSERT. Migration
`20270112161203` appends the nullable `control_firing_evidence` column to that
table. This changes the row descriptor of the prepared replay probe. A v1.11
connection that prepared the probe before the migration can return SQLSTATE
`0A000` on its first execution after the DDL. Retrying the batch with the same
token succeeded in the drill. Fresh connections prepare against the expanded
schema.

The append-only migration chain retains this migration. A later migration or
compatibility view cannot prevent an older connection from seeing the expanded
row descriptor as soon as this migration runs, and the v1.11 binary already
has the wildcard query and its prepared statements. During the overlap, retry
an affected batch with its original token or send it to a candidate replica.
To judge the failure specifically, warm the old pod's batch replay probe
before step 3 and exercise the same mutation on that pod in step 4.

1. Provision a separate old-version instance and use a separate rig state
   directory and context. Record the exact old DM and CD pod images and
   digests. Seed an East Quay tenant, a disposable purge tenant, a live
   device with a declared SHARED key, a posted bulk line, a successful command,
   and a one-device command batch queued for an HTTP_PULL device. Keep the
   pull device idle.
   Save the row IDs and desired revision. Both tenants must exist before the
   upgrade.
   The isolated old cluster can be provisioned with
   `DC_HPRIG_STATE="$PWD/.claim-roll" DC_HPRIG_CLUSTER=dc-claim-roll DC_HPRIG_INSTANCE=claim-roll DC_HPRIG_VERSION=v1.11.0 bash hack/harborpulse-rig.sh up`.
2. While v1.11 is still serving, retain one running v1.11 replica each of
   `device-management` and `command-delivery` as temporary deployments
   `dm-v111-drill` and `cd-v111-drill` in the same instance namespace. Copy their
   pod templates, images, service accounts, and environment from the running
   deployments. Use unique selector labels on the copies. Verify both clones
   are ready and use the same tenant stores. Use pod-specific port forwards
   to pin test traffic to the old or new replica.

   ```bash
   rig_config="$PWD/.claim-roll/kubeconfig"
   if command -v cygpath >/dev/null; then rig_config="$(cygpath -m "$rig_config")"; fi
   export KUBECONFIG="$rig_config"
   instance=claim-roll
   context=kind-dc-claim-roll
   k() { kubectl --context "$context" -n "dci-$instance" "$@"; }
   for pair in device-management:dm-v111-drill command-delivery:cd-v111-drill; do
     area=${pair%:*}
     clone=${pair#*:}
     k get deployment "$area" -o json |
       jq --arg name "$clone" '{
         apiVersion, kind, metadata: {name: $name}, spec: (.spec | .replicas = 1
           | .selector.matchLabels["claim-roll-worker"] = $name
           | .template.metadata.labels["claim-roll-worker"] = $name)
       }' | k create -f -
     k rollout status "deployment/$clone" --timeout=180s
   done
   candidate_tag="claim-roll-$(git rev-parse --short=8 HEAD)-$(date -u +%s)"
   ```

3. Apply the candidate using the ordinary in-place upgrade with its exact
   image tag, for example
   `backend/cli/build/dcctl upgrade local "$instance" --yes --kube-context "$context" --build --version "$candidate_tag"`.
   Wait for one new replica of each service. Keep both old replicas running.
   Read the guard catalog entries in each owning database and verify the
   additive schema still exposes the old command and attribute rows.
4. During that overlap, place a device hold covering the queued command's
   point on the candidate DM replica. Also hold the SHARED configuration point.
   Confirm the claims are live and the candidate's effective mode is SHADOW. Send a
   fresh command and a SHARED set to each old and new replica. Dispatch the
   pre-hold command through an actual pull on a candidate replica after the floor
   has caught up. Start and post an operator bulk change under the hold.
5. Verify device responses, the actual desired revisions, and successful
   legacy writes. Check that the old effects have a visible evidence gap
   and the new effects have per-stage rows tied to their effect IDs, with
   `SHADOW / CONTINUE` even when the raw verdict would refuse. Verify the
   legacy before-hold enqueue stamp and the new after-hold dispatch decision
   for the same queued effect. The legacy enqueue has no stage row. Read
   both tenant policies and guards again to confirm the candidate deployment
   left the policies in SHADOW and the guards armed.
6. Complete the rollout by taking the temporary v1.11 replicas out of
   service. With schema and guards retained, purge the disposable tenant
   through the served lifecycle API and verify both owning stores remove
   its evidence while East Quay's effects and evidence remain. In the
   isolated instance rehearse binary rollback by restoring the recorded
   v1.11 DM and CD images with `kubectl set image`, then repeat an allowed
   legacy dispatch and SHARED write while the hold is live. Retain the
   additive schema for this rehearsal and return the instance to the
   candidate images before running Harborpulse.

## v1.18.0 and v2.0 mixed writers on kind

Run `bash hack/claim-activation-rig.sh selftest` for the offline judges.
Run `DC_BASELINE_TAG=v1.18.0 bash hack/upgrade-rig.sh all` for the disposable kind drill. The data
upgrade job runs the same `claims` phase after `bulkchange`. To repeat just
that phase use `bash hack/upgrade-rig.sh claims` with the rig's original
context and work directory. It needs both seed receipts, the published
v1.15.0, v1.16.0 and v1.18.0 images, and permission to create namespace RBAC. Do
not run it against a shared instance. It temporarily changes triggers and
retained observations. Discard the drill cluster after an interrupted run.

The coverage tenant supplies a published configuration key and an idle
device. The original tenant is the policy control. A temporary copy of
user-management gets its own projected token and a Role that can list
pods in this namespace. The installed chart's census remains opt-in.
The rig forwards to individual pods. It measures an unheld SHARED write
and a one-device command batch, places a live hold and repeats both.
Direct writes by the holder can be admitted. The equal-class bulk
command must record `WOULD_REFUSE / CONTROL_HOLD` for that hold. Both
effects must commit with `SHADOW / CONTINUE`, the same revision increment
and the same enqueue-time delivery attempt count as their controls (no pull
handoff is exercised, so later delivery behaviour is not judged here). The evidence joins
the actual attribute generation or command token and ID. The East Quay
run above covers the later winning dispatch and held bulk post.

For each area independently the rig adds one copy, checks the exact
blocker multiset, removes the copy and requires the original multiset.
The observed response never defines the expected baseline.

Every reply must also carry the nine `_EXCLUSION_UNPROVEN` command route
blockers, once each. Nothing clears them in this build. Their subjects are
a setting and a count, so one that names a seeded object fails. The rig
removes them before it compares the rest. So the cases below leave them out,
and `prepared` below means prepared except for the routes.

| Writer or defect | Expected evidence |
| --- | --- |
| Candidate DM or CD | `WRITER_ENFORCEMENT_UNAVAILABLE` for each named writer. This build advertises protocol 2 and cannot enforce. |
| Another service with the shared instance document and no release attestation | `WRITER_UNVERIFIED` for each owner it cannot prove. |
| Published v1.18.0, also with the area label removed | The matching pod UID and protocol 1 yield `LIVE_OLD_WRITER` before the capability check. The container name still identifies the owner. |
| v1.15.0 (no probe), v1.16.0 (no capability fields) | Keep these independent checks of the older GraphQL errors that also yield `LIVE_OLD_WRITER`. |
| Wrong downward UID, no listener, terminating | `WRITER_UNVERIFIED` with the actual pod name, even with a healthy candidate beside it. |
| Remove DIRECT or enqueue receipts | `PATH_OBSERVATION_MISSING` for `shared_attribute` or `command_enqueue`. |
| Age the policy projection, floor or active command verdict | `POLICY_FLOOR_STALE`, `CLAIM_FLOOR_STALE` or `COMMAND_VERDICT_STALE` respectively. |
| Drop the armed DM guard, demote it to origin-only firing, or turn on the disabled v1.16 CD guard | `DATABASE_GUARD_MISSING`, then `DATABASE_GUARD_INCORRECT` for each of the other two. |

The disabled seed campaign and idle device can leave paths unobserved.
The rig checks these against the owning journals. It accepts neither a
missing inventory nor an unavailable store as a substitute. With no
blockers `prepared` and its alias `ready` are true. `active` stays false.
The served ENFORCE request must fail for its mode. Compare authoritative
policy history and both projections before and after each probe. Require
no activation events or stages and NULL epochs, including verdicts.

Require a decided write from each v1.18.0 copy. Read the exact stored
SHARED value and generation or the batch's command and enqueue receipt
before writing through the candidate. Delete each winning bridge receipt
and a candidate enqueue receipt inside rolled-back transactions and
repeat the joins. Only the receipt check may fail. Submit a real batch
without a target. Inject its `BATCH_TARGET_AMBIGUOUS` rejection into the
otherwise successful sample. Only the effect check may fail. An HTTP
error, a missing response or an unexpected refusal is a failed drill.

### Independent fixtures

The optional S5 source exists only in fixtures. Run the following from
the root. The first test exercises both dispatch and posting. A failed
precondition must record `WOULD_REFUSE`. Missing observations and a full
effect budget must record `WOULD_DEFER`. These are `CHECKED` observations,
separate from the winning receipt. No reservation changes in SHADOW.

```bash
(cd backend/core && go test -count=1 -run '^TestClaimRigShadowInterlocks$' ./controljournal)
```

On each of PG16 and PG17 use the integration suite's disposable Postgres
instance. Require a named PASS for each fixture. The enforcing transactions
roll back. The DM fixture requires DCC01 for a missing or stale marker.
The CD fixture rejects stale stamps and replay of the prior SENT nonce.

```bash
export DC_IT_PGHOST=127.0.0.1
(cd backend/services/device-management && go test -tags integration -count=1 -v -run '^TestPostgresControlGuardEnforcingFixture$' ./model)
(cd backend/services/command-delivery && go test -tags integration -count=1 -v -run '^TestPostgresDispatchGuardEnforcingFixture$' ./model)
```

## Activation qualification for the serving release

This is a separate, mandatory RC run once activation is served. A SHADOW
pass and a fixture pass are prerequisites for the live run.

Run the offline fixture and judge mutations first.

```bash
python3 hack/claim-bridge-qualification.py selftest
```

On a Linux amd64 RC runner with kind, Docker, kubectl, Helm, OpenTofu,
cosign, ORAS, jq and authenticated `gh`, run the release qualification
with the candidate archive and attestation bundle from the verified CLI
handoff. Supply the complete pushed image and chart reference list, one
`ghcr.io/devicechain-io/NAME@sha256:…` per line, and the archive SHA-256.
Fetch the bridge tag so apiprobe can read its served SDL. Supply an
apiprobe binary built from the rig checkout as a test instrument.

```bash
python3 hack/claim-bridge-qualification.py run \
  --bridge v1.18.0 --candidate v2.0.0-rc.1 \
  --archive "$candidate_archive" --archive-digest "sha256:$candidate_sha" \
  --bundle "$candidate_attestation" --refs "$pushed_refs" \
  --apiprobe "$apiprobe" --driver "$driver" --evidence "$new_evidence_directory"
```

The launcher checks the exact bridge Release via GitHub before creating
kind. Both CLIs must attest to their tag and commit and carry the verified
release manifest digest. The release signature verifier checks both OCI
charts and the full image set. `dcctl bootstrap` and
`dcctl fleet-manager install` apply the two charts shipped in each
attested CLI. The launcher checks their installed templates and CRDs
against the verified OCI packages and records the running image digests, the
broker-admin Helm hook pin, and the released guard catalogue, seeds both
tenants on the bridge, runs the mixed-writer SHADOW verdict there, and
rolls the same instance to the candidate. It checks the candidate's
census projection against the verified indexes before asking for
readiness. The kind cluster is removed on exit.

`DC_CLAIMS_RIG_REQUIRE_ALL` defaults to `1`. A required run cannot skip
any stage. With `0`, `--skip shadow` or `--skip live-controls` allows a
diagnostic run whose recorded verdict is `incomplete`. Publish the
claims qualification only with a `passed` verdict and the separate
PG16 and PG17 migration `verify` and `replay` results.

The candidate supplies the serving coordinator, owner and transport
operations through an executable driver. The rig owns the writer copies,
coordinator kills, ordering and verdicts. To run the activation drill on
an existing disposable instance, set `CLAIM_BRIDGE_DEPLOYMENTS` to its
saved pinned bridge templates, `CLAIM_PG` to its PostgreSQL pod, and
`CLAIM_DM_DB` to the database containing the DM store. Then use the
lower-level entry point.

```bash
bash hack/claim-activation-rig.sh activation "$driver" "$kind_context" "$namespace" "$tenant" "$peer"
```

The driver receives `CLAIM_CONTEXT`, `CLAIM_NAMESPACE`, `CLAIM_TENANT`
and `CLAIM_PEER`. The release launcher also supplies `CLAIM_STATE`
with both apiprobe receipts and the bridge pod templates,
`CLAIM_BRIDGE_TAG`, `CLAIM_CANDIDATE_TAG`, and `CLAIM_EVIDENCE`.
Use `prepare` to establish current evidence and start peer traffic.
Keep driver state across invocations. Emit only the requested result on
stdout and fail on timeout or missing evidence. Use opaque IDs for grants
in recordings and keep credentials in the temporary state directory.

1. `readiness` returns the admin GraphQL envelope. Start prepared and
   inactive. During each overlap `request-blocked` attempts activation
   and returns `refused`, counts of new `requests`, `events`, `stages` and
   `epochs`, and `policyChanged` from the stores. The census must recover
   after each copy exits. The network isolation plant cuts only the
   coordinator-to-writer probe traffic on the disposable kind node. A
   separate credential-holding copy runs an image outside the catalogue.
2. `hold-old-sql-and-grants` parks an old transaction and retains a SENT
   grant and an OTA grant. Return `step: "HELD"`, the PostgreSQL
   `oldSQLPID`, `outstanding: {sent, ota}` with both grant IDs,
   `otaIssuedAt` and `otaExpiresAt` in Unix seconds, and independently
   read `commits` and `handoffs` counts.
   `request-enforce` starts one asynchronous request.
   `wait-prepare-contention` returns `step: "PREPARE"`, the same
   outstanding IDs and counts, and `preparePID` and `blockedBy`. The
   launcher checks those PIDs against PostgreSQL before releasing the write.
   After PREPARE recovery, `wait-drain sent ota` checks both grants,
   `release-sent` clears one, `wait-drain ota` checks that the other still
   blocks commit. `release-ota` waits for the issued capability to expire.
   Each wait returns `step: "DRAIN"`, counts, and the outstanding IDs named
   by its arguments. The final wait must observe zero outstanding grants
   and return `issuersQuiescedAt` and `observedAt` in Unix seconds. The
   verified quiescence must precede the drain observation by 15 minutes,
   and the observation must follow expiry of the held capability.
3. `wait-barrier STEP` returns the paused coordinator pod. After its
   deletion `wait-recovery STEP` returns the recovering pod.
   `read-barrier STEP` reads the durable receipt with `step`, `tenant`,
   `incarnation`, `epoch`, `revision`, `recovered` and `fenced`.
   Include the recovering worker's `workerUID` in the receipt.
   `resume STEP` allows the next barrier. The rig checks the actual pod
   UIDs, the common stamp, and fencing through both acknowledgements.
4. `held-bulk-command-and-missing-evidence` exercises the served effects
   under live holds and unavailable evidence. `legacy-write AREA POD`
   pins traffic to each resurrected bridge pod. Return its `area` and
   `pod`, the committed `claims` and observed transport `handoffs`
   counts, DM `sqlstate`, and CD `refused`.
   `return-shadow-and-retry` explicitly returns the tenant to SHADOW
   and repeats the effects before any binary fallback.
5. `observations` emits the measured fields consumed by
   `activation_failures` in the rig. Keep the peer in SHADOW throughout.
   The clean evidence must pass before injecting damage. Each planted
   guard, ACK, drain, admission, legacy or return defect must fail only
   the corresponding check. `effects` identifies one independent successful
   effect per path (`humanDirect`, `unheldBulk`, `otaDownload`, `mqtt`,
   `lwm2m`, `http`, `sparkplug`, `lpwan`). `holderAfterRemoval` records
   the resulting holder type. `peerTraffic` records actual SHADOW writes
   with `step`, `tenant`, `mode`, `epoch`, and `effectID` at readiness, each
   recovered barrier, active enforcement, and return.
6. The launcher schedules every control in
   [claim_fault_fixtures.py](claim_fault_fixtures.py). For each, `control NAME`
   returns `control: NAME` and the measured field in the fixture table.
   Measure once before `plant NAME`, once with the implementation defect in
   place, and once after `restore NAME`. Use isolated test transactions or
   tenants for destructive controls. For `dm-stage-bypass` and
   `cd-old-guard`, the launcher applies and restores the SQL itself.
   Exercise the same fenced write or valid dispatch in each probe. The
   CD plant uses the exact function definition captured from the installed
   bridge. Preserve the three measurements with the RC. The load controls
   also require exactly 130 tenants and 5,000
   SHADOW PARKED rows, respectively.

Keep intent activation unserved until writer coverage, transport coverage
and the guards qualify. Check that a live hold becomes tenant-owned when
the placer loses access. Require protocol 2 with ControlClaims, a current
tenant floor and matching projections. Include OTA assignment, outstanding
grants, re-pull, nonce rotation and reconnect. A partial activation must
leave the tenant fenced. Future intent actuation uses the ordinary DM bulk
posting boundary with a verified intent and contract as the holder and a
current claim at posting.

## Slice 4 handoff observers

The integrated matrix uses `backend/core/test/handoffqual`. Give each case
its own tenant/device, command payload, and receiving fixture. Start capture
before triggering the attempt. At each checkpoint, keep the transition
paused while taking the wire and owner-store samples.

| Site | Source of wire evidence |
| --- | --- |
| MQTT | The stored JetStream message on the exact device-commands subject. Take a `Broker.Cursor` before dispatch and use `Broker.Read` at the checkpoint. This witnesses the initial broker handoff even for commands routed to an adapter. |
| LwM2M live | The independent registered device calls `Peer.ReceiveCoAP` for each decoded CoAP operation before answering. |
| LwM2M wake drain | A separate registration case receives commands planted in PARKED before wake. Record every CoAP operation, including each GET of a multi-operation command. |
| Sparkplug live | A dedicated Sparkplug edge client subscribes to the exact DCMD/NCMD topic before triggering the live attempt. |
| Sparkplug wake drain | Subscribe on a separate parked-command case before re-establishing the edge/device session. For both Sparkplug cases, use `SparkplugCapture.Finish` after dispatch reaches the checkpoint. It uses a private MQTT topic to fence the ordered receive callback. |
| LPWAN | The connector POSTs to the fixture's `Peer.ChirpStack` handler, which records the request before returning its queue-item ID. |
| HTTP pull and re-pull | The device calls `Peer.Pull` on each GET, fingerprinting the full ordered response and status. Keep the same fixture for the first pull and re-pull. The response carries attempt numbers. Read the winning nonces from CD. |

Use the native endpoint and payload bytes (or fingerprints) expected from the
fixture when judging the transcript. Keep duplicate and reordered frames in
the evidence. Live and wake have identical wire formats, so isolate their
capture windows and verify the parked row independently before waking it.
Verify capture setup with known-good traffic before using an empty window
as a refusal witness. For the broker capture, use a limits-retention stream
that retains the entire observation interval. For CoAP and LPWAN, take the
window after synchronizing the receiving fixture with the checkpoint.

For each site, `Stores.Read` takes one read-only snapshot on each owner's
primary database using observer credentials. The integration driver supplies
the SQL projections once the owner migrations land. Project CD's gate,
reservation, receipt and command rows and DM's intent and receipt rows, with
`@tenant` predicates, aliases matching the evidence structs, and stable
ordering by primary key. Preserve row identity, phase, producer, hash and
sequence when projecting a receipt. Scope the rig to the current test tenant
but keep rows from previous incarnations in the observation. Read CD and DM
while DM is paused before its terminal transaction and take another pair of
snapshots after decision recovery. The judges use those causal checkpoints
and the decision hash.

In disposable integration builds, invoke `Pause.Hit` inline before reserve,
after the committed reservation, after successful begin, immediately before
the irreversible call, and before settlement. Scope the mark to the exact
site and attempt or HTTP batch. The controller uses `Wait` before taking
observations, then calls `Release` or cancels the attempt to simulate
interruption. Stop the operation if the hook returns an error. For HTTP,
exercise both pulls and pass every member's expected durable reservation
to the handoff judge. For legacy and replay probes, record the refusal from
the pinned receiver and compare both owner snapshots and the wire window.

The CI self-tests job runs the offline recordings, including a dropped
handoff receipt, an admitted resurrected writer, a previous-incarnation
replay, and a gate opened while DM was still pending. Each recording goes
through the same judge as the clean and restored controls. The seven-site
live pause/crash matrix follows after the serving lanes are integrated.
