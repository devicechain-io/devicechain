// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

type connectorReceipt struct {
	TenantId    string
	DispatchKey string
	AdmittedAt  *time.Time `gorm:"default:(-)"`
}

func (connectorReceipt) TableName(namer schema.Namer) string {
	return namer.TableName("TenantUsageConnectorReceipt")
}

// AuditExempt keeps the receipt as the only per-dispatch record.
func (connectorReceipt) AuditExempt() bool { return true }

// receiptRowsPerInsert bounds one statement: two bound parameters a row, far under the
// 65535-parameter limit, and short enough that one statement holds its locks briefly.
const receiptRowsPerInsert = 500

// RecordDispatchReceipts writes the receipts of one tenant's REACT dispatches, keyed by each
// dispatch's logical idempotency key. A key already recorded for the tenant keeps its first
// database timestamp, so a redelivered or retried dispatch is one receipt, dated by its first
// write. The tenant scope and the erasure fence run on every statement.
//
// It is called from the processor's best-effort batcher (processor.DispatchReceipts), never
// on the send path: a failed write is counted there as lost receipts and delivery is
// unaffected.
func (api *Api) RecordDispatchReceipts(ctx context.Context, dispatchKeys []string) error {
	if api == nil || api.RDB == nil {
		return errors.New("connector receipt store is unavailable")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	rows := make([]connectorReceipt, 0, len(dispatchKeys))
	for _, key := range dispatchKeys {
		if key != "" {
			rows = append(rows, connectorReceipt{TenantId: tenant, DispatchKey: key})
		}
	}
	for start := 0; start < len(rows); start += receiptRowsPerInsert {
		chunk := rows[start:min(start+receiptRowsPerInsert, len(rows))]
		if err := api.RDB.DB(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "dispatch_key"}},
			DoNothing: true,
		}).Create(&chunk).Error; err != nil {
			return err
		}
	}
	return nil
}
