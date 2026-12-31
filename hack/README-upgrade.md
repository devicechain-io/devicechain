<!-- Copyright The DeviceChain Authors -->
<!-- SPDX-License-Identifier: Apache-2.0 -->

# Upgrade rig

`hack/upgrade-rig.sh` installs the baseline using its own dcctl, seeds real
entities, runs the release's upgrade commands and verifies the result. The
[upgrade-gate workflow](../.github/workflows/upgrade-gate.yml) runs the general
upgrade drills. The v1.18 RC rehearsal below is opt-in.

## v1.17.0 to v1.18 RC run sheet

Reserve an initial two-hour window on a disposable 16-core Docker host. Allow
additional time for the new controls. Use the one-node compact kind topology,
check Docker disk and memory, and run the cluster phases serially. Run the
offline judges first. Use a checkout containing these rig changes and the
published RC artifacts. Set `RC` to the published tag and `RUN_DIR` to a fresh,
private directory.

```bash
export DC_BASELINE_TAG=v1.17.0
export DC_UPGRADE_IMAGES=pull DC_UPGRADE_TAG="$RC"
export GOFLAGS=-p=4 DC_UPGRADE_MULTIPLE_INSTANCES=1
export DC_UPGRADE_WORK="$RUN_DIR/upgrade" DC_UPGRADE_RIG_BULKROLL=1
export DC_V118_REQUIRE=1
hack/upgrade-rig.sh --self-test v118
hack/upgrade-rig.sh selftest bulkroll
hack/upgrade-rig.sh up
hack/upgrade-rig.sh images baseline
hack/upgrade-rig.sh reviewroll-seed
```

Before moving the operator, collect baseline identities, OAuth counters,
automation SHADOW and journal evidence, and a pre-roll signed evidence file.
For both runs, put the verified, stamped RC dcctl on the host and set
`DC_V118_TARGET_DCCTL` to its absolute path. The rig builds a development CLI
by default. A published `--version` image tag alone does not activate the
release CLI's bridge warnings.

Prepare the reduced snapshot fixture on the **same** cluster while the old
operator still runs. Give its ingress a separate name that resolves to
`127.0.0.1` on the host, for example `upgrig-snapshot.localhost`. Run the snapshot
blocks below in separate subshells so their settings do not affect the
explicit-list instance.

```bash
(
  export DC_INSTANCE=upgrig-snapshot DC_UPGRADE_HOST=upgrig-snapshot.localhost
  export DC_UPGRADE_WORK="$RUN_DIR/snapshot" DC_UPGRADE_RIG_BULKROLL=0
  export DC_V118_SNAPSHOT=1
  hack/upgrade-rig.sh up
  hack/upgrade-rig.sh v118-fleet-seed
)
```

The snapshot fixture deliberately pauses partway through a sealed 80-target
v1.17 snapshot. The seed retains a Ready old writer and records the paused line
journal. The main rig carries its explicit list through both dcctl commands.

```bash
hack/upgrade-rig.sh upgrade
hack/upgrade-rig.sh v118 ownership
hack/upgrade-rig.sh v118 oauth
hack/upgrade-rig.sh v118 command
hack/upgrade-rig.sh v118 keep
(
  export DC_INSTANCE=upgrig-snapshot DC_UPGRADE_HOST=upgrig-snapshot.localhost
  export DC_UPGRADE_WORK="$RUN_DIR/snapshot" DC_UPGRADE_RIG_BULKROLL=0
  export DC_V118_SNAPSHOT=1
  hack/upgrade-rig.sh upgrade
  hack/upgrade-rig.sh v118 fleet
  hack/upgrade-rig.sh ranwhat drill
)
```

