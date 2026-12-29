// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// On the migrated schema: eight sends of one request create one rule, and an edit of an
// existing rule or a policy change that starts during an apply waits for it.
func TestPackageApplyPostgres(t *testing.T) {
	mgr := newPostgresRdbManager(t)
	pool, err := mgr.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(12)
	api := NewApi(mgr)
	api.PrincipalStanding = packageStanding{&fakePrincipalStanding{}}
	ctx, _ := reviewIdentityIn(fmt.Sprintf("package-%d", time.Now().UnixNano()), "creator")
	p := seedProfileWithRule(t, api, ctx, "profile", "r1", true)
	m := &MetricDefinition{DeviceProfileId: p.ID, MetricKey: "temperature", DataType: "DOUBLE", Unit: sql.NullString{String: "°C", Valid: true}}
	m.Token = "thermometer"
	require.NoError(t, mgr.DB(ctx).Create(m).Error)
	_, err = api.PublishDeviceProfile(ctx, "profile", nil, nil, "creator")
	require.NoError(t, err)
	policy := DefaultReviewPolicySettings()
	policy.Required = true
	_, _, err = api.SetAutomationReviewPolicy(ctx, "profile", policy)
	require.NoError(t, err)
	target, err := api.AutomationPackageTarget(ctx, "profile")
	require.NoError(t, err)
	require.True(t, target.Clean && target.Protected)
	var b solutionwire.DeviceBundle
	require.NoError(t, json.Unmarshal([]byte(solutionBundle), &b))
	plan := PackageChange{Base: target.Base, PackageDigest: reviewHash([]byte(solutionBundle)), Measurement: b.Metrics[0], Rule: b.Rules[0]}
	plan.Reviewed, err = plan.Digest()
	require.NoError(t, err)

	const sends = 8 // one applies; the other seven and the policy change wait
	sys := mgr.Database.WithContext(core.WithSystemContext(ctx))
	creates := mgr.Database.Callback().Create()
	edited, policed := make(chan error, 1), make(chan error, 1)
	var once sync.Once
	require.NoError(t, creates.After("gorm:create").Register("test:package_receipt", func(tx *gorm.DB) {
		if tx.Statement.Table != "package_receipts" || tx.Error != nil {
			return
		}
		once.Do(func() {
			writer := backendPID(t, tx)
			go func() {
				edited <- mgr.DB(ctx).Model(&DetectionRule{}).Where("token = ?", "r1").Update("name", "edited").Error
			}()
			waitForRowWaiter(t, sys, edited, "rule edit", writer, "UPDATE%detection_rules%")
			go func() {
				stricter := policy
				stricter.RequiredApprovals = 2
				_, _, err := api.SetAutomationReviewPolicy(ctx, "profile", stricter)
				policed <- err
			}()
			// It queues behind the other sends for the same profile row, so its blocker is
			// not the writer and its statement is theirs. All of them waiting is the sign.
			require.Eventually(t, func() bool {
				var waiting int64
				err := sys.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
 AND cardinality(pg_blocking_pids(pid)) > 0 AND query LIKE '%device_profiles%FOR NO KEY UPDATE%'`).Scan(&waiting).Error
				return err == nil && waiting == sends
			}, 4*time.Second, 10*time.Millisecond, "the policy change never waited")
			require.Empty(t, policed)
		})
	}))
	t.Cleanup(func() { _ = creates.Remove("test:package_receipt") })

	results, errs := make([]*PackageResult, sends), make([]error, sends)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range sends {
		wg.Go(func() {
			<-start
			results[i], errs[i] = api.ApplyPackageRule(ctx, "one", plan)
		})
	}
	close(start)
	wg.Wait()
	require.NoError(t, <-edited)
	require.NoError(t, <-policed)
	created := 0
	for i, r := range results {
		require.NoError(t, errs[i])
		require.Equal(t, results[0].RuleId, r.RuleId)
		if !r.Replayed {
			created++
		}
	}
	require.Equal(t, 1, created)
	var rules int64
	require.NoError(t, mgr.DB(ctx).Model(&DetectionRule{}).Count(&rules).Error)
	require.EqualValues(t, 2, rules)

	// The same review under a new request no longer describes the profile.
	_, err = api.ApplyPackageRule(ctx, "two", plan)
	require.ErrorAs(t, err, new(*rdb.StaleWriteError))
}
