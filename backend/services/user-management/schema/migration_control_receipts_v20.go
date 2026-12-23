// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlReceiptsV20())

type controlReceiptParentV20Snapshot struct {
	TenantID                     string
	Incarnation, Epoch, Revision int64
	RequestID, Target            string
}

func (controlReceiptParentV20Snapshot) TableName() string { return "iam_control_activation_requests" }

type controlReceiptV20Snapshot struct {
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

func (controlReceiptV20Snapshot) TableName() string { return "iam_control_activation_receipts" }

const receiptTableV20 = `CREATE TABLE iam_control_activation_receipts (
	tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
	incarnation bigint NOT NULL CHECK (incarnation > 0),
	placement_group integer NOT NULL CHECK (placement_group >= 0),
	placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
	epoch bigint NOT NULL CHECK (epoch > 0),
	revision bigint NOT NULL CHECK (revision > 0),
	request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
	target varchar(16) NOT NULL CHECK (target IN ('SHADOW','ENFORCE')),
	proof_round bigint NOT NULL CHECK (proof_round > 0),
	owner varchar(32) NOT NULL CHECK (owner IN ('user-management','device-management','command-delivery','update-management')),
	subject varchar(128) NOT NULL CHECK (subject <> ''),
	kind varchar(32) NOT NULL,
	erasure_epoch bigint CHECK (erasure_epoch >= 0),
	census_hash bytea NOT NULL CHECK (octet_length(census_hash) = 32),
	evidence_hash bytea NOT NULL CHECK (octet_length(evidence_hash) = 32),
	evidence bytea NOT NULL CHECK (octet_length(evidence) BETWEEN 1 AND 65536),
	observed_at timestamptz NOT NULL CHECK (isfinite(observed_at)),
	created_at timestamptz NOT NULL CHECK (isfinite(created_at)),
	valid_until timestamptz CHECK (isfinite(valid_until) AND valid_until > observed_at),
	PRIMARY KEY (tenant_id, incarnation, epoch, proof_round, owner, kind, subject),
	CONSTRAINT control_receipt_request FOREIGN KEY (tenant_id, incarnation, epoch, revision, request_id, target)
		REFERENCES iam_control_activation_requests (tenant_id, incarnation, epoch, revision, request_id, target)
		ON DELETE CASCADE,
	CONSTRAINT control_receipt_erasure CHECK ((owner = 'user-management') = (erasure_epoch IS NULL)),
	CONSTRAINT control_receipt_subject CHECK ((kind IN ('ISSUER_IDLE','HANDOFFS_CLEAR')) = (subject <> 'store')),
	CONSTRAINT control_receipt_producer CHECK (
		(owner = 'user-management' AND kind IN ('CENSUS','RELEASE','ABORT')) OR
		(owner = 'device-management' AND kind IN ('STAGED','WRITERS_IDLE','ACK','RELEASED')) OR
		(owner = 'command-delivery' AND kind IN ('STAGED','WRITERS_IDLE','GRANTS_CLEAR','HANDOFFS_CLEAR','ACK','RELEASED')) OR
		(owner = 'update-management' AND kind IN ('STAGED','ISSUER_IDLE','GRANTS_CLEAR','RELEASED')))
)`

const receiptDecisionV20 = `CREATE UNIQUE INDEX ux_control_epoch_decision
	ON iam_control_activation_receipts (tenant_id, incarnation, epoch)
	WHERE owner = 'user-management' AND kind IN ('RELEASE','ABORT')`

func NewControlReceiptsV20() *gormigrate.Migration {
	parent := controlReceiptParentV20Snapshot{}.TableName()
	install := func(tx *gorm.DB) error {
		return installJournalTable(tx, controlReceiptV20Snapshot{}, receiptTableV20, receiptDecisionV20)
	}
	m := journalMigrationV20("20270405000102", func(tx *gorm.DB) error {
		if err := tx.Exec("LOCK TABLE " + parent + " IN SHARE ROW EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		return install(tx)
	})
	fenced := m.Migrate
	m.Migrate = func(db *gorm.DB) error {
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open || db.Dialector.Name() != "postgres" {
			return fenced(db)
		}
		// The preceding ID committed requests. On replay the old purge can
		// also reach receipts, in child-before-parent order. The catalog
		// check still takes ACCESS EXCLUSIVE on the child inside this attempt.
		const prefix = `"user-management".`
		child := prefix + controlReceiptV20Snapshot{}.TableName()
		var exists bool
		if err := db.Raw("SELECT pg_catalog.to_regclass(?) IS NOT NULL", child).Row().Scan(&exists); err != nil {
			return err
		}
		tables := []string{prefix + parent}
		if exists {
			tables = []string{child, prefix + parent}
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive, tables, func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp; SET LOCAL statement_timeout = '10s'`).Error; err != nil {
				return err
			}
			return install(tx)
		})
	}
	return m
}
