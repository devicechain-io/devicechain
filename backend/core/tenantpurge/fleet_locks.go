// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package tenantpurge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// errFleetPlannerBusy rolls the whole sweep back, releasing every lock it took, before
// it has deleted anything.
var errFleetPlannerBusy = errors.New("a bulk change of this tenant is being planned")

// A planner transaction handles one bounded page, and the tenant fence refuses its next
// one, so a few seconds outlast it. After that the purge reports the store as not yet
// erased and the coordinator's next pass tries again. Variables for tests.
var (
	fleetFenceAttempts = 20
	fleetFenceRetry    = 250 * time.Millisecond
	// Each deadlock costs at least one deadlock_timeout to find, so these are fewer.
	sweepConflictAttempts = 5
)

// sweepRetrying runs one sweep transaction, again while a planner is in the way or while
// PostgreSQL aborts it for another transaction.
//
// The conflict is with a write that was admitted before the tenant was fenced and takes rows in
// another order than the sweep (a provisioning reset over two profiles, a token recovery behind
// a gateway). No such write can start once the fence stands, so each retry meets fewer of them.
// An aborted attempt left nothing behind: every lock, setting and delete of a sweep, its
// precondition included, is inside the one transaction, and attempt starts its counts anew.
func sweepRetrying(ctx context.Context, attempt func() error) error {
	for n, conflicts := 1, 0; ; n++ {
		err := attempt()
		switch {
		case errors.Is(err, errFleetPlannerBusy) && n < fleetFenceAttempts:
		case rdb.IsTransactionConflict(err) && conflicts+1 < sweepConflictAttempts && n < fleetFenceAttempts:
			conflicts++
			log.Warn().Err(err).Msg("A tenant purge was aborted for a concurrent write; nothing was deleted, trying again.")
		default:
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(fleetFenceRetry):
		}
	}
}

var (
	fleetHeaders = Table{Schema: "device-management", Name: "fleet_operations"}
	fleetLines   = Table{Schema: "device-management", Name: "fleet_operation_lines"}
)

func fleetSwept(idx map[Table]Entry, t Table) bool {
	e, ok := idx[t]
	return ok && e.Class == ClassDirect
}

// tryFleetPlannerFences takes the fence of every bulk change of the tenant that can still
// be planned, and returns their IDs.
//
// Planning is the one path that writes lines and accounting first and the header last:
// expiry deletes lines, sealing arms the generation, and both then update the header. A
// purge that held the header while it waited for those lines would deadlock with it. Every
// planner, in this release and the one before it, holds the operation's fence exclusively
// from its first statement, so the purge excludes it there.
//
// The planner is deliberately NOT changed to lock its header first. The previous release's
// purge deletes lines before headers and takes no fence, and would deadlock with that.
//
// The fences are only tried. Waiting for one while holding another, or any row, could
// itself close a cycle; a miss gives everything back instead. Only PLANNING and READY are
// fenced: the planner returns at once from any other state, and those two are bounded by
// the tenant's quota, so this cannot fill the server's lock table.
func tryFleetPlannerFences(tx *gorm.DB, idx map[Table]Entry, tenant string) ([]uint, error) {
	if tx.Dialector.Name() != "postgres" || !fleetSwept(idx, fleetHeaders) {
		return nil, nil
	}
	ids, err := fleetPlannable(tx, tenant)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		var held bool
		if err := tx.Raw("SELECT pg_try_advisory_xact_lock(?)", rdb.FleetOperationLockKey(tenant, id)).Scan(&held).Error; err != nil {
			return nil, fmt.Errorf("fencing bulk change %d for purge: %w", id, err)
		}
		if !held {
			return nil, errFleetPlannerBusy
		}
	}
	return ids, nil
}

func fleetPlannable(tx *gorm.DB, tenant string) ([]uint, error) {
	var ids []uint
	if err := tx.Raw("SELECT id FROM "+fleetHeaders.quoted()+
		" WHERE tenant_id = ? AND dispatch IN ('PLANNING', 'READY') ORDER BY id", tenant).Scan(&ids).Error; err != nil {
		return nil, fmt.Errorf("listing bulk changes to fence for purge: %w", err)
	}
	return ids, nil
}

// lockFleetRows locks the tenant's bulk change headers and then its lines, each in ID
// order, before anything is deleted.
//
// Control takes the header before lines and accounting (including event inserts).
// Settlement starts at the lines and never locks a header afterwards. The header delete
// itself must still follow the child tables.
func lockFleetRows(tx *gorm.DB, idx map[Table]Entry, tenant string, fenced []uint) error {
	if !fleetSwept(idx, fleetHeaders) {
		return nil
	}
	if err := tx.Exec("SELECT id FROM "+fleetHeaders.quoted()+" WHERE tenant_id = ? ORDER BY id FOR UPDATE", tenant).Error; err != nil {
		return fmt.Errorf("locking fleet operations for purge: %w", err)
	}
	if tx.Dialector.Name() == "postgres" {
		// A reservation that began before the tenant was fenced can commit between the
		// list and the header locks. Its planner is not excluded yet.
		ids, err := fleetPlannable(tx, tenant)
		if err != nil {
			return err
		}
		for _, id := range ids {
			if !slices.Contains(fenced, id) {
				return errFleetPlannerBusy
			}
		}
	}
	if !fleetSwept(idx, fleetLines) {
		return nil
	}
	// A DELETE can visit lines in heap order. Match the settlement page's ID order
	// before deleting any events or accounting rows. Count on the server so the line
	// IDs never cross the wire.
	if err := tx.Exec("SELECT count(*) FROM (SELECT id FROM "+fleetLines.quoted()+
		" WHERE tenant_id = ? ORDER BY id FOR UPDATE) AS locked", tenant).Error; err != nil {
		return fmt.Errorf("locking fleet lines for purge: %w", err)
	}
	return nil
}
