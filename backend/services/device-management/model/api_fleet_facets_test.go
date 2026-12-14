// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func declareFleetFacet(t *testing.T, e *postEnv, key, valueType string) {
	t.Helper()
	_, err := e.api.SetFacetKey(e.ctx, &FacetKeySetRequest{MemberType: "device", Key: key, ValueType: valueType})
	require.NoError(t, err)
}

func facetFleetRequest(token, key, valueType, value string, devices ...string) *FleetOperationCreateRequest {
	return &FleetOperationCreateRequest{Token: token, Name: token, Kind: FleetKindFacetsSet, DeviceTokens: devices,
		FacetsSet: &FleetFacetsSetIntent{Key: key, ValueType: valueType, Value: value}}
}

func facetFleetFixture(t *testing.T) *postEnv {
	t.Helper()
	e := postFixture(t, "config", false)
	require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).AutoMigrate(&FacetKey{}))
	return e
}

func startFacetFleet(t *testing.T, e *postEnv, req *FleetOperationCreateRequest) *postEnv {
	t.Helper()
	op, err := e.api.CreateFleetOperation(e.ctx, req, "creator")
	require.NoError(t, err)
	op, err = e.api.StartFleetOperation(e.ctx, req.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	var line FleetOperationLine
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", op.ID).Order("ordinal").First(&line).Error)
	out := *e
	out.op, out.line, out.lease.Epoch = op, line, op.ExecutionEpoch
	return &out
}

func TestFacetBulkPlanSealsTypedIntentAndReplaysBeforeResolution(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	db := api.RDB.DB(ctx)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	armed(t)
	declareFleetFacet(t, &postEnv{api: api, ctx: ctx}, "score", "LONG")
	req := facetFleetRequest("f", "score", "LONG", "3.0", " d1 ", "d1", "other1")
	plan, err := api.PlanFleetOperation(ctx, req)
	require.NoError(t, err)
	require.JSONEq(t, `{"key":"score","valueType":"LONG","value":"3"}`, plan.Intent)
	require.Equal(t, 1, plan.Admitted)
	require.Equal(t, 1, plan.Refused)
	require.Equal(t, []FleetPlanRefusal{{Ordinal: 2, Token: "other1", Code: FleetLineTargetNotFound}}, plan.Refusals)
	canonical := facetFleetRequest("f", "score", "LONG", "3", "d1", "other1")
	same, err := api.PlanFleetOperation(ctx, canonical)
	require.NoError(t, err)
	require.Equal(t, plan.RequestDigest, same.RequestDigest)
	require.Equal(t, plan.ContractDigest, same.ContractDigest)
	op, err := api.CreateFleetOperation(ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, int32(2), op.DriverProtocol)
	require.Equal(t, plan.ContractDigest, op.ContractDigest)
	require.NoError(t, db.Where("attr_key = ?", "score").Delete(&FacetKey{}).Error)
	require.NoError(t, db.Where("token = ?", "d1").Delete(&Device{}).Error)
	replayed, err := api.CreateFleetOperation(ctx, canonical, "creator")
	require.NoError(t, err)
	require.Equal(t, op.ID, replayed.ID)
	canonical.FacetsSet.Value = "4"
	_, err = api.CreateFleetOperation(ctx, canonical, "creator")
	requireFleetCode(t, err, FleetCodeConflict)
}

// seedLegacyFacetFleet writes the canonical request and digests the pre-#3917
// writer would have stored, without using this build's admission path.
func seedLegacyFacetFleet(t *testing.T, e *postEnv, req *FleetOperationCreateRequest, intent FleetFacetsSetIntent, ready bool) *FleetOperation {
	t.Helper()
	body, err := ledger.Canonical(intent)
	require.NoError(t, err)
	safety, err := normalizeFleetSafety(req.Safety)
	require.NoError(t, err)
	n := &fleetNormalized{kind: req.Kind, intent: intent, intentJSON: string(body), tokens: req.DeviceTokens, safety: safety}
	n.requestDigest, err = ledger.RequestDigest(ledger.RequestDigestInput{Kind: n.kind, Intent: intent, TargetTokens: n.tokens, Safety: safety})
	require.NoError(t, err)
	plan, err := buildFleetPlan(n, map[string]uint{e.dev.Token: e.dev.ID})
	require.NoError(t, err)
	tenant, _ := core.TenantFromContext(e.ctx)
	op, err := e.api.fleetCreateStepOne(e.ctx, tenant, req, n, plan, "creator")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPlanning, op.Dispatch)
	if ready {
		op, err = e.api.fleetCreateStepTwo(e.ctx, tenant, op, plan, "creator")
		require.NoError(t, err)
	}
	return op
}

