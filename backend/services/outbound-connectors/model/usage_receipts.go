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

// RecordDispatchReceipt admits a logical REACT dispatch to the sender. The same
// tenant/key keeps its first database timestamp, including when delivery is retried
// or the destination fails. The tenant scope and local erasure fence run on every
// admission, including duplicates.
func (api *Api) RecordDispatchReceipt(ctx context.Context, dispatchKey string) error {
	if api == nil || api.RDB == nil {
		return errors.New("connector receipt store is unavailable")
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	if dispatchKey == "" {
		return errors.New("connector dispatch has no logical key")
	}
	return api.RDB.DB(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "dispatch_key"}},
		DoNothing: true,
	}).Create(&connectorReceipt{TenantId: tenant, DispatchKey: dispatchKey}).Error
}
