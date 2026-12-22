// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const attributeOrphanBatchSize = 1000

var deviceAttributeOrphansRemoved = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "device_attribute_orphans_removed_total",
	Help: "Orphaned device attribute and generation rows removed after previous-release device deletes.",
}, []string{"table"})

func init() {
	for _, table := range []string{"entity_attributes", "entity_attribute_generations"} {
		deviceAttributeOrphansRemoved.WithLabelValues(table)
	}
}

// CountOrphanedDeviceAttributes is the tenant-scoped readiness probe: device attribute rows
// (soft-deleted ones included, since they remain physical rows until this cleanup deletes them)
// and generation heads whose device no longer exists.
func (api *Api) CountOrphanedDeviceAttributes(ctx context.Context) (int64, error) {
	var total int64
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// The count is a diagnostic over rows that can be many: bound it rather than let one
		// request hold a scan open.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec("SET LOCAL statement_timeout = '5s'").Error; err != nil {
				return err
			}
		}
		var count int64
		for _, rows := range orphanAttributeHalves(tx) {
			var n int64
			if err := rows.Count(&n).Error; err != nil {
				return err
			}
			count += n
		}
		var heads int64
		if err := tx.Model(&AttributeGeneration{}).
			Where(clause.Expr{SQL: generationOwnerMissing}).
			Count(&heads).Error; err != nil {
			return err
		}
		total = count + heads
		return nil
	})
	return total, err
}

// orphanAttributeHalves is the tenant's device attribute rows whose device no longer exists, as two
// disjoint halves that together are every such physical row: the live rows, then the soft-deleted
// ones, which remain physical rows until the sweep deletes them. PostgreSQL
// uses the bytewise device discriminator of the two covering probe indexes.
// The digest's attribute join uses its ordinary, scope-and-key index paths.
func orphanAttributeHalves(tx *gorm.DB) [2]*gorm.DB {
	return [2]*gorm.DB{
		deviceAttributes(tx.Model(&EntityAttribute{})).Where(clause.Expr{SQL: attributeOwnerMissing}),
		deviceAttributes(tx.Unscoped().Model(&EntityAttribute{})).Where("deleted_at IS NOT NULL").Where(clause.Expr{SQL: attributeOwnerMissing}),
	}
}

// The owner checks: a row is an orphan when its tenant has no device (soft-deleted ones
// included) with its device id. They are anti-joins, not per-row lookups: a no-hit probe has to
// read every one of the asking tenant's rows, and a scalar subquery per row made that one index
// descent per attribute row (3.5 million descents for a tenant of 500,000 devices, several
// seconds), where an anti-join reads the tenant's attribute index and its device ids once each.
// The device side is correlated on the tenant as well as the id, so whichever join the planner
// picks reads only the asking tenant's devices, through ix_devices_tenant_owner_probe: a merge or
// hash anti-join reads its device ids once, a nested loop seeks one per row. Uncorrelated, a
// merge or hash anti-join reads every tenant's devices. Probe and delete share each predicate, so
// a row the probe reports is a row the sweep removes. Each is passed as a clause.Expr: an
// explicit SQL predicate, never a bare value gorm could read as an empty condition.
const (
	attributeOwnerMissing  = "NOT EXISTS (SELECT 1 FROM devices WHERE devices.tenant_id = entity_attributes.tenant_id AND devices.id = entity_attributes.entity_id)"
	generationOwnerMissing = "NOT EXISTS (SELECT 1 FROM devices WHERE devices.tenant_id = entity_attribute_generations.tenant_id AND devices.id = entity_attribute_generations.device_id)"
)

// deviceAttributes narrows to device attributes. On PostgreSQL the predicate is
// spelled exactly as the probe indexes' own, so it implies them.
func deviceAttributes(tx *gorm.DB) *gorm.DB {
	if tx.Dialector.Name() == "postgres" {
		return tx.Where(`entity_type COLLATE "C" = 'device'`)
	}
	return tx.Where("entity_type = 'device'")
}

// fleetOrphanProbeTimeout bounds the activation gate's probe. A variable only for a test.
var fleetOrphanProbeTimeout = "5s"

// HasOrphanedDeviceAttributes is the activation gate's question, which is whether ANY orphan
// remains, not how many: each table is asked for one orphan (firstOrphan), so a tenant that
// has one answers at the first it finds instead of counting the rest. It is bounded like the count,
// and an error (that bound included) is returned as an error, never as an answer: the caller must
// not read "could not tell" as "orphans remain" or as "none remain".
func (api *Api) HasOrphanedDeviceAttributes(ctx context.Context) (bool, error) {
	var found bool
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "postgres" {
			// set_config(..., true) is SET LOCAL with the value bound, so the statement is a literal.
			if err := tx.Exec("SELECT set_config('statement_timeout', ?, true)", fleetOrphanProbeTimeout).Error; err != nil {
				return err
			}
		}
		var err error
		found, err = hasOrphanedDeviceAttributesOn(tx)
		return err
	})
	return found, err
}

