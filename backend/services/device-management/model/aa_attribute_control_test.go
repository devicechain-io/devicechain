// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func countAttributeClaimReads(t *testing.T, live *gorm.DB) *atomic.Int64 {
	t.Helper()
	reads := new(atomic.Int64)
	callback := live.Callback().Query()
	const name = "test:attribute_claim_read"
	require.NoError(t, callback.Before("gorm:query").Register(name, func(tx *gorm.DB) {
		if tx.Statement.Schema == nil {
			return
		}
		switch tx.Statement.Schema.ModelType {
		case reflect.TypeFor[ControlClaimHead](), reflect.TypeFor[ControlClaim]():
			reads.Add(1)
		case reflect.TypeFor[EntityGroupMembership](), reflect.TypeFor[EntityGroupFacetRef]():
			// Membership recomputation also queries these tables on the writer.
			// Count the reads issued by the coverage and version readers.
			var pcs [32]uintptr
			frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs[:])])
			for {
				frame, more := frames.Next()
				if strings.HasSuffix(frame.File, "api_control_coverage.go") ||
					strings.HasSuffix(frame.File, "api_attribute_control_version.go") {
					reads.Add(1)
					return
				}
				if !more {
					break
				}
			}
		}
	}))
	t.Cleanup(func() { require.NoError(t, callback.Remove(name)) })
	return reads
}

func TestAttributeJournalWriteDoesNotReadClaimCoverage(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	_, err := api.PlaceControlHold(ctx, groupHold("arid", 1))
	require.NoError(t, err)
	startAttributeJournal(t, api, ctx)
	reads := countAttributeClaimReads(t, api.RDB.Database)
	setSharedClimate(t, api, ctx, "d-humid", "arid")
	require.Zero(t, reads.Load(), "the attribute write must leave claim coverage to the isolated reader")
}

func startAttributeJournal(t *testing.T, api *Api, ctx context.Context) {
	t.Helper()
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}, &ControlClaimEvent{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
}

func finishAttributeJournal(t *testing.T, api *Api, ctx context.Context) []controljournal.Row {
	t.Helper()
	require.NoError(t, api.FlushControlObservations(ctx))
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, api.ControlJournal.Close(closeCtx))
	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Order("inserted_at, effect_id").Find(&rows).Error)
	return rows
}

func TestAttributeJournalCapturesAbsentUnset(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	startAttributeJournal(t, api, ctx)
	id, err := api.ResolveEntityToken(ctx, "device", "d-humid")
	require.NoError(t, err)
	removed, err := api.DeleteEntityAttribute(ctx, "device", "d-humid", "SHARED", "never-written")
	require.NoError(t, err)
	require.False(t, removed)
	generation, exists, err := attributeGeneration(api.RDB.DB(ctx), id, "SHARED", "never-written")
	require.NoError(t, err)
	require.True(t, exists)
	require.Positive(t, generation)
	rows := finishAttributeJournal(t, api, ctx)
	require.Len(t, rows, 1)
	require.Equal(t, "never-written", rows[0].Point)
	require.Equal(t, controljournal.BaselineCommitted, rows[0].Baseline)
	require.Equal(t, control.ActionContinue, rows[0].Action)
}

func TestAttributeJournalDiscardsRolledBackWrite(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	startAttributeJournal(t, api, ctx)
	fail := errors.New("reject commit")
	attributeBeforeCommitHook = func(*gorm.DB) error { return fail }
	t.Cleanup(func() { attributeBeforeCommitHook = nil })
	_, err := api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "d-humid",
		Scope: "SHARED", AttrKey: "climate", ValueType: "STRING", Value: sptr("arid")})
	require.ErrorIs(t, err, fail)
	require.Empty(t, finishAttributeJournal(t, api, ctx))
	var rollups int64
	require.NoError(t, api.RDB.DB(ctx).Model(&ControlClaimEvent{}).Count(&rollups).Error)
	require.Zero(t, rollups)
}

func TestAttributeJournalCapturesForwardAndReversal(t *testing.T) {
	f := newReversalEnv(t, nil, 1)
	controlObservationTables(t, f.api, f.ctx)
	startAttributeJournal(t, f.api, f.ctx)
	f.orig = f.runOriginal(t, "orig", false, true)
	undo, results := f.reverseAndPost(t, f.ctx, revReq("orig", "undo"))
	require.Equal(t, FleetPosted, results[1].Outcome)
	require.Nil(t, f.k(t, f.devs[0]))
	rows := finishAttributeJournal(t, f.api, f.ctx)
	require.Len(t, rows, 2)
	require.NotEqual(t, rows[0].EffectID, rows[1].EffectID)
	for _, row := range rows {
		require.Equal(t, control.KindBulk, row.Kind)
		require.Equal(t, controljournal.StageAttributeObservation, row.Stage)
		require.Equal(t, "k", row.Point)
		require.True(t, strings.HasPrefix(row.EffectID, "fleet/"))
		require.NotEmpty(t, row.Decision.Result)
		require.Equal(t, control.ModeShadow, row.Mode)
		require.Equal(t, control.ActionContinue, row.Action)
		require.Equal(t, controljournal.BaselineCommitted, row.Baseline)
	}
	require.ElementsMatch(t, []string{"fleetop:" + f.orig.Token, "fleetop:" + undo.Token}, []string{rows[0].Writer, rows[1].Writer})
}

