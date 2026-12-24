// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// batchInsertChunk is how many command rows go into one INSERT.
//
// 🔴 IT IS NOT A STYLE CHOICE — A SINGLE STATEMENT CANNOT CARRY A FULL-CEILING BATCH. The
// Postgres extended protocol caps a statement at 65,535 bind parameters; a command row
// binds well over a dozen columns, so ten thousand rows in one statement is roughly
// 160,000 binds and fails outright. The chunks all run INSIDE the one transaction, so
// atomicity is untouched — this is about statement size, not about commit scope.
//
// It is sized against the SMALLER of the two engines this code runs on: SQLite (the unit
// tests) caps a statement at 32,766 variables. A command row binds 39 columns since the cause
// columns were added, so 1,000 rows (39,000 binds) passed Postgres and failed SQLite; 500 rows
// is 19,500 binds, with room for the row to grow again.
const batchInsertChunk = 500

// BatchEnqueueValidator is the batch counterpart of CommandEnqueueValidator: it asks the
// owner of the devices and the command vocabulary which of MANY devices may receive one
// command.
//
// It answers with refusals only — a device that may receive the command produces no entry —
// so a healthy fleet costs an empty response rather than one verdict per device. An error
// means the check could not be PERFORMED and the caller must fail closed.
type BatchEnqueueValidator interface {
	ValidateEnqueueBatch(ctx context.Context, deviceTokens []string, commandKey string,
		payload []byte) ([]BatchDeviceRefusal, map[string]uint64, error)
}

// CreateCommandBatch issues one command to many devices as a single, recorded operation.
//
// The ORDER of the steps below is the design, not an implementation detail, and two of them
// were wrong in the first draft of this feature:
//
//  1. REPLAY PROBE FIRST — before target resolution, before remote validation, before the
//     ceiling. This mirrors CreateCommand and is a correctness requirement for the same
//     reason: anything that can say no in front of the probe says no to a call that would
//     have created nothing. A client whose request timed out and retried with the same
//     token must get its original batch back, not a ceiling refusal — and must not
//     re-resolve a ten-thousand-member group to find that out.
//  2. RESOLVE and VALIDATE, both outside the transaction. Remote calls do not belong
//     inside a transaction holding a per-tenant lock, and a device-management outage must
//     fail the whole batch cleanly with the token unspent.
//  3. ONE TRANSACTION for the lock, the count, the batch row and every command row.
//
// 🔴 STEP 3 IS ALL-OR-NOTHING, AND THE IDEMPOTENCY OF THIS WHOLE MUTATION DEPENDS ON IT.
// The natural implementation writes the batch row first to obtain its id, then opens a
// transaction for the commands. A crash between those two commits a batch row with zero
// commands — and because the token now exists, EVERY later replay matches it and returns
// resolved=N, accepted=0, forever. The idempotency key would have converted a transient
// crash into a permanently dead fleet write that reports success-shaped data. The batch row
// is therefore inserted inside the transaction, where its id is available to the same
// transaction.
//
// 🔴 IT RETURNS TWO REJECTION TYPES, and whatever wires this up must handle BOTH.
// *EnqueueRejected covers the request-shaped refusals (ambiguous target, too large, bad
// JSON, unusable group); *BatchRejected covers the two that need to name devices
// (partial-refused, ceiling) and is the more operationally common of the pair. A GraphQL
// layer that only errors.As the first would sanitize the most frequent refusals into opaque
// server errors — telling a tenant the platform is broken when it has just declined their
// request for a stated, fixable reason. A plain error means the batch could not be DECIDED.
func (api *Api) CreateCommandBatch(ctx context.Context, request *CommandBatchCreateRequest) (*CommandBatch, error) {
	acct := batchAccounting{targetKind: requestTargetKindLabel(request)}
	created, err := api.decideCommandBatch(ctx, request, control.FromClaims(callerClaims(ctx), false), &acct, nil, nil)
	api.recordBatchOutcome(&acct, err)
	return created, err
}

// batchOptions are what an IN-PROCESS caller (the campaign scheduler) may add to a batch
// decision. Nothing on the served API reaches them.
type batchOptions struct {
	// fence runs under the tenant batch lock, inside the creating transaction, before anything
	// is written. An error aborts the batch and is returned as it is. It is how the scheduler
	// proves, against everyone else who takes the same lock, that the work it is about to send
	// is still its to send.
	fence func(tx *gorm.DB) error
	// campaign marks the batch as a campaign's scheduled cycle: its commands are this service's
	// own effect, so the control-admission evidence names this service as the writer, not
	// whoever's token the scheduler pass happens to run under.
	campaign       bool
	expected       map[string]frozenUnit
	settleReplaced func(*gorm.DB, []BatchDeviceRefusal) error
	// refusals, when set, receives the COMPLETE per-device refusal list of a batch this call
	// created. The stored record keeps at most a hundred per code; an in-process caller that
	// tracks every device needs every refusal. Left untouched on a replay, whose refusals this
	// call did not decide.
	refusals *[]BatchDeviceRefusal
	receipt  **enqueueControlReceipt
}

// batchAccounting is what the metrics need at the point the answer is known.
//
// Two of its fields — replay and refusals — cannot be read off the returned batch at all:
// a replay and a fresh create are indistinguishable by construction, and a refusal's
// attribution is computed inside the transaction and kept nowhere else. The other two,
// targetKind and accepted, DO duplicate fields on the batch, deliberately: the paths that
// return someone else's batch (a replay, and the loser of a create race) must not report
// that batch's numbers as this call's work.
type batchAccounting struct {
	targetKind string
	replay     bool
	accepted   int
	// refusals is a TALLY, not a list, and that is a size decision rather than a style
	// one. A ten-thousand-device batch refused at the ceiling produces ten thousand
	// refusals whose entire metric output is one label pair — so a slice would carry
	// 320 KB to describe a single counter increment, and the emit loop would take the
	// CounterVec's lock ten thousand times to add ten thousand ones. The label space is
	// closed (see metricSafeCodes), so the tally can never be larger than a few dozen
	// entries however large the fleet is.
	refusals     map[refusalRecord]int
	refusalTotal int
}

