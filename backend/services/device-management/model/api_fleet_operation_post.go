// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The posting transaction: one line, one device, one transaction. It is the ONLY code that applies a
// bulk change line, and its order is the whole protocol:
//
//	 1  the operation's fence, SHARED (a control transition waits for every poster in flight)
//	 2  re-read dispatch, epoch and grantee under the fence; anything but the lease's own state rolls back
//	 3  the tenant erasure fence and the activation check of the database guard
//	 4  for facets, the declaration lock, then the device's attribute lock by TRY
//	 5  re-read the line under the device lock: not PLANNED any more means another poster won
//	 6  revalidate the device and the kind's destination (under the group lock for membership)
//	 7  the before-image, the write, the membership and configuration recompute (the primitive's own path)
//	 8  the line is claimed LAST, by a conditional UPDATE; zero rows rolls the whole effect back
//	 9  the lease must still be valid at commit
//
// The effect and its before-image commit together or not at all, and a line that lost any race leaves no
// trace. A refusal the gates decide is recorded in a second short transaction under the same fence, so a
// refusal can never land after a pause. A retryable failure never changes the line's posting.

// FleetLease is the authority a batch of posts runs under: the epoch and grantee the operation had when
// the lease was granted, and the moment it lapses. A post that cannot commit before Deadline is rolled back.
type FleetLease struct {
	Epoch    int64
	Grantee  string
	Deadline time.Time

	outcomePermit  int64
	outcomeSession string
}

// FleetPostOutcome is what one attempt to post a line came to.
type FleetPostOutcome string

const (
	// FleetPosted: the effect and the claim committed together.
	FleetPosted       FleetPostOutcome = "POSTED"
	FleetPostReserved FleetPostOutcome = "DISPATCHING"
	FleetPostCapacity FleetPostOutcome = "AT_CAPACITY"
	// FleetPostRefused: a gate refused the line (REFUSED), and that is recorded.
	FleetPostRefused FleetPostOutcome = "REFUSED"
	// FleetPostSkipped: the target is gone or already in the requested state (SKIPPED).
	FleetPostSkipped FleetPostOutcome = "SKIPPED"
	// FleetPostBusy: the device's lock is held by another writer. Nothing was written; back off.
	FleetPostBusy FleetPostOutcome = "BUSY"
	// FleetPostLostRace: another poster or a cancel got the line first. Nothing was written.
	FleetPostLostRace FleetPostOutcome = "LOST_RACE"
	// FleetPostFenceRefused: the operation is not RUNNING under this lease any more. Nothing was written.
	FleetPostFenceRefused FleetPostOutcome = "FENCE_REFUSED"
	// FleetPostFenceBusy: the fence could not be taken in time (a control transition is draining). Not an attempt.
	FleetPostFenceBusy FleetPostOutcome = "FENCE_BUSY"
	// FleetPostNotActivated: the database guard is not provably in place. Hold; nothing was written.
	FleetPostNotActivated FleetPostOutcome = "NOT_ACTIVATED"
	// FleetPostLeaseExpired: the lease lapsed before the transaction could commit. Rolled back.
	FleetPostLeaseExpired FleetPostOutcome = "LEASE_EXPIRED"
	// FleetPostRetry: a retryable failure; the line stays PLANNED with its attempt recorded.
	FleetPostRetry FleetPostOutcome = "RETRY"
)

// FleetPostResult carries the outcome and, for a refusal or a retry, its code.
type FleetPostResult struct {
	Outcome FleetPostOutcome
	Code    string
}

// Codes a decided refusal carries on the line.
const (
	FleetLineKeyUndeclared = "CONFIGURATION_KEY_UNDECLARED"
	FleetLineTargetGone    = "TARGET_GONE"
)

// fleetPostTotalBudget bounds one posting transaction end to end. Per-statement timeouts alone do not
// bound a transaction (transaction_timeout is not on every supported major), so the context carries it.
const fleetPostTotalBudget = 8 * time.Second

var (
	errPostAbandoned     = errors.New("the posting transaction was abandoned with a result")
	errPostDecided       = errors.New("a gate decided to refuse the line")
	errFleetClaimLost    = errors.New("the fleet line is no longer claimable")
	errFleetLeaseExpired = errors.New("the posting lease expired")

	// fleetEffectHook is the effect-invocation log: tests count how often the write itself runs. Nil in production.
	fleetEffectHook func()
	// fleetPostHook lets a test interleave a competing session at a named point of the posting transaction
	// Transaction stages carry the transaction handle. "done" reports completion after commit or rollback.
	fleetPostHook func(stage string, tx *gorm.DB)
	// fleetRetryHook lets a test stall a replica between its line's retry record and the operation's
	// last-error update. Nil in production.
	fleetRetryHook func()
	// fleetTryDeviceLock is the real try-lock; tests can model a held lock on SQLite.
	fleetTryDeviceLock = tryLockDeviceAttributes
)

// fleetValueImage is the before-image and the posted value of a line, as stored.
type fleetValueImage struct {
	Present    bool    `json:"present"`
	ValueType  string  `json:"valueType,omitempty"`
	Value      *string `json:"value,omitempty"`
	Generation int64   `json:"generation"`
}

type fleetDecision struct {
	posting, code, detail string
}

