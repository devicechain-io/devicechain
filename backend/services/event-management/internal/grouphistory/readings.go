// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package grouphistory

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const budget = 5 * time.Second

// Readings loads payloads for the verified roster from Members. The caller
// checks retention, closed endpoints and roster stability before serving it.
// Pass the request deadline through both roster reads and this snapshot.
func Readings(ctx context.Context, manager *rdb.RdbManager, members map[string]uint64, grid fleetseries.Grid) ([]fleetseries.Reading, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tenant, err := historyTenant(ctx)
	if err != nil {
		return nil, err
	}
	if err := grid.Validate(len(members)); err != nil {
		return nil, err
	}
	if members == nil {
		return nil, ErrUnverified
	}
	if len(members) == 0 {
		return nil, nil
	}

	tokens := make([]string, 0, len(members))
	seen := make(map[uint64]bool, len(members))
	for token, id := range members {
		if core.ValidateToken(token) != nil || deviceidentity.ValidateID(id) != nil || seen[id] {
			return nil, ErrUnverified
		}
		seen[id] = true
		tokens = append(tokens, token)
	}
	start := grid.From.UTC().Add(grid.Interval).Add(-grid.MaxAge)
	// PostgreSQL stores microseconds. Round the inclusive lower bound up
	// so a sliver before the scan cannot consume a candidate slot.
	if floor := start.Truncate(time.Microsecond); floor.Before(start) {
		start = floor.Add(time.Microsecond)
	}
	var readings []fleetseries.Reading
	opts := rdb.SnapshotOptions{StatementTimeout: rdb.SnapshotTimeoutForCaller(ctx)}
	err = manager.ReadSnapshot(ctx, opts, func(ctx context.Context, tx *gorm.DB) error {
		bounds, err := model.NewApi(manager).LiveDeviceReceiptBounds(ctx, tokens)
		if err != nil {
			return err
		}
		readings, err = scanReadings(tx, members, bounds, tenant, grid, start)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return readings, nil
}

// Keep the limit ahead of filtering. With no reused tokens even payloads
// whose parents have expired are readable, so omit events from the SQL.
// In mixed rosters only reused tokens need a parent, in any chunk. EXISTS
// admits a redelivered parent at most once per payload.
func scanReadings(tx *gorm.DB, members map[string]uint64, bounds map[string]time.Time, tenant string, grid fleetseries.Grid, start time.Time) ([]fleetseries.Reading, error) {
	receiptCheck := "TRUE"
	stamp := "NULL"
	if len(bounds) != 0 {
		stamp = "?"
		if tx.Dialector.Name() == "postgres" {
			stamp = "CAST(? AS timestamptz)"
		}
		receiptCheck = `CASE WHEN c.deleted_time IS NULL THEN TRUE ELSE EXISTS (
			SELECT 1 FROM events e
			WHERE e.tenant_id = c.tenant_id AND e.event_id = c.event_id
			  AND e.device_token = c.device_token AND e.processed_time >= c.deleted_time
			  AND e.device_incarnation IN (0, c.registry_id)
		) END`
	}
	args := make([]any, 0, 3*len(members)+5)
	for token, id := range members {
		args = append(args, token, int64(id))
		if len(bounds) != 0 {
			deleted, ok := bounds[token]
			args = append(args, sql.NullTime{Time: deleted, Valid: ok})
		}
	}
	args = append(args, tenant, grid.Name, start, grid.To.UTC().Truncate(time.Microsecond), fleetseries.MaxReadings+1)
	pairs := strings.TrimSuffix(strings.Repeat("(?, CAST(? AS bigint), "+stamp+"),", len(members)), ",")
	query := `WITH roster(token, registry_id, deleted_time) AS (VALUES ` + pairs + `),
	candidates AS (
		SELECT m.tenant_id, m.device_token, m.event_id, r.registry_id, r.deleted_time,
		       m.occurred_time, m.payload_id, m.name, m.unit, m.data_type,
		       CASE WHEN m.text_value IS NULL THEN m.value END AS number
		FROM measurement_events m
		JOIN roster r ON r.token = m.device_token
		WHERE m.tenant_id = ? AND m.name = ?
		  AND m.occurred_time >= ? AND m.occurred_time <= ?
		LIMIT ?
	)
	SELECT c.registry_id, c.occurred_time, c.payload_id, c.name, c.unit, c.data_type, c.number, ` + receiptCheck + `
	FROM candidates c`
	rows, err := tx.Raw(query, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var readings []fleetseries.Reading
	count := 0
	for rows.Next() {
		count++
		if count > fleetseries.MaxReadings {
			return nil, limit.Exceeded("candidate readings", count, fleetseries.MaxReadings)
		}
		var r fleetseries.Reading
		var verified bool
		var unit, dataType sql.NullString
		if err := rows.Scan(&r.DeviceID, &r.Occurred, &r.PayloadID, &r.Name, &unit, &dataType, &r.Value, &verified); err != nil {
			return nil, err
		}
		if verified {
			r.Unit, r.DataType = unit.String, dataType.String
			readings = append(readings, r)
		}
	}
	return readings, rows.Err()
}
