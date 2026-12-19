// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	h "github.com/devicechain-io/dc-microservice/handoff"
)

func TestTransportAuthority(t *testing.T) {
	f := setup(t)
	for _, tc := range []struct {
		name      string
		transport h.Transport
		site      h.Site
	}{
		{cd, h.MQTT, h.SiteMQTT},
		{lwm, h.LwM2M, h.SiteLwM2MLive},
		{lwm, h.LwM2M, h.SiteLwM2MWake},
		{spark, h.Sparkplug, h.SiteSparkplugLive},
		{spark, h.Sparkplug, h.SiteSparkplugWake},
		{lpwan, h.LPWAN, h.SiteLPWAN},
		{pull, h.HTTPPull, h.SiteHTTPPull},
	} {
		t.Run(string(tc.site), func(t *testing.T) {
			g, key := f.grant(t, tc.name, cd, h.OpReserve)
			_, want := f.certify(t, g)
			ctx := f.ctx
			if tc.name != cd {
				ctx, _ = f.service(t, tc.name, auth.CommandClaim)
			}
			r := h.ReserveRequest{Binding: f.binding, CommandToken: "cmd", Transport: tc.transport, Site: tc.site}
			e, _ := roundTrip(t, ctx, f, g, key, r, want)
			if tc.name != cd {
				read, _ := f.service(t, tc.name, auth.DeviceRead)
				other, _ := f.service(t, dm, auth.CommandClaim)
				_, err := Verify(f.ctx, e, want, f.now, nil)
				require.ErrorIs(t, err, auth.ErrForbidden)
				_, err = Verify(read, e, want, f.now, nil)
				require.ErrorIs(t, err, auth.ErrForbidden)
				_, err = Verify(other, e, want, f.now, nil)
				require.ErrorIs(t, err, auth.ErrForbidden)
				e.Body.Transport, e.Body.Site = h.MQTT, h.SiteMQTT
			} else {
				e.Body.Transport, e.Body.Site = h.HTTPPull, h.SiteHTTPPull
			}
			_, err := Verify(ctx, resign(t, key, e), want, f.now, nil)
			require.ErrorIs(t, err, ErrEnvelope)
		})
	}
}

