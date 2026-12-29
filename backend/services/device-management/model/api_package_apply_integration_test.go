// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// packagePlanPG is packagePlan over the migrated schema, in a tenant of its own.
func packagePlanPG(t *testing.T) (*Api, context.Context, PackageChange) {
	t.Helper()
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
	return api, ctx, plan
}

// On the migrated schema: eight sends of one request create one rule, and an edit of an
// existing rule or a policy change that starts during an apply waits for it.
func TestPackageApplyPostgres(t *testing.T) {
	api, ctx, plan := packagePlanPG(t)
	mgr := api.RDB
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
				stricter := DefaultReviewPolicySettings()
				stricter.Required, stricter.RequiredApprovals = true, 2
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
	_, err := api.ApplyPackageRule(ctx, "two", plan)
	require.ErrorAs(t, err, new(*rdb.StaleWriteError))
}

// requireBusy checks for the refusal a caller retries, with no database error behind it.
func requireBusy(t *testing.T, err error) {
	t.Helper()
	var refused *actiongate.Error
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "BUSY", refused.Code)
	require.Empty(t, rdb.SQLState(err))
}

// Another create holds the token the package wants, uncommitted, when the apply inserts its own.
func TestPackageApplyTokenRacePostgres(t *testing.T) {
	for _, tc := range []struct {
		name, profile string
		createFirst   bool // the create waits for the profile before the apply waits for the token
	}{
		{"same profile, apply waits last", "profile", true},
		{"same profile, create waits last", "profile", false},
		{"other profile", "elsewhere", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx, plan := packagePlanPG(t)
			_, err := api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "elsewhere"})
			require.NoError(t, err)
			sys := api.RDB.DB(core.WithSystemContext(ctx))
			type createKey struct{}
			inserted, proceed := make(chan int64, 1), make(chan struct{})
			created, applied := make(chan error, 1), make(chan error, 1)
			creates := api.RDB.Database.Callback().Create()
			require.NoError(t, creates.After("gorm:create").Register("test:package_token_held", func(tx *gorm.DB) {
				if tx.Statement.Table == "detection_rules" && tx.Statement.Context.Value(createKey{}) != nil {
					inserted <- backendPID(t, tx)
					<-proceed
				}
			}))
			require.NoError(t, creates.Before("gorm:create").Register("test:package_token_wanted", func(tx *gorm.DB) {
				if tc.createFirst && tx.Statement.Table == "detection_rules" && tx.Statement.Context.Value(createKey{}) == nil {
					close(proceed)
					waitForRowWaiter(t, sys, created, "the create", backendPID(t, tx), "SELECT%device_profiles%")
				}
			}))
			t.Cleanup(func() {
				_ = creates.Remove("test:package_token_held")
				_ = creates.Remove("test:package_token_wanted")
			})
			go func() {
				_, err := api.CreateDetectionRule(context.WithValue(ctx, createKey{}, true), &DetectionRuleCreateRequest{
					Token: plan.Rule.Token, DeviceProfileToken: tc.profile, Definition: string(plan.Rule.Definition)})
				created <- err
			}()
			createPID := receiveWithin(t, inserted, "the create's insert")
			go func() {
				_, err := api.ApplyPackageRule(ctx, "one", plan)
				applied <- err
			}()
			if !tc.createFirst {
				waitForRowWaiter(t, sys, applied, "the apply", createPID, "INSERT%detection_rules%")
				close(proceed)
			}
			applyErr, createErr := receiveWithin(t, applied, "the apply"), receiveWithin(t, created, "the create")
			require.True(t, (applyErr == nil) != (createErr == nil), "one of them has the token: %v, %v", applyErr, createErr)
			switch {
			case createErr != nil:
				require.ErrorIs(t, createErr, errDetectionRuleBusy)
			case tc.profile == "profile":
				requireBusy(t, applyErr)
			default:
				require.ErrorIs(t, applyErr, errPackageTokenTaken)
			}
			var rules int64
			require.NoError(t, api.RDB.DB(ctx).Model(&DetectionRule{}).Where("token = ?", plan.Rule.Token).Count(&rules).Error)
			require.EqualValues(t, 1, rules)
		})
	}
}

// A tenant purge that already deleted the profile's rules waits for the profile the apply holds.
func TestPackageApplyPurgePostgres(t *testing.T) {
	api, ctx, change := packagePlanPG(t)
	system := core.WithSystemContext(ctx)
	sys := api.RDB.DB(system)
	plan, err := tenantpurge.Classify(system, sys)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	purged := make(chan error, 1)
	var once sync.Once
	queries := api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:query").Register("test:package_purge", func(tx *gorm.DB) {
		lock, locked := tx.Statement.Clauses["FOR"].Expression.(clause.Locking)
		if tx.Statement.Table != "device_profiles" || !locked || lock.Strength == "SHARE" {
			return
		}
		once.Do(func() {
			go func() {
				_, err := tenantpurge.Sweep(system, sys, plan, change.Base.Tenant, time.Now().UTC().Add(-time.Second), nil)
				purged <- err
			}()
			waitForRowWaiter(t, sys, purged, "the sweep", backendPID(t, tx), "DELETE FROM%")
		})
	}))
	t.Cleanup(func() { _ = queries.Remove("test:package_purge") })
	applied := make(chan error, 1)
	go func() {
		_, err := api.ApplyPackageRule(ctx, "one", change)
		applied <- err
	}()
	requireBusy(t, receiveWithin(t, applied, "the apply"))
	require.NoError(t, receiveWithin(t, purged, "the sweep"))
}

// An apply that cannot take the profile does not speak of a delete.
func TestPackageApplyBusyProfile(t *testing.T) {
	requireBusy(t, packageApplyError(fmt.Errorf("device profile: %w", ErrDeviceProfileBusy)))
	other := errors.New("other")
	require.Equal(t, other, packageApplyError(other))
}
