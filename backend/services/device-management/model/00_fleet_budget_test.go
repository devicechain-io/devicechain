// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"
	_ "unsafe" // go:linkname for the journal's private test seam

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Use the same resolver seam as controljournal's budget tests, only in this
// test binary. claimsWriter alone opens the model boundary but leaves the
// journal in SHADOW, where it can never acquire a slot.
//
//go:linkname budgetResolveActionAt github.com/devicechain-io/dc-microservice/controljournal.resolveActionAt
var budgetResolveActionAt func(control.Activation, control.PolicyStamp, control.Decision, time.Time) control.Resolution

func TestFleetBudgetReservationFollowsPostingOutcome(t *testing.T) {
	facetClaimsEnabled = true
	t.Cleanup(func() { facetClaimsEnabled = false })
	stamp := control.PolicyStamp{Tenant: "acme", Epoch: 17, Revision: 3}
	original := budgetResolveActionAt
	t.Cleanup(func() { budgetResolveActionAt = original })
	budgetResolveActionAt = func(active control.Activation, policy control.PolicyStamp, d control.Decision, at time.Time) control.Resolution {
		if active.Verified && active.Mode == control.ModeEnforce && active.PolicyStamp == stamp && policy == stamp && d.Result == control.OutcomeAdmitted {
			return control.Resolution{Mode: control.ModeEnforce, Action: control.ActionContinue}
		}
		return original(active, policy, d, at)
	}

	for _, outcome := range []string{"posted", "unchanged", "refused", "write failure", "release failure"} {
		t.Run(outcome, func(t *testing.T) {
			e := facetFleetFixture(t)
			e.api.RDB.Database = e.api.RDB.Database.Session(&gorm.Session{Logger: logger.Discard})
			other, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: "second", DeviceTypeToken: "sensor"})
			require.NoError(t, err)
			declareFleetFacet(t, e, "score", "LONG")
			if outcome == "unchanged" || outcome == "release failure" {
				_, err := e.api.SetEntityAttribute(e.ctx, &EntityAttributeSetRequest{
					EntityType: "device", Entity: e.dev.Token, Scope: "SHARED", AttrKey: "score", ValueType: "LONG", Value: sptr("3"),
				})
				require.NoError(t, err)
			}
			claimsWriter(t, e)
			require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).AutoMigrate(&controljournal.BudgetScope{}))
			e = startFacetFleet(t, e, facetFleetRequest("budget", "score", "LONG", "3", e.dev.Token, other.Token))
			e.api.interlocks = func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
				return control.Interlock{Version: 1, Policy: stamp,
					Budget: &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}}, nil, nil
			}
			db := e.api.RDB.DB(e.ctx)
			scope := controljournal.BudgetScope{TenantId: stamp.Tenant, Scope: "site", Leases: "{}"}
			require.NoError(t, db.Create(&scope).Error)
			leases := func() map[string]json.RawMessage {
				t.Helper()
				var row controljournal.BudgetScope
				require.NoError(t, db.Where("tenant_id = ? AND scope = ?", stamp.Tenant, "site").Take(&row).Error)
				var held map[string]json.RawMessage
				require.NoError(t, json.Unmarshal([]byte(row.Leases), &held))
				return held
			}

			// Observe the actual acquisition even when the transaction rolls back.
			acquired := false
			failure := errors.New("injected " + outcome)
			require.NoError(t, db.Callback().Update().After("gorm:update").Register("test:fleet_budget", func(tx *gorm.DB) {
				if tx.Statement.Table == scope.TableName() && tx.RowsAffected == 1 {
					if acquired && outcome == "release failure" {
						tx.AddError(failure)
					}
					acquired = true
				}
				if acquired && outcome == "write failure" && tx.Statement.Table == "fleet_operation_lines" {
					tx.AddError(failure)
				}
			}))
			if outcome == "refused" {
				_, err := e.api.DeleteFacetKey(e.ctx, "device", "score")
				require.NoError(t, err)
			}
			result, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
			require.True(t, acquired)
			switch outcome {
			case "write failure", "release failure":
				require.ErrorIs(t, err, failure)
				require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
			case "refused":
				require.NoError(t, err)
				require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: FleetLineFacetUndeclared}, result)
				require.Equal(t, FleetPostingRefused, e.reload(t).Posting)
			case "unchanged":
				require.NoError(t, err)
				require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineFacetUnchanged}, result)
				require.Equal(t, "SKIPPED", e.reload(t).Posting)
			case "posted":
				require.NoError(t, err)
				require.Equal(t, FleetPosted, result.Outcome)
				held := leases()
				require.Len(t, held, 1)
				require.Contains(t, held, fmt.Sprintf("fleet/%d", e.line.ID))
				var second FleetOperationLine
				require.NoError(t, db.Where("operation_id = ? AND ordinal = 2", e.op.ID).First(&second).Error)
				e.line = second
				require.Equal(t, FleetPostResult{Outcome: FleetPostRetry, Code: "CONTROL_DEFERRED"}, e.post(t))
				require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
				require.Equal(t, held, leases())
				return
			}
			require.Empty(t, leases())
		})
	}
}
