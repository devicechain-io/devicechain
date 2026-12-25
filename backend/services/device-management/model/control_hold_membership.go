// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"gorm.io/gorm"
)

var errMembershipReplayed = errors.New("membership write already committed")

var errPrepareMembership = errors.New("prepare restrictive membership change")

// An attribute transaction discovers its joins from the actual selector
// results. Roll that attempt back, then bind the exact device, writer, patch
// and affected claims before calling CD. A retry redoes the whole write.
type membershipBarrier struct {
	request  holdRequest
	joins    []string
	replay   bool
	verify   func(*gorm.DB, time.Time) error
	finish   func(*gorm.DB, time.Time) error
	pending  *holdIntent
	delivery *holdIntent
}

func (b *membershipBarrier) bind(api *Api, tx *gorm.DB, device uint, writer string, ops AttributePatch) error {
	input := slices.Clone(ops)
	for i := range input {
		input[i].LastUpdated = time.Time{}
	}
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	anchors, err := api.deviceScopeAnchorsOnTx(tx.WithContext(controlFactContext(tx.Statement.Context)), device)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(data)
	line := b.request.Line
	state := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	b.request = holdRequest{Operation: holdJoin, Path: state.path, Line: line, Anchors: anchors, ScopeKind: string(ControlScopeDevice), ScopeRef: controlDeviceScopeRef(device), Actor: writer, Points: digest[:]}
	return nil
}

func (b *membershipBarrier) matches(ctx context.Context, row holdIntent) bool {
	var req holdRequest
	return json.Unmarshal(row.Request, &req) == nil && req.Operation == b.request.Operation && req.ScopeRef == b.request.ScopeRef &&
		req.Path == b.request.Path && req.Line == b.request.Line && req.sameScope(ctx) && req.visible(ctx) &&
		req.Actor == b.request.Actor && bytes.Equal(req.Points, b.request.Points)
}

// Called only after a device joins. Rebuilding a held version outside
// a drained transaction must also fail closed. A newly created device
// has no preceding incarnation on which a send could be in flight.
func (api *Api) guardHeldJoin(tx *gorm.DB, ref string) error {
	if !attributeClaimsEnabled {
		return nil
	}
	if state := controlClaimTxStateOf(tx); state != nil && state.drained {
		return nil
	}
	ctx := controlFactContext(tx.Statement.Context)
	db := tx.WithContext(ctx)
	state, _ := ctx.Value(attributeTxContextKey{}).(*attributeTxState)
	if state != nil && state.activation != nil {
		if state.activation.Mode != control.ModeEnforce {
			return nil
		}
	} else if active, err := api.claimActivation(db); err != nil || active.Mode != control.ModeEnforce {
		return err
	}
	now, err := controlClaimNow(db)
	if err != nil {
		return err
	}
	var tokens []string
	if err := db.Model(&ControlClaim{}).Where("scope_kind = ? AND scope_ref = ? AND released_at IS NULL AND lease_until > ?", ControlScopeGroupVersion, ref, now).Pluck("token", &tokens).Error; err != nil {
		return err
	}
	if len(tokens) == 0 {
		return nil
	}
	if state == nil || state.barrier.request.Operation != holdJoin && state.barrier.request.Operation != holdRepair {
		return errControlDeferred
	}
	state.barrier.joins = append(state.barrier.joins, tokens...)
	return nil
}

func (b *membershipBarrier) input() holdRequest {
	req := b.request
	slices.Sort(b.joins)
	data, _ := json.Marshal(slices.Compact(b.joins))
	req.Token = string(data)
	return req
}

func (api *Api) commitMembership(ctx context.Context, discovered *attributeTxState, write func(*gorm.DB) error) error {
	request := discovered.barrier.input()
	retry := &attributeTxState{path: discovered.path, barrier: membershipBarrier{replay: true}}
	round, err := api.runHold(ctx, true, "", func(tx *gorm.DB, now time.Time, r *holdRound) error {
		if !r.final {
			r.attribute = retry
			r.write = write
		} else {
			request = retry.barrier.input()
		}
		ok, err := r.admit(tx, now, request)
		if err != nil || !ok {
			return err
		}
		if !r.final {
			return errControlDeferred
		}
		_, err = bumpControlClaimHeadTx(tx.WithContext(controlFactContext(tx.Statement.Context)), now)
		return err
	})
	// A committed attribute transaction owes the caller all the normal
	// post-commit work. Delivery has its own durable retry slot.
	if round != nil && round.final && round.row.Phase == "COMMITTED" {
		return nil
	}
	return err
}

// Membership replay enters through the same writer. K_device and K_family
// precede K_claims, which lockedAttributeControl takes exclusively this time.
// All provisional writes roll back on a changed scope or failed validation.
func (r *holdRound) finalTransaction(ctx context.Context, proof holdProof, finish func(*gorm.DB, time.Time) error) error {
	if r.attribute == nil {
		return r.api.runControlClaimTx(ctx, r.group, finish)
	}
	pending := r.row
	return retryAttributeTx(ctx, r.attribute.path, func() error {
		r.row, r.checked, r.refusal = pending, false, nil
		state := &controlClaimTxState{families: map[string]bool{}}
		verify := func(tx *gorm.DB, now time.Time) error { return r.checkPending(tx, proof, now) }
		*r.attribute = attributeTxState{path: r.attribute.path, barrier: membershipBarrier{replay: true, verify: verify, finish: finish}}
		attempt := context.WithValue(ctx, controlClaimTxKey{}, state)
		attempt = context.WithValue(attempt, attributeTxContextKey{}, r.attribute)
		if attributeClaimsEnabled {
			r.attribute.floor.placement = r.api.RDB.EvidencePlacementOf(attempt)
		}
		db := r.api.RDB.DB(attempt)
		return db.Transaction(func(tx *gorm.DB) error {
			if err := fleetSetLockTimeout(tx.WithContext(controlFactContext(attempt)), controlClaimLockTimeout); err != nil {
				return err
			}
			now, err := controlClaimNow(tx)
			if err != nil {
				return err
			}
			// Reject stale replies before invoking the writer, then check
			// again under K_claims before the first attribute mutation.
			if err := verify(tx, now); err != nil {
				return err
			}
			if err := r.write(tx); err != nil {
				return r.writeError(err)
			}
			if !state.claims || !r.checked || r.row.Phase != "COMMITTED" {
				return errHoldChanged
			}
			return r.api.recheckAttributeWriteFloor(tx, r.attribute.floor)
		}, attributeActivationTx(db, attributeClaimsEnabled)...)
	})
}

// The actual selector results are known here. Commit the decision before
// taking ownership outbox rows or the fleet line. A later refusal rolls the
// decision back together with the generation and the attribute.
func finishMembership(tx *gorm.DB) error {
	state, _ := tx.Statement.Context.Value(attributeTxContextKey{}).(*attributeTxState)
	if state == nil {
		return nil
	}
	if !state.barrier.replay {
		if len(state.barrier.joins) != 0 {
			return errPrepareMembership
		}
		return nil
	}
	if state.barrier.pending == nil || !controlClaimTxStateOf(tx).claims {
		return errHoldChanged
	}
	now, err := controlClaimNow(tx)
	if err != nil {
		return err
	}
	if state.caller != nil {
		tx = tx.WithContext(state.caller)
	}
	return state.barrier.finish(tx, now)
}
