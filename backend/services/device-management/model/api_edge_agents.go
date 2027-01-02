// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// EdgeAgent is the last status the edge agent signed in as a gateway device reported.
type EdgeAgent struct {
	TenantId        string `gorm:"primaryKey;size:128"`
	DeviceId        uint   `gorm:"primaryKey;autoIncrement:false"`
	Version         string
	OS              string `gorm:"column:os"`
	Arch            string
	StartedAt       time.Time
	ReportedAt      time.Time
	EverySeconds    int
	BacklogEvents   int64
	BacklogBytes    int64
	DroppedEvents   int64
	CommandsEnabled bool
	WaitingCommands int64
	// StoreId is the agent's command store, empty when the agent takes no commands.
	StoreId string
}

func (EdgeAgent) AuditExempt() bool { return true }

// Overdue reports whether the agent missed its last reports: three intervals without one.
func (a EdgeAgent) Overdue(now time.Time) bool {
	return now.Sub(a.ReportedAt) > 3*time.Duration(min(a.EverySeconds, ota.MaxEdgeStatusSeconds))*time.Second
}

// ApplyEdgeAgentStatus records what an edge agent said about itself at reportedAt. An older report
// than the recorded one changes nothing.
func (api *Api) ApplyEdgeAgentStatus(ctx context.Context, gatewayToken string, s ota.EdgeAgentStatus, reportedAt time.Time) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return core.ErrNoTenant
	}
	token, replacement, valid := messaging.ParseDeviceReportSegment(gatewayToken)
	if !valid {
		return refuseUnknownReporter(gorm.ErrRecordNotFound)
	}
	id, err := api.reportingDeviceId(ctx, token)
	if err != nil {
		return refuseUnknownReporter(err)
	}
	row := EdgeAgent{TenantId: tenant, DeviceId: id, Version: s.Version, OS: s.OS, Arch: s.Arch,
		StartedAt: s.StartedAt.UTC(), ReportedAt: reportedAt.UTC(), EverySeconds: s.EverySeconds,
		BacklogEvents: s.BacklogEvents, BacklogBytes: s.BacklogBytes, DroppedEvents: s.DroppedEvents,
		CommandsEnabled: s.CommandsEnabled, WaitingCommands: s.WaitingCommands, StoreId: s.StoreID}
	var invite bool
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		parent, err := lockEnabledParent(tx, id, "SHARE")
		if err != nil {
			return refuseUnknownReporter(err)
		}
		if parent.Token != token {
			return refuseUnknownReporter(gorm.ErrRecordNotFound)
		}
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "tenant_id"}, {Name: "device_id"}},
			Where: clause.Where{Exprs: []clause.Expression{clause.Lt{
				Column: clause.Column{Table: "edge_agents", Name: "reported_at"}, Value: row.ReportedAt}}},
			UpdateAll: true,
		}).Create(&row)
		if result.Error != nil || result.RowsAffected == 0 || api.EdgeAlarmsWriter == nil {
			return result.Error
		}
		invite = true
		if s.EdgeRules == nil {
			return nil
		}
		return recordEdgeRules(ctx, tx, row, *s.EdgeRules, replacement)
	})
	if err == nil && invite {
		// Best effort after commit. The next heartbeat retries a lost invitation.
		body, err := json.Marshal(ota.EdgePreview{Kind: ota.KindEdgePreview, StartedAt: s.StartedAt,
			GatewayID: id, Until: reportedAt.Add(2 * time.Duration(s.EverySeconds) * time.Second)})
		if err == nil {
			_ = api.EdgeAlarmsWriter.WriteToDevice(ctx, token, messaging.Message{Value: body})
		}
	}
	return err
}

func refuseUnknownReporter(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &ConfigurationReportRefusal{Reason: ReportRejectedUnknownDevice}
	}
	return err
}

// EdgeGateway is a gateway device, how many devices are behind it, and its agent's last status,
// nil when it has not reported any.
type EdgeGateway struct {
	Device  Device
	Devices int64
	Status  *EdgeAgent
}

// EdgeGatewaySearchResults is a page of gateways.
type EdgeGatewaySearchResults struct {
	Results    []EdgeGateway
	Pagination rdb.SearchResultsPagination
}

