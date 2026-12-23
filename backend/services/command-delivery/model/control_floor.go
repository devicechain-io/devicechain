// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type commandControlFloor struct {
	TenantId       string    `gorm:"primaryKey;size:128"`
	PlacementEpoch uint64    `gorm:"primaryKey;autoIncrement:false"`
	Incarnation    int64     `gorm:"primaryKey;autoIncrement:false"`
	Presence       string    `gorm:"not null;size:8"`
	Generation     int64     `gorm:"not null"`
	CoverageEpoch  int64     `gorm:"not null"`
	SourceEpoch    int64     `gorm:"not null"`
	ObservedAt     time.Time `gorm:"not null"`
	SyncedAt       *time.Time
}

func (commandControlFloor) TableName() string { return "command_control_floors" }

func (f commandControlFloor) sameVersion(other commandControlFloor) bool {
	return f.Presence == other.Presence && f.Generation == other.Generation &&
		f.CoverageEpoch == other.CoverageEpoch && f.SourceEpoch == other.SourceEpoch
}

// supersededBy reports that stored is the same key and that floorConflict keeps it over f.
func (f commandControlFloor) supersededBy(stored commandControlFloor) bool {
	if stored.TenantId != f.TenantId || stored.PlacementEpoch != f.PlacementEpoch || stored.Incarnation != f.Incarnation {
		return false
	}
	return stored.ObservedAt.After(f.ObservedAt) || stored.SourceEpoch > f.SourceEpoch ||
		stored.SourceEpoch == f.SourceEpoch && (stored.Generation > f.Generation || stored.CoverageEpoch > f.CoverageEpoch)
}

type commandControlVerdict struct {
	TenantId       string    `gorm:"primaryKey;size:128"`
	PlacementEpoch uint64    `gorm:"primaryKey;autoIncrement:false"`
	Incarnation    int64     `gorm:"primaryKey;autoIncrement:false"`
	CommandId      uint      `gorm:"primaryKey;autoIncrement:false"`
	Token          string    `gorm:"not null;size:128"`
	CreatedAt      time.Time `gorm:"not null;autoCreateTime:false"`
	Status         string    `gorm:"not null;size:24"`
	DispatchNonce  sql.NullString
	Device         string        `gorm:"not null;size:128"`
	Point          string        `gorm:"not null;size:256"`
	Class          control.Class `gorm:"size:16"`
	Kind           control.Kind  `gorm:"size:16"`
	Writer         string
	Generation     int64            `gorm:"not null"`
	CoverageEpoch  int64            `gorm:"not null"`
	SourceEpoch    int64            `gorm:"not null"`
	ReadAt         time.Time        `gorm:"not null"`
	RefreshAfter   time.Time        `gorm:"not null;index:idx_command_control_verdicts_refresh"`
	Decision       control.Decision `gorm:"serializer:json;type:text;not null"`

	ActivationEpoch *int64
	PolicyRevision  *int64
}

func (commandControlVerdict) TableName() string { return "command_control_verdicts" }

type controlFloorReader interface {
	ReadControlFloor(context.Context) (control.ClaimFloor, error)
}

// A continuity-aware reader returns the local verification context for this
// exact read (WithContinuity). Only its values survive the read deadline.
type continuityFloorReader interface {
	ReadControlFloorWithContinuity(context.Context) (control.ClaimFloor, context.Context, error)
}

type floorObservation struct {
	fact     control.ClaimFloor
	evidence context.Context
}

func (api *Api) readControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	obs, err := api.readFloorObservation(ctx, nil)
	return obs.fact, err
}

