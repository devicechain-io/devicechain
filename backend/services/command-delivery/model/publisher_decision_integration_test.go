// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration && claimsfixture

package model

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/test/ownerqual"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func decisionApi(t *testing.T, database string) (*Api, *gorm.DB) {
	t.Helper()
	api := newPostgresApiOn(t, database)
	api.commandBoundary = func(*cj.Row, control.Activation, control.PolicyStamp) control.Action { return control.ActionDefer }
	return api, api.RDB.DB(core.WithSystemContext(t.Context()))
}

// decisionFor is what user-management signs for this boot as it is now.
func decisionFor(t *testing.T, api *Api, boot string) cj.PublisherDecision {
	t.Helper()
	b, err := api.inspectPublisher(t.Context(), "site", boot)
	require.NoError(t, err)
	require.NotNil(t, b)
	return cj.PublisherDecision{DecisionID: "one", Instance: "site", Boot: b.ShadowBoot, ScopeHash: b.ScopeHash, StoppedOrIsolated: true,
		Actor: "ada", Reason: "node burned", Incident: "INC-1", EvidenceChecked: "power is off", Cause: "POD_GONE", DecidedAt: time.Now().UTC()}
}

func TestPublisherDecisionRecordPG(t *testing.T) {
	api, sys := decisionApi(t, "dcpublisherdecision")
	ctx := core.WithTenant(t.Context(), "acme")
	boot := registerReviewBoot(t, sys, "old")
	send := func(token string) {
		cmd, nonce := pgCommand(t, api, ctx, token, "pump", CommandSent, time.Now(), time.Time{}, ""), uuid.NewString()
		require.NoError(t, api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error { return shadowDispatch{api, boot.ShadowBoot}.record(tx, cmd, nonce) }))
	}
	send("first")
	b, err := api.inspectPublisher(t.Context(), "site", boot.BootID)
	require.NoError(t, err)
	require.Len(t, b.Scopes, 1)
	require.Equal(t, "acme", b.Scopes[0].Tenant)
	require.EqualValues(t, 1, b.Sends)
	require.True(t, b.Registered.Complete())

	refused := func(d cj.PublisherDecision, why string) {
		t.Helper()
		out, err := api.decidePublisher(t.Context(), &d, []byte("signed"))
		require.NoError(t, err)
		require.Equal(t, cj.DecisionRefused, out.State, why)
		require.Contains(t, out.Refusal, why)
	}
	d := decisionFor(t, api, boot.BootID)
	send("second")
	refused(d, "has changed")
	d = decisionFor(t, api, boot.BootID)
	require.NoError(t, sys.Exec("UPDATE command_dispatch_reservations SET incarnation=incarnation+1").Error)
	refused(d, "has changed")
	d = decisionFor(t, api, boot.BootID)
	for change, why := range map[time.Duration]string{-16 * time.Minute: "too old", time.Hour: "too old"} {
		stale := d
		stale.DecidedAt = d.DecidedAt.Add(change)
		refused(stale, why)
	}
	other := d
	other.Instance = "peer"
	refused(other, "has changed")
	api.shadow = &shadowSender{boot: boot.ShadowBoot}
	refused(d, "is running")
	api.shadow = &shadowSender{}
	var n int64
	require.NoError(t, sys.Model(&shadowObservation{}).Where("boot_id = ?", boot.BootID).Count(&n).Error)
	require.Zero(t, n, "a refusal records nothing")

	// Without anything left open, the decision removes the registration alone.
	idle := registerReviewBoot(t, sys, "idle")
	e := decisionFor(t, api, idle.BootID)
	out, err := api.decidePublisher(t.Context(), &e, []byte("signed"))
	require.NoError(t, err)
	require.Equal(t, &cj.DecidedPublisher{State: cj.DecisionApplied}, out)
	first := reviewRecord(t, sys, idle.BootID, 0)
	stored, _, err := first.decision()
	require.NoError(t, err)
	require.Equal(t, storedDecision{e, []byte("signed")}, stored)
	require.NotNil(t, first.ObservedAt)

	// The same decision again, signed later and by a UM that no longer sees the boot.
	again := e
	again.DecidedAt, again.Cause, again.Boot.PodName = e.DecidedAt.Add(time.Hour), "DECISION_PENDING", ""
	out, err = api.decidePublisher(t.Context(), &again, []byte("other bytes"))
	require.NoError(t, err)
	require.Equal(t, cj.DecisionApplied, out.State)
	require.Equal(t, first, reviewRecord(t, sys, idle.BootID, 0), "a replay rewrote the record")
	for name, change := range map[string]func(*cj.PublisherDecision){
		"another reason":   func(d *cj.PublisherDecision) { d.Reason = "changed" },
		"another operator": func(d *cj.PublisherDecision) { d.Actor = "bob" },
		"another ID":       func(d *cj.PublisherDecision) { d.DecisionID = "two" },
	} {
		next := e
		change(&next)
		out, err := api.decidePublisher(t.Context(), &next, []byte("signed"))
		require.NoError(t, err)
		require.Equal(t, cj.DecisionRefused, out.State, name)
		require.Contains(t, out.Refusal, "decision one is already recorded", name)
	}
	gone := e
	gone.Boot.BootID = "never"
	refused(gone, "no longer registered")
	b, err = api.inspectPublisher(t.Context(), "site", idle.BootID)
	require.NoError(t, err)
	require.Nil(t, b)
}

