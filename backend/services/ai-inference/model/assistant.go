// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AssistantOptIn is the tenant's own switch for the Console assistant. A tenant with no row is
// off. Nothing else turns it on: not a tier's default model, not the external routing consent.
type AssistantOptIn struct {
	TenantId  string `gorm:"primaryKey;size:128;not null"`
	Enabled   bool   `gorm:"not null"`
	ChangedAt time.Time
	ChangedBy string `gorm:"size:320;not null"`
}

func (AssistantOptIn) TableName() string { return "ai_assistant_opt_ins" }

func (o AssistantOptIn) AuditLabel() string {
	return o.TenantId + "/assistant=" + strconv.FormatBool(o.Enabled)
}

// AssistantOptIn reads the calling tenant's switch, uncached, so turning it off holds for the
// next question.
func (api *Api) AssistantOptIn(ctx context.Context) (AssistantOptIn, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return AssistantOptIn{}, core.ErrNoTenant
	}
	var row AssistantOptIn
	err := api.RDB.DB(ctx).Where("tenant_id = ?", tenant).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AssistantOptIn{TenantId: tenant}, nil
	}
	return row, err
}

// SetAssistantOptIn stores the calling tenant's switch and who changed it.
func (api *Api) SetAssistantOptIn(ctx context.Context, enabled bool, actor string) (AssistantOptIn, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return AssistantOptIn{}, core.ErrNoTenant
	}
	var row AssistantOptIn
	err := api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		row = AssistantOptIn{TenantId: tenant, Enabled: enabled, ChangedAt: now, ChangedBy: actor}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"enabled", "changed_at", "changed_by"}),
		}).Create(&row).Error
	})
	return row, err
}
