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
| Candidate DM or CD | `WRITER_ENFORCEMENT_UNAVAILABLE` for each named writer. This build advertises protocol 3 and cannot enforce. |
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

## Activation on a release candidate

This is a separate, mandatory RC run once activation is served. A SHADOW
pass and an offline pass are prerequisites for the live run.

```bash
bash hack/claims-release-qualification-rig.sh selftest
```

The [qualification rig](claims-release-qualification-rig.sh) documents the
live command and its inputs. It checks the candidate's CLI attestation,
signatures, charts, images and release catalogue, and installs exactly that
candidate on its own kind cluster. No earlier release runs beside it. In one of
two tenants it makes a shared-attribute change, a bulk attribute change, a
command and a one-device campaign, then activates that tenant. The other
tenant stays in SHADOW throughout.

The same hold is placed in both tenants, because the held effect must differ by
mode alone. The effect is a command batch: a person's direct command may pass a
person's hold by design. The batch is refused with `CONTROL_HOLD` in the
activated tenant and leaves nothing stored, and it is accepted in the other.
The same request succeeds after the hold is released, and the tenant returns to
SHADOW. Every fact is read back from both owners' stores.

The request closes the command routes that nothing else can prove idle, so
readiness must name exactly those before it and nothing else. The return waits
until the operator confirms the tenant's claims. None is live by then.

`rehearse` takes the same steps on an instance that is already installed, and
it never writes a receipt.

Keep intent activation unserved until writer coverage, transport coverage
and the guards qualify. Check that a live hold becomes tenant-owned when
the placer loses access. Require protocol 3 with ControlClaims, a current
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
