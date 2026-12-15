// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The served owners have no S5 source. Exercise the real closed gate, budget
// lookup and journal here, separately from the live claim-activation drill.
func TestClaimRigShadowInterlocks(t *testing.T) {
	db := journalDB(t)
	require.NoError(t, db.Database.AutoMigrate(&BudgetScope{}))
	const occupied = `{"other":{"Token":"held","Until":"2099-01-01T00:00:00Z"}}`
	require.NoError(t, db.Database.Create(&BudgetScope{TenantId: "east", Scope: "site", Leases: occupied}).Error)
	active := control.Activation{PolicyStamp: control.PolicyStamp{Tenant: "east", Revision: 7},
		Mode: control.ModeShadow, Verified: true}
	stamp := active.PolicyStamp
	stamp.Epoch = 2 // Rule version only. Never install an activation.
	j := &Journal{db: db, queue: make(chan Row, 1)}
	for _, stage := range []Stage{StageCommandDispatch, StageAttributeObservation} {
		for _, tc := range []struct {
			reason control.Reason
			result control.Outcome
		}{
			{control.ReasonNone, control.OutcomeAdmitted},
			{control.ReasonPreconditionFailed, control.OutcomeWouldRefuse},
			{control.ReasonObservationMissing, control.OutcomeWouldDefer},
			{control.ReasonEffectBudgetFull, control.OutcomeWouldDefer},
		} {
			t.Run(string(stage)+"/"+string(tc.reason), func(t *testing.T) {
				row := Row{TenantId: "east", Device: "pump", Point: "run", Stage: stage, EffectID: string(tc.reason)}
				source := func(*gorm.DB, string, string) (control.Interlock, *control.Observation, error) {
					rule := control.Interlock{Version: control.InterlockV1, Policy: stamp,
						Require: &control.Precondition{Fact: "ready", Want: true, MaxAge: time.Minute}}
					if tc.reason == control.ReasonObservationMissing {
						return rule, nil, nil
					}
					if tc.reason == control.ReasonEffectBudgetFull {
						rule.Budget = &control.EffectBudget{Scope: "site", Limit: 1, TTL: time.Minute}
					}
					return rule, &control.Observation{Policy: stamp, Device: "pump", Fact: "ready",
						Value: tc.reason != control.ReasonPreconditionFailed, At: time.Now().Add(-time.Second)}, nil
				}
				require.NoError(t, db.Database.WithContext(core.WithTenant(t.Context(), "east")).Transaction(func(tx *gorm.DB) error {
					evidence, slot := EvaluateInterlock(tx, &row, active, source)
					require.Nil(t, slot)
					require.Equal(t, control.ActionContinue, j.BoundaryFor(&row, active, evidence))
					return nil
				}))
				j.ObserveInterlock(row)
				require.Len(t, j.queue, 1)
				j.persist(t.Context(), "east", []Row{<-j.queue})
				var got Row
				require.NoError(t, db.Database.Where("tenant_id = ? AND stage = ? AND effect_id = ? AND point = ?",
					"east", stage, "interlock/"+row.EffectID, row.Point).Take(&got).Error)
				require.Equal(t, "CHECKED", got.Baseline)
				require.Equal(t, tc.result, got.Decision.Result)
				require.Equal(t, tc.reason, got.Decision.Reason)
				require.Equal(t, control.ModeShadow, got.Mode)
				require.Equal(t, control.ActionContinue, got.Action)
				require.Equal(t, active.Revision, got.PolicyRevision)
				var scopes []BudgetScope
				require.NoError(t, db.Database.Find(&scopes).Error)
				require.Len(t, scopes, 1)
				require.Equal(t, occupied, scopes[0].Leases)
			})
		}
	}
}
