// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/stretchr/testify/require"
)

type decisionFixture struct {
	*PublisherDecisions
	boot    cj.BlockedPublisher
	gone    bool // no longer registered
	fleet   []pod
	liveKey string
	noNode  bool
	endErr  error
	calls   []string
	absence error
	sent    cj.PublisherDecision
}

func newDecisions() *decisionFixture {
	l := publisherLook()
	f := &decisionFixture{boot: cj.BlockedPublisher{ShadowBoot: l.ShadowBoot, NodeName: l.NodeName, Registered: l.Registered, ScopeHash: h.Digest{7}}}
	f.PublisherDecisions = &PublisherDecisions{instance: "site", PublisherRecovery: &PublisherRecovery{now: time.Now,
		pods: func(context.Context) ([]pod, error) { return f.fleet, nil },
		live: func(context.Context, pod) (cj.OwnerBoot, error) { return cj.OwnerBoot{KeyID: f.liveKey}, nil },
		review: func(_ context.Context, q cj.PublisherReview) (out cj.PublisherReviewed, err error) {
			switch {
			case q.Decide != nil:
				f.calls = append(f.calls, "decide")
				out.Decided = &cj.DecidedPublisher{State: cj.DecisionApplied}
			case q.Inspect != "" && !f.gone:
				b := f.boot
				out.Blocked = &b
			case q.Inspect == "" && q.After == "":
				out.Boots = []cj.ShadowBoot{f.boot.ShadowBoot}
			}
			return out, nil
		}},
		nodeGone: func(context.Context, cj.BlockedPublisher) (bool, error) { return f.noNode, nil },
		ended:    func(context.Context, cj.ShadowLook, []pod) error { return f.endErr },
		absent: func(context.Context, cj.ShadowLook) error {
			f.calls = append(f.calls, "brokers")
			return f.absence
		},
		sign: func(_ context.Context, purpose cj.ActivationPurpose, raw []byte) ([]byte, error) {
			f.calls = append(f.calls, "sign "+string(purpose))
			return raw, json.Unmarshal(raw, &f.sent)
		},
	}
	return f
}

func (f *decisionFixture) running(key string) {
	var p pod
	p.Metadata.Name, p.Metadata.UID = f.boot.PodName, f.boot.PodUID
	p.Status.ContainerStatuses = []containerState{{ContainerID: "c", RestartCount: 1}}
	p.Status.ContainerStatuses[0].State.Running = &runningState{}
	f.fleet, f.liveKey = []pod{p}, key
}

func (f *decisionFixture) request() cj.PublisherDecision {
	return cj.PublisherDecision{DecisionID: "one", Boot: cj.ShadowBoot{BootID: f.boot.BootID, PodUID: f.boot.PodUID}, ScopeHash: f.boot.ScopeHash,
		StoppedOrIsolated: true, Actor: "ada", Reason: "node burned", Incident: "INC-1", EvidenceChecked: "power is off"}
}

func TestPublisherCause(t *testing.T) {
	for name, c := range map[string]struct {
		plant     func(*decisionFixture)
		cause     string
		decidable bool
	}{
		"deleted after a crash":  {func(*decisionFixture) {}, PublisherPodGone, true},
		"node deleted":           {func(f *decisionFixture) { f.running("next"); f.noNode = true }, PublisherNodeGone, true},
		"brokers replaced":       {func(f *decisionFixture) { f.running("next"); f.boot.BrokersChanged = true }, PublisherBrokersChanged, true},
		"review still possible":  {func(f *decisionFixture) { f.running("next") }, PublisherUnderReview, false},
		"brokers, but not ended": {func(f *decisionFixture) { f.running("next"); f.boot.BrokersChanged, f.endErr = true, errReview }, PublisherUnderReview, false},
		"decided":                {func(f *decisionFixture) { f.boot.DecisionID = "one" }, PublisherDecided, false},
		"still answers":          {func(f *decisionFixture) { f.running("old"); f.noNode, f.boot.BrokersChanged = true, true }, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDecisions()
			c.plant(f)
			blocks, next, err := f.Blocked(t.Context(), "")
			require.NoError(t, err)
			require.Equal(t, f.boot.BootID, next)
			if c.cause == "" {
				require.Empty(t, blocks)
			} else {
				require.Len(t, blocks, 1)
				require.Equal(t, c.cause, blocks[0].Cause)
			}
			out, err := f.Decide(t.Context(), f.request(), func(context.Context) error { return nil })
			require.NoError(t, err)
			if c.decidable || c.cause == PublisherDecided {
				require.Equal(t, cj.DecisionApplied, out.State)
				require.Equal(t, c.cause, f.sent.Cause)
				return
			}
			require.Equal(t, cj.DecisionRefused, out.State)
			require.NotEmpty(t, out.Refusal)
			require.Empty(t, f.calls, "nothing was signed or sent")
		})
	}
}

