// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"reflect"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type AlarmOwnerMode string

const (
	AlarmOwnerMine   AlarmOwnerMode = "MINE"
	AlarmOwnerMember AlarmOwnerMode = "MEMBER"
	AlarmOwnerNobody AlarmOwnerMode = "NOBODY"
)

// AlarmOwnerFilter is absent on ordinary searches. Mine and Member both
// carry the caller-resolved tenant membership, even when the IDs coincide.
type AlarmOwnerFilter struct {
	Mode         AlarmOwnerMode
	MembershipID int64
}

func (f AlarmOwnerFilter) validate(ctx context.Context) error {
	if core.IsSystemContext(ctx) {
		return core.ErrNoTenant
	}
	switch f.Mode {
	case AlarmOwnerMine, AlarmOwnerMember:
		if f.MembershipID > 0 {
			return nil
		}
	case AlarmOwnerNobody:
		if f.MembershipID == 0 {
			return nil
		}
	}
	return integrity.NewRefusal(integrity.ClassInvalid, "invalid alarm owner filter")
}

func (f AlarmOwnerFilter) apply(db *gorm.DB) *gorm.DB {
	// A NULL latest target covers both release and no changes. Require a
	// current cycle first so a missing backfill cannot look like a release.
	q := withAlarmAssignment(db).Where("alarms.state = ?", AlarmStateActive).
		Where("o.current_cycle_id IS NOT NULL")
	if f.Mode == AlarmOwnerNobody {
		return q.Where("c.new_membership_id IS NULL")
	}
	return q.Where("c.new_membership_id = ?", f.MembershipID)
}

// Read through the retained cycle so its own anchor and position rules
// run even when the current alarm was raised for a different customer.
type assignmentCycle struct {
	rdb.TenantScoped
	ScopeAnchors    rdb.Anchors `gorm:"type:text[]"`
	PositionDerived *bool
}

var assignmentCycleType = reflect.TypeOf(assignmentCycle{})

func (assignmentCycle) TableName() string { return "alarm_cycles" }

func (assignmentCycle) ScopedBy() rdb.ScopeRule {
	return rdb.AnchorColumn("scope_anchors")
}

func (assignmentCycle) DefaultOrder() string {
	return "c.changed_at DESC, c.cycle_id DESC, c.revision DESC"
}

type assignmentKey struct {
	ChangedAt time.Time
	CycleID   string
	Revision  int64
}

type AlarmAssignmentHistoryPage struct {
	Results   []AlarmAssignmentChange
	EndCursor *string
	HasMore   bool
}

// visibleAlarmCycles binds retained history to the visible live alarm by row
// identity, even after token reuse. Use with assignmentCycle so both rows
// independently pass the caller's scope and position checks.
func (api *Api) visibleAlarmCycles(ctx context.Context, token string) func(*gorm.DB) *gorm.DB {
	visible := api.RDB.DB(ctx).Model(&Alarm{}).Select("alarms.id").Where("alarms.token = ?", token)
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("alarm_cycles.alarm_token = ? AND alarm_cycles.alarm_id IN (?)", token, visible)
	}
}

// AlarmAssignmentHistory returns newest changes first across retained cycles.
// Check the current alarm and the cycle in the same statement on every page.
func (api *Api) AlarmAssignmentHistory(ctx context.Context, token, after string, first int32) (*AlarmAssignmentHistoryPage, error) {
	if core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	if first <= 0 || first > 50 {
		first = 50
	}
	visible := api.visibleAlarmCycles(ctx, token)
	filter := func(db *gorm.DB) *gorm.DB {
		changes := clause.Table{Name: db.NamingStrategy.TableName("AlarmAssignmentChange")}
		return visible(db).Select("c.*").
			Joins("JOIN ? AS c ON c.tenant_id = alarm_cycles.tenant_id AND c.cycle_id = alarm_cycles.cycle_id", changes)
	}
	rows, pag, end, err := rdb.FindKeysetPage(ctx, api.RDB, &assignmentCycle{}, filter, rdb.KeysetPage{
		Feed: "alarm-assignment-history", Filters: token, After: after, PageSize: first,
	}, func(row AlarmAssignmentChange) assignmentKey {
		return assignmentKey{row.ChangedAt.UTC(), row.CycleID, row.Revision}
	}, func(db *gorm.DB, key assignmentKey) *gorm.DB {
		return db.Where("(c.changed_at, c.cycle_id, c.revision) < (?, ?, ?)", key.ChangedAt, key.CycleID, key.Revision)
	})
	if err != nil {
		return nil, err
	}
	return &AlarmAssignmentHistoryPage{Results: rows, EndCursor: end, HasMore: *pag.HasMore}, nil
}
