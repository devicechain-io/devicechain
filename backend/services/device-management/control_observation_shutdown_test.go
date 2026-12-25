// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
)

// TestTheControlObserverStopsAfterEverythingThatCommits runs the real stopper over a real Api
// with the observer's worker started, and has a request still in flight when the GraphQL server
// begins to drain commit a write to a held device: the last effect the service can make.
//
// Its count must be in control_claim_events when the stopper returns. That holds only if the
// observer is stopped AFTER the GraphQL server has drained (and, by the same line, after the
// bulk-change driver and the inbound consumers, which stop before it) and before the database
// closes. Stopped any earlier, the worker has already made its last flush when the write
// commits, the write is queued for nobody, and an orderly shutdown loses the count.
func TestTheControlObserverStopsAfterEverythingThatCommits(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.WithContext(core.WithSystemContext(t.Context())).AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.DeviceType{}, &model.DeviceCredential{}, &model.DeviceReplacement{},
		&model.DeviceAlias{}, &model.FleetOperationLine{}, &model.FleetOperationEvent{}, &model.DeviceConfigurationRevision{},
		&model.DeviceConfigurationReport{}, &model.DeviceConfigurationState{}, &model.EntityAttribute{}, &model.AttributeGeneration{},
		&model.EntityGroup{}, &model.IssuedGroupToken{}, &model.EntityGroupVersion{}, &model.EntityGroupMembership{},
		&model.EntityGroupFacetRef{}, &model.EntityRelationshipType{}, &model.EntityRelationship{}, &model.StaticMembershipGeneration{},
		&model.PendingOwnershipFact{}, &model.PendingEntityDeletion{}, &model.PendingAlarmEvent{}, &model.Alarm{},
		&model.AlarmSuppressionWindow{}, &model.DetectionRule{}, &model.DeviceProfile{}, &model.DeviceProfileVersion{},
		&model.DeviceProfileActivation{}, &model.AutomationReviewPolicy{}, &model.AutomationReviewPolicyChange{},
		&model.AutomationReviewBreakGlass{}, &model.AutomationReview{}, &model.DetectionRuleScopeRef{},
		&model.ControlClaim{}, &model.ControlClaimHead{}, &model.ControlClaimEvent{}, &controljournal.Row{}, &controljournal.Policy{}))
	require.NoError(t, rdb.CreatePartialUniqueIndex(db, &model.EntityAttribute{}, "uix_entity_attributes_key",
		"tenant_id", "entity_type", "entity_id", "scope", "attr_key"))

	prevApi := Api
	t.Cleanup(func() { Api = prevApi })
	Api = model.NewApi(&rdb.RdbManager{Database: db})
	api := Api

	person := func(name string) context.Context {
		return auth.WithClaims(core.WithTenant(context.Background(), "acme"),
			&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme", Username: name})
	}
	ctx := person("tester")
	_, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	device, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "pump", DeviceTypeToken: "sensor"})
	require.NoError(t, err)

	// A live hold on the device. The SQLite fixture has no isolated claim reader,
	// so its committed observation carries the boundary evidence gap through shutdown.
	now := time.Now().UTC()
	facts := db.WithContext(core.WithTenant(context.Background(), "acme"))
	require.NoError(t, facts.Create(&model.ControlClaimHead{Generation: 1, RequiredProtocol: 1, UpdatedAt: now}).Error)
	hold := model.ControlClaim{Token: uuid.New().String(), HolderKind: model.ControlHolderPrincipal, HolderRef: "principal:holder",
		Purpose: "HOLD", Class: "MANUAL", ScopeKind: string(model.ControlScopeDevice), ScopeRef: strconv.FormatUint(uint64(device.ID), 10),
		Points: datatypes.JSON(`[{"kind":"ALL"}]`), Reason: "service", AcquiredAt: now, LeaseUntil: now.Add(time.Hour),
		MaxUntil: now.Add(24 * time.Hour), AcquiredGeneration: 1, CreatedBy: "holder"}
	require.NoError(t, facts.Create(&hold).Error)

	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.StartControlObservation() // as the service's start does
	t.Cleanup(func() { api.StopControlObservation(context.Background()) })

	committed := false
	_, _, err = runTheStopper(t, func() {
		value := "21"
		_, werr := api.SetEntityAttribute(ctx, &model.EntityAttributeSetRequest{EntityType: "device", Entity: "pump",
			Scope: string(model.AttributeScopeShared), AttrKey: "setpoint", ValueType: string(model.AttributeValueString), Value: &value})
		require.NoError(t, werr, "the fixture: the in-flight write commits")
		committed = true
	})
	require.NoError(t, err)
	require.True(t, committed, "the fixture: a write committed while the GraphQL server drained")

	var events []model.ControlClaimEvent
	require.NoError(t, facts.Where("path = ?", model.ControlPathSet).Find(&events).Error)
	var effects int64
	for _, e := range events {
		require.Equal(t, model.ControlOutcomeUnavailable, e.Outcome)
		effects += e.Effects
	}
	require.Equal(t, int64(1), effects,
		"a write that committed while the service drained was not counted: the observer made its last flush before its producers had stopped")

	var decisions []controljournal.Row
	require.NoError(t, facts.Find(&decisions).Error)
	require.Len(t, decisions, 1)
	require.Equal(t, control.OutcomeUnknown, decisions[0].Decision.Result)
	require.Equal(t, control.ReasonWriteBoundaryUnverified, decisions[0].Decision.Reason)
	require.Equal(t, control.ActionContinue, decisions[0].Action)
	require.Equal(t, controljournal.BaselineCommitted, decisions[0].Baseline)
}