func TestFacetBulkReplaysLegacyReadyAndPlanning(t *testing.T) {
	for _, dispatch := range []string{FleetDispatchReady, FleetDispatchPlanning} {
		t.Run(dispatch, func(t *testing.T) {
			e := facetFleetFixture(t)
			raw := facetFleetRequest("legacy", " score ", "LONG", "9007199254740993.0", e.dev.Token)
			declareFleetFacet(t, e, "score", "LONG")
			intent := FleetFacetsSetIntent{Key: "score", ValueType: "LONG", Value: "9007199254740992"}
			op := seedLegacyFacetFleet(t, e, raw, intent, dispatch == FleetDispatchReady)
			replayed, err := e.api.CreateFleetOperation(e.ctx, raw, "creator")
			require.NoError(t, err)
			require.Equal(t, op.ID, replayed.ID)
			require.Equal(t, FleetDispatchReady, replayed.Dispatch)
			require.Equal(t, op.Intent, replayed.Intent)
			require.Equal(t, op.RequestDigest, replayed.RequestDigest)
			var lines int64
			require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperationLine{}).Where("operation_id = ?", op.ID).Count(&lines).Error)
			require.EqualValues(t, 1, lines)
			raw.FacetsSet.Value = "4"
			_, err = e.api.CreateFleetOperation(e.ctx, raw, "creator")
			requireFleetCode(t, err, FleetCodeConflict)
		})
	}
}

func TestFacetBulkCompletesLegacyPlanningWithoutNewConfigurationChecks(t *testing.T) {
	e := facetFleetFixture(t)
	declareFleetFacet(t, e, "k", "JSON")
	req := facetFleetRequest("legacy-json", "k", "JSON", `{"limit":1e400}`, e.dev.Token)
	op := seedLegacyFacetFleet(t, e, req, *req.FacetsSet, false)
	replayed, err := e.api.CreateFleetOperation(e.ctx, req, "creator")
	require.NoError(t, err)
	require.Equal(t, op.ID, replayed.ID)
	require.Equal(t, FleetDispatchReady, replayed.Dispatch)
}

func requireFacetBulkAdmissionRefused(t *testing.T, api *Api, ctx context.Context, req *FleetOperationCreateRequest) {
	t.Helper()
	t.Run("plan", func(t *testing.T) {
		_, err := api.PlanFleetOperation(ctx, req)
		requireFleetCode(t, err, FleetCodeInvalidRequest)
	})
	t.Run("create", func(t *testing.T) {
		_, err := api.CreateFleetOperation(ctx, req, "creator")
		requireFleetCode(t, err, FleetCodeInvalidRequest)
	})
	var count int64
	require.NoError(t, api.RDB.DB(ctx).Model(&FleetOperation{}).Where("token = ?", req.Token).Count(&count).Error)
	require.Zero(t, count, "refusal must not reserve the operation token")
}

func TestFacetBulkAdmitsExactZeroWithLargeExponent(t *testing.T) {
	e := facetFleetFixture(t)
	declareFleetFacet(t, e, "score", "LONG")
	for _, raw := range []string{"0e9223372036854775808", "-0.0e-9223372036854775808", "0x0.0p9223372036854775808"} {
		t.Run(raw, func(t *testing.T) {
			req := facetFleetRequest(raw, "score", "LONG", raw, e.dev.Token)
			plan, err := e.api.PlanFleetOperation(e.ctx, req)
			require.NoError(t, err)
			require.JSONEq(t, `{"key":"score","valueType":"LONG","value":"0"}`, plan.Intent)
			op, err := e.api.CreateFleetOperation(e.ctx, req, "creator")
			require.NoError(t, err)
			require.Equal(t, plan.ContractDigest, op.ContractDigest)
		})
	}
}