// The target kind is immutable. Read it before BEGIN only on participating
// replicas so list traffic never borrows (or depends on) a snapshot lease.
// Both transactions still check the operation and activation under the fence.
func (api *Api) runFleetPostTx(ctx context.Context, opID uint, write func(*gorm.DB) error) error {
	if api.snapshotSource() == nil {
		return api.runDeviceAttributeTx(ctx, "fleet", write)
	}
	var head FleetOperation
	if err := api.RDB.DB(ctx).Select("target_kind").First(&head, opID).Error; err != nil {
		return err
	}
	if head.TargetKind != fleetTargetKindSnapshot {
		return api.runDeviceAttributeTx(ctx, "fleet", write)
	}
	ctx, cancel, holds, err := api.snapshotDeadline(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	return api.runDeviceAttributeTx(ctx, "fleet", func(tx *gorm.DB) error {
		if err := write(tx); err != nil {
			return err
		}
		if !holds() {
			return errSnapshotInactive
		}
		return ctx.Err()
	})
}

// fleetAttributeEvidence starts the SHADOW evidence read of one configuration line before its
// transaction, and returns the unlocked target the read is for. It returns no read for a tenant
// that has never held a claim, another kind of operation, or a line with too little time left:
// those keep the read that the posting transaction starts and never waits for.
func (api *Api) fleetAttributeEvidence(ctx context.Context, opID, lineID uint) (hint FleetOperationLine, _ *attributeControlRead) {
	budget := api.attributeControlBudget()
	if deadline, ok := ctx.Deadline(); !api.attributeControlReaderEnabled() || ok && time.Until(deadline) <= budget {
		return hint, nil
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	db := api.RDB.DB(ctx)
	shared := db.Model(&FleetOperation{}).Select("id").Where("id = ? AND kind IN ?", opID, []string{FleetKindConfigSet, FleetKindFacetsSet})
	claimed := db.WithContext(controlFactContext(ctx)).Model(&ControlClaimHead{}).Select("1")
	if err := db.Select("target_id", "target_key", "target_incarnation").
		Where("id = ? AND operation_id IN (?) AND posting = ? AND EXISTS (?)", lineID, shared, FleetPostingPlanned, claimed).
		Limit(1).Find(&hint).Error; err != nil || hint.TargetId.Int64 <= 0 {
		return hint, nil
	}
	return hint, api.startAttributeControl(ctx, uint(hint.TargetId.Int64), true)
}

// PostFleetLine tries to apply one PLANNED line of a RUNNING operation under a lease.
func (api *Api) PostFleetLine(ctx context.Context, opID, lineID uint, lease FleetLease) (FleetPostResult, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return FleetPostResult{}, errors.New("a fleet operation needs a tenant in the context")
	}
	if lease.Deadline.IsZero() {
		// A lease with no deadline would bound nothing: it is refused, never read as "unbounded".
		return FleetPostResult{Outcome: FleetPostLeaseExpired}, nil
	}
	deadline := time.Now().Add(fleetPostTotalBudget)
	if d := lease.Deadline.Add(-500 * time.Millisecond); d.Before(deadline) {
		deadline = d
	}
	if !deadline.After(time.Now()) {
		return FleetPostResult{Outcome: FleetPostLeaseExpired}, nil
	}
	postCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	var (
		result         FleetPostResult
		decided        *fleetDecision
		minted         *DeviceConfigurationRevision
		change         membershipChange
		devID          uint
		expected       *FleetOperationLine
		patch          AttributePatch
		deviceToken    string
		serverApplied  bool
		membershipPost bool
		toggled        *Device
		effectStamp    control.Stamp
		audit          *AttributeReceipt
		effectKeys     []string
	)
	abandon := func(o FleetPostOutcome) error {
		result = FleetPostResult{Outcome: o}
		return errPostAbandoned
	}
	// Join once, before any posting fence, including across attribute retries.
	hint, evidence := api.fleetAttributeEvidence(postCtx, opID, lineID)
	api.awaitAttributeControl(postCtx, evidence)
	err := api.runFleetPostTx(postCtx, opID, func(tx *gorm.DB) (postErr error) {
		postCtx := tx.Statement.Context
		result, decided, minted, change, devID = FleetPostResult{}, nil, nil, membershipChange{}, 0
		expected, patch, deviceToken, effectKeys = nil, nil, "", nil
		serverApplied, membershipPost, toggled = false, false, nil
		effectStamp, audit = control.Stamp{}, nil
		if err := fleetTxTimeouts(tx); err != nil {
			return err
		}
		// 1-2. The fence, shared, and the state under it.
		if err := fleetFence(tx, fleetOpKey(tenant, opID), true, "POST"); err != nil {
			if rdb.IsLockNotAvailable(err) {
				return abandon(FleetPostFenceBusy)
			}
			return err
		}
		var op FleetOperation
		if err := tx.First(&op, opID).Error; err != nil {
			return err
		}
		if !api.fleetCanPost(&op) || op.Dispatch != FleetDispatchRunning || op.ExecutionEpoch != lease.Epoch || op.Grantee != lease.Grantee {
			return abandon(FleetPostFenceRefused)
		}
		step, _ := postCtx.Value(outcomeStepKey{}).(*outcomeStep)
		if step != nil && !api.OutcomePreview {
			return fleetErr(OutcomePreviewOff, OutcomePreviewOff)
		}
		if outcomeWave(&op) != (step != nil) || step != nil && (!api.IntentActing || step.fence(tx, tenant) != nil) {
			return errFleetClaimLost
		}
		facetPost := op.Kind == FleetKindFacetsSet
		enablePost := op.Kind == FleetKindDevicesSetEnabled
		membershipPost = op.Kind == FleetKindGroupsMembership
		// 3. The erasure fence, then the guard.
		if api.ControlJournal != nil {
			// Capture on the read that populates the transaction's fence memo.
			observed, _ := rdb.ObserveTenantIncarnation(tx.Statement.Context)
			tx = tx.WithContext(observed)
		}
		if err := rdb.ReadFenceIfEnforced(tx.Statement.Context, tx, tenant); err != nil {
			return err
		}
		if err := fleetCheckWriterActivation(tx, &op); err != nil {
			if errors.Is(err, ErrFleetOperationNotActivated) {
				return abandon(FleetPostNotActivated)
			}
			return err
		}
		if step != nil && outcomeRoute(tx, tenant) != nil {
			return errFleetClaimLost
		}
		// 4. The device, by try. The line is read first (unlocked) only to learn which device.
		var line FleetOperationLine
		if err := tx.First(&line, lineID).Error; err != nil {
			return err
		}
		if line.OperationId != int64(opID) {
			return errors.New("the line does not belong to the operation")
		}
		if attributeClaimsEnabled && fleetRequiresControlClaims(&op) {
			state := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
			state.barrier.request.Line = lineID
			if line.Posting != FleetPostingPlanned {
				row, err := outstandingHold(tx.WithContext(controlFactContext(postCtx)))
				if err != nil {
					return err
				}
				var req holdRequest
				if row.Phase == "COMMITTED" && json.Unmarshal(row.Request, &req) == nil && req.Operation == holdJoin && req.Line == lineID {
					state.barrier.delivery = &row
				}
			}
		}
		if line.Posting != FleetPostingPlanned || line.RedactedAt.Valid {
			return abandon(FleetPostLostRace)
		}
		if fleetHandedOver(&op) {
			outcome, err := api.reserveFleetHandoff(tx, &op, &line)
			result.Outcome = outcome
			if err != nil {
				return err
			}
			return fleetCheckPostLease(lease, tx)
		}
		if fleetPostHook != nil {
			fleetPostHook("read", tx)
		}
		if !line.TargetId.Valid || line.TargetId.Int64 <= 0 {
			return errors.New("a PLANNED line has no target")
		}
		var facetIntent FleetFacetsSetIntent
		if facetPost {
			if line.ReversesLineId.Valid || op.ReversalOf.Valid {
				return errors.New("facets.set cannot post a reversal")
			}
			var err error
			facetIntent, err = fleetFacetsIntentFrom(op.Intent)
			if err != nil {
				return err
			}
			if err := lockFacetKey(postCtx, tx, "device", facetIntent.Key); err != nil {
				return err
			}
		}
		devID = uint(line.TargetId.Int64)
		read := evidence
		if evidence == nil && !enablePost && !membershipPost {
			read = api.prefetchAttributeControl(postCtx, "device", string(AttributeScopeShared), devID)
		}
		got, err := fleetTryDeviceLock(postCtx, tx, devID)
		if err != nil {
			return err
		}
		if !got {
			return abandon(FleetPostBusy)
		}
		if fleetPostHook != nil {
			fleetPostHook("locked", tx)
		}
		// 5. Re-read the same target under its device lock.
		expected, err = fleetPostingLine(tx, &op, &line)
		if err != nil {
			return err
		}
		line = *expected
		if evidence != nil && (line.TargetId != hint.TargetId || line.TargetKey != hint.TargetKey || line.TargetIncarnation != hint.TargetIncarnation) {
			read = nil
		}
		var snapshot *fleetSnapshotPatch
		if op.TargetKind == fleetTargetKindSnapshot {
			snapshot, err = fleetPostingPatch(tx, &op, tenant)
			if errors.Is(err, errFleetSnapshotReviewChanged) {
				return abandon(FleetPostFenceRefused)
			}
			if err != nil {
				return err
			}
		}
		// 6. The target and the kind gate.
		var dev Device
		targetQuery := tx.Select("id", "token")
		if enablePost {
			// Serialize the before-image and the no-op decision with ordinary device edits.
			targetQuery = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := targetQuery.First(&dev, devID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				decided = &fleetDecision{string(ledger.PostingSkipped), FleetLineTargetGone, "the target device no longer exists"}
				return errPostDecided
			}
			return err
		}
		if snapshot != nil && dev.Token != line.TargetKey {
			return errFleetClaimLost
		}
		deviceToken = dev.Token
		if step != nil && api.pinOutcome(tx, step, devID) != nil {
			return errFleetClaimLost
		}
		if api.interlocks != nil {
			var slot *controljournal.Reservation
			slot, decided, err = api.fleetInterlock(tx, tenant, dev.Token, op.Kind, lineID)
			if err != nil {
				return err
			}
			// A skipped line commits without an effect. All other unsuccessful
			// attempts roll the reservation back with the write.
			if slot != nil {
				defer func() {
					if postErr == nil && result.Outcome != FleetPosted {
						postErr = slot.Release(tx)
					}
				}()
			}
		}
		if membershipPost {
			result, err = postFleetMembershipOnTx(tx, &op, &line, devID, lease)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// K_dev protects the device we just read. The group disappeared or became ineligible.
				decided = &fleetDecision{FleetPostingRefused, FleetLineGroupUnavailable, fleetGroupUnavailableDetail}
				return errPostDecided
			}
			serverApplied = err == nil && result.Outcome == FleetPosted
			return err
		}
		if enablePost {
			result, err = api.postFleetEnabledOnTx(tx, &op, &line, &dev, lease)
			if err == nil && result.Outcome == FleetPosted {
				serverApplied, toggled = true, &dev
			}
			return err
		}
		if step != nil {
			if err := api.outcomeGate(tx, step, &op, &line, devID, lease); err != nil {
				return err
			}
		} else if decided, err = api.intentLineGate(tx, &op, &line, devID); err != nil {
			return err
		}
		if decided != nil {
			return errPostDecided
		}
		var declared *configurationDeclaration
		var reversing *fleetReversalPost
		overridden := false
		at := time.Now().UTC()
		if snapshot != nil {
			declared = &configurationDeclaration{}
			declared.keys, declared.version, err = activeConfigurationDeclaration(tx, devID)
			if err != nil {
				return err
			}
			patch, decided = snapshot.attributes(declared.keys, at)
			if decided != nil {
				return errPostDecided
			}
		} else {
			var intent *FleetConfigSetIntent
			if facetPost {
				decided, err = fleetFacetDeclarationOn(tx, facetIntent)
				if err != nil {
					return err
				}
				if decided != nil {
					return errPostDecided
				}
				intent = &FleetConfigSetIntent{Key: facetIntent.Key, ValueType: facetIntent.ValueType, Value: &facetIntent.Value}
			} else {
				intent, err = fleetIntentFrom(op.Intent)
				if err != nil {
					return err
				}
				declared, _, err := activeConfigurationDeclaration(tx, devID)
				if err != nil {
					return err
				}
				if !configurationKeyDeclared(declared, intent.Key) {
					decided = &fleetDecision{FleetPostingRefused, FleetLineKeyUndeclared, "the key is not declared by the device's active profile"}
					return errPostDecided
				}
			}
			// What the line writes: the operation's value, or, for a reversal, the original's before-image,
			// read and judged here, under the device lock, so no write can slip between the check and the effect.
			target := fleetValueImage{Present: !intent.Unset}
			if !intent.Unset {
				target.ValueType, target.Value = intent.ValueType, intent.Value
			}
			if intent.Reverse || line.ReversesLineId.Valid {
				rev, err := fleetReversalOnTx(tx, &op, &line, devID, intent)
				if err != nil {
					return err
				}
				if rev.decided != nil {
					decided = rev.decided
					return errPostDecided
				}
				target, overridden, reversing = rev.target, rev.changed, rev
			}
			if !facetPost && target.Present {
				// Persisted operations and reversal before-images can predate plan-time normalization.
				canonical, err := normalizeAttributeValue(target.ValueType, target.Value)
				if err != nil {
					decided = &fleetDecision{FleetPostingRefused, CodeConfigurationValueType, err.Error()}
					return errPostDecided
				}
				if canonical != nil {
					if err := checkBytes("attribute value", *canonical, MaxAttributeValueBytes); err != nil {
						decided = &fleetDecision{FleetPostingRefused, CodeConfigurationValueType, err.Error()}
						return errPostDecided
					}
				}
				target.Value = canonical
			}
			patch = AttributePatch{{Scope: string(AttributeScopeShared), Key: intent.Key, LastUpdated: at,
				SkipUnchanged: facetPost, Unset: !target.Present, ValueType: target.ValueType, Value: target.Value}}
		}
		// Capture all generations under K_dev before the shared writer mutates any key.
		prior := make(map[string]fleetValueImage, len(patch))
		for _, point := range patch {
			generation, _, err := attributeGeneration(tx, devID, point.Scope, point.Key)
			if err != nil {
				return err
			}
			prior[point.Key] = fleetValueImage{Generation: generation}
			effectKeys = append(effectKeys, point.Key)
		}
		if fleetEffectHook != nil {
			fleetEffectHook()
		}
		stamp, err := fleetLineStampOnTx(tx, &op)
		if err != nil {
			return err
		}
		var refusal *ConfigurationRefusal
		receipt, err := api.applyAttributePatchTx(postCtx, tx, "device", devID, patch, stamp,
			attributeControlAttempt{kind: control.KindBulk, read: read, requireClaims: fleetRequiresControlClaims(&op), facet: facetPost})
		if err != nil {
			if errors.Is(err, errControlDeferred) {
				return err
			}
			if errors.As(err, &refusal) {
				decided = &fleetDecision{FleetPostingRefused, refusal.Code, refusal.Message}
				return errPostDecided
			}
			if errors.Is(err, gorm.ErrRecordNotFound) {
				decided = &fleetDecision{string(ledger.PostingSkipped), FleetLineTargetGone, "the target device no longer exists"}
				return errPostDecided
			}
			return err
		}
		if facetPost && receipt.RowsAffected == 0 {
			result, err = fleetSkipUnchangedOnTx(tx, lineID, FleetLineFacetUnchanged, lease)
			return err
		}
		effectStamp, audit = stamp, receipt
		posted, verdict, err := fleetPostingImages(&op, receipt, prior)
		if err != nil {
			return err
		}
		if step != nil {
			state := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
			state.outcomeSource = &OutcomeSource{LineId: int64(lineID), ConfigKey: step.review.Spec.ConfigKey, KeyGeneration: receipt.Changes[0].Generation}
		}
		change, minted, err = api.reconcileAttributePatchOnTx(postCtx, tx, "device", devID, string(AttributeScopeShared), effectKeys, declared, control.Effect{Stamp: stamp, Kind: control.KindBulk})
		if errors.As(err, &refusal) {
			decided = &fleetDecision{FleetPostingRefused, refusal.Code, refusal.Message}
			return errPostDecided
		}
		if err != nil {
			return err
		}
		if reversing != nil && !overridden {
			// Changed-since, second half: the revision walk, after the effect and under the configuration lock.
			moved, err := fleetReversalRevisionsOnTx(postCtx, tx, devID, effectKeys[0], reversing.original, minted)
			if err != nil {
				return err
			}
			if moved && !line.OverrideChanged {
				decided = &fleetDecision{FleetPostingRefused, FleetLineChangedSince, fleetChangedSinceDetail}
				return errPostDecided // the effect rolls back with the transaction
			}
			overridden = moved
		}
		revision := sql.NullInt64{}
		if minted != nil {
			revision = sql.NullInt64{Int64: minted.Revision, Valid: true}
		} else if !facetPost {
			var latest DeviceConfigurationRevision
			if lerr := tx.Where("device_id = ?", devID).Order("revision DESC").First(&latest).Error; lerr == nil {
				revision = sql.NullInt64{Int64: latest.Revision, Valid: true}
			} else if !errors.Is(lerr, gorm.ErrRecordNotFound) {
				return lerr
			}
		}
		serverApplied = facetPost
		if snapshot != nil {
			err = fleetClaimImagesOnTx(tx, &op, lineID, prior, posted, revision, expected, verdict)
		} else {
			key := effectKeys[0]
			err = fleetClaimImagesOnTx(tx, &op, lineID, prior[key], posted[key], revision, expected, verdict)
		}
		if err != nil {
			return err
		}
		if step != nil {
			result = FleetPostResult{Outcome: FleetPosted}
			return step.charge(tx, lineID, minted, receipt.Changes[0].Generation, lease)
		}
		if overridden {
			// The line was applied over a change made since the original, because a person overrode it.
			// The journal row comes after the claim, which locked the line: lines first, then events.
			at, err := fleetMaintenanceNow(tx)
			if err != nil {
				return err
			}
			if err := tx.Create(&FleetOperationEvent{OperationId: int64(op.ID), LineId: sql.NullInt64{Int64: int64(lineID), Valid: true},
				Epoch: sql.NullInt64{Int64: op.ExecutionEpoch, Valid: true}, At: at, Kind: fleetEventOverrideChanged}).Error; err != nil {
				return err
			}
		}
		result = FleetPostResult{Outcome: FleetPosted}
		return fleetCheckPostLease(lease, tx)
	})
	if fleetPostHook != nil {
		fleetPostHook("done", nil)
	}
	switch {
	case err == nil:
		if result.Outcome != FleetPosted {
			return result, nil
		}
		if serverApplied {
			// The kind's terminal verdict committed with the effect and its line claim.
			bulkMetrics.settle(string(ledger.SettlementServerApplied), "", 1)
		}
		if membershipPost {
			return result, nil
		}
		if toggled != nil {
			if err := api.evictAndDrainDevice(ctx, toggled, toggled.IsDisabled()); err != nil {
				// The durable kick remains queued. The device change already committed.
				log.Warn().Err(err).Uint("line", lineID).Msg("Bulk disable left a pending session kick")
			}
			api.emitDeviceRosterForDevice(ctx, toggled, !toggled.IsDisabled())
			if !toggled.IsDisabled() {
				api.publishLatestConfiguration(ctx, toggled)
			}
			return result, nil
		}
		if len(effectKeys) != 0 {
			// 🔴 ONCE PER POSTED LINE, HERE AND NOWHERE BENEATH: the line wrote through the
			// attribute primitive, which observes nothing, so this is the line's only count.
			// A refused, skipped, abandoned or retried line never reaches this branch.
			for i := range audit.controlRows {
				audit.controlRows[i].EffectID = fmt.Sprintf("fleet/%d", lineID)
			}
			api.observeControlEffect(ctx, ControlPathFleet, devID, effectKeys, effectStamp, audit)
		}
		api.publishMintedConfiguration(ctx, devID, minted)
		api.afterMembershipRecompute(ctx, "device", devID, change)
		for _, point := range patch {
			if point.Unset {
				api.emitDeviceAttribute(ctx, &DeviceAttributeEvent{DeviceToken: deviceToken, AttrKey: point.Key,
					Scope: point.Scope, Removed: true, UpdatedAt: point.LastUpdated})
			} else {
				api.emitDeviceAttributeForSet(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: deviceToken,
					Scope: point.Scope, AttrKey: point.Key, ValueType: point.ValueType, Value: point.Value}, point.LastUpdated)
			}
		}
		return result, nil
	case errors.Is(err, errSnapshotInactive):
		return FleetPostResult{Outcome: FleetPostFenceRefused}, nil
	case errors.Is(err, errFleetClaimLost):
		return FleetPostResult{Outcome: FleetPostLostRace}, nil
	case errors.Is(err, errFleetLeaseExpired):
		return FleetPostResult{Outcome: FleetPostLeaseExpired}, nil
	case errors.Is(err, errPostAbandoned):
		return api.fleetAbandoned(ctx, lineID, result)
	case errors.Is(err, errPostDecided):
		if ctx.Value(outcomeStepKey{}) != nil {
			return FleetPostResult{Outcome: FleetPostLostRace}, nil
		}
		// Not postCtx: the refusal is bounded by the lease on its own, and must
		// not inherit what the failed attempt already spent of its post budget.
		return api.recordFleetRefusal(ctx, tenant, opID, lineID, lease, *decided, expected)
	}
	if code, retryable := fleetRetryableCode(err); retryable {
		if rerr := api.RecordFleetLineRetry(ctx, lineID, code, time.Time{}); rerr != nil {
			return FleetPostResult{}, rerr
		}
		return FleetPostResult{Outcome: FleetPostRetry, Code: code}, nil
	}
	return FleetPostResult{}, err
}

