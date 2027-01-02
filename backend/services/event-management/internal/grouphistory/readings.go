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

// scanReadings keeps the limit ahead of filtering. A token that was never
// reused needs no parent, so its payloads stay readable after their parents
// expire. A reused token's payload counts only with a proven parent.
func scanReadings(tx *gorm.DB, members map[string]uint64, bounds map[string]time.Time, tenant string, grid fleetseries.Grid, start time.Time) ([]fleetseries.Reading, error) {
	pairs, args := rosterValues(tx, members, bounds)
	args = append(args, tenant, grid.Name, start, grid.To.UTC().Truncate(time.Microsecond), fleetseries.MaxReadings+1)
	rows, err := tx.Raw(`WITH roster(token, registry_id, deleted_time) AS (VALUES `+pairs+`)
	SELECT r.token, r.registry_id, m.event_id, m.occurred_time, m.payload_id, m.name, m.unit, m.data_type,
	       CASE WHEN m.text_value IS NULL THEN m.value END
	FROM measurement_events m
	JOIN roster r ON r.token = m.device_token
	WHERE m.tenant_id = ? AND m.name = ? AND m.occurred_time >= ? AND m.occurred_time <= ?
	LIMIT ?`, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var readings []fleetseries.Reading
	unproven := map[string]map[string][]fleetseries.Reading{} // by token, then event
	count := 0
	for rows.Next() {
		count++
		if count > fleetseries.MaxReadings {
			return nil, limit.Exceeded("candidate readings", count, fleetseries.MaxReadings)
		}
		var r fleetseries.Reading
		var token string
		var event []byte
		var unit, dataType sql.NullString
		if err := rows.Scan(&token, &r.DeviceID, &event, &r.Occurred, &r.PayloadID, &r.Name, &unit, &dataType, &r.Value); err != nil {
			return nil, err
		}
		r.Unit, r.DataType = unit.String, dataType.String
		if _, reused := bounds[token]; !reused {
			readings = append(readings, r)
			continue
		}
		if unproven[token] == nil {
			unproven[token] = map[string][]fleetseries.Reading{}
		}
		unproven[token][string(event)] = append(unproven[token][string(event)], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Nearly every parent is as recent as its readings. Only a device still
	// without one has its older events read.
	for _, age := range []string{">=", "<"} {
		if len(unproven) == 0 {
			break
		}
		if readings, err = proveParents(tx, unproven, readings, members, bounds, tenant, grid, start, age); err != nil {
			return nil, err
		}
	}
	return readings, nil
}

// proveParents moves the readings whose parent was received for the current
// device to readings. It joins sets: one probe per reading would read a
// device's whole event history each time, and a group of replaced devices
// would never finish within the budget.
func proveParents(tx *gorm.DB, unproven map[string]map[string][]fleetseries.Reading, readings []fleetseries.Reading,
	members map[string]uint64, bounds map[string]time.Time, tenant string, grid fleetseries.Grid, start time.Time, age string) ([]fleetseries.Reading, error) {
	reused := make(map[string]uint64, len(unproven))
	for token := range unproven {
		reused[token] = members[token]
	}
	pairs, args := rosterValues(tx, reused, bounds)
	args = append(args, tenant, grid.Name, start, grid.To.UTC().Truncate(time.Microsecond), fleetseries.MaxReadings+1, tenant, start)
	rows, err := tx.Raw(`WITH roster(token, registry_id, deleted_time) AS (VALUES `+pairs+`),
	candidates AS (
		SELECT m.device_token, m.event_id
		FROM measurement_events m
		JOIN roster r ON r.token = m.device_token
		WHERE m.tenant_id = ? AND m.name = ? AND m.occurred_time >= ? AND m.occurred_time <= ?
		LIMIT ?
	)
	SELECT DISTINCT r.token, e.event_id
	FROM roster r
	JOIN events e ON e.device_token = r.token
	JOIN candidates c ON c.device_token = e.device_token AND c.event_id = e.event_id
	WHERE e.tenant_id = ? AND e.occurred_time `+age+` ? AND e.processed_time >= r.deleted_time
	  AND e.device_incarnation IN (0, r.registry_id)`, args...).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var token string
		var event []byte
		if err := rows.Scan(&token, &event); err != nil {
			return nil, err
		}
		readings = append(readings, unproven[token][string(event)]...)
		delete(unproven[token], string(event))
		if len(unproven[token]) == 0 {
			delete(unproven, token)
		}
	}
	return readings, rows.Err()
}

// rosterValues lists token, registry ID and deletion time for a VALUES clause.
func rosterValues(tx *gorm.DB, members map[string]uint64, bounds map[string]time.Time) (string, []any) {
	stamp := "?"
	if tx.Dialector.Name() == "postgres" {
		stamp = "CAST(? AS timestamptz)"
	}
	args := make([]any, 0, 3*len(members)+7)
	for token, id := range members {
		deleted, ok := bounds[token]
		args = append(args, token, int64(id), sql.NullTime{Time: deleted, Valid: ok})
	}
	return strings.TrimSuffix(strings.Repeat("(?, CAST(? AS bigint), "+stamp+"),", len(members)), ","), args
}
