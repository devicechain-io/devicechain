// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ReadControlFloor returns a positive observation of presence or absence on the
// current primary. This read shares the command evidence cap and timeout.
func (api *Api) ReadControlFloor(ctx context.Context) (control.ClaimFloor, error) {
	return api.readControlFloor(ctx, api.RDB.EvidencePlacementOf(ctx))
}

func (api *Api) readControlFloor(ctx context.Context, placement rdb.EvidencePlacement) (control.ClaimFloor, error) {
	return api.floorObservation(ctx, placement, false)
}

// controlWritePlacement checks the physical route and the live generation of
// the release. The activation's durable placement epoch can stay fixed while
// the live generation advances.
func (api *Api) controlWritePlacement(ctx context.Context, binding controljournal.ActivationBinding, placement rdb.EvidencePlacement, now time.Time) (uint64, error) {
	if binding.Target == control.ModeEnforce {
		if api.RDB.EvidencePlacementOf(ctx) != placement {
			return 0, errControlDeferred
		}
		if control.Enforced {
			bound, err := api.OwnerTransport.Released(ctx)
			if err != nil {
				return 0, err
			}
			return controljournal.RequirePlacement(bound, controljournal.DeviceManagement, binding, placement, now)
		}
	}
	return controljournal.CheckPlacement(ctx, controljournal.DeviceManagement, binding, placement, now, false)
}

func (api *Api) floorObservation(ctx context.Context, placement rdb.EvidencePlacement, readiness bool) (floor control.ClaimFloor, err error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || placement.Group < 0 {
		return floor, errors.New("claim floor requires a routed tenant")
	}
	floor.Tenant, floor.Group, floor.Placement = tenant, placement.Group, placement.Generation
	read := api.floorReader(ctx, placement, readiness, tenant, &floor, time.Time{})
	err = api.commandEvidence.withSlot(func() error { return api.controlReadOnPlacement(ctx, placement, read) })
	if err == nil && (api.RDB.EvidencePlacementOf(ctx) != placement || !floor.Valid()) {
		err = errors.New("claim floor placement or version is unavailable")
	}
	return floor, err
}

// floorReader reads the floor inside the caller's transaction. The command evidence read runs it
// in its own snapshot, so it serves the SAME floor commandControlFloor does. A non-zero at is the
// instant that snapshot already carries.
func (api *Api) floorReader(ctx context.Context, placement rdb.EvidencePlacement, readiness bool, tenant string, floor *control.ClaimFloor, at time.Time) func(*gorm.DB) error {
	return func(tx *gorm.DB) error {
		now := at
		if now.IsZero() {
			var err error
			if now, err = fleetDBNow(tx); err != nil {
				return err
			}
		}
		incarnation, err := controljournal.EvidenceIncarnation(tx, tenant, now)
		if err != nil {
			return err
		}
		if !incarnation.Epoch.IsZero() {
			floor.Incarnation = incarnation.Epoch.UnixMicro()
		}
		floor.ObservedAt = now
		var head ControlClaimHead
		result := tx.Limit(1).Find(&head)
		if result.Error != nil {
			return result.Error
		}
		floor.Presence = control.FloorAbsent
		if result.RowsAffected == 1 {
			floor.Presence = control.FloorPresent
			floor.Generation, floor.CoverageEpoch = head.Generation, head.CoverageEpoch
		}
		if attributeClaimsEnabled {
			var route controljournal.EvidenceRoute
			if readiness {
				route, err = controljournal.FloorRoute(ctx, controljournal.DeviceManagement, tenant, floor.Incarnation, placement, now)
			} else {
				now, err = fleetDBNow(tx)
				if err != nil {
					return err
				}
				route, err = api.OwnerTransport.ObservationRoute(ctx, tx, controljournal.DeviceManagement, tenant, floor.Incarnation, placement, now)
			}
			if err != nil {
				return err
			}
			floor.Placement = route.Live
		}
		return nil
	}
}

const controlFloorRelayPage = 64

// controlFloorRelayCursor is the last tenant that has had its turn in each store. It lives
// in memory: a restarted replica begins again, which costs at most one round.
type controlFloorRelayCursor struct {
	sync.Mutex
	after map[int]string
}

func (c *controlFloorRelayCursor) at(group int) string {
	c.Lock()
	defer c.Unlock()
	return c.after[group]
}

func (c *controlFloorRelayCursor) advance(group int, tenant string) {
	c.Lock()
	defer c.Unlock()
	if c.after == nil {
		c.after = make(map[int]string)
	}
	c.after[group] = tenant
}

// pendingControlFloors names at most one page of tenants with an unpublished head: those
// after the cursor first, then from the beginning. If only the second read fails, it still
// names the tenants of the first beside the error.
func pendingControlFloors(db *gorm.DB, after string) ([]string, error) {
	page := func(where string, limit int) (tenants []string, err error) {
		err = db.Model(&ControlClaimHead{}).
			Where("(published_generation < generation OR published_coverage_epoch < coverage_epoch)").
			Where(where, after).Order("tenant_id").Limit(limit).Pluck("tenant_id", &tenants).Error
		return tenants, err
	}
	tenants, err := page("tenant_id > ?", controlFloorRelayPage)
	if err != nil || after == "" || len(tenants) == controlFloorRelayPage {
		return tenants, err
	}
	wrapped, err := page("tenant_id <= ?", controlFloorRelayPage-len(tenants))
	if err != nil {
		return tenants, err
	}
	return append(tenants, wrapped...), nil
}