func configurationKeyDeclared(declared []ConfigurationKey, key string) bool {
	for _, k := range declared {
		if k.Key == key {
			return true
		}
	}
	return false
}

// fleetTxTimeouts bounds each statement and the idle time of one posting transaction. PostgreSQL only.
func fleetTxTimeouts(tx *gorm.DB) error {
	if tx.Dialector.Name() != "postgres" {
		return nil
	}
	for _, kv := range [][2]string{{"lock_timeout", "2s"}, {"statement_timeout", "3s"}, {"idle_in_transaction_session_timeout", "5s"}} {
		if err := tx.Exec("SELECT set_config(?, ?, true)", kv[0], kv[1]).Error; err != nil {
			return err
		}
	}
	return nil
}

func fleetSkipUnchangedOnTx(tx *gorm.DB, lineID uint, code string, lease FleetLease) (FleetPostResult, error) {
	if fleetPostHook != nil {
		fleetPostHook("claim", tx)
	}
	if err := fleetClaimLineOnTx(tx, lineID, map[string]any{"posting": string(ledger.PostingSkipped), "code": code}, nil); err != nil {
		return FleetPostResult{}, err
	}
	return FleetPostResult{Outcome: FleetPostSkipped, Code: code}, fleetCheckPostLease(lease, tx)
}

