// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Source commit: 765280c9598defe22643b22baabbb1182ba43f17 (v1.17.0).
// SNAPSHOT v1.17.0:backend/services/command-delivery/model/model.go Command. The embedded
// gorm.Model (gorm v1.31.2), and TenantScoped, TokenReference and MetadataEntity from
// v1.17.0:backend/core/rdb/model.go, are expanded by hand. Never replace this with a live service model or a live embedded base: the
// insert records the origin class and control effect, with a nullable admission evidence pair.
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
	ControlWriter        sql.NullString
	ControlKind          sql.NullString
	ControlWouldRefuse   sql.NullString `gorm:"size:32"`
	ControlGeneration    sql.NullInt64
}

func (commandPrev) TableName() string { return "command-delivery.commands" }

// SNAPSHOT v1.17.0:backend/services/command-delivery/model/model_batch.go CommandBatch, expanded
// the same way.
type commandBatchPrev struct {
	ID                    uint `gorm:"primarykey"`
	CreatedAt             time.Time
	UpdatedAt             time.Time
	DeletedAt             gorm.DeletedAt `gorm:"index"`
	TenantId              string         `gorm:"index;not null;size:128"`
	Token                 string         `gorm:"index;not null;size:128"`
	Metadata              *datatypes.JSON
	Name                  string
	Payload               *datatypes.JSON
	TargetKind            string
	GroupToken            sql.NullString
	GroupVersion          sql.NullInt32
	AllowPartial          bool
	Resolved              int
	Accepted              int
	Waiting               sql.NullInt32
	Refusals              *datatypes.JSON
	RefusalCounts         *datatypes.JSON
	CancelledAt           sql.NullTime
	CancelledCount        sql.NullInt32
	RetryOf               sql.NullString
	OriginClass           sql.NullString  `gorm:"size:16"`
	ControlFiringEvidence *datatypes.JSON `gorm:"->:false;<-:create" json:"-"`
}

func (commandBatchPrev) TableName() string { return "command-delivery.command_batches" }

// v1.17.0:backend/services/command-delivery/model/api_batch.go decideCommandBatch,
// insertBatchCommands, batchControlEffect and batchCommandToken. The batch insert has a
// do-nothing conflict arm. The commands are created in chunks with a shared timestamp.
// v1.17.0:backend/services/command-delivery/model/control_evidence.go stampControlEvidence
// supplies a paired admission verdict and generation when available. v1.17's admitEnqueue and
// the receipt's Activation need control.Enforced, which that release builds as false, so its
// pods insert the same rows and the same receipt bytes as before.
func insertPrevReleaseCommand(t *testing.T, tx *gorm.DB, tenant, writer string, campaign bool, wouldRefuse *string, generation int64) (cmdID, batchID uint) {
	t.Helper()
	return insertPrevReleaseCommandPaused(t, tx, tenant, writer, campaign, wouldRefuse, generation, nil)
}

func insertPrevReleaseCommandPaused(t *testing.T, tx *gorm.DB, tenant, writer string, campaign bool, wouldRefuse *string, generation int64, afterBatch func()) (cmdID, batchID uint) {
	t.Helper()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	class := sql.NullString{String: "MANUAL", Valid: true}
	batch := &commandBatchPrev{TenantId: tenant, Token: "prev-batch", Name: "reboot", TargetKind: "DEVICES",
		Resolved: 1, Accepted: 1, OriginClass: class}
	if campaign {
		batch.OriginClass.String = "SCHEDULE"
		// v1.17.0:backend/services/command-delivery/model/control_journal.go campaignEvidence,
		// for a journal receipt captured without per-device decisions.
		receipt := datatypes.JSON(`{"Writer":"service:command-delivery","Captured":"2026-11-30T12:00:00Z","Devices":null}`)
		batch.ControlFiringEvidence = &receipt
	}
	res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(batch)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	if afterBatch != nil {
		afterBatch()
	}
	cmd := &commandPrev{TenantId: tenant, Token: fmt.Sprintf("dcb%d-%06d", batch.ID, 0), DeviceToken: "dev-1", Name: batch.Name,
		CreatedAt: now, UpdatedAt: now, Status: "QUEUED", QueuedTime: now, BatchId: sql.NullInt64{Int64: int64(batch.ID), Valid: true},
		BatchToken: sql.NullString{String: batch.Token, Valid: true}, OriginClass: batch.OriginClass,
		ControlWriter: sql.NullString{String: writer, Valid: writer != ""},
		ControlKind:   sql.NullString{String: "BULK", Valid: true}}
	if wouldRefuse != nil {
		cmd.ControlWouldRefuse = sql.NullString{String: *wouldRefuse, Valid: true}
		cmd.ControlGeneration = sql.NullInt64{Int64: generation, Valid: true}
	}
	require.NoError(t, tx.CreateInBatches([]*commandPrev{cmd}, 1).Error)
	return cmd.ID, batch.ID
}