| Phase | Required evidence | Planted control |
| --- | --- | --- |
| `ownership` | Candidate fact then old first measurement, and old fact then candidate first measurement. Pin each event by leaving only its intended version consuming, then allow up to one ten-minute sweep interval for reconciliation. Capture the first measurement, former and current owner's reads, and pending-row isolation by tenant and incarnation. | Hide a live row at the first-report key in a rolled-back transaction, restore a former owner's stamp in a rolled-back transaction and replay the unscoped response as a former owner's read. |
| `oauth` | Restart the baseline with the shared field set to `observe`. Pin the grant matrix and counter deltas to the old and candidate pods. Verify a previously issued token, and explicitly restore candidate `observe`. | Mount a private shared document with mixed-case `enforce` on the old pod and require its config rejection. Use the restored `observe` result to prove the enforce judge fails if issuance keeps working. |
| `command` | Exercise all four caller/reader pairs with a real command, capturing the upstream enqueue and dispatch headers. Hold the reader's claim table while concurrent unmarked reads occupy the reader pool. Require the new/new enqueue wait counter to advance and observe refresh on the same pair. | Drop the enqueue header in the pinned proxy for a new/new pair. |
| `keep` | Render both reserved automation Secrets with the old chart. Require the candidate chart to reject those entries. Remove the old manifests in a disposable Helm release and compare both live Secret UIDs and data digests. | Omit `helm.sh/resource-policy=keep` from each Secret in turn. |
| `fleet` | Compare paused lines and old/candidate counters with a mixed census, observe refusal to resume, and require premature stripe activation to reserve nothing. Remove the old writer, continue the original digest after convergence and replace an RC writer mid-post. Complete a fresh striped snapshot and reconcile stored operation and wave counters with the line journal. | Feed the premature-reservation judge a real successful reservation count. Omit an old-format post from the counter projection and a physical stripe from the striped projection. |

Then run `logins`, `images target`, `verify`, `readsweep`, `tablesweep`,
`operator`, `infra`, `oldpods`, `executor`, `attrlock`, `attrguard`,
`stringmetric`, `bulkchange`, `claims` and `reviewroll` on the main instance,
serially. Run the destructive `control` phase after the positive reads, then
`ranwhat`. With `DC_V118_REQUIRE=1`, `ranwhat` requires current-session
verdicts for the v1.18 phases as well.

Collect the remaining release evidence while the fixtures are available.
Exercise automation continuously enabled on both versions with scoped mint,
SHADOW, journal, purge and a second tenant's sentinel. Run a disposable
interrupted-declaration retry and pending Helm recovery. Verify signed artifact
digests for both charts, then smoke the fleet chart under its own release in
`dc-fleet`. Check previous-version documents, snapshot discovery, legacy
readiness aliases, compatibility warnings on the stamped CLI, and the pre-roll
signed evidence. Replay a held message across placement recovery and expiry,
with an expired resend as the placement control. Record actual pod digests, including terminating pods, and
the Instance storage proof. The Provider adoption and legacy nginx cases need
their own fixtures. Record any missing overlap, controls, historical storage,
Provider, nginx or 100,000-target evidence in the run verdict.

Save the receipts, per-pod evidence, expected failure reasons, migration
records and artifact digests before cleanup. Receipts contain fixture
credentials and belong in the private run directory. Destroy the secondary
instance using dcctl before running `down` from the main fixture, which
removes the shared cluster. The compact run qualifies rolling behavior of the
tested fixtures. The production posting-rate target and zero downtime under
load require separate evidence.

## Stamped v2.0 candidate acceptance

`release.yml` waits for OCI verification against the pushed image and chart
digests and checks the attested Linux/amd64 CLI archives before starting the
candidate's cluster jobs. The drill uses the newest approved stable v1.18
bridge. A separate fixture uses v1.17.0 and checks fresh v1 storage proof, the
live bridge image refusal, and unchanged workloads, Helm revisions and seeded
reads.

The upgrade starts a bulk operation on the bridge and requires it to close on
the candidate. A continuously enabled SHADOW intent and a peer tenant's draft
are checked across the same upgrade. The release also requires strict intent,
DR with and without automation, HarborPulse, OTA, X.509, decoder, HA, sharelink,
token ceilings, both bulk-change nightly platforms, the 100k opt-in compatibility
roll, the deprecation window, and migration verify and replay on PG16 and PG17.

[HarborPulse](harborpulse-rig.sh) runs 48 scenarios with all controls enabled,
including the clean and witness runs. The default batch size of 12 gives four
batches. The [stamped runner](stamped-candidate-rig.sh) sets `DC_HPRIG_BATCH=4`
for 12 batches, half of them in each of two jobs. Each job has a six-hour timeout.

Separate candidate fixtures run the interrupted upgrade and the continuity
stages for held replay, signed evidence and automation carry. Each receipt
requires the recorded clean evidence and its planted control to be replayed
by the stage judge. The Instance storage fixture starts with two objects
persisted as beta, stops the stamped rewrite after the first update, and
resumes from the same checkpoint. It checks both objects in etcd, including
their spec, status, metadata and UIDs. Run its recorded controls with
`bash hack/instance-storage-rewrite-rig.sh selftest`.