// A command-delivery pod crashed with both kinds of send open, in two tenants,
// and was then deleted. Only an operator can end them.
func TestPublisherDecisionEndsSendsPG(t *testing.T) {
	expiry := time.Now().Add(time.Hour)
	f, sys, requests := pgDispatchFixtureSeeded(t, "dcpublisherassume", func(f *dispatchFixture) {
		require.NoError(t, f.db.Model(&Command{}).Where("token = ?", "unknown").UpdateColumn("expires_at", expiry).Error)
	}, "unknown", "begun", "reserved", "late", "peer", "peer-late")
	api := f.API
	api.Dispatch = f.DispatchStore
	require.NoError(t, sys.Exec("TRUNCATE command_shadow_observations, command_shadow_boots CASCADE").Error)
	gone, peer := registerReviewBoot(t, sys, "old"), registerReviewBoot(t, sys, "peer")
	from := func(n int, boot shadowBoot, release string) h.Envelope[h.ReserveRequest] {
		req := requests[n]
		p := &req.Certificate.Producer
		p.BootID, p.PodUID, p.KeyID, p.Release = boot.BootID, boot.PodUID, "key-"+boot.BootID, release
		return req
	}
	var sends [3]h.Envelope[h.Send]
	begin := func(n int, release string) h.SendOnce {
		f.request = from(n, gone, release)
		sends[n] = f.reserve(t)
		right, err := f.BeginSend(f.ctx, sends[n])
		require.NoError(t, err)
		return right
	}
	require.NoError(t, begin(0, "before").Consume(func(time.Time) error { return nil }))
	f.request = from(2, gone, "renewed")
	sends[2] = f.reserve(t)
	f.request = from(4, peer, "before")
	kept := f.reserve(t)

	beta := core.WithTenant(t.Context(), "beta")
	shadow := func(boot shadowBoot, token string) (Command, error) {
		cmd, nonce := pgCommand(t, api, beta, token, "pump", CommandSent, time.Now(), time.Time{}, ""), uuid.NewString()
		require.NoError(t, sys.Exec("UPDATE commands SET dispatch_nonce=? WHERE id=?", nonce, cmd.ID).Error)
		return *loadOrFail(t, api, beta, cmd.ID), api.RDB.DB(beta).Transaction(func(tx *gorm.DB) error {
			s := shadowDispatch{api, boot.ShadowBoot}
			if err := s.lock(tx); err != nil {
				return err
			}
			return s.record(tx, cmd, nonce)
		})
	}
	lost, err := shadow(gone, "lost")
	require.NoError(t, err)
	// More than one batch, and one send from another life of the same tenant.
	for n := range h.MaxPerTenant + 1 {
		_, err := shadow(gone, fmt.Sprintf("more-%d", n))
		require.NoError(t, err)
	}
	require.NoError(t, sys.Exec("UPDATE command_dispatch_reservations SET incarnation=incarnation+1 WHERE command_id=(SELECT id FROM commands WHERE token='more-0')").Error)
	const open = 5 + h.MaxPerTenant
	running, err := shadow(peer, "running")
	require.NoError(t, err)
	state := func(id uint) string {
		var r dispatchReservation
		require.NoError(t, sys.Where("command_id = ?", id).Take(&r).Error)
		return string(r.State)
	}
	first := sends[0].Body.Attempts[0]

	// The review cannot tell a deleted pod from a lost node, so it never ends these.
	review := func(q cj.PublisherReview) (cj.PublisherReviewed, error) { return api.ReviewPublisher(t.Context(), q) }
	census := shadowReview{db: api.RDB.Database}
	look, err := census.begin(t.Context(), gone.BootID)
	require.NoError(t, err)
	absent := cleanShadowLook(look)
	absent.PodState = "UID_ABSENT"
	refusedReview, err := review(cj.PublisherReview{Finish: &absent})
	require.ErrorContains(t, err, "pod absence")
	require.Equal(t, cj.PublisherReviewed{}, refusedReview)
	boots := []cj.ShadowBoot{gone.ShadowBoot, peer.ShadowBoot}
	slices.SortFunc(boots, func(a, b cj.ShadowBoot) int { return strings.Compare(a.BootID, b.BootID) })
	require.NoError(t, sys.Create(&shadowBoot{ShadowBoot: cj.ShadowBoot{BootID: "aaa"}, ProcessKeyID: "aaa", StartedAt: time.Now()}).Error)
	page, err := review(cj.PublisherReview{})
	require.NoError(t, err)
	require.Equal(t, boots, page.Boots, "a row without a pod hides no other")
	page, err = review(cj.PublisherReview{After: boots[0].BootID})
	require.NoError(t, err)
	require.Equal(t, boots[1:], page.Boots)
	require.Equal(t, "UNKNOWN", state(first.CommandID))

	// A right lasts under two seconds, so this one is taken just before the decision.
	begun := begin(1, "renewed")
	got, err := review(cj.PublisherReview{Inspect: gone.BootID, Instance: "site"})
	require.NoError(t, err)
	require.EqualValues(t, open, got.Blocked.Sends)
	require.Len(t, got.Blocked.Scopes, 3)
	d := decisionFor(t, api, gone.BootID)
	decide := func(signed string) (cj.PublisherReviewed, error) {
		return review(cj.PublisherReview{Decide: []byte(signed), Decided: &d})
	}

	// Crash directly after the record. The process, if it still runs, sends nothing more.
	_, refused, err := api.recordDecision(t.Context(), d, []byte("signed"))
	require.NoError(t, err)
	require.Nil(t, refused)
	t.Run("fence", func(t *testing.T) {
		err := begun.Consume(func(time.Time) error { t.Error("a decided process sent"); return nil })
		require.ErrorIs(t, err, errBootDecided)
		f.request = from(3, gone, "before")
		_, err = f.ReserveDispatch(f.ctx, f.request)
		require.ErrorIs(t, err, errBootDecided)
		_, err = f.BeginSend(f.ctx, sends[2])
		require.ErrorIs(t, err, errBootDecided)
		_, err = shadow(gone, "fenced")
		require.ErrorIs(t, err, errBootDecided)
		_, err = census.begin(t.Context(), gone.BootID)
		require.ErrorIs(t, err, errBootDecided)
		f.request = from(5, peer, "before")
		f.reserve(t)
	})
	got, err = review(cj.PublisherReview{Inspect: gone.BootID, Instance: "site"})
	require.NoError(t, err)
	require.Equal(t, "one", got.Blocked.DecisionID)

	// One tenant cannot be ended yet. The others are, and the answer names it.
	hold := func(incarnation string) {
		require.NoError(t, sys.Exec("UPDATE command_dispatch_gates SET incarnation="+incarnation).Error)
	}
	hold("incarnation+1")
	const odd = "UPDATE command_dispatch_reservations SET attempt = %s WHERE command_id=(SELECT id FROM commands WHERE token='more-0')"
	require.NoError(t, sys.Exec(fmt.Sprintf(odd, "(attempt::jsonb #- '{Holder,KeyID}')::text")).Error)
	got, err = decide("signed again")
	require.NoError(t, err)
	require.Equal(t, cj.DecisionPending, got.Decided.State)
	require.Equal(t, "acme", got.Decided.Tenant)
	require.Equal(t, "HANDED_OFF", state(lost.ID))
	var left int64
	require.NoError(t, unresolved(sys, "beta").Where("attempt::jsonb #>> '{Holder,BootID}' = ?", gone.BootID).Count(&left).Error)
	require.EqualValues(t, 1, left, "one call ends every batch, and gives up on a send it cannot match")
	require.Equal(t, "UNKNOWN", state(first.CommandID))
	reviewRecord(t, sys, gone.BootID, 1)
	hold("incarnation-1")
	require.NoError(t, sys.Exec(fmt.Sprintf(odd, "jsonb_set(attempt::jsonb, '{Holder,KeyID}', '\"\"')::text")).Error)

	got, err = decide("signed again")
	require.NoError(t, err)
	require.Equal(t, &cj.DecidedPublisher{State: cj.DecisionApplied}, got.Decided)
	record := reviewRecord(t, sys, gone.BootID, 0)
	require.Equal(t, shadowAssumed, record.State)
	digest := h.Digest(sha256.Sum256([]byte("signed")))
	assumed := h.Disposition{Kind: h.OperatorAssumed, DecisionID: "one", Quiescence: h.NodeOffOrIsolated, DecisionHash: digest}
	for _, send := range sends {
		a := send.Body.Attempts[0]
		r, err := storedAttempt(f.db, a.Request.Binding)
		require.NoError(t, err)
		status, err := attemptStatus(f.db, r)
		require.NoError(t, err)
		require.Equal(t, h.HandedOff, status.State, "never recorded as not sent")
		require.Equal(t, assumed, status.Disposition)
		require.False(t, status.MayFollow(), "assumed is not confirmed")
		_, won, err := api.ReleaseClaim(f.ctx, a.CommandID, a.WinningNonce)
		require.NoError(t, err)
		require.False(t, won, "sent again")
		require.Equal(t, CommandSent.String(), loadOrFail(t, api, f.ctx, a.CommandID).Status)
	}
	_, won, err := api.ReleaseClaim(beta, lost.ID, lost.DispatchNonce.String)
	require.NoError(t, err)
	require.False(t, won, "sent again")
	var receipts int64
	require.NoError(t, sys.Model(&handoffReceipt{}).Where("phase = 'OPERATOR_ASSUMED' AND digest = ?", digest[:]).Count(&receipts).Error)
	require.EqualValues(t, open, receipts)
	require.Equal(t, "RESERVED", state(kept.Body.Attempts[0].CommandID), "another process")
	require.Equal(t, "IN_FLIGHT", state(running.ID), "another process")

	// Neither a replay, nor a late answer, nor the next review changes any of it.
	got, err = decide("signed again")
	require.NoError(t, err)
	require.Equal(t, cj.DecisionApplied, got.Decided.State)
	_, err = f.SettleDispatch(f.ctx, h.Envelope[h.Settlement]{Certificate: sends[0].Certificate, Body: h.Settlement{
		Attempt: first, SendHash: testDigest(sends[0]), Outcome: h.ConfirmedHandoff, EvidenceHash: h.Digest{1}}})
	require.Error(t, err)
	_, err = census.begin(t.Context(), peer.BootID)
	require.NoError(t, err)
	require.Equal(t, record, reviewRecord(t, sys, gone.BootID, 0))
	f.request = from(3, gone, "before")
	_, err = f.ReserveDispatch(f.ctx, f.request)
	require.ErrorIs(t, err, errBootDecided, "without a registration")
	_, _, err = api.ExpireStale(f.ctx, expiry.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, OutcomeUnknown.String(), loadOrFail(t, api, f.ctx, first.CommandID).Outcome.String)
}

