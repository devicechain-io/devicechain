// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AssistantTurnsPerDay is how many questions the members of one tenant may put to the
// assistant's model in one UTC day, together. It is a hard limit, not a default.
const AssistantTurnsPerDay = 100

const (
	assistantTurnRetentionDays = 35
	assistantReserveTimeout    = 2 * time.Second
)

// AssistantDailyTurns counts the turns a tenant reserved on one UTC day. It holds no question
// and no person.
type AssistantDailyTurns struct {
	TenantId string `gorm:"primaryKey;size:128;not null"`
	Day      string `gorm:"primaryKey;size:10;not null"` // 2006-01-02, UTC
	Turns    int    `gorm:"not null"`
}

func (AssistantDailyTurns) TableName() string { return "ai_assistant_daily_turns" }

// AuditExempt keeps a counter out of the audit journal.
func (AssistantDailyTurns) AuditExempt() bool { return true }

// ReserveAssistantTurn takes one of the calling tenant's turns of today, and reports false when
// none is left. An error is a refusal too: nobody may ask when the count cannot be kept.
//
// A turn is never given back. It is taken before the provider is called, and afterwards a call
// that failed cannot be told for certain from one the provider answered and charged for.
func (api *Api) ReserveAssistantTurn(ctx context.Context) (bool, error) {
	return api.reserveAssistantTurn(ctx, func(db *gorm.DB) (time.Time, error) { return rdb.WallNow(db, time.Now) })
}

func (api *Api) reserveAssistantTurn(ctx context.Context, clock func(*gorm.DB) (time.Time, error)) (bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return false, core.ErrNoTenant
	}
	ctx, cancel := context.WithTimeout(ctx, assistantReserveTimeout)
	defer cancel()
	db := api.RDB.DB(ctx)
	// The database's day, so replicas with different clocks count the same one.
	now, err := clock(db)
	if err != nil {
		return false, err
	}
	// One statement counts and checks, on the locked row: two replicas cannot take the same
	// turn, and a full day changes no row.
	const table = "ai_assistant_daily_turns"
	turns := clause.Column{Table: table, Name: "turns"}
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "day"}},
		DoUpdates: clause.Assignments(map[string]any{"turns": gorm.Expr("? + 1", turns)}),
		Where:     clause.Where{Exprs: []clause.Expression{clause.Lt{Column: turns, Value: AssistantTurnsPerDay}}},
	}).Create(&AssistantDailyTurns{TenantId: tenant, Day: now.UTC().Format(time.DateOnly), Turns: 1})
	if result.Error != nil || result.RowsAffected != 1 {
		return false, result.Error
	}
	// The tenant scope limits the delete to this tenant. Old days are housekeeping: failing to delete them does not take the turn away.
	oldest := now.UTC().AddDate(0, 0, -assistantTurnRetentionDays).Format(time.DateOnly)
	if err := db.Where("day < ?", oldest).Delete(&AssistantDailyTurns{}).Error; err != nil {
		log.Warn().Err(err).Msg("Old assistant turn counts could not be deleted")
	}
	return true, nil
}
