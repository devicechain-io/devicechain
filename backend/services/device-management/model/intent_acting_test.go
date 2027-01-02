// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// actingEnv is an intent that may act on driveFixture's devices. The two PostgreSQL-only reads are
// replaced: the wave takes every reviewed device, and a line finds its device in the state member says.
type actingEnv struct {
	*driveEnv
	offer    IntentExecutionOffer
	stop     string // what the automation area reports; empty confirms the approval
	member   string
	planned  func(IntentExecutionRequest, map[int64]bool) *IntentExecutionPreview
	enforced bool
}

func actingFixture(t *testing.T, n int) *actingEnv {
	t.Helper()
	d := driveFixture(t, n, FleetSafetyRequest{})
	db := d.api.RDB.DB(d.ctx)
	require.NoError(t, db.AutoMigrate(&IntentExecutionPolicy{}, &IntentOffer{}, &IntentPermit{}, &IntentPermitDevice{}, &OutcomeOffer{}))
	// driveFixture's own operation is not part of these tests.
	_, err := d.api.AbortFleetOperation(d.ctx, "drv", alice.Name)
	require.NoError(t, err)
	return actingOn(t, d)
}

// actingOn lets an intent act on the devices of any fixture whose configuration key is k.
func actingOn(t *testing.T, d *driveEnv) *actingEnv {
	t.Helper()
	d.api.IntentActing = true
	d.api.OutcomePreview = true
	d.api.PrincipalStanding = &reviewersFake{}
	// The interval, dwell and expiry tests read one clock that they move.
	previous := fleetClock
	now := time.Now().UTC()
	d.now = now
	e := &actingEnv{driveEnv: d, member: "ELIGIBLE"}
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
	plan, member, fence := planIntentWave, intentMemberNow, intentRouteFence
	e.planned = func(r IntentExecutionRequest, exhausted map[int64]bool) *IntentExecutionPreview {
		out := &IntentExecutionPreview{}
		for _, m := range r.Reviewed {
			if !exhausted[m.DeviceID] {
				out.Wave = append(out.Wave, ExecutionMember{Row: intent.Row{DeviceID: m.DeviceID, Token: m.Token}})
			}
		}
		return out
	}
	planIntentWave = func(_ *Api, _ context.Context, r IntentExecutionRequest, _ string, exhausted map[int64]bool) (*IntentExecutionPreview, error) {
		return e.planned(r, exhausted), nil
	}
	intentMemberNow = func(*Api, *gorm.DB, *IntentPermit, uint, string) (string, error) { return e.member, nil }
	intentRouteFence = func(*gorm.DB, string) error {
		if e.enforced {
			return ErrDeviceRouteExcluded
		}
		return nil
	}
	t.Cleanup(func() {
		fleetClock, planIntentWave, intentMemberNow, intentRouteFence = previous, plan, member, fence
	})
	return e
}

// reviewersFake is user-management: every reviewer qualifies, unless lost or unreachable, and the person who
// started the intent holds every permission a start needs, unless revoked or unanswered.
type reviewersFake struct {
	PrincipalStandingChecker
	lost       bool
	err        error
	revoked    string
	unanswered error
}

func (f *reviewersFake) PrincipalStanding(_ context.Context, principals, authorities []string) (map[string]bool, error) {
	if f.unanswered != nil {
		return nil, f.unanswered
	}
	return map[string]bool{alice.Name: principals[0] == alice.Name && !slices.Contains(authorities, f.revoked)}, nil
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

func (e *actingEnv) run(t *testing.T, want string) *IntentExecution {
	t.Helper()
	code, err := e.api.RunIntentWave(e.ctx, e.row(t).Permit.ID, e.stop)
	require.NoError(t, err)
	require.Equal(t, want, code)
	return e.row(t)
}

func (e *actingEnv) row(t *testing.T) *IntentExecution {
	t.Helper()
	row, err := e.api.IntentExecution(e.ctx, e.offer.IntentToken)
	require.NoError(t, err)
	return row
}

func (e *actingEnv) operation(t *testing.T) *FleetOperation {
	t.Helper()
	op, err := e.api.fleetOperationByToken(e.ctx, e.row(t).Permit.LastWaveToken)
	require.NoError(t, err)
	require.NotNil(t, op)
	return op
}

func (e *actingEnv) lines(t *testing.T) []FleetOperationLine {
	t.Helper()
	var lines []FleetOperationLine
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", e.operation(t).ID).Order("ordinal").Find(&lines).Error)
	return lines
}

// post applies the open wave's first line, as the driver would.
func (e *actingEnv) post(t *testing.T) FleetPostResult {
	t.Helper()
	op := e.operation(t)
	res, err := e.api.PostFleetLine(e.ctx, op.ID, e.lines(t)[0].ID, FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(20 * time.Second)})
	require.NoError(t, err)
	return res
}

// finish settles every line of the open wave.
func (e *actingEnv) finish(t *testing.T, settlement string, first int) {
	t.Helper()
	db := e.api.RDB.DB(e.ctx)
	for i, l := range e.lines(t) {
		s := "CONFIRMED"
		if i < first {
			s = settlement
		}
		require.NoError(t, db.Model(&FleetOperationLine{ID: l.ID}).Updates(map[string]any{"posting": FleetPostingPosted,
			"settlement": s, "posted_at": e.now}).Error)
	}
	require.NoError(t, db.Model(&FleetOperation{ID: e.operation(t).ID}).Updates(map[string]any{
		"dispatch": FleetDispatchDispatched, "evidence": "CLOSED"}).Error)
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
	t.Run("instance turned off later", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.start(t)
		e.run(t, "")
		e.api.IntentActing = false
		require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionUnavailable}, e.post(t))
		lease := e.row(t).Permit.LeaseUntil
		e.run(t, IntentExecutionUnavailable)
		require.Equal(t, []string{IntentExecutionActive, IntentExecutionUnavailable}, []string{e.row(t).State, e.row(t).Permit.LastCode})
		require.Equal(t, lease, e.row(t).Permit.LeaseUntil, "nothing is renewed")
		e.api.IntentActing = true
		e.run(t, IntentWaveOpen)
		require.Equal(t, IntentWaveOpen, e.row(t).Permit.LastCode)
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

func TestTurningTheTenantOffStopsEveryIntentAndRestartsNone(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.run(t, "")
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, false, alice.Name)
	require.NoError(t, err)
	row := e.row(t)
	require.Equal(t, []string{IntentExecutionStopped, IntentExecutionTenantOff}, []string{row.State, row.Permit.StopCode})
	require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)
	_, err = e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
	require.NoError(t, err)
	e.now = e.now.Add(time.Hour)
	e.run(t, IntentExecutionNotActive)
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

func TestAWaveIsAnOrdinaryBoundedBulkChange(t *testing.T) {
	e := actingFixture(t, 3)
	e.start(t)
	e.run(t, "")
	op := e.operation(t)
	require.Equal(t, FleetDispatchRunning, op.Dispatch)
	require.Equal(t, int32(6), op.DriverProtocol, "no v2.0 driver selects this protocol")
	require.Equal(t, "intent:dim-lamps@2", op.Initiator)
	require.Equal(t, alice.Name, op.Grantee, "the person's standing is re-checked by the ordinary lease")
	lease, hold, err := e.api.fleetLease(e.ctx, op)
	require.NoError(t, err)
	require.Empty(t, hold)
	require.NotNil(t, lease)
	require.Equal(t, []int32{1, 1, 1}, []int32{op.MaxPostsPerSecond, op.FailureThreshold.Int32, op.AmbiguityThreshold.Int32})
	var contract FleetOperationContract
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", op.ID).First(&contract).Error)
	require.Equal(t, string(approval.KindIntentStanding), contract.ApprovalKind)
	require.Contains(t, contract.Body, `"kind":"INTENT_STANDING"`)
	stamp, err := fleetLineStampOnTx(e.api.RDB.DB(e.ctx), op)
	require.NoError(t, err)
	require.Equal(t, control.ClassOptimization, stamp.Class)

	require.Equal(t, FleetPosted, e.post(t).Outcome)

	// The alert's count leaves an intent's own wave out.
	sample := fleetGaugeSample{operations: map[string]float64{}, holds: map[string]float64{}}
	require.NoError(t, e.api.sampleFleetTenant(e.ctx, &sample))
	require.Zero(t, sample.intentInitiated)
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

// A person may end an intent's bulk change through the ordinary doors, and nothing else.
func TestAnIntentsWaveIsNeverResumed(t *testing.T) {
	e := actingFixture(t, 2)
	e.start(t)
	e.run(t, "")
	op := e.operation(t)
	_, err := e.api.fleetAutoPause(e.ctx, op.Token, op.ExecutionEpoch, FleetPauseAuthorityRevoked)
	require.NoError(t, err)
	_, err = e.api.ResumeFleetOperation(e.ctx, op.Token, op.ContractDigest, nil, FleetApprover{Name: "bob"})
	requireFleetCode(t, err, FleetCodeInvalidRequest)
	_, err = e.api.PreviewFleetOperationResume(e.ctx, op.Token, nil)
	requireFleetCode(t, err, FleetCodeInvalidRequest)
	_, err = e.api.AbortFleetOperation(e.ctx, op.Token, "bob")
	require.NoError(t, err)
}

func TestWavesAreSpacedAndOneAtATime(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.run(t, "")
	first := e.row(t).Permit.LastWaveToken
	e.now = e.now.Add(time.Hour)
	require.Equal(t, first, e.run(t, IntentWaveOpen).Permit.LastWaveToken, "the first wave is still open")
	e.finish(t, "", 0)
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&IntentPermit{}).Where("1 = 1").Update("last_wave_at", e.now).Error)
	at := e.now
	e.now = at.Add(intentWaveInterval - time.Second)
	e.run(t, IntentWaveInterval)
	e.now = at.Add(intentWaveInterval)
	require.NotEqual(t, first, e.run(t, "").Permit.LastWaveToken)
}

// The approved interval holds when it is longer than fifteen minutes, before the plan and under the lock.
func TestAWaveWaitsForTheApprovedInterval(t *testing.T) {
	e := actingFixture(t, 1)
	spec, err := intent.Parse([]byte(e.offer.Spec))
	require.NoError(t, err)
	spec.Reconcile.MinIntervalSeconds = 3600
	doc, err := intent.Canonical(spec)
	require.NoError(t, err)
	e.offer.Spec = string(doc)
	e.offer.SpecDigest, err = intent.SpecDigest(spec)
	require.NoError(t, err)
	e.start(t)
	permit := e.run(t, "").Permit
	e.finish(t, "", 0)
	at := e.now
	for _, after := range []time.Duration{intentWaveInterval, time.Hour - time.Second} {
		e.now = at.Add(after)
		require.Equal(t, permit.LastWaveToken, e.run(t, IntentWaveInterval).Permit.LastWaveToken)
		requireFleetCode(t, e.create("early", permit), IntentWaveInterval)
	}
	e.now = at.Add(time.Hour)
	require.NotEqual(t, permit.LastWaveToken, e.run(t, "").Permit.LastWaveToken)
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

// A wave that cannot start leaves nothing behind.
func TestAWaveThatCannotStartIsAborted(t *testing.T) {
	e := actingFixture(t, 1)
	db := e.api.RDB.DB(e.ctx)
	for _, name := range []string{"b1", "b2"} {
		seedExpiryOperation(t, e.api, e.ctx, name, FleetDispatchRunning, e.now)
	}
	e.start(t)
	for range 2 {
		_, err := e.api.RunIntentWave(e.ctx, e.row(t).Permit.ID, "")
		require.Error(t, err)
		require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)
		require.Equal(t, []string{IntentExecutionActive, IntentWaveFailed}, []string{e.row(t).State, e.row(t).Permit.LastCode})
		e.now = e.now.Add(time.Hour)
	}
	require.False(t, e.operation(t).StartedAt.Valid)
	require.NoError(t, db.Model(&FleetOperation{}).Where("token IN ?", []string{"b1", "b2"}).Update("dispatch", FleetDispatchAborted).Error)
	e.run(t, "")
}