// Every answer user-management reads for a list of blocked publishers and for a
// review must survive the owner listener, which signs only a canonical one.
func TestPublisherAnswersOnListenerPG(t *testing.T) {
	api, sys := decisionApi(t, "dcpublisheranswers")
	require.NoError(t, sys.Exec("TRUNCATE command_shadow_observations, command_shadow_boots CASCADE").Error)
	boot := commandOwnerFixture(control.ModeShadow, time.Now().UTC()).Boot
	boot.ImageDigest = fmt.Sprintf("sha256:%064x", 1)
	owner := ownerqual.New(t, boot)
	tr := cj.NewOwnerTransport(owner.OwnerProcess, api)
	srv := tr.OwnerServerForTest(t, owner.Table)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.ServeTLS(cj.LimitOwnerConnections(l), "", "") }()
	t.Cleanup(func() { _ = srv.Close() })
	ask := func(q cj.PublisherReview) cj.PublisherReviewed {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), cj.OwnerRPCTimeout)
		defer cancel()
		end, _ := ctx.Deadline()
		raw, err := cj.NewPublisherReviewChallenge(owner.Boot, end.UTC(), q)
		require.NoError(t, err)
		request := owner.Sign(t, cj.PurposeIdentify, raw)
		answer, peer, err := cj.CallOwnerForTest(ctx, l.Addr().String(), owner.Boot, cj.CollectorKeys{Live: owner.Live}, "identify", request)
		require.NoError(t, err)
		out, err := cj.VerifyPublisherReview(peer, request, answer, owner.Live, time.Now())
		require.NoError(t, err)
		return out
	}

	require.Equal(t, cj.PublisherReviewed{}, ask(cj.PublisherReview{}), "nothing is registered")
	stopped := registerReviewBoot(t, sys, "old")
	require.Equal(t, []cj.ShadowBoot{stopped.ShadowBoot}, ask(cj.PublisherReview{}).Boots)
	require.Equal(t, cj.PublisherReviewed{}, ask(cj.PublisherReview{After: stopped.BootID}), "the page after the last boot")
	blocked := ask(cj.PublisherReview{Inspect: stopped.BootID}).Blocked
	require.Equal(t, stopped.ShadowBoot, blocked.ShadowBoot)
	require.Empty(t, blocked.Scopes, "it holds no send")
	require.Equal(t, cj.PublisherReviewed{}, ask(cj.PublisherReview{Inspect: "gone"}))
	require.Equal(t, stopped.ShadowBoot, ask(cj.PublisherReview{Begin: stopped.BootID}).Look.ShadowBoot)
}
