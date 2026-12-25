// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlPolicyV20())

type controlPolicyRevisionV20Snapshot struct {
	TenantID                 string
	Revision                 int64
	Requested, Actor, Reason string
	CreatedAt                time.Time
}

func (controlPolicyRevisionV20Snapshot) TableName() string {
	return "iam_control_admission_policy_revisions"
}

const policyModeV20 = `(tenant_id = '' AND requested = 'SHADOW')
	OR (tenant_id <> '' AND requested IN ('INHERIT','SHADOW','ENFORCE'))`

const policyTableV20 = `CREATE TABLE iam_control_admission_policy_revisions (
	tenant_id varchar(128) NOT NULL,
	revision bigint NOT NULL CHECK (revision > 0),
	requested varchar(16) NOT NULL,
	actor varchar(256) NOT NULL,
	reason varchar(1024) NOT NULL,
	created_at timestamptz NOT NULL,
	PRIMARY KEY (tenant_id, revision),
	CONSTRAINT iam_control_admission_policy_revisions_requested_check CHECK (`

// Only the storage vocabulary changes. The generic policy writer still
// accepts SHADOW at the instance and INHERIT or SHADOW at the tenant.
func NewControlPolicyV20() *gormigrate.Migration {
	const id = "20270405000103"
	table := controlPolicyRevisionV20Snapshot{}.TableName()
	fenced := journalMigrationV20(id, func(tx *gorm.DB) error {
		if err := tx.Exec("LOCK TABLE " + table + " IN ACCESS EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		if err := installPolicyV20(tx); err != nil {
			return err
		}
		return validatePolicyV20(tx)
	})
	return &gormigrate.Migration{ID: id, Rollback: fenced.Rollback, Migrate: func(db *gorm.DB) error {
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open || db.Dialector.Name() == "sqlite" {
			return fenced.Migrate(db)
		}
		if err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive,
			[]string{`"user-management".` + table}, func(tx *gorm.DB) error {
				if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`).Error; err != nil {
					return err
				}
				return installPolicyV20(tx)
			}); err != nil {
			return err
		}
		// NOT VALID already checks new writes. Release ACCESS EXCLUSIVE
		// before scanning history so v1.18 writers can keep appending.
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL search_path = "user-management", pg_catalog, pg_temp`).Error; err != nil {
				return err
			}
			// Bound only the wait for the table lock (SHARE UPDATE EXCLUSIVE), which sits
			// outside the shared budget. There is no statement timeout: the history scan
			// that follows must be allowed to finish. A timeout fails the migration
			// before any change, and a replay validates again.
			if err := tx.Exec(policyValidateLockTimeout).Error; err != nil {
				return err
			}
			return validatePolicyV20(tx)
		})
	}}
}

// policyValidateLockTimeout limits how long validation waits for its table lock.
const policyValidateLockTimeout = "SET LOCAL lock_timeout = '5s'"

const finalPolicyV20 = policyTableV20 + policyModeV20 + "))"

func installPolicyV20(tx *gorm.DB) error {
	table := controlPolicyRevisionV20Snapshot{}.TableName()
	match, err := journalMatches(tx, table, finalPolicyV20)
	if err != nil || match {
		return err
	}
	const predecessor = policyTableV20 + "requested IN ('INHERIT','SHADOW')))"
	const stage = `ALTER TABLE iam_control_admission_policy_revisions
		DROP CONSTRAINT iam_control_admission_policy_revisions_requested_check,
		ADD CONSTRAINT iam_control_admission_policy_revisions_requested_check CHECK (` + policyModeV20 + ") NOT VALID"
	match, err = journalMatches(tx, table, predecessor)
	if err != nil {
		return err
	}
	if match {
		return tx.Exec(stage).Error
	}
	// A crash between commits leaves exactly this unvalidated check.
	return verifyJournalTable(tx, table, predecessor, stage)
}

func validatePolicyV20(tx *gorm.DB) error {
	if err := tx.Exec(`ALTER TABLE iam_control_admission_policy_revisions
		VALIDATE CONSTRAINT iam_control_admission_policy_revisions_requested_check`).Error; err != nil {
		return err
	}
	return verifyJournalTable(tx, controlPolicyRevisionV20Snapshot{}.TableName(), finalPolicyV20)
}
