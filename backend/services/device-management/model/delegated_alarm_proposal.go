// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// Review will present the signed proof and the stored customer, principal,
// session, membership and policy version to user-management under the reviewer's
// own bearer. Proofs are minted afresh, so only the stable terms enter the digest.
type delegatedAlarmStoredTerms struct {
	delegatedAlarmTerms
	ProposerProof string `json:"proposerProof,omitempty"`
}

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

// SubmitDelegatedAlarmACK checks live authority on every call. Only new submissions
// depend on the current alarm cycle and ownership.
func (api *Api) SubmitDelegatedAlarmACK(ctx context.Context, req DelegatedAlarmACKRequest, requestID, digest string) (*DelegatedAlarmProposal, error) {
	if len(requestID) == 0 || len(requestID) > MaxProposalRequestId || !printable(requestID) {
		return nil, fmt.Errorf("request ID must be 1 to %d printable characters", MaxProposalRequestId)
	}
	caller, err := api.authorizeDelegatedAlarm(ctx, req.Customer, true)
	if err != nil {
		return nil, err
	}
	if err := req.normalize(); err != nil {
		return nil, err
	}
	ledger := api.delegatedAlarmLedger(ctx, caller)
	lookup := func(db *gorm.DB) (*DelegatedAlarmProposal, error) {
		return delegatedAlarmReceipt(caller.filterLedger(db).Where("request_id = ?", requestID))
	}
	prior, err := lookup(ledger)
	if err == nil {
		return caller.submittedReceipt(prior, req, digest)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// A cheap refusal before any lock. It is repeated once the counters are locked, because
	// the wait for them can be long enough for an alarm to clear and re-raise.
	preview, previewErr := api.buildDelegatedAlarmPreview(ctx, caller, req, nil)
	if previewErr != nil && !errors.Is(previewErr, errDelegatedAlarmTarget) {
		return nil, previewErr
	}
	if previewErr == nil && !actiongate.DigestEqual(digest, preview.Digest) {
		previewErr = errDelegatedAlarmDigest
	}
	if previewErr != nil {
		// A submission may have committed after the first miss, before the
		// preview saw a new alarm cycle or a change of ownership.
		prior, err := lookup(ledger)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, previewErr
		}
		if err != nil {
			return nil, err
		}
		return caller.submittedReceipt(prior, req, digest)
	}

	var receipt *DelegatedAlarmProposal
	err = ledger.Transaction(func(tx *gorm.DB) error {
		membership := caller.grant.Membership
		if err := actiongate.LockCounters(tx, "delegated-alarm-ack-v1", caller.tenant, membership, caller.principal); err != nil {
			return err
		}
		// Another submission may have committed while we waited for the lock.
		prior, err := lookup(tx)
		if err == nil {
			receipt = prior
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// The terms recorded are the terms as they stand under the lock, never as they stood
		// before the wait for it.
		locked, err := api.buildDelegatedAlarmPreview(ctx, caller, req, tx)
		if err != nil {
			return err
		}
		if !actiongate.DigestEqual(digest, locked.Digest) {
			return errDelegatedAlarmDigest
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
		if err := checkDelegatedAlarmBudget(tx, membership, now, locked.Terms.ProposalsPerHour); err != nil {
			return err
		}
		token, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		// The receipt's lifetime starts now, after the wait for the lock, while the proof's
		// started when user-management signed it. The earlier of the two ends the receipt.
		expiresAt := now.Add(time.Duration(caller.grant.TTLSeconds) * time.Second)
		if proofExpiresAt := caller.grant.ProofExpiresAt.UTC(); proofExpiresAt.Before(expiresAt) {
			expiresAt = proofExpiresAt
		}
		if !expiresAt.After(now) {
			return actiongate.ErrPolicyUnavailable
		}
		stored, err := actiongate.Canonical(delegatedAlarmStoredTerms{
			delegatedAlarmTerms: locked.Terms, ProposerProof: caller.grant.ProposerProof,
		})
		if err != nil {
			return err
		}
		row := &DelegatedAlarmProposal{
			CreatedAt: now, ExpiresAt: expiresAt,
			TenantId: caller.tenant, Customer: caller.customer, Membership: membership,
			Token: "dap_" + token.String(), RequestId: requestID,
			Principal: caller.principal, SessionId: caller.session, Digest: digest, Terms: datatypes.JSON(stored),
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
		receipt, err = lookup(tx)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errDelegatedAlarmRequestUsed
		}
		return err
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, err
	}
	return caller.submittedReceipt(receipt, req, digest)
}

// Match the supplied input against the original terms. The digest alone cannot
// establish that the caller sent the same request.
func (caller delegatedAlarmCaller) submittedReceipt(row *DelegatedAlarmProposal, req DelegatedAlarmACKRequest, digest string) (*DelegatedAlarmProposal, error) {
	var terms delegatedAlarmTerms
	if json.Unmarshal(row.Terms, &terms) != nil || terms.Protocol != delegatedAlarmAckV1 ||
		terms.Tenant != caller.tenant || terms.Customer != caller.customer || terms.Membership != caller.grant.Membership ||
		terms.Principal != caller.principal || terms.Session != caller.session ||
		terms.Rationale != req.Rationale || len(terms.Targets) != len(req.AlarmTokens) || !actiongate.DigestEqual(row.Digest, digest) {
		return nil, errDelegatedAlarmRequestUsed
	}
	for i, token := range req.AlarmTokens {
		if terms.Targets[i].AlarmToken != token {
			return nil, errDelegatedAlarmRequestUsed
		}
	}
	// Canonicalize only the reviewed terms, stripping the private proposer proof.
	encoded, err := actiongate.Canonical(terms)
	if err != nil {
		return nil, err
	}
	if !actiongate.DigestEqual(actiongate.Digest(delegatedAlarmAckV1, encoded, nil), digest) {
		return nil, errDelegatedAlarmRequestUsed
	}
	out := *row
	out.Terms = datatypes.JSON(encoded)
	return &out, nil
}

func checkDelegatedAlarmBudget(tx *gorm.DB, membership string, now time.Time, perHour int) error {
	var counts actiongate.Counts
	if err := tx.Model(&DelegatedAlarmProposal{}).
		Where("membership = ? AND created_at >= ?", membership, now.Add(-actiongate.CounterWindow)).
		Count(&counts.ClientHour).Error; err != nil {
		return err
	}
	if err := tx.Model(&DelegatedAlarmProposal{}).Where("membership = ? AND expires_at > ?", membership, now).
		Where("NOT EXISTS (SELECT 1 " + delegatedAlarmDecisionForProposal + ")").
		Count(&counts.ClientOpen).Error; err != nil {
		return err
	}
	if reason := actiongate.LimitsFor(perHour).Refusal(counts); reason != "" {
		return fmt.Errorf("delegated ACK proposal limit: %s", reason)
	}
	return nil
}

// DelegatedAlarmReceipt is what a receipt read returns: the caller's own receipt with its
// stored terms narrowed to the targets the caller can still see. A target is withheld when
// its alarm or its source device has since left the selected customer's sight (a device
// transferred away, a cycle no longer stamped for the customer, a withheld position, a
// recreated alarm or device under the same token). Its stored facts are not returned, and
// neither is anything else that could carry them: the digest computed over them, and the
// caller-written rationale and request ID, which may quote a target. Only the fact that
// something was withheld is said, never how many: a receipt that names fewer alarms than
// it covers would otherwise misstate what a review would decide.
type DelegatedAlarmReceipt struct {
	ID              uint
	Token           string
	Status          string
	RequestId       string // empty when any target is withheld
	CreatedAt       time.Time
	ExpiresAt       time.Time
	Terms           delegatedAlarmTerms // Rationale empty when any target is withheld
	Digest          string              // empty when any target is withheld
	TargetsWithheld bool
}

// delegatedAlarmVisibleReceipts re-applies the preview's target visibility to stored
// receipts before anything leaves the model. Receipts are the caller's own submissions in
// their current membership, so a receipt itself stays listed and counted; what it may
// still say about each target is decided now, not at submit.
func (api *Api) delegatedAlarmVisibleReceipts(ctx context.Context, caller delegatedAlarmCaller, rows []delegatedAlarmReceiptRow, within *gorm.DB) ([]DelegatedAlarmReceipt, error) {
	stored := make([]delegatedAlarmTerms, len(rows))
	var tokens []string
	for i, row := range rows {
		// The parser's detail may quote a stored target value, so it is not passed on.
		if json.Unmarshal(row.Terms, &stored[i]) != nil {
			return nil, fmt.Errorf("delegated ACK receipt %s: stored terms are unreadable", row.Token)
		}
		terms := stored[i]
		if terms.Protocol != delegatedAlarmAckV1 || terms.Tenant != row.TenantId || terms.Tenant != caller.tenant ||
			terms.Customer != row.Customer || terms.Customer != caller.customer ||
			terms.Membership != row.Membership || terms.Membership != caller.grant.Membership {
			return nil, fmt.Errorf("delegated ACK receipt %s: stored terms do not match the ledger row", row.Token)
		}
		for _, target := range terms.Targets {
			tokens = append(tokens, target.AlarmToken)
		}
	}
	slices.Sort(tokens)
	tokens = slices.Compact(tokens)
	visible, err := api.visibleDelegatedAlarmTargets(ctx, caller, tokens, within)
	if err != nil {
		return nil, err
	}
	out := make([]DelegatedAlarmReceipt, len(rows))
	now := time.Now()
	for i, row := range rows {
		status, err := row.status(now)
		if err != nil {
			return nil, err
		}
		terms := stored[i]
		kept := make([]delegatedAlarmTarget, 0, len(terms.Targets))
		for _, target := range terms.Targets {
			// The same alarm row from the same device row, not merely the same tokens.
			if now, ok := visible[target.AlarmToken]; ok && now.AlarmID == target.AlarmID &&
				now.DeviceID == target.DeviceID && now.DeviceToken == target.DeviceToken {
				kept = append(kept, target)
			}
		}
		withheld := len(kept) != len(terms.Targets)
		terms.Targets = kept
		out[i] = DelegatedAlarmReceipt{
			ID: row.ID, Token: row.Token, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt,
			Terms: terms, TargetsWithheld: withheld, Status: status,
		}
		if withheld {
			out[i].Terms.Rationale = ""
		} else {
			out[i].RequestId, out[i].Digest = row.RequestId, row.Digest
		}
	}
	return out, nil
}

// DelegatedAlarmProposalByToken reads a receipt within the caller's selected customer and
// current membership, with the stored targets narrowed to those the caller can see now.
func (api *Api) DelegatedAlarmProposalByToken(ctx context.Context, customer, token string) (*DelegatedAlarmReceipt, error) {
	caller, err := api.authorizeDelegatedAlarm(ctx, customer, false)
	if err != nil {
		return nil, err
	}
	query := caller.filterLedger(api.delegatedAlarmLedger(ctx, caller)).Model(&DelegatedAlarmProposal{})
	var row delegatedAlarmReceiptRow
	if err := withDelegatedAlarmDecision(query).Where("token = ?", token).Take(&row).Error; err != nil {
		return nil, err
	}
	out, err := api.delegatedAlarmVisibleReceipts(ctx, caller, []delegatedAlarmReceiptRow{row}, nil)
	if err != nil {
		return nil, err
	}
	return &out[0], nil
}

// ListDelegatedAlarmProposals uses one snapshot for count, page and visibility. Target
// visibility narrows each receipt's terms and never removes a receipt, so the count and
// the page agree without a second visibility pass over the count.
func (api *Api) ListDelegatedAlarmProposals(ctx context.Context, customer string, page rdb.Pagination) ([]DelegatedAlarmReceipt, rdb.SearchResultsPagination, error) {
	caller, err := api.authorizeDelegatedAlarm(ctx, customer, false)
	if err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	var out []DelegatedAlarmReceipt
	var pagination rdb.SearchResultsPagination
	err = delegatedAlarmSnapshot(api.delegatedAlarmLedger(ctx, caller), func(tx *gorm.DB) error {
		db, stats := api.RDB.ListOfDB(tx, &DelegatedAlarmProposal{}, caller.filterLedger, page)
		var rows []delegatedAlarmReceiptRow
		if err := withDelegatedAlarmDecision(db).Find(&rows).Error; err != nil {
			return err
		}
		pagination = stats
		var err error
		out, err = api.delegatedAlarmVisibleReceipts(ctx, caller, rows, tx)
		return err
	})
	if err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	return out, pagination, nil
}