// hasOrphanedDeviceAttributesOn is HasOrphanedDeviceAttributes's probes on tx (the two attribute
// halves, then the generation heads), which bounds them. All are typed statements, so the tenant
// callback scopes each to tx's tenant; the intent seam's readiness answer runs them in its own
// bounded snapshot.
func hasOrphanedDeviceAttributesOn(tx *gorm.DB) (bool, error) {
	for _, rows := range orphanAttributeHalves(tx) {
		// entity_id is covered by the probe indexes. Selecting the attribute
		// primary key would require visiting the heap.
		found, err := firstOrphan(tx, rows, "entity_id")
		if err != nil || found {
			return found, err
		}
	}
	return firstOrphan(tx, tx.Model(&AttributeGeneration{}).Where(clause.Expr{SQL: generationOwnerMissing}), "id")
}

// firstOrphan answers whether rows (a typed, tenant-scoped orphan probe) holds any row, reading
// at most the first.
//
// On PostgreSQL the probe is planned for ALL of its rows and only then cut to the first: it is
// the body of a MATERIALIZED CTE, which the planner plans for every row (a CTE's plan never
// takes its reader's LIMIT), and whose reader stops at the first row the CTE yields. A plain
// LIMIT 1 is planned for the first row instead, and the planner expects an anti-join to keep a
// large share of its rows (half of them on the acceptance fixture), so it costs the first orphan
// as found almost at once. On that estimate a nested loop (one owner lookup per attribute row)
// and the merge or hash anti-join (the tenant's devices read once) differ by a fraction of a
// cost unit, and which one wins turns on the statistics sample and the host's planner settings.
// A tenant without orphans, the ordinary case, reads every row either way: on 500,000 devices
// the 3.5 million owner lookups took over 8 s against under 1 s for the merge, so the 5 s
// readiness budget was met or missed by the sample. Planned for all its rows, the per-row
// lookup costs what it costs and is not chosen.
//
// The typed statement is built first, dry, so the tenant callback scopes it exactly as it scopes
// the count and the sweep, and a statement it refuses (no tenant) is refused here.
func firstOrphan(tx *gorm.DB, rows *gorm.DB, column string) (bool, error) {
	var hits []uint
	if tx.Dialector.Name() != "postgres" {
		err := rows.Limit(1).Pluck(column, &hits).Error
		return len(hits) != 0, err
	}
	// Discard: a dry build is not a statement, and must not be logged or traced as one.
	probe := rows.Session(&gorm.Session{DryRun: true, Logger: logger.Discard}).Select(column).Find(&hits)
	if probe.Error != nil {
		return false, probe.Error
	}
	if probe.Statement.SQL.Len() == 0 {
		return false, errors.New("the orphan probe built no statement")
	}
	// The raw text names no table of its own: its one source is the CTE, whose body is the
	// typed statement above, already scoped by the tenant callback. It selects the body's one
	// column.
	err := tx.Raw(orphanProbeFirstRow, probe).Find(&hits).Error
	return len(hits) != 0, err
}

const orphanProbeFirstRow = "WITH orphan_probe AS MATERIALIZED (?) SELECT * FROM orphan_probe LIMIT 1"

// attributeOrphanSweepLockKey is the fixed session advisory lock that admits ONE replica to a
// sweep pass at a time. It is unrelated to the per-device attribute lock's key space.
const attributeOrphanSweepLockKey int64 = 0x6463_6f72_7068_616e // "dcorphan"

// SweepAllDeviceAttributeOrphans runs one pass on ONE replica: the replica that takes the
// sweep's session advisory lock (on a pinned connection, released at the end of the pass, or
// by the server if the connection dies) sweeps; the others skip the pass. Tenants are discovered
// from BOTH tables, because an old pod may delete every attribute and leave only generation
// heads, with a loose index scan over each table's tenant_id index, so a pass costs one index
// probe per tenant rather than a scan of the attribute tables.
func (api *Api) SweepAllDeviceAttributeOrphans(ctx context.Context) error {
	db := api.RDB.DB(core.WithSystemContext(ctx))
	if db.Dialector.Name() != "postgres" {
		return api.sweepAllDeviceAttributeOrphans(ctx)
	}
	return db.Connection(func(conn *gorm.DB) error {
		var held bool
		if err := conn.Raw("SELECT pg_try_advisory_lock(?)", attributeOrphanSweepLockKey).Scan(&held).Error; err != nil {
			return err
		}
		if !held {
			return nil // another replica is sweeping this pass
		}
		defer conn.Exec("SELECT pg_advisory_unlock(?)", attributeOrphanSweepLockKey)
		return api.sweepAllDeviceAttributeOrphans(ctx)
	})
}