func TestAttributeJournalCapturesConfigurationPathsAndScopes(t *testing.T) {
	api, ctx := configTestApi(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "src", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(core.WithSystemContext(ctx)).AutoMigrate(&FacetKey{}))
	declareFacet(t, api, ctx, "k", "STRING")
	setShared(t, api, ctx, "src", "k", AttributeValueString, "source")
	setShared(t, api, ctx, "dev", "k", AttributeValueString, "initial")
	initial := desiredOf(t, api, ctx, "dev").Revision
	controlObservationTables(t, api, ctx)
	startAttributeJournal(t, api, ctx)
	id, err := api.ResolveEntityToken(ctx, "device", "dev")
	require.NoError(t, err)
	expected := map[string]string{}
	recordGeneration := func(path string) {
		gen, exists, err := attributeGeneration(api.RDB.DB(ctx), id, "SHARED", "k")
		require.NoError(t, err)
		require.True(t, exists)
		expected[path] = attributeControlID(id, "SHARED", gen)
	}

	setShared(t, api, ctx, "dev", "k", AttributeValueString, "new")
	recordGeneration("set")
	_, err = api.SetEntityAttribute(ctx, &EntityAttributeSetRequest{EntityType: "device", Entity: "dev", Scope: "SERVER", AttrKey: "k", ValueType: "STRING", Value: sptr("server")})
	require.NoError(t, err)
	removed, err := api.DeleteEntityAttribute(ctx, "device", "dev", "SHARED", "k")
	require.NoError(t, err)
	require.True(t, removed)
	recordGeneration("unset")
	restored, err := api.RestoreDeviceConfiguration(ctx, "dev", initial)
	require.NoError(t, err)
	require.JSONEq(t, `{"k":"initial"}`, restored.Desired.Document)
	recordGeneration("restore")
	copied, err := api.CopyDeviceConfiguration(ctx, "src", "dev", nil)
	require.NoError(t, err)
	require.Equal(t, desiredOf(t, api, ctx, "src").Document, copied.Desired.Document)
	recordGeneration("copy")
	same, err := api.CopyDeviceConfiguration(ctx, "src", "dev", nil)
	require.NoError(t, err)
	require.Equal(t, copied.Desired.Revision, same.Desired.Revision)
	input := []*FacetValueImportRow{{MemberType: "device", Token: "dev", Key: "k", Value: "imported"}}
	preview, err := api.ImportFacetValues(ctx, input, true)
	require.NoError(t, err)
	require.Equal(t, []string{"SET"}, facetOutcomes(preview))
	results, err := api.ImportFacetValues(ctx, input, false)
	require.NoError(t, err)
	require.Equal(t, []string{"SET"}, facetOutcomes(results))
	require.JSONEq(t, `{"k":"imported"}`, desiredOf(t, api, ctx, "dev").Document)
	recordGeneration("import")
	rows := finishAttributeJournal(t, api, ctx)
	actual := map[string]controljournal.Row{}
	for _, row := range rows {
		actual[row.EffectID] = row
	}
	for path, effectID := range expected {
		t.Run(path, func(t *testing.T) {
			row, ok := actual[effectID]
			require.True(t, ok, "missing decision for %s", effectID)
			require.Equal(t, controljournal.StageAttributeObservation, row.Stage)
			require.Equal(t, "k", row.Point)
			require.Equal(t, control.KindDirect, row.Kind)
			require.NotEmpty(t, row.Decision.Result)
			require.Equal(t, control.ModeShadow, row.Mode)
			require.Equal(t, control.ActionContinue, row.Action)
			require.Equal(t, controljournal.BaselineCommitted, row.Baseline)
			delete(actual, effectID)
		})
	}
	require.Empty(t, actual, "unexpected configuration evidence")
}

func TestAttributeControlReaderContainsPanic(t *testing.T) {
	require.Equal(t, control.ReasonReaderPanic, attributeReadFailure(func() error { panic("reader panic") }))
}