### Console checks

`hack/ui-check.sh CONFIG CA OUT controls` looks at the candidate's console in a
real browser, so no person has to: the main pages at phone width, an AI assistant
(MCP Inspector) from sign-in to an approved command, and a solution from a
description to a draft. It then plants five faults, and each must turn its own
check red. The release workflow does not run it. Run it by hand on every release
candidate, where the cluster's Docker is, against an instance that has:

- the `ai-inference` and `mcp` areas, with agent actuation and command proposals on;
- a tenant that allows external AI, with a member, an administrator, an approver
  and the superuser that [the example config](ui-check/config.example.json) names;
- an OAuth client for `http://127.0.0.1/oauth/callback`, and a published agent
  policy that puts the command in the config up for approval;
- a device that reports readings and has an open alarm, a connected device that
  takes the command, and a dashboard;
- an Anthropic AI provider without a key, assigned to solution drafting.

The run sends that command to that device. It removes the solution it creates and
leaves the provider without a key. `OUT` holds `results.json` and the pictures:
look at them as well. `hack/ui-check.sh selftest` checks the judges offline.

### Claims evidence

`hack/upgrade-rig.sh claims` runs the SHADOW overlap rehearsal. It checks guard
migrations and readiness with old writers present, and expects all nine
unproven route exclusions. No tenant is asked to enforce.

The release workflow separately requires a live `claims-qualification` receipt.
Run `bash hack/claims-release-qualification-rig.sh selftest` for the offline
judges. The live run requires the attested RC artifacts and the exact RC checkout
and workflow run and attempt. It installs that candidate fresh on a private kind
cluster, activates one of two tenants, and checks a held effect in both. The
`candidate-claims` job does this on its own runner and uploads the receipt with
its evidence. The same command runs by hand on a Linux/amd64 drill VM, but the
release does not read that receipt. A build that cannot enforce has no receipt.
See the [qualification rig](claims-release-qualification-rig.sh) for the
live command and artifact inputs.

### Prepare the F6L scale fixtures

The v2.0 candidate does not run this measurement. It holds a v1.18
device-management pod beside the candidate's, and the upgrade to v2.0 stops
that area first, so no v2.0 install can be in that state. It returns to the
candidate with the first v2 minor, whose upgrades are rolling again. v2.0
therefore claims no posting rate for 100k-device bulk changes. The steps below
are for a run by hand and for that minor.

1. Check out the full candidate SHA in a clean checkout. Start the ordinary
   RC release run and wait for OCI verification and candidate intake. Use the
   candidate device-management digest from `ref-device-management` and the
   approved v1.18 writer digest from the candidate-intake log. If the first
   attempt reaches F6L before setup is ready, its mandatory check fails.
2. With the existing GHCR write login and the release verifier's tools, run
   `bash hack/f6l-candidate-fixture.sh tag "$sha" "$rc_tag" "$writer_ref"`.
   The script verifies the RC image's source commit and pushed digest, then
   creates `ghcr.io/devicechain-io/device-management:$sha` or checks the
   existing tag. Assign a single publisher to this SHA. GHCR tag creation
   uses a read, a write and a readback.
3. Manually arrange the authorized `dc-drill-perf` runner and isolated kind
   and GKE instances. Any runner allowlist changes, VM startup, cloud
   provisioning and teardown are operator steps. Deploy the verified RC on
   each fixture instance, with its device-management deployment using the
   full-SHA tag. On the runner set up `~/.devicechain/f6l/{kind,gke}.env` with
   the existing `F6L_KUBECONFIG`, `F6L_NAMESPACE`, `F6L_INSTANCE`,
   `F6L_SERVER`, optional `F6L_SCHEME`, and `F6L_BIN_DIR` settings. Build
   `dc-loadtest` and `dc-loadtest-mqtt` from that checkout using the build
   commands in `hack/perf-ab.sh`. Set `F6L_IMAGE` to the full-SHA image and
   `F6L_PREVIOUS` to the approved bridge image tag. Set `F6L_IMAGE_DIGEST`
   and `F6L_PREVIOUS_DIGEST` to the expected runtime digests for the round.
   Docker Buildx can list the Linux child digests of each verified index.
   Set the supported GKE ingest rates through the existing repository variables.