func (api *Api) sweepAllDeviceAttributeOrphans(ctx context.Context) error {
	tenants, err := api.attributeOrphanTenants(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, tenant := range tenants {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := api.SweepDeviceAttributeOrphans(core.WithTenant(ctx, tenant)); err != nil {
			failures = append(failures, fmt.Errorf("sweep device attribute orphans for tenant %q: %w", tenant, err))
		}
	}
	return errors.Join(failures...)
}

// attributeOrphanTenants lists the tenants holding attribute rows or generation heads, reading
// no row content. On PostgreSQL each table is walked one tenant at a time along an index that
// leads with tenant_id (a loose index scan); elsewhere it is a plain DISTINCT.
func (api *Api) attributeOrphanTenants(ctx context.Context) ([]string, error) {
	db := api.RDB.DB(core.WithSystemContext(ctx))
	var tenants []string
	for _, model := range []any{&EntityAttribute{}, &AttributeGeneration{}} {
		var found []string
		if db.Dialector.Name() != "postgres" {
			if err := db.Unscoped().Model(model).Distinct().Pluck("tenant_id", &found).Error; err != nil {
				return nil, err
			}
		} else {
			stmt := &gorm.Statement{DB: db}
			if err := stmt.Parse(model); err != nil {
				return nil, err
			}
			table := db.Statement.Quote(stmt.Table)
			if err := db.Raw(`WITH RECURSIVE t(tenant_id) AS (
  (SELECT tenant_id FROM ` + table + ` ORDER BY tenant_id LIMIT 1)
  UNION ALL
  SELECT (SELECT r.tenant_id FROM ` + table + ` r WHERE r.tenant_id > t.tenant_id ORDER BY r.tenant_id LIMIT 1)
  FROM t WHERE t.tenant_id IS NOT NULL
) SELECT tenant_id FROM t WHERE tenant_id IS NOT NULL`).Scan(&found).Error; err != nil {
				return nil, err
			}
		}
		tenants = append(tenants, found...)
	}
	slices.Sort(tenants)
	return slices.Compact(tenants), nil
}

// SweepDeviceAttributeOrphans performs one tenant's pass, one bounded transaction
// per table batch. These orphans are the previous-release delete window during
// a rolling upgrade; new writers protect the parent row with KEY SHARE.
func (api *Api) SweepDeviceAttributeOrphans(ctx context.Context) error {
	for _, table := range []string{"entity_attributes", "entity_attribute_generations"} {
		for {
			var removed int64
			db := api.RDB.DB(ctx)
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := markAttributeOrphanSweep(tx); err != nil {
					return err
				}
				var err error
				removed, err = api.deleteAttributeOrphanBatch(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context), table)
				return err
			}, attributeActivationTx(db, attributeClaimsEnabled && table == "entity_attributes")...)
			if err != nil {
				return err
			}
			// Never count a delete whose transaction rolled back.
			deviceAttributeOrphansRemoved.WithLabelValues(table).Add(float64(removed))
			if removed < attributeOrphanBatchSize {
				break
			}
		}
	}
	return nil
}

// Dedicated destructive exception: an orphan has no device to lock. Each delete
// still runs with the transaction-local protocol marker. Do not borrow purge's
// marker helper: the source guard admits this helper only from the sweep above.
func markAttributeOrphanSweep(tx *gorm.DB) error {
	return attrprotocol.Mark(tx)
}

func (api *Api) deleteAttributeOrphanBatch(tx *gorm.DB, route rdb.EvidencePlacement, table string) (int64, error) {
	var result *gorm.DB
	switch table {
	case "entity_attributes":
		var ids []uint
		// Share the probes' two partial-index predicates, and one batch budget across both.
		// Ordering by id would invite a primary-key walk across other tenants to fill LIMIT.
		for _, rows := range orphanAttributeHalves(tx) {
			remaining := attributeOrphanBatchSize - len(ids)
			if remaining == 0 {
				break
			}
			var half []uint
			if err := rows.Limit(remaining).Pluck("id", &half).Error; err != nil {
				return 0, err
			}
			ids = append(ids, half...)
		}
		if len(ids) == 0 {
			return 0, nil
		}
		if err := api.markAttributeCleanup(tx, route); err != nil {
			return 0, err
		}
		// Selection and deletion share the marked transaction. Recheck the owner at deletion
		// too, so a device that now survives cannot lose its attributes from a stale candidate.
		result = tx.Unscoped().Where("id IN ? AND entity_type = ?", ids, "device").
			Where(clause.Expr{SQL: attributeOwnerMissing}).Delete(&EntityAttribute{})
	case "entity_attribute_generations":
		ids := tx.Model(&AttributeGeneration{}).Select("id").
			Where(clause.Expr{SQL: generationOwnerMissing}).
			Order("id").Limit(attributeOrphanBatchSize)
		result = tx.Where("id IN (?)", ids).Delete(&AttributeGeneration{})
	default:
		return 0, fmt.Errorf("unsupported attribute orphan table %q", table)
	}
	return result.RowsAffected, result.Error
}
