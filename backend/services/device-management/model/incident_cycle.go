// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// IncidentReplayPreviewEnabled reads the process opt-in outside the shared configuration.
func IncidentReplayPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, "DC_INCIDENT_REPLAY_PREVIEW")
}

// IncidentCycle is one retained raise and its recorded milestones. A nil
// milestone means there is no retained fact of that kind. Neither the actor
// nor assignment identities are part of this read.
type IncidentCycle struct {
	TenantID              string
	AlarmID               uint
	AlarmToken            string
	CycleID               string
	DeviceID              uint
	CurrentUnitGeneration uint
	AlarmKey              string
	MetricKey             string
	Severity              string
	RaisedAt              time.Time
	AcknowledgedAt        *time.Time
	ClearedAt             *time.Time
}

// ReadIncidentCycle resolves an exact device alarm cycle under the person's
// authority. Missing, expired and withheld cycles all yield ErrRecordNotFound.
// CurrentUnitGeneration pins subsequent reads to the journal head observed
// here. The alarm does not attest which physical unit produced a reading.
func (api *Api) ReadIncidentCycle(ctx context.Context, token, cycleID string) (*IncidentCycle, error) {
	if core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	if _, err := auth.AuthorizeScoped(ctx, auth.AlarmRead); err != nil {
		return nil, err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || claims.Tenant != tenant || claims.TokenType != auth.TokenTypeAccess || auth.IsAgentOrigin(claims) {
		return nil, auth.ErrForbidden
	}
	if !api.IncidentReplay {
		return nil, ErrFeatureOff
	}
	id, err := uuid.Parse(cycleID)
	if err != nil || id == uuid.Nil || id.String() != cycleID || token == "" {
		return nil, gorm.ErrRecordNotFound
	}

	// One statement keeps visibility, device identity and both facts on
	// the same snapshot across re-raises, classification changes and expiry.
	db := api.RDB.DB(ctx)
	cycles := api.visibleAlarmCycles(ctx, token)(db.Model(&assignmentCycle{}))
	milestones := clause.Table{Name: db.NamingStrategy.TableName("AlarmCycleMilestone")}
	devices := clause.Table{Name: db.NamingStrategy.TableName("Device")}
	// Only the generation scalar for the authorized originator is needed.
	// The replacement journal itself is unavailable to scoped members.
	generation := unitGenerationQuery(db.WithContext(auth.WithClaims(ctx, nil)), "alarm_cycles.originator_id")
	var cycle IncidentCycle
	err = cycles.Select(`alarm_cycles.tenant_id, alarm_cycles.alarm_id, alarm_cycles.alarm_token,
		alarm_cycles.cycle_id, alarm_cycles.originator_id AS device_id,
		(?) AS current_unit_generation, alarm_cycles.alarm_key, alarm_cycles.metric_key,
		alarm_cycles.severity, alarm_cycles.raised_at,
		ack.occurred_at AS acknowledged_at, cleared.occurred_at AS cleared_at`, generation).
		Joins("JOIN ? AS d ON d.tenant_id = alarm_cycles.tenant_id AND d.id = alarm_cycles.originator_id AND d.deleted_at IS NULL", devices).
		Joins(`LEFT JOIN ? AS ack ON ack.tenant_id = alarm_cycles.tenant_id
			AND ack.cycle_id = alarm_cycles.cycle_id AND ack.kind = 'ACK'`, milestones).
		Joins(`LEFT JOIN ? AS cleared ON cleared.tenant_id = alarm_cycles.tenant_id
			AND cleared.cycle_id = alarm_cycles.cycle_id AND cleared.kind = 'CLEAR'`, milestones).
		Where("alarm_cycles.originator_type = ?", entity.TypeDevice).
		Where("alarm_cycles.cycle_id = ?", cycleID).
		Take(&cycle).Error
	if err != nil {
		return nil, err
	}
	cycle.RaisedAt = cycle.RaisedAt.UTC()
	if cycle.AcknowledgedAt != nil {
		*cycle.AcknowledgedAt = cycle.AcknowledgedAt.UTC()
	}
	if cycle.ClearedAt != nil {
		*cycle.ClearedAt = cycle.ClearedAt.UTC()
	}
	return &cycle, nil
}
