// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// actingEnv is an intent that may act on driveFixture's devices.
type actingEnv struct {
	*driveEnv
	offer    IntentExecutionOffer
	enforced bool
}

func actingFixture(t *testing.T, n int) *actingEnv {
	t.Helper()
	d := driveFixture(t, n, FleetSafetyRequest{})
	db := d.api.RDB.DB(d.ctx)
	require.NoError(t, db.AutoMigrate(&IntentExecutionPolicy{}, &IntentOffer{}, &IntentPermit{}, &IntentPermitDevice{}))
	// driveFixture's own operation is not part of these tests.
	_, err := d.api.AbortFleetOperation(d.ctx, "drv", alice.Name)
	require.NoError(t, err)
	return actingOn(t, d)
}

// actingOn lets an intent act on the devices of any fixture whose configuration key is k.
func actingOn(t *testing.T, d *driveEnv) *actingEnv {
	t.Helper()
	d.api.IntentActing = true
	d.api.PrincipalStanding = &reviewersFake{}
	// The interval, dwell and expiry tests read one clock that they move.
	previous := fleetClock
	now := time.Now().UTC()
	d.now = now
	e := &actingEnv{driveEnv: d}
	fleetClock = func() time.Time { return e.now }

	value := "v1"
	spec := intent.Spec{Target: intent.Target{GroupToken: "lamps", GroupVersion: 1}, Class: intent.ClassOptimization,
		Point: intent.Point{ConfigKey: "k"}, Value: intent.Value{ValueType: "STRING", Value: &value},
		Ceiling: intent.Ceiling{MaxDevices: 100}, Reconcile: intent.Reconcile{MinIntervalSeconds: 300, MaxLinesPerReconcile: 50,
			MaxActuationsPerDevicePerDay: 2, ManualDwellSeconds: 3600}}
	doc, err := intent.Canonical(spec)
	require.NoError(t, err)
	digest, err := intent.SpecDigest(spec)
	require.NoError(t, err)
	e.offer = IntentExecutionOffer{IntentID: 7, Epoch: 3, IntentToken: "dim-lamps", Version: 2, ApprovalRound: 1,
		CompilerBuild: intent.CompilerBuild, Spec: string(doc), SpecDigest: digest,
		ApprovalDigest: "sha256:" + strings.Repeat("a", 64), ExpiresAt: now.Add(48 * time.Hour),
		Reviewers: []PrincipalIncarnation{{Principal: "rae", Incarnation: "i1"}}}
	for _, dev := range d.devs {
		e.offer.Members = append(e.offer.Members, int64(dev.ID))
	}
	fence := intentRouteFence
	intentRouteFence = func(*gorm.DB, string) error {
		if e.enforced {
			return ErrDeviceRouteExcluded
		}
		return nil
	}
	t.Cleanup(func() { fleetClock, intentRouteFence = previous, fence })
	return e
}

// reviewersFake is user-management: every reviewer qualifies, unless lost or unreachable.
type reviewersFake struct {
	PrincipalStandingChecker
	lost bool
	err  error
}

func (f *reviewersFake) ApproverIncarnation(context.Context, PrincipalSession, []string) (string, error) {
	return "", errors.New("not asked")
}

func (f *reviewersFake) PrincipalIncarnationStanding(_ context.Context, pairs []PrincipalIncarnation, _ []string) (map[PrincipalIncarnation]bool, error) {
	out := map[PrincipalIncarnation]bool{}
	for _, p := range pairs {
		out[p] = !f.lost
	}
	return out, f.err
}

func (e *actingEnv) reviewers() *reviewersFake { return e.api.PrincipalStanding.(*reviewersFake) }

// another is a second approval of the same intent.
func (e *actingEnv) another(letter string) {
	e.offer.ApprovalDigest = "sha256:" + strings.Repeat(letter, 64)
}

func (e *actingEnv) person(mfa time.Time) context.Context {
	tenant, _ := core.TenantFromContext(e.ctx)
	return auth.WithClaims(e.ctx, &auth.Claims{Username: alice.Name, Tenant: tenant, TokenType: auth.TokenTypeAccess,
		SessionID: "s1", Amr: auth.AmrPasswordOTP(), MfaTime: jwt.NewNumericDate(mfa)})
}

func (e *actingEnv) start(t *testing.T) *IntentExecution {
	t.Helper()
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
	require.NoError(t, err)
	row, err := e.api.OfferIntentExecution(e.ctx, e.offer)
	require.NoError(t, err)
	require.Equal(t, IntentExecutionOffered, row.State)
	row, err = e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
	require.NoError(t, err)
	require.Equal(t, IntentExecutionActive, row.State)
	return row
}