// A wave that was made but never started changed no plan.
func TestAFailedFirstStartKeepsTheReviewedPlan(t *testing.T) {
	e := actingFixture(t, 1)
	for _, name := range []string{"b1", "b2"} {
		seedExpiryOperation(t, e.api, e.ctx, name, FleetDispatchRunning, e.now)
	}
	e.start(t)
	_, err := e.api.RunIntentWave(e.ctx, e.row(t).Permit.ID, "")
	require.Error(t, err)
	require.NotEmpty(t, e.row(t).Permit.LastWaveToken)
	e.stop = IntentExecutionPlanChanged
	require.Equal(t, IntentExecutionStopped, e.run(t, IntentExecutionPlanChanged).State)
}

// The answer is the permit's, not its last wave's: a started wave stays the reason when a later one fails.
func TestALaterFailedStartKeepsTheIntentActing(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.run(t, "")
	e.finish(t, "", 0)
	e.now = e.now.Add(time.Hour)
	for _, name := range []string{"b1", "b2"} {
		seedExpiryOperation(t, e.api, e.ctx, name, FleetDispatchRunning, e.now)
	}
	_, err := e.api.RunIntentWave(e.ctx, e.row(t).Permit.ID, "")
	require.Error(t, err)
	e.stop = IntentExecutionPlanChanged
	require.Equal(t, IntentExecutionActive, e.run(t, IntentWaveInterval).State)
}

// A person's abort is a stop, whether or not the wave had started.
func TestAPersonsAbortOfAnUnstartedWaveStopsTheIntent(t *testing.T) {
	e := actingFixture(t, 1)
	require.NoError(t, e.create("lost", e.start(t).Permit))
	_, err := e.api.AbortFleetOperation(e.ctx, "lost", "bob")
	require.NoError(t, err)
	row := e.row(t)
	require.Equal(t, []string{IntentExecutionStopped, IntentWaveAborted, "bob"}, []string{row.State, row.Permit.StopCode, row.Permit.ClosedBy})
	e.now = e.now.Add(time.Hour)
	e.run(t, IntentExecutionNotActive)
}

// A crash between the stop and its abort leaves nothing in the next approval's way.
func TestTheSweepAbortsWhatAStoppedPermitLeftOpen(t *testing.T) {
	for _, dispatch := range []string{FleetDispatchReady, FleetDispatchRunning, FleetDispatchPaused} {
		t.Run(dispatch, func(t *testing.T) {
			e := actingFixture(t, 1)
			permit := e.start(t).Permit
			e.run(t, "")
			old := e.operation(t).Token
			db := e.api.RDB.DB(e.ctx)
			require.NoError(t, db.Model(&FleetOperation{}).Where("token = ?", old).Update("dispatch", dispatch).Error)
			sweep := func() string {
				tenants, err := e.api.fleetExpiryTenants(context.Background())
				require.NoError(t, err)
				for _, tenant := range tenants {
					_, err := e.api.ExpireFleetOperations(core.WithTenant(context.Background(), tenant))
					require.NoError(t, err)
				}
				op, err := e.api.fleetOperationByToken(e.ctx, old)
				require.NoError(t, err)
				return op.Dispatch
			}
			require.Equal(t, dispatch, sweep(), "an open permit's wave is left alone")
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { // the abort that follows was lost
				_, err := closeIntentPermits(tx, tx.Where("id = ?", permit.ID), IntentExecutionUserStop, "bob")
				return err
			}))
			e.another("b")
			e.start(t)
			e.now = e.now.Add(intentWaveInterval)
			e.run(t, IntentWaveOpen)
			require.Equal(t, FleetDispatchAborted, sweep())
			e.run(t, "")
		})
	}
}

// A wave whose last answer settled after the pass judged it is judged again where its token would be replaced.
func TestTheCreateItselfJudgesTheLastWave(t *testing.T) {
	for settlement, want := range map[string]string{"FAILED": IntentWaveOpen, "": ""} {
		t.Run("settled "+settlement, func(t *testing.T) {
			e := actingFixture(t, 1)
			e.start(t)
			permit := e.run(t, "").Permit
			e.finish(t, settlement, len(settlement)/len("FAILED"))
			e.now = e.now.Add(time.Hour)
			err := e.create("next", permit)
			if want == "" {
				require.NoError(t, err)
				return
			}
			requireFleetCode(t, err, want)
			require.Equal(t, permit.LastWaveToken, e.row(t).Permit.LastWaveToken, "its evidence stays")
			require.Equal(t, IntentExecutionStopped, e.run(t, FleetPauseFailureThreshold).State)
		})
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

func TestAWaveItsMakerLostIsAborted(t *testing.T) {
	e := actingFixture(t, 1)
	require.NoError(t, e.create("lost", e.start(t).Permit))
	e.run(t, IntentWaveOpen)
	require.Equal(t, FleetDispatchReady, e.operation(t).Dispatch, "its maker may still be starting it")
	e.now = e.now.Add(intentStartGrace + time.Second)
	e.run(t, IntentWaveInterval)
	require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)
}

func TestIntentWavesLeaveHalfTheTenantsDailyBulkChanges(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	seedIntentWaves(t, e, intentWavesPerTenantDay)
	e.run(t, IntentWaveTenantLimit)
	e.now = e.now.Add(24 * time.Hour)
	e.run(t, "")
}

func TestADeviceIsWrittenAtMostItsDailyLimit(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	for i := range 2 {
		e.run(t, "")
		e.finish(t, "", 0)
		// A wave made long before its post counts by the post.
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperation{ID: e.operation(t).ID}).Update("created_at", e.now.Add(-49*time.Hour)).Error)
		e.now = e.now.Add(time.Duration(i+1) * time.Hour)
	}
	// A later permit of the same intent counts what the earlier one wrote.
	require.NoError(t, e.api.closeIntentPermitID(e.ctx, e.row(t).Permit.ID, IntentExecutionUserStop))
	e.another("b")
	e.start(t)
	e.run(t, IntentWaveEmpty)
	e.now = e.now.Add(23 * time.Hour)
	e.run(t, "")
}

// At the post, two earlier posts today refuse the line, whatever the plan thought.
func TestTheDailyLimitIsAskedWhenTheLineIsPosted(t *testing.T) {
	e := actingFixture(t, 1)
	permit := e.start(t).Permit
	e.run(t, "")
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Create(&[]FleetOperationLine{
		{OperationId: 900, Ordinal: 1, Posting: FleetPostingPosted, TargetId: e.lines(t)[0].TargetId, IntentPermitId: sqlInt(permit.ID), PostedAt: sqlTime(e.now.Add(-time.Hour))},
		{OperationId: 901, Ordinal: 1, Posting: FleetPostingPosted, TargetId: e.lines(t)[0].TargetId, IntentPermitId: sqlInt(permit.ID), PostedAt: sqlTime(e.now.Add(-2 * time.Hour))},
	}).Error)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: intentDailyLimit}, e.post(t))
}

func sqlInt(id uint) sql.NullInt64      { return sql.NullInt64{Int64: int64(id), Valid: true} }
func sqlTime(at time.Time) sql.NullTime { return sql.NullTime{Time: at, Valid: true} }

func TestAWaveWithTooManyFailuresStopsTheIntent(t *testing.T) {
	for name, tc := range map[string]struct {
		devices, bad     int
		settlement, stop string
	}{
		"one failure in a small wave": {4, 1, "FAILED", FleetPauseFailureThreshold},
		"one unanswered":              {4, 1, "AMBIGUOUS", FleetPauseAmbiguity},
		"one of twenty unanswered":    {20, 1, "AMBIGUOUS", ""},
		"none":                        {4, 0, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := actingFixture(t, tc.devices)
			e.start(t)
			e.run(t, "")
			e.finish(t, tc.settlement, tc.bad)
			e.now = e.now.Add(time.Hour)
			row := e.run(t, tc.stop)
			if tc.stop == "" {
				require.Equal(t, IntentExecutionActive, row.State)
				return
			}
			require.Equal(t, []string{IntentExecutionStopped, tc.stop}, []string{row.State, row.Permit.StopCode})
			e.now = e.now.Add(time.Hour)
			e.run(t, IntentExecutionNotActive)
		})
	}
	require.Equal(t, []int32{1, 1, 2, 5}, []int32{intentThreshold(1), intentThreshold(19), intentThreshold(20), intentThreshold(50)})
}

// The failure that stopped one approval is not held against the next one, which people gave knowing it.
func TestANewReviewStartsAfresh(t *testing.T) {
	e := actingFixture(t, 4)
	e.start(t)
	e.run(t, "")
	e.finish(t, "FAILED", 1)
	e.now = e.now.Add(time.Hour)
	require.Equal(t, IntentExecutionStopped, e.run(t, FleetPauseFailureThreshold).State)

	e.another("b")
	first, old := e.row(t).Permit.LastWaveToken, e.operation(t).ID
	e.start(t)
	set := func(evidence string) {
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperation{ID: old}).Update("evidence", evidence).Error)
	}
	set(FleetEvidenceOpen)
	require.Empty(t, e.run(t, IntentWaveOpen).Permit.LastWaveToken, "the old wave is only waited for")
	set("CLOSED")
	require.NotEqual(t, first, e.run(t, "").Permit.LastWaveToken)
}

func TestAPausedOrAbortedWaveDecidesTheIntent(t *testing.T) {
	for name, tc := range map[string]struct {
		dispatch, reason, code string
		stops                  bool
	}{
		"authority revoked": {FleetDispatchPaused, FleetPauseAuthorityRevoked, FleetPauseAuthorityRevoked, true},
		"paused by hand":    {FleetDispatchPaused, FleetPauseUser, FleetPauseUser, true},
		"aborted by hand":   {FleetDispatchAborted, "", IntentWaveAborted, true},
	} {
		t.Run(name, func(t *testing.T) {
			e := actingFixture(t, 1)
			e.start(t)
			e.run(t, "")
			require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperation{ID: e.operation(t).ID}).
				Updates(map[string]any{"dispatch": tc.dispatch, "pause_reason": tc.reason}).Error)
			e.now = e.now.Add(time.Hour)
			require.Equal(t, tc.stops, e.run(t, tc.code).State == IntentExecutionStopped)
		})
	}
}

func TestStopHoldsBeforeTheNextLine(t *testing.T) {
	e := actingFixture(t, 2)
	e.start(t)
	e.run(t, "")
	// Stop alone, without the abort that follows it: the permission is what holds.
	require.NoError(t, e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error {
		_, err := closeIntentPermits(tx, tx.Where("intent_token = ?", "dim-lamps"), IntentExecutionUserStop, "bob")
		return err
	}))
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionNotActive}, e.post(t))
	var writes int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&EntityAttribute{}).Where("attr_key = ?", "k").Count(&writes).Error)
	require.Zero(t, writes)

	row, err := e.api.StopIntentExecution(e.ctx, "dim-lamps", "bob")
	require.NoError(t, err)
	require.Equal(t, []string{IntentExecutionStopped, "bob"}, []string{row.State, row.Permit.ClosedBy})
}

func TestStopAbortsTheOpenWave(t *testing.T) {
	e := actingFixture(t, 2)
	e.start(t)
	e.run(t, "")
	_, err := e.api.StopIntentExecution(e.ctx, "dim-lamps", "bob")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)

	// The same approval does not start it again.
	row := e.row(t)
	_, err = e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
	requireFleetCode(t, err, intentExecutionConflict)
	_, err = e.api.OfferIntentExecution(e.ctx, e.offer)
	requireFleetCode(t, err, IntentExecutionNeedsReview)
}

