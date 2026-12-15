// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DelegatedAlarmACKForReview returns the whole reviewable receipt or nothing.
// Only the authority client sees the proposer's signed proof.
func (api *Api) DelegatedAlarmACKForReview(ctx context.Context, customer, token string) (*DelegatedAlarmReceipt, error) {
	return api.reviewDelegatedAlarmACK(ctx, customer, token, "", "")
}

func (api *Api) ApproveDelegatedAlarmACK(ctx context.Context, customer, token, digest string) (*DelegatedAlarmReceipt, error) {
	return api.reviewDelegatedAlarmACK(ctx, customer, token, digest, delegatedAlarmApproved)
}

func (api *Api) RejectDelegatedAlarmACK(ctx context.Context, customer, token, digest string) (*DelegatedAlarmReceipt, error) {
	return api.reviewDelegatedAlarmACK(ctx, customer, token, digest, delegatedAlarmRejected)
}

func (api *Api) reviewDelegatedAlarmACK(ctx context.Context, customer, token, digest, decision string) (*DelegatedAlarmReceipt, error) {
	caller, err := delegatedAlarmSession(ctx, customer, auth.AlarmDelegatedAckReview, true)
	if err != nil {
		return nil, err
	}
	authority := api.DelegatedAlarmReviewAuthority
	if authority == nil {
		return nil, actiongate.ErrPolicyUnavailable
	}
	ledger := api.delegatedAlarmLedger(ctx, caller)
	var row delegatedAlarmReceiptRow
	query := ledger.Model(&DelegatedAlarmProposal{}).Where("customer = ? AND token = ?", customer, token)
	if err := withDelegatedAlarmDecision(query).Take(&row).Error; err != nil {
		return nil, err
	}
	if row.Principal == caller.principal || row.SessionId == caller.session {
		return nil, auth.ErrForbidden
	}
	// Check both memberships and fresh MFA before exposing any detail or taking locks.
	if err := authority.AuthorizeDelegatedAlarmReview(ctx, &row.DelegatedAlarmProposal); err != nil {
		return nil, err
	}
	status, err := row.status(time.Now())
	if err != nil {
		return nil, err
	}
	var terms delegatedAlarmTerms
	if json.Unmarshal(row.Terms, &terms) != nil || terms.Protocol != delegatedAlarmAckV1 ||
		terms.Tenant != caller.tenant || terms.Customer != customer || terms.Membership != row.Membership ||
		terms.Principal != row.Principal || terms.Session != row.SessionId ||
		terms.Review.Required != 1 || terms.Review.SelfRule != approval.SelfNever ||
		!slices.Contains(terms.Review.Authorities, string(auth.AlarmDelegatedAckReview)) ||
		len(terms.Targets) == 0 || len(terms.Targets) > MaxProposalAlarms {
		return nil, errDelegatedAlarmDigest
	}
	stored, err := terms.digest()
	if err != nil || !actiongate.DigestEqual(stored, row.Digest) ||
		(decision != "" && !actiongate.DigestEqual(digest, row.Digest)) {
		return nil, errDelegatedAlarmDigest
	}
	tokens := make([]string, len(terms.Targets))
	for i, target := range terms.Targets {
		if core.ValidateToken(target.AlarmToken) != nil || (i > 0 && target.AlarmToken <= tokens[i-1]) {
			return nil, errDelegatedAlarmTarget
		}
		tokens[i] = target.AlarmToken
	}
	checkTargets := func(tx *gorm.DB) error {
		current, err := api.delegatedAlarmTargets(ctx, caller, tokens, tx)
		if err != nil {
			return err
		}
		// Includes both row identities and tokens, UTC raise time and contributor version.
		if !slices.Equal(current, terms.Targets) {
			return errDelegatedAlarmDigest
		}
		return nil
	}
	receipt := &DelegatedAlarmReceipt{
		ID: row.ID, Token: row.Token, Status: status, RequestId: row.RequestId,
		CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, Terms: terms, Digest: row.Digest,
	}
	if decision == "" {
		if err := checkTargets(nil); err != nil {
			return nil, err
		}
		return receipt, nil
	}
	if status != delegatedAlarmPending {
		return nil, actiongate.ErrNotPending
	}

	err = ledger.Transaction(func(tx *gorm.DB) error {
		if err := actiongate.SetExecutionTimeouts(tx, lockTimeout, statementTimeout); err != nil {
			return err
		}
		// Pin the same immutable submission. Read the decision in a fresh statement
		// after the wait so a concurrent winner is visible at READ COMMITTED.
		locked, err := delegatedAlarmReceipt(tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND customer = ? AND token = ? AND digest = ?", row.ID, customer, token, digest))
		if err != nil {
			return err
		}
		if !bytes.Equal(locked.Terms, row.Terms) || !locked.ExpiresAt.Equal(row.ExpiresAt) {
			return errDelegatedAlarmDigest
		}
		var decided int64
		if err := tx.Model(&DelegatedAlarmDecision{}).Where("proposal_token = ?", token).Count(&decided).Error; err != nil {
			return err
		}
		if decided != 0 {
			return actiongate.ErrNotPending
		}
		if err := lockDelegatedAlarmOwnership(tx, customer, terms.Targets); err != nil {
			return err
		}
		var alarms []*Alarm
		if err := rdb.FindByKeys(tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("token"), &alarms, "token", tokens); err != nil {
			return err
		}
		if len(alarms) != len(tokens) {
			return errDelegatedAlarmTarget
		}
		if err := checkTargets(tx); err != nil {
			return err
		}
		if err := rdb.ReadFenceIfEnforced(ctx, tx, caller.tenant); err != nil {
			return err
		}
		effect := ""
		if decision == delegatedAlarmApproved {
			effect = locked.Token // One ACK batch per proposal.
			if err := acknowledgeDelegatedAlarms(ctx, tx, alarms, caller.principal); err != nil {
				return err
			}
		}
		if err := insertDelegatedAlarmDecision(tx, locked, decision, caller.principal, effect, time.Now().UTC()); err != nil {
			return err
		}
		// No SQL between the bounded live check and COMMIT. A refusal rolls
		// back the decision, every ACK and every queued event together.
		_, err = actiongate.CommitPoint(ctx, tx, func(dctx context.Context) (actiongate.ExecutionDecision, error) {
			return actiongate.ExecutionDecision{}, authority.AuthorizeDelegatedAlarmReview(dctx, locked)
		})
		if err != nil {
			return err
		}
		if !time.Now().Before(locked.ExpiresAt) {
			return errProposalExpired
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	receipt.Status = decision
	return receipt, nil
}

func acknowledgeDelegatedAlarms(ctx context.Context, tx *gorm.DB, alarms []*Alarm, reviewer string) error {
	for _, alarm := range alarms {
		event, err := ackAlarmTx(ctx, tx, alarm, &reviewer)
		if err != nil {
			return err
		}
		if event != nil {
			if err := queueAlarmEventOnTx(ctx, tx, alarm, event); err != nil {
				return err
			}
		}
	}
	return nil
}

// Lock a tracked edge to the selected customer for every device, blocking device
// replacement, edge removal and untracking even by old writers. A newly inserted edge cannot
// stand in for a missing lock.
//
// LOCK ORDER: devices in ascending ID, then their edges in ascending edge ID, then the
// relationship types. Device deletion holds its device row before it removes edges, and
// customer and device deletion both remove edges in ascending ID
// (removeRelationshipsWithGenerationTx). One statement joining all three tables would lock
// rows in whatever order the plan scans them, and a device with a lower ID can hold a higher
// edge ID, so a review waiting on one edge could hold the edge a deletion takes next.
func lockDelegatedAlarmOwnership(tx *gorm.DB, customer string, targets []delegatedAlarmTarget) error {
	ids := make([]uint, len(targets))
	for i, target := range targets {
		ids[i] = target.DeviceID
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var devices []Device
	if err := rdb.FindByKeys(tx.Select("id").Order("id").Clauses(clause.Locking{Strength: "SHARE"}),
		&devices, "id", ids); err != nil {
		return err
	}
	if len(devices) != len(ids) {
		return errDelegatedAlarmTarget
	}
	var edges []EntityRelationship
	if err := rdb.FindByKeys(tx.Select("id", "source_id", "relationship_type_id").
		Where("source_type = ? AND target_type = ? AND target_token = ?", string(entity.TypeDevice), auth.AnchorKindCustomer, customer).
		Order("id").Clauses(clause.Locking{Strength: "SHARE"}), &edges, "source_id", ids); err != nil {
		return err
	}
	typeIDs := make([]uint, 0, len(edges))
	for _, edge := range edges {
		typeIDs = append(typeIDs, edge.RelationshipTypeId)
	}
	slices.Sort(typeIDs)
	typeIDs = slices.Compact(typeIDs)
	var tracked []EntityRelationshipType
	if err := rdb.FindByKeys(tx.Select("id").Where("tracked").Order("id").Clauses(clause.Locking{Strength: "SHARE"}),
		&tracked, "id", typeIDs); err != nil {
		return err
	}
	isTracked := make(map[uint]bool, len(tracked))
	for _, rt := range tracked {
		isTracked[rt.ID] = true
	}
	owned := make(map[uint]bool, len(ids))
	for _, edge := range edges {
		if isTracked[edge.RelationshipTypeId] {
			owned[edge.SourceId] = true
		}
	}
	if len(owned) != len(ids) {
		return errDelegatedAlarmTarget
	}
	return nil
}
