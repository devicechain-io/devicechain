// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// TestCompatibilityEvaluationWorker runs in its own process, so the heap
// measurement covers the two Automation workers and their real HTTP client.
// The companion Device Management test drives this binary and owns the fleet.
func TestCompatibilityEvaluationWorker(t *testing.T) {
	url := os.Getenv("DC_IT_INTENT_DM_URL")
	if url == "" {
		t.Skip("run via TestChangedCompatibilityEvaluationOnPostgres in device-management")
	}
	tenant := os.Getenv("DC_IT_INTENT_TENANT")
	require.NotEmpty(t, tenant)
	var largeVersion, loadVersion int32
	var firstID, oldTail, newTail int64
	n, err := fmt.Sscanf(os.Getenv("DC_IT_INTENT_FIXTURE"), "%d,%d,%d,%d,%d",
		&largeVersion, &loadVersion, &firstID, &oldTail, &newTail)
	require.NoError(t, err)
	require.Equal(t, 5, n)

	f := newITFixture(t)
	ctx := auth.WithClaims(core.WithTenant(context.Background(), tenant),
		&auth.Claims{Tenant: tenant, Username: seamPerson, TokenType: auth.TokenTypeAccess})
	require.NoError(t, migrate(ctx, f.asJob(t), f.jobPath, f.msDir))
	manager, err := f.serve(t, f.role, itRuntimePw)
	require.NoError(t, err)
	owner := itOpen(t, f, f.instance, itOwnerPw, f.instance)
	client := deviceManagementClientAt(t, url)
	seam := seamclient.New(*client)
	api := model.NewApi(manager, seam)
	ev := model.NewEvaluator(api, seam)

	largeID := seedCompatibleVersion(t, ctx, api, owner, tenant, "large", largeVersion, intent.MaxCompatibleDevicesPerIntent)
	loadID := seedCompatibleVersion(t, ctx, api, owner, tenant, "load", loadVersion, intent.MaxDevicesPerIntent)
	run := func() model.IntentPlan {
		t.Helper()
		start := time.Now()
		stop := sampleAutomationHeap()
		defer stop()
		type result struct {
			evaluation model.Evaluation
			err        error
		}
		load := make(chan result, 1)
		large, outcome, err := api.AcquireIntent(ctx, tenant, largeID, "compatibility-1")
		require.NoError(t, err)
		require.Equal(t, model.AcquireClaimed, outcome)
		other, outcome, err := api.AcquireIntent(ctx, tenant, loadID, "compatibility-2")
		require.NoError(t, err)
		require.Equal(t, model.AcquireClaimed, outcome)
		go func() {
			evaluation, err := ev.Evaluate(ctx, other)
			load <- result{evaluation, err}
		}()
		evaluation, err := ev.Evaluate(ctx, large)
		elapsed := time.Since(start)
		loaded := <-load
		heap := stop()
		t.Logf("100,000-member evaluation and persistence took %s, peak evaluator heap %d MiB", elapsed, heap>>20)
		require.NoError(t, err)
		require.Equal(t, intent.OutcomeRecorded, evaluation.Outcome, evaluation.Code)
		require.NoError(t, loaded.err)
		require.Equal(t, intent.OutcomeRecorded, loaded.evaluation.Outcome, loaded.evaluation.Code)
		require.LessOrEqual(t, elapsed, 120*time.Second, "changed evaluation budget")
		require.LessOrEqual(t, heap, uint64(192<<20), "two-worker evaluator heap budget")

		var plan model.IntentPlan
		require.NoError(t, manager.DB(ctx).Where("id = ?", evaluation.Result.PlanID).Take(&plan).Error)
		require.EqualValues(t, intent.MaxCompatibleDevicesPerIntent, plan.TargetCount)
		return plan
	}
	members := func() []int64 {
		t.Helper()
		var stored model.IntentRuntime
		require.NoError(t, manager.DB(ctx).Where("intent_id = ?", largeID).Take(&stored).Error)
		ids, err := intent.DecodeMemberSet(stored.LastMemberIds)
		require.NoError(t, err)
		require.Len(t, ids, intent.MaxCompatibleDevicesPerIntent)
		return ids
	}

	run()
	before := members()
	require.Equal(t, firstID, before[0])
	require.Equal(t, oldTail, before[len(before)-1])
	var swap struct{ Swapped bool }
	require.NoError(t, client.Client.Query(ctx, url+"/swap", tenant, "query Swap { swapped }", nil, &swap))
	require.True(t, swap.Swapped)
	require.NoError(t, owner.Exec("UPDATE automation.intent_runtime SET next_due_at = NULL WHERE tenant_id = ?", tenant).Error)
	changed := run()
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, changed.JoinedCount)
	require.Equal(t, sql.NullInt32{Int32: 1, Valid: true}, changed.LeftCount)
	require.EqualValues(t, 1, changed.PlannedLines)
	after := members()
	require.Equal(t, before[:len(before)-1], after[:len(after)-1])
	require.Equal(t, newTail, after[len(after)-1])
}

// Model a version written after a future rollout. All claims and completions
// still run as the real runtime login, and admission stays closed in v1.12.
func seedCompatibleVersion(t *testing.T, ctx context.Context, api *model.Api, owner *gorm.DB,
	tenant, group string, version int32, ceiling int64) int64 {
	t.Helper()
	draft := seamSpec(group, "40")
	in, err := api.Create(ctx, model.CreateRequest{Token: group, Name: group, Spec: draft}, seamPerson)
	require.NoError(t, err)
	spec, err := intent.Parse([]byte(draft))
	require.NoError(t, err)
	spec.Target.GroupVersion = int64(version)
	spec.Ceiling.MaxDevices = ceiling
	doc, err := intent.Canonical(spec)
	require.NoError(t, err)
	digest, err := intent.SpecDigest(spec)
	require.NoError(t, err)
	require.NoError(t, owner.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL search_path TO automation").Error; err != nil {
			return err
		}
		v := model.IntentVersion{
			TenantId: tenant, IntentId: int64(in.ID), Version: 1,
			Spec: string(doc), SpecDigest: digest, SpecSchema: intent.SpecSchema, CompilerBuild: intent.CompilerBuild,
			GroupToken: group, GroupVersion: version, PointKey: spec.Point.ConfigKey, Class: string(spec.Class), PublishedBy: seamPerson,
		}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		return tx.Exec("UPDATE intents SET lifecycle = 'SHADOW', epoch = 1, published_version = 1 WHERE tenant_id = ? AND id = ?",
			tenant, in.ID).Error
	}))
	return int64(in.ID)
}

func sampleAutomationHeap() func() uint64 {
	var peak uint64
	sample := func() {
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		peak = max(peak, m.HeapAlloc)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			sample()
			select {
			case <-tick.C:
			case <-stop:
				sample()
				return
			}
		}
	}()
	return func() uint64 {
		select {
		case <-stop:
		default:
			close(stop)
		}
		<-done
		return peak
	}
}