func (e *actingEnv) row(t *testing.T) *IntentExecution {
	t.Helper()
	row, err := e.api.IntentExecution(e.ctx, e.offer.IntentToken)
	require.NoError(t, err)
	return row
}

func TestAnIntentActsOnlyWhenEverySwitchIsOn(t *testing.T) {
	t.Run("instance", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.api.IntentActing = false
		_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
		requireFleetCode(t, err, IntentExecutionUnavailable)
		_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
		requireFleetCode(t, err, IntentExecutionUnavailable)
	})
	t.Run("tenant", func(t *testing.T) {
		e := actingFixture(t, 1)
		policy, err := e.api.IntentExecutionPolicy(e.ctx)
		require.NoError(t, err)
		require.False(t, policy.Enabled, "no row is off")
		_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
		requireFleetCode(t, err, IntentExecutionTenantOff)
	})
	t.Run("intent", func(t *testing.T) {
		e := actingFixture(t, 1)
		_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
		require.NoError(t, err)
		_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
		require.NoError(t, err)
		require.Zero(t, e.row(t).Permit.ID, "an offer is not a permit")
	})
}

func TestAnOfferedIntentStartsOnlyWhileBothSwitchesAreOn(t *testing.T) {
	e := actingFixture(t, 1)
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
	require.NoError(t, err)
	row, err := e.api.OfferIntentExecution(e.ctx, e.offer)
	require.NoError(t, err)
	start := func() error {
		_, err := e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
		return err
	}
	e.api.IntentActing = false
	requireFleetCode(t, start(), IntentExecutionUnavailable)
	e.api.IntentActing = true
	// Only the switch: turning the tenant off properly would also stop the offer.
	turn := func(on bool) {
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(&IntentExecutionPolicy{}).Where("tenant_id = ?", "acme").Update("enabled", on).Error)
	}
	turn(false)
	requireFleetCode(t, start(), IntentExecutionTenantOff)
	turn(true)
	now := e.now
	e.now = e.offer.ExpiresAt
	requireFleetCode(t, start(), IntentExecutionExpired)
	e.now = now
	e.reviewers().lost = true
	require.ErrorContains(t, start(), "no longer qualifies")
	e.reviewers().lost, e.reviewers().err = false, errors.New("unreachable")
	require.Error(t, start(), "an unknown reviewer is not a qualified one")
	require.Equal(t, IntentExecutionOffered, e.row(t).State)
	e.reviewers().err = nil
	require.NoError(t, start())
}

func TestStartNeedsTheExactTermsAndAPresentPerson(t *testing.T) {
	e := actingFixture(t, 1)
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
	require.NoError(t, err)
	row, err := e.api.OfferIntentExecution(e.ctx, e.offer)
	require.NoError(t, err)
	_, err = e.api.StartIntentExecution(e.person(e.now), row.IntentToken, "sha256:other", alice)
	requireFleetCode(t, err, IntentExecutionTermsChanged)
	_, err = e.api.StartIntentExecution(e.person(e.now.Add(-6*time.Minute)), row.IntentToken, row.TermsDigest, alice)
	requireFleetCode(t, err, FleetCodeStepUpRequired)
	e.enforced = true
	_, err = e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
	requireFleetCode(t, err, IntentExecutionClosed)
	e.enforced = false
	e.now = row.ExpiresAt
	_, err = e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
	requireFleetCode(t, err, IntentExecutionExpired)
	require.Equal(t, IntentExecutionOffered, e.row(t).State)
}

func TestAnOfferIsBoundToItsReview(t *testing.T) {
	e := actingFixture(t, 2)
	long := e.offer
	long.ExpiresAt = e.now.Add(90 * 24 * time.Hour)
	e.offer = long
	row := e.start(t)
	require.True(t, row.ExpiresAt.Equal(e.now.Add(maxIntentApproval)), "an approval never outlives seven days")

	other := e.offer
	other.ApprovalDigest = "sha256:" + strings.Repeat("b", 64)
	_, err := e.api.OfferIntentExecution(e.ctx, other)
	requireFleetCode(t, err, intentExecutionConflict)

	forged := e.offer
	forged.Spec = strings.Replace(forged.Spec, `"v1"`, `"v2"`, 1)
	_, err = e.api.OfferIntentExecution(e.ctx, forged)
	requireFleetCode(t, err, FleetCodeInvalidRequest)

	nobody := e.offer
	nobody.Reviewers = nil
	_, err = e.api.OfferIntentExecution(e.ctx, nobody)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
}

