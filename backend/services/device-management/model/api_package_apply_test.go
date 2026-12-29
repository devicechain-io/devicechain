// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/solutionwire"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The review rig records calls. Concurrent applies need a read-only standing checker.
type packageStanding struct{ *fakePrincipalStanding }

func (s packageStanding) ApproverIncarnation(_ context.Context, who PrincipalSession, _ []string) (string, error) {
	return s.current(who.Principal), nil
}

func packagePlan(t *testing.T) (*Api, context.Context, PackageChange) {
	t.Helper()
	r := newAutomationReviewRig(t, false)
	db := r.api.RDB.DB(r.ctx)
	require.NoError(t, db.AutoMigrate(&PackageReceipt{}))
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX request_key ON package_receipts (tenant_id, request_id)").Error)
	require.NoError(t, rdb.CreateTenantTokenIndex(r.api.RDB.Database, &DetectionRule{}))
	m := &MetricDefinition{DeviceProfileId: r.profile.ID, MetricKey: "temperature", DataType: "DOUBLE", Unit: sql.NullString{String: "°C", Valid: true}}
	m.Token = "thermometer"
	require.NoError(t, db.Create(m).Error)
	_, err := r.api.PublishDeviceProfile(r.ctx, "profile", nil, nil, "before")
	require.NoError(t, err)
	protectReviewRig(t, r, DefaultReviewPolicySettings())
	r.api.PrincipalStanding = packageStanding{&fakePrincipalStanding{}}
	target, err := r.api.AutomationPackageTarget(r.ctx, "profile")
	require.NoError(t, err)
	require.True(t, target.Clean && target.Protected && !target.RuleLimit && target.TakenTokens["r1"])
	require.Len(t, target.Rules, 1)
	require.Len(t, target.Metrics, 1)
	var b solutionwire.DeviceBundle
	require.NoError(t, json.Unmarshal([]byte(solutionBundle), &b))
	plan := PackageChange{Base: target.Base, PackageDigest: reviewHash([]byte(solutionBundle)),
		Measurement: b.Metrics[0], Rule: b.Rules[0]}
	plan.Reviewed, err = plan.Digest()
	require.NoError(t, err)
	return r.api, r.ctx, plan
}

// requireBusy checks for the refusal a caller retries, with no database error behind it.
func requireBusy(t *testing.T, err error) {
	t.Helper()
	var refused *actiongate.Error
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "BUSY", refused.Code)
	require.Empty(t, rdb.SQLState(err))
}

// An ordinary create that PostgreSQL aborts for another writer is not a stale edit, so it keeps
// the database's own error. A package apply answers the same abort with BUSY.
func TestPackageApplyKeepsCreateConflictError(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	aborted := &pgconn.PgError{Code: "40P01"}
	creates := api.RDB.Database.Callback().Create()
	require.NoError(t, creates.Before("gorm:create").Register("test:create_aborted", func(tx *gorm.DB) {
		if tx.Statement.Table == "detection_rules" {
			_ = tx.AddError(aborted)
		}
	}))
	t.Cleanup(func() { _ = creates.Remove("test:create_aborted") })
	_, err := api.CreateDetectionRule(ctx, &DetectionRuleCreateRequest{
		Token: "ordinary", DeviceProfileToken: "profile", Definition: string(plan.Rule.Definition)})
	require.ErrorIs(t, err, aborted)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	requireBusy(t, err)
}

func TestPackageApplyDraft(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	got, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	require.False(t, got.Replayed)
	var rule DetectionRule
	require.NoError(t, api.RDB.DB(ctx).First(&rule, got.RuleId).Error)
	require.Equal(t, plan.Base.ProfileId, rule.DeviceProfileId)
	require.Equal(t, plan.Rule.Token, rule.Token)
	require.JSONEq(t, string(plan.Rule.Definition), string(rule.Definition))
	require.True(t, rule.Enabled)
	target, err := api.AutomationPackageTarget(ctx, "profile")
	require.NoError(t, err)
	require.False(t, target.Clean)
	require.Equal(t, plan.Base.ActivationId, target.Base.ActivationId)
	require.Equal(t, plan.Base.Version, target.Base.Version)
	require.True(t, target.TakenTokens[rule.Token])
	require.NoError(t, api.RDB.DB(ctx).Delete(&rule).Error)
	retry, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	require.True(t, retry.Replayed && retry.Drifted)
	require.Equal(t, got.RuleId, retry.RuleId)
}

func TestPackageApplyPolicy(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	want := DefaultReviewPolicySettings()
	want.Required, want.RequiredApprovals = true, 2
	_, _, err := api.SetAutomationReviewPolicy(ctx, "profile", want)
	require.NoError(t, err)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.Error(t, err)
}

func TestPackageApplyUnit(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	plan.Measurement.Unit = "K"
	var err error
	plan.Reviewed, err = plan.Digest()
	require.NoError(t, err)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.Error(t, err)
}

func TestPackageApplyChangedRequest(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	_, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	plan.Rule.Token = "another"
	plan.Reviewed, err = plan.Digest()
	require.NoError(t, err)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.ErrorIs(t, err, ErrPackageRequestChanged)
}

