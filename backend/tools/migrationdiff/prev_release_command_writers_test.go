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

// Source commit: 5d456888e78693484358c72728a348f1f8299495 (v1.12.0).
// SNAPSHOT v1.12.0:backend/services/command-delivery/model/model.go Command. The embedded
// gorm.Model (gorm v1.31.2), rdb.TenantScoped, rdb.TokenReference and rdb.MetadataEntity are
// expanded by hand. Never replace this with a live service model or a live embedded base: the
// point is the insert a v1.12 pod sends, which records an origin_class and, when device
// management answered, the control-admission evidence pair.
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
	OriginClass          sql.NullString `gorm:"size:16"`
	ControlWouldRefuse   sql.NullString `gorm:"size:32"`
	ControlGeneration    sql.NullInt64
}

func (commandPrev) TableName() string { return "command-delivery.commands" }

// SNAPSHOT v1.12.0:backend/services/command-delivery/model/model_batch.go CommandBatch, expanded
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
	OriginClass    sql.NullString `gorm:"size:16"`
}

func (commandBatchPrev) TableName() string { return "command-delivery.command_batches" }

// insertPrevReleaseCommand sends the two inserts a v1.12 command-delivery pod sends for one
// command of a batch, against the schema as migrated today, and returns the row ids.
// These inserts follow model/api_batch.go insertBatchCommands and model/control_evidence.go
// stampControlEvidence. Nil evidence means both control-admission columns are NULL.
func insertPrevReleaseCommand(t *testing.T, tx *gorm.DB, tenant string, wouldRefuse *string, generation int64) (cmdID, batchID uint) {
	t.Helper()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	class := sql.NullString{String: "MANUAL", Valid: true}
	batch := &commandBatchPrev{TenantId: tenant, Token: "prev-batch", Name: "reboot", TargetKind: "DEVICES",
		Resolved: 1, Accepted: 1, OriginClass: class}
	require.NoError(t, tx.Create(batch).Error)
	cmd := &commandPrev{TenantId: tenant, Token: "prev-cmd", DeviceToken: "dev-1", Name: "reboot",
		Status: "QUEUED", QueuedTime: now, BatchId: sql.NullInt64{Int64: int64(batch.ID), Valid: true},
		BatchToken: sql.NullString{String: batch.Token, Valid: true}, OriginClass: class}
	if wouldRefuse != nil {
		cmd.ControlWouldRefuse = sql.NullString{String: *wouldRefuse, Valid: true}
		cmd.ControlGeneration = sql.NullInt64{Int64: generation, Valid: true}
	}
	require.NoError(t, tx.Create(cmd).Error)
	return cmd.ID, batch.ID
}

// TestPrevReleaseCommandWritersRecordTheOriginClass: during a rolling upgrade a v1.12
// command-delivery pod keeps inserting commands and batches against the migrated schema. Its
// insert names origin_class (the class derived from the verified token), and the row must land
// with exactly that value on the command and on its batch.
func TestPrevReleaseCommandWritersRecordTheOriginClass(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	cmdID, batchID := insertPrevReleaseCommand(t, tx, "prev-release-command-writer", nil, 0)

	for table, id := range map[string]uint{"commands": cmdID, "command_batches": batchID} {
		var class sql.NullString
		require.NoError(t, tx.Raw(`SELECT origin_class FROM "command-delivery".`+table+` WHERE id = ?`, id).
			Row().Scan(&class))
		require.Truef(t, class.Valid && class.String == "MANUAL", "%s: a v1.12 insert recorded origin_class %v", table, class)
	}
}

// TestPrevReleaseCommandWritersWriteTheControlEvidencePair: the v1.12 insert writes
// control_would_refuse and control_generation together, once, or leaves both NULL when the evidence
// could not be read. Both shapes must still succeed against today's schema and land unchanged: NULL
// is "no evidence", the empty string is never a stored value, and the columns exist on commands only.
func TestPrevReleaseCommandWritersWriteTheControlEvidencePair(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	read := func(id uint) (wouldRefuse sql.NullString, generation sql.NullInt64) {
		require.NoError(t, tx.Raw(`SELECT control_would_refuse, control_generation FROM "command-delivery".commands WHERE id = ?`, id).
			Row().Scan(&wouldRefuse, &generation))
		return wouldRefuse, generation
	}

	cmdID, _ := insertPrevReleaseCommand(t, tx, "prev-release-control-evidence", nil, 0)
	wouldRefuse, generation := read(cmdID)
	require.Falsef(t, wouldRefuse.Valid, "an insert with no evidence recorded control_would_refuse %q", wouldRefuse.String)
	require.Falsef(t, generation.Valid, "an insert with no evidence recorded control_generation %d", generation.Int64)

	admitted := "ADMITTED"
	cmdID, _ = insertPrevReleaseCommand(t, tx, "prev-release-control-evidence-set", &admitted, 17)
	wouldRefuse, generation = read(cmdID)
	require.True(t, wouldRefuse.Valid && wouldRefuse.String == "ADMITTED")
	require.True(t, generation.Valid && generation.Int64 == 17)

	var elsewhere int64
	require.NoError(t, tx.Raw(`SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'command-delivery' AND column_name IN ('control_would_refuse', 'control_generation')
		  AND table_name <> 'commands'`).Row().Scan(&elsewhere))
	require.Zero(t, elsewhere)
}