// An approval opens one permit, ever, whatever was offered in between.
func TestAnApprovalStartsAnIntentOnce(t *testing.T) {
	e := actingFixture(t, 1)
	first := e.offer
	e.start(t)
	_, err := e.api.StopIntentExecution(e.ctx, first.IntentToken, "bob")
	require.NoError(t, err)
	e.another("b")
	_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
	require.NoError(t, err)
	_, err = e.api.OfferIntentExecution(e.ctx, first)
	requireFleetCode(t, err, IntentExecutionNeedsReview)
	require.Equal(t, []string{IntentExecutionOffered, e.offer.ApprovalDigest}, []string{e.row(t).State, e.row(t).ApprovalDigest})

	// Stopping withdraws terms that only wait.
	row, err := e.api.StopIntentExecution(e.ctx, first.IntentToken, "bob")
	require.NoError(t, err)
	require.Equal(t, first.ApprovalDigest, row.ApprovalDigest)
	require.Equal(t, IntentExecutionStopped, row.State)
}

func TestAPersonCannotTakeOverAnIntentsWave(t *testing.T) {
	e := actingFixture(t, 1)
	req := setReq("w1", e.devs[0].Token)
	req.ConfigSet.Key = "k"
	e.start(t)
	permit := e.row(t).Permit
	req.permit = &permit
	op, err := e.api.CreateFleetOperation(e.ctx, req, "intent:x@1")
	require.NoError(t, err)
	_, err = e.api.StartFleetOperation(e.ctx, "w1", op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
	req.permit = nil
	_, err = e.api.CreateFleetOperation(e.ctx, req, alice.Name)
	requireFleetCode(t, err, FleetCodeConflict)
}

// create asks for a wave directly, past the unlocked look RunIntentWave takes first.
func (e *actingEnv) create(token string, permit IntentPermit) error {
	req := setReq(token, e.devs[0].Token)
	req.ConfigSet.Key, req.permit = "k", &permit
	_, err := e.api.CreateFleetOperation(e.ctx, req, "intent:x@1")
	return err
}

// The create itself asks again, under the tenant's lock.
func TestTheCreateItselfAdmitsTheWave(t *testing.T) {
	e := actingFixture(t, 1)
	permit := e.start(t).Permit
	require.NoError(t, e.create("a", permit))
	requireFleetCode(t, e.create("b", permit), IntentWaveOpen)
	_, err := e.api.abortFleetOperation(e.ctx, "a", "", false)
	require.NoError(t, err)
	requireFleetCode(t, e.create("c", permit), IntentWaveInterval)
	e.now = e.now.Add(time.Hour)
	seedIntentWaves(t, e, intentWavesPerTenantDay-1) // and "a"
	requireFleetCode(t, e.create("d", permit), IntentWaveTenantLimit)
	require.NoError(t, e.api.closeIntentPermitID(e.ctx, permit.ID, IntentExecutionUserStop))
	requireFleetCode(t, e.create("e", permit), IntentExecutionNotActive)
}

func seedIntentWaves(t *testing.T, e *actingEnv, n int) {
	t.Helper()
	for i := range n {
		op := seedExpiryOperation(t, e.api, e.ctx, "old"+string(rune('A'+i/26))+string(rune('a'+i%26)), FleetDispatchAborted, e.now)
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(op).Updates(map[string]any{"driver_protocol": int32(fleetProtocolIntent), "created_at": e.now.Add(-12 * time.Hour)}).Error)
	}
}

func TestPermitsAreListedInOrder(t *testing.T) {
	e := actingFixture(t, 1)
	db := e.api.RDB.DB(e.ctx)
	for _, letter := range []string{"b", "a", "c"} {
		require.NoError(t, db.Create(&IntentPermit{IntentTerms: IntentTerms{IntentToken: letter, ApprovalDigest: letter}}).Error)
	}
	rows, err := e.api.IntentPermits(e.ctx)
	require.NoError(t, err)
	require.Equal(t, "bac", rows[0].IntentToken+rows[1].IntentToken+rows[2].IntentToken)
}

func TestAWaveMadeBeforeTheStopDoesNotStart(t *testing.T) {
	e := actingFixture(t, 1)
	permit := e.start(t).Permit
	require.NoError(t, e.create("late", permit))
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&IntentPermit{ID: permit.ID}).Update("closed_at", e.now).Error)
	op, err := e.api.fleetOperationByToken(e.ctx, "late")
	require.NoError(t, err)
	_, err = e.api.StartFleetOperation(e.ctx, "late", op.ContractDigest, FleetApprover{Name: alice.Name, permit: &permit})
	requireFleetCode(t, err, IntentExecutionNotActive)
}