func (api *Api) readFloorObservation(ctx context.Context, signed continuityFloorReader) (obs floorObservation, err error) {
	defer func() {
		if recover() != nil {
			obs, err = floorObservation{}, errEvidenceReaderPanic
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, api.evidenceCallTimeout())
	defer cancel()
	if signed != nil {
		obs.fact, obs.evidence, err = signed.ReadControlFloorWithContinuity(ctx)
		return obs, err
	}
	reader, ok := api.ControlEvidence.(controlFloorReader)
	if !ok {
		return obs, errors.New("claim floor reader is unavailable")
	}
	obs.fact, err = reader.ReadControlFloor(ctx)
	return obs, err
}

func floorAt(db *gorm.DB, key dispatchTenantEpoch) *gorm.DB {
	return db.Where("placement_epoch = ? AND incarnation = ?", key.pin, key.epoch)
}

// ObserveControlFloor applies a broker fact. Only corrective reads certify the
// source incarnation and advance synchronization time.
func (api *Api) ObserveControlFloor(ctx context.Context, fact control.ClaimFloor) error {
	return api.ingestControlFloor(ctx, fact, false)
}

// errFloorPlacement refuses a floor that names another placement than the tenant's.
var errFloorPlacement = fmt.Errorf("%w: the claim floor belongs to another placement", errControlDeferred)

// SettleControlFloor applies a broker fact and reports whether its delivery is finished. One
// for another placement is: no redelivery can make it apply, and the corrective pass reads
// the tenant's own floor. Under enforcement the fact names the logical generation, which
// can differ from this store's physical one, so only the signed route may judge it.
func (api *Api) SettleControlFloor(ctx context.Context, fact control.ClaimFloor) bool {
	place := api.RDB.EvidencePlacementOf(ctx)
	if place.Group != fact.Group || !api.checksControl() && place.Generation != fact.Placement {
		return true
	}
	err := api.ObserveControlFloor(ctx, fact)
	return err == nil || errors.Is(err, errFloorPlacement)
}

func (api *Api) ingestControlFloor(ctx context.Context, fact control.ClaimFloor, corrective bool) error {
	tenant, ok := core.TenantFromContext(ctx)
	placement := api.RDB.EvidencePlacementOf(ctx)
	if !ok || tenant != fact.Tenant || !fact.Valid() || fact.Group != placement.Group {
		return errors.New("claim floor observation does not match tenant placement")
	}
	db := api.ControlJournal.EvidenceDB(ctx, placement)
	if db == nil {
		return controljournal.ErrStoreUnavailable
	}
	incarnation, err := controljournal.EvidenceIncarnation(db, tenant, fact.ObservedAt)
	if err != nil {
		return err
	}
	key := dispatchEpoch(tenant, placement, incarnation)
	var row commandControlFloor
	// Upsert and its ordering predicate execute in the database. A delayed
	// writer cannot undo a higher version another replica has already seen.
	var res commandControlFloor
	err = api.ControlJournal.WithCapture(ctx, tenant, placement, func(tx *gorm.DB, survives func(time.Time, rdb.TenantIncarnation) bool) error {
		if !survives(fact.ObservedAt, incarnation) {
			return rdb.ErrTenantPurged
		}
		route, err := api.floorRoute(ctx, tx, key)
		if err != nil {
			return errControlDeferred
		}
		if !acceptsFloor(route, fact) {
			return errFloorPlacement
		}
		key.pin = route.Pin
		row = observedFloor(fact, key.epoch, corrective)
		row.PlacementEpoch = key.pin
		if res, err = persistControlFloor(tx, row, corrective); err != nil {
			return err
		}
		// The upsert may have waited for another writer past the evidence's deadline.
		if after, err := api.floorRoute(ctx, tx, key); err != nil || after.Pin != route.Pin || !acceptsFloor(after, fact) {
			return errControlDeferred
		}
		return nil
	})
	if err != nil {
		return err
	}
	current, err := controljournal.EvidenceIncarnation(db, tenant, fact.ObservedAt)
	if err != nil || current != incarnation || api.RDB.EvidencePlacementOf(ctx) != placement {
		return errors.New("claim floor observation raced tenant placement")
	}
	if res.TenantId != "" {
		api.dispatchFloor.publishHead(key, res)
	}
	return nil
}

// Keep the physical capture for the journal and cache invalidation.
// Only the SQL key uses the original signed generation.
func (api *Api) floorRoute(ctx context.Context, tx *gorm.DB, key dispatchTenantEpoch) (controljournal.EvidenceRoute, error) {
	now, err := api.floorRouteTime(tx)
	if err != nil {
		return controljournal.EvidenceRoute{}, err
	}
	if control.Enforced {
		return api.OwnerTransport.ObservationRoute(ctx, tx, controljournal.CommandDelivery, key.tenant, key.epoch, key.placement, now)
	}
	return api.floorRouteAt(ctx, key, now)
}

func (api *Api) floorRouteTime(tx *gorm.DB) (time.Time, error) {
	if !api.checksControl() {
		return time.Time{}, nil
	}
	return rdb.WallNow(tx, time.Now)
}

func (api *Api) floorRouteAt(ctx context.Context, key dispatchTenantEpoch, now time.Time) (controljournal.EvidenceRoute, error) {
	if !api.checksControl() {
		return controljournal.EvidenceRoute{Live: key.placement.Generation, Pin: key.placement.Generation}, nil
	}
	if control.Enforced {
		return controljournal.RequireFloorRoute(ctx, controljournal.CommandDelivery, key.tenant, key.epoch, key.placement, now)
	}
	return controljournal.FloorRoute(ctx, controljournal.CommandDelivery, key.tenant, key.epoch, key.placement, now)
}

func acceptsFloor(route controljournal.EvidenceRoute, f control.ClaimFloor) bool {
	return route.Live == f.Placement && (route.Floors == nil || f.Incarnation == route.Floors.Device)
}

func observedFloor(fact control.ClaimFloor, epoch int64, corrective bool) commandControlFloor {
	row := commandControlFloor{TenantId: fact.Tenant, PlacementEpoch: fact.Placement, Incarnation: epoch,
		Presence: fact.Presence, Generation: fact.Generation, CoverageEpoch: fact.CoverageEpoch,
		SourceEpoch: fact.Incarnation, ObservedAt: fact.ObservedAt}
	if corrective {
		at := fact.ObservedAt
		if now := time.Now(); at.After(now) {
			at = now
		}
		row.SyncedAt = &at
	}
	return row
}

func persistControlFloor(db *gorm.DB, row commandControlFloor, corrective bool) (commandControlFloor, error) {
	if err := db.Clauses(floorConflict(corrective)).Create(&row).Error; err != nil {
		return commandControlFloor{}, err
	}
	var stored commandControlFloor
	err := db.Where("tenant_id = ? AND placement_epoch = ? AND incarnation = ?", row.TenantId, row.PlacementEpoch, row.Incarnation).
		Take(&stored).Error
	return stored, err
}

func floorConflict(corrective bool) clause.OnConflict {
	table := commandControlFloor{}.TableName()
	assignments := clause.AssignmentColumns([]string{"presence", "generation", "coverage_epoch", "source_epoch", "observed_at"})
	withSync := clause.Assignment{Column: clause.Column{Name: "synced_at"}, Value: gorm.Expr("excluded.synced_at")}
	if corrective {
		assignments = append(assignments, withSync)
	}
	order := table + ".source_epoch = excluded.source_epoch AND " +
		table + ".generation <= excluded.generation AND " + table + ".coverage_epoch <= excluded.coverage_epoch"
	if corrective {
		order = "(" + order + " OR " + table + ".source_epoch < excluded.source_epoch)"
	}
	order = "(" + order + ") AND " + table + ".observed_at <= excluded.observed_at"
	// A fact may invalidate evidence before the first corrective pass. An
	// observation from a different source incarnation needs a primary read.
	return clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "placement_epoch"}, {Name: "incarnation"}},
		DoUpdates: assignments,
		Where:     clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: order}}},
	}
}
