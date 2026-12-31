// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const (
	// AssistantRecordRetention is how long it is kept who asked the assistant, and when.
	AssistantRecordRetention = 30 * 24 * time.Hour
	assistantRecordTimeout   = 2 * time.Second
)

// AssistantTurnRecord says that somebody took one turn of the assistant, when it ended and what
// came of it. It never holds the question, the plan, what was read or its arguments. The hard
// limit is AssistantDailyTurns; this record is best effort and nothing is decided on it.
type AssistantTurnRecord struct {
	Id       string    `gorm:"primaryKey;size:26;not null"`
	TenantId string    `gorm:"size:128;not null"`
	AskedBy  string    `gorm:"size:320;not null"`
	EndedAt  time.Time `gorm:"not null"`
	Outcome  string    `gorm:"size:32;not null"`
}

func (AssistantTurnRecord) TableName() string { return "ai_assistant_turn_records" }

// AuditExempt keeps the record out of the audit journal, which would outlive it.
func (AssistantTurnRecord) AuditExempt() bool { return true }

// RecordAssistantTurn keeps the record of one turn of the calling tenant. The turn is over, so a
// person who left or a spent time limit does not stop the write.
func (api *Api) RecordAssistantTurn(ctx context.Context, askedBy, outcome string) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), assistantRecordTimeout)
	defer cancel()
	db := api.RDB.DB(ctx)
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return err
	}
	return db.Create(&AssistantTurnRecord{Id: rand.Text(), TenantId: tenant, AskedBy: askedBy, EndedAt: now.UTC(), Outcome: outcome}).Error
}

// PruneAssistantTurns deletes the records and the daily counts past their retention, of every
// tenant: one that asks nothing any more, or has turned the assistant off, keeps none either.
func (api *Api) PruneAssistantTurns(ctx context.Context) error {
	return api.pruneAssistantTurns(ctx, func(db *gorm.DB) (time.Time, error) { return rdb.WallNow(db, time.Now) })
}

func (api *Api) pruneAssistantTurns(ctx context.Context, clock func(*gorm.DB) (time.Time, error)) error {
	now, err := clock(api.RDB.DB(ctx))
	if err != nil {
		return err
	}
	now = now.UTC()
	prune := func(model any, expired string, limit any) error {
		old := func(db *gorm.DB) *gorm.DB { return db.Where(expired, limit) }
		tenants, err := api.RDB.TenantsWithMatching(ctx, model, old)
		if err != nil {
			return err
		}
		_, err = core.ForEachTenant(ctx, tenants, func(ctx context.Context, _ string) error {
			return old(api.RDB.DB(ctx)).Delete(model).Error
		})
		return err
	}
	// One that fails does not keep the other.
	return errors.Join(
		prune(&AssistantTurnRecord{}, "ended_at < ?", now.Add(-AssistantRecordRetention)),
		prune(&AssistantDailyTurns{}, "day <= ?", now.AddDate(0, 0, -assistantTurnRetentionDays).Format(time.DateOnly)))
}