func TestPackageApplyAtomic(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Exec("CREATE TRIGGER fail_receipt BEFORE INSERT ON package_receipts BEGIN SELECT RAISE(ABORT, 'receipt refused'); END").Error)
	_, err := api.ApplyPackageRule(ctx, "one", plan)
	require.ErrorContains(t, err, "receipt refused")
	var n int64
	require.NoError(t, db.Model(&DetectionRule{}).Where("token = ?", plan.Rule.Token).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, db.Exec("DROP TRIGGER fail_receipt").Error)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
}

func TestPackageApplyRetries(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	var wg sync.WaitGroup
	start := make(chan struct{})
	var results [8]*PackageResult
	var errs [8]error
	for i := range results {
		wg.Go(func() {
			<-start
			results[i], errs[i] = api.ApplyPackageRule(ctx, "one", plan)
		})
	}
	close(start)
	wg.Wait()
	first := 0
	for i, result := range results {
		require.NoError(t, errs[i])
		require.Equal(t, results[0].RuleId, result.RuleId)
		require.False(t, result.Drifted)
		if !result.Replayed {
			first++
		}
	}
	require.Equal(t, 1, first)
}

func TestPackageApplyRefusals(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	changed := plan
	changed.Rule.Token = "different"
	_, err := api.ApplyPackageRule(ctx, "one", changed)
	require.ErrorIs(t, err, ErrPackageRequestChanged)
	seedProfileWithRule(t, api, ctx, "another", plan.Rule.Token, false)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.ErrorContains(t, err, "unused detection rule token")
	other, _ := reviewIdentity("other")
	_, err = api.ApplyPackageRule(other, "one", plan)
	require.ErrorIs(t, err, auth.ErrForbidden)
	claims, _ := auth.ClaimsFromContext(ctx)
	claims.Authorities = []string{string(auth.DeviceRead), string(auth.DeviceWrite)}
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.ErrorIs(t, err, auth.ErrForbidden)
	claims.Authorities = append(claims.Authorities, string(auth.EventRead))
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&MetricDefinition{}).Where("metric_key = ?", "temperature").Update("unit", "K").Error)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.ErrorAs(t, err, new(*rdb.StaleWriteError))
	var receipts []PackageReceipt
	require.NoError(t, db.Find(&receipts).Error)
	require.Empty(t, receipts)
}

func TestPackageDigestBindsMeasurement(t *testing.T) {
	_, _, plan := packagePlan(t)
	plan.Measurement.Key = "another"
	digest, err := plan.Digest()
	require.NoError(t, err)
	require.NotEqual(t, plan.Reviewed, digest)
}

func TestPackageApplyUnprotected(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	require.NoError(t, api.RDB.DB(ctx).Where("device_profile_id = ?", plan.Base.ProfileId).Delete(&AutomationReviewPolicy{}).Error)
	target, err := api.AutomationPackageTarget(ctx, "profile")
	require.NoError(t, err)
	require.False(t, target.Protected)
	plan.Base = target.Base
	plan.Reviewed, err = plan.Digest()
	require.NoError(t, err)
	_, err = api.ApplyPackageRule(ctx, "one", plan)
	require.ErrorAs(t, err, new(*rdb.StaleWriteError))
}

func TestPackageReceiptSamePerson(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	_, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	other, _ := reviewIdentity("another")
	_, err = api.ReplayPackageRule(other, "one", solutionBundle, plan.Reviewed, "profile")
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestPackageReusedActor(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	_, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	api.PrincipalStanding = &fakePrincipalStanding{incarnations: map[string]string{plan.Base.Actor: "replacement"}}
	_, err = api.ReplayPackageRule(ctx, "one", solutionBundle, plan.Reviewed, "profile")
	require.ErrorIs(t, err, auth.ErrForbidden)
}

func TestPackageReplayPolicyDrift(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	_, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	want := DefaultReviewPolicySettings()
	want.Required, want.RequiredApprovals = true, 2
	_, _, err = api.SetAutomationReviewPolicy(ctx, "profile", want)
	require.NoError(t, err)
	replay, err := api.ReplayPackageRule(ctx, "one", solutionBundle, plan.Reviewed, "profile")
	require.NoError(t, err)
	require.True(t, replay.Drifted)
}

func TestPackageReplayOtherContent(t *testing.T) {
	api, ctx, plan := packagePlan(t)
	_, err := api.ApplyPackageRule(ctx, "one", plan)
	require.NoError(t, err)
	_, err = api.CreateDeviceProfile(ctx, &DeviceProfileCreateRequest{Token: "other"})
	require.NoError(t, err)
	_, err = api.ReplayPackageRule(ctx, "one", solutionBundle+" ", plan.Reviewed, "profile")
	require.ErrorIs(t, err, ErrPackageRequestChanged)
	_, err = api.ReplayPackageRule(ctx, "one", solutionBundle, plan.Reviewed, "other")
	require.ErrorIs(t, err, ErrPackageRequestChanged)
	require.NoError(t, api.RDB.DB(ctx).Delete(&DeviceProfile{}, plan.Base.ProfileId).Error)
	replay, err := api.ReplayPackageRule(ctx, "one", solutionBundle, plan.Reviewed, "profile")
	require.NoError(t, err)
	require.True(t, replay.Replayed && replay.Drifted)
}