func TestSignedAttemptChain(t *testing.T) {
	f := setup(t)
	ctx, _ := f.service(t, pull, auth.CommandClaim)
	holder, key := f.grant(t, pull, cd, h.OpGetAttempt)
	_, want := f.certify(t, holder)
	roundTrip(t, ctx, f, holder, key, f.binding, want)
	gate, gateKey := f.grant(t, cd, pull, h.OpReserved)
	_, reply := f.certify(t, gate)
	reply.Holder = holder.Producer
	a := h.Attempt{
		Request:        h.ReserveRequest{Binding: f.binding, CommandToken: "cmd", Transport: h.HTTPPull, Site: h.SiteHTTPPull},
		ReservationID:  "cd34d735-89cb-41b2-89b4-31ea38986401",
		Number:         1,
		Holder:         holder.Producer,
		CommandID:      22,
		CreatedAt:      f.now,
		DeviceID:       54,
		DeviceToken:    "device",
		Point:          "point",
		Effect:         control.Effect{Stamp: control.Stamp{Class: control.ClassManual, Writer: "principal:caller"}, Kind: control.KindDirect},
		PayloadHash:    h.Digest{1},
		PreviousStatus: "PENDING",
		WinningNonce:   "nonce",
		Admission:      h.Admission{Result: control.OutcomeAdmitted, ObservedAt: f.now, ValidUntil: f.now.Add(time.Second)},
		StartBefore:    f.now.Add(time.Second),
	}
	roundTrip(t, f.ctx, f, gate, gateKey, h.Reservation{Attempt: a, Remaining: time.Second}, reply)
	b := a
	b.Request.Binding.RequestID = "679613d2-f854-4a03-9643-613f9b75b39d"
	b.ReservationID = "1749a66d-acd2-4fce-8eb1-e1273128cfac"
	b.CommandID, b.Request.CommandToken, b.WinningNonce = 23, "next", "second"
	holder.Operation = h.OpBegin
	want.Attempts = []h.Attempt{a, b}
	body := h.Send{Attempts: []h.Attempt{a, b}, WireHash: h.Digest{2}}
	send, sendHash := roundTrip(t, ctx, f, holder, key, body, want)
	// Even a receiver expecting exactly these attempts refuses a malformed batch.
	for name, mutate := range map[string]func(*h.Attempt){
		"duplicate command": func(a *h.Attempt) { a.CommandID = send.Body.Attempts[0].CommandID },
		"duplicate nonce":   func(a *h.Attempt) { a.WinningNonce = send.Body.Attempts[0].WinningNonce },
		"no command":        func(a *h.Attempt) { a.CommandID = 0 },
		"no device":         func(a *h.Attempt) { a.DeviceToken = "" },
		"no point":          func(a *h.Attempt) { a.Point = "" },
		"no payload":        func(a *h.Attempt) { a.PayloadHash = h.Digest{} },
		"no start":          func(a *h.Attempt) { a.StartBefore = time.Time{} },
	} {
		t.Run(name, func(t *testing.T) {
			changed := send
			changed.Body.Attempts = slices.Clone(send.Body.Attempts)
			mutate(&changed.Body.Attempts[1])
			w := want
			w.Attempts = changed.Body.Attempts
			_, err := Verify(ctx, resign(t, key, changed), w, f.now, nil)
			require.ErrorIs(t, err, ErrEnvelope)
		})
	}
	for name, mutate := range map[string]func(*h.Attempt){
		"nonce":    func(a *h.Attempt) { a.WinningNonce = "other" },
		"payload":  func(a *h.Attempt) { a.PayloadHash[2]++ },
		"coverage": func(a *h.Attempt) { a.Admission.DeviceCoverage.Generation++ },
		"holder":   func(a *h.Attempt) { a.Holder.BootID = "replacement" },
		"tenant":   func(a *h.Attempt) { a.Request.Binding.Activation.Tenant = "other" },
		"deadline": func(a *h.Attempt) { a.StartBefore = a.StartBefore.Add(time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			changed := send
			changed.Body.Attempts = slices.Clone(send.Body.Attempts)
			mutate(&changed.Body.Attempts[1])
			_, err := Verify(ctx, resign(t, key, changed), want, f.now, nil)
			require.Error(t, err)
		})
	}
	gate.Operation = h.OpAuthorize
	reply.Send = &send
	authorization := h.Authorization{SendHash: sendHash, Holder: holder.Producer, Remaining: time.Millisecond}
	grant, _ := roundTrip(t, f.ctx, f, gate, gateKey, authorization, reply)
	restarted := reply
	restarted.Holder.BootID = "replacement"
	_, err := Verify(f.ctx, grant, restarted, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)
	changed := send
	changed.Body.WireHash[0]++
	reply.Send = &changed
	_, err = Verify(f.ctx, grant, reply, f.now, nil)
	require.ErrorIs(t, err, ErrBinding)

	holder.Operation = h.OpSettle
	want.Attempts, want.SendHash = []h.Attempt{a}, sendHash
	settle := h.Settlement{Attempt: a, SendHash: sendHash, Outcome: h.Indeterminate, EvidenceHash: h.Digest{4}}
	report, _ := roundTrip(t, ctx, f, holder, key, settle, want)
	// A transmitted outcome must name the signed send it settles.
	for _, outcome := range []h.Outcome{h.Indeterminate, h.ConfirmedHandoff} {
		unnamed := report
		unnamed.Body.Outcome, unnamed.Body.SendHash = outcome, h.Digest{}
		want.SendHash = h.Digest{}
		_, err = Verify(ctx, resign(t, key, unnamed), want, f.now, nil)
		require.ErrorIs(t, err, ErrEnvelope, outcome)
	}
	want.SendHash = sendHash
	report.Body.Attempt.Holder.BootID = "replacement"
	_, err = Verify(ctx, resign(t, key, report), want, f.now, nil)
	require.ErrorIs(t, err, ErrEnvelope)
	gate.Operation = h.OpStatus
	roundTrip(t, f.ctx, f, gate, gateKey, h.Status{Attempt: a, Disposition: h.Disposition{Kind: h.NoHandoff}, State: h.Unknown}, reply)
}