// refusalRecord is one refusal already attributed to the bound responsible for it.
type refusalRecord struct {
	code  RejectionCode
	bound string
}

func (a *batchAccounting) refuse(code RejectionCode, bound string) {
	if a.refusals == nil {
		a.refusals = make(map[refusalRecord]int, 4)
	}
	a.refusals[refusalRecord{code: code, bound: bound}]++
	a.refusalTotal++
}

// recordBatchOutcome emits the counters for one decided batch.
//
// 🔴 IT RUNS AFTER THE TRANSACTION, NOT INSIDE IT, AND THAT IS WHY THE ACCOUNTING
// STRUCT EXISTS AT ALL. The per-device ceiling refusals are decided inside the
// transaction that also writes the rows; incrementing a counter there would count
// refusals from a batch that then rolled back — and a Prometheus counter has no
// rollback, so the miscount is permanent and invisible. Decide inside, emit outside.
//
// 🔑 THE TWO COUNTERS HAVE DIFFERENT UNITS, DELIBERATELY, AND CONFLATING THEM IS THE
// EASY MISTAKE HERE.
//
//   - batch_refusals_total counts refusal EVENTS: one per refused device where devices
//     were what got refused, and exactly ONE for a batch refused as a unit. That is what
//     lets it answer "what is refusing fleet writes" for request-shaped refusals — a
//     malformed target or an oversized request refuses no device in particular, and a
//     per-device counter would report nothing at all for them.
//   - batch_devices_total counts DEVICES, and only for a batch that was created. A batch
//     refused whole enqueued to nobody, so counting its target set as "refused devices"
//     would report a fleet-sized device event for a request that never reached the fleet.
//
// So the two do not sum to each other and are not meant to.
func (api *Api) recordBatchOutcome(acct *batchAccounting, err error) {
	switch rejection, isRejection := rejectionCodeOf(err); {
	case acct.replay:
		api.BatchMetrics.recordEnqueue(acct.targetKind, outcomeReplayed)
		return
	case err != nil && !isRejection:
		// 🔴 UNDECIDED IS NOT REFUSED, AND FOLDING THE TWO WOULD HIDE AN OUTAGE INSIDE A
		// GOVERNANCE SIGNAL. A refusal is a verdict the platform reached; this is the
		// platform failing to reach one — device-management unreachable, the database
		// down. They call for opposite responses, and a spike in one reading as a spike
		// in the other is how "the tenant is misusing batches" gets diagnosed during an
		// outage. Nothing else is emitted: no target was decided, no device was refused.
		api.BatchMetrics.recordEnqueue(acct.targetKind, outcomeUndecided)
		return
	case err != nil:
		api.BatchMetrics.recordEnqueue(acct.targetKind, outcomeRefused)
		// A refusal raised before any target was resolved carries no attribution of its
		// own, so it is classified from the error — but only when nothing else has been
		// recorded, because the site that CAN attribute a refusal (the ceiling, which
		// knows which bound caused it) already has.
		if len(acct.refusals) == 0 {
			acct.refuse(rejection, boundNone)
		}
	default:
		api.BatchMetrics.recordEnqueue(acct.targetKind, outcomeCreated)
		api.BatchMetrics.recordDevices(dispositionAccepted, acct.accepted)
		api.BatchMetrics.recordDevices(dispositionRefused, acct.refusalTotal)
	}
	for refusal, count := range acct.refusals {
		api.BatchMetrics.recordRefusal(refusal.code, refusal.bound, count)
	}
}

// rejectionCodeOf reports the classification a refusal carries, if it is a refusal at
// all. A plain error means the batch could not be DECIDED, which is not a refusal and
// must not be counted as one — that distinction is the whole reason these two rejection
// types exist rather than a bare error.
func rejectionCodeOf(err error) (RejectionCode, bool) {
	var batchRejected *BatchRejected
	if errors.As(err, &batchRejected) {
		return batchRejected.Code, true
	}
	var enqueueRejected *EnqueueRejected
	if errors.As(err, &enqueueRejected) {
		return enqueueRejected.Code, true
	}
	return "", false
}

