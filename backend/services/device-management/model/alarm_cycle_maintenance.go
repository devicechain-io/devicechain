// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const (
	alarmCycleBatch        = 128
	alarmCycleBatchTimeout = 3 * time.Second
)

type alarmCycleOwner struct{ rdb.TenantScoped }

// MaintainAlarmCycles gives each queue its own per-tenant budget. Include
// owners even when deletion removed a tenant's last operational alarm.
func (api *Api) MaintainAlarmCycles(ctx context.Context, days int) error {
	if days < 1 || days > config.MaxAlarmCycleRetentionDays {
		return fmt.Errorf("invalid alarm cycle retention: %d days", days)
	}
	tenants, err := api.RDB.TenantsWith(ctx, &Alarm{})
	if err != nil {
		return err
	}
	owners, err := api.RDB.TenantsWith(ctx, &alarmCycleOwner{})
	if err != nil {
		return err
	}
	tenants = append(tenants, owners...)
	slices.Sort(tenants)
	now, err := rdb.WallNow(api.RDB.DB(ctx), time.Now)
	if err != nil {
		return err
	}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	_, err = core.ForEachTenant(ctx, slices.Compact(tenants), func(tctx context.Context, _ string) error {
		drain := func(queue string, batches int, run func(context.Context, int) (int64, error)) error {
			for range batches {
				n, err := run(tctx, alarmCycleBatch)
				if errors.Is(err, rdb.ErrTenantPurged) {
					return nil
				}
				if err != nil || n < alarmCycleBatch {
					return err
				}
			}
			return fmt.Errorf("alarm cycle %s backlog: %d full batches", queue, batches)
		}
		return errors.Join(
			drain("backfill", 8, api.backfillAlarmCycles),
			drain("expiry", 64, func(ctx context.Context, limit int) (int64, error) { return api.expireAlarmCycles(ctx, cutoff, limit) }),
			drain("deleted alarms", 64, api.removeDetachedCycles),
		)
	})
	return err
}

// Raw statements bypass GORM's write callback. Check the area's erasure
// fence on the batch transaction itself, including delete-only work.
func (api *Api) alarmCycleBatchTx(ctx context.Context, run func(*gorm.DB, string) *gorm.DB) (int64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) {
		return 0, core.ErrNoTenant
	}
	ctx, cancel := context.WithTimeout(ctx, alarmCycleBatchTimeout)
	defer cancel()
	var n int64
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// Protect absence too. Plant and lift both write this table. Yield
		// to a waiting erasure rather than extending its wait across batches.
		if err := tx.Exec(`LOCK TABLE "device-management".purged_tenants IN SHARE MODE NOWAIT`).Error; err != nil {
			return err
		}
		if err := rdb.CheckTenantFence(ctx, tx, tenant); err != nil {
			return err
		}
		res := run(tx, tenant)
		n = res.RowsAffected
		return res.Error
	})
	return n, err
}

// Absence of an owner marks a pre-cutover alarm. Lock the alarm before
// creating its owner. A competing backfill can have committed after this
// snapshot, so the seed function also checks the insert won.
func (api *Api) backfillAlarmCycles(ctx context.Context, limit int) (int64, error) {
	return api.alarmCycleBatchTx(ctx, func(tx *gorm.DB, tenant string) *gorm.DB {
		return tx.Exec(`WITH batch AS MATERIALIZED (
        SELECT a AS alarm FROM "device-management".alarms a
        WHERE a.tenant_id = ? AND a.deleted_at IS NULL AND NOT EXISTS (
          SELECT FROM "device-management".alarm_cycle_owners o
          WHERE o.tenant_id = a.tenant_id AND o.alarm_id = a.id)
        ORDER BY a.id LIMIT ? FOR UPDATE OF a SKIP LOCKED
    )
    SELECT "device-management".seed_alarm_cycle(alarm, NULL) FROM batch`, tenant, limit)
	})
}

