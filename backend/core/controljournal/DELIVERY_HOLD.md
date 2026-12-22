# Owner delivery holds

The coordinator supplies a signed `DeliveryOperation` to each owner's
`AnswerDelivery`. The private `/internal/claims/v2/delivery` listener stays unbound while enforcement is compiled off.
It is independent of claim mutation seals and of the activation receipt
vocabulary. A hold neither commits nor cancels an epoch.

## Coordinator obligations

After global COMMIT, loss of exclusion or participation evidence must fence
the tenant. Suppress Active, persist the recovery decision and accept an
audited SHADOW return. Never issue ABORT for the committed epoch.

Resolve both owners independently against the qualified inventory and
current registry. Require support from every writer and verify tenant
lifecycle, incarnation, placement, purge floors and global COMMIT. For each
store set `Held` to its exact original binding including its local floor.
Set the current endorsed `Boot` and a fresh UTC microsecond `Deadline`
within `OperationLifetime`. Leave `Return` and `Release` nil. Sign the
encoded bytes under `PurposeActivationBinding`.

Qualify only the owner that still owes an answer, with a fresh pod
inventory and a capability probe of its own writers. Do not contact its
peer and do not read the store: an unreachable peer, a recent readiness
read or an unsettled send must not delay a hold. The owner checks its own
guard, binding and placement in the transaction that applies the hold.

Verify each response with `DeliveryOperation.VerifyAnswer` against the
exact request and the independently established live boot. Persist both
acknowledgements before continuing the original ACK and release. Reuse the
original RELEASE bytes if already decided. A store may still be PREPARED
locally when the global decision arrives, or it may already have released.
A hold remains effective across every intermediate ACK and release.
Settlement and status remain available. Missing route evidence cannot
authorize normal delivery or block this restricted recovery.

Promote the queued SHADOW return atomically with completion of the held
request. Only after verifying and durably recording both SHADOW RELEASED
answers may the coordinator sign another delivery operation naming the
same `Held`, the fresh SHADOW proof in `Return` with the receiving store's
floor, and the exact UM authorization in `Release`. That signature attests
to both stores' completed return. Each owner also checks its own released
identity, history, projection, absence of a stage and identical release
bytes. A regular RELEASED request alone never lifts a hold.

Retry missing answers with a fresh boot and deadline, including after key
rotation. The response signs the request digest, current endorsement and
database observation time under `PurposeOwnerOperation`. A lost response
does not require repeating a state change. Keep the coordinator fenced
until both lift acknowledgements have been verified and persisted.

## Recovery across placement advances

A queued SHADOW return inherits the old pin. A separately admitted return
can have a later pin. In either case the signed continuity must cover the
held epoch and generation in the same uninterrupted interval. The group,
tenant, incarnation and receiving store's floor stay fixed. Never substitute
the live generation into a historical binding.

UM requests both lifts on every return from a completed ENFORCE. A store
with no outstanding hold confirms the exact preceding release. A store
with a different open hold refuses. After both SHADOW RELEASED receipts
are durable, UM keeps the request in RELEASE with the interval protected.
A worker that loses an answer or restarts renews continuity from the open
lease, resolves current boots and retries both lifts with the stored release.
The two owners persist their own results. UM verifies both replies again
under the request lock and records the pair as COMPLETE in the transaction
that settles the interval. No expiring transport evidence has to survive
a restart.