func TestFacetBulkRefusesLossyLongAtAdmission(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	armed(t)
	declareFleetFacet(t, &postEnv{api: api, ctx: ctx}, "score", "LONG")
	for _, raw := range []string{"9007199254740993.0", "-9223372036854775809", "3.0000000000000001", "1e-400", "0x0ep-9223372036854775808"} {
		t.Run(raw, func(t *testing.T) {
			requireFacetBulkAdmissionRefused(t, api, ctx, facetFleetRequest(raw, "score", "LONG", raw, "d1"))
		})
	}
	for _, exact := range []string{"9007199254740993", "-9223372036854775808", "9223372036854775807"} {
		plan, err := api.PlanFleetOperation(ctx, facetFleetRequest("exact", "score", "LONG", exact, "d1"))
		require.NoError(t, err)
		var intent FleetFacetsSetIntent
		require.NoError(t, json.Unmarshal([]byte(plan.Intent), &intent))
		require.Equal(t, exact, intent.Value)
	}
}

func TestFacetBulkRefusesNULKeyAtAdmission(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	armed(t)
	requireFacetBulkAdmissionRefused(t, api, ctx, facetFleetRequest("nul-key", "reg\x00ion", "STRING", "north", "d1"))
}

// A NUL an earlier build sealed into an operation can never be stored. Its line is refused,
// terminally, instead of failing in the database on every attempt until the operation pauses.
// A retry that finds the reservation still PLANNING (ready=false) finishes it, through the
// create replay startFacetFleet makes, rather than leaving it to be abandoned.
func TestFacetBulkRefusesSealedNULLineAtPost(t *testing.T) {
	for name, intent := range map[string][2]string{"value": {"region", "north\x00west"}, "key": {"reg\x00ion", "north"}} {
		for _, ready := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/ready=%t", name, ready), func(t *testing.T) {
				p := facetFleetFixture(t)
				declareFleetFacet(t, p, "region", "STRING")
				req := facetFleetRequest("nul", intent[0], "STRING", intent[1], p.dev.Token)
				seedLegacyFacetFleet(t, p, req, *req.FacetsSet, ready)
				e := startFacetFleet(t, p, req)
				capture := &captureAttr{}
				e.api.DeviceAttributePublisher = capture
				require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: FleetLineFacetInvalid}, e.post(t))
				require.Empty(t, capture.events)
				line := e.reload(t)
				require.Equal(t, FleetPostingRefused, line.Posting)
				var n int64
				require.NoError(t, e.api.RDB.DB(e.ctx).Model(&EntityAttribute{}).Where("entity_id = ?", e.dev.ID).Count(&n).Error)
				require.Zero(t, n)
			})
		}
	}
}

// A facets.set line is settled by the server when it posts, so its plans add no open evidence:
// a tenant at its evidence budget can still start one.
func TestFacetBulkStartAddsNoEvidenceExposure(t *testing.T) {
	restoreAdmissionBudgets(t)
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "score", "LONG")
	// The fixture's own config.set operation is RUNNING, but another operation's PLANNED lines
	// never count: only the candidate's plans are projected exposure.
	fleetAdmissionBudgets.tenantEvidenceOpen = 0
	fleetAdmissionBudgets.instanceEvidenceOpen = 0
	e := startFacetFleet(t, p, facetFleetRequest("f", "score", "LONG", "3", p.dev.Token))
	require.Equal(t, FleetDispatchRunning, e.op.Dispatch)
	open, err := fleetEvidenceOpenCount(e.api.RDB.DB(e.ctx), e.op)
	require.NoError(t, err)
	require.Zero(t, open)
}

func TestFacetBulkRefusesNULAtAdmission(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	armed(t)
	declareFleetFacet(t, &postEnv{api: api, ctx: ctx}, "region", "STRING")
	requireFacetBulkAdmissionRefused(t, api, ctx, facetFleetRequest("nul", "region", "STRING", "north\x00west", "d1"))
}

func TestFacetBulkRefusesPaddedKeyEvenWhenBothKeysAreDeclared(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	armed(t)
	e := &postEnv{api: api, ctx: ctx}
	declareFleetFacet(t, e, "region", "STRING")
	declareFleetFacet(t, e, " region ", "STRING")
	requireFacetBulkAdmissionRefused(t, api, ctx, facetFleetRequest("padded", " region ", "STRING", "north", "d1"))
}