4. From the same clean checkout, build `apiprobe` with
   `go build -buildvcs=true -o "$probe" ./backend/tools/apiprobe` using an
   absolute path outside the checkout. With the fixture superuser login
   available to apiprobe, run the following once per platform using a fresh
   tenant token each time.

   ```bash
   F6L_PROBE="$probe" F6L_WRITER_REF="$writer_ref" F6L_BRIDGE_WRITER_REF="$bridge_ref" \
     bash hack/f6l-candidate-fixture.sh seed "$sha" "$platform" "$HOME/.devicechain/f6l" "$tenant"
   ```

   The script checks the running writer and provisions the 100k-device tenant.
   It writes the existing apiprobe receipt and the candidate stamp to
   `~/.devicechain/f6l/$platform/$sha/`. Keep this directory private. The
   receipt contains a fixture login. If seeding fails partway through, archive
   the incomplete directory privately and use a fresh tenant.
5. Once both fixtures are ready, rerun all RC jobs if the original attempt
   failed. The jobs compare the fixture stamp and both image tags with the
   current verification outputs before measuring. Use fresh tenants for
   subsequent measurements and clean up the isolated infrastructure by hand.

The `rc-receipts-*` artifacts contain phase, verdict, tag, commit, run ID and
run attempt. Receipts are checked by name, SHA, run and attempt.
Re-run all jobs for a fresh acceptance session after a failure.
The final `v2.0.0` run is the opposite: use "Re-run failed jobs" there. A full
rerun would package the charts again, and a published chart is never replaced.
Reruns reuse the retained chart archives. OCI images and charts are public
before the drills so the stamped clients can pull them.

The final `v2.0.0` tag runs the release guard before any push. It requires a
successful `release.yml` RC run at the same commit, including the successful
candidate verdict job and its receipt check in that attempt.
The [provider-console rig](testdata/provider-console/README.md) must pass before
publication. Its candidate job uploads the session receipt and companion JSON.

## v1.18 bridge to v2.0 candidate snapshot roll

The candidate receipt covers customers who already enabled snapshot execution.
Expanded execution is planned for v2.1. Run `bash hack/bulk-change-roll-rig.sh selftest`
for the offline checks. A release run needs a disposable Linux kind host,
Python 3.11 or later, and an unused `devicechain-upgrade` cluster name. Use a
fresh private absolute `DC_UPGRADE_WORK`. Set `DC_BASELINE_TAG` to the approved
v1.18 bridge if it differs from the standalone default, v1.18.0. Budget up to
four hours for the live roll plus time for the race tests on both PostgreSQL
majors.

Use the release-verified Linux CLI archives, extracted binaries and chart
packages. Set `DC_BASELINE_ARCHIVE`, `DC_BASELINE_CLI`, `DC_BASELINE_CHART`,
`DC_TARGET_ARCHIVE`, `DC_TARGET_CLI`, `DC_TARGET_CHART` and `DC_UPGRADE_TAG`.
Set `DC_BULK_ROLL_RELEASES` to the verified release manifest JSON. It has
`Baseline` and `Candidate` records with `Tag`, `Commit`, `CLIArchive`,
`CLIBinary`, `Chart`, `Image` and `ImageDigest` fields, and a numeric
`PGMajor` for the instance database. Supply the platform-specific
device-management image digest from the verified image evidence. The stamped
producer also supplies `ImageIndex` so runtimes that report the verified OCI
index can be checked against it. The runner checks tag commits, file hashes
and executable versions before installation
and compares each answering writer with the manifest.

Set `DC_BULK_ROLL_PG16_DSN` and `DC_BULK_ROLL_PG17_DSN` to separate
throwaway test databases on `127.0.0.1`. Give each DSN a role that can create
and drop fixture databases. Set the corresponding
`DC_BULK_ROLL_PG16_IMAGE_ID` and `DC_BULK_ROLL_PG17_IMAGE_ID` from the
pinned database containers. Use a checkout whose device-management and core
sources match the candidate. The race suite uses the existing migrated
PostgreSQL tests and source overlays alongside deterministic clock and
authority tests.

```bash
bash hack/bulk-change-roll-rig.sh all
bash hack/bulk-change-roll-rig.sh verdict
```