func fleetClaimPostedOnTx(tx *gorm.DB, op *FleetOperation, lineID uint, prior, posted fleetValueImage, revision sql.NullInt64) error {
	return fleetClaimImagesOnTx(tx, op, lineID, prior, posted, revision, nil, sql.NullString{})
}

func fleetClaimImagesOnTx(tx *gorm.DB, op *FleetOperation, lineID uint, prior, posted any, revision sql.NullInt64, expected *FleetOperationLine, verdict sql.NullString) error {
	priorJSON, err := json.Marshal(prior)
	if err != nil {
		return err
	}
	postedJSON, err := json.Marshal(posted)
	if err != nil {
		return err
	}
	// 8. The claim, LAST.
	if fleetPostHook != nil {
		fleetPostHook("claim", tx)
	}
	now := fleetTimestamp(tx)
	claim := map[string]any{
		"posting": FleetPostingPosted, "prior": sql.NullString{String: string(priorJSON), Valid: true},
		"posted_value": sql.NullString{String: string(postedJSON), Valid: true}, "posted_revision": revision,
		"posted_epoch": sql.NullInt64{Int64: op.ExecutionEpoch, Valid: true}, "posted_at": now,
	}
	if fleetServerAppliedKind(op.Kind) {
		claim["settlement"], claim["settled_at"] = string(ledger.SettlementServerApplied), now
	} else {
		claim["settle_by"] = fleetTimestampAfter(tx, time.Duration(op.SettleDeadlineS)*time.Second, time.Time{})
	}
	if op.TargetKind == fleetTargetKindSnapshot {
		if expected == nil || !verdict.Valid || !revision.Valid {
			return errControlDeferred
		}
		claim["image_version"] = 2
	}
	if verdict.Valid {
		claim["claim_verdict"] = verdict
	}
	q := tx
	if fleetIntentStarted(op) && !outcomeWave(op) {
		q = underIntentPermit(tx, tx)
	}
	return fleetClaimLineOnTx(q, lineID, claim, expected)
}

