// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// v116State is the notification_states row as a v1.16 pod maps it (`git show
// v1.16.0:backend/services/notification-management/model/model_state.go`): none of the
// severity ordering columns exist for it, so its writes leave them as they are.
type v116State struct {
	gorm.Model
	rdb.TenantScoped
	AlarmToken         string `gorm:"not null;size:128"`
	AlarmKey           string `gorm:"not null;size:256"`
	Severity           string `gorm:"size:16"`
	PositionDerived    *bool
	FirstNotifiedAt    sql.NullTime
	LastNotifiedAt     sql.NullTime
	NotifyCount        int
	AcknowledgedAt     sql.NullTime
	ClearedAt          sql.NullTime
	EscalationLevel    int
	LastEscalatedAt    sql.NullTime
	EscalationBaseAt   sql.NullTime `gorm:"column:escalation_base_at"`
	CycleRaisedAt      sql.NullTime
	ClearNotifiedAt    sql.NullTime
	ClearNotifiedCycle sql.NullTime
	PagedTargets       *datatypes.JSON
	PagedCycle         sql.NullTime
	OriginatorType     sql.NullString
	OriginatorId       sql.NullInt64
	DeviceToken        sql.NullString
	DeviceName         sql.NullString
	DeviceTypeToken    sql.NullString
	SourceAt           sql.NullTime
}

func (v116State) TableName() string { return "notification_states" }

// v116FirstPage is the insert v1.16's RecordPagedFrom makes when no row exists.
func v116FirstPage(t *testing.T, api *Api, ctx context.Context, token, severity string, raised, at time.Time) {
	t.Helper()
	require.NoError(t, api.RDB.DB(ctx).Create(&v116State{
		AlarmToken: token, AlarmKey: "k", Severity: severity,
		FirstNotifiedAt:  sql.NullTime{Time: at, Valid: true},
		LastNotifiedAt:   sql.NullTime{Time: at, Valid: true},
		EscalationBaseAt: sql.NullTime{Time: at, Valid: true},
		NotifyCount:      1,
		CycleRaisedAt:    cycleKey(raised),
	}).Error)
}

// v116TouchSeverity is v1.16's TouchSeverity, verbatim: severity alone, no cycle or clock.
func v116TouchSeverity(t *testing.T, api *Api, ctx context.Context, token, severity string) int64 {
	t.Helper()
	res := api.RDB.DB(ctx).Model(&v116State{}).Where("alarm_token = ?", token).Update("severity", severity)
	require.NoError(t, res.Error)
	return res.RowsAffected
}

// A row a v1.16 pod created has no severity clock. Its severity may be obsolete (a
// de-escalation that pod consumed before the row existed changed nothing), so it must be
// checked with the owner, and an ordered event merged into it later must not hide that.
func TestV116CreatedRowNeedsSeverityCheckUntilReconciled(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	require.Zero(t, v116TouchSeverity(t, api, ctx, "a", "MINOR"), "the v1.16 de-escalation finds no row")
	v116FirstPage(t, api, ctx, "a", "MAJOR", testCycle, testCycle.Add(time.Second))
	row := mustState(t, api, ctx, "a")
	require.True(t, row.NeedsSeverityCheck(), "a row with no severity clock escapes reconciliation")
	open, err := api.OpenNotificationStates(ctx)
	require.NoError(t, err)
	require.Len(t, open, 1, "the scheduler must see it")

	// The owner settles it directly...
	require.NoError(t, api.ReconcileSeverity(ctx, row, "MINOR", testCycle.Add(30*time.Second)))
	row = mustState(t, api, ctx, "a")
	require.False(t, row.NeedsSeverityCheck(), "a row no ordered writer has touched must be reconcilable")
	require.Equal(t, "MINOR", row.Severity)

	// ...and a second v1.16 row, touched by an ordered event first, is settled the same way.
	v116FirstPage(t, api, ctx, "b", "MAJOR", testCycle, testCycle.Add(time.Second))
	require.NoError(t, api.TouchSeverity(ctx, "b", "k", "WARNING", testCycle, testCycle.Add(2*time.Second)))
	row = mustState(t, api, ctx, "b")

	// An ordered event arriving afterwards gives the row a clock but cannot vouch for it.
	require.True(t, row.SeverityAt.Valid)
	require.True(t, row.NeedsSeverityCheck(), "the first ordered write must not certify a legacy row")

	require.NoError(t, api.ReconcileSeverity(ctx, row, "MINOR", testCycle.Add(time.Minute)))
	row = mustState(t, api, ctx, "b")
	require.False(t, row.NeedsSeverityCheck())
	require.Equal(t, "MINOR", row.Severity)
}