// RelayControlFloors publishes pending committed generations. Concurrent relays
// can publish the same generation. Acknowledging it cannot clear a later one.
//
// Each pass resumes after the last tenant that had its turn, whatever came of it. Tenants
// that stay pending therefore cannot keep a later one from its turn. A tenant that the
// pass deadline interrupts keeps its turn and is the first of a later pass. Only the first
// tenant of a pass has the whole deadline, so its turn is over even then.
func (api *Api) RelayControlFloors(ctx context.Context, publish func(context.Context, control.ClaimFloor) error) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var failed error
	first := true
	for group, base := range api.RDB.EvidenceStores() {
		store := base
		if base.Dialector.Name() == "postgres" {
			var err error
			store, err = api.commandEvidence.store(group, base)
			if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
		}
		var tenants []string
		err := api.commandEvidence.withSlot(func() (err error) {
			tenants, err = pendingControlFloors(store.WithContext(core.WithSystemContext(ctx)), api.controlFloorRelayCursor.at(group))
			return err
		})
		failed = errors.Join(failed, err)
		for _, tenant := range tenants {
			if ctx.Err() != nil {
				return errors.Join(failed, ctx.Err())
			}
			tenantCtx := core.WithTenant(ctx, tenant)
			// The physical store can stay at generation zero while the
			// published observation follows the tenant's live generation.
			placement := api.RDB.EvidencePlacementOf(tenantCtx)
			floor, err := api.readControlFloor(tenantCtx, placement)
			if err == nil && floor.Group == group && floor.Presence == control.FloorPresent {
				err = publish(tenantCtx, floor)
				if err == nil {
					err = api.commandEvidence.withSlot(func() error {
						return api.acknowledgeControlFloor(tenantCtx, store, placement, floor)
					})
				}
			}
			failed = errors.Join(failed, err)
			if err != nil && ctx.Err() != nil && !first {
				return failed
			}
			first = false
			api.controlFloorRelayCursor.advance(group, tenant)
		}
	}
	return failed
}

// errControlFloorMoved rolls back the acknowledgement of a floor whose route changed.
var errControlFloorMoved = errors.New("claim floor route moved before its acknowledgement")

// acknowledgeControlFloor records that a floor was published, unless anything it was
// published for has changed since.
//
// Locked until commit: the claim head, and the purge fence, so neither a new claim nor a
// purge can come between the checks and the commit.
//
// Only sampled: the clock, the routing table and the owner's endorsement. The last two live
// in this process, where no database lock holds them. They are read after the UPDATE, the
// last statement that can wait, so a change is missed only if it lands between that check
// and the commit. The head is then recorded as published for the previous route.
// Command-delivery recovers from that as it does from a lost message: its corrective pass
// reads each tenant's floor from here and never consults these two columns.
func (api *Api) acknowledgeControlFloor(ctx context.Context, db *gorm.DB, placement rdb.EvidencePlacement, floor control.ClaimFloor) error {
	if placement.Group != floor.Group || api.RDB.EvidencePlacementOf(ctx) != placement {
		return nil
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := controljournal.LockCaptureFence(tx); err != nil {
			return err
		}
		var head ControlClaimHead
		query := tx.Where("generation = ? AND coverage_epoch = ? AND (published_generation < generation OR published_coverage_epoch < coverage_epoch)",
			floor.Generation, floor.CoverageEpoch)
		if tx.Dialector.Name() == "postgres" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		res := query.Limit(1).Find(&head)
		if res.Error != nil || res.RowsAffected == 0 || head.TenantId != floor.Tenant {
			return res.Error
		}
		// A successor of a purged tenant can carry the same counters. The
		// observation time tells its head from the one that was published.
		incarnation, err := controljournal.EvidenceIncarnation(tx, floor.Tenant, floor.ObservedAt)
		if err != nil {
			return err
		}
		if (!incarnation.Epoch.IsZero() || floor.Incarnation != 0) && incarnation.Epoch.UnixMicro() != floor.Incarnation {
			return nil
		}
		if err := tx.Model(&head).Where("generation = ? AND coverage_epoch = ?", floor.Generation, floor.CoverageEpoch).
			UpdateColumns(map[string]any{"published_generation": floor.Generation, "published_coverage_epoch": floor.CoverageEpoch}).Error; err != nil {
			return err
		}
		live := placement.Generation
		if attributeClaimsEnabled {
			now, err := fleetDBNow(tx)
			if err != nil {
				return err
			}
			route, err := api.OwnerTransport.ObservationRoute(ctx, tx, controljournal.DeviceManagement, floor.Tenant, floor.Incarnation, placement, now)
			if err != nil {
				return err
			}
			live = route.Live
		}
		if live != floor.Placement || api.RDB.EvidencePlacementOf(ctx) != placement {
			return errControlFloorMoved
		}
		return nil
	})
	if errors.Is(err, errControlFloorMoved) {
		return nil
	}
	return err
}