// class is the batch's origin class, a required positional argument so every caller states one:
// it is stamped on the batch row and on every command the batch writes. A replay returns the
// first batch, and its class, unchanged.
func (api *Api) decideCommandBatch(ctx context.Context, request *CommandBatchCreateRequest, class control.Class,
	acct *batchAccounting, retry *retryPlan, opts *batchOptions) (*CommandBatch, error) {
	existing, replay, err := api.liveBatchByToken(ctx, request.Token)
	if err != nil {
		return nil, err
	}
	if replay {
		if err := retryProvenance(existing, request.Token, retry); err != nil {
			return nil, err
		}
		acct.replay = true
		acct.targetKind = targetKindLabel(BatchTargetKind(existing.TargetKind))
		// The token IS the identity: the first write wins and a differing re-request does
		// not mutate it. A partially-admitted batch is NOT topped up on replay — it is the
		// same batch, and admitting more devices under the same token would make `accepted`
		// a moving number and the record un-auditable.
		return existing, nil
	}

	if err := validateBatchRequest(request); err != nil {
		return nil, err
	}
	payload, expiresAt, err := api.batchPayloadAndTTL(request)
	if err != nil {
		return nil, err
	}

	targets, err := api.resolveBatchTargets(ctx, request)
	if err != nil {
		return nil, err
	}
	// From here the kind is a RESOLVED fact rather than what the request appeared to ask
	// for. They agree today; taking it from the target keeps that from being an
	// assumption the metric quietly depends on.
	acct.targetKind = targetKindLabel(targets.kind)

	refusals, incarnations, units, err := api.validateBatchTargets(ctx, targets.deviceTokens, request.Name, payload)
	if err != nil {
		return nil, err
	}
	admissible := withoutRefused(targets.deviceTokens, refusals)

	// A retry copies a command decided for specific devices, not for whoever holds their tokens
	// now. A replaced device is refused like any other, so one of them obeys allowPartial and
	// does not block the rest of the fleet.
	if retry != nil && api.Replacement == nil {
		judged := make(map[string]bool, len(admissible))
		for _, device := range admissible {
			judged[device] = true
		}
		replaced, err := api.replacedRetryTargets(ctx, retry, targets.deviceTokens, judged, incarnations)
		if err != nil {
			return nil, err
		}
		// A replaced device is refused once, as replaced: the validator's own refusal of the
		// token's new owner is not a second count.
		refusals = append(withoutRefusalsOf(refusals, replaced), replaced...)
		admissible = withoutRefused(admissible, replaced)
	}

	// The maintenance-window gate, over the devices the vocabulary gate let through. A device
	// whose window opens only after the command expires is REFUSED like any other (and so
	// obeys allowPartial); one whose window is merely closed is admitted with a hold that
	// every claim will honour.
	holds, windowRefusals, err := api.scheduleBatchHolds(ctx, admissible, request.Name, expiresAt)
	if err != nil {
		return nil, err
	}
	if len(windowRefusals) > 0 {
		refusals = append(refusals, windowRefusals...)
		admissible = withoutRefused(admissible, windowRefusals)
	}
	// A campaign's replacement verdict also applies to targets already refused before admission.
	if opts != nil && opts.expected != nil {
		for i, refusal := range refusals {
			unit := units[refusal.DeviceToken]
			if !opts.expected[refusal.DeviceToken].matches(unit.DeviceID, unit.Generation) {
				refusals[i] = replacedUnitRefusal(refusal.DeviceToken)
			}
		}
	}

	// 🔴 A per-device refusal fails the WHOLE batch unless the caller opted in. allowPartial
	// means "I accept that some devices may not get this command", one meaning applied to
	// every refusal reason — a flag that covered ceiling refusals but silently tolerated
	// vocabulary refusals would make the safe default unsafe in exactly the case an
	// operator least anticipates.
	if len(refusals) > 0 && !request.AllowPartial {
		return nil, batchRejection(RejectBatchPartialRefused, refusals, len(targets.deviceTokens),
			"%d of %d devices cannot receive this command; re-issue with allowPartial to "+
				"command the rest", len(refusals), len(targets.deviceTokens))
	}
	// The stamp every admitted command is written with (ADR-081): each device's anchors as
	// device-management reports them now, so a member limited to part of the tenant sees the
	// commands this batch sent to the devices it owns. Read after the vocabulary and window
	// gates so a refused device costs nothing, and before the transaction so the advisory
	// lock is not held across a network call. A batch whose stamps cannot be read fails
	// closed like one whose devices cannot be validated: written unstamped, its commands
	// would be invisible to every customer who owns one of its devices.
	var stamps map[string][]string
	if api.Replacement == nil {
		stamps, err = api.batchStamps(ctx, admissible)
		if err != nil {
			return nil, err
		}
	}
	// Control-admission evidence for the devices every gate above let through: asked after the
	// last check that can refuse, and before the transaction and its advisory lock. It returns no
	// error and decides nothing; a device with no answer is written with none.
	evidencePath, effect := batchControlEffect(ctx, api, class, retry, opts)
	// With a validator wired, every admissible device is one it did not refuse: it exists.
	creditReceiptSetup := creditCampaignEvidence(ctx)
	receipt, err := api.beginEnqueue(ctx, effect)
	if err != nil {
		creditReceiptSetup()
		return nil, err
	}
	if receipt != nil {
		ctx, receipt.incarnation = rdb.ObserveTenantIncarnation(ctx)
	}
	if opts != nil && opts.receipt != nil {
		*opts.receipt = receipt
	}
	creditReceiptSetup()
	evidence := api.controlEvidenceFor(ctx, evidencePath, admissible, request.Name, effect, api.BatchValidator != nil || api.Replacement != nil, receipt)

	// Past the whole-batch check, every refusal here belongs to a batch that is going
	// ahead without those devices, so each one is a device that will not get the command
	// and is counted as such. Deliberately after the return above: a batch refused whole
	// enqueued to nobody, and its single refusal event is classified from the error.
	for _, refusal := range refusals {
		acct.refuse(refusal.Code, boundNone)
	}

	// 🔴 CODED, NOT BARE, EVEN THOUGH THE GUARD ABOVE MAKES THESE UNREACHABLE TODAY. Every
	// client-fault refusal in this service carries a RejectionCode so rejectionCodeOf and
	// recordBatchOutcome can classify it and the documented rejection table stays true. A
	// bare error here would be a trap rather than a bug: the day somebody reads the two
	// checks as duplication and deletes the earlier one, malformed payloads would start
	// producing uncoded errors, PAYLOAD_NOT_JSON would quietly vanish from the metrics, and
	// nothing would fail. Agreeing with the layer above costs one line each.
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, rejected(RejectMetadataNotJSON, "command metadata is not valid JSON")
	}
	payloadJSON, err := rdb.JSONInputOf("payload", request.Payload)
	if err != nil {
		return nil, rejected(RejectPayloadNotJSON, "command payload is not valid JSON")
	}
	created := &CommandBatch{
		TokenReference: rdb.TokenReference{Token: request.Token},
		MetadataEntity: rdb.MetadataEntity{Metadata: metadataJSON},
		Name:           request.Name,
		Payload:        payloadJSON,
		TargetKind:     targets.kind.String(),
		GroupToken:     targets.groupToken,
		GroupVersion:   targets.groupVersion,
		AllowPartial:   request.AllowPartial,
		Resolved:       len(targets.deviceTokens),
		RetryOf:        retryOfValue(retry),
		OriginClass:    originClassOf(class),
	}
	if opts != nil && opts.campaign && receipt != nil && !receipt.activation.Verified {
		credit := creditCampaignEvidence(ctx)
		created.ControlFiringEvidence = receipt.campaignEvidence()
		credit()
	}

	// Named `verdict` rather than `rejected` because `rejected` is this package's rejection
	// CONSTRUCTOR — a variable of that name shadows it for the rest of the function, so the
	// next person to add a rejection inside the transaction would get a confusing type error
	// instead of a helper.
	var verdict error
	var conflicted bool
	var written []*Command
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// 🔴 THE LOCK IS WHY A BATCH CANNOT OVERSHOOT THE CEILING BY ITS OWN SIZE. The
		// single-enqueue path deliberately runs lock-free and tolerates being one row over
		// between two concurrent calls. That tolerance does NOT survive being scaled: two
		// concurrent 8,000-device batches under a 10,000 ceiling would both count ~0, both
		// admit 8,000, and leave the tenant at 16,000 — over the bound the ceiling exists
		// to hold, and far enough over that every subsequent service enqueue is refused
		// until the backlog drains. Humans would starve automation through the very
		// mechanism the reserve provides. Serializing BATCHES per tenant costs nothing
		// (they are rare, and the expensive remote work already happened above) and leaves
		// the hot single-enqueue path untouched.
		if err := lockTenantForBatch(ctx, tx); err != nil {
			return err
		}
		if opts != nil && opts.fence != nil {
			if err := opts.fence(tx); err != nil {
				verdict = err
				return err
			}
		}
		// A retry re-proves its targets under the lock: a late device response can have moved a
		// command since the check before the remote gate, and the cost of that race must be a
		// rejection, never a resend.
		if retry != nil {
			if err := api.checkRetryEligibility(tx, retry, admissible); err != nil {
				verdict = err
				return err
			}
		}

		headroom, err := api.undeliveredHeadroom(ctx, tx)
		if err != nil {
			return err
		}
		// Resolve holds before allocating scarce headroom in target order.
		// Missing or stale evidence still defers the entire transaction.
		var denied []BatchDeviceRefusal
		var partial *[]BatchDeviceRefusal
		if request.AllowPartial {
			partial = &denied
		}
		prepared := prepareBatchCommands(created, admissible, holds, stamps, incarnations, units, expiresAt, effect)
		var expected map[string]frozenUnit
		if retry != nil {
			expected = retry.expected // Re-read above under the batch lock.
		} else if opts != nil {
			expected = opts.expected
		}
		if expected != nil {
			for i := range prepared {
				unit := expected[prepared[i].DeviceToken]
				prepared[i].expected = &unit
			}
		}
		admitted, err := api.admitEnqueue(tx, receipt, prepared, partial)
		if err != nil {
			return err
		}
		for _, refusal := range denied {
			acct.refuse(refusal.Code, boundNone)
		}
		refusals = append(refusals, denied...)
		if len(admitted) > headroom.underLimit {
			if !request.AllowPartial {
				// One refusal event for the batch, attributed by asking whether the WHOLE
				// batch would have fitted against the raw ceiling — which is what probing
				// its LAST device answers.
				//
				// 🔴 PROBING THE FIRST DEVICE OVER THE LIMIT IS THE WRONG QUESTION, AND IT
				// READS AS THE RIGHT ONE. `boundAt(underLimit)` reports the reserve
				// whenever a reserve gap exists at all, whatever the batch's size — so a 12,000
				// device batch against a limit of 8,000 inside a ceiling of 10,000 was
				// blamed on the reserve, when removing the reserve entirely would still
				// have refused it. Nothing about this refusal is the reserve's doing.
				// The alert built on this label exists to tell an operator the ceiling
				// would have admitted a write, so that mistake makes it lie.
				acct.refuse(RejectHeldCeilingExceeded, headroom.boundAt(len(admitted)-1))
				verdict = batchRejection(RejectHeldCeilingExceeded, nil, len(targets.deviceTokens),
					"this batch needs room for %d commands but the tenant has room for %d%s "+
						"(commands are released as their devices become reachable, and expire "+
						"if they do not); re-issue with allowPartial to send what fits",
					len(admitted), headroom.underLimit, headroom.reserveNote())
				return verdict
			}
			// Best effort against the remaining headroom, in the order the target
			// resolved: the caller's own order for a list (so it can express priority),
			// id order for a group. Never map order — an operator must be able to predict
			// and explain which subset went out.
			for position, over := range admitted[headroom.underLimit:] {
				refusals = append(refusals, BatchDeviceRefusal{
					DeviceToken: over.DeviceToken,
					Code:        RejectHeldCeilingExceeded,
					Reason:      "the tenant had no remaining room for undelivered commands",
				})
				// Attributed one device at a time, because a batch can straddle the two
				// bounds — see batchHeadroom.boundAt.
				acct.refuse(RejectHeldCeilingExceeded,
					headroom.boundAt(headroom.underLimit+position))
			}
			admitted = admitted[:headroom.underLimit]
		}

		if opts != nil && opts.campaign && receipt != nil && receipt.activation.Verified {
			created.ControlFiringEvidence = receipt.campaignEvidence()
		}
		created.Accepted = len(admitted)
		acct.accepted = len(admitted)
		// How many of the ADMITTED members wait is a fact about this moment, recorded on
		// the batch like resolved and accepted. A member bound to the opening that is open
		// now is gated but not waiting.
		waiting := 0
		decidedAt := time.Now()
		for _, target := range admitted {
			if target.DispatchAfter.Valid && target.DispatchAfter.Time.After(decidedAt) {
				waiting++
			}
		}
		if api.DispatchScheduler != nil {
			created.Waiting = sql.NullInt32{Int32: int32(waiting), Valid: true}
		}
		created.Refusals, created.RefusalCounts = summarizeRefusals(refusals)
		// ON CONFLICT DO NOTHING for the same reason CreateCommand uses it: the replay
		// probe runs OUTSIDE this transaction, so two concurrent issues of the same batch
		// token can both pass it and race here. Without this the loser hits the
		// (tenant_id, token) unique index, which aborts its transaction and surfaces as a
		// sanitized server error — an outage-shaped answer to what is really an ordinary
		// idempotent retry. RowsAffected==0 means the other one won, and the answer is its
		// batch, resolved after the transaction closes.
		if err := markCommandEnqueue(tx, receipt, "batch", created.Token); err != nil {
			return err
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(created)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			// Counted as a replay, because that is what it is — the same rule as the
			// probe at the top, reached a moment later. Without this the loser records
			// `created` for a batch the winner already recorded, and reports its own
			// would-be admission as accepted devices, none of which were written.
			acct.replay = true
			conflicted = true
			return nil
		}
		if opts != nil && opts.settleReplaced != nil {
			if err := opts.settleReplaced(tx, refusals); err != nil {
				return err
			}
		}
		var insertErr error
		written, insertErr = insertBatchCommands(tx, created, admitted, evidence)
		if insertErr != nil {
			return insertErr
		}
		return api.bindCommandUnits(tx, admitted)
	}, api.activationTx(api.RDB.DB(ctx))...)
	if verdict != nil {
		return nil, verdict
	}
	staleUnit := errors.Is(err, unitswap.ErrBlocked)
	if err != nil && !staleUnit {
		return nil, retryableEnqueue(err)
	}
	if conflicted || staleUnit {
		// A concurrent issue of the same batch token won the race. That batch is the
		// answer — same rule as the replay path above, just discovered a moment later.
		existing, found, probeErr := api.liveBatchByToken(ctx, request.Token)
		if probeErr != nil {
			return nil, probeErr
		}
		if !found {
			if staleUnit {
				return nil, err
			}
			// The winner was soft-deleted between its commit and this read. Rare enough to
			// be worth reporting honestly rather than papering over with a retry loop.
			return nil, fmt.Errorf("command batch %q was removed while being created", request.Token)
		}
		if err := retryProvenance(existing, request.Token, retry); err != nil {
			return nil, err
		}
		acct.replay = true
		return existing, nil
	}
	if opts != nil && opts.refusals != nil {
		*opts.refusals = refusals
	}
	api.journalBatchEnqueue(ctx, receipt, written)
	return created, nil
}

