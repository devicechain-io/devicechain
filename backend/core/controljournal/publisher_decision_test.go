// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"strings"
	"testing"
	"time"

	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/stretchr/testify/require"
)

func TestOwnerPublisherDecision(t *testing.T) {
	f := newOperationFixture(t)
	b := f.op.Boot
	b.Area = CommandDelivery
	f.enrol(t, b, f.issuer)
	good := PublisherDecision{DecisionID: "one", Instance: b.Instance, Boot: ShadowBoot{BootID: "b", PodName: "cd", PodUID: "u"}, ScopeHash: h.Digest{1},
		StoppedOrIsolated: true, Actor: "ada", Reason: "why", Incident: "INC", EvidenceChecked: "power", Cause: "POD_GONE", DecidedAt: f.now}
	decide := func(evidence []byte, reply PublisherReviewed) (got *PublisherDecision, err error) {
		addr := serveWire(t, NewOwnerTransport(f.p, reviewAPI{&wireAPI{}, func(q PublisherReview) (PublisherReviewed, error) {
			got = q.Decided
			require.Equal(t, evidence, q.Decide)
			return reply, nil
		}}), nil)
		data, err := NewPublisherReviewChallenge(b, time.Now().UTC().Add(time.Second), PublisherReview{Decide: evidence})
		require.NoError(t, err)
		request := signed(t, PurposeIdentify, f.issuer, data)
		answer, peer, err := callOwner(t.Context(), addr, b, f.keys(), "identify", request)
		if err != nil {
			return got, err
		}
		_, err = VerifyPublisherReview(peer, request, answer, f.keys().Live, time.Now())
		return got, err
	}
	applied := PublisherReviewed{Decided: &DecidedPublisher{State: DecisionApplied}}
	raw, err := EncodePublisherDecision(good)
	require.NoError(t, err)
	evidence := signed(t, PurposePublisherDecision, f.issuer, raw)
	got, err := decide(evidence, applied)
	require.NoError(t, err)
	require.Equal(t, good, *got)
	_, err = decide(evidence, PublisherReviewed{})
	require.Error(t, err, "an answer without a result")

	foreign := good
	foreign.Instance = "peer"
	other, err := EncodePublisherDecision(foreign)
	require.NoError(t, err)
	for name, bad := range map[string][]byte{
		"another purpose":  signed(t, PurposeIdentify, f.issuer, raw),
		"another key":      signed(t, PurposePublisherDecision, f.p.key, raw),
		"another instance": signed(t, PurposePublisherDecision, f.issuer, other),
		"altered":          append(append([]byte{}, evidence[:len(evidence)-1]...), ' '),
	} {
		got, err := decide(bad, applied)
		require.Error(t, err, name)
		require.Nil(t, got, name)
	}

	for name, change := range map[string]func(*PublisherDecision){
		"statement": func(d *PublisherDecision) { d.StoppedOrIsolated = false },
		"actor":     func(d *PublisherDecision) { d.Actor = "" },
		"reason":    func(d *PublisherDecision) { d.Reason = strings.Repeat("a", 1025) },
		"scope":     func(d *PublisherDecision) { d.ScopeHash = h.Digest{} },
		"time":      func(d *PublisherDecision) { d.DecidedAt = time.Time{} },
	} {
		d := good
		change(&d)
		_, err := EncodePublisherDecision(d)
		require.Error(t, err, name)
		require.False(t, d.Repeats(good) && name != "time", name)
	}
}

func TestHashPublisherScope(t *testing.T) {
	boot := ShadowBoot{BootID: "b", PodName: "cd", PodUID: "u"}
	scopes := func() []PublisherScope {
		return []PublisherScope{{"acme", 1, "shadow", 2}, {"beta", 4, "mqtt", 1}}
	}
	first, err := HashPublisherScope("site", boot, scopes())
	require.NoError(t, err)
	for name, change := range map[string]func(*string, *ShadowBoot, []PublisherScope){
		"instance":      func(i *string, _ *ShadowBoot, _ []PublisherScope) { *i = "peer" },
		"boot":          func(_ *string, b *ShadowBoot, _ []PublisherScope) { b.BootID = "next" },
		"reused tenant": func(_ *string, _ *ShadowBoot, s []PublisherScope) { s[1].Incarnation++ },
		"another send":  func(_ *string, _ *ShadowBoot, s []PublisherScope) { s[0].Sends++ },
		"sender":        func(_ *string, _ *ShadowBoot, s []PublisherScope) { s[0].Workload = "mqtt" },
	} {
		instance, b, s := "site", boot, scopes()
		change(&instance, &b, s)
		next, err := HashPublisherScope(instance, b, s)
		require.NoError(t, err)
		require.NotEqual(t, first, next, name)
	}
	many := make([]PublisherScope, 5000)
	_, err = HashPublisherScope("site", boot, many)
	require.NoError(t, err, "more scopes than one owner message can carry")
}
