// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package gateclient

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/handoff/identity/workload"
	"github.com/stretchr/testify/require"
)

type gatePod struct {
	status int
	err    error
	answer func(body []byte) []byte
}

type gateRig struct {
	pods   []gatePod
	bodies [][]byte
	pauses []time.Duration
	GateClient
	seal    handoff.Envelope[handoff.Intent]
	reply   func(d *handoff.Envelope[handoff.Drained])
	verdict error
}

func newGateRig(pods ...gatePod) *gateRig {
	r := &gateRig{pods: pods}
	r.seal.Body = handoff.Intent{Binding: handoff.Binding{Activation: control.PolicyStamp{Tenant: "acme"}, Incarnation: 2, RequestID: "req"}}
	r.GateClient = GateClient{
		Resolve: func(context.Context) ([]string, error) { return []string{"a", "b", "c", "d"}[:len(r.pods)], nil },
		Call: func(_ context.Context, ip, step string, body []byte) ([]byte, controljournal.OwnerBoot, int, error) {
			r.bodies = append(r.bodies, body)
			p := r.pods[ip[0]-'a']
			var out []byte
			if p.answer != nil {
				out = p.answer(body)
			}
			return out, controljournal.OwnerBoot{PodUID: "uid"}, p.status, p.err
		},
		Verify: func(context.Context, handoff.Envelope[handoff.Drained], handoff.Intent, handoff.Digest, time.Time) error {
			return r.verdict
		},
		Pause: func(ctx context.Context, d time.Duration) error {
			r.pauses = append(r.pauses, d)
			time.Sleep(time.Millisecond)
			return ctx.Err()
		},
	}
	return r
}

func (r *gateRig) drain() gatePod {
	return gatePod{status: 200, answer: func(body []byte) []byte {
		var d handoff.Envelope[handoff.Drained]
		d.Certificate.Operation = handoff.OpDrained
		d.Certificate.Producer = handoff.Producer{Workload: controljournal.CommandDelivery, PodUID: "uid"}
		d.Body = handoff.Drained{Intent: r.seal.Body, SealHash: sha256.Sum256(body), State: handoff.GateDrained}
		if r.reply != nil {
			r.reply(&d)
		}
		out, _ := json.Marshal(d)
		return out
	}}
}

func ctxFor(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	t.Cleanup(cancel)
	return ctx
}

func (r *gateRig) seals(t *testing.T) error {
	_, err := r.Seal(ctxFor(t), r.seal)
	return err
}

func TestGateClientNeverReadsAnErrorAsAnAnswer(t *testing.T) {
	for name, pod := range map[string]gatePod{
		"conflict (a lost commit)": {status: 409}, "old pod": {status: 404}, "unavailable": {status: 503},
		"throttled": {status: 429}, "timeout": {err: context.DeadlineExceeded}, "broken connection": {err: errors.New("EOF")},
	} {
		r := newGateRig(pod)
		require.ErrorIs(t, r.seals(t), ErrGateUnknown, name)
		require.ErrorIs(t, r.Reopen(ctxFor(t), handoff.Envelope[handoff.Decision]{}), ErrGateUnknown, name)
	}
	r := newGateRig(gatePod{status: 200, answer: func([]byte) []byte { return []byte(`{"ok":1}`) }})
	require.ErrorIs(t, r.Reopen(ctxFor(t), handoff.Envelope[handoff.Decision]{}), ErrGateUnknown)
	r = newGateRig(gatePod{status: 200, answer: func([]byte) []byte { return []byte(`{}`) }})
	require.NoError(t, r.Reopen(t.Context(), handoff.Envelope[handoff.Decision]{}))
}

func TestGateClientRetriesTheSameSignedEnvelopeOnAnotherPod(t *testing.T) {
	r := newGateRig(gatePod{status: 404}, gatePod{err: errors.New("no route")}, gatePod{status: 409})
	r.pods = append(r.pods, r.drain())
	r.Pause = func(context.Context, time.Duration) error { return errors.New("no second round") }
	for range 20 { // one round must reach the good pod wherever the shuffle puts it
		_, err := r.Seal(t.Context(), r.seal)
		require.NoError(t, err)
	}
	for _, b := range r.bodies {
		require.Equal(t, r.bodies[0], b, "a retry signed anew")
	}
	want, _ := workload.Canonical(r.seal)
	require.Equal(t, want, r.bodies[0])
}