// batchTargets is a resolved target set plus how it was named.
type batchTargets struct {
	kind         BatchTargetKind
	deviceTokens []string
	groupToken   sql.NullString
	groupVersion sql.NullInt32
}

// validateBatchRequest checks what can be decided without touching another service.
func validateBatchRequest(request *CommandBatchCreateRequest) error {
	named := request.NamedDevices()
	hasList := len(named) > 0
	hasGroup := request.GroupToken != nil && *request.GroupToken != ""
	if hasList == hasGroup {
		// Both or neither. Not a precedence rule: a caller that sent both does not know
		// what it asked for, and picking one would fan a physical actuation across
		// whichever set the implementation happened to favour.
		return rejected(RejectBatchTargetAmbiguous,
			"a batch must name exactly one of deviceTokens or groupToken")
	}
	if hasList && len(named) > MaxBatchDeviceTokens {
		return rejected(RejectBatchTooLarge,
			"a batch may name at most %d devices in one request; this one names %d",
			MaxBatchDeviceTokens, len(named))
	}
	if request.GroupVersion != nil && !hasGroup {
		return rejected(RejectBatchTargetAmbiguous,
			"a group version was named without a group")
	}
	if err := validateCommandInputBounds(request.Name, request.Payload, request.Metadata); err != nil {
		return err
	}
	if request.Payload != nil && !json.Valid([]byte(*request.Payload)) {
		return rejected(RejectPayloadNotJSON, "command payload is not valid JSON")
	}
	if request.Metadata != nil && !json.Valid([]byte(*request.Metadata)) {
		return rejected(RejectMetadataNotJSON, "command metadata is not valid JSON")
	}
	return nil
}