// Purge deletes milestones before cycles. For each candidate lock ALL its
// visible facts (including any ACK) before the parent row lock. Skip the
// entire cycle if purge or a peer already owns any of them. A concurrent
// new ACK takes KEY SHARE on the cycle, conflicting with FOR UPDATE.
// Lock the companion before the cycle too: deletion may clear its pointer.
// Materialize a bounded window before the locking predicate, even if
// PostgreSQL sorts. Look ahead one batch to step past a busy first key.
const deleteCycleBatch = `
    ), batch AS MATERIALIZED (
        SELECT c.cycle_id FROM candidates k JOIN "device-management".alarm_cycles c
          ON c.tenant_id=k.tenant_id AND c.cycle_id=k.cycle_id
        WHERE c.tenant_id = ?
        AND EXISTS (SELECT FROM "device-management".alarm_cycle_owners o
            WHERE o.tenant_id=c.tenant_id AND o.alarm_id=c.alarm_id
            FOR NO KEY UPDATE SKIP LOCKED)
        AND (SELECT count(*) FROM (
            SELECT 1 FROM "device-management".alarm_cycle_milestones f
            WHERE f.tenant_id=k.tenant_id AND f.cycle_id=k.cycle_id
            FOR UPDATE SKIP LOCKED
        ) locked) = (SELECT count(*) FROM "device-management".alarm_cycle_milestones f
            WHERE f.tenant_id=k.tenant_id AND f.cycle_id=k.cycle_id)
        LIMIT ? FOR UPDATE OF c SKIP LOCKED
    )
    DELETE FROM "device-management".alarm_cycles c USING batch
    WHERE c.tenant_id = ? AND c.cycle_id = batch.cycle_id`

// Only CLEAR qualifies a live owner's cycle. Deletion clears the pointer
// but keeps the owner so backfill and late ACK cannot recreate history.
func (api *Api) expireAlarmCycles(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	return api.alarmCycleBatchTx(ctx, func(tx *gorm.DB, tenant string) *gorm.DB {
		return tx.Exec(`WITH candidates AS MATERIALIZED (
        SELECT tenant_id,cycle_id FROM "device-management".alarm_cycle_milestones
        WHERE tenant_id = ? AND kind = 'CLEAR' AND occurred_at < ?
        ORDER BY occurred_at,cycle_id LIMIT ?
    `+deleteCycleBatch, tenant, cutoff, 2*limit, tenant, limit, tenant)
	})
}

func (api *Api) removeDetachedCycles(ctx context.Context, limit int) (int64, error) {
	return api.alarmCycleBatchTx(ctx, func(tx *gorm.DB, tenant string) *gorm.DB {
		cycles := tx.Exec(`WITH candidates AS MATERIALIZED (
        SELECT o.tenant_id, c.cycle_id FROM "device-management".alarm_cycle_owners o
        CROSS JOIN LATERAL (
            SELECT cycle_id FROM "device-management".alarm_cycles c
            WHERE c.tenant_id=o.tenant_id AND c.alarm_id=o.alarm_id
            ORDER BY cycle_id LIMIT ?
        ) c
        WHERE o.tenant_id = ? AND o.live_alarm_id IS NULL
        ORDER BY o.alarm_id LIMIT ?
    `+deleteCycleBatch, 2*limit, tenant, 2*limit, tenant, limit, tenant)
		if cycles.Error != nil {
			return cycles
		}
		owners := tx.Exec(`WITH empty AS MATERIALIZED (
        SELECT alarm_id FROM "device-management".alarm_cycle_owners o
        WHERE o.tenant_id = ? AND live_alarm_id IS NULL AND NOT EXISTS (
            SELECT 1 FROM "device-management".alarm_cycles c
            WHERE c.tenant_id=o.tenant_id AND c.alarm_id=o.alarm_id)
        ORDER BY alarm_id LIMIT ? FOR UPDATE SKIP LOCKED
    )
    DELETE FROM "device-management".alarm_cycle_owners o USING empty
    WHERE o.tenant_id = ? AND o.alarm_id = empty.alarm_id`, tenant, limit, tenant)
		owners.RowsAffected = max(cycles.RowsAffected, owners.RowsAffected)
		return owners
	})
}
