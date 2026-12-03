// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// Source commit: f4dd7015c0b657c06d1adc6afd2b1fbdea05432b (v1.10.0).
// SNAPSHOT v1.10.0:backend/services/command-delivery/model/model.go Command. The embedded
// gorm.Model (gorm v1.31.2), rdb.TenantScoped, rdb.TokenReference and rdb.MetadataEntity are
// expanded by hand. Never replace this with a live service model or a live embedded base: the
// point is the insert a v1.10 pod sends, which names no origin_class and neither control-evidence
// column.
type commandPrev struct {
	ID                   uint `gorm:"primarykey"`
	CreatedAt            time.Time
	UpdatedAt            time.Time
	DeletedAt            gorm.DeletedAt `gorm:"index"`
	TenantId             string         `gorm:"index;not null;size:128"`
	Token                string         `gorm:"index;not null;size:128"`
	Metadata             *datatypes.JSON
	DeviceToken          string
	DeviceIncarnation    sql.NullInt64
	Name                 string
	Payload              *datatypes.JSON
	Status               string
	QueuedTime           time.Time
	SentTime             sql.NullTime
	RespondedTime        sql.NullTime
	ExpiresAt            sql.NullTime
	ResponsePayload      *datatypes.JSON
	Error                sql.NullString
	Outcome              sql.NullString
	BatchId              sql.NullInt64
	BatchToken           sql.NullString
	DispatchNonce        sql.NullString
	DispatchFailures     int
	DispatchAfter        sql.NullTime
	DeliveredTime        sql.NullTime
	DeliveryEvidence     sql.NullString
	DeliveryMode         sql.NullString
	MaxAttempts          sql.NullInt32
	DeliveryAttempts     sql.NullInt32
	DispatchUntil        sql.NullTime
	WindowToken          sql.NullString
	ScopeAnchors         anchorsPrev    `gorm:"type:text[]"`
	ProposalToken        sql.NullString `gorm:"size:64"`
	CauseKind            sql.NullString `gorm:"size:16"`
	CauseRuleId          sql.NullString `gorm:"type:text"`
	CauseDetectionKind   sql.NullString `gorm:"size:64"`
	CauseDetectedAt      sql.NullString `gorm:"size:64"`
	CauseValue           sql.NullFloat64
	CauseAlarmKey        sql.NullString `gorm:"type:text"`
	CausePositionDerived sql.NullBool
}

func (commandPrev) TableName() string { return "command-delivery.commands" }

// SNAPSHOT v1.10.0:backend/services/command-delivery/model/model_batch.go CommandBatch, expanded
// the same way.
type commandBatchPrev struct {
	ID             uint `gorm:"primarykey"`
	CreatedAt      time.Time
	UpdatedAt      time.Time
	DeletedAt      gorm.DeletedAt `gorm:"index"`
	TenantId       string         `gorm:"index;not null;size:128"`
	Token          string         `gorm:"index;not null;size:128"`
	Metadata       *datatypes.JSON
	Name           string
	Payload        *datatypes.JSON
	TargetKind     string
	GroupToken     sql.NullString
	GroupVersion   sql.NullInt32
	AllowPartial   bool
	Resolved       int
	Accepted       int
	Waiting        sql.NullInt32
	Refusals       *datatypes.JSON
	RefusalCounts  *datatypes.JSON
	CancelledAt    sql.NullTime
	CancelledCount sql.NullInt32
	RetryOf        sql.NullString
}

func (commandBatchPrev) TableName() string { return "command-delivery.command_batches" }

// insertPrevReleaseCommand sends the two inserts a v1.10 command-delivery pod sends for one
// command of a batch, against the schema as migrated today, and returns the row ids.
func insertPrevReleaseCommand(t *testing.T, tx *gorm.DB, tenant string) (cmdID, batchID uint) {
	t.Helper()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	batch := &commandBatchPrev{TenantId: tenant, Token: "prev-batch", Name: "reboot", TargetKind: "DEVICES",
		Resolved: 1, Accepted: 1}
	require.NoError(t, tx.Create(batch).Error)
	cmd := &commandPrev{TenantId: tenant, Token: "prev-cmd", DeviceToken: "dev-1", Name: "reboot",
		Status: "QUEUED", QueuedTime: now, BatchId: sql.NullInt64{Int64: int64(batch.ID), Valid: true},
		BatchToken: sql.NullString{String: batch.Token, Valid: true}}
	require.NoError(t, tx.Create(cmd).Error)
	return cmd.ID, batch.ID
}

// TestPrevReleaseCommandWritersLeaveTheOriginClassUnrecorded: during a rolling upgrade a v1.10
// command-delivery pod keeps inserting commands and batches against the migrated schema. Its
// insert names no origin_class, so the row must land with NULL there, which the served field
// reports as "not recorded", never as a class nobody derived.
func TestPrevReleaseCommandWritersLeaveTheOriginClassUnrecorded(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	cmdID, batchID := insertPrevReleaseCommand(t, tx, "prev-release-command-writer")

	for table, id := range map[string]uint{"commands": cmdID, "command_batches": batchID} {
		var class sql.NullString
		require.NoError(t, tx.Raw(`SELECT origin_class FROM "command-delivery".`+table+` WHERE id = ?`, id).
			Row().Scan(&class))
		require.Falsef(t, class.Valid, "%s: a v1.10 insert recorded origin_class %q", table, class.String)
	}
}

// TestPrevReleaseCommandWritersLeaveTheControlEvidenceUnrecorded: the same v1.10 insert names
// neither control_would_refuse nor control_generation. It must still succeed, and the row must
// land with NULL in both: NULL is "no evidence", and a default in either column would record an
// answer no pod asked for. The empty string in particular is never a stored value.
func TestPrevReleaseCommandWritersLeaveTheControlEvidenceUnrecorded(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	cmdID, _ := insertPrevReleaseCommand(t, tx, "prev-release-control-evidence")

	var wouldRefuse sql.NullString
	var generation sql.NullInt64
	require.NoError(t, tx.Raw(`SELECT control_would_refuse, control_generation FROM "command-delivery".commands WHERE id = ?`, cmdID).
		Row().Scan(&wouldRefuse, &generation))
	require.Falsef(t, wouldRefuse.Valid, "a v1.10 insert recorded control_would_refuse %q", wouldRefuse.String)
	require.Falsef(t, generation.Valid, "a v1.10 insert recorded control_generation %d", generation.Int64)

	// The columns are on commands only: a batch and a campaign element carry no evidence of
	// their own, so nothing a v1.10 pod writes to them can be affected.
	var elsewhere int64
	require.NoError(t, tx.Raw(`SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'command-delivery' AND column_name IN ('control_would_refuse', 'control_generation')
		  AND table_name <> 'commands'`).Row().Scan(&elsewhere))
	require.Zero(t, elsewhere)
}
