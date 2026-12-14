// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"gorm.io/gorm"
)

const (
	delegatedAlarmPending  = "PENDING"
	delegatedAlarmExpired  = "EXPIRED"
	delegatedAlarmApproved = "APPROVED"
	delegatedAlarmRejected = "REJECTED"
)

// DelegatedAlarmDecision is the sole terminal record for an immutable proposal.
// EffectRef identifies the ACK effect and is empty for a rejection.
type DelegatedAlarmDecision struct {
	TenantId      string    `gorm:"size:128;primaryKey;not null"`
	ProposalToken string    `gorm:"size:64;primaryKey;not null"`
	Decision      string    `gorm:"size:16;not null"`
	Actor         string    `gorm:"size:320;not null"`
	Digest        string    `gorm:"size:80;not null"`
	DecidedAt     time.Time `gorm:"not null"`
	EffectRef     string    `gorm:"size:128;not null"`
}

// insertDelegatedAlarmDecision belongs in the reviewer's transaction. A
// competing insert must fail the transaction, never replace the first decision
// or silently succeed alongside a second effect.
func insertDelegatedAlarmDecision(tx *gorm.DB, row *DelegatedAlarmProposal, decision, actor, effectRef string, now time.Time) error {
	if row.TenantId == "" || row.Token == "" || row.Digest == "" || actor == "" || now.IsZero() || !now.Before(row.ExpiresAt) ||
		(decision != delegatedAlarmApproved && decision != delegatedAlarmRejected) ||
		(decision == delegatedAlarmApproved) != (effectRef != "") {
		return errors.New("invalid delegated ACK decision")
	}
	return tx.Create(&DelegatedAlarmDecision{
		TenantId: row.TenantId, ProposalToken: row.Token, Decision: decision,
		Actor: actor, Digest: row.Digest, DecidedAt: now, EffectRef: effectRef,
	}).Error
}

// Both the open count and receipt projection must correlate on the full key.
const delegatedAlarmDecisionForProposal = `FROM delegated_alarm_decisions d
	WHERE d.tenant_id = delegated_alarm_proposals.tenant_id AND d.proposal_token = delegated_alarm_proposals.token`

type delegatedAlarmReceiptRow struct {
	DelegatedAlarmProposal
	Decision *string
}

func withDelegatedAlarmDecision(db *gorm.DB) *gorm.DB {
	return db.Select("delegated_alarm_proposals.*, (SELECT d.decision " + delegatedAlarmDecisionForProposal + ") AS decision")
}

func (row delegatedAlarmReceiptRow) status(now time.Time) (string, error) {
	if row.Decision != nil {
		switch *row.Decision {
		case delegatedAlarmApproved, delegatedAlarmRejected:
			return *row.Decision, nil
		default:
			return "", errors.New("unknown delegated ACK decision")
		}
	}
	if !now.Before(row.ExpiresAt) {
		return delegatedAlarmExpired, nil
	}
	return delegatedAlarmPending, nil
}