func TestFacetBulkRefusesOverflowingJSONForMixedConfigurationTargets(t *testing.T) {
	e := postFixtureWithValueType(t, `{"limit":1}`, false, "JSON")
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, e.api.RDB.Database.AutoMigrate(&FacetKey{}))
	declareFleetFacet(t, e, "k", "JSON")
	_, err := e.api.CreateDeviceType(e.ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err)
	plain, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: "plain", DeviceTypeToken: "plain"})
	require.NoError(t, err)

	req := facetFleetRequest("overflow", "k", "JSON", `{"limits":[{"high":1e400}]}`, plain.Token, e.dev.Token)
	requireFacetBulkAdmissionRefused(t, e.api, e.ctx, req)
	var count int64
	require.NoError(t, db.Model(&EntityAttribute{}).Where("attr_key = ?", "k").Count(&count).Error)
	require.Zero(t, count)

	req.FacetsSet.Value = `{"limits":[{"high":1e300}]}`
	plan, err := e.api.PlanFleetOperation(e.ctx, req)
	require.NoError(t, err)
	require.Equal(t, 2, plan.Admitted)
	require.Zero(t, plan.Refused)
}

func TestFacetBulkPostsOverflowingJSONAsAttributeOnly(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "limits", "JSON")
	const value = `{"limit":1e400}`
	e := startFacetFleet(t, p, facetFleetRequest("attribute-only", "limits", "JSON", value, p.dev.Token))
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	var attr EntityAttribute
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("entity_type = ? AND entity_id = ? AND scope = ? AND attr_key = ?", "device", e.dev.ID, "SHARED", "limits").First(&attr).Error)
	require.Equal(t, value, attr.Value.String)
	require.False(t, e.reload(t).PostedRevision.Valid)
}

func TestFacetBulkRefusesMixedConfigurationMismatchBeforeReservation(t *testing.T) {
	e := facetFleetFixture(t)
	declareFleetFacet(t, e, "k", "LONG")
	_, err := e.api.CreateDeviceType(e.ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err)
	plain, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: "plain", DeviceTypeToken: "plain"})
	require.NoError(t, err)
	req := facetFleetRequest("mixed", "k", "LONG", "3", plain.Token, e.dev.Token)
	_, err = e.api.PlanFleetOperation(e.ctx, req)
	requireFleetCode(t, err, CodeConfigurationValueType)
	_, err = e.api.CreateFleetOperation(e.ctx, req, "creator")
	requireFleetCode(t, err, CodeConfigurationValueType)
	db := e.api.RDB.DB(e.ctx)
	var n int64
	require.NoError(t, db.Model(&FleetOperation{}).Where("token = ?", req.Token).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, db.Model(&EntityAttribute{}).Where("attr_key = ?", "k").Count(&n).Error)
	require.Zero(t, n)
}

func TestFacetBulkRefusesMixedConfigurationSizeBeforeReservation(t *testing.T) {
	e := facetFleetFixture(t)
	declareFleetFacet(t, e, "k", "STRING")
	_, err := e.api.SetDeviceProfileConfigurationDeclaration(e.ctx, "prof", []ConfigurationKey{
		{Key: "k", ValueType: "STRING"}, {Key: "fill", ValueType: "STRING"},
	})
	require.NoError(t, err)
	_, err = e.api.PublishDeviceProfile(e.ctx, "prof", nil, nil, "tester")
	require.NoError(t, err)
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "fill", AttributeValueString, strings.Repeat("x", MaxConfigurationDocumentBytes-12))
	_, err = e.api.CreateDeviceType(e.ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err)
	plain, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: "plain", DeviceTypeToken: "plain"})
	require.NoError(t, err)
	req := facetFleetRequest("oversize", "k", "STRING", "more", plain.Token, e.dev.Token)
	before := countRevisions(t, e.api, e.ctx)
	_, err = e.api.PlanFleetOperation(e.ctx, req)
	requireFleetCode(t, err, CodeConfigurationTooLarge)
	_, err = e.api.CreateFleetOperation(e.ctx, req, "creator")
	requireFleetCode(t, err, CodeConfigurationTooLarge)
	require.Equal(t, before, countRevisions(t, e.api, e.ctx))
	db := e.api.RDB.DB(e.ctx)
	var n int64
	require.NoError(t, db.Model(&FleetOperation{}).Where("token = ?", req.Token).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, db.Model(&EntityAttribute{}).Where("attr_key = ?", "k").Count(&n).Error)
	require.Zero(t, n)
}

func TestFacetBulkStillReadsIntentSealedBeforeAdmissionChecks(t *testing.T) {
	raw := `{"key":"k","valueType":"JSON","value":"{\"limit\":1e400}"}`
	intent, err := fleetFacetsIntentFrom(raw)
	require.NoError(t, err)
	require.Equal(t, FleetFacetsSetIntent{Key: "k", ValueType: "JSON", Value: `{"limit":1e400}`}, intent)
}