// The claim is last: losing it rolls back the effect and derived writes.
func fleetClaimLineOnTx(tx *gorm.DB, lineID uint, changes map[string]any, expected *FleetOperationLine) error {
	q := tx.Model(&FleetOperationLine{}).Where("id = ? AND posting = ? AND redacted_at IS NULL", lineID, FleetPostingPlanned)
	if expected != nil {
		q = q.Where("operation_id = ? AND target_id = ? AND target_key = ? AND image_version = 1",
			expected.OperationId, expected.TargetId.Int64, expected.TargetKey)
		if expected.WaveNo.Valid {
			q = q.Where("wave_no = ? AND target_incarnation = ?", expected.WaveNo.Int32, expected.TargetIncarnation.Int64)
		}
	}
	res := q.Updates(changes)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return errFleetClaimLost
	}
	return nil
}

func fleetCheckPostLease(lease FleetLease, tx *gorm.DB) error {
	if fleetPostHook != nil {
		fleetPostHook("claimed", tx)
	}
	if time.Now().After(lease.Deadline) {
		return errFleetLeaseExpired
	}
	return nil
}

const fleetControlDeferred = "CONTROL_DEFERRED"
const controlDeferredState = "DCC01"

// fleetRetryableCode names a failure that leaves a line PLANNED to try again: a deadlock, a
// serialization failure, a lock or statement timeout, the transaction's own deadline, a busy row,
// or a lost connection. After an uncertain commit, the next post re-reads the line's durable claim.
// Anything else is an error the caller sees, never a REFUSED line (a retryable error is never a refusal).
func fleetRetryableCode(err error) (string, bool) {
	var busy *AttributeWriteBusyError
	switch {
	case errors.Is(err, errControlDeferred), rdb.SQLState(err) == controlDeferredState:
		return fleetControlDeferred, true
	case errors.As(err, &busy):
		return "ATTRIBUTE_ROW_BUSY", true
	case errors.Is(err, errConfigurationDeclarationMoved):
		return "DECLARATION_MOVED", true
	case errors.Is(err, context.DeadlineExceeded):
		return "POST_DEADLINE", true
	case actiongate.ConnectionLost(err), strings.HasPrefix(rdb.SQLState(err), "08"), rdb.IsServerUnavailable(err):
		return "CONNECTION_LOST", true
	case rdb.IsDeadlock(err):
		return "DEADLOCK", true
	case rdb.IsSerializationFailure(err):
		return "SERIALIZATION", true
	case rdb.IsLockNotAvailable(err):
		return "LOCK_TIMEOUT", true
	case rdb.IsStatementCanceled(err):
		return "STATEMENT_TIMEOUT", true
	}
	return "", false
}

