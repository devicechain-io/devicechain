// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// DelegatedAlarmProposal is the immutable receipt in the separate customer ACK ledger.
type DelegatedAlarmProposal struct {
	ID         uint           `gorm:"primaryKey;index:idx_delegated_alarm_proposal_list,priority:4"`
	CreatedAt  time.Time      `gorm:"not null"`
	ExpiresAt  time.Time      `gorm:"not null"`
	TenantId   string         `gorm:"size:128;not null;uniqueIndex:uix_delegated_alarm_proposal_token,priority:1;uniqueIndex:uix_delegated_alarm_proposal_request,priority:1;index:idx_delegated_alarm_proposal_list,priority:1"`
	Token      string         `gorm:"size:64;not null;uniqueIndex:uix_delegated_alarm_proposal_token,priority:2"`
	Membership string         `gorm:"size:128;not null;uniqueIndex:uix_delegated_alarm_proposal_request,priority:2;index:idx_delegated_alarm_proposal_list,priority:2"`
	Customer   string         `gorm:"size:128;not null;index:idx_delegated_alarm_proposal_list,priority:3"`
	RequestId  string         `gorm:"size:128;not null;uniqueIndex:uix_delegated_alarm_proposal_request,priority:3"`
	Principal  string         `gorm:"size:320;not null"`
	SessionId  string         `gorm:"size:64;not null"`
	Digest     string         `gorm:"size:80;not null"`
	Terms      datatypes.JSON `gorm:"not null"`
}

func (DelegatedAlarmProposal) DefaultOrder() string { return "delegated_alarm_proposals.id DESC" }

var errDelegatedAlarmRequestUsed = conflict.New("delegated ACK request ID is already in use")

// delegatedAlarmLedger retains the tenant fence and actor claims. The ledger
// has no general scoped access rule: its only access path has already checked
// live authority and adds the selected customer and membership on every read.
func (api *Api) delegatedAlarmLedger(ctx context.Context, caller delegatedAlarmCaller) *gorm.DB {
	claims := *caller.claims
	claims.ScopeAnchors = nil
	return api.RDB.DB(auth.WithClaims(ctx, &claims))
}

func (caller delegatedAlarmCaller) filterLedger(db *gorm.DB) *gorm.DB {
	db = db.Where("customer = ?", caller.customer)
	return db.Where("membership = ?", caller.grant.Membership)
}

