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
   left them dormant.
6. Complete the rollout by taking the temporary v1.11 replicas out of
   service. With schema and guards retained, purge the disposable tenant
   through the served lifecycle API and verify both owning stores remove
   its evidence while East Quay's effects and evidence remain. In the
   isolated instance rehearse binary rollback by restoring the recorded
   v1.11 DM and CD images with `kubectl set image`, then repeat an allowed
   legacy dispatch and SHARED write while the hold is live. Retain the
   additive schema for this rehearsal and return the instance to the
   candidate images before running Harborpulse.

## v1.15 to v1.16 readiness drill

Repeat the mixed-pod setup above with v1.15.0 as the starting version. Use
a fresh cluster and the candidate built from the worktree. Keep the
v1.15 DM and CD templates for the negative controls. Port-forward the
candidate user-management Pod's GraphQL port and use an identity token
with `tenant:read`. Use a separate tenant for a control read to verify
that planted data defects stay scoped to their tenant.

For the target tenant, exercise a direct SHARED write, a bulk attribute
post, command enqueue, campaign firing, and dispatch. Record the effects
and journal rows. Place a hold before pulling a command and before writing
its SHARED configuration key. Keep a second command in `HELD` under the
ordinary delivery window gate so it has a live verdict during every probe.
Check that each held effect's evaluated verdict and baseline result are
visible. For a hold that yields `WOULD_REFUSE`, require `SHADOW / CONTINUE`
on the winning receipt and verify the actual pull and desired revision.

Use the same judge before and during every defect. In a clean run the
permanent blockers are the ledger's, because its driver still lacks
ControlClaims, and one `WRITER_INVENTORY_UNAVAILABLE` per area, because this
release does not mount the census credential (see the activation criteria).
The policy continues to serve SHADOW. Store evidence still arrives through
each area's Service. The judge compares the extra blockers exactly, so the
permanent blockers cannot make a missed defect pass.

```bash
# Set admin_url to the candidate Pod's /admin/graphql URL, tenant to the
# target tenant token, and identity_token to the operator's identity token.
readiness() {
  jq -n --arg tenant "$tenant" '{
    query: "query($tenant:String!){tenantControlAdmissionReadiness(tenant:$tenant){tenant effectiveMode ready blockers{area code subject}}}",
    variables: {tenant:$tenant}
  }' | curl -fsS "$admin_url" -H "Authorization: Bearer $identity_token" \
    -H 'Content-Type: application/json' --data-binary @-
}

judge_readiness() {
  readiness | jq -e --arg tenant "$tenant" --argjson expected "$1" '
    (.errors // [] | length) == 0 and
    (.data.tenantControlAdmissionReadiness |
      .tenant == $tenant and .effectiveMode == "SHADOW" and .ready == false and
      ([.blockers[] | select(.area == "core" and .code == "LEDGER_CONTROL_CLAIMS_UNAVAILABLE")] | length) == 1 and
      ([.blockers[] | select(.code == "WRITER_INVENTORY_UNAVAILABLE") | .area] | sort)
        == ["command-delivery", "device-management"] and
      ([.blockers[] | select(.code != "LEDGER_CONTROL_CLAIMS_UNAVAILABLE" and .code != "WRITER_INVENTORY_UNAVAILABLE")]
        | sort_by(.area,.code,.subject)) == ($expected | sort_by(.area,.code,.subject)))'
}

judge_readiness '[]'
```

Each DM and CD process serves one evidence read at a time, at least a
second apart, and bounds it to half a second, because the read shares the
shard's journal connection with the live SHADOW writer. Leave more than a
second between `readiness` calls; a refused read shows as missing evidence,
never as a pass.

Plant one row or catalog defect at a time on the target tenant's owning
primary. Snapshot affected rows or definitions before changing them and
restore them after each check. For a floor or verdict that the corrective
worker is refreshing, repeat the plant and probe until both occur within
one refresh interval. A probe that never observes the planted blocker
fails the drill. Before moving on, require `judge_readiness '[]'` again.

| Defect | Expected extra blocker `area / code / subject` |
| --- | --- |
| Remove the tenant's retained DIRECT `attribute_observation` rows from the DM journal. | `device-management / PATH_OBSERVATION_MISSING / shared_attribute` |
| Remove the tenant's `command_dispatch` journal rows. | `command-delivery / PATH_OBSERVATION_MISSING / command_dispatch` |
| Set the DM policy projection's `synced_at` more than 60 seconds in the past. | `device-management / POLICY_FLOOR_STALE / <empty>` |
| Set the current CD floor's `synced_at` more than two seconds in the past and preserve its version tuple. | `command-delivery / CLAIM_FLOOR_STALE / <empty>` |
| Expire the `HELD` command's verdict by setting its `refresh_after` in the past while leaving the floor fresh. | `command-delivery / COMMAND_VERDICT_STALE / <empty>` |
| Drop DM's `dc_enforce_control_write` trigger. Recreate and disable it using its original definition. | `device-management / DATABASE_GUARD_MISSING / <empty>` |
| Enable CD's `dc_enforce_dispatch_control` trigger with both SHADOW constraints still installed. Disable it after the probe. | `command-delivery / DATABASE_GUARD_INCORRECT / <empty>` |

With each defect present, repeat the held pull or SHARED write through the
applicable writer. First capture the readiness result when the effect
would repopulate an intentionally removed observation. Check the same
successful baseline effects and compare the authoritative policy
revision and the two stores' NULL activation epochs before and after the
readiness queries. Run both binary roll directions with the guards and
policies retained.

The two `LIVE_OLD_WRITER` defects (a v1.15 DM clone and a v1.15 CD clone,
each pinned to a successful write) wait for the census credential below. Run
them in the release that mounts it.

## v2.0 activation criteria

Before the readiness result can gate ENFORCE:

- Give the writer census its own credential. Listing pods through the
  release's shared ServiceAccount would grant every workload that mounts its
  token namespace-wide pod list, so the census needs a dedicated
  user-management ServiceAccount. Its Role and RoleBinding must be optional,
  because an installer identity that cannot create RBAC must still be able to
  upgrade. Then restore the two `LIVE_OLD_WRITER` controls above.
- Discover writer credentials beyond `DC_RDB_USER`. A relabeled DM or CD clone
  can write through the mounted instance document, so the census must count
  an area's pods by the stores they can reach, not only by the login Secret
  they name. Plant a relabeled old clone next to a correctly labeled candidate
  as the negative control.
- Bind the evidence queries to an identity a peer cannot choose. They trust
  the service token's subject, and the shared-secret mint accepts a
  caller-chosen subject, so any holder of the shared secret can read a
  tenant's readiness evidence as user-management. The evidence is read-only
  and that holder can already mint `tenant:read`, so this release discloses
  nothing new, but evidence that gates ENFORCE must come from an area-bound
  user-management credential.

Close OTA assignment and every other known writer bypass. Verify R10
conversion makes a live hold tenant-owned when the placer loses access.
Require the ledger's `ControlClaims` feature at protocol 2 or later, current
writer and transport coverage, a fresh tenant floor, and catalog verification
of both owning-store guards. Include re-pull, nonce rotation, reconnect,
and already-issued grants when judging transport coverage.

Keep intent activation unserved until these prerequisites pass. Future
actuation goes through the ordinary DM bulk posting boundary with a verified
intent and contract as the holder and a current claim at posting. Quiesce the
tenant's writers and drain or invalidate pre-arm transport grants before
committing the same activation epoch to DM and CD. Resume after both stores
acknowledge it. A partial activation leaves the tenant fenced. Return the
tenant to SHADOW before rolling binaries back.
