// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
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
		e.run(t, IntentExecutionUnavailable)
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