func TestEveryLineAsksAgain(t *testing.T) {
	for _, code := range []string{"CONTROL_HOLD", "CONTROL_CLAIM", "CLAIM_UNKNOWN", "MANUAL_DWELL", "IN_SYNC", "NOT_A_MEMBER"} {
		t.Run(code, func(t *testing.T) {
			e := actingFixture(t, 1)
			e.start(t)
			e.run(t, "")
			e.member = code
			require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: code}, e.post(t))
			failed, err := fleetFailureCount(e.api.RDB.DB(e.ctx), e.operation(t))
			require.NoError(t, err)
			require.Zero(t, failed, "a respected hold is not a failure")
		})
	}
	t.Run("expired", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.start(t)
		e.run(t, "")
		e.now = e.offer.ExpiresAt
		until := e.now.Add(time.Minute)
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(&intentPermitRuntime{}).Where("1 = 1").Update("lease_until", until).Error)
		require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionExpired}, e.post(t))
	})
	t.Run("the tenant began to enforce claims", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.start(t)
		e.run(t, "")
		enforceClaims(t, e)
		if control.Enforced && ownFixture == nil {
			// This build has no owner to finish the activation with, so the line only waits.
			require.NotEqual(t, FleetPosted, e.post(t).Outcome)
			return
		}
		require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionClosed}, e.post(t))
	})
}

// enforceClaims activates ENFORCE for the fixture's tenant, as its operator would.
func enforceClaims(t *testing.T, e *actingEnv) {
	t.Helper()
	require.NoError(t, e.api.RDB.DB(core.WithSystemContext(e.ctx)).AutoMigrate(&controlProjection{}, &controlOwner{}, &controlRelease{},
		&controljournal.ActivationStage{}, &controljournal.ActivationUndo{}, &controljournal.ActivationAbort{}, &controljournal.DeliveryHold{},
		&ControlClaimHead{}, &rdb.PurgedTenant{}, &holdIntent{}))
	forceClaimsWriter(t, "acme")
	activateFixture(t, e.api, e.ctx, 17, 3, control.ModeEnforce)
}

func TestAnEnforcingTenantIsRefused(t *testing.T) {
	t.Run("start", func(t *testing.T) {
		e := actingFixture(t, 1)
		_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
		require.NoError(t, err)
		row, err := e.api.OfferIntentExecution(e.ctx, e.offer)
		require.NoError(t, err)
		e.enforced = true
		_, err = e.api.StartIntentExecution(e.person(e.now), row.IntentToken, row.TermsDigest, alice)
		requireFleetCode(t, err, IntentExecutionClosed)
		require.Equal(t, IntentExecutionOffered, e.row(t).State)
	})
	e := actingFixture(t, 1)
	e.start(t)
	e.enforced = true
	row := e.run(t, IntentExecutionClosed)
	require.Empty(t, row.Permit.LastWaveToken)
	require.Equal(t, IntentExecutionActive, row.State, "it waits, visibly, and acts again only when the tenant observes")
	require.Equal(t, IntentExecutionClosed, row.Permit.LastCode)
}

// Whatever automation reports, or the reviewers' standing, closes the permit.
func TestAnApprovalThatNoLongerStandsClosesThePermit(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*actingEnv)
		code   string
	}{
		"withdrawn":     {func(e *actingEnv) { e.stop = IntentExecutionWithdrawn }, IntentExecutionWithdrawn},
		"plan changed":  {func(e *actingEnv) { e.stop = IntentExecutionPlanChanged }, IntentExecutionPlanChanged},
		"reviewer lost": {func(e *actingEnv) { e.reviewers().lost = true }, IntentExecutionReviewerLost},
		"expired":       {func(e *actingEnv) { e.now = e.offer.ExpiresAt }, IntentExecutionExpired},
	} {
		t.Run(name, func(t *testing.T) {
			e := actingFixture(t, 1)
			e.start(t)
			tc.change(e)
			row := e.run(t, tc.code)
			require.Equal(t, []string{IntentExecutionStopped, tc.code}, []string{row.State, row.Permit.StopCode})
			require.Empty(t, row.Permit.LastWaveToken)
			var devices int64
			require.NoError(t, e.api.RDB.DB(e.ctx).Model(&IntentPermitDevice{}).Count(&devices).Error)
			require.Zero(t, devices)
		})
	}
	t.Run("the intent's own wave changes the plan", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.start(t)
		e.run(t, "")
		e.stop = IntentExecutionPlanChanged
		require.Equal(t, IntentExecutionActive, e.run(t, IntentWaveOpen).State)
	})
	t.Run("a reviewer lost between two waves", func(t *testing.T) {
		e := actingFixture(t, 1)
		e.start(t)
		e.run(t, "")
		e.reviewers().lost = true
		require.Equal(t, IntentExecutionStopped, e.run(t, IntentExecutionReviewerLost).State)
		require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)
	})
}

// Each permission a start needs is needed at every confirmation, before the first wave and during one.
func TestAnIntentStopsWhenItsStarterLosesAPermission(t *testing.T) {
	for _, authority := range []auth.Authority{auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate} {
		for name, acting := range map[string]bool{"before the first wave": false, "during a wave": true} {
			t.Run(string(authority)+" "+name, func(t *testing.T) {
				e := actingFixture(t, 1)
				e.start(t)
				if acting {
					e.run(t, "")
				}
				e.reviewers().revoked = string(authority)
				row := e.run(t, FleetPauseAuthorityRevoked)
				require.Equal(t, []string{IntentExecutionStopped, FleetPauseAuthorityRevoked}, []string{row.State, row.Permit.StopCode})
				if acting {
					require.Equal(t, FleetDispatchAborted, e.operation(t).Dispatch)
				}
				e.reviewers().revoked = ""
				e.run(t, IntentExecutionNotActive)
			})
		}
	}
}

func TestAnUnansweredStarterCheckRenewsAndClosesNothing(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	before := e.run(t, "")
	e.now = e.now.Add(time.Minute)
	e.reviewers().unanswered = errors.New("unreachable")
	_, err := e.api.RunIntentWave(e.ctx, before.Permit.ID, "")
	require.Error(t, err)
	after := e.row(t)
	require.Equal(t, IntentExecutionActive, after.State)
	require.True(t, before.Permit.LeaseUntil.Equal(*after.Permit.LeaseUntil), "the lease was renewed without an answer")
	e.reviewers().unanswered = nil
	require.True(t, e.run(t, IntentWaveOpen).Permit.LeaseUntil.After(*before.Permit.LeaseUntil))
}

// The driver of an intent's wave asks for the permission to let intents act too.
func TestAnIntentsWaveIsDispatchedUnderEveryStartPermission(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.run(t, "")
	op := e.operation(t)
	var contract FleetOperationContract
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", op.ID).First(&contract).Error)
	require.Equal(t, "intent:actuation-policy device:write fleet:operate", contract.Authorities.String)

	e.reviewers().unanswered = errors.New("unreachable")
	res, err := e.api.DriveFleetOperation(e.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, FleetHoldAuthorityUnavailable, res.Hold)
	require.Zero(t, res.Posted)

	e.reviewers().unanswered, e.reviewers().revoked = nil, string(auth.IntentActuationPolicy)
	res, err = e.api.DriveFleetOperation(e.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, FleetPauseAuthorityRevoked, res.Paused)
	require.Zero(t, res.Posted)
	e.reviewers().revoked = "" // The pause alone ends the permit.
	require.Equal(t, IntentExecutionStopped, e.run(t, FleetPauseAuthorityRevoked).State)
}

// With nobody to confirm the approval, posting stops by itself.
func TestAPermitPostsOnlyWhileItIsConfirmed(t *testing.T) {
	e := actingFixture(t, 2)
	row := e.start(t)
	require.Nil(t, row.Permit.LeaseUntil, "a start alone posts nothing")
	require.Equal(t, IntentExecutionUnconfirmed, row.Permit.LastCode)
	e.run(t, "")
	e.now = e.now.Add(intentPermitLease - time.Second)
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	e.now = e.now.Add(time.Second)
	post := func() FleetPostResult {
		op := e.operation(t)
		res, err := e.api.PostFleetLine(e.ctx, op.ID, e.lines(t)[1].ID, FleetLease{Epoch: op.ExecutionEpoch, Grantee: op.Grantee, Deadline: time.Now().Add(20 * time.Second)})
		require.NoError(t, err)
		return res
	}
	e.reviewers().err = errors.New("unreachable")
	_, err := e.api.RunIntentWave(e.ctx, row.Permit.ID, "")
	require.Error(t, err)
	require.Equal(t, IntentExecutionActive, e.row(t).State, "unknown is not lost: nothing is renewed and nothing is closed")
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: intentPermitLapsed}, post())
}

// The statement that marks a line posted asks for itself: a lease that ends after the gate stops the post.
func TestTheClaimItselfNeedsThePermit(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.run(t, "")
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "claim" {
			e.now = e.now.Add(intentPermitLease)
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	require.Equal(t, FleetPostingPlanned, e.lines(t)[0].Posting)
	var writes int64
	require.NoError(t, e.api.RDB.DB(e.ctx).Model(&EntityAttribute{}).Where("attr_key = ?", "k").Count(&writes).Error)
	require.Zero(t, writes)
}

// A wave of a stopped permit never writes, though the intent acts again under another.
func TestAStoppedWaveStaysStoppedUnderTheNextApproval(t *testing.T) {
	e := actingFixture(t, 1)
	permit := e.start(t).Permit
	e.run(t, "")
	old, line := e.operation(t), e.lines(t)[0]
	require.NoError(t, e.api.RDB.DB(e.ctx).Transaction(func(tx *gorm.DB) error { // the abort that follows was lost
		_, err := closeIntentPermits(tx, tx.Where("id = ?", permit.ID), IntentExecutionUserStop, "bob")
		return err
	}))
	e.another("b")
	e.start(t)
	e.run(t, IntentWaveOpen)
	res, err := e.api.PostFleetLine(e.ctx, old.ID, line.ID, FleetLease{Epoch: old.ExecutionEpoch, Grantee: old.Grantee, Deadline: time.Now().Add(20 * time.Second)})
	require.NoError(t, err)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: IntentExecutionNotActive}, res)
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

// The token of a reviewed device now names another one.
func TestAReusedTokenIsNotTheReviewedDevice(t *testing.T) {
	e := actingFixture(t, 2)
	e.offer.Members = e.offer.Members[:1]
	e.start(t)
	plan := e.planned
	e.planned = func(r IntentExecutionRequest, x map[int64]bool) *IntentExecutionPreview {
		db := e.api.RDB.DB(e.ctx)
		require.NoError(t, db.Model(&Device{}).Where("id = ?", e.devs[0].ID).Update("token", "gone").Error)
		require.NoError(t, db.Model(&Device{}).Where("id = ?", e.devs[1].ID).Update("token", e.devs[0].Token).Error)
		return plan(r, x)
	}
	e.run(t, "")
	require.Equal(t, int64(e.devs[1].ID), e.lines(t)[0].TargetId.Int64)
	require.Equal(t, FleetPostResult{Outcome: FleetPostSkipped, Code: intentNotReviewed}, e.post(t))
}

// The newcomer may leave again: the approval people gave still ended.
func TestAGroupOverItsApprovedCeilingClosesThePermit(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.run(t, "")
	e.finish(t, "", 0)
	e.now = e.now.Add(time.Hour)
	plan := e.planned
	e.planned = func(IntentExecutionRequest, map[int64]bool) *IntentExecutionPreview {
		return &IntentExecutionPreview{Code: intentseam.CodeTargetTooLarge}
	}
	row := e.run(t, intentseam.CodeTargetTooLarge)
	require.Equal(t, []string{IntentExecutionStopped, intentseam.CodeTargetTooLarge}, []string{row.State, row.Permit.StopCode})
	e.planned = plan
	e.run(t, IntentExecutionNotActive)
}

func TestANewDeviceInTheGroupClosesThePermit(t *testing.T) {
	e := actingFixture(t, 1)
	e.start(t)
	e.planned = func(IntentExecutionRequest, map[int64]bool) *IntentExecutionPreview {
		return &IntentExecutionPreview{Code: intentNotReviewed}
	}
	row := e.run(t, intentNotReviewed)
	require.Equal(t, []string{IntentExecutionStopped, intentNotReviewed, ""}, []string{row.State, row.Permit.StopCode, row.Permit.LastWaveToken})
}