func delegatedAlarmReceipt(query *gorm.DB) (*DelegatedAlarmProposal, error) {
	var row DelegatedAlarmProposal
	if err := query.Take(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

// SubmitDelegatedAlarmACK checks live authority and recomputes the reviewed
// terms before consulting the ledger. Identical retries return the first receipt.
func (api *Api) SubmitDelegatedAlarmACK(ctx context.Context, req DelegatedAlarmACKRequest, requestID, digest string) (*DelegatedAlarmProposal, error) {
	if len(requestID) == 0 || len(requestID) > MaxProposalRequestId || !printable(requestID) {
		return nil, fmt.Errorf("request ID must be 1 to %d printable characters", MaxProposalRequestId)
	}
	caller, err := api.authorizeDelegatedAlarm(ctx, req.Customer)
	if err != nil {
		return nil, err
	}
	preview, encoded, err := api.buildDelegatedAlarmPreview(ctx, caller, req)
	if err != nil {
		return nil, err
	}
	if !actiongate.DigestEqual(digest, preview.Digest) {
		return nil, errDelegatedAlarmDigest
	}

	var receipt *DelegatedAlarmProposal
	err = api.delegatedAlarmLedger(ctx, caller).Transaction(func(tx *gorm.DB) error {
		membership := caller.grant.Membership
		if err := actiongate.LockCounters(tx, "delegated-alarm-ack-v1", caller.tenant, membership, caller.principal); err != nil {
			return err
		}
		lookup := func() (*DelegatedAlarmProposal, error) {
			return delegatedAlarmReceipt(caller.filterLedger(tx).Where("request_id = ?", requestID))
		}
		match := func(prior *DelegatedAlarmProposal) error {
			if !actiongate.DigestEqual(prior.Digest, digest) {
				return errDelegatedAlarmRequestUsed
			}
			receipt = prior
			return nil
		}
		prior, err := lookup()
		if err == nil {
			return match(prior)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// The request ID is unique per membership across customers. A prior row under
		// another customer is that conflict, and must not be reported as a spent budget.
		var used int64
		if err := tx.Model(&DelegatedAlarmProposal{}).Where("membership = ? AND request_id = ?", membership, requestID).
			Count(&used).Error; err != nil {
			return err
		}
		if used != 0 {
			return errDelegatedAlarmRequestUsed
		}
		now := time.Now().UTC().Truncate(time.Microsecond)
		if err := checkDelegatedAlarmBudget(tx, membership, now, preview.Terms.ProposalsPerHour); err != nil {
			return err
		}
		token, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		row := &DelegatedAlarmProposal{
			CreatedAt: now, ExpiresAt: now.Add(time.Duration(caller.grant.TTLSeconds) * time.Second),
			TenantId: caller.tenant, Customer: caller.customer, Membership: membership,
			Token: "dap_" + token.String(), RequestId: requestID,
			Principal: caller.principal, SessionId: caller.session, Digest: digest, Terms: datatypes.JSON(encoded),
		}
		// Customer is intentionally outside the idempotency key. A retry naming
		// a different customer must conflict without reading its other receipt.
		insert := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "membership"}, {Name: "request_id"}},
			DoNothing: true,
		}).Create(row)
		if insert.Error != nil {
			return insert.Error
		}
		if insert.RowsAffected == 1 {
			receipt = row
			return nil
		}
		prior, err = lookup()
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errDelegatedAlarmRequestUsed
		}
		if err != nil {
			return err
		}
		return match(prior)
	})
	if err != nil {
		return nil, err
	}
	return receipt, nil
}

func checkDelegatedAlarmBudget(tx *gorm.DB, membership string, now time.Time, perHour int) error {
	var counts actiongate.Counts
	if err := tx.Model(&DelegatedAlarmProposal{}).
		Where("membership = ? AND created_at >= ?", membership, now.Add(-actiongate.CounterWindow)).
		Count(&counts.ClientHour).Error; err != nil {
		return err
	}
	if err := tx.Model(&DelegatedAlarmProposal{}).Where("membership = ? AND expires_at > ?", membership, now).
		Count(&counts.ClientOpen).Error; err != nil {
		return err
	}
	if reason := actiongate.LimitsFor(perHour).Refusal(counts); reason != "" {
		return fmt.Errorf("delegated ACK proposal limit: %s", reason)
	}
	return nil
}

// DelegatedAlarmProposalByToken reads a receipt within the caller's selected
// customer and current membership.
//
// 🔴 NOT YET FIT TO SERVE AS IS. The stored terms name alarm and device tokens and raise
// times as they were at submit. A caller who has since lost sight of a target (a
// withheld position, a device transferred to another customer) must not read them back
// here: the slice that serves these readers applies the preview's target visibility to
// the returned terms, and to the count when it excludes receipts.
func (api *Api) DelegatedAlarmProposalByToken(ctx context.Context, customer, token string) (*DelegatedAlarmProposal, error) {
	caller, err := api.authorizeDelegatedAlarm(ctx, customer)
	if err != nil {
		return nil, err
	}
	return delegatedAlarmReceipt(caller.filterLedger(api.delegatedAlarmLedger(ctx, caller)).Where("token = ?", token))
}

// ListDelegatedAlarmProposals uses the same scope for the count and the page.
func (api *Api) ListDelegatedAlarmProposals(ctx context.Context, customer string, page rdb.Pagination) ([]DelegatedAlarmProposal, rdb.SearchResultsPagination, error) {
	caller, err := api.authorizeDelegatedAlarm(ctx, customer)
	if err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	db, pagination := api.RDB.ListOfDB(api.delegatedAlarmLedger(ctx, caller), &DelegatedAlarmProposal{}, caller.filterLedger, page)
	var rows []DelegatedAlarmProposal
	if err := db.Find(&rows).Error; err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	return rows, pagination, nil
}
