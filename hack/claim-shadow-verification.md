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

## v1.11 to v1.12 rolling drill for the Claude verification lane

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
   point on the v1.12 DM replica. Also hold the SHARED configuration point.
   Confirm the claims are live and the v1.12 effective mode is SHADOW. Send a
   fresh command and a SHARED set to each old and new replica. Dispatch the
   pre-hold command through an actual pull on a v1.12 replica after the floor
   has caught up. Start and post an operator bulk change under the hold.
5. Verify device responses, the actual desired revisions, and successful
   legacy writes. Check that the old effects have a visible evidence gap
   and the new effects have per-stage rows tied to their effect IDs, with
   `SHADOW / CONTINUE` even when the raw verdict would refuse. Verify the
   legacy before-hold enqueue stamp and the new after-hold dispatch decision
   for the same queued effect. The legacy enqueue has no stage row. Read
   both tenant policies and guards again to confirm the v1.12 deployment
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

## v2.0 activation criteria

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