func TestGateClientVerifiesTheDrainCompletely(t *testing.T) {
	other := handoff.Intent{Binding: handoff.Binding{Incarnation: 9}}
	for name, bend := range map[string]func(*gateRig, *handoff.Envelope[handoff.Drained]){
		"another intent": func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Body.Intent = other },
		"another tenant": func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) {
			d.Body.Intent.Binding.Activation = control.PolicyStamp{Tenant: "rival"}
		},
		"old incarnation":   func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Body.Intent.Binding.Incarnation = 1 },
		"another seal":      func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Body.SealHash = handoff.Digest{1} },
		"not drained":       func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Body.State = handoff.GateSealed },
		"attempts remain":   func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Body.Outstanding = 1 },
		"another operation": func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Certificate.Operation = handoff.OpSeal },
		"another service": func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) {
			d.Certificate.Producer.Workload = "device-management"
		},
		"another boot":  func(_ *gateRig, d *handoff.Envelope[handoff.Drained]) { d.Certificate.Producer.PodUID = "imposter" },
		"bad signature": func(r *gateRig, _ *handoff.Envelope[handoff.Drained]) { r.verdict = errors.New("signature") },
	} {
		r := newGateRig()
		r.reply = func(d *handoff.Envelope[handoff.Drained]) { bend(r, d) }
		r.pods = []gatePod{r.drain()}
		bend(r, &handoff.Envelope[handoff.Drained]{}) // sets the verdict for the signature case
		require.ErrorIs(t, r.seals(t), ErrGateUnknown, name)
	}
	r := newGateRig()
	r.pods = []gatePod{r.drain()}
	require.NoError(t, r.seals(t))
}

func TestGateClientBacksOffWhenThrottled(t *testing.T) {
	r := newGateRig(gatePod{status: 429}, gatePod{status: 429})
	r.Pause = func(_ context.Context, d time.Duration) error {
		if r.pauses = append(r.pauses, d); len(r.pauses) == 3 {
			r.pods = []gatePod{r.drain()}
		}
		return nil
	}
	_, err := r.Seal(t.Context(), r.seal)
	require.NoError(t, err)
	for i, d := range r.pauses {
		require.GreaterOrEqual(t, d, 500*time.Millisecond<<min(i, 3), "a 429 backs off")
	}
}

func TestGateClientIsOffWithoutEnforcement(t *testing.T) {
	var gate handoff.Gate = NewGateClient(nil, nil) // a typed nil must refuse, not panic
	_, err := gate.Seal(t.Context(), handoff.Envelope[handoff.Intent]{})
	require.ErrorIs(t, err, ErrGateUnknown)
	err = gate.Reopen(t.Context(), handoff.Envelope[handoff.Decision]{})
	require.ErrorIs(t, err, ErrGateUnknown)
}

func TestGateClientViewsOnlyItsOwnTenant(t *testing.T) {
	good := handoff.Binding{Activation: control.PolicyStamp{Tenant: "acme", Epoch: 3, Revision: 2}, Incarnation: 2, CDErasureEpoch: 4, GateSequence: 9}
	view := func(ctx context.Context, b handoff.Binding) (handoff.Binding, error) {
		raw, _ := json.Marshal(b)
		r := newGateRig(gatePod{status: 200, answer: func([]byte) []byte { return raw }})
		got, err := r.View(ctx)
		for _, body := range r.bodies {
			require.Equal(t, "acme", string(body))
		}
		return got, err
	}
	ctx := core.WithTenant(ctxFor(t), "acme")
	got, err := view(ctx, good)
	require.NoError(t, err)
	require.Equal(t, good, got)
	for name, bend := range map[string]func(*handoff.Binding){
		"another tenant": func(b *handoff.Binding) { b.Activation.Tenant = "rival" },
		"a request":      func(b *handoff.Binding) { b.RequestID = "req" },
		"no gate":        func(b *handoff.Binding) { b.GateSequence = 0 },
	} {
		bad := good
		bend(&bad)
		_, err := view(core.WithTenant(ctxFor(t), "acme"), bad)
		require.ErrorIs(t, err, ErrGateUnknown, name)
	}
	r := newGateRig(gatePod{status: 404})
	_, err = r.View(core.WithTenant(ctxFor(t), "acme"))
	require.ErrorIs(t, err, ErrGateUnknown, "an old pod")
	_, err = view(t.Context(), good)
	require.ErrorIs(t, err, ErrGateUnknown, "no tenant")
	var none *GateClient
	_, err = none.View(ctx)
	require.ErrorIs(t, err, ErrGateUnknown)
}
