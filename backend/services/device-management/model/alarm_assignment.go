// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrAlarmHistoryPreparing    = errors.New("alarm cycle history is being prepared")
	ErrAlarmAssignmentMoved     = rdb.NewStaleWriteError("alarm assignment")
	ErrAlarmAssignmentUnchanged = integrity.NewRefusal(integrity.ClassInvalid, "the alarm assignment would be unchanged")
)

type alarmAssignmentChange struct {
	rdb.TenantScoped
	CycleID              string
	Revision             int64
	ActorMembershipID    int64
	PreviousMembershipID *int64
	NewMembershipID      *int64
	ChangedAt            time.Time
}

// AlarmAssignmentChange records a handoff or release in one retained cycle.
type AlarmAssignmentChange = alarmAssignmentChange

// AlarmAssignment is the latest change on a visible active alarm. An empty
// CycleID means pending backfill. Release retains its nonzero revision.
type AlarmAssignment struct {
	AlarmID      uint
	CycleID      string
	Revision     int64
	MembershipID *int64
}

// AlarmAssignmentsFor returns at most one row per visible active alarm.
// Read the owner pointer and latest revision in one statement. The scalar
// lookup walks the cycle's primary key backwards even on a long history.
func (api *Api) AlarmAssignmentsFor(ctx context.Context, ids []uint) (map[uint]AlarmAssignment, error) {
	if core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	return alarmAssignmentsFor(api.RDB.DB(ctx).Where("alarms.state = ?", AlarmStateActive), ids)
}

func withAlarmAssignment(db *gorm.DB) *gorm.DB {
	owners := clause.Table{Name: db.NamingStrategy.TableName("AlarmCycleOwner")}
	changes := clause.Table{Name: db.NamingStrategy.TableName("AlarmAssignmentChange")}
	return db.
		Joins("LEFT JOIN ? AS o ON o.tenant_id = alarms.tenant_id AND o.live_alarm_id = alarms.id AND o.alarm_id = alarms.id", owners).
		Joins(`LEFT JOIN ? AS c ON c.tenant_id = o.tenant_id AND c.cycle_id = o.current_cycle_id
			AND c.revision = (SELECT latest.revision FROM ? AS latest
				WHERE latest.tenant_id = o.tenant_id AND latest.cycle_id = o.current_cycle_id
				ORDER BY latest.revision DESC LIMIT 1)`, changes, changes)
}

func alarmAssignmentsFor(db *gorm.DB, ids []uint) (map[uint]AlarmAssignment, error) {
	q := withAlarmAssignment(db.Model(&Alarm{})).
		Select("alarms.id AS alarm_id, o.current_cycle_id AS cycle_id, COALESCE(c.revision, 0) AS revision, c.new_membership_id AS membership_id")
	var rows []AlarmAssignment
	if err := rdb.FindByKeys(q, &rows, "id", ids); err != nil {
		return nil, err
	}
	out := make(map[uint]AlarmAssignment, len(rows))
	for _, row := range rows {
		out[row.AlarmID] = row
	}
	return out, nil
}

// AlarmAssignmentRequest carries membership IDs already validated by the
// caller. A nil target releases, the actor takes, any other member receives.
type AlarmAssignmentRequest struct {
	Token              string
	CycleID            string
	ExpectedRevision   int64
	ActorMembershipID  int64
	TargetMembershipID *int64
	RequireNonPosition bool
}

// SetAlarmAssignment serializes with old writers on the alarm row. Read
// history AFTER the lock statement so a waiting taker sees the winner's
// commit even though neither writer updates the alarm.
func (api *Api) SetAlarmAssignment(ctx context.Context, req AlarmAssignmentRequest) (int64, error) {
	if core.IsSystemContext(ctx) {
		return 0, core.ErrNoTenant
	}
	matches, err := api.AlarmsByToken(ctx, []string{req.Token})
	if err != nil {
		return 0, err
	}
	if len(matches) == 0 {
		return 0, gorm.ErrRecordNotFound
	}
	id := matches[0].ID
	var revision int64
	db := api.RDB.DB(ctx)
	err = db.Transaction(func(tx *gorm.DB) error {
		a, err := rdb.LockPinned[Alarm](tx, id, "UPDATE")
		if err != nil {
			return err
		}
		if a.Token != req.Token {
			return gorm.ErrRecordNotFound
		}
		// The classification can change after directory validation within one cycle.
		if req.RequireNonPosition && (a.PositionDerived == nil || *a.PositionDerived) {
			return auth.ErrForbidden
		}
		if a.State != string(AlarmStateActive) {
			return ErrAlarmAssignmentMoved
		}
		rows, err := alarmAssignmentsFor(tx, []uint{id})
		if err != nil {
			return err
		}
		current, ok := rows[id]
		if !ok {
			return gorm.ErrRecordNotFound
		}
		if current.CycleID == "" {
			return ErrAlarmHistoryPreparing
		}
		if current.CycleID != req.CycleID || current.Revision != req.ExpectedRevision {
			return ErrAlarmAssignmentMoved
		}
		prev, next := current.MembershipID, req.TargetMembershipID
		if (prev == nil && next == nil) || (prev != nil && next != nil && *prev == *next) {
			return ErrAlarmAssignmentUnchanged
		}
		if next != nil && *next == req.ActorMembershipID && prev != nil {
			return ErrAlarmAssignmentMoved
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		revision = current.Revision + 1
		return tx.Create(&alarmAssignmentChange{
			TenantScoped:         a.TenantScoped,
			CycleID:              current.CycleID,
			Revision:             revision,
			ActorMembershipID:    req.ActorMembershipID,
			PreviousMembershipID: prev,
			NewMembershipID:      next,
			ChangedAt:            now,
		}).Error
	}, readCommittedTx(db)...)
	if err != nil {
		return 0, err
	}
	return revision, nil
}