func TestAttributeControlVersionRequiresAnUnchangedBracket(t *testing.T) {
	before := attributeControlVersion{at: time.Now(), incarnation: rdb.TenantIncarnation{Known: true}, present: true,
		generation: 7, epoch: 3, protocol: 1, inputs: 6, markers: []attributeScopeMarker{{ID: 2}}, memberships: []uint{11}}
	require.True(t, before.matches(before))
	for name, advance := range map[string]func(*attributeControlVersion){
		"head":        func(v *attributeControlVersion) { v.present = false },
		"generation":  func(v *attributeControlVersion) { v.generation++ },
		"coverage":    func(v *attributeControlVersion) { v.epoch++ },
		"selector":    func(v *attributeControlVersion) { v.inputs++ },
		"rebuild":     func(v *attributeControlVersion) { v.markers = []attributeScopeMarker{{ID: 3}} },
		"membership":  func(v *attributeControlVersion) { v.memberships = nil },
		"incarnation": func(v *attributeControlVersion) { v.incarnation.Epoch = v.at },
	} {
		t.Run(name, func(t *testing.T) {
			after := before
			advance(&after)
			require.False(t, before.matches(after))
		})
	}
}

func TestAttributeControlRollupKeepsSuccessorInSameHour(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}, &rdb.PurgedTenant{}))
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	tenant, _ := core.TenantFromContext(ctx)
	now := time.Now().UTC()
	if now.Sub(now.Truncate(time.Hour)) < 10*time.Second {
		now = now.Add(-10 * time.Second)
	}
	completed := now.Add(-time.Millisecond)
	epoch := completed.Add(-time.Second)
	require.NoError(t, db.Create(&rdb.PurgedTenant{Token: tenant, Epoch: epoch, PlantedAt: epoch, CompletedAt: &completed}).Error)
	for _, incarnation := range []rdb.TenantIncarnation{{Known: true}, {Known: true, Epoch: epoch}} {
		api.bufferCapturedControl(controlObservedEffect{tenant: tenant, path: ControlPathSet,
			stamp: control.Stamp{Class: control.ClassManual}, audit: &AttributeReceipt{controlRows: []controljournal.Row{{
				CapturedAt: now, Incarnation: incarnation, Decision: control.UnknownDecision(control.ReasonTimeout),
			}}}})
	}
	require.NoError(t, api.FlushControlObservations(ctx))
	var row ControlClaimEvent
	require.NoError(t, api.RDB.DB(ctx).Take(&row).Error)
	require.EqualValues(t, 1, row.Effects)
	require.Equal(t, now.Truncate(time.Hour), row.BucketHour.UTC())
}

func TestAttributeJournalKeepsBoundaryEvidenceWhenHoldArrivesLater(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	db := api.RDB.DB(core.WithSystemContext(context.Background()))
	require.NoError(t, db.AutoMigrate(&controljournal.Policy{}, &controljournal.Row{}))
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	api.ControlJournal = controljournal.New(nil, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })

	setSharedClimate(t, api, ctx, "d-humid", "arid")
	_, err = api.PlaceControlHold(ctx, deviceHold("d-humid"))
	require.NoError(t, err)
	require.NoError(t, api.FlushControlObservations(ctx))
	closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, api.ControlJournal.Close(closeCtx))

	var rows []controljournal.Row
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, control.OutcomeUnknown, rows[0].Decision.Result)
	require.Equal(t, control.ReasonWriteBoundaryUnverified, rows[0].Decision.Reason)
	require.Nil(t, rows[0].Decision.Generation)
	require.Empty(t, rows[0].Decision.ClaimToken)
	require.Contains(t, rows[0].EffectID, "attribute/")
}

func TestAttributeObserverReportsUpstreamDropWithUnavailableJournal(t *testing.T) {
	api, ctx, _ := observationFixture(t)
	registry := prometheus.NewRegistry()
	ms := &core.Microservice{FunctionalArea: "device-management"}
	ms.UseMetricsRegistry(registry)
	// The fixture has no journal table, and the upstream worker is parked.
	api.ControlJournal = controljournal.New(ms, api.RDB, controljournal.StageAttributeObservation, nil)
	t.Cleanup(func() { _ = api.ControlJournal.Close(context.Background()) })
	api.controlObserver().queue = make(chan controlObservedEffect, 1)
	stamp := control.Stamp{Class: control.ClassManual, Writer: "principal:tester"}
	api.observeControlEffect(ctx, ControlPathSet, 1, []string{"setpoint"}, stamp)
	api.observeControlEffect(ctx, ControlPathSet, 1, []string{"setpoint"}, stamp)

	families, err := registry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if !strings.HasSuffix(family.GetName(), "control_admission_audit_dropped_total") {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "reason" && label.GetValue() == "queue_full" {
					require.Equal(t, float64(1), metric.GetCounter().GetValue())
					return
				}
			}
		}
	}
	t.Fatal("missing upstream audit drop counter")
}
