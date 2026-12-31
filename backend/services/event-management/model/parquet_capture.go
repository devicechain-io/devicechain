// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

func (a *Api) CaptureMeasurements() bool { return a.ParquetExportEnabled }

const lockedExports = "event-management/export/locked"

// LockParquetTenants takes the whole bounded writer batch before the first
// savepoint. Order by the actual lock key, including across hash collisions.
// Enrollment takes just one exclusive key and never needs a writer's event
// rows. The next READ COMMITTED statement sees any change we waited behind.
func LockParquetTenants(tx *gorm.DB, tenants []string) (*gorm.DB, error) {
	if len(tenants) == 0 {
		return tx, nil
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return nil, gorm.ErrInvalidTransaction
	}
	held := make(map[string]bool, len(tenants))
	keys := make([]int64, 0, len(tenants))
	for _, tenant := range tenants {
		if tenant == "" {
			return nil, core.ErrNoTenant
		}
		if !held[tenant] {
			keys = append(keys, exportLockKey(tenant))
			held[tenant] = true
		}
	}
	err := tx.Exec(`SELECT pg_advisory_xact_lock_shared(k) FROM
		(SELECT unnest($1::bigint[]) AS k ORDER BY k) AS ordered`, keys).Error
	if err != nil {
		return nil, err
	}
	return tx.Set(lockedExports, held).Session(&gorm.Session{}), nil
}

func insertMeasurements(db *gorm.DB, rows []*MeasurementEvent, capture bool) (int64, error) {
	if !capture || len(rows) == 0 {
		return measurementColumns.Insert(db, rows)
	}
	held, prepared := db.Get(lockedExports)
	return measurementColumns.InsertReturningCount(db, rows, func(tx *gorm.DB, target, projection, arbiter string, args []any) (int64, error) {
		tenant := args[0].(string)
		if prepared {
			if !held.(map[string]bool)[tenant] {
				return 0, errors.New("measurement tenant missing from export locks")
			}
		} else if _, err := LockParquetTenants(tx, []string{tenant}); err != nil {
			return 0, err
		}
		var count int64
		err := tx.Raw(captureStatement(target, projection, arbiter), args...).Row().Scan(&count)
		return count, err
	})
}

// ColumnTable supplies the checked, stamped tenant as $1. The volatile
// sequence call is evaluated once for the whole statement. An empty scalar
// subquery stamps NULL. RETURNING excludes conflicts even on a partial retry.
// Both writes share the statement and therefore every savepoint boundary.
func captureStatement(target, projection, arbiter string) string {
	return `WITH batch AS (
		SELECT tenant_id, token, nextval('"event-management".export_batch_seq') AS batch_id
		FROM "event-management".parquet_exports WHERE tenant_id = $1 AND enabled
	), fresh AS (
		` + strings.TrimSuffix(target, ")") + `,batch_id) SELECT ` + projection + `, (SELECT batch_id FROM batch)` + arbiter + ` RETURNING tenant_id, batch_id, occurred_time
	), marked AS (
		INSERT INTO "event-management".parquet_markers (tenant_id, export_id, batch_id, earliest, latest, count)
		SELECT tenant_id, token, batch_id, min(occurred_time), max(occurred_time), count(*) FROM fresh
		JOIN batch USING (tenant_id, batch_id)
		GROUP BY tenant_id, token, batch_id
	) SELECT count(*) FROM fresh`
}