// recordFleetRefusal records a decided refusal in its own short transaction, under the same fence and
// state check as a post: a refusal can never overwrite a CANCELLED line or land after a pause.
func (api *Api) recordFleetRefusal(ctx context.Context, tenant string, opID, lineID uint, lease FleetLease, d fleetDecision, original ...*FleetOperationLine) (FleetPostResult, error) {
	var result FleetPostResult
	if !time.Now().Before(lease.Deadline) {
		return FleetPostResult{Outcome: FleetPostLeaseExpired}, nil
	}
	ctx, cancel := context.WithDeadline(ctx, lease.Deadline)
	defer cancel()
	err := api.runFleetPostTx(ctx, opID, func(tx *gorm.DB) error {
		result = FleetPostResult{}
		if err := fleetTxTimeouts(tx); err != nil {
			return err
		}
		if err := fleetFence(tx, fleetOpKey(tenant, opID), true, "POST"); err != nil {
			if rdb.IsLockNotAvailable(err) {
				result = FleetPostResult{Outcome: FleetPostFenceBusy}
				return nil
			}
			return err
		}
		var op FleetOperation
		if err := tx.First(&op, opID).Error; err != nil {
			return err
		}
		if !api.fleetCanPost(&op) || op.Dispatch != FleetDispatchRunning || op.ExecutionEpoch != lease.Epoch || op.Grantee != lease.Grantee {
			result = FleetPostResult{Outcome: FleetPostFenceRefused}
			return errPostAbandoned
		}
		var expected *FleetOperationLine
		if len(original) != 0 {
			expected = original[0]
		}
		if op.TargetKind == fleetTargetKindSnapshot {
			if expected == nil || expected.ID != lineID || expected.OperationId != int64(opID) {
				return errFleetClaimLost
			}
			if _, err := fleetPostingPatch(tx, &op, tenant); err != nil {
				return err
			}
			got, err := fleetTryDeviceLock(tx.Statement.Context, tx, uint(expected.TargetId.Int64))
			if err != nil {
				return err
			}
			if !got {
				result = FleetPostResult{Outcome: FleetPostBusy}
				return errPostAbandoned
			}
			if _, err := fleetPostingLine(tx, &op, expected); err != nil {
				return err
			}
		}
		if err := fleetClaimLineOnTx(tx, lineID, map[string]any{"posting": d.posting, "code": d.code, "detail": d.detail}, expected); err != nil {
			return err
		}
		result = FleetPostResult{Outcome: FleetPostRefused, Code: d.code}
		if d.posting == string(ledger.PostingSkipped) {
			result.Outcome = FleetPostSkipped
		}
		return fleetCheckPostLease(lease, tx)
	})
	if errors.Is(err, errFleetClaimLost) {
		return FleetPostResult{Outcome: FleetPostLostRace}, nil
	}
	if errors.Is(err, errFleetLeaseExpired) ||
		(errors.Is(err, context.DeadlineExceeded) && !time.Now().Before(lease.Deadline)) {
		// A refusal the lease deadline cut short is an expired lease, not an error.
		return FleetPostResult{Outcome: FleetPostLeaseExpired}, nil
	}
	if errors.Is(err, errFleetSnapshotReviewChanged) || errors.Is(err, errSnapshotInactive) {
		return FleetPostResult{Outcome: FleetPostFenceRefused}, nil
	}
	if errors.Is(err, errPostAbandoned) {
		return api.fleetAbandoned(ctx, lineID, result)
	}
	if err != nil {
		if rdb.IsLockNotAvailable(err) {
			return FleetPostResult{Outcome: FleetPostFenceBusy}, nil
		}
		return FleetPostResult{}, err
	}
	return result, nil
}

