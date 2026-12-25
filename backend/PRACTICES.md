# Backend practices

Read the matching practice before you choose or write a helper. Use the
[shared patterns catalog](core/PATTERNS.md) to find the helper and its limits.

| If your change… | Read |
| --- | --- |
| elects a worker, grants authority, or takes over after a restart | [1. Ownership at the effect](#1-ownership-at-the-effect) |
| resolves a name before a wait, delete, or retry | [2. Identity across retries](#2-identity-across-retries) |
| adds a tenant cache, queue, dead letter, purge, or sweep | [3. Tenant isolation in flight](#3-tenant-isolation-in-flight) |
| sends a command or commits to a store whose reply can be lost | [4. Uncertain outcomes](#4-uncertain-outcomes) |
| publishes work created by a database write or consumes broker deliveries | [5. Commit, publish, and acknowledge](#5-commit-publish-and-acknowledge) |
| reads or changes related rows, or takes more than one lock | [6. Consistency and lock order](#6-consistency-and-lock-order) |
| scans in batches, adds background workers, or holds a pool slot | [7. Fairness and resource budgets](#7-fairness-and-resource-budgets) |
| introduces an expiry, timeout, or timestamp used to order work | [8. Clocks and deadlines](#8-clocks-and-deadlines) |
| changes a schema, grant, configuration, or stored format | [9. Rolling upgrades and live migrations](#9-rolling-upgrades-and-live-migrations) |
| adds a shutdown path, multi-step operation, or restore procedure | [10. Recovery from interruption](#10-recovery-from-interruption) |

### Review questions

1. What stops an old owner acting after takeover, suspension or restart?
2. Which immutable identity survives rename, deletion, reuse and retry?
3. Can another tenant's cache entry, queued work, dead letter or sweep affect this tenant?
4. If the answer disappears after the send, how do we determine what happened?
5. What happens when messages arrive twice, out of order or between database commits?
6. Which rows must agree, which locks are taken first, and can either transaction lose the race safely?
7. Can the smallest supported pool and busiest tenant still leave other work enough capacity and time?
8. What happens during a clock step, a long lock wait or expiry immediately before the effect?
9. Can warmed old binaries, new binaries and recovery tools operate together under real traffic?
10. After each possible interruption or partial restore, what durable evidence permits safe completion?

## 1. Ownership at the effect

**Use this when** a lease, lock, process registration, or grant allows a worker to act.

**Rule** Give each acquisition a distinct generation. The recipient must reject stale ownership or revoked authority at the effect.

1. Register the actual process and bind the grant to its boot, tenant, operation, and generation before it serves.
2. Stop new work on ownership loss. Require retirement evidence tied to the original session before clearing it.
3. Recheck authority inside the writing transaction or enforce a generation at the external destination. Confirm advisory unlock or discard the session if its state is uncertain.

**Helper** Use [`rdb.WallNow`](core/PATTERNS.md#decide-or-stamp-something-with-the-databases-wall-clock-after-a-lock-wait) for lease expiry after a lock wait.
For exclusive SQL work on the lock's connection, use [`rdb.RdbManager.SingletonPassSession`](core/rdb/pass.go).

**Example** Device State's [`affinity.Fence.Mutate`](services/device-state/affinity/fence.go) checks the owner and generation under a lock held through commit.

**Wrong assumption** Owning a lease at the start lets the worker finish after a takeover.

**Test** Pause the owner, transfer the lease, and resume it at the effect. Assert that stale work cannot commit.
See [`affinity_test.TestATakeoverWaitsForTheStalledOwnerAndFencesItOut`](services/device-state/affinity/fence_integration_test.go).

## 2. Identity across retries

**Use this when** a request resolves a token, then waits, checks references, or retries a write.

**Rule** Pin the immutable identity when admitting the work. Apply it only to that identity and the expected generation.

1. Carry the tenant incarnation, row ID, and hardware generation where each applies.
2. Relock the original row. Check the name or revision when the operation depends on it, then check references under the lock.
3. Mutate by the pinned ID and refuse a changed target. Keep the same identity across retries.

**Helper** Use [`rdb.LockPinned`](core/PATTERNS.md#lock-a-row-you-read-earlier-and-refuse-if-it-was-replaced-meanwhile).

**Example** Device Management's [`model.Api.DeleteDeviceType`](services/device-management/model/api_delete.go) locks the selected ID, checks the token and references, then deletes by ID.

**Wrong assumption** The same token always resolves to the same object.

**Test** Pause after lookup. Rename or delete the target and reuse the token. Resume and assert the replacement survives.
See [`model.TestProviderDeleteTargetsCheckedRowAfterTokenReuse`](services/ai-inference/model/api_concurrent_provider_test.go).

## 3. Tenant isolation in flight

**Use this when** work crosses a cache, queue, dead letter, or purge boundary, or a sweep discovers tenants.

**Rule** Carry tenant identity and incarnation to every delayed effect. Enforce both at the destination, including on failure paths.

1. Use system scope only for discovery. Enter a tenant scope from an unprivileged context before processing each result.
2. Scope cache keys by tenant, incarnation, and relevant caller authority. Recheck a completed lookup after invalidation before returning it.
3. Carry the same identity on queue retries and dead-letter writeback. Require a purge destination to reject stale epochs or enforce a cutoff before allowing reuse.

**Helper** Use [`controljournal.LockCaptureFence`](core/PATTERNS.md#hold-off-a-tenant-purge-until-a-transaction-that-read-the-incarnation-commits) when a SQL transaction must hold the purge fence through commit.

**Example** Device Management's [`model.Api.acknowledgeControlFloor`](services/device-management/model/control_floor.go) takes the purge fence before acknowledging a floor under tenant scope.

**Wrong assumption** A scoped query or cache eviction also revokes work already in flight.

**Test** Hold a lookup, delivery, or erase request, purge and recreate the tenant, then release it. Assert that successor data stays intact and another tenant with matching names sees no effect.
See [`admin.TestPostgresPurgeEpochBufferedReceipt`](services/user-management/admin/tenant_purge_epoch_integration_test.go) for a queued receipt refused after token reuse.

## 4. Uncertain outcomes

**Use this when** a send or commit can take effect before its answer reaches the caller.

**Rule** Distinguish confirmed acceptance, explicit refusal, proven non-delivery, and unknown outcomes. Retry the effect only with proof of non-delivery or destination deduplication under the same operation ID.

1. Persist the original operation ID, target, and transport before sending.
2. Keep unknown attempts pending. Reconcile using a receipt or a read from the destination that identifies that attempt.
3. Retry settlement independently. Preserve the original reservation and any recovery evidence across a restart.

**Helper** For reserved commands, use [`cmddownlink.ReservedDispatch.Send`](core/PATTERNS.md#send-and-recover-a-reserved-command-handoff) and [`cmddownlink.ReservationClient.ReplaySettlement`](core/PATTERNS.md#send-and-recover-a-reserved-command-handoff).

**Example** Command Delivery's [`processor.CommandDeliveryProcessor.deliverReservedCommand`](services/command-delivery/processor/broker_handoff.go) binds the broker send to the reserved command and lets settlement replay from the saved receipt.

**Wrong assumption** A timeout means a fresh send or a switch to another transport is safe.

**Test** Drop the reply after acceptance, restart the sender, and count effects while recovering the original attempt.
See [`processor.TestBrokerHandoffLostAckDoesNotPublishAgain`](services/command-delivery/processor/broker_handoff_test.go) for retrying settlement without a second send.

## 5. Commit, publish, and acknowledge

**Use this when** a database change triggers downstream work, or a consumer can reconnect, retry, or exhaust delivery.

**Rule** Commit a durable outbox record with the state change and make consumers tolerate replay. Acknowledge a delivery only after durable completion or a recorded terminal disposition.

1. Publish with a stable message ID. Define which key needs order and keep later work from overtaking unfinished work for that key.
2. Record completion per destination. Retry unfinished work and make duplicate or older deliveries harmless.
3. Decide which work can safely wait for initial dial or reconnect. Refuse work that would become unsafe while buffered. On the final delivery, preserve recoverable work or record the terminal outcome.

**Helper** Use [`core.ForEachTenant`](core/PATTERNS.md#run-a-pass-over-every-tenant-one-tenants-failure-not-stopping-the-rest) for tenant-scoped relay passes with independent failures.

**Example** Device Management's [`model.Api.drainTenantAlarmEvents`](services/device-management/model/alarm_event_outbox.go) publishes queued alarms with stable deduplication IDs and removes only acknowledged rows.

**Wrong assumption** Database commit order guarantees delivery order, or a broker acknowledgement proves every downstream effect.

**Test** Crash around commit, publish, and acknowledge. Deliver twice and out of order. Assert one effective result per destination and the required order.
See [`model.TestAlarmOutboxCrashRecoveryAndHealthyReply`](services/device-management/model/alarm_event_outbox_test.go) for restarting with committed work still queued.

## 6. Consistency and lock order

**Use this when** a result or effect depends on several reads, a pair of writes, or more than one lock.

**Rule** Read related values from one snapshot and write them in one transaction. Use a lock order shared by all writers, with bounded waits and stale-write checks.

1. Use the same transaction handle for a page and its count, or for a destination and its credential. Finish the transaction before making a network call.
2. Account for foreign keys, triggers, purge, and old writers in the lock order. Acquire locks of the same kind in stable key order.
3. Retry the whole operation after a classified rollback, with the original identity and a fresh check. Reconcile an unknown commit as in [section 4](#4-uncertain-outcomes).

**Helper** Use [`rdb.RdbManager.ReadSnapshot`](core/PATTERNS.md#read-several-statements-that-must-agree-or-a-page-together-with-its-total) and [`rdb.IsTransactionConflict`](core/PATTERNS.md#classify-a-postgres-error).

**Example** AI Inference's [`inference.Resolver.resolve`](services/ai-inference/inference/resolve.go) reads the provider and its key in one snapshot.

**Wrong assumption** Two correct statements see the same state, or a lock order in one handler controls all writers.

**Test** Rotate a credential between reads and fail the second write. Assert that every observed pair is complete. Force both lock schedules and verify that a losing transaction leaves no partial write.
See [`inference.TestResolveProviderCredentialPairPG`](services/ai-inference/inference/resolve_integration_test.go) for the concurrent read case.

## 7. Fairness and resource budgets

**Use this when** tenants share a queue, worker, database pool, or memory budget.

**Rule** Bound work per tenant and count the resources used along the whole call chain. Reserve capacity for foreground work and renewals.

1. Rotate tenants and page within each turn. Save a cursor and advance past slow or failed work while retaining it for a later turn.
2. Account for nested checkouts, pinned sessions, retained batches, and concurrency. Release each batch before fetching more.
3. Set a maximum wait for healthy tenants and compare it with their deadlines.

**Helper** Use [`core.ForEachTenantN`](core/PATTERNS.md#run-a-pass-over-every-tenant-one-tenants-failure-not-stopping-the-rest) to cap concurrent tenant work and [`rdb.FindKeysetPage`](core/PATTERNS.md#continue-a-tenant-scoped-page-from-a-saved-row-position) to resume a tenant page.

**Example** Command Delivery's [`model.Api.syncEnforcingVerdicts`](services/command-delivery/model/control_dispatch_worker.go) gives each tenant a bounded turn and puts extra pages behind waiting tenants.

**Wrong assumption** A page or worker limit alone guarantees fair service or enough free connections.

**Test** Use the smallest supported pool, flood a tenant, and stall its first page. Assert a bound on healthy tenants' wait and on foreground latency.
See [`model.TestStalledTenantsCannotStarveAVerdict`](services/command-delivery/model/control_dispatch_turns_test.go) for stalled tenant turns.

## 8. Clocks and deadlines

**Use this when** a change checks expiry, orders attempts, or converts a duration into a timeout.

**Rule** Use durable increasing generations for identity and order. Use the database wall clock for SQL validity and monotonic elapsed time for local waits.

1. Read database time after the last statement that can block. Roll back effects whose authorization expired during the wait.
2. Preserve a positive timeout when converting units. Refuse an exhausted budget before starting more work.
3. Re-establish elapsed-time evidence after restart before making a decision that needs it.

**Helper** Use [`rdb.WallNow`](core/PATTERNS.md#decide-or-stamp-something-with-the-databases-wall-clock-after-a-lock-wait).

**Example** Command Delivery's [`model.Api.writeFloorBatch`](services/command-delivery/model/control_floor_batch.go) rechecks expiry after the upsert and rolls back lapsed evidence.

**Wrong assumption** A timestamp is unique, every clock moves forward, or a timeout measured before a wait is still available.

**Test** Repeat timestamps, step the wall clock backwards, cross expiry during a lock wait, and pass a positive budget below one millisecond. Assert stale work is refused and the timeout stays enabled.
See [`model.TestEnforcingFloorBatchClockAfterTheUpsert`](services/command-delivery/model/control_floor_batch_test.go) for the post-upsert clock read.

## 9. Rolling upgrades and live migrations

**Use this when** old and new binaries share a schema, grant, configuration, or saved format.

**Rule** Expand compatibility before rollout and remove old behavior only after its users have drained and the compatibility policy allows it. Live migrations must replay after interruption and keep writer stalls within budget through commit.

1. Inventory old and new readers, writers, purge, and recovery tools. Keep old writes valid under the expanded schema and keep served interfaces additive.
2. Append re-runnable migrations with snapshot types. Split schema changes and backfills so each committed intermediate state can be checked and resumed.
3. Bound lock acquisition and work separately. Measure writer blocking through commit. Retry only known rolled-back attempts.

**Helper** Use [`rdb.AlterBusyTable`](core/PATTERNS.md#add-a-trigger-or-constraint-to-tables-that-live-pods-keep-writing) for a busy table and [`controljournal.CheckWriterIsolation`](core/PATTERNS.md#check-the-isolation-defaults-of-device-attribute-writers-before-upgrading) where the migration depends on writer isolation defaults.

**Example** Device Management's [`schema.NewControlGuardV20Schema`](services/device-management/schema/migration_control_guard_v20.go) installs the trigger and changes the policy under separate locks, checking the intermediate catalog on restart.

**Wrong assumption** A clean install or a short lock timeout proves an upgrade is safe for live writers.

**Test** Warm old connections and run old and new binaries against live writes. Interrupt and replay each migration step. Check rows, schema, and maximum writer stall.
See [`main.TestUpgradeUnderOldWriters`](tools/migrationdiff/upgrade_locks_integration_test.go) for sustained old-style SQL writers.

## 10. Recovery from interruption

**Use this when** a worker shuts down, an operation spans durable steps, or stores can be restored independently.

**Rule** Persist identity, intent, and recovery evidence before irreversible steps. Resume only work still owed and keep service closed wherever surviving evidence cannot establish a safe state.

1. Stop intake, cancel and join workers, and leave accepted work complete, durably recoverable, or explicitly accounted for as loss.
2. Persist the before-image and original operation identity. Apply each step conditionally and keep its completion evidence.
3. After restart or partial restore, reconcile all surviving stores before reopening. Preserve newer ownership and require evidence before releasing a hold.

**Helper** For prepared activations, use [`controljournal.CaptureUndo`](core/PATTERNS.md#restore-a-prepared-activation-under-the-owner-lock), [`controljournal.AbortPrepared`](core/PATTERNS.md#restore-a-prepared-activation-under-the-owner-lock), and [`controljournal.CheckOwnerRecovery`](core/PATTERNS.md#restore-a-prepared-activation-under-the-owner-lock).

**Example** Device Management's [`model.Api.applyDeviceStep`](services/device-management/model/control_activation_v20.go) records the prior release at prepare time and checks the stored abort evidence before replaying recovery.

**Wrong assumption** Retrying the original request reconstructs the state from before the interruption.

**Test** Kill the worker after each durable step and restore each store independently. Retry twice and assert safe completion or refusal before reopening.
See [`model.TestClaimsV20DMAbortRecovery`](services/device-management/model/control_recovery_test.go) for replay after a lost reply and a new boot.
