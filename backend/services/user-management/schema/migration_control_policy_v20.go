// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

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
	return journalMigrationV20("20270401000103", func(tx *gorm.DB) error {
		table := controlPolicyRevisionV20Snapshot{}.TableName()
		if err := tx.Exec("LOCK TABLE " + table + " IN ACCESS EXCLUSIVE MODE").Error; err != nil {
			return err
		}
		final := policyTableV20 + policyModeV20 + "))"
		match, err := journalMatches(tx, table, final)
		if err != nil || match {
			return err
		}
		match, err = journalMatches(tx, table, policyTableV20+"requested IN ('INHERIT','SHADOW')))")
		if err != nil {
			return err
		}
		if !match {
			return errors.New("unexpected iam_control_admission_policy_revisions predecessor")
		}
		if err := tx.Exec(`ALTER TABLE iam_control_admission_policy_revisions
			DROP CONSTRAINT iam_control_admission_policy_revisions_requested_check,
			ADD CONSTRAINT iam_control_admission_policy_revisions_requested_check CHECK (` + policyModeV20 + ")").Error; err != nil {
			return err
		}
		return verifyJournalTable(tx, table, final)
	})
}