func TestFixedSurvivesLegacyReservation(t *testing.T) {
	e := actingFixture(t, 1)
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, schema.OutcomePermitsSchema.Migrate(db.WithContext(core.WithSystemContext(e.ctx))))
	id := int64(e.devs[0].ID)
	require.NoError(t, db.Create(&IntentPermitDevice{DeviceId: id, Incarnation: id, PermitId: 77}).Error)
	permit := e.start(t).Permit
	var fixed IntentPermitDevice
	require.NoError(t, db.Where("permit_id = ?", permit.ID).Take(&fixed).Error)
	require.Equal(t, "k", *fixed.ConfigKey)
}

func TestOutcomePermitLifecycle(t *testing.T) {
	e := actingFixture(t, 1)
	db := e.api.RDB.DB(e.ctx)
	d := e.devs[0]
	var review outcome.Review
	review.Incarnation, review.Spec.DeviceToken, review.Spec.ConfigKey = uint64(d.ID), d.Token, "k"
	row := OutcomeOffer{ReviewDigest: "review", ExpiresAt: e.now.Add(time.Hour)}
	require.NoError(t, db.Create(&row).Error)
	claims, _ := auth.ClaimsFromContext(e.person(e.now))
	open := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			return row.OpenOutcomePermit(tx, review, claims)
		})
	}
	legacy := IntentPermitDevice{PermitId: 77, DeviceId: 9, Incarnation: 9}
	require.NoError(t, db.Create(&legacy).Error)
	requireFleetCode(t, open(), "RESERVATION_UNRESOLVED")
	require.NoError(t, db.Delete(&legacy).Error)
	e.now = e.now.Add(6 * time.Minute)
	requireFleetCode(t, open(), FleetCodeStepUpRequired)
	claims, _ = auth.ClaimsFromContext(e.person(e.now))
	require.NoError(t, open())
	e.api.IntentActing, e.api.PrincipalStanding = false, nil
	require.Error(t, e.api.StopOutcomeExecution(core.WithTenant(e.ctx, "other"), row.ReviewDigest))
	for range 2 {
		require.NoError(t, e.api.StopOutcomeExecution(e.ctx, row.ReviewDigest))
	}
	require.NoError(t, db.Take(&row).Error)
	require.NotNil(t, row.ClosedAt)
	require.Equal(t, IntentExecutionUserStop, *row.StopCode)
	var rows []IntentPermitDevice
	require.NoError(t, db.Find(&rows).Error)
	require.Empty(t, rows)
	requireFleetCode(t, open(), IntentExecutionNeedsReview)
}

func TestOutcomeRestartUsesDatabaseClock(t *testing.T) {
	e := actingFixture(t, 1)
	db := e.api.RDB.DB(e.ctx)
	// A pod an hour ahead would accept a decision still in the database's future.
	e.now = e.now.Add(-time.Hour)
	closed := e.now.Add(-time.Minute)
	require.NoError(t, db.Create(&OutcomeOffer{Token: "trial", Version: 1, ReviewDigest: "old",
		PermitId: new(int64(7)), ClosedAt: &closed, RevokedAt: &closed}).Error)
	row := OutcomeOffer{Token: "trial", Version: 1, ReviewDigest: "next", ExpiresAt: e.now.Add(2 * time.Hour)}
	require.NoError(t, db.Create(&row).Error)
	d := e.devs[0]
	r := outcome.Review{Binding: outcome.Binding{Token: row.Token, Version: row.Version, Incarnation: uint64(d.ID)}}
	r.Spec.DeviceToken, r.Spec.ConfigKey = d.Token, "k"
	open := func(at time.Time) error {
		r.Report.Last.At = at
		claims, _ := auth.ClaimsFromContext(e.person(e.now))
		return db.Transaction(func(tx *gorm.DB) error {
			return row.OpenOutcomePermit(tx, r, claims)
		})
	}
	requireFleetCode(t, open(e.now.Add(time.Minute)), IntentExecutionNeedsReview)
	requireFleetCode(t, open(closed), IntentExecutionNeedsReview)
	require.NoError(t, open(e.now))
}

func outcomeLease(t *testing.T) (*actingEnv, func() OutcomeOffer) {
	e := actingFixture(t, 1)
	e.api.OutcomeProfiles = []string{"prof@1"}
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Create(&IntentExecutionPolicy{Enabled: true, ChangedBy: "pat"}).Error)
	require.NoError(t, db.Create(&OutcomeOffer{ReviewDigest: "r", TermsDigest: "t", PermitId: new(int64(7)), ExpiresAt: e.now.Add(time.Hour)}).Error)
	require.NoError(t, db.Create(&IntentPermitDevice{PermitId: 7, DeviceId: 1}).Error)
	return e, func() OutcomeOffer {
		var row OutcomeOffer
		require.NoError(t, db.Take(&row).Error)
		return row
	}
}

// outcomeReads counts the reads of the outcome tables from here on.
func outcomeReads(t *testing.T, db *gorm.DB) *int {
	n := new(int)
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:outcome_reads", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.Table, "outcome_") {
			*n++
		}
	}))
	return n
}

func TestExpiryWithoutApprovedProfilesReadsNoOutcomes(t *testing.T) {
	e, _ := outcomeLease(t)
	reads := outcomeReads(t, e.api.RDB.Database)
	sweep := func() {
		require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
		_, err := e.api.ExpireFleetOperations(e.ctx)
		require.NoError(t, err)
	}
	sweep()
	require.NotZero(t, *reads, "the counter sees them while a profile is approved")
	e.api.OutcomeProfiles, *reads = nil, 0
	sweep()
	require.Zero(t, *reads)
}

