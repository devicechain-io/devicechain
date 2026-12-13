// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagereceipt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ConnectorUsageReceipt is one REACT connector dispatch handed to a sender: the tenant, the
// dispatch's logical idempotency key, and the database instant its receipt was written. It
// only grows in this release; it is registered append-only so its growth is observed.
type ConnectorUsageReceipt struct {
	TenantId    string
	DispatchKey string
	AdmittedAt  *time.Time `gorm:"default:(-)"`
}

func (ConnectorUsageReceipt) TableName() string { return "tenant_usage_connector_receipts" }

// AuditExempt keeps the receipt as the only per-dispatch record.
func (ConnectorUsageReceipt) AuditExempt() bool { return true }

// TenantConnectorUsage counts each dispatch on the UTC day of its first receipt.
func (a *Api) TenantConnectorUsage(ctx context.Context, tenant string, from, to time.Time) ([]usagereceipt.UsageDay, error) {
	return usagereceipt.ReadDaily(ctx, a.RDB, &ConnectorUsageReceipt{}, tenant, from, to)
}

// DispatchReceipts writes connector usage receipts through the receipt pools
// (usagereceipt.Pools), never the live pool the dispatch path resolves connectors on. It is the
// Store behind the service's usagereceipt.Batcher.
type DispatchReceipts struct {
	pools *usagereceipt.Pools
}

// NewDispatchReceipts builds the receipt store over the service's live database manager.
func NewDispatchReceipts(live *rdb.RdbManager) *DispatchReceipts {
	return &DispatchReceipts{pools: usagereceipt.NewPools(live)}
}

// WriteReceipts writes one tenant's receipts (the context's tenant), keyed by each dispatch's
// logical idempotency key, all or none in one transaction so a failure is counted exactly. A
// key already recorded keeps its first timestamp, so a redelivered or retried dispatch is one
// receipt. The tenant scope and the erasure fence run on the write, and so does the check that
// the tenant was not erased since the receipts were admitted.
func (r *DispatchReceipts) WriteReceipts(ctx context.Context, dispatchKeys []string) error {
	if r == nil {
		return usagereceipt.ErrUnavailable
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	rows := make([]ConnectorUsageReceipt, 0, len(dispatchKeys))
	for _, key := range dispatchKeys {
		if key != "" {
			rows = append(rows, ConnectorUsageReceipt{TenantId: tenant, DispatchKey: key})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	db, err := r.pools.DB(ctx)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Refuse receipts whose tenant was erased after they were admitted: the ordinary fence
		// stops only an erasure still running.
		if err := usagereceipt.RefuseErasedSinceAdmission(tx); err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "dispatch_key"}},
			DoNothing: true,
		}).CreateInBatches(&rows, usagereceipt.BatchMax).Error
	})
}

// Close closes the receipt pools; call it after the batcher has been flushed.
func (r *DispatchReceipts) Close() error {
	if r == nil {
		return nil
	}
	return r.pools.Close()
}
