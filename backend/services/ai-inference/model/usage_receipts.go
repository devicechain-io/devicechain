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
)

// InferenceUsageReceipt is one tenant inference that resolved a provider and was handed to it:
// the tenant, a random receipt id, and the database instant the receipt was written. It
// carries no prompt, provider, token spend or outcome. It only grows in this release; it is
// registered append-only so its growth is observed.
type InferenceUsageReceipt struct {
	TenantId   string
	ReceiptID  string
	AdmittedAt *time.Time `gorm:"default:(-)"`
}

func (InferenceUsageReceipt) TableName() string { return "tenant_usage_ai_receipts" }

// AuditExempt keeps the receipt as the only per-call record.
func (InferenceUsageReceipt) AuditExempt() bool { return true }

// TenantInferenceUsage counts persisted inference receipts by UTC write day.
func (a *Api) TenantInferenceUsage(ctx context.Context, tenant string, from, to time.Time) ([]usagereceipt.UsageDay, error) {
	return usagereceipt.ReadDaily(ctx, a.RDB, &InferenceUsageReceipt{}, tenant, from, to)
}

// InferenceReceipts writes inference usage receipts through the receipt pools
// (usagereceipt.Pools), never the live pool inference resolves providers on. It is the Store
// behind the service's usagereceipt.Batcher.
type InferenceReceipts struct {
	pools *usagereceipt.Pools
}

// NewInferenceReceipts builds the receipt store over the service's live database manager.
func NewInferenceReceipts(live *rdb.RdbManager) *InferenceReceipts {
	return &InferenceReceipts{pools: usagereceipt.NewPools(live)}
}

// WriteReceipts writes one tenant's receipts (the context's tenant), all or none in one
// transaction so a failure is counted exactly. The tenant scope and the erasure fence run on
// the write, and so does the check that the tenant was not erased since the receipts were
// admitted.
func (r *InferenceReceipts) WriteReceipts(ctx context.Context, receiptIDs []string) error {
	if r == nil {
		return usagereceipt.ErrUnavailable
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	rows := make([]InferenceUsageReceipt, 0, len(receiptIDs))
	for _, id := range receiptIDs {
		if id != "" {
			rows = append(rows, InferenceUsageReceipt{TenantId: tenant, ReceiptID: id})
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
		return tx.CreateInBatches(&rows, usagereceipt.BatchMax).Error
	})
}

// Close closes the receipt pools; call it after the batcher has been flushed.
func (r *InferenceReceipts) Close() error {
	if r == nil {
		return nil
	}
	return r.pools.Close()
}