func TestOutcomePreviewOffRenewal(t *testing.T) {
	e, read := outcomeLease(t)
	confirm := func() error { return e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", "") }
	require.NoError(t, confirm())
	until := read().LeaseUntil
	e.now = e.now.Add(time.Second)
	e.api.OutcomePreview = false
	requireFleetCode(t, confirm(), "PREVIEW_OFF")
	require.Equal(t, until, read().LeaseUntil)
	require.NoError(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", IntentExecutionWithdrawn))
	require.Equal(t, IntentExecutionWithdrawn, *read().StopCode)
}

func TestOutcomePreviewOffStop(t *testing.T) {
	e, read := outcomeLease(t)
	e.api.OutcomePreview = false
	rows, _, err := e.api.OutcomePermits(e.ctx, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.NoError(t, e.api.StopOutcomeExecution(e.ctx, "r"))
	require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
	require.Equal(t, IntentExecutionUserStop, *read().StopCode)
}

func TestOutcomePreviewOffSweep(t *testing.T) {
	e, read := outcomeLease(t)
	require.NoError(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", ""))
	e.api.OutcomePreview = false
	require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
	require.Equal(t, new("PREVIEW_OFF"), read().StopCode)
	require.ErrorIs(t, e.api.RDB.DB(e.ctx).Take(&IntentPermitDevice{}).Error, gorm.ErrRecordNotFound)
	e.api.OutcomePreview = true
	require.Error(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", ""))
}

func TestOutcomePreviewOffSweepReachesEveryTenant(t *testing.T) {
	e, _ := outcomeLease(t)
	require.NoError(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", ""))
	var row OutcomeOffer
	require.NoError(t, e.api.RDB.DB(e.ctx).Take(&row).Error)
	for i := range fleetExpiryTenantsPerPass + 2 {
		other := row
		other.TenantId = fmt.Sprintf("other-%02d", i)
		require.NoError(t, e.api.RDB.DB(core.WithTenant(e.ctx, other.TenantId)).Create(&other).Error)
	}
	e.api.OutcomePreview = false
	require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
	var open int64
	require.NoError(t, openOutcomes(e.api.RDB.DB(core.WithSystemContext(t.Context()))).Model(&OutcomeOffer{}).Count(&open).Error)
	require.Zero(t, open)
}

func TestOutcomeLeaseLapseAndExpiry(t *testing.T) {
	e, read := outcomeLease(t)
	confirm := func() error { return e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", "") }
	require.NoError(t, confirm())
	require.True(t, read().LeaseUntil.Equal(e.now.Add(intentPermitLease)))
	e.now = e.now.Add(intentPermitLease)
	require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
	require.Error(t, confirm())
	require.Equal(t, IntentExecutionExpired, *read().StopCode)
	require.ErrorIs(t, e.api.RDB.DB(e.ctx).Take(&IntentPermitDevice{}).Error, gorm.ErrRecordNotFound)
}

func TestOutcomeExpiredCannotRenew(t *testing.T) {
	e, read := outcomeLease(t)
	e.now = read().ExpiresAt
	require.NoError(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", ""))
	require.Nil(t, read().LeaseUntil)
	require.Equal(t, IntentExecutionExpired, *read().StopCode)
}

func TestOutcomeConfirmationIdentity(t *testing.T) {
	e, read := outcomeLease(t)
	other := core.WithTenant(e.ctx, "other")
	require.Error(t, e.api.ConfirmOutcomePermit(other, 7, "r", "t", ""))
	require.Error(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "wrong", ""))
	require.Error(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "wrong", "t", ""))
	require.Error(t, e.api.ConfirmOutcomePermit(e.ctx, 8, "r", "t", ""))
	require.Nil(t, read().LeaseUntil)
	require.NoError(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", IntentExecutionWithdrawn))
	require.Equal(t, IntentExecutionWithdrawn, *read().StopCode)
	require.Error(t, e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", ""))
}

func TestFixedDriverIgnoresOutcomes(t *testing.T) {
	e, _ := outcomeLease(t)
	rows, _, err := e.api.OutcomePermits(e.ctx, "")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	fixed, err := e.api.IntentPermits(e.ctx)
	require.NoError(t, err)
	require.Empty(t, fixed)
}

func TestOutcomeSharesWaveQuota(t *testing.T) {
	e := actingFixture(t, 1)
	permit := e.start(t).Permit
	seedIntentWaves(t, e, intentWavesPerTenantDay)
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Model(&FleetOperation{}).Where("token = ?", "oldAa").Update("driver_protocol", ledger.OutcomeProtocol).Error)
	code, err := intentWaveDue(db, &permit)
	require.NoError(t, err)
	require.Equal(t, IntentWaveTenantLimit, code)
}

type outcomeRun struct {
	raw string
	*actingEnv
	db     *gorm.DB
	offer  OutcomeOffer
	answer outcome.Answer
	reads  int
	before func()
}

// Email standing succeeds even after account replacement.
func (e *outcomeRun) PrincipalStanding(_ context.Context, names, _ []string) (map[string]bool, error) {
	return map[string]bool{names[0]: true}, nil
}

func (e *outcomeRun) PrincipalSessionStanding(_ context.Context, pairs []PrincipalSession, required []string) (map[PrincipalSession]bool, error) {
	if e.before != nil {
		work := e.before
		e.before = nil
		work()
	}
	if !slices.Equal(required, strings.Fields(intentStartAuthorities)) || len(pairs) != 1 {
		return nil, errors.New("wrong posting question")
	}
	return map[PrincipalSession]bool{pairs[0]: pairs[0] == (PrincipalSession{Principal: alice.Name, Sid: alice.Session})}, nil
}

func outcomeSetup(t *testing.T, env *actingEnv) *outcomeRun {
	t.Helper()
	e := &outcomeRun{actingEnv: env, db: env.api.RDB.DB(env.ctx)}
	db, id := e.db, e.devs[0].ID
	if db.Dialector.Name() == "sqlite" {
		controlObservationTables(t, e.api, e.ctx)
		require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &UnitReplacement{}))
		for range 2 {
			system := db.WithContext(core.WithSystemContext(e.ctx))
			require.NoError(t, schema.OutcomePostsSchema.Migrate(system))
			require.NoError(t, schema.OutcomeHandoffSchema.Migrate(system))
		}
	}
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, true, alice.Name)
	require.NoError(t, err)
	g := EntityGroup{TokenReference: rdb.TokenReference{Token: "g"}, MemberType: "device", MembershipMode: "dynamic"}
	require.NoError(t, db.Create(&g).Error)
	require.NoError(t, db.Create(&EntityGroupVersion{EntityGroupId: g.ID, Version: 1, MemberType: "device", Selector: `!("excluded" in attr)`}).Error)
	snapshot := []byte(`{"outcome":{"profileVersion":"prof@1","measurement":"temp","unit":"C","scale":1,"plausibleMin":-40,"plausibleMax":60,
	"settingMeasurement":{"name":"actual","unit":"C","scale":1},"minProgress":1,"responseDeadlineSeconds":900,
	"configKey":"k","settingUnit":"C","settingType":"LONG","direction":"DIRECT","minSetting":15,"maxSetting":25,
	"step":2,"maxAgeSeconds":60,"minIntervalSeconds":1800,"settleSeconds":60,"maxPosts":4,"maxMovement":8},
	"configuration":[{"key":"k","valueType":"LONG"},{"key":"other","valueType":"LONG"}],"metrics":[
	{"ID":11,"MetricKey":"temp","DataType":"DOUBLE","Unit":{"Valid":true,"String":"C"}},
	{"ID":12,"MetricKey":"actual","DataType":"INT","Unit":{"Valid":true,"String":"C"}}]}`)
	require.NoError(t, db.Model(&DeviceProfileVersion{}).Where("version = 1").Update("snapshot", datatypes.JSON(snapshot)).Error)
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "k", AttributeValueLong, "21")
	e.report(t, ConfigurationApplied)
	at := e.now.Add(-time.Hour)
	require.NoError(t, db.Model(&DeviceConfigurationState{}).Where("device_id = ?", id).
		Updates(map[string]any{"reported_at": at, "captured_reported_at": at}).Error)
	raw := []byte(`{"groupToken":"g","groupVersion":1,"deviceToken":"dev","profileVersion":"prof@1",
	"measurement":"temp","unit":"C","scale":1,"plausibleMin":-40,"plausibleMax":60,
	"settingMeasurement":{"name":"actual","unit":"C","scale":1},"minProgress":1,"responseDeadlineSeconds":900,
	"configKey":"k","settingUnit":"C","settingType":"LONG","direction":"DIRECT","low":20,"high":22,
	"minSetting":15,"maxSetting":25,"step":2,"maxAgeSeconds":60,"minIntervalSeconds":1800,
	"settleSeconds":60,"maxPosts":4,"maxMovement":8}`)
	e.raw = string(raw)
	var p outcome.Profile
	require.NoError(t, json.Unmarshal(raw, &p))
	spec, err := outcome.Parse(raw, p)
	require.NoError(t, err)
	f, err := OutcomeFacts(db, spec)
	require.NoError(t, err)
	r := outcome.Review{Binding: outcome.Binding{Tenant: e.devs[0].TenantId, Token: "trial", Version: 1, Incarnation: uint64(id), Baseline: f}}
	doc, digest, err := r.Freeze(spec)
	require.NoError(t, err)
	permit, err := reserveOutcome(db, id, "dev", "k")
	require.NoError(t, err)
	e.offer = OutcomeOffer{Token: r.Token, Version: 1, Review: string(doc), ReviewDigest: digest, TermsDigest: "terms", PermitId: &permit, StartedAt: &e.now,
		StartedBy: &alice.Name, StartedSession: &alice.Session, LeaseUntil: new(e.now.Add(5 * time.Minute)), ExpiresAt: e.now.Add(time.Hour)}
	start, err := json.Marshal(outcome.Answer{Complete: true, Position: outcome.Position{Generation: e.now, Sequence: 1},
		Rows: []outcome.Result{{Window: outcome.Window{Frame: outcome.Frame{High: new(outcome.Watermarks)}}}}})
	require.NoError(t, err)
	e.offer.Observation = new(string(start))
	require.NoError(t, db.Create(&e.offer).Error)
	sample := func(name string, v int64, age time.Duration) outcome.Sample {
		at := e.now.Add(-age)
		return outcome.Sample{Exact: true, Reading: outcome.Reading{ID: name, Unit: "C", Value: v, At: at, Received: at}}
	}
	w := outcome.Window{Frame: outcome.Frame{High: new(outcome.Watermarks), Readings: []outcome.Sample{sample("a", 18, 2*time.Second), sample("b", 18, time.Second)}, Actual: sample("c", 21, time.Second)}}
	e.answer = outcome.Answer{Complete: true, Position: outcome.Position{Generation: e.now, Sequence: 3}, Rows: []outcome.Result{{Token: "trial", Version: 1, Facts: f, Window: w}}}
	e.api.PrincipalStanding, e.api.OutcomeProfiles = e, []string{"prof@1"}
	e.api.OutcomeObserver = func(context.Context, outcome.Batch) outcome.Answer {
		pool, err := db.DB()
		require.NoError(t, err)
		if db.Dialector.Name() == "sqlite" {
			require.Zero(t, pool.Stats().InUse, "broker scan held a database connection")
		}
		e.reads++
		return e.answer
	}
	return e
}

func (e *outcomeRun) pass() error { return e.api.driveOutcome(e.ctx, *e.offer.PermitId, true) }

func (e *outcomeRun) posts(t *testing.T, n int) {
	t.Helper()
	var posts []OutcomePost
	var lines []FleetOperationLine
	require.NoError(t, e.db.Find(&posts).Error)
	require.NoError(t, e.db.Where("posting = ?", FleetPostingPosted).Find(&lines).Error)
	require.Len(t, lines, n)
	require.Len(t, posts, n)
	if n == 1 {
		require.EqualValues(t, lines[0].ID, posts[0].LineId)
		require.Equal(t, lines[0].PostedRevision.Int64, posts[0].Revision)
		require.EqualValues(t, 21, posts[0].Before)
		require.EqualValues(t, 23, posts[0].After)
		require.NotEmpty(t, posts[0].DecisionDigest)
		require.Contains(t, lines[0].Prior.String, "21")
		require.Contains(t, lines[0].PostedValue.String, "23")
	}
}

func TestOutcomePreviewOffPost(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.api.OutcomePreview = false
	requireFleetCode(t, e.pass(), "PREVIEW_OFF")
	require.Zero(t, e.reads)
	e.posts(t, 0)
}

func TestOutcomePreviewOffAtPost(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	// A disabled replica gets a step planned under the previous setting.
	e.before = func() { e.api.OutcomePreview = false }
	requireFleetCode(t, e.pass(), "PREVIEW_OFF")
	require.Nil(t, e.before)
	e.posts(t, 0)
}

func TestOutcomePreviewOffAfterPost(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "done" {
			e.api.OutcomePreview = false
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.NoError(t, e.pass())
	require.False(t, e.api.OutcomePreview)
	e.posts(t, 1)
	require.Equal(t, FleetDispatchDispatched, e.firstStep(t).Dispatch)
	require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
	e.stopped(t, "PREVIEW_OFF")
}

func TestOutcomeMissingStartPosition(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.db.Model(&e.offer).Where("permit_id = ?", e.offer.PermitId).Update("observation", nil).Error)
	require.NoError(t, e.pass())
	require.Zero(t, e.reads)
	e.stopped(t, string(outcome.ResetRequired))
	e.posts(t, 0)
}

func TestOutcomeStartPositionEvicted(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.api.OutcomeObserver = func(_ context.Context, b outcome.Batch) outcome.Answer {
		require.EqualValues(t, 1, b.After.Sequence)
		return outcome.Answer{Position: b.After, Reason: outcome.ResetRequired}
	}
	require.NoError(t, e.pass())
	e.stopped(t, string(outcome.ResetRequired))
	e.posts(t, 0)
}

func TestOutcomeBaselineGap(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	state := e.db.Model(&DeviceConfigurationState{}).Where("device_id = ?", e.devs[0].ID)
	require.NoError(t, state.Update("capture_gap_through", e.answer.Rows[0].Revision).Error)
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.False(t, x.TrialAllowed)
	require.NoError(t, e.pass())
	e.posts(t, 0)
}

func TestOutcomeRejectedBaseline(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.report(t, ConfigurationRejected)
	e.report(t, ConfigurationApplied)
	// Leave the projection byte-for-byte as reviewed. Only the history differs.
	at := e.answer.Rows[0].ReportedAt
	state := e.db.Model(&DeviceConfigurationState{}).Where("device_id = ?", e.devs[0].ID)
	require.NoError(t, state.Updates(map[string]any{"reported_at": at, "captured_reported_at": at}).Error)
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	if x.TrialAllowed {
		t.Error("rejection was absent from trial admission")
	}
	require.NoError(t, e.pass())
	e.posts(t, 0)
}

// The reviewed digest carries the profile activation; the device's reports carry the raw digest.
// Both the trial and the first step must still find the APPLIED report of the baseline.
func TestOutcomeAppliedBaselineAllowsTrialAndFirstStep(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	f := e.answer.Rows[0].Facts
	activation, digest, qualified := strings.Cut(f.Digest, "#")
	require.True(t, qualified && activation != "")
	var report DeviceConfigurationReport
	require.NoError(t, e.db.Where("device_id = ? AND revision = ?", f.Incarnation, f.Revision).Take(&report).Error)
	require.Equal(t, digest, report.Digest)
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.True(t, x.TrialAllowed)
	require.NoError(t, e.pass())
	e.posts(t, 1)
}

func TestOutcomeSourceCarry(t *testing.T) {
	e := postedOutcome(t, 0)
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	require.Nil(t, post.HandedAt)
	want := []OutcomeSource{{LineId: post.LineId, ConfigKey: "k", KeyGeneration: post.KeyGeneration}}
	original := desiredOf(t, e.api, e.ctx, "dev")
	require.Equal(t, post.Revision, original.Revision)
	require.Equal(t, want, original.OutcomeSources)
	setShared(t, e.api, e.ctx, "dev", "other", AttributeValueLong, "9")
	next := desiredOf(t, e.api, e.ctx, "dev")
	require.Greater(t, next.Revision, original.Revision)
	require.Equal(t, want, next.OutcomeSources)
	// Restore skips k because its value still matches. Its head still belongs to the post.
	cfg, err := e.api.RestoreDeviceConfiguration(e.ctx, "dev", original.Revision)
	require.NoError(t, err)
	require.Equal(t, want, cfg.Desired.OutcomeSources)
}

func TestOutcomeSourceSameValue(t *testing.T) {
	e := postedOutcome(t, 0)
	before := desiredOf(t, e.api, e.ctx, "dev")
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "23")
	after := desiredOf(t, e.api, e.ctx, "dev")
	require.Equal(t, before.Digest, after.Digest)
	require.Greater(t, after.Revision, before.Revision)
	require.Nil(t, after.OutcomeSources)
	require.NotEmpty(t, revisionsOf(t, e.api, e.ctx, "dev")[1].OutcomeSources)
}

func TestOutcomeSourceOrdinary(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	before := desiredOf(t, e.api, e.ctx, "dev")
	require.Nil(t, before.OutcomeSources)
	var count int64
	require.NoError(t, e.db.Model(&DeviceConfigurationRevision{}).Where("outcome_sources IS NOT NULL").Count(&count).Error)
	require.Zero(t, count)
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "21")
	require.Equal(t, before, desiredOf(t, e.api, e.ctx, "dev"))
}

func TestOutcomeSourceRestore(t *testing.T) {
	e := postedOutcome(t, 0)
	posted := desiredOf(t, e.api, e.ctx, "dev")
	require.NotEmpty(t, posted.OutcomeSources)
	setShared(t, e.api, e.ctx, "dev", "k", AttributeValueLong, "20")
	cfg, err := e.api.RestoreDeviceConfiguration(e.ctx, "dev", posted.Revision)
	require.NoError(t, err)
	require.Equal(t, posted.Digest, cfg.Desired.Digest)
	require.Nil(t, cfg.Desired.OutcomeSources)
}

func TestOutcomeSourceCopy(t *testing.T) {
	e := postedOutcome(t, 0)
	posted := desiredOf(t, e.api, e.ctx, "dev")
	_, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: "copy", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	cfg, err := e.api.CopyDeviceConfiguration(e.ctx, "dev", "copy", nil)
	require.NoError(t, err)
	require.Equal(t, posted.Digest, cfg.Desired.Digest)
	require.Nil(t, cfg.Desired.OutcomeSources)
}

func TestOutcomeSourceProfileSync(t *testing.T) {
	e := postedOutcome(t, 0)
	posted := desiredOf(t, e.api, e.ctx, "dev")
	require.NotEmpty(t, posted.OutcomeSources)
	clock := fakeSyncClock(t)
	other := ConfigurationKey{Key: "other", ValueType: "LONG"}
	for _, keys := range [][]ConfigurationKey{{other}, {other, {Key: "k", ValueType: "LONG"}}} {
		_, err := e.api.SetDeviceProfileConfigurationDeclaration(e.ctx, "prof", keys)
		require.NoError(t, err)
		_, err = e.api.PublishDeviceProfile(e.ctx, "prof", nil, nil, "tester")
		require.NoError(t, err)
		rev, err := e.api.SyncDeviceConfiguration(e.ctx, "dev", 0)
		require.NoError(t, err)
		if len(keys) == 1 {
			require.Equal(t, "{}", rev.Document)
			require.Nil(t, rev.OutcomeSources)
			clock.advance(SyncCooldown + time.Second)
		} else {
			require.Equal(t, posted.OutcomeSources, rev.OutcomeSources)
		}
	}
}

func TestOutcomeAtomicPost(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.api.ConfirmOutcomePermit(e.ctx, *e.offer.PermitId, e.offer.ReviewDigest, e.offer.TermsDigest, ""))
	e.posts(t, 1)
	e.feedback(t, time.Minute, 18, 21)
	require.NoError(t, e.pass())
	require.Equal(t, 2, e.reads)
	e.posts(t, 1)
}