func TestFacetBulkPlanRefusesInvalidOrForeignDeclaration(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	declareFleetFacet(t, &postEnv{api: api, ctx: ctx}, "score", "STRING")
	declareFleetFacet(t, &postEnv{api: api, ctx: core.WithTenant(ctx, "other")}, "foreign", "STRING")
	require.NoError(t, api.RDB.DB(ctx).Create(&FacetKey{MemberType: "device", Key: "system", ValueType: "STRING", Source: string(FacetSourceSystem)}).Error)
	for _, tc := range []struct {
		name, key, valueType, value, code string
		wrongArm                          bool
	}{
		{"absent", "absent", "STRING", "x", FleetLineFacetUndeclared, false},
		{"foreign", "foreign", "STRING", "x", FleetLineFacetUndeclared, false},
		{"system", "system", "STRING", "x", FleetLineFacetNotWritable, false},
		{"mismatch", "score", "LONG", "3", FleetLineFacetTypeChanged, false},
		{"blank", "score", "STRING", "  ", FleetCodeInvalidRequest, false},
		{"invalid type", "score", "UNKNOWN", "x", FleetCodeInvalidRequest, false},
		{"invalid JSON", "score", "JSON", "{", FleetCodeInvalidRequest, false},
		{"wrong arm", "score", "STRING", "x", FleetCodeInvalidRequest, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := facetFleetRequest("f", tc.key, tc.valueType, tc.value, "d1")
			if tc.wrongArm {
				req.ConfigSet = setReq("f", "d1").ConfigSet
			}
			_, err := api.PlanFleetOperation(ctx, req)
			requireFleetCode(t, err, tc.code)
		})
	}
}