// fleetAbandoned books an abandoned attempt. A try-lock miss is a retryable
// posting attempt whichever transaction met it, the effect's or the refusal's.
// Without backoff a busy head can spend every pass's permits before later due
// lines are selected.
func (api *Api) fleetAbandoned(ctx context.Context, lineID uint, result FleetPostResult) (FleetPostResult, error) {
	if result.Outcome != FleetPostBusy {
		return result, nil
	}
	if err := api.RecordFleetLineRetry(ctx, lineID, "DEVICE_BUSY", time.Time{}); err != nil {
		return FleetPostResult{}, err
	}
	result.Code = "DEVICE_BUSY"
	return result, nil
}

// fleetRetryDelay is the backoff after the nth failed attempt: one second doubling to a minute.
func fleetRetryDelay(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := time.Second
	for i := 1; i < attempts && d < time.Minute; i++ {
		d *= 2
	}
	if d > time.Minute {
		d = time.Minute
	}
	return d
}

// RecordFleetLineRetry notes a retryable failure on a line: one more attempt, its code and time, and
// when it may be tried again (a jittered backoff). Its predicate keeps it from
// touching a line that was cancelled, refused or redacted meanwhile.
// The operation's runtime row carries the same code and when it was met: the last error the engine met
// on this operation, which BulkChange serves as lastErrorCode and lastErrorAt. Each write is its own
// autocommit statement, so the runtime row stays outside every lock order. The line's statement reads
// the time after its row lock, so a replica that stalls between the two statements cannot overwrite a
// newer error with its older one: the runtime row only moves forward.
// now is a SQLite fixture input only; PostgreSQL schedules and stamps from its own clock.
func (api *Api) RecordFleetLineRetry(ctx context.Context, lineID uint, code string, now time.Time) error {
	db := api.RDB.DB(ctx)
	var line FleetOperationLine
	if err := db.Select("attempts", "operation_id").First(&line, lineID).Error; err != nil {
		return err
	}
	delay := fleetRetryDelay(int(line.Attempts) + 1)
	delay += time.Duration(rand.Int64N(int64(delay)/4 + 1))
	postgres := db.Dialector.Name() == "postgres"
	var stamp FleetOperationLine
	drivable := db.Model(&FleetOperation{}).Scopes(api.fleetExecutableScope).Select("id")
	predicate := fleetPlannedPredicate
	if len(api.fleetWiredHandoffs()) != 0 {
		predicate += " OR (" + fleetOTAPendingSQL + ")"
	}
	record := db.Model(&stamp).Where("id = ? AND ("+predicate+")", lineID).
		Where("operation_id IN (?)", drivable)
	if postgres {
		// PostgreSQL can evaluate SET expressions before waiting for an UPDATE's row lock.
		// Lock the eligible line first so both retry timestamps are sampled after that wait.
		locked := record.Session(&gorm.Session{}).Select("id").
			Clauses(clause.Locking{Strength: "NO KEY UPDATE"})
		record = record.Session(&gorm.Session{}).Where("id = (?)", locked).
			Clauses(clause.Returning{Columns: []clause.Column{{Name: "last_error_at"}}})
	} else if now.IsZero() {
		now = fleetClock()
	}
	nextAttempt := gorm.Expr("attempts + 1")
	recorded := record.Updates(map[string]any{
		"attempts":           nextAttempt,
		"last_error_code":    code,
		"last_error_at":      rdb.WallNowExpr(db, func() time.Time { return now }),
		"last_error_attempt": nextAttempt,
		"next_attempt_at":    fleetTimestampAfter(db, delay, now),
	})
	if recorded.Error != nil || recorded.RowsAffected == 0 {
		return recorded.Error
	}
	if fleetRetryHook != nil {
		fleetRetryHook()
	}
	at := stamp.LastErrorAt
	if !postgres {
		at = sql.NullTime{Time: now, Valid: true}
	}
	if !at.Valid {
		log.Warn().Str("code", code).Msg("A bulk change line's retry was recorded without its database time; its last error is left as it was")
		return nil
	}
	// Best effort, like the driver's heartbeat: the line's own record above is what retries run on, and a
	// diagnostic that could not be written must not turn a recorded retry into a failed post.
	// Only a newer line record replaces the operation's last error.
	if err := db.Model(&FleetOperationRuntime{}).
		Where("operation_id = ? AND (last_error_at IS NULL OR last_error_at < ?)", line.OperationId, at).
		Updates(map[string]any{"last_error_code": code, "last_error_at": at}).Error; err != nil {
		log.Warn().Err(err).Str("code", code).Msg("Unable to record a bulk change's last error; the line's own record stands")
	}
	return nil
}