// batchPayloadAndTTL parses the request's payload bytes and resolves the TTL every command
// in the batch carries, exactly as CreateCommand does for one.
func (api *Api) batchPayloadAndTTL(request *CommandBatchCreateRequest) ([]byte, sql.NullTime, error) {
	var expiresAt sql.NullTime
	if request.ExpiresAt != nil {
		parsed, err := time.Parse(time.RFC3339, *request.ExpiresAt)
		if err != nil {
			return nil, expiresAt, rejected(RejectExpiresAtInvalid,
				"expiresAt %q is not an RFC3339 timestamp", *request.ExpiresAt)
		}
		expiresAt = sql.NullTime{Time: parsed, Valid: true}
	} else if api.DefaultCommandTTL > 0 {
		expiresAt = sql.NullTime{Time: time.Now().Add(api.DefaultCommandTTL), Valid: true}
	}
	return payloadBytes(request.Payload), expiresAt, nil
}

// resolveBatchTargets turns the request's target into an ordered, deduplicated device list.
func (api *Api) resolveBatchTargets(ctx context.Context, request *CommandBatchCreateRequest) (*batchTargets, error) {
	if named := request.NamedDevices(); len(named) > 0 {
		return &batchTargets{
			kind:         BatchTargetDeviceList,
			deviceTokens: dedupeBatchTokens(named),
		}, nil
	}
	if api.GroupTargetResolver == nil {
		// Fail closed. A group target with nothing able to resolve it must not silently
		// become an empty batch, which would report success for a fleet write that
		// reached nobody.
		return nil, fmt.Errorf("cannot resolve a group target: group resolution is unavailable")
	}
	return api.resolveGroupTargets(ctx, request)
}