func TestFacetBulkCreateRefusesMissingActivation(t *testing.T) {
	api, ctx := fleetFixture(t, 1)
	require.NoError(t, api.RDB.Database.AutoMigrate(&FacetKey{}))
	declareFleetFacet(t, &postEnv{api: api, ctx: ctx}, "f", "STRING")
	req := facetFleetRequest("f", "f", "STRING", "yes", "d1")
	_, err := api.PlanFleetOperation(ctx, req)
	require.NoError(t, err, "planning has no effect and can run before activation")
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeNotActivated)
	restore := OpenFleetActivationForTest(func(*gorm.DB) error { return nil })
	defer restore()
	prev := fleetKindExecutable
	fleetKindExecutable = func(kind string) bool { return kind != FleetKindFacetsSet }
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	fleetKindExecutable = prev
	requireFleetCode(t, err, FleetCodeKindNotExecutable)

	const hook = "test:facet-orphan-probe-fails"
	query := api.RDB.Database.Callback().Query()
	require.NoError(t, query.Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "entity_attributes" {
			_ = tx.AddError(errors.New("orphan check unavailable"))
		}
	}))
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeActivationUnverified)
	require.NoError(t, query.Remove(hook))
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(&AttributeGeneration{DeviceId: 9_999_998, Scope: "SHARED", AttrKey: "f", Generation: 1}).Error)
	_, err = api.CreateFleetOperation(ctx, req, "creator")
	requireFleetCode(t, err, FleetCodeNotActivated)
	var n int64
	require.NoError(t, db.Model(&FleetOperation{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestFacetBulkPostCommitsOneSharedEffectAndTerminalEvidence(t *testing.T) {
	legacy := facetFleetFixture(t)
	require.Equal(t, FleetPosted, legacy.post(t).Outcome)
	require.True(t, legacy.reload(t).PostedRevision.Valid)
	declareFleetFacet(t, legacy, "score", "LONG")
	e := startFacetFleet(t, legacy, facetFleetRequest("f", "score", "LONG", "03", legacy.dev.Token))
	db := e.api.RDB.DB(e.ctx)
	_, oldCandidates, oldDrive, err := prevReleaseFleetSelections(db, e.op.Token, time.Now())
	require.NoError(t, err)
	require.Empty(t, oldCandidates)
	require.Empty(t, oldDrive)
	capture := &captureAttr{}
	e.api.DeviceAttributePublisher = capture
	controlObservationTables(t, e.api, e.ctx)
	require.NoError(t, e.api.FlushControlObservations(e.ctx))
	held := plantHold(t, e.api, e.ctx, ControlScopeDevice, controlDeviceScopeRef(e.dev.ID), "principal:holder", pointsAll)
	settled := bulkMetrics.settled.WithLabelValues(string(ledger.SettlementServerApplied), bulkChangeNoBasis)
	before := testutil.ToFloat64(settled)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Equal(t, before+1, testutil.ToFloat64(settled))
	require.Len(t, capture.events, 1)
	require.Equal(t, "score", capture.events[0].AttrKey)
	require.Equal(t, 1, queuedObservations(e.api))
	require.Contains(t, observedOn(t, e.api, e.ctx, ControlPathFleet), "WOULD_REFUSE/MANUAL/"+held.Token+"=1")

	var attr EntityAttribute
	require.NoError(t, db.Where("entity_type = ? AND entity_id = ? AND scope = ? AND attr_key = ?", "device", e.dev.ID, "SHARED", "score").First(&attr).Error)
	require.Equal(t, "3", attr.Value.String)
	require.Equal(t, "LONG", attr.ValueType)
	var head AttributeGeneration
	require.NoError(t, db.Where("device_id = ? AND scope = ? AND attr_key = ?", e.dev.ID, "SHARED", "score").First(&head).Error)
	stamp, stamped := head.Origin()
	require.True(t, stamped)
	require.Equal(t, control.Stamp{Class: control.ClassManual, Writer: control.WriterFleetOpPrefix + e.op.Token}, stamp)

	line := e.reload(t)
	require.Equal(t, string(ledger.SettlementServerApplied), line.Settlement.String)
	require.True(t, line.SettledAt.Valid)
	require.Equal(t, line.PostedAt.Time, line.SettledAt.Time)
	require.False(t, line.PostedRevision.Valid, "the config operation's revision is unrelated")
	require.False(t, line.SettleBy.Valid)
	require.False(t, line.EvidenceRevision.Valid)
	var prior, posted fleetValueImage
	require.NoError(t, json.Unmarshal([]byte(line.Prior.String), &prior))
	require.NoError(t, json.Unmarshal([]byte(line.PostedValue.String), &posted))
	require.False(t, prior.Present)
	require.Positive(t, head.Generation)
	require.Equal(t, fleetValueImage{Present: true, ValueType: "LONG", Value: sptr("3"), Generation: head.Generation}, posted)
	progress, err := e.api.FleetOperationProgressOf(e.ctx, e.op)
	require.NoError(t, err)
	require.Equal(t, &FleetOperationProgress{Posted: 1, ServerApplied: 1}, progress)
	complete, err := e.api.FleetReportCaptureComplete(e.ctx, e.op)
	require.NoError(t, err)
	require.False(t, complete)
	open, err := fleetEvidenceOpenCount(db, e.op)
	require.NoError(t, err)
	require.EqualValues(t, 1, open, "only the legacy config line still holds evidence quota")
	done, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.True(t, done.Dispatched)
	closed, err := e.api.FleetOperationByToken(e.ctx, e.op.Token)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, closed.Evidence)
	_, err = e.api.DeleteDevice(e.ctx, e.dev.Token)
	require.NoError(t, err)
	erased := e.reload(t)
	require.True(t, erased.RedactedAt.Valid)
	require.Equal(t, line.Settlement, erased.Settlement)
	require.False(t, erased.Prior.Valid)
	require.False(t, erased.PostedValue.Valid)
	require.NoError(t, e.api.RetainFleetOperations(e.ctx, closed.ClosedAt.Time.Add(fleetClosedRetention+time.Hour)))
	retained, err := e.api.FleetOperationByToken(e.ctx, e.op.Token)
	require.NoError(t, err)
	require.True(t, retained.LinesPurgedAt.Valid)
}

func TestFacetBulkPostRefusalsLeaveNoEffect(t *testing.T) {
	for _, tc := range []struct {
		name, wantCode string
		change         func(t *testing.T, e *postEnv)
	}{
		{"deleted", FleetLineFacetUndeclared, func(t *testing.T, e *postEnv) {
			ok, err := e.api.DeleteFacetKey(e.ctx, "device", "score")
			require.NoError(t, err)
			require.True(t, ok)
		}},
		{"changed type", FleetLineFacetTypeChanged, func(t *testing.T, e *postEnv) {
			declareFleetFacet(t, e, "score", "STRING")
		}},
		{"became system", FleetLineFacetNotWritable, func(t *testing.T, e *postEnv) {
			require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FacetKey{}).Where("attr_key = ?", "score").Update("source", string(FacetSourceSystem)).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := facetFleetFixture(t)
			declareFleetFacet(t, p, "score", "LONG")
			e := startFacetFleet(t, p, facetFleetRequest("f", "score", "LONG", "3", p.dev.Token))
			tc.change(t, e)
			capture := &captureAttr{}
			e.api.DeviceAttributePublisher = capture
			require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: tc.wantCode}, e.post(t))
			require.Empty(t, capture.events)
			line := e.reload(t)
			require.Equal(t, FleetPostingRefused, line.Posting)
			require.False(t, line.Settlement.Valid)
			generation, _, err := attributeGeneration(e.api.RDB.DB(e.ctx), e.dev.ID, "SHARED", "score")
			require.NoError(t, err)
			require.Zero(t, generation)
		})
	}
}

