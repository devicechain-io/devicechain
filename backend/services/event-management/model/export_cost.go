// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Experiment only. Installed once on the fixture's pool before starting writers.
var ExportCostEnabled bool

type captureInsert struct{}

// InstallExportCapture keeps ColumnTable's actual SQL, array bindings, tenant
// checks, placement and purge fence. Wrap only the marked measurement Exec.
func InstallExportCapture(db *gorm.DB, marker bool) error {
	raw := db.Callback().Raw()
	exec := raw.Get("gorm:raw")
	return raw.Replace("gorm:raw", func(q *gorm.DB) {
		s := q.Statement
		if s.Context.Value(captureInsert{}) == nil {
			exec(q)
			return
		}
		if !strings.HasPrefix(s.SQL.String(), `INSERT INTO "event-management"."measurement_events" `) {
			q.AddError(gorm.ErrInvalidData)
			return
		}
		if marker {
			sql, err := markerStatement(s.SQL.String())
			if err != nil {
				q.AddError(err)
				return
			}
			q.AddError(s.ConnPool.QueryRowContext(s.Context, sql, s.Vars...).Scan(&q.RowsAffected))
			return
		}
		sql := "WITH fresh AS (" + s.SQL.String() + ` RETURNING *),
			enrolled AS (SELECT * FROM export_enrollment WHERE tenant_id = $1),
			claimed AS (
				INSERT INTO export_receipt (tenant_id, incarnation, export_id, occurred_time, payload_id)
				SELECT tenant_id, incarnation, export_id, occurred_time, payload_id
				FROM fresh JOIN enrolled USING (tenant_id)
				ON CONFLICT DO NOTHING RETURNING *
			), copied AS (
				INSERT INTO export_queue SELECT f.*, c.incarnation, c.export_id, e.generation
				FROM fresh f JOIN claimed c USING (tenant_id, occurred_time, payload_id)
				JOIN enrolled e USING (tenant_id, incarnation, export_id)
			) SELECT count(*) FROM fresh`
		q.AddError(s.ConnPool.QueryRowContext(s.Context, sql, s.Vars...).Scan(&q.RowsAffected))
	})
}

// LockExportTenants runs before the optimistic savepoint. Activation takes the
// exclusive counterpart even for a missing enrollment. Read it in a later snapshot.
func LockExportTenants(tx *gorm.DB, tenants []string) error {
	return rdb.ForEachKeyBatch(tenants, func(keys []string) error {
		for _, tenant := range keys {
			key := rdb.AdvisoryLockKey("event-management/export/tenant/" + tenant)
			if err := tx.Exec("SELECT pg_advisory_xact_lock_shared(?)", key).Error; err != nil {
				return err
			}
			tx.Statement.Settings.Store("export-lock:"+tenant, true)
		}
		return nil
	})
}

func insertMeasurementRows(db *gorm.DB, rows []*MeasurementEvent) (int64, error) {
	if !ExportCostEnabled || len(rows) == 0 {
		return measurementColumns.Insert(db, rows)
	}
	return captureMeasurements(db, rows)
}

func captureMeasurements(db *gorm.DB, rows []*MeasurementEvent) (int64, error) {
	ctx := db.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return 0, core.ErrNoTenant
	}
	if _, inTx := db.Statement.ConnPool.(gorm.TxCommitter); !inTx {
		var count int64
		err := db.Transaction(func(tx *gorm.DB) error {
			n, err := captureMeasurements(tx, rows)
			count = n
			return err
		})
		if err != nil {
			return 0, err
		}
		return count, nil
	}
	if _, held := db.Get("export-lock:" + tenant); !held {
		if err := LockExportTenants(db, []string{tenant}); err != nil {
			return 0, err
		}
	}
	return measurementColumns.Insert(db.WithContext(context.WithValue(ctx, captureInsert{}, true)), rows)
}

func configureExportCost(db *gorm.DB, mode string) error {
	ExportCostEnabled = mode == "on" || mode == "marker"
	if !ExportCostEnabled {
		return nil
	}
	return InstallExportCapture(db, mode == "marker")
}

// ColumnTable emits a SELECT list of lockstep unnests, optionally followed by
// ON CONFLICT. A scalar subquery reads the same sequence value for every row.
// A missing enrollment gives NULL tags. A conflict-only pass has no batch
// in totals, so the join writes nothing and Go still receives zero.
func markerStatement(insert string) (string, error) {
	head, values, ok := strings.Cut(insert, ") SELECT $1::text, ")
	if !ok {
		return "", gorm.ErrInvalidData
	}
	arrays, conflict, retry := strings.Cut(values, " ON CONFLICT ")
	if retry {
		conflict = " ON CONFLICT " + conflict
	}
	return `WITH batch AS (
		SELECT nextval('export_batch_seq') AS batch_id, export_id FROM export_enrollment WHERE tenant_id = $1
	), fresh AS (` + head + `,"batch_id") SELECT $1::text, ` + arrays + `, (SELECT batch_id FROM batch)` + conflict + ` RETURNING batch_id, occurred_time),
	totals AS (SELECT min(batch_id) AS batch_id, min(occurred_time) AS lo, max(occurred_time) AS hi,
		count(*)::int AS n FROM fresh),
	marked AS (
		INSERT INTO export_markers (tenant_id, export_id, batch_id, lo, hi, n)
		SELECT $1::text, export_id, batch_id, lo, hi, n FROM totals JOIN batch USING (batch_id)
	) SELECT n FROM totals`, nil
}
