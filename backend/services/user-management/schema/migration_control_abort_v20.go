// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"strings"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlAbortV20())

type abortReceiptV20Snapshot struct {
	TenantID                           string
	Incarnation                        int64
	PlacementGroup                     int32
	PlacementEpoch, Epoch, Revision    int64
	RequestID, Target                  string
	ProofRound                         int64
	Owner, Subject, Kind               string
	ErasureEpoch                       *int64
	CensusHash, EvidenceHash, Evidence []byte
	ObservedAt, CreatedAt              time.Time
	ValidUntil                         *time.Time
}

func (abortReceiptV20Snapshot) TableName() string { return "iam_control_activation_receipts" }

const abortProducerV20 = `CONSTRAINT control_receipt_producer CHECK (
		(owner = 'user-management' AND kind IN ('CENSUS','RELEASE','ABORT')) OR
		(owner = 'device-management' AND kind IN ('STAGED','WRITERS_IDLE','ACK','RELEASED','ABORTED')) OR
		(owner = 'command-delivery' AND kind IN ('STAGED','WRITERS_IDLE','GRANTS_CLEAR','HANDOFFS_CLEAR','ACK','RELEASED','ABORTED')) OR
		(owner = 'update-management' AND kind IN ('STAGED','ISSUER_IDLE','GRANTS_CLEAR','RELEASED')))`

// Keep the receipt row and epoch decision index unchanged for overlapping pods.
// Both comparisons use the frozen predecessor DDL, never the running journal model.
func NewControlAbortV20() *gormigrate.Migration {
	return journalMigrationV20("20270410000021", func(tx *gorm.DB) error {
		table := abortReceiptV20Snapshot{}.TableName()
		if err := tx.Exec("LOCK TABLE " + table + " IN ACCESS EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		prefix, _, ok := strings.Cut(receiptTableV20, "CONSTRAINT control_receipt_producer")
		if !ok {
			return errors.New("unexpected receipt DDL")
		}
		final := prefix + abortProducerV20 + ")"
		match, err := journalMatches(tx, table, final, receiptDecisionV20)
		if err != nil || match {
			return err
		}
		match, err = journalMatches(tx, table, receiptTableV20, receiptDecisionV20)
		if err != nil {
			return err
		}
		if !match {
			return errors.New("unexpected control receipt predecessor")
		}
		if err := tx.Exec("ALTER TABLE " + table + " DROP CONSTRAINT control_receipt_producer, ADD " + abortProducerV20).Error; err != nil {
			return err
		}
		return verifyJournalTable(tx, table, final, receiptDecisionV20)
	})
}
