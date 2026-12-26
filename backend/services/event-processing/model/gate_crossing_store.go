// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GateCrossing is one passage of a device through a gate. The row is a fact about the gate and the
// device, so its key names no rule: two rules that watch one gate, a redelivery and a replay all find
// the same instant and store one row.
type GateCrossing struct {
	Tenant      string    `gorm:"size:256;primaryKey;not null"`
	GateToken   string    `gorm:"size:256;primaryKey;not null"`
	CrossedAt   time.Time `gorm:"primaryKey;not null"`
	DeviceToken string    `gorm:"size:256;primaryKey;not null"`
	Direction   string    `gorm:"size:16;primaryKey;not null"` // forward or reverse
	// Side and Up are where in the opening the device passed: 0 is the centre, 1 the edge to the
	// right of the gate's heading or the top edge, -1 the other.
	Side float64 `gorm:"not null"`
	Up   float64 `gorm:"not null"`
	// Speed is metres per second through the gate.
	Speed float64 `gorm:"not null"`
	// GapMillis is the time between the two positions the passage lies between.
	GapMillis float64 `gorm:"not null"`
}

// AuditExempt: a detection the engine made, not a change somebody made.
func (GateCrossing) AuditExempt() bool { return true }

// DefaultOrder implements rdb.Sortable: newest first, along the key.
func (GateCrossing) DefaultOrder() string {
	return "gate_crossings.crossed_at DESC, gate_crossings.device_token DESC, gate_crossings.direction DESC"
}

// GateCrossingRetention is how long a passage is kept.
const GateCrossingRetention = 90 * 24 * time.Hour

// GateCrossingStore persists passages through gates.
type GateCrossingStore struct{ rdb *rdb.RdbManager }

// NewGateCrossingStore wraps the rdb manager.
func NewGateCrossingStore(r *rdb.RdbManager) *GateCrossingStore { return &GateCrossingStore{rdb: r} }

// Record stores a passage once, however often it is told of it.
func (s *GateCrossingStore) Record(ctx context.Context, c GateCrossing) error {
	return s.rdb.DB(dccore.WithTenant(ctx, c.Tenant)).Clauses(clause.OnConflict{DoNothing: true}).Create(&c).Error
}

// GateCrossingQuery asks for the passages through one gate in a span, both ends included.
type GateCrossingQuery struct {
	GateToken   string
	DeviceToken *string
	Start, End  time.Time
	PageSize    int32
	After       string
}

type crossingPageKey struct {
	CrossedAt   time.Time `json:"crossedAt"`
	DeviceToken string    `json:"deviceToken"`
	Direction   string    `json:"direction"`
}

// Passages returns one page of passages, newest first, whether another page follows, and the cursor of the
// last one.
func (s *GateCrossingStore) Passages(ctx context.Context, q GateCrossingQuery) ([]GateCrossing, bool, *string, error) {
	if q.GateToken == "" {
		return nil, false, nil, errors.New("crossings need a gate")
	}
	if q.End.Before(q.Start) {
		return nil, false, nil, errors.New("the end of the span is before its start")
	}
	rows, pag, next, err := rdb.FindKeysetPage(ctx, s.rdb, &GateCrossing{}, func(db *gorm.DB) *gorm.DB {
		db = db.Where("gate_token = ? AND crossed_at >= ? AND crossed_at <= ?", q.GateToken, q.Start.UTC(), q.End.UTC())
		if q.DeviceToken != nil {
			db = db.Where("device_token = ?", *q.DeviceToken)
		}
		return db
	}, rdb.KeysetPage{After: q.After, Feed: "gateCrossings", PageSize: q.PageSize, Filters: struct {
		Gate       string
		Device     *string
		Start, End time.Time
	}{q.GateToken, q.DeviceToken, q.Start.UTC(), q.End.UTC()}}, func(c GateCrossing) crossingPageKey {
		return crossingPageKey{c.CrossedAt.UTC(), c.DeviceToken, c.Direction}
	}, func(db *gorm.DB, key crossingPageKey) *gorm.DB {
		return db.Where("(crossed_at, device_token, direction) < (?, ?, ?)", key.CrossedAt, key.DeviceToken, key.Direction)
	})
	if err != nil {
		return nil, false, nil, err
	}
	return rows, pag.HasMore != nil && *pag.HasMore, next, nil
}

// SweepExpired removes passages older than GateCrossingRetention. Replicas may run it together.
func (s *GateCrossingStore) SweepExpired(ctx context.Context) error {
	before := time.Now().UTC().Add(-GateCrossingRetention)
	tenants, err := s.rdb.TenantsWithMatching(ctx, &GateCrossing{}, func(db *gorm.DB) *gorm.DB {
		return db.Where("crossed_at < ?", before)
	})
	if err != nil {
		return err
	}
	_, err = dccore.ForEachTenant(ctx, tenants, func(ctx context.Context, tenant string) error {
		return s.rdb.DB(ctx).Where("crossed_at < ?", before).Delete(&GateCrossing{}).Error
	})
	return err
}