type replacementStanding struct{ *outcomeRun }

func (replacementStanding) PrincipalSessionStanding(_ context.Context, pairs []PrincipalSession, _ []string) (map[PrincipalSession]bool, error) {
	return map[PrincipalSession]bool{pairs[0]: pairs[0] == (PrincipalSession{Principal: alice.Name, Sid: "replacement"})}, nil
}

func TestOutcomeRecreatedEmail(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.api.PrincipalStanding = replacementStanding{e}
	require.NoError(t, e.pass())
	e.posts(t, 0)
	e.stopped(t, FleetPauseAuthorityRevoked)
}

func TestOutcomeRevokedBetweenSteps(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.pass())
	e.report(t, ConfigurationApplied)
	e.feedback(t, 2*time.Minute, 19, 23)
	require.NoError(t, e.pass())
	e.api.PrincipalStanding = replacementStanding{e}
	e.feedback(t, 29*time.Minute, 19, 23)
	require.NoError(t, e.pass())
	e.posts(t, 1)
	e.stopped(t, FleetPauseAuthorityRevoked)
}

type uncertainStanding struct {
	PrincipalStandingChecker
	err error
}

func (s uncertainStanding) PrincipalSessionStanding(context.Context, []PrincipalSession, []string) (map[PrincipalSession]bool, error) {
	return map[PrincipalSession]bool{}, s.err
}

func TestOutcomeLeaseBinding(t *testing.T) {
	e, op := waitingOutcome(t)
	s := &outcomeStep{OutcomeOffer: e.offer}
	ctx := context.WithValue(e.ctx, outcomeStepKey{}, s)
	assertHeld := func() {
		t.Helper()
		lease, hold, err := e.api.fleetLease(ctx, &op)
		require.NoError(t, err)
		require.Nil(t, lease)
		require.Equal(t, FleetHoldAuthorityUnavailable, hold)
	}
	s.PermitId = new(*e.offer.PermitId + 1)
	assertHeld()
	s.PermitId = e.offer.PermitId
	s.StartedBy = new("another")
	assertHeld()
	s.StartedBy = e.offer.StartedBy
	s.StartedSession = new("replacement")
	e.api.PrincipalStanding = replacementStanding{e}
	assertHeld()

	// A legacy empty binding can agree with its contract. It is still unusable.
	s.StartedSession = new("")
	change := e.db.Model(&FleetOperationContract{}).Where("operation_id = ? AND version = ?", op.ID, op.ContractVersion).Update("actor_session", "")
	require.NoError(t, change.Error)
	require.EqualValues(t, 1, change.RowsAffected)
	assertHeld()
}

func TestOutcomeUnknownStanding(t *testing.T) {
	email := &fakeStanding{answer: map[string]bool{alice.Name: true}}
	for name, checker := range map[string]PrincipalStandingChecker{
		"absent":     email,
		"timeout":    uncertainStanding{email, context.DeadlineExceeded},
		"incomplete": uncertainStanding{email, nil},
	} {
		t.Run(name, func(t *testing.T) {
			e, op := waitingOutcome(t)
			e.api.PrincipalStanding = checker
			require.NoError(t, e.pass())
			rt, err := e.api.FleetOperationRuntimeOf(e.ctx, &op)
			require.NoError(t, err)
			require.Equal(t, FleetHoldAuthorityUnavailable, rt.HoldCode)
			e.stopped(t, "")
			e.posts(t, 0)
			e.api.PrincipalStanding = e
			require.NoError(t, e.pass())
			e.posts(t, 1)
		})
	}
}

func TestOutcomeGate(t *testing.T) {
	for _, kind := range []string{"stop", "lease", "expiry", "hold", "claims", "edit", "replacement", "stale", "value", "reservation", "session", "starter"} {
		t.Run(kind, func(t *testing.T) {
			outcomeRace(t, actingFixture(t, 1), kind)
		})
	}
}

func outcomeRace(t *testing.T, env *actingEnv, kind string) {
	e := outcomeSetup(t, env)
	e.before = func() {
		switch kind {
		case "drivers":
			require.NoError(t, e.pass())
		case "session", "starter":
			column := map[string]string{"session": "started_session", "starter": "started_by"}[kind]
			// Change only the database row. Updating through e.offer would also
			// overwrite the fake identity's fields through its shared pointers.
			change := e.db.Model(&OutcomeOffer{}).Where("permit_id = ?", *e.offer.PermitId).Update(column, "replacement")
			require.NoError(t, change.Error)
			require.EqualValues(t, 1, change.RowsAffected)
		case "stop":
			require.NoError(t, e.api.StopOutcomeExecution(e.ctx, e.offer.ReviewDigest))
		case "lease", "expiry":
			col := map[string]string{"lease": "lease_until", "expiry": "expires_at"}[kind]
			require.NoError(t, e.db.Model(&e.offer).Where("permit_id = ?", *e.offer.PermitId).Update(col, e.now).Error)
		case "hold":
			plantHold(t, e.api, e.ctx, ControlScopeDevice, controlDeviceScopeRef(e.devs[0].ID), "pat", pointsAll)
		case "claims":
			fleetEffectHook = func() { t.Error("enforcing tenant reached the attribute writer") }
			t.Cleanup(func() { fleetEffectHook = nil })
			require.NoError(t, e.db.Exec("INSERT INTO control_admission_policies (tenant_id,requested,effective) VALUES ('acme','ENFORCE','ENFORCE')").Error)
		case "edit":
			setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "k", AttributeValueLong, "22")
		case "replacement":
			require.NoError(t, e.db.Create(&DeviceReplacement{DeviceId: e.devs[0].ID, RetiredCredentialTokens: []byte("[]")}).Error)
		case "stale":
			fleetPostHook = func(stage string, _ *gorm.DB) {
				if stage == "claim" {
					e.now = e.now.Add(time.Minute)
				}
			}
			t.Cleanup(func() { fleetPostHook = nil })
		case "value":
			require.NoError(t, e.db.Model(&FleetOperation{}).Where("intent_permit_id = ?", *e.offer.PermitId).Update("intent", `{"key":"k","valueType":"LONG","value":"24","unset":false}`).Error)
		case "reservation":
			require.NoError(t, e.db.Where("permit_id = ?", *e.offer.PermitId).Delete(&IntentPermitDevice{}).Error)
		}
	}
	require.NoError(t, e.pass())
	require.Nil(t, e.before)
	if kind == "drivers" {
		e.posts(t, 1)
		var ops []FleetOperation
		require.NoError(t, e.db.Where("intent_permit_id IS NOT NULL").Find(&ops).Error)
		require.Len(t, ops, 1)
		require.EqualValues(t, ledger.OutcomeProtocol, ops[0].DriverProtocol)
		require.False(t, ledger.Drivable(ledger.OutcomeProtocol))
		return
	}
	e.posts(t, 0)
	var line FleetOperationLine
	require.NoError(t, e.db.Where("intent_permit_id = ?", *e.offer.PermitId).Take(&line).Error)
	require.Equal(t, FleetPostingPlanned, line.Posting)
	require.Zero(t, line.Attempts)
	if kind == "session" || kind == "starter" {
		rev, err := latestConfigurationRevision(e.db, e.devs[0].ID)
		require.NoError(t, err)
		require.Equal(t, e.answer.Rows[0].Facts.Revision, rev.Revision)
		review, err := outcome.ParseReview([]byte(e.offer.Review), e.offer.ReviewDigest)
		require.NoError(t, err)
		facts, err := OutcomeFacts(e.db, review.Rule())
		require.NoError(t, err)
		require.EqualValues(t, 21, facts.Value)
	}
}

func TestOutcomeTwoDrivers(t *testing.T) { outcomeRace(t, actingFixture(t, 1), "drivers") }

func TestOutcomeHistory(t *testing.T) {
	for _, tc := range []struct {
		kind, code string
		count      int
		age        time.Duration
		from       int64
	}{
		{"interval", "", 1, time.Minute, 20}, {"foreign", "", 1, time.Minute, 20}, {"posts", "POSTS", 4, time.Hour, 20},
		{"movement", "MOVEMENT", 1, time.Hour, 13}, {"wait", "", 0, 0, 0}, {"refuse", "SETTING", 0, 0, 0},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			e := outcomeSetup(t, actingFixture(t, 1))
			db := e.db
			switch tc.kind {
			case "foreign":
				db = e.api.RDB.DB(core.WithTenant(e.ctx, "other"))
			case "wait":
				e.answer.Rows[0].Window = outcome.Window{Frame: outcome.Frame{High: new(outcome.Watermarks)}}
			case "refuse":
				e.answer.Rows[0].Window.Actual.Value = 19
			}
			for i := range tc.count {
				require.NoError(t, db.Create(&OutcomePost{Incarnation: int64(e.devs[0].ID), ConfigKey: "k", PermitId: int64(30 + i), LineId: int64(50 + i),
					DecisionDigest: fmt.Sprint(i), Before: tc.from, After: 21, PostedAt: e.now.Add(-time.Duration(i+1) * tc.age)}).Error)
			}
			require.NoError(t, e.pass())
			if tc.kind == "foreign" {
				e.posts(t, 1)
				return
			}
			var ops []FleetOperation
			require.NoError(t, e.db.Where("intent_permit_id IS NOT NULL").Find(&ops).Error)
			require.Empty(t, ops)
			var offer OutcomeOffer
			require.NoError(t, e.db.Take(&offer).Error)
			if tc.code != "" {
				require.Equal(t, new(tc.code), offer.StopCode)
			} else {
				require.Nil(t, offer.ClosedAt)
			}
		})
	}
}

func (e *outcomeRun) feedback(t *testing.T, elapsed time.Duration, value, actual int64) {
	t.Helper()
	e.now = e.now.Add(elapsed)
	r, err := outcome.ParseReview([]byte(e.offer.Review), e.offer.ReviewDigest)
	require.NoError(t, err)
	row := &e.answer.Rows[0]
	row.Facts, err = OutcomeFacts(e.db, r.Rule())
	require.NoError(t, err)
	for i, v := range []int64{value, value, actual} {
		m := &row.Window.Actual
		if i < 2 {
			m = &row.Window.Readings[i]
		}
		m.Value, m.At = v, e.now.Add(time.Duration(i-2)*time.Second)
		m.Received = m.At
	}
	e.answer.Position.Sequence++
	// Model ongoing confirmations while advancing the SQLite fixture clock.
	require.NoError(t, e.db.Model(&e.offer).Where("permit_id = ?", e.offer.PermitId).
		Updates(map[string]any{"lease_until": e.now.Add(intentPermitLease), "expires_at": e.now.Add(time.Hour)}).Error)
}