// EdgeGateways pages the devices that are gateways: an edge agent reported as one, or another
// device is behind it.
func (api *Api) EdgeGateways(ctx context.Context, page rdb.Pagination) (*EdgeGatewaySearchResults, error) {
	devices := make([]Device, 0)
	db, pag := api.RDB.ListOf(ctx, &Device{}, func(q *gorm.DB) *gorm.DB {
		return q.Where("id IN (?) OR id IN (?)",
			api.RDB.DB(ctx).Model(&EdgeAgent{}).Select("device_id"),
			api.RDB.DB(ctx).Model(&Device{}).Select("gateway_id").Where("gateway_id IS NOT NULL"))
	}, page)
	if err := db.Find(&devices).Error; err != nil {
		return nil, err
	}
	out := &EdgeGatewaySearchResults{Results: make([]EdgeGateway, len(devices)), Pagination: pag}
	ids, at := make([]uint, len(devices)), make(map[uint]*EdgeGateway, len(devices))
	for i := range devices {
		out.Results[i].Device = devices[i]
		ids[i], at[devices[i].ID] = devices[i].ID, &out.Results[i]
	}
	if len(ids) == 0 {
		return out, nil
	}
	// A page holds at most rdb.MaxPageSize devices, so the lists below need no chunks.
	var agents []EdgeAgent
	if err := api.RDB.DB(ctx).Where("device_id IN ?", ids).Find(&agents).Error; err != nil {
		return nil, err
	}
	for i := range agents {
		at[agents[i].DeviceId].Status = &agents[i]
	}
	var counts []struct {
		GatewayId uint
		N         int64
	}
	if err := api.RDB.DB(ctx).Model(&Device{}).Select("gateway_id, COUNT(*) AS n").
		Where("gateway_id IN ?", ids).Group("gateway_id").Scan(&counts).Error; err != nil {
		return nil, err
	}
	for _, c := range counts {
		at[c.GatewayId].Devices = c.N
	}
	return out, nil
}

func EdgeAlarmsPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, "DC_EDGE_ALARMS_PREVIEW")
}

// EdgeRuleReport lives beside edge_agents so prepared SELECT * and upserts
// on old connections retain their result shape. Only a matching heartbeat counts.
type EdgeRuleReport struct {
	TenantId     string `gorm:"primaryKey;size:128"`
	DeviceId     uint   `gorm:"primaryKey;autoIncrement:false"`
	ReportedAt   time.Time
	PublishedAt  time.Time
	Replacement  uint
	Installation string
	Epoch        string
	Semantics    int
	Outcome      *ota.EdgeRuleOutcome `gorm:"serializer:json"`
}

func (EdgeRuleReport) AuditExempt() bool { return true }

func recordEdgeRules(ctx context.Context, tx *gorm.DB, row EdgeAgent, rules ota.EdgeRulesStatus, replacement uint) error {
	at, _ := ctx.Value(deviceReportPublishTimeKey{}).(time.Time)
	if rules.GatewayID != row.DeviceId || at.IsZero() || at.After(row.ReportedAt) {
		return nil
	}
	latest, err := latestReportingUnit(tx, row.DeviceId)
	if err != nil {
		return err
	}
	proof := esimReportProof{replacementID: replacement, publishedAt: at}
	if !proof.fromUnitAfter(latest) {
		return nil
	}
	report := EdgeRuleReport{TenantId: row.TenantId, DeviceId: row.DeviceId, ReportedAt: row.ReportedAt,
		PublishedAt: at.UTC(), Replacement: latest.ID, Installation: rules.Installation, Epoch: rules.Epoch,
		Semantics: rules.Semantics, Outcome: rules.Outcome}
	return tx.Clauses(clause.OnConflict{
		Where: clause.Where{Exprs: []clause.Expression{clause.Lt{
			Column: clause.Column{Table: "edge_rule_reports", Name: "published_at"}, Value: report.PublishedAt}}},
		UpdateAll: true,
	}).Create(&report).Error
}

// FreshEdgeRules returns nil for unknown support. Call under the enabled gateway
// lock in the deployment transaction, before pinning the installation and epoch.
func (api *Api) FreshEdgeRules(tx *gorm.DB, id uint, semantics int, clock func() time.Time) (*EdgeRuleReport, error) {
	if api.EdgeAlarmsWriter == nil || semantics <= 0 {
		return nil, nil
	}
	var a EdgeAgent
	hb := tx.Where("device_id = ?", id).Clauses(clause.Locking{Strength: "UPDATE"}).Limit(1).Find(&a)
	if hb.Error != nil || hb.RowsAffected == 0 {
		return nil, hb.Error
	}
	var r EdgeRuleReport
	q := tx.Where("device_id = ? AND reported_at = ?", id, a.ReportedAt).Limit(1).Find(&r)
	if q.Error != nil || q.RowsAffected == 0 || r.Semantics != semantics || r.Installation == "" || r.Epoch == "" {
		return nil, q.Error
	}
	latest, err := latestReportingUnit(tx, id)
	if err != nil || r.Replacement != latest.ID {
		return nil, err
	}
	// Broker publication precedes forwarding, even on redelivery after a backlog.
	now, err := rdb.WallNow(tx, clock)
	if err != nil {
		return nil, err
	}
	a.ReportedAt = r.PublishedAt
	if a.ReportedAt.IsZero() || a.ReportedAt.After(now) || a.Overdue(now) {
		return nil, nil
	}
	return &r, nil
}
