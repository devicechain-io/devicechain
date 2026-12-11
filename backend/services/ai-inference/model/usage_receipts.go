// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm/schema"
)

type aiReceipt struct {
	TenantId   string
	ReceiptID  string
	AdmittedAt *time.Time `gorm:"default:(-)"`
}

func (aiReceipt) TableName(namer schema.Namer) string { return namer.TableName("TenantUsageAiReceipt") }

// AuditExempt keeps the receipt as the only per-call record.
func (aiReceipt) AuditExempt() bool { return true }

// RecordInferenceReceipt commits one admission for a resolved tenant inference.
// Each invocation is a separate call. The receipt carries no prompt, provider,
// token spend, or outcome. The database stamps the instant used for UTC attribution.
func (api *Api) RecordInferenceReceipt(ctx context.Context) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	// Create runs the area's tenant scope and erasure fence in the write transaction.
	return api.RDB.DB(ctx).Create(&aiReceipt{TenantId: tenant, ReceiptID: rand.Text()}).Error
}