// dedupeBatchTokens returns the distinct tokens in first-seen order.
//
// First-seen order is preserved because it is the order a partially-admitted batch admits
// in, so the caller's own ordering can express priority. Deduplication is not cosmetic: a
// token named twice would otherwise be counted twice against the headroom and collide on
// the intra-batch unique index, turning a caller's copy-paste into either a sanitized
// server error or a silently short batch.
func dedupeBatchTokens(tokens []string) []string {
	seen := make(map[string]struct{}, len(tokens))
	ordered := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if _, already := seen[token]; already {
			continue
		}
		seen[token] = struct{}{}
		ordered = append(ordered, token)
	}
	return ordered
}

// validateBatchTargets runs the fleet enqueue gate, chunked to the validator's request
// bound. A failure to REACH the owner fails the whole batch with nothing persisted and the
// token unspent, so a clean retry is always available.
func (api *Api) validateBatchTargets(ctx context.Context, tokens []string, name string,
	payload []byte) ([]BatchDeviceRefusal, map[string]uint64, map[string]unitswap.ResolvedUnit, error) {
	if api.Replacement != nil {
		replacement, ok := api.Replacement.(batchUnitValidator)
		if !ok {
			return nil, nil, nil, unitswap.ErrUnavailable
		}
		refusals, units, err := replacement.ValidateUnitEnqueueBatch(ctx, tokens, name, payload)
		if err != nil {
			return nil, nil, nil, unavailableOr(err, "cannot enqueue command batch: validation is unavailable")
		}
		return refusals, nil, units, nil
	}

	var refusals []BatchDeviceRefusal
	incarnations := make(map[string]uint64)
	if api.BatchValidator != nil {
		for chunk := range slices.Chunk(tokens, batchValidationChunk) {
			denied, ids, err := api.BatchValidator.ValidateEnqueueBatch(ctx, chunk, name, payload)
			if err != nil {
				return nil, nil, nil, unavailableOr(err, "cannot enqueue command batch: validation is unavailable")
			}
			maps.Copy(incarnations, ids)
			refusals = append(refusals, denied...)
		}
	}
	return refusals, incarnations, nil, nil
}

// withoutRefusalsOf returns refusals without those naming a device that drop also names.
func withoutRefusalsOf(refusals, drop []BatchDeviceRefusal) []BatchDeviceRefusal {
	if len(drop) == 0 {
		return refusals
	}
	named := make(map[string]struct{}, len(drop))
	for _, r := range drop {
		named[r.DeviceToken] = struct{}{}
	}
	kept := make([]BatchDeviceRefusal, 0, len(refusals))
	for _, r := range refusals {
		if _, no := named[r.DeviceToken]; !no {
			kept = append(kept, r)
		}
	}
	return kept
}

// withoutRefused returns the tokens not named in refusals, preserving order.
func withoutRefused(tokens []string, refusals []BatchDeviceRefusal) []string {
	if len(refusals) == 0 {
		return tokens
	}
	refused := make(map[string]struct{}, len(refusals))
	for _, r := range refusals {
		refused[r.DeviceToken] = struct{}{}
	}
	kept := make([]string, 0, len(tokens))
	for _, token := range tokens {
		if _, no := refused[token]; no {
			continue
		}
		kept = append(kept, token)
	}
	return kept
}

func (h batchHeadroom) reserveNote() string {
	if h.limit >= h.ceiling {
		return ""
	}
	return fmt.Sprintf(" (this caller may hold %d of the tenant's ceiling of %d; the remaining %d "+
		"is reserved for command delivery)", h.limit, h.ceiling, h.ceiling-h.limit)
}

// batchHeadroom is how much room a batch has, measured against BOTH bounds.
//
// 🔴 underCeiling IS NOT A PERMISSION AND MUST NEVER BE ADMITTED AGAINST. Only underLimit
// decides how many devices go out. The second number exists so a refusal can answer a
// question the first cannot: was this batch refused because the TENANT is full, or only
// because part of the tenant's ceiling is reserved for command delivery? Those call for
// opposite responses — raise the ceiling, versus leave it alone, the reserve is working —
// and an operator handed one number cannot tell them apart.
type batchHeadroom struct {
	underLimit     int
	underCeiling   int
	count          int64
	limit, ceiling int
}

