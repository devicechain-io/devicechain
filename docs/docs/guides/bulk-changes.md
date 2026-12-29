---
title: Device bulk changes
---

# Device bulk changes

Use `dcctl bulk-change` to plan, create, start, inspect, pause, resume, abort or reverse a `config.set` change across devices, and to resolve lines that ended ambiguous. It sets or removes one declared SHARED configuration key.

Bulk changes are served from v1.10, on the device-management GraphQL API (`createBulkChange`, `startBulkChange`, `bulkChange` and the rest are listed in the [GraphQL schema reference](/reference/graphql/)) and through these commands. The original GraphQL operations and `dcctl bulk-change` commands have been covered by the [compatibility policy](../deployment/versioning-policy.md#covered-interfaces) since v1.12. When you connect to a server older than v1.10, `dcctl` reports **this instance does not serve bulk changes**. During a rolling upgrade to v1.10, schema discovery and the answering pod can differ, and only upgraded pods apply lines; **still upgrading; retry** means to wait and retry. An unavailable API is never reported as a missing token.

Snapshot capability discovery through `bulkChangeSnapshotCapabilities` is covered from v1.18.

**Preview features.** Running `config.set` against a snapshot remains an opt-in Preview feature. The `facets.set`, `devices.setEnabled`, `groups.membership` and `commands.send` kinds are also in Preview. These designations do not change the compatibility guarantees for existing operations and flags.

A change runs only once the instance is activated for it: `dcctl bulk-change readiness` lists `config.set` among the executable kinds when the database enforces the device attribute writer protocol and your tenant has no orphaned attribute rows. Start and resume check the same two facts.

After a device-management rollout, including one that sets `DC_FLEET_STRIPED_ACCOUNTING=true`, creating a snapshot bulk change can return the GraphQL code `BULK_CHANGES_NOT_ACTIVATED` with the message `snapshot writers have not converged`. Each replica checks the pods about every 5 seconds and needs 30 uninterrupted seconds of successful checks. Once all device-management pods run the same build with the 100,000-device snapshot preview enabled, allow about 35 seconds and retry the same request.

To opt in to the snapshot Preview, apply `fleetSnapshotScalePreview.enabled: true` in your instance values with `dcctl upgrade --values`. Use matching image references and runtime image IDs on every device-management writer. The convergence wait also applies when resuming a snapshot change. If an older replica returns `OPERATION_NEWER_THAN_SERVER`, wait for the rollout before retrying. The Console progress count `BulkChangeProgress.retrying` includes devices waiting for another attempt.

## Access {#access}

Sign in as a tenant member with `--tenant`, `--email` and `--password`; use `--otp` when sign-in requires it. Select the host with `--server` and `--tls`, or use `--instance` to read its declared host and TLS setting.

Planning, creating, starting, resuming, reversing and resolving require `device:write` and `fleet:operate`. Pause and abort require `device:write`; reads require `device:read`. Agent/service identities and scoped members cannot use these bulk-change operations. The deprecated `dcctl fleet-op` spelling keeps `readiness` alone.

## Start a change in the Console {#console}

Sign in with a personal account that covers the whole tenant. Open **Operate → Bulk changes** with `device:read`. To run a change, your role also needs both `device:write` and `fleet:operate`. A custom role can grant these permissions. The wildcard `*` includes both.

1. Choose **Start a change**. Search for devices or paste up to 10,000 tokens, one per line. Give the change a name and enter one declared SHARED configuration key. Choose a value type and enter the value, or choose **Remove setting**.
2. Set the posting rate, optional pause thresholds and response deadline. Choose **Preview plan**. Check the targets, admitted and refused totals, and examples of refusals. Use **Back** to correct the list or settings and preview again.
3. Choose **Create change** to freeze the targets in READY. If you lose the response, retry from the same preview to reuse its request token. If you left the page, check the list before creating another change.
4. Review the sealed contract, its digest and the device lines. If the plan changed since preview, check the new results before approving. Tick the review box and choose **Start change**. The Console sends the displayed server digest. Creating alone leaves the change idle.

On the detail page, **Pause** stops new posts for a running change. While paused, check the limits, choose **Preview resume**, then **Resume**. A wider contract or a threshold still reached blocks resumption. **Abort** permanently cancels unposted lines of a ready, running or paused change after confirmation. Pause and abort remain available with `device:write` even if you lose `fleet:operate`.

For a dispatched or aborted original, choose **Reverse change** and preview the affected lines. Later changes are protected by default. Overwriting them requires a recent second factor. If prompted, verify with an authenticator code to retry once, or cancel to stop. If you have no second factor, set up an authenticator app first. **Create reversal** produces a separate READY change. Review and start it as above. A reversal cannot itself be reversed.

The configuration workflow above uses explicit device lists. If activation is pending or a replica cannot run the change during an upgrade, refresh and retry after activation or rollout. The terminal examples below cover configuration changes.

## Roll out firmware to an ordered device list {#firmware}

1. In **Operate → Bulk changes**, choose **Start a change → Update firmware** when the kind is available. Use a whole-tenant personal account with `device:read`, `device:write`, `fleet:operate`, `artifact:read` and `artifact:write`. If your profile does not include the `update-management` area (the `default` and `full` profiles do), enable it with `--enable-area update-management`.
2. Enter the available artifact's token and the device tokens in rollout order. Set the rate and maximum in flight. To require the first device to update before the others can reserve, select the canary option. The rollout starts with the canary; the order in which the other devices start is not guaranteed.
3. Preview the artifact digest, recorded signer and targets. Create the change, then review its sealed contract. If the create reply is lost, retry the same request and token. If the digest or signer changed, review the newly sealed contract before approving it. Start with the sealed contract digest.
4. Inspect reserved lines and the exact attempt outcomes. Pause and abort stop new reservations. A line whose reservation committed can still post and settle. Abort cancels lines that were still planned. Read back the change after a lost control reply. An unknown attempt still occupies a slot. An operator cancellation frees its slot without spending the failure budget. A failed canary pauses the change with its reason. To update the remaining devices, create a new change and approve its contract.
5. A line becomes `AMBIGUOUS` when the update's outcome is unknown, or when the update service gives no answer about it for 7 days. After checking the device, record your verdict with [Resolve ambiguous lines](#resolve). If the first (canary) device's line is ambiguous, the change pauses. Resolve that line (this also needs `artifact:write`, and a recent second factor), then resume. If you resolve it as confirmed, the other devices continue. If you resolve it as failed, resume is refused: create a new change. If a device is replaced, the Console shows that its line stopped for that reason. The change does not update the replacement device. To stop waiting for an unknown update, also call `abandonUnknownUpdate` in update-management, with the line's `otaAssignmentToken` as `assignmentToken` and a `reason` (you need `artifact:write`). Check the device's running version before you rely on it.

The device-management GraphQL API exposes the same workflow. Check for an available `ota.assign` entry with protocol 4 in `bulkChangeReadiness.kindAvailability`. Use the same `request` variable for preview and create, for example:

```json
{"request":{"token":"meter-firmware-1","name":"Meter firmware","kind":"ota.assign","deviceTokens":["meter-001","meter-002"],"otaAssign":{"artifactToken":"meter-fw-2","maxInFlight":1,"canaryFirst":true},"safety":{"maxPostsPerSecond":1}}}
```

```graphql
query Preview($request: BulkChangeCreateRequest!) { planBulkChange(request: $request) { otaContract planDigest contractDigest admittedCount refusedCount } }
mutation Create($request: BulkChangeCreateRequest!) { createBulkChange(request: $request) { token contract planDigest contractDigest } }
mutation Start($token: String!, $digest: String!) { startBulkChange(token: $token, contractDigest: $digest) { dispatch } }
query Lines($token: String!) { bulkChangeLines(token: $token, criteria: {pageNumber: 1, pageSize: 20}) { results { ordinal posting code detail otaAssignmentToken otaAttemptToken } } }
```

Compare both digests after creation. Use `bulkChange` to read the current state, `pauseBulkChange` or `abortBulkChange` to stop, and `previewBulkChangeResume` followed by `resumeBulkChange` with the preview's contract digest to resume. OTA lines require `artifact:read`. The signed evidence check `bulkChangeEvidenceExport` and download also require `artifact:read` in addition to the usual export grants.

## Send a command to many devices (Preview) {#commands}

A bulk change of kind `commands.send` sends one command, with the same parameters, to up to 10,000 listed devices, and records the result for each device. **A command that was sent cannot be reversed**, so this kind has no reversal.

1. In **Devices → Bulk changes**, choose **Start a change → Send a command**. Use a whole-tenant personal account with `device:read`, `device:write`, `fleet:operate`, `command:read` and `command:write`.
2. Enter the devices, choose the command and fill in its parameters. The form follows the first device in the list. The preview checks every device: a disabled device, or one whose published profile does not accept the command or its parameters, is refused with a reason.
3. Set the rate, the pause thresholds and the response deadline. The deadline is also how long a command waits for its device.
4. Create the change, review the sealed contract and start it.

Each device's command is an ordinary command: maintenance windows, [control holds](./control-holds.md), device replacement and your tenant's command limits apply exactly as they do when you send one command to that device. If one of them refuses the command, the line shows the same reason. It appears in the device's command history, and the change's line shows its command token.

| Line | Meaning |
| --- | --- |
| `CONFIRMED` | The device reported that the command succeeded. |
| `FAILED` | The device rejected the command, or the command ended without being delivered. |
| `AMBIGUOUS` | The result is unknown. The command may have run. |
| `REFUSED` | The command was never sent to this device. The code says why. |

An ambiguous line is never sent again, not even when you resume the change. An answer counts only until the command expires: a later one is ignored, as it is for a single command. Check the device and [record your verdict](#resolve), which for this kind also needs `command:write`. A line also becomes `AMBIGUOUS` if the command service gives no answer about it for 7 days; if that answer comes later, the line takes it. A command that is still waiting for its device is not ambiguous: its line stays open until the command itself expires. If you delete a device whose command may already have been sent, its line stays `AMBIGUOUS`, with the code `TARGET_ERASED`.

**Pause** stops new commands. **Abort** stops them permanently. A send that is already under way when you pause or abort can still complete for up to about 30 seconds. The change also pauses, and sends nothing more, if the person who approved it loses the permission. Commands already sent cannot be recalled, and their results still arrive. The signed evidence export is not available for this kind.

In the GraphQL API, check for an available `commands.send` entry with protocol 5 in `bulkChangeReadiness.kindAvailability`, then use the same operations as any other change. Read `commandToken` on each line:

```json
{"request":{"token":"dim-lamps-1","name":"Dim lamps","kind":"commands.send","deviceTokens":["lamp-001","lamp-002"],"commandsSend":{"command":"dim","payload":"{\"level\":40}"},"safety":{"maxPostsPerSecond":10,"failureThreshold":5,"settleDeadlineSeconds":3600}}}
```

To send a command to a group, or without a bulk change's preview and pause thresholds, use a [command batch](./commanding-a-fleet.md).

## Plan and create {#plan-and-create}

Prepare a UTF-8 file with one device token per nonempty line, or repeat `--device TOKEN`. Use exactly one target source. At most 10,000 input tokens and 1 MiB of file data are accepted.

```bash
cat > devices.txt <<'EOF'
meter-001
meter-002
EOF

dcctl bulk-change plan --kind config.set --key mode --value eco --type STRING --devices-file devices.txt --tenant acme --email operator@example.com --password <password>
dcctl bulk-change create --kind config.set --key mode --value eco --type STRING --devices-file devices.txt --tenant acme --email operator@example.com --password <password> -o json
```

The plan writes nothing and reports admitted/refused counts, refusal details and server digests. Create freezes the targets in READY and returns the contract and its digest. Missing devices become refused lines.

Use `--value V --type T` with STRING, LONG, DOUBLE, BOOLEAN or JSON, or `--unset` without a value or type. An empty STRING value is valid. Optional limits are `--max-posts-per-second` (default 10, maximum 50), `--failure-threshold` and `--ambiguity-threshold` (positive counts; omitted means no limit), and `--settle-deadline` (default 24h, range 60s–168h; durations or integer seconds).

The default token is SHA-256 of `tenant || exact file bytes || kind || canonical intent`. Repeated `--device` values use their ordered JSON array in place of file bytes. Repeating the identical request replays the original change; changing the request under the same token is a conflict. Line endings affect a file-derived token. Set `--token` to choose one explicitly and `--name` for a display name; the name otherwise defaults to the token. Changing limits with a default token can therefore produce a conflict: choose a new token for a new request.

## Review and start {#review-and-start}

Review the contract returned by create, then copy its exact server `contractDigest` into start. The client never computes an approval digest.

```bash
dcctl bulk-change start <token> --contract-digest <reviewed-server-digest> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change status <token> --watch --tenant acme --email operator@example.com --password <password>
```

Status always displays dispatch and evidence separately. Exit codes:

| Code | Meaning |
| --- | --- |
| 0 | DISPATCHED and evidence CLOSED |
| 1 | Still in progress without watch, an unknown state, an interruption or an error |
| 3 | PAUSED |
| 4 | ABORTED, even if evidence remains OPEN |

DISPATCHED with OPEN evidence is still waiting for device verdicts. Watch keeps polling until evidence closes, the change pauses or aborts, or you interrupt it. With `-o json`, each watch sample is one JSON object on its own line.

## Inspect lines {#inspect-lines}

The Console shows the operation's **Last error** and when it occurred, even after dispatch finishes. The **Retrying** count separately shows how many lines are waiting to retry. The corresponding GraphQL fields are `lastErrorCode`, `lastErrorAt`, and `progress.retrying`.

A line waiting to retry shows **Current retry error**. A line that posted after a retryable error shows **Recovered error**. Refused, skipped, cancelled, and other lines with a recorded retryable error show **Last retryable error**. The Console includes the line's own error time when available. Older GraphQL responders and retries recorded before line timestamps were tracked may supply only the error code.

A `RATE_LIMIT` hold appears as **Pacing**. Posting waits for permits to become available when the operation, tenant, or instance reaches its posting rate limit.

The client reads every page in input ordinal order. Filters are server-side. JSON includes posting, settlement, evidence basis, revisions, errors and redaction facts; CSV quotes commas, quotes and newlines.

```bash
dcctl bulk-change lines <token> --posting POSTED --settlement AMBIGUOUS -o csv --tenant acme --email operator@example.com --password <password>
dcctl bulk-change lines <token> --devices-file devices.txt -o json --tenant acme --email operator@example.com --password <password>
```

Optional `--devices-file` joins the original file to ordinals and adds `inputToken` as caller-supplied provenance, separately from the server's `targetToken`. Use the original file, including its order. Duplicate tokens are normalized the same way as at create. Erased identifiers remain erased. An empty result can mean that lines have expired while the header remains; a missing header is an error.

## Pause, resume and abort {#pause-resume-and-abort}

```bash
dcctl bulk-change pause <token> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change resume <token> --max-posts-per-second 2 --tenant acme --email operator@example.com --password <password>
dcctl bulk-change abort <token> --tenant acme --email operator@example.com --password <password>
```

Pause stops new posts until resume. Omitted resume limits remain unchanged. Resume accepts the rate and threshold flags, and optional `--contract-digest`; without it, the client requests a server resume preview and uses that digest. This release refuses a wider contract or thresholds that remain exceeded.

Abort permanently cancels unposted lines. Posted lines keep settling and evidence can remain OPEN. A control-fence timeout is an error; inspect status before deciding what to do next.

## Reverse a bulk change {#reverse}

A reversal is a new bulk change that puts back, line by line, the value each device held before the original. Only a DISPATCHED or ABORTED bulk change can be reversed, and a reversal cannot itself be reversed.

```bash
dcctl bulk-change reverse <token> --token <reversal-token> --tenant acme --email operator@example.com --password <password>
dcctl bulk-change reverse <token> --token <reversal-token> --create -o json --tenant acme --email operator@example.com --password <password>
```

Without `--create` nothing is written: the server reports how many lines would be reversed, how many changed after the original was applied, how many devices were erased, how many lines another reversal already restored, how many were never applied, and the digests. With `--create` the reversal is created in READY. Review its contract and start it with its `contractDigest`, like any bulk change. Repeating `--create` with the same `--token` and the same request returns the first reversal.

`--token` is required and names the reversal; `--name` defaults to it. `--ordinals 1,4,9` reverses only those lines of the original; omitted, every applied line is reversed. The rate, threshold and `--settle-deadline` flags work as they do at create.

A line whose value changed after the original was applied is refused with CHANGED_SINCE, so a later change is never overwritten by accident. To apply it anyway, add `--override-changed` (every selected line) or `--override-ordinals 4,9` (only those lines). Creating a reversal with an override needs a second factor verified within the last five minutes; see [second factor](#second-factor).

## Resolve ambiguous lines {#resolve}

A line becomes AMBIGUOUS when no device evidence decided it before its deadline. A person can record a verdict on it:

```bash
dcctl bulk-change resolve <token> --ordinals 3,7 --verdict confirmed --note "checked on site" --tenant acme --email operator@example.com --password <password>
dcctl bulk-change resolve <token> --all-ambiguous --verdict failed --note "devices offline since the outage" --tenant acme --email operator@example.com --password <password>
```

Select lines with `--ordinals` or every ambiguous line with `--all-ambiguous`. `--verdict` is `confirmed` or `failed`, and `--note` (1 to 1000 characters) says why. Lines that are not ambiguous are left unchanged. A verdict is a person's judgement, not device evidence: if a later report contradicts it, the line keeps the verdict and its evidence flag is set, visible in `lines -o json`. Resolving always needs a recent second factor.

## Second factor {#second-factor}

Resolving, and creating a reversal with an override, need your own sign-in with a second factor verified within the last five minutes. An account without a second factor is refused; set up an authenticator app first. Agent and service identities are always refused.

dcctl signs in when the command starts, so a code given with `--otp` is normally fresh enough. When the server still asks for a fresher one (for example, the sign-in used a recovery code, which does not count here), the command signs in again once and asks for a new authenticator code at the terminal. Without a terminal it stops and names `--otp`: run the command again with a new code. The request is sent again only after that refusal, which writes nothing.

## Signed evidence {#signed-evidence}

Signed evidence has been covered by the compatibility policy since v1.16.

A bulk change's evidence can be exported as one signed file: its contract and approvals, every target with its posting and settlement outcome, and its journal, captured from one consistent view of what the instance recorded. An auditor verifies the file offline, without access to the instance. A `DISPATCHED` or `ABORTED` change can be exported while its evidence is retained; `OPEN` evidence means some outcomes may still settle, and a later export captures them. The file holds approved configuration values and the names of the people who proposed and approved the change, so store it as you would those records.

**The instance operator sets up the issuer once and hands out its trust.** Sign in with an identity that holds `settings:write` (initializing) or `settings:read` (trust); no tenant is selected:

```bash
dcctl bulk-change evidence initialize --server dc.example.com --tls --email operator@example.com --password "$DC_PASSWORD"
dcctl bulk-change evidence trust --out trust.json --server dc.example.com --tls --email operator@example.com --password "$DC_PASSWORD"
```

Until `initialize` has run, every export is refused with `EVIDENCE_UNAVAILABLE`. `trust` prints the issuer ID and writes the public trust document: the instance's evidence keys with when each was activated, retired or revoked. Give the document and the issuer ID to auditors through a channel of your own, not through the instance they are checking. Fetch it and hand it over again after any key change and after a restore: a revoked key fails verification only for a verifier whose trust document says it is revoked. Restoring an older backup can bring back an older key registry; compare the restored instance's trust document with the last one you handed out before exports resume. The same operations are on device-management's admin API, `/api/device-management/admin/graphql`, which accepts identity tokens only.

**A tenant member exports.** It needs `device:read` and `fleet:export-evidence`, a whole-tenant membership and HTTPS:

```bash
dcctl bulk-change evidence export CHANGE --out change.dcevidence --tenant TENANT --server dc.example.com --tls --email you@example.com --password "$DC_PASSWORD"
```

The file is written to `--out` only once it has arrived complete and names your tenant and that change; a failed or interrupted download leaves `--out` as it was. `EVIDENCE_BUSY` means the instance is already preparing other exports; retry shortly. **still upgrading; retry** means the request reached a replica that does not serve evidence yet.

The export check and the download both require the sign-in behind your token to still be open, and the download checks it again before it sends the file. Once you sign out, or your account's sessions are ended, a check or download made with a token from that sign-in is refused even though the token has not yet expired. Sign in again with a membership and grants that qualify.

**An auditor verifies**, with the operator's trust document and issuer ID and the tenant the file must belong to:

```bash
dcctl bulk-change evidence verify change.dcevidence --trust trust.json --issuer ISSUER --tenant TENANT --change CHANGE
```

`verify` reads local files only. It exits non-zero on any failure, and only after every check passed prints the issuer, tenant, change, capture time, evidence state and the ID of the trust document used. The signature attests to what the instance recorded at capture time, in the issuer's clock; it is not a statement by the devices.

### Limits {#evidence-limits}

Each export is bounded. A change whose evidence is over a limit is refused; no partial or split file is ever produced.

| Limit | Value |
| --- | --- |
| File size, signature included | 128 MiB (134,217,728 bytes) |
| One record in the file | 1 MiB |
| Targets in one export | 10,000 |
| Journal events in one export | 50,000 |
| Capture, staging and signing, before the first byte is sent | 30 seconds |
| One download on the server, transfer included | 120 seconds |
| One download in `dcctl` | 180 seconds |
| Exports in progress on one device-management replica | 2, at most 1 per tenant |
| Staging volume per replica (`evidenceSpoolMiB`) | 288 MiB minimum, 320 MiB default |

The table lists common export refusals. These responses carry no evidence file.

| Status | Code | Meaning |
| --- | --- | --- |
| 404 | `EVIDENCE_NOT_FOUND` | The token is missing or invalid, or there is no matching change in your tenant. |
| 409 | `EVIDENCE_NOT_READY` | The change is still in progress or was aborted before a plan was recorded. |
| 410 | `EVIDENCE_PURGED` | The evidence retention period ended or some evidence has been purged. Retrying gives the same answer. |
| 413 | `EVIDENCE_TOO_LARGE` | The change's evidence is complete but over a limit in the table. Retrying gives the same answer: the change cannot be exported as one signed file. |
| 429 | `EVIDENCE_BUSY` | The replica is already preparing two exports, or one for your tenant. Retry after the `Retry-After` interval. |
| 503 | `EVIDENCE_UNAVAILABLE` | The export could not be prepared. Check that the issuer is initialized and the staging disk is available. A capture that exceeds 30 seconds also returns this code and discards the staged content. |

## Sizing {#sizing}

Running bulk changes adds write load on the relational database (Postgres). Measured with one tenant posting at the cap of 50 posts per second, the Postgres primary flushed its write-ahead log roughly 40% more often and used about 0.3 of a CPU core more. NATS JetStream load did not change.

Put Postgres and NATS JetStream on separate disks. On a shared disk, the extra fsyncs queue with JetStream's own writes and can raise the latency of message acknowledgements.

See the [command reference](../reference/dcctl.md#dcctl-bulk-change) for every flag.
