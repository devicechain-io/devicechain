// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package rolloutfence stores and reads instance-wide protocol floors.
package rolloutfence

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrBlocked    = errors.New("rollout fence: process evidence blocks the raise")
	ErrLowerFloor = errors.New("rollout fence: protocol floor cannot be lowered")
)

type floorRow struct {
	Instance string `gorm:"primaryKey"`
	Area     string `gorm:"primaryKey"`
	Level    int64
}

func (floorRow) TableName() string { return "rollout_protocol_floors" }

type advertisementRow struct {
	Instance    string `gorm:"primaryKey"`
	Area        string `gorm:"primaryKey"`
	PodUID      string `gorm:"primaryKey"`
	PodName     string
	Incarnation string `gorm:"primaryKey"`
	ImageDigest string
	Level       int64
	LastSeen    int64
}

func (advertisementRow) TableName() string { return "rollout_protocol_advertisements" }

// The existing ledger also retains inventory-only and drained incarnations.
// Only release-manifest digests can advertise.
const (
	inventoryOnlyDigest = ""
	drainedDigest       = "drained"
)

func (row advertisementRow) query(db *gorm.DB) *gorm.DB {
	return db.Model(&advertisementRow{}).
		Where("instance = ? AND area = ? AND pod_uid = ? AND incarnation = ?",
			row.Instance, row.Area, row.PodUID, row.Incarnation)
}

// Ledger is bound to one instance in the control database. All registrars and
// observers of that instance must use the same heartbeat lifetime.
type Ledger struct {
	db       *gorm.DB
	instance string
	lifetime time.Duration
}

func NewLedger(db *gorm.DB, instance string, lifetime time.Duration) (*Ledger, error) {
	if db == nil || instance == "" || lifetime < time.Millisecond {
		return nil, errors.New("rollout fence: control database, instance and positive heartbeat lifetime required")
	}
	return &Ledger{db: db, instance: instance, lifetime: lifetime}, nil
}

func databaseMillis(db *gorm.DB) (int64, error) {
	// Each dialect's statement is a literal so the raw-SQL guard can read that it touches no table.
	var now int64
	if db.Dialector.Name() == "sqlite" {
		err := db.Raw("SELECT CAST((julianday('now') - 2440587.5) * 86400000 AS integer)").Row().Scan(&now)
		return now, err
	}
	err := db.Raw("SELECT CAST(FLOOR(EXTRACT(EPOCH FROM clock_timestamp()) * 1000) AS bigint)").Row().Scan(&now)
	return now, err
}

// PostgreSQL serializes inventory records, heartbeats, and advancement per
// instance. The transaction releases the lock on commit or rollback.
func (l *Ledger) lock(tx *gorm.DB) error {
	if tx.Dialector.Name() == "sqlite" {
		return nil
	}
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "devicechain/rollout-fence/"+l.instance).Error
}

func validRequirements(required map[string]int64) bool {
	if len(required) == 0 {
		return false
	}
	for area, level := range required {
		if area == "" || level <= 0 {
			return false
		}
	}
	return true
}

func (l *Ledger) floors(db *gorm.DB, areas []string) (map[string]int64, error) {
	var rows []floorRow
	var err error
	if db.Dialector.Name() == "postgres" {
		err = db.Raw("SELECT area, level FROM dc_rollout_fence.read_floors(?)", l.instance).Scan(&rows).Error
	} else {
		err = db.Where("instance = ?", l.instance).Find(&rows).Error
	}
	if err != nil {
		return nil, fmt.Errorf("rollout fence: read committed floors: %w", err)
	}
	floors := make(map[string]int64, len(rows))
	for _, row := range rows {
		if len(areas) == 0 || slices.Contains(areas, row.Area) {
			floors[row.Area] = row.Level
		}
	}
	return floors, nil
}

// Raise prepares or resumes an epoch and commits all requested floors together
// after the guards acknowledge it. The caller holds the instance operation
// lease and supplies fresh process inventory for prepare and commit.
func (l *Ledger) Raise(ctx context.Context, required map[string]int64, observe Observe) error {
	required = maps.Clone(required)
	if !validRequirements(required) || observe == nil {
		return errors.New("rollout fence: named areas, positive levels and inventory required")
	}
	areas := slices.Sorted(maps.Keys(required))
	if l.db.Dialector.Name() == "postgres" {
		blockers, err := l.raisePostgres(ctx, required, areas, observe)
		return raiseOutcome(blockers, err)
	}
	// The SQLite evidence fixture exercises inventory and atomic floor writes.
	// The durable epoch and authenticated writer protocol run on PostgreSQL.
	var blockers []Blocker
	err := l.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := l.lock(tx); err != nil {
			return fmt.Errorf("rollout fence: lock instance: %w", err)
		}
		floors, err := l.floors(tx, areas)
		if err != nil {
			return err
		}
		removeCommitted(required, floors)
		if len(required) == 0 {
			return nil
		}
		areas = slices.Sorted(maps.Keys(required))
		blockers, err = l.blockers(ctx, tx, required, areas, observe, true)
		if err != nil {
			return err
		}
		if len(blockers) != 0 {
			// Commit the observation history before returning ErrBlocked.
			return nil
		}
		for _, area := range areas {
			if err := l.advance(tx, area, required[area]); err != nil {
				return fmt.Errorf("rollout fence: advance %s: %w", area, err)
			}
		}
		return nil
	})
	return raiseOutcome(blockers, err)
}

func raiseOutcome(blockers []Blocker, err error) error {
	if err != nil {
		return err
	}
	if len(blockers) != 0 {
		return &BlockedError{Blockers: blockers}
	}
	return nil
}

func (l *Ledger) advance(tx *gorm.DB, area string, level int64) error {
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "instance"}, {Name: "area"}},
		DoUpdates: clause.AssignmentColumns([]string{"level"}),
		Where:     clause.Where{Exprs: []clause.Expression{gorm.Expr("rollout_protocol_floors.level < excluded.level")}},
	}).Create(&floorRow{Instance: l.instance, Area: area, Level: level}).Error
}

// Activated reports whether the fence is installed in the instance database.
// dcctl install and upgrade create nothing there; the first raise installs the
// schema and its SECURITY DEFINER routines, so status reads nothing through them
// before then.
func (l *Ledger) Activated(ctx context.Context) (bool, error) {
	if l.db.Dialector.Name() != "postgres" {
		return true, nil
	}
	var routines int64
	err := l.db.WithContext(ctx).Raw(`SELECT count(*) FROM pg_catalog.pg_proc AS p
		JOIN pg_catalog.pg_namespace AS n ON n.oid = p.pronamespace
		WHERE n.nspname = 'dc_rollout_fence' AND p.prosecdef`).Row().Scan(&routines)
	return routines > 0, err
}