// fleetLineStampOnTx is the origin stamp of a fleet line's write (ADR-088 C1), read in the posting
// transaction. The class comes from the approval kind of the contract version the operation runs
// under, never from the driver that posts the line: HUMAN_DIRECT (a person defined and started the
// operation themselves; fleetCaller refuses agents and services) is MANUAL, and any other kind,
// including one this build does not know, is OPTIMIZATION. The writer names the operation. A
// reversal posts through here too, so it takes its own operation's contract.
//
// A missing contract is an error, not a guess: an operation runs only under the contract it
// activated, and retention empties a contract's body but never deletes the row of a running one.
func fleetLineStampOnTx(tx *gorm.DB, op *FleetOperation) (control.Stamp, error) {
	var contract FleetOperationContract
	if err := tx.Select("approval_kind").
		Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).
		First(&contract).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Not wrapped: the caller reads a wrapped ErrRecordNotFound as "the target is gone".
			return control.Stamp{}, fmt.Errorf("operation %s has no contract v%d to stamp its line from",
				op.Token, op.ContractVersion)
		}
		return control.Stamp{}, err
	}
	class := control.ClassOptimization
	if contract.ApprovalKind == FleetApprovalHumanDirect {
		class = control.ClassManual
	}
	return control.Stamp{Class: class, Writer: control.WriterFleetOpPrefix + op.Token}, nil
}