// TestPrevReleaseCommandWritersRecordTheOriginClass: during a rolling upgrade a v1.17
// command-delivery pod keeps inserting commands and batches against the migrated schema. Its
// insert names origin_class (the class derived from the verified token), and the row must land
// with exactly that value on the command and on its batch.
func TestPrevReleaseCommandWritersRecordTheOriginClass(t *testing.T) {
	db := prevReleaseConn(t)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	cmdID, batchID := insertPrevReleaseCommand(t, tx, "prev-release-command-writer", "principal:alice", false, nil, 0)

	for table, id := range map[string]uint{"commands": cmdID, "command_batches": batchID} {
		var class sql.NullString
		require.NoError(t, tx.Raw(`SELECT origin_class FROM "command-delivery".`+table+` WHERE id = ?`, id).
			Row().Scan(&class))
		require.Truef(t, class.Valid && class.String == "MANUAL", "%s: a v1.17 insert recorded origin_class %v", table, class)
	}
}

// TestPrevReleaseCommandWritersWriteTheControlEvidencePair: the v1.17 insert writes
// control_would_refuse and control_generation together, once, or leaves both NULL when the evidence
// could not be read. Both shapes must still succeed against today's schema and land unchanged: NULL
// means evidence was unavailable. A valid zero generation is recorded by the never-held fast path.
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

	cmdID, _ := insertPrevReleaseCommand(t, tx, "prev-release-control-evidence", "", false, nil, 0)
	wouldRefuse, generation := read(cmdID)
	require.Falsef(t, wouldRefuse.Valid, "an insert with no evidence recorded control_would_refuse %q", wouldRefuse.String)
	require.Falsef(t, generation.Valid, "an insert with no evidence recorded control_generation %d", generation.Int64)

	admitted := "ADMITTED"
	cmdID, _ = insertPrevReleaseCommand(t, tx, "prev-release-control-evidence-set", "principal:alice", false, &admitted, 17)
	wouldRefuse, generation = read(cmdID)
	require.True(t, wouldRefuse.Valid && wouldRefuse.String == "ADMITTED")
	require.True(t, generation.Valid && generation.Int64 == 17)

	cmdID, _ = insertPrevReleaseCommand(t, tx, "prev-release-control-evidence-cached", "principal:alice", false, &admitted, 0)
	wouldRefuse, generation = read(cmdID)
	require.Equal(t, sql.NullString{String: "ADMITTED", Valid: true}, wouldRefuse)
	require.Equal(t, sql.NullInt64{Int64: 0, Valid: true}, generation)

	var elsewhere int64
	require.NoError(t, tx.Raw(`SELECT count(*) FROM information_schema.columns
		WHERE table_schema = 'command-delivery' AND column_name IN ('control_would_refuse', 'control_generation')
		  AND table_name <> 'commands'`).Row().Scan(&elsewhere))
	require.Zero(t, elsewhere)
}

func TestPrevReleaseCommandWritersRecordEffectAndCampaignReceipt(t *testing.T) {
	tx := prevReleaseConn(t).Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()

	for _, tc := range []struct {
		tenant   string
		writer   string
		campaign bool
	}{
		{"prev-release-control-effect-manual", "principal:alice", false},
		{"prev-release-control-effect-no-writer", "", false},
		{"prev-release-control-effect-campaign", "service:command-delivery", true},
	} {
		cmdID, batchID := insertPrevReleaseCommand(t, tx, tc.tenant, tc.writer, tc.campaign, nil, 0)
		var kind, writer, class, receipt sql.NullString
		require.NoError(t, tx.Raw(`SELECT control_kind, control_writer, origin_class FROM "command-delivery".commands
			WHERE tenant_id = ? AND id = ?`, tc.tenant, cmdID).Row().Scan(&kind, &writer, &class))
		require.Equal(t, sql.NullString{String: "BULK", Valid: true}, kind)
		require.Equal(t, sql.NullString{String: tc.writer, Valid: tc.writer != ""}, writer)
		require.NoError(t, tx.Raw(`SELECT control_firing_evidence::text FROM "command-delivery".command_batches
			WHERE tenant_id = ? AND id = ?`, tc.tenant, batchID).Row().Scan(&receipt))
		if tc.campaign {
			require.Equal(t, sql.NullString{String: "SCHEDULE", Valid: true}, class)
			require.True(t, receipt.Valid)
			require.JSONEq(t, `{"Writer":"service:command-delivery","Captured":"2026-11-30T12:00:00Z","Devices":null}`, receipt.String)
		} else {
			require.Equal(t, sql.NullString{String: "MANUAL", Valid: true}, class)
			require.False(t, receipt.Valid)
		}
	}
}