// Ordered CRITICAL at T1, a v1.16 pod writes MINOR (from T3) alone, then MAJOR from T2
// arrives late. T2 is newer than the ordered clock, so it is applied, but the v1.16 write
// may be newer still: the row must stay unverified until the owner answers.
func TestDelayedEventCannotEraseANewerLegacyWrite(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	t1 := testCycle.Add(time.Second)
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "CRITICAL", testCycle, t1))
	require.False(t, mustState(t, api, ctx, "a").NeedsSeverityCheck())
	require.EqualValues(t, 1, v116TouchSeverity(t, api, ctx, "a", "MINOR"))
	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "MAJOR", testCycle, t1.Add(time.Second)))
	row := mustState(t, api, ctx, "a")
	require.Equal(t, row.OrderedSeverity, row.Severity, "the columns agree again")
	require.True(t, row.NeedsSeverityCheck(), "the evidence of the v1.16 write must survive")
	// A page from an ordered writer must not erase it either.
	_, err := api.RecordPagedFrom(ctx, "a", "k", "MAJOR", testCycle, t1.Add(time.Minute), nil,
		AlarmSource{}, t1.Add(3*time.Second), t1.Add(time.Minute))
	require.NoError(t, err)
	require.True(t, mustState(t, api, ctx, "a").NeedsSeverityCheck())
}

// The owner read CRITICAL; MINOR occurred while its answer was in flight, so the
// reconciliation recorded CRITICAL after the MINOR event's time. The MINOR event must not
// be dropped as older than the answer: it is applied and sends the row back for a check.
func TestReconciliationCannotDiscardAChangeInFlightDuringTheLookup(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	t1 := testCycle.Add(time.Second)
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, t1))
	require.EqualValues(t, 1, v116TouchSeverity(t, api, ctx, "a", "CRITICAL"))
	read := mustState(t, api, ctx, "a")
	require.True(t, read.NeedsSeverityCheck())
	inFlight := t1.Add(10 * time.Second) // occurred after the owner read, before its answer arrived
	answered := inFlight.Add(time.Second)
	require.NoError(t, api.ReconcileSeverity(ctx, read, "CRITICAL", answered))
	require.False(t, mustState(t, api, ctx, "a").NeedsSeverityCheck())

	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "MINOR", testCycle, inFlight))
	row := mustState(t, api, ctx, "a")
	require.Equal(t, "MINOR", row.Severity, "a genuine change must not be discarded")
	require.True(t, row.NeedsSeverityCheck(), "it cannot be ordered against the answer, so ask again")

	require.NoError(t, api.ReconcileSeverity(ctx, row, "MINOR", answered.Add(time.Minute)))
	row = mustState(t, api, ctx, "a")
	require.False(t, row.NeedsSeverityCheck())
	// After the answer, events order normally again.
	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "WARNING", testCycle, answered.Add(2*time.Minute)))
	row = mustState(t, api, ctx, "a")
	require.Equal(t, "WARNING", row.Severity)
	require.False(t, row.NeedsSeverityCheck())
}

// A reconciliation computed from a snapshot that another writer has since changed must
// leave the row alone, even when the change touched none of the severity columns.
func TestStaleReconciliationLeavesTheRowUntouched(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, testCycle.Add(time.Second)))
	require.EqualValues(t, 1, v116TouchSeverity(t, api, ctx, "a", "MINOR"))
	stale := mustState(t, api, ctx, "a")
	require.True(t, stale.NeedsSeverityCheck())
	time.Sleep(2 * time.Millisecond) // a distinct updated_at
	require.NoError(t, api.RDB.DB(ctx).Model(&NotificationState{}).Where("alarm_token = ?", "a").
		Update("device_name", "pump").Error)
	require.NoError(t, api.ReconcileSeverity(ctx, stale, "CRITICAL", testCycle.Add(time.Minute)))
	row := mustState(t, api, ctx, "a")
	require.Equal(t, "MINOR", row.Severity)
	require.True(t, row.NeedsSeverityCheck())
	require.False(t, row.SeverityCheckedAt.Valid)
}

// A held page of an older event, recorded between the scheduler's read and its claim,
// restarts the escalation window without moving the tier or the severity. The claim must
// lose, or it pages again straight after that page.
func TestClaimLosesToAPageRecordedAfterTheRead(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	t1 := testCycle.Add(time.Second)
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "MAJOR", testCycle, t1))
	read := mustState(t, api, ctx, "a")
	paged := t1.Add(time.Hour)
	_, err := api.RecordPagedFrom(ctx, "a", "k", "MAJOR", testCycle, paged, nil, AlarmSource{}, testCycle, paged)
	require.NoError(t, err)
	after := mustState(t, api, ctx, "a")
	require.Equal(t, read.Severity, after.Severity)
	require.Equal(t, read.EscalationLevel, after.EscalationLevel)
	require.True(t, read.SeverityAt.Time.Equal(after.SeverityAt.Time))
	won, err := api.ClaimEscalation(ctx, read, paged.Add(time.Second))
	require.NoError(t, err)
	require.False(t, won)
	won, err = api.ClaimEscalation(ctx, after, paged.Add(time.Second))
	require.NoError(t, err)
	require.True(t, won)
}

func TestLegacyOverwriteBeforeFirstPageStaysUnverified(t *testing.T) {
	api, ctx := newTestApi(t), tenantCtx("A")
	require.NoError(t, api.TouchSeverity(ctx, "a", "k", "MAJOR", testCycle, testCycle))
	require.EqualValues(t, 1, v116TouchSeverity(t, api, ctx, "a", "MINOR"))
	require.NoError(t, api.RecordNotification(ctx, "a", "k", "CRITICAL", testCycle, testCycle.Add(time.Second)))
	row := mustState(t, api, ctx, "a")
	require.Equal(t, "CRITICAL", row.OrderedSeverity)
	require.True(t, row.SeverityUnverified, "the first page must preserve evidence of the legacy write")
}