func TestFacetBulkNoopDoesNotAdvanceOrPublishAndAbortCloses(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "score", "LONG")
	db := p.api.RDB.DB(p.ctx)
	_, err := p.api.SetEntityAttribute(p.ctx, &EntityAttributeSetRequest{
		EntityType: "device", Entity: p.dev.Token, Scope: "SHARED", AttrKey: "score", ValueType: "LONG", Value: sptr("3"),
	})
	require.NoError(t, err)
	e := startFacetFleet(t, p, facetFleetRequest("noop", "score", "LONG", "03", p.dev.Token))
	capture := &captureAttr{}
	p.api.DeviceAttributePublisher = capture
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: FleetLineFacetUnchanged}, e.post(t))
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Empty(t, capture.events)
	require.False(t, e.reload(t).Settlement.Valid)
	gen, _, err := attributeGeneration(db, p.dev.ID, "SHARED", "score")
	require.NoError(t, err)
	require.EqualValues(t, 1, gen)
	_, err = e.api.AbortFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	e = startFacetFleet(t, p, facetFleetRequest("change", "score", "LONG", "4", p.dev.Token))
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	aborted, err := e.api.AbortFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, fleetEvidenceClosedText, aborted.Evidence)
	require.True(t, aborted.ClosedAt.Valid)
}

func TestFacetBulkClaimLossRollsBackAttributeAndVerdict(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "score", "LONG")
	e := startFacetFleet(t, p, facetFleetRequest("f", "score", "LONG", "3", p.dev.Token))
	cancelFromInside(e, "claim")
	t.Cleanup(func() { fleetPostHook = nil })
	capture := &captureAttr{}
	p.api.DeviceAttributePublisher = capture
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Empty(t, capture.events)
	line := e.reload(t)
	require.Equal(t, FleetPostingPlanned, line.Posting)
	require.False(t, line.Settlement.Valid)
	gen, _, err := attributeGeneration(e.api.RDB.DB(e.ctx), p.dev.ID, "SHARED", "score")
	require.NoError(t, err)
	require.Zero(t, gen)
}

func TestFacetBulkConfigurationRefusalRollsBackAndMembershipRecomputes(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "k", "LONG")
	req := facetFleetRequest("conflict", "k", "LONG", "3", p.dev.Token)
	seedLegacyFacetFleet(t, p, req, *req.FacetsSet, true)
	e := startFacetFleet(t, p, req)
	require.Equal(t, FleetPostResult{Outcome: FleetPostRefused, Code: CodeConfigurationValueType}, e.post(t))
	_, exists := attrOf(t, e)
	require.False(t, exists)
	require.False(t, e.reload(t).Settlement.Valid)
	_, err := e.api.AbortFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)

	declareFleetFacet(t, p, "climate", "STRING")
	group, version := publishAridGroup(t, p.api, p.ctx, "arid-devices")
	require.NoError(t, p.api.RegisterGroupVersionForScoping(p.ctx, group.Token, version))
	require.False(t, isMemberOf(t, p.api, p.ctx, "device", p.dev.ID, group.ID, version))
	e = startFacetFleet(t, p, facetFleetRequest("group", "climate", "STRING", " arid ", p.dev.Token))
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	require.True(t, isMemberOf(t, p.api, p.ctx, "device", p.dev.ID, group.ID, version))
}