The live path seeds one 100,000-device snapshot and a separate 80-device
control tenant. It starts a reviewed `config.set` on a pinned baseline pod
and launches the real candidate upgrade after 10,000 to 30,000 committed
posts. It observes inactive writers and continuing settlement in overlap,
replaces an old writer with another old writer present, and exercises the
old and new control doors. It removes the old writers, checks automatic
continuation, replaces a candidate while posts are still committing, and
repeats the closed read after another candidate replacement. The full
checkpoints retain exact target identities, independent device revisions and
report evidence. Read the phase and PostgreSQL control logs if a run fails.

`DC_BULK_ROLL_REQUIRE_ALL` defaults to `1`. An explicit `0` permits an
engineering run with missing PostgreSQL race inputs and produces a verdict
with `Passed: false`. The verdict command replays the qualification bundle
and its planted controls. Keep the checksummed verdict, bundle and race
reports before running `bash hack/bulk-change-roll-rig.sh down`. Store
`DC_UPGRADE_WORK` privately because it also contains administrator fixture
receipts and broker configuration captures.

## Paused v1.18 to v2.0 MQTT count

Run `hack/upgrade-rig.sh selftest pause-count` to replay the ACK-to-row controls offline.
The sender and judge can also be called independently by the live rig.

```bash
go build -o "$work/pause-send" ./hack/lib/upgrade-pause-send.go
"$work/pause-send" -broker "127.0.0.1:$forward_port" -ca "$ca_file" -server-name "$broker_dns" \
  -instance "$instance_id" -tenant "$tenant" -device "$device" \
  -password-file "$password_file" -evidence "$evidence"
hack/upgrade-rig.sh pause-count "$evidence" "$evidence/stored.tsv"
```

Use a dedicated telemetry device whose MQTT credential ID is its device token. Give the sender a
fresh local evidence directory with a `window` file containing `before`. Start it after broker
preparation. Update the file by atomic rename to `during` when paused and to `after` when services
restart. Each window needs a PUBACK for a publish that starts and finishes in that window. A
publish spanning a transition is still counted against storage. Stop the sender with SIGTERM and
wait for its exit before reading the ledgers. A qualification run requires a successful sender exit.

The sender writes `acked.tsv` and `unacked.tsv` with ID, window and Unix time in milliseconds. After
catch-up, use the rig's TimescaleDB query path to export **all** event rows for the run's dedicated
tenant and device, grouped by `alt_id` with `count(*)`. Supply tab-separated ID and count with no
header. A query derived from the ACK IDs would hide extra rows. Rows for attempts with no observed
PUBACK appear in the unacknowledged report with their counts.

## ingress-nginx to Gateway to v2.0 handoff rig

`hack/gateway-handoff-rig.sh` rehearses the published move from ingress-nginx to the Gateway, and the v1.18 to
v2.0 crossing after it, on a disposable Linux host with Docker, kind, kubectl, helm, tofu, go, python3 and sudo
(it edits `/etc/hosts`). It uses the released v1.18.0 `dcctl` (download, checksum), a v2.0 candidate that
`hack/gateway-handoff-candidate.sh` builds from a checkout (images into the local registry, a release manifest,
the chart stamped, the v1.18.0 bridge stamp read from the released binary), and runs an HTTP loop and a telemetry
device through the whole move. "Move DNS" is a real `/etc/hosts` edit between two addresses, the second a relay
to Traefik's NodePorts (`hack/lib/gateway-handoff-fwd.py`).

```bash
hack/gateway-handoff-rig.sh selftest   # the judges fed recorded good and bad evidence, no cluster
hack/gateway-handoff-rig.sh prep       # released v1.18.0 dcctl + the stamped candidate
hack/gateway-handoff-rig.sh cluster nginx bootstrap seed clients c1 prepare checks c3 move-dns drop \
  enforce storage v2-install v2-upgrade remnants judge
hack/gateway-handoff-rig.sh c2         # control: drop before DNS moves (run before v2-install, on a v1.18 cluster)
hack/gateway-handoff-rig.sh c4         # a cluster whose ingress-nginx dcctl does not own
hack/gateway-handoff-rig.sh c4b        # the same, with an instance, through the whole path
```

Controls: C1 (a v2.0 install before the handoff is refused, nothing changed), C2 (the Ingresses dropped before DNS
moves turn the availability judge red), C3 (the drop with the Gateway's controller stopped: records whether the
drop blocks), C4 and C4b (the operator's own ingress-nginx). Failures are judged against windows explained from the
timeline (`GAP_OK`, `GAP_GRACE_S`); nothing is explained by default.