func TestPublisherDecisionOrder(t *testing.T) {
	ok := func(context.Context) error { return nil }
	f := newDecisions()
	stood := 0
	out, err := f.Decide(t.Context(), f.request(), func(context.Context) error { stood++; return nil })
	require.NoError(t, err)
	require.Equal(t, cj.DecisionApplied, out.State)
	require.Equal(t, 1, stood)
	require.Equal(t, []string{"brokers", "sign publisher-decision-v1", "decide"}, f.calls)
	require.Equal(t, "site", f.sent.Instance)
	require.Equal(t, f.boot.ShadowBoot, f.sent.Boot)
	require.Equal(t, "ada", f.sent.Actor)

	for name, plant := range map[string]func(*decisionFixture, *cj.PublisherDecision){
		"still connected":     func(f *decisionFixture, _ *cj.PublisherDecision) { f.absence = errReview },
		"no statement":        func(_ *decisionFixture, d *cj.PublisherDecision) { d.StoppedOrIsolated = false },
		"another pod":         func(_ *decisionFixture, d *cj.PublisherDecision) { d.Boot.PodUID = "peer" },
		"no reason":           func(_ *decisionFixture, d *cj.PublisherDecision) { d.Reason = " " },
		"no incident":         func(_ *decisionFixture, d *cj.PublisherDecision) { d.Incident = "" },
		"no checked evidence": func(_ *decisionFixture, d *cj.PublisherDecision) { d.EvidenceChecked = "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newDecisions()
			d := f.request()
			plant(f, &d)
			out, err := f.Decide(t.Context(), d, ok)
			require.NoError(t, err)
			require.Equal(t, cj.DecisionRefused, out.State)
			require.NotEmpty(t, out.Refusal)
			if !d.StoppedOrIsolated {
				require.Contains(t, out.Refusal, "stopped or isolated")
			}
			require.NotContains(t, f.calls, "decide")
		})
	}

	f = newDecisions()
	denied := errors.New("signed out")
	_, err = f.Decide(t.Context(), f.request(), func(context.Context) error { return denied })
	require.ErrorIs(t, err, denied)
	require.Empty(t, f.calls, "an ended sign-in signs nothing")

	// A lost answer: the boot is gone, and only command-delivery knows why.
	f = newDecisions()
	f.gone = true
	out, err = f.Decide(t.Context(), f.request(), ok)
	require.NoError(t, err)
	require.Equal(t, cj.DecisionApplied, out.State)
	require.Equal(t, []string{"sign publisher-decision-v1", "decide"}, f.calls)
}

func TestNodeGoneAndPublisherAbsent(t *testing.T) {
	set, broker := stableBrokers()
	status, uid := http.StatusOK, "node-uid"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/nodes/node":
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"name": "node", "uid": uid}})
		case "/apis/apps/v1/namespaces/ns/statefulsets/dc-nats":
			_ = json.NewEncoder(w).Encode(set)
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{}, "items": []pod{broker}})
		}
	}))
	defer s.Close()
	r := ownerReviewer{client: s.Client(), base: s.URL, namespace: "ns"}
	for _, c := range []struct {
		status    int
		uid       string
		gone, bad bool
	}{{200, "node-uid", false, false}, {200, "replacement", true, false}, {404, "", true, false}, {403, "", false, true}, {500, "", false, true}} {
		status, uid = c.status, c.uid
		gone, err := r.nodeGone(t.Context(), "node", "node-uid")
		require.Equal(t, c.gone, gone, c)
		require.Equal(t, c.bad, err != nil, c)
	}
	gone, err := r.nodeGone(t.Context(), "", "node-uid")
	require.NoError(t, err)
	require.False(t, gone, "an unnamed node proves nothing")

	l := publisherLook()
	answer := func(absent bool, restart bool) error {
		return r.publisherAbsent(t.Context(), l, func(_ context.Context, l cj.ShadowLook, pods map[string]string) (cj.ShadowBrokerObservation, error) {
			o := cj.ShadowBrokerObservation{Direct: true, BootID: l.BootID, LookID: l.LookID, Servers: map[string]cj.ShadowServerObservation{}}
			for name, uid := range maps.All(pods) {
				o.Servers[name] = cj.ShadowServerObservation{PodUID: uid, ID: name, Absent: absent}
			}
			if restart {
				broker.Status.ContainerStatuses[1].ContainerID = "restarted"
			}
			return o, nil
		})
	}
	require.NoError(t, answer(true, false))
	require.ErrorContains(t, answer(false, false), "disconnect")
	require.ErrorIs(t, answer(true, true), errInconclusive)
}

func TestNoBlockedPublisherIsAnEmptyPage(t *testing.T) {
	f := newDecisions()
	blocks, next, err := f.Blocked(t.Context(), f.boot.BootID)
	require.NoError(t, err)
	require.Empty(t, blocks)
	require.Empty(t, next, "a cursor here would never end the listing")
}
