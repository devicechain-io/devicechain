// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlRequestsV20())

type controlRequestV20Snapshot struct {
	TenantID                                    string
	Incarnation                                 int64
	PlacementGroup                              int32
	PlacementEpoch, Epoch, Revision             int64
	RequestID, Target                           string
	ExpectedRevision, ExpectedEffectiveRevision int64
	RequestHash                                 []byte
	Actor, Reason, Phase                        string
	ProofRound                                  int64
	LeaseOwner                                  *string
	LeaseUntil                                  *time.Time
	LeaseGeneration                             int64
	CreatedAt, UpdatedAt                        time.Time
	FinishedAt                                  *time.Time
}

func (controlRequestV20Snapshot) TableName() string { return "iam_control_activation_requests" }

const requestTableV20 = `CREATE TABLE iam_control_activation_requests (
	tenant_id varchar(128) NOT NULL CHECK (tenant_id <> ''),
	incarnation bigint NOT NULL CHECK (incarnation > 0),
	placement_group integer NOT NULL CHECK (placement_group >= 0),
	placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
	epoch bigint NOT NULL CHECK (epoch > 0),
	revision bigint NOT NULL CHECK (revision > 0),
	request_id varchar(128) NOT NULL CHECK (length(btrim(request_id)) > 0),
	target varchar(16) NOT NULL CHECK (target IN ('SHADOW','ENFORCE')),
	expected_revision bigint NOT NULL CHECK (expected_revision >= 0),
	expected_effective_revision bigint NOT NULL CONSTRAINT control_request_expected CHECK (expected_effective_revision >= expected_revision),
	request_hash bytea NOT NULL CHECK (octet_length(request_hash) = 32),
	actor varchar(256) NOT NULL CHECK (length(btrim(actor)) > 0),
	reason varchar(1024) NOT NULL CHECK (length(btrim(reason)) > 0),
	phase varchar(16) NOT NULL CHECK (phase IN ('PREPARE','DRAIN','QUIESCE','COMMIT','ACK','RELEASE','COMPLETE','ABORTED')),
	proof_round bigint NOT NULL CHECK (proof_round > 0),
	lease_owner varchar(128) CHECK (length(btrim(lease_owner)) > 0),
	lease_until timestamptz CHECK (isfinite(lease_until)),
	lease_generation bigint NOT NULL CHECK (lease_generation >= 0),
	created_at timestamptz NOT NULL CHECK (isfinite(created_at)),
	updated_at timestamptz NOT NULL CHECK (isfinite(updated_at)),
	finished_at timestamptz CHECK (isfinite(finished_at)),
	PRIMARY KEY (tenant_id, incarnation, request_id),
	CONSTRAINT ux_control_request_epoch UNIQUE (tenant_id, epoch),
	CONSTRAINT ux_control_request_binding UNIQUE (tenant_id, incarnation, epoch, revision, request_id, target),
	CONSTRAINT control_request_revision CHECK (revision > expected_effective_revision),
	CONSTRAINT control_request_updated CHECK (updated_at >= created_at),
	CONSTRAINT control_request_lease CHECK ((lease_owner IS NULL) = (lease_until IS NULL)),
	CONSTRAINT control_request_terminal CHECK ((phase IN ('COMPLETE','ABORTED')) = (finished_at IS NOT NULL)),
	CONSTRAINT control_request_finished CHECK (finished_at >= created_at),
	CONSTRAINT control_request_unleased CHECK (finished_at IS NULL OR lease_owner IS NULL)
)`

const requestOpenV20 = `CREATE UNIQUE INDEX ux_control_request_open
	ON iam_control_activation_requests (tenant_id) WHERE finished_at IS NULL`

const requestResumeV20 = `CREATE INDEX ix_control_request_resume
	ON iam_control_activation_requests (lease_until NULLS FIRST, updated_at, tenant_id) WHERE finished_at IS NULL`

func NewControlRequestsV20() *gormigrate.Migration {
	return journalMigrationV20("20270401000101", func(tx *gorm.DB) error {
		return installJournalTable(tx, controlRequestV20Snapshot{}, requestTableV20, requestOpenV20, requestResumeV20)
	})
}