func TestFacetBulkTakesDeclarationLockBeforeDeviceTry(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "score", "LONG")
	e := startFacetFleet(t, p, facetFleetRequest("f", "score", "LONG", "3", p.dev.Token))
	db := e.api.RDB.Database
	db.Dialector = membershipPostgresDialect{db.Dialector}
	var facetConn gorm.ConnPool
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:facet-bulk-lock", func(tx *gorm.DB) {
		query := tx.Statement.SQL.String()
		if query == "SELECT pg_advisory_xact_lock(?)" {
			require.Equal(t, []any{facetImportLockID("acme", "device", "score")}, tx.Statement.Vars)
			facetConn = tx.Statement.ConnPool
		}
		if strings.Contains(query, "pg_advisory_xact_lock") || strings.Contains(query, "set_config") {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT 1")
			tx.Statement.Vars = nil
		}
	}))
	orig := fleetTryDeviceLock
	t.Cleanup(func() { fleetTryDeviceLock = orig })
	stop := errors.New("stop after observing lock order")
	fleetTryDeviceLock = func(_ context.Context, tx *gorm.DB, _ uint) (bool, error) {
		require.NotNil(t, facetConn, "the device try-lock must come after locking the current declaration")
		require.Equal(t, facetConn, tx.Statement.ConnPool)
		return false, stop
	}
	_, err := e.api.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
	require.ErrorIs(t, err, stop)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
}

func TestFacetBulkPostRefusesDisabledGuardAndStaleLease(t *testing.T) {
	p := facetFleetFixture(t)
	declareFleetFacet(t, p, "score", "LONG")
	e := startFacetFleet(t, p, facetFleetRequest("f", "score", "LONG", "3", p.dev.Token))
	restore := OpenFleetActivationForTest(func(*gorm.DB) error { return ErrFleetOperationNotActivated })
	require.Equal(t, FleetPostNotActivated, e.post(t).Outcome)
	restore()
	_, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	require.Equal(t, FleetPostFenceRefused, e.post(t).Outcome)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
}

// The configuration preview reads in batches: its query count does not grow with the number
// of targets, and its verdict per device is the one the per-device preview gives. A refusal still
// names the device, past many attribute-only and configured devices that pass. Ordinal 1 is the fixture's configured device.
func TestFacetBulkConfigurationPreviewQueriesDoNotScaleWithTargets(t *testing.T) {
	e := facetFleetFixture(t)
	declareFleetFacet(t, e, "k", "STRING")
	_, err := e.api.CreateDeviceType(e.ctx, &DeviceTypeCreateRequest{Token: "plain"})
	require.NoError(t, err)
	queries := func(devices int) (int, error) {
		tokens := []string{e.dev.Token}
		for i := range devices {
			for _, typ := range []string{"sensor", "plain"} {
				token := fmt.Sprintf("%s-%d-%d", typ, devices, i)
				_, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: typ})
				require.NoError(t, err)
				tokens = append(tokens, token)
			}
		}
		n, err := normalizeFleetRequest(facetFleetRequest(fmt.Sprintf("q%d", devices), "k", "STRING", "v", tokens...))
		require.NoError(t, err)
		plan, err := e.api.planNormalized(e.ctx, n)
		require.NoError(t, err)
		count := 0
		name := fmt.Sprintf("test:count-preview-%d", devices)
		db := e.api.RDB.DB(e.ctx)
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register(name, func(*gorm.DB) { count++ }))
		defer func() { require.NoError(t, db.Callback().Query().Remove(name)) }()
		err = previewFleetFacetConfiguration(db, n.intent.(FleetFacetsSetIntent), plan.Lines)
		return count, err
	}
	few, err := queries(1)
	require.NoError(t, err)
	many, err := queries(40)
	require.NoError(t, err)
	require.Equal(t, few, many, "the preview's queries must not grow with the target count")

	// A configured device whose document would exceed the cap is still refused.
	_, err = e.api.SetDeviceProfileConfigurationDeclaration(e.ctx, "prof", []ConfigurationKey{
		{Key: "k", ValueType: "STRING"}, {Key: "fill", ValueType: "STRING"},
	})
	require.NoError(t, err)
	_, err = e.api.PublishDeviceProfile(e.ctx, "prof", nil, nil, "tester")
	require.NoError(t, err)
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "fill", AttributeValueString, strings.Repeat("x", MaxConfigurationDocumentBytes-12))
	_, err = queries(2)
	requireFleetCode(t, err, CodeConfigurationTooLarge)
	require.ErrorContains(t, err, "device at ordinal 1:")
}