// boundAt names which limit refused the device at the given position in the admitted
// order: the RESERVE, or the tenant's own ceiling.
//
// It is answered per DEVICE rather than per batch because a batch can straddle the two.
// With a limit of 8,000 inside a ceiling of 10,000, a 12,000-device batch overruns both:
// the devices at positions 8,000 through 9,999 would have fitted without the reserve and
// are its doing, while everything from 10,000 on would have been refused regardless.
// Attributing the whole batch to one bound would blame the reserve for 2,000 refusals it
// did not cause, or hide the 2,000 it did.
//
// 🔴 IT IS A COUNTERFACTUAL — "would this device have got through without the reserve?" —
// AND NOT "was a reserve in force". Those differ for every batch that overruns the raw
// ceiling as well, which is the common shape of a genuinely oversized fleet write. The
// alert built on this label exists to tell an operator the ceiling WOULD have admitted
// the write, so answering the easier question makes it lie.
func (h batchHeadroom) boundAt(position int) string {
	if position >= h.underLimit && position < h.underCeiling {
		return boundReserve
	}
	return boundCeiling
}

func (api *Api) undeliveredHeadroom(ctx context.Context, tx *gorm.DB) (batchHeadroom, error) {
	limit, ceiling := api.effectiveUndeliveredLimit(ctx)
	var undelivered int64
	if err := tx.Model(&Command{}).
		Where("status IN ?", undeliveredStatusStrings()).Count(&undelivered).Error; err != nil {
		return batchHeadroom{}, err
	}
	// Both floored at zero. A tenant can legitimately sit ABOVE its limit — the
	// single-enqueue path tolerates being one row over, and an operator can lower a
	// ceiling under an existing backlog — and a negative headroom would then admit
	// devices by subtracting a negative from a slice bound.
	return batchHeadroom{
		underLimit:   max(0, limit-int(undelivered)),
		underCeiling: max(0, ceiling-int(undelivered)),
		count:        undelivered, limit: limit, ceiling: ceiling,
	}, nil
}

// batchControlEffect is the effect a batch's control-admission evidence is asked about, and the
// path it is counted under. Always BULK, at the class the batch and its commands are stamped
// with. The writer is the caller for a person's batch or retry; a campaign's cycle is written by
// this service, whoever's pass claimed it.
func batchControlEffect(ctx context.Context, api *Api, class control.Class, retry *retryPlan,
	opts *batchOptions) (string, ControlEffect) {
	effect := ControlEffect{Class: class, Kind: control.KindBulk, Writer: callerWriter(ctx)}
	switch {
	case opts != nil && opts.campaign:
		effect.Writer = api.ServiceWriter
		return evidencePathCampaign, effect
	case retry != nil:
		return evidencePathRetry, effect
	}
	return evidencePathBatch, effect
}

// lockTenantForBatch serializes batch admission per tenant for the life of the transaction.
//
// ⚠️ IT IS A NO-OP ON SQLITE, which is what the unit tests run on — pg_advisory_xact_lock
// does not exist there. So no unit test in this package exercises the lock, and none should
// be written that appears to: the overshoot it prevents needs a Postgres-backed test to
// observe at all. Stated plainly here because a lock nobody has seen hold is exactly the
// kind of guard that turns out never to have been wired.
func lockTenantForBatch(ctx context.Context, tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		// The tenant-scope callback already refuses a tenant-scoped query with no tenant,
		// so this is unreachable in practice — but a lock keyed on an empty string would
		// serialize every tenant against every other, which is worse than not locking.
		return fmt.Errorf("cannot lock for batch admission: no tenant in context")
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte("command-batch:" + tenant))
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(hash.Sum64())).Error
}

type batchUnitValidator interface {
	// Resolve authoritative units and validate the vocabulary in bounded sets.
	ValidateUnitEnqueueBatch(context.Context, []string, string, []byte) ([]BatchDeviceRefusal, map[string]unitswap.ResolvedUnit, error)
}

func prepareBatchCommands(batch *CommandBatch, devices []string, holds map[string]DispatchHold,
	stamps map[string][]string, incarnations map[string]uint64, units map[string]unitswap.ResolvedUnit,
	expiresAt sql.NullTime, effect ControlEffect) []enqueueTarget {
	prepared := make([]enqueueTarget, 0, len(devices))
	for _, device := range devices {
		unit := units[device]
		id, anchors := incarnations[device], stamps[device]
		if units != nil {
			id, anchors = uint64(unit.DeviceID), unit.Anchors
		}
		cmd := &Command{
			DeviceToken:       device,
			DeviceIncarnation: nullableIncarnation(id),
			ScopeAnchors:      rdb.Anchors(anchors),
			Name:              batch.Name,
			Payload:           batch.Payload,
			Status:            CommandQueued.String(),
			ExpiresAt:         expiresAt,
			OriginClass:       batch.OriginClass,
			ControlWriter:     effect.writerValue(),
			ControlKind:       sql.NullString{String: string(effect.Kind), Valid: true},
		}
		target := enqueueTarget{Command: cmd, unit: unit}
		if hold, ok := holds[device]; ok {
			target.hold = &hold
		}
		prepared = append(prepared, target)
	}
	return prepared
}