func (e *outcomeRun) report(t *testing.T, status ConfigurationStatus) {
	rev, err := latestConfigurationRevision(e.db, e.devs[0].ID)
	require.NoError(t, err)
	require.NoError(t, e.api.ApplyDeviceConfigurationReport(e.ctx, "dev", rev.Revision, rev.Digest, status, nil))
}

func (e *outcomeRun) stopped(t *testing.T, code string) {
	t.Helper()
	var o OutcomeOffer
	require.NoError(t, e.db.Take(&o).Error)
	if code == "" {
		require.Nil(t, o.ClosedAt)
	} else {
		require.NotNil(t, o.StopCode)
		require.Equal(t, code, *o.StopCode)
		require.NotNil(t, o.RevokedAt)
	}
}

func TestOutcomeResponse(t *testing.T) {
	for _, tc := range []struct {
		name, code string
	}{
		{"received", "EVIDENCE_UNAVAILABLE"}, {"silent", "EVIDENCE_UNAVAILABLE"}, {"hour", "UNANSWERED"}, {"rejected", "REJECTED"},
		{"wrong", "PROGRESS"}, {"unsettled", "PROGRESS"}, {"late", "PROGRESS"}, {"second", ""},
		{"reversal", "REVERSAL"}, {"override", "SETTING"}, {"restored", "BASELINE_CHANGED"}, {"hardware", "TARGET_CHANGED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := outcomeSetup(t, actingFixture(t, 1))
			require.NoError(t, e.pass())
			delay, value, actual := 2*time.Minute, int64(19), int64(23)
			switch tc.name {
			case "received":
				e.report(t, ConfigurationReceived)
				delay = 31 * time.Minute
			case "silent":
				delay = 31 * time.Minute
			case "hour":
				delay = time.Hour
			default:
				e.report(t, ConfigurationApplied)
			}
			switch tc.name {
			case "wrong":
				value = 17
			case "unsettled":
				delay = 30 * time.Second
			case "late":
				delay = 16 * time.Minute
			case "override":
				actual = 21
			}
			e.feedback(t, delay, value, actual)
			if tc.name == "rejected" {
				e.report(t, ConfigurationRejected)
				e.report(t, ConfigurationApplied)
			}
			if tc.name == "restored" {
				e.answer.Rows[0].KeyGeneration++
			}
			if tc.name == "hardware" {
				e.answer.Rows[0].Generation++
			}
			require.NoError(t, e.pass())
			e.posts(t, 1)
			switch tc.name {
			case "received", "silent":
				var p struct{ AppliedAt *time.Time }
				require.NoError(t, e.db.Model(&OutcomePost{}).Take(&p).Error)
				require.Nil(t, p.AppliedAt)
			case "second", "wrong", "unsettled", "reversal":
				e.stopped(t, "")
				if tc.name == "reversal" {
					value = 24
				}
				e.feedback(t, 29*time.Minute, value, actual)
				require.NoError(t, e.pass())
				e.posts(t, map[bool]int{true: 2, false: 1}[tc.name == "second"])
			}
			e.stopped(t, tc.code)
		})
	}
}

func postedOutcome(t *testing.T, skew time.Duration) *outcomeRun {
	t.Helper()
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.pass())
	e.report(t, ConfigurationApplied)
	// Set both pod stamps independently of the SQLite database clock.
	at := e.now.Add(skew)
	require.NoError(t, e.db.Model(&DeviceConfigurationState{}).Where("device_id = ?", e.devs[0].ID).
		Updates(map[string]any{"reported_at": at, "captured_reported_at": at}).Error)
	require.NoError(t, e.db.Model(&DeviceConfigurationReport{}).Where("source = ?", "REPORT").Update("created_at", at).Error)
	return e
}

func TestOutcomeReportBeforePost(t *testing.T) {
	e := postedOutcome(t, -time.Second)
	e.feedback(t, 2*time.Minute, 19, 23)
	require.NoError(t, e.pass())
	e.stopped(t, "")
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	require.Equal(t, &post.PostedAt, post.AppliedAt)
	e.feedback(t, 29*time.Minute, 19, 23)
	require.NoError(t, e.pass())
	e.posts(t, 2)
}

func TestOutcomeFutureReport(t *testing.T) {
	for _, complete := range []bool{true, false} {
		t.Run(fmt.Sprint(complete), func(t *testing.T) {
			e := postedOutcome(t, time.Second)
			e.feedback(t, 0, 18, 21)
			e.answer.Complete = complete
			require.NoError(t, e.pass())
			e.stopped(t, "")
			e.posts(t, 1)
			e.answer.Complete = true
			e.feedback(t, 2*time.Minute, 19, 23)
			require.NoError(t, e.pass())
			e.stopped(t, "")
		})
	}
}

func TestOutcomeFutureReportBlocksStep(t *testing.T) {
	e := postedOutcome(t, 0)
	e.feedback(t, 2*time.Minute, 19, 23)
	require.NoError(t, e.pass())
	// A later report can update the projection without replacing the first verdict.
	at := e.now.Add(29*time.Minute + time.Second)
	require.NoError(t, e.db.Model(&DeviceConfigurationState{}).Where("device_id = ?", e.devs[0].ID).
		Updates(map[string]any{"reported_at": at, "captured_reported_at": at}).Error)
	e.feedback(t, 29*time.Minute, 19, 23)
	require.NoError(t, e.pass())
	e.posts(t, 1)
	e.stopped(t, "")
	e.now = at
	require.NoError(t, e.pass())
	e.posts(t, 2)
}

func TestOutcomeProgressRead(t *testing.T) {
	for _, kind := range []string{"incomplete", "straddles", "at-deadline", "outage"} {
		t.Run(kind, func(t *testing.T) {
			e := postedOutcome(t, 0)
			delay := 15 * time.Minute
			switch kind {
			case "incomplete", "outage":
				e.answer.Complete = false
				delay += time.Second
			case "straddles":
				delay -= time.Second
				read := e.api.OutcomeObserver
				e.api.OutcomeObserver = func(ctx context.Context, b outcome.Batch) outcome.Answer {
					a := read(ctx, b)
					e.now = e.now.Add(2 * time.Second)
					e.api.OutcomeObserver = read
					return a
				}
			}
			e.feedback(t, delay, 18, 23)
			require.NoError(t, e.pass())
			if kind == "at-deadline" {
				e.stopped(t, "PROGRESS")
				return
			}
			e.stopped(t, "")
			if kind == "outage" {
				e.feedback(t, 15*time.Minute, 18, 23)
				require.NoError(t, e.pass())
				e.stopped(t, "EVIDENCE_UNAVAILABLE")
				return
			}
			// The next scan sees progress received exactly at the deadline.
			e.answer.Complete = true
			e.feedback(t, 0, 19, 23)
			e.answer.Rows[0].Window.Readings[0].Value = 18
			require.NoError(t, e.pass())
			e.feedback(t, 16*time.Minute, 19, 23)
			require.NoError(t, e.pass())
			e.posts(t, 2)
		})
	}
}

func TestOutcomeSweepFifthPermit(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	r, err := outcome.ParseReview([]byte(e.offer.Review), e.offer.ReviewDigest)
	require.NoError(t, err)
	for i := range outcome.MaxTargets {
		o := e.offer
		o.Token = fmt.Sprintf("trial%d", i)
		r.Token = o.Token
		doc, digest, err := r.Freeze(r.Rule())
		require.NoError(t, err)
		o.Review, o.ReviewDigest, o.PermitId = string(doc), digest, new(*o.PermitId+int64(i)+1)
		require.NoError(t, e.db.Create(&o).Error)
	}
	require.NoError(t, e.api.sweepOutcomeResponses(e.ctx))
	require.Equal(t, outcome.MaxTargets+1, e.reads)
	e.posts(t, 0)
}

func TestOutcomeEarlierPermit(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.db.Create(&OutcomePost{Incarnation: int64(e.devs[0].ID), ConfigKey: "k", PermitId: 44,
		LineId: 45, Before: 23, After: 21, PostedAt: e.now.Add(-time.Hour)}).Error)
	require.NoError(t, e.pass())
	e.stopped(t, "")
	var post OutcomePost
	require.NoError(t, e.db.Where("permit_id = ?", e.offer.PermitId).Take(&post).Error)
}

func (e *outcomeRun) firstStep(t *testing.T) FleetOperation {
	t.Helper()
	var op FleetOperation
	require.NoError(t, e.db.Where("intent_permit_id = ?", e.offer.PermitId).First(&op).Error)
	return op
}

func waitingOutcome(t *testing.T) (*outcomeRun, FleetOperation) {
	t.Helper()
	e := outcomeSetup(t, actingFixture(t, 1))
	e.api.PrincipalStanding = nil
	require.NoError(t, e.pass())
	e.api.PrincipalStanding = e
	op := e.firstStep(t)
	require.Equal(t, FleetDispatchRunning, op.Dispatch)
	e.posts(t, 0)
	return e, op
}

func TestOutcomeDropsUnpostedStep(t *testing.T) {
	for _, kind := range []string{"hold", "wait", "incomplete", "baseline", "target", "sweep"} {
		t.Run(kind, func(t *testing.T) {
			e, op := waitingOutcome(t)
			e.feedback(t, time.Second, 21, 21)
			row := &e.answer.Rows[0]
			var code string
			switch kind {
			case "wait":
				row.Window = outcome.Window{}
			case "incomplete":
				e.answer.Complete = false
			case "baseline":
				row.Revision++
				code = string(outcome.BaselineChanged)
			case "target":
				row.Generation++
				code = string(outcome.TargetChanged)
			}
			if kind == "sweep" {
				require.NoError(t, e.api.sweepOutcomeResponses(e.ctx))
			} else {
				require.NoError(t, e.pass())
			}
			e.stopped(t, code)
			require.Equal(t, FleetDispatchAborted, e.firstStep(t).Dispatch)
			var line FleetOperationLine
			require.NoError(t, e.db.Where("operation_id = ?", op.ID).Take(&line).Error)
			require.Equal(t, FleetPostingCancelled, line.Posting)
		})
	}
}

func TestOutcomeOperationStop(t *testing.T) {
	for _, code := range []string{FleetPauseUser, FleetPauseAuthorityRevoked, FleetPauseDependency, IntentWaveAborted} {
		t.Run(code, func(t *testing.T) {
			e, op := waitingOutcome(t)
			var err error
			switch code {
			case FleetPauseUser:
				_, err = e.api.PauseFleetOperation(e.ctx, op.Token, "bob")
			case IntentWaveAborted:
				_, err = e.api.AbortFleetOperation(e.ctx, op.Token, "bob")
			default:
				_, err = e.api.fleetAutoPause(e.ctx, op.Token, op.ExecutionEpoch, code)
			}
			require.NoError(t, err)
			e.stopped(t, code)
			_, err = e.api.ExpireFleetOperations(e.ctx)
			require.NoError(t, err)
			require.Equal(t, FleetDispatchAborted, e.firstStep(t).Dispatch)
			e.stopped(t, code)
			e.posts(t, 0)
		})
	}
}

func TestOutcomeRecoversPausedStep(t *testing.T) {
	e, op := waitingOutcome(t)
	// A previous writer committed PAUSED without closing the permit.
	require.NoError(t, e.db.Model(&op).Updates(map[string]any{"dispatch": FleetDispatchPaused, "pause_reason": FleetPauseUser}).Error)
	require.NoError(t, e.api.sweepOutcomeResponses(e.ctx))
	e.stopped(t, FleetPauseUser)
	require.Equal(t, FleetDispatchAborted, e.firstStep(t).Dispatch)
}

func TestOutcomeExpiredUnstarted(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	s := outcomeStep{OutcomeOffer: e.offer}
	req := setReq(s.stepToken(), "dev")
	req.outcome = &e.offer
	req.ConfigSet = &FleetConfigSetIntent{Key: "k", ValueType: "LONG", Value: new("23")}
	op, err := e.api.CreateFleetOperation(e.ctx, req, "intent:trial")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchReady, op.Dispatch)
	require.NoError(t, e.db.Model(op).Update("expires_at", e.now).Error)
	n, err := e.api.ExpireFleetOperations(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, FleetAbortExpiredUnstarted, e.firstStep(t).PauseReason)
	require.NoError(t, e.pass())
	e.stopped(t, "")
	require.NoError(t, e.pass())
	e.posts(t, 1)
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	require.EqualValues(t, 2, post.StepNumber)
}

