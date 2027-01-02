// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auditstream

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Batch identifies the saved journal selection. IncludeActors requires explicit
// operator consent for the bound destination. Incarnation must survive retries
// and change when a restored instance can reuse journal IDs.
type Batch struct {
	Incarnation   string
	IDs           []uint
	IncludeActors bool
}

type envelope struct {
	Version     int     `json:"version"`
	Incarnation string  `json:"instanceIncarnation"`
	Source      string  `json:"source"`
	Events      []event `json:"events"`
}

// Encode reads the user-management journal in one statement per attempt.
// Call with a fresh system context outside any saved snapshot. Discard the
// bytes after the attempt. A purge can change the next body under the same
// (instanceIncarnation, source, id), even after a receiver accepted a copy.
func (b Batch) Encode(ctx context.Context, db *rdb.RdbManager) ([]byte, error) {
	if _, tenant := core.TenantFromContext(ctx); tenant || !core.IsSystemContext(ctx) {
		return nil, errors.New("audit stream requires instance scope")
	}
	if b.Incarnation == "" || len(b.IDs) == 0 {
		return nil, errors.New("incomplete audit batch")
	}

	out, err := b.read(db.DB(ctx))
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
}

func (b Batch) read(db *gorm.DB) (envelope, error) {
	columns := []string{"id", "occurred_time", "tenant_id", "category", "operation", "table_name", "rows_affected"}
	if b.IncludeActors {
		columns = append(columns, "actor")
	}
	rows, err := rdb.FindByIds[rdb.AuditEvent](db.Select(columns), b.IDs)
	if err != nil {
		return envelope{}, err
	}
	byID := make(map[uint]*rdb.AuditEvent, len(rows))
	for _, row := range rows {
		byID[row.ID] = row
	}

	out := newEnvelope(b.Incarnation)
	for _, id := range b.IDs {
		row := byID[id]
		if row == nil {
			return envelope{}, errors.New("missing or duplicate audit event")
		}
		out.Events = append(out.Events, exportEvent(row, b.IncludeActors))
		delete(byID, id)
	}
	return out, nil
}

func newEnvelope(incarnation string) envelope {
	return envelope{Version: 1, Incarnation: incarnation, Source: "user-management", Events: []event{}}
}