// insertBatchCommands writes one row per admitted device in bounded chunks.
// Each row carries the batch ID and token for joins and single-table searches.
// Batch writers leave delivery to the sweep instead of nudging per device.
func insertBatchCommands(tx *gorm.DB, batch *CommandBatch, admitted []enqueueTarget, evidence enqueueControlEvidence) ([]*Command, error) {
	if len(admitted) == 0 {
		return nil, nil
	}
	queuedTime := time.Now()
	rows := make([]*Command, 0, len(admitted))
	for i, target := range admitted {
		cmd := target.Command
		cmd.QueuedTime = queuedTime
		// 🔴 STAMP created_at OURSELVES, ONCE FOR THE WHOLE BATCH. Left to gorm this is
		// the defect that makes a large batch read back in blocks, newest block first.
		//
		// CreateInBatches issues one INSERT per batchInsertChunk rows, and gorm computes
		// its timestamp ONCE PER STATEMENT (callbacks/create.go, curTime in
		// ConvertToCreateValues) — not once per row. So a 2,500-device batch gets three
		// distinct created_at values, one per chunk, hundreds of milliseconds apart.
		// Command.DefaultOrder is `created_at DESC, token ASC`, so the chunks come back
		// in REVERSE order while each chunk is internally correct: devices 2000-2499,
		// then 1000-1999, then 0-999. Measured, not theorised — see
		// batch_admitted_order_test.go, which fails on 2,500 devices and passes on 500.
		//
		// Presetting the field is what stops it: gorm only stamps a zero value
		// (create.go's isZero check), so a non-zero CreatedAt survives untouched and
		// every row in the batch shares one instant. That makes Command.DefaultOrder's
		// stated premise TRUE — a batch really is one clock tick — and its `token ASC`
		// tiebreak then carries admitted order, which is the order the caller asked for
		// and the order a partial admission honours.
		//
		// The visible consequence, and it is the intended one: a batch now sorts as a
		// single contiguous block at the instant it started, rather than smearing across
		// however long its inserts took.
		cmd.CreatedAt = queuedTime
		cmd.UpdatedAt = queuedTime
		cmd.BatchId = sql.NullInt64{Int64: int64(batch.ID), Valid: true}
		cmd.BatchToken = sql.NullString{String: batch.Token, Valid: true}
		cmd.Token = batchCommandToken(batch.ID, i)
		stampControlEvidence(cmd, evidence)
		rows = append(rows, cmd)
	}
	return rows, tx.CreateInBatches(rows, batchInsertChunk).Error
}

// batchCommandToken mints a command's token from the batch's ROW ID and the device's
// position in the admitted order.
//
// 🔴 IT USED THE BATCH TOKEN, TRUNCATED TO 112 CHARACTERS, AND THAT WAS INJECTIVE ONLY BY
// LUCK. Two legal batch tokens sharing a 112-character prefix minted byte-identical command
// tokens, so the second batch died on the (tenant_id, token) unique index — a sanitized
// server error, and every retry failed identically forever, because the input that caused
// it is the input. The comment above it claimed the derivation had been chosen to avoid
// exactly that class of collision.
//
// The row id is injective per tenant by construction and needs no truncation, so the
// property is now structural rather than probabilistic. It is available because the batch
// row is inserted inside the same transaction as its commands.
//
// The `dcb` prefix is a PROVENANCE MARK, not decoration: it is what liveCommandByToken
// keys on to keep a client's own token namespace and this generated one from being
// confused for each other (see batchMintedTokenPrefix).
func batchCommandToken(batchId uint, index int) string {
	return fmt.Sprintf("%s%d-%06d", batchMintedTokenPrefix, batchId, index)
}

// batchMintedTokenPrefix marks a command token as PLATFORM-MINTED for a batch rather than
// chosen by a client.
//
// 🔴 IT EXISTS BECAUSE THE TWO NAMESPACES OVERLAP AND THE COLLISION IS SILENT. A command
// token is a client-chosen idempotency key, and CreateCommand answers a token that already
// names a live command by returning THAT command as a replay. A client issuing a
// single command under a token the batch minter happened to produce therefore got back
// somebody else's command — a different device, a different command name — reported as a
// successful idempotent replay, with nothing created and no error. Since the minter's
// output is predictable, that was reachable by accident, not only by an attacker.
//
// It is a grammar-legal prefix (the token grammar requires an alphanumeric first
// character, so a sigil like "_" is not available) and is deliberately not documented as
// reserved-for-clients-to-avoid — the fix is that the replay probe distinguishes
// provenance, not that clients are asked to stay out of the way.
const batchMintedTokenPrefix = "dcb"

// summarizeRefusals renders refusals for storage: a bounded per-code sample and the
// COMPLETE per-code totals, so `resolved = accepted + sum(counts)` holds however large the
// refusal set was.
//
// It shares boundRefusals with the rejection path deliberately. The persisted record and
// the rejection payload are two views of the same event, and if they truncated differently
// a caller comparing what it was told with what was stored would find them disagreeing.
func summarizeRefusals(refusals []BatchDeviceRefusal) (*datatypes.JSON, *datatypes.JSON) {
	if len(refusals) == 0 {
		return nil, nil
	}
	kept, counts := boundRefusals(refusals)
	return jsonOrNil(kept), jsonOrNil(counts)
}

// jsonOrNil marshals a value, returning nil rather than an error-shaped column on failure.
// Both inputs are plain structs of strings and ints, so a marshal failure is not reachable;
// nil keeps a summarization problem from failing an otherwise-good fleet write.
func jsonOrNil(v any) *datatypes.JSON {
	encoded, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	raw := datatypes.JSON(encoded)
	return &raw
}

// liveBatchByToken is the batch replay probe. Like liveCommandByToken it is a Find with a
// limit rather than a First, so a miss — the common case on a first issue — is reported as
// RowsAffected==0 rather than logged as an error on every batch created.
func (api *Api) liveBatchByToken(ctx context.Context, token string) (*CommandBatch, bool, error) {
	found := &CommandBatch{}
	result := api.RDB.DB(ctx).Omit("control_firing_evidence").Where("token = ?", token).Limit(1).Find(found)
	if result.Error != nil {
		return nil, false, result.Error
	}
	return found, result.RowsAffected == 1, nil
}