func TestOutcomeSweepFinishesPostedPause(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	s := outcomeStep{OutcomeOffer: e.offer}
	var pauseErr error
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "done" { // the post committed before the driver could finish
			_, pauseErr = e.api.PauseFleetOperation(e.ctx, s.stepToken(), "bob")
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.NoError(t, e.pass())
	require.NoError(t, pauseErr)
	require.Equal(t, FleetDispatchPaused, e.firstStep(t).Dispatch)
	e.stopped(t, FleetPauseUser)
	closed := e.now
	e.now = e.now.Add(time.Minute)
	e.api.OutcomeProfiles = nil
	for range 2 {
		_, err := e.api.ExpireFleetOperations(e.ctx)
		require.NoError(t, err)
		op := e.firstStep(t)
		require.Equal(t, FleetDispatchDispatched, op.Dispatch)
		require.True(t, op.DispatchedAt.Valid)
		require.Equal(t, FleetEvidenceOpen, op.Evidence)
		require.False(t, op.ClosedAt.Valid)
		require.Equal(t, []string{"CREATE", "START", "PAUSE", "DISPATCHED"}, events(t, e.api, e.ctx, &op))
		var permit OutcomeOffer
		require.NoError(t, e.db.Where("permit_id = ?", e.offer.PermitId).Take(&permit).Error)
		require.Equal(t, &closed, permit.ClosedAt)
		require.Equal(t, new(FleetPauseUser), permit.StopCode)
		e.posts(t, 1)
	}
}

func TestSweepLeavesPostedOrdinaryPauseAlone(t *testing.T) {
	e := postFixture(t, "v1", false)
	require.NoError(t, e.api.RDB.DB(e.ctx).AutoMigrate(&IntentPermit{}, &OutcomeOffer{}))
	require.Equal(t, FleetPosted, e.post(t).Outcome)
	_, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, "bob")
	require.NoError(t, err)
	_, err = e.api.ExpireFleetOperations(e.ctx)
	require.NoError(t, err)
	op, err := e.api.fleetOperationByToken(e.ctx, e.op.Token)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPaused, op.Dispatch)
	require.Equal(t, []string{"CREATE", "START", "PAUSE"}, events(t, e.api, e.ctx, op))
}

func TestOutcomeAbortAfterPost(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	s := outcomeStep{OutcomeOffer: e.offer}
	var abortErr error
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "done" { // post committed, finishDriven has not run
			_, abortErr = e.api.abortFleetOperation(e.ctx, s.stepToken(), "intent:trial", false)
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	require.NoError(t, e.pass())
	require.NoError(t, abortErr)
	e.posts(t, 1)
	require.Equal(t, FleetDispatchDispatched, e.firstStep(t).Dispatch)
	e.stopped(t, "")
}

func TestOutcomeWaitingIsNotStalled(t *testing.T) {
	e, op := waitingOutcome(t)
	e.feedback(t, fleetExecutorStall+time.Second, 18, 21)
	_, err := e.api.DriveFleetOperation(e.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	state, err := e.api.FleetExecutor(e.ctx, &FleetOperation{ID: op.ID})
	require.NoError(t, err)
	require.Equal(t, "HELD", state)
	sample := fleetGaugeSample{operations: map[string]float64{}, holds: map[string]float64{}}
	require.NoError(t, e.api.sampleFleetTenant(e.ctx, &sample))
	require.EqualValues(t, 1, sample.operations[FleetDispatchRunning])
	require.Zero(t, sample.oldestRunnable)
	require.NoError(t, e.pass())
	e.posts(t, 1)
}

func TestOutcomeDependencyStillStalls(t *testing.T) {
	e, op := waitingOutcome(t)
	var line FleetOperationLine
	require.NoError(t, e.db.Where("operation_id = ?", op.ID).Take(&line).Error)
	require.NoError(t, e.api.RecordFleetLineRetry(e.ctx, line.ID, FleetHoldPostError, e.now))
	e.now = e.now.Add(fleetExecutorStall)
	_, err := e.api.DriveFleetOperation(e.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	state, err := e.api.FleetExecutor(e.ctx, &op)
	require.NoError(t, err)
	require.Equal(t, "STALLED", state)
}

func TestOutcomeStaleSeal(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.before = func() { e.now = e.now.Add(2 * time.Minute) }
	require.NoError(t, e.pass())
	e.posts(t, 0)
	e.feedback(t, 0, 24, 21)
	require.NoError(t, e.pass())
	require.Equal(t, FleetDispatchAborted, e.firstStep(t).Dispatch)
	e.stopped(t, "")
	require.NoError(t, e.pass())
	var post OutcomePost
	require.NoError(t, e.db.Take(&post).Error)
	require.EqualValues(t, 19, post.After)
}

func TestOutcomeEvidenceSweep(t *testing.T) {
	for _, healthy := range []bool{true, false} {
		t.Run(fmt.Sprint(healthy), func(t *testing.T) {
			e := outcomeSetup(t, actingFixture(t, 1))
			e.feedback(t, 0, 21, 21)
			require.NoError(t, e.pass())
			e.feedback(t, 31*time.Minute, 18, 21)
			e.answer.Complete = healthy
			require.NoError(t, e.api.SweepExpiredFleetOperations(t.Context()))
			e.stopped(t, "EVIDENCE_UNAVAILABLE")
			require.Equal(t, 2, e.reads)
			e.posts(t, 0)
		})
	}
}

func TestOutcomeEvidenceBackAtMinute31CannotPost(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.feedback(t, 0, 21, 21)
	require.NoError(t, e.pass())
	e.feedback(t, 31*time.Minute, 18, 21)
	require.NoError(t, e.pass())
	e.posts(t, 0)
	e.stopped(t, "EVIDENCE_UNAVAILABLE")
}

func TestOutcomeEvidenceDeadlineFromStart(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.feedback(t, 30*time.Minute, 18, 21)
	require.NoError(t, e.pass())
	e.posts(t, 0)
	e.stopped(t, "EVIDENCE_UNAVAILABLE")
}

func TestOutcomeRestoreExpired(t *testing.T) {
	e, read := outcomeLease(t)
	confirm := func() error { return e.api.ConfirmOutcomePermit(e.ctx, 7, "r", "t", "") }
	require.NoError(t, confirm())
	e.now = *read().LeaseUntil
	require.NoError(t, confirm())
	require.Equal(t, new(IntentExecutionExpired), read().StopCode)
	require.Error(t, confirm())
}

func TestInspectSingleMember(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	require.NoError(t, e.db.Create(&Device{TokenReference: rdb.TokenReference{Token: "other"}, DeviceTypeId: e.devs[0].DeviceTypeId}).Error)
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.False(t, x.TrialAllowed)
	require.Contains(t, x.Reasons, "TARGET_CHANGED")
}

func (e *outcomeRun) trialDigest(t *testing.T) string {
	t.Helper()
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.True(t, x.TrialAllowed, x.Reasons)
	require.NotEmpty(t, x.TargetDigest)
	return x.TargetDigest
}

func TestOutcomeDigestUnrelatedSetting(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	checked := e.trialDigest(t)
	before := desiredOf(t, e.api, e.ctx, "dev")
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "other", AttributeValueLong, "9")
	after := desiredOf(t, e.api, e.ctx, "dev")
	require.Greater(t, after.Revision, before.Revision)
	require.NotEqual(t, before.Digest, after.Digest)
	require.Equal(t, checked, e.trialDigest(t))
}

func TestOutcomeDigestReport(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	checked := e.trialDigest(t)
	state := e.db.Model(&DeviceConfigurationState{}).Where("device_id = ?", e.devs[0].ID)
	require.NoError(t, state.Updates(map[string]any{"reported_status": "RECEIVED", "captured_status": "RECEIVED",
		"reported_at": e.now, "captured_reported_at": e.now}).Error)
	require.NoError(t, e.db.Where("device_id = ?", e.devs[0].ID).Delete(&DeviceConfigurationReport{}).Error)
	require.Equal(t, checked, e.trialDigest(t))
}

func TestOutcomeDigestExecutionPolicy(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	checked := e.trialDigest(t)
	_, err := e.api.SetIntentExecutionPolicy(e.ctx, false, alice.Name)
	require.NoError(t, err)
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.True(t, x.TrialAllowed)
	require.Contains(t, x.Reasons, IntentExecutionTenantOff)
	require.Equal(t, checked, x.TargetDigest)
}

func TestOutcomeDigestHardwareGeneration(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	checked := e.trialDigest(t)
	id := e.devs[0].ID
	released := e.now.Add(-time.Hour)
	swap := DeviceReplacement{DeviceId: id, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, e.db.Create(&swap).Error)
	require.NoError(t, e.db.Create(&UnitReplacement{DeviceID: id, Generation: &swap.ID,
		CommandsReleased: &released, UpdatesReleased: &released}).Error)
	require.NotEqual(t, checked, e.trialDigest(t))
}

func TestOutcomeDigestReusedDeviceToken(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	checked := e.trialDigest(t)
	old := e.devs[0]
	require.NoError(t, e.db.Unscoped().Delete(old).Error)
	replacement, err := e.api.CreateDevice(e.ctx, &DeviceCreateRequest{Token: old.Token, DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	require.NotEqual(t, old.ID, replacement.ID)
	setConfigAttr(t, e.api, e.ctx, AttributeScopeShared, "k", AttributeValueLong, "21")
	require.NotEqual(t, checked, e.trialDigest(t))
}

func TestOutcomeDigestProfileVersion(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	checked := e.trialDigest(t)
	var v DeviceProfileVersion
	require.NoError(t, e.db.Where("version = 1").Take(&v).Error)
	snapshot := strings.ReplaceAll(string(v.Snapshot), "prof@1", "prof@2")
	require.NoError(t, e.db.Create(&DeviceProfileVersion{DeviceProfileId: v.DeviceProfileId, Version: 2, Snapshot: datatypes.JSON(snapshot)}).Error)
	require.NoError(t, e.db.Model(&DeviceProfile{}).Where("id = ?", v.DeviceProfileId).Update("active_version", 2).Error)
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.False(t, x.TrialAllowed)
	require.Empty(t, x.TargetDigest)
	e.raw = strings.ReplaceAll(e.raw, "prof@1", "prof@2")
	require.NotEqual(t, checked, e.trialDigest(t))
}

func TestInspectUnapprovedProfile(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	e.api.OutcomeProfiles = nil
	x, err := e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.True(t, x.TrialAllowed)
	require.False(t, x.ActingAvailable)
	require.Contains(t, x.Reasons, "PROFILE_NOT_APPROVED")
	checked := x.TargetDigest
	e.api.OutcomeProfiles = []string{"prof@1"}
	x, err = e.api.InspectOutcomeTarget(e.ctx, e.raw)
	require.NoError(t, err)
	require.True(t, x.ActingAvailable)
	require.Equal(t, checked, x.TargetDigest)
	require.EqualValues(t, e.devs[0].ID, x.Incarnation)
	require.NotEmpty(t, x.TargetDigest)
}

func TestOutcomeForgedDirection(t *testing.T) {
	e := outcomeSetup(t, actingFixture(t, 1))
	for bad, replacement := range map[string]string{
		"DIRECT": "INVERSE", "temp": "other", "actual": "other", `"scale":1,`: `"scale":2,`, `"scale":1}`: `"scale":2}`,
		`"maxSetting":25`: `"maxSetting":26`, `"plausibleMax":60`: `"plausibleMax":70`,
	} {
		y, err := e.api.InspectOutcomeTarget(e.ctx, strings.Replace(e.raw, bad, replacement, 1))
		require.NoError(t, err, bad)
		require.False(t, y.TrialAllowed, bad)
	}
}
