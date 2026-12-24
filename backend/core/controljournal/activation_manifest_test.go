// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func manifestFixture() RouteManifest {
	m := RouteManifest{Version: 1, RoutePin: RoutePin{
		Instance: "acme", TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2, VPartition: 4,
		Floors: ErasureFloors{Command: 7}, IssuerFloor: 8,
	}}
	for _, r := range RouteRequirements() {
		m.Components = append(m.Components, RouteComponent{r, 11, bytes.Repeat([]byte{1}, 32), 12, bytes.Repeat([]byte{2}, 32)})
	}
	return m
}

func TestRouteManifestGolden(t *testing.T) {
	m := manifestFixture()
	want, err := m.Encode()
	require.NoError(t, err)
	require.Equal(t, "61672e3bdd1ef2750de9a68fc36b40498afcec39b0a5e57461fd167b731dbb45", fmt.Sprintf("%x", sha256.Sum256(want)))
	decoded, err := DecodeRouteManifest(want)
	require.NoError(t, err)
	require.Equal(t, m, decoded)
	slices.Reverse(m.Components)
	p, err := m.Bind(bytes.Repeat([]byte{3}, 32))
	require.NoError(t, err)
	require.Equal(t, "SPARKPLUG", m.Components[0].Route)
	require.Equal(t, want, []byte(p.Manifest))
	hash, err := p.CensusHash()
	require.NoError(t, err)
	require.Equal(t, "80b3e5365630337a6bcf62cddb5d80312c1308b96ca049047c3243d2ba3a6330", fmt.Sprintf("%x", hash))

	f := newOperationFixture(t)
	f.now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s := routeStatement(t, f, p)
	payload, err := s.Encode(m.RoutePin)
	require.NoError(t, err)
	require.Equal(t, "cf56e7f8fb16e1f652110acbc6aa7918e9335220eb4d5c2b81d45f1955ef9770", fmt.Sprintf("%x", sha256.Sum256(payload)))
}

func TestRouteManifestComplete(t *testing.T) {
	for i, r := range RouteRequirements() {
		t.Run(r.Route+"/"+r.Part, func(t *testing.T) {
			m := manifestFixture()
			m.Components = slices.Delete(m.Components, i, i+1)
			_, err := m.Encode()
			require.ErrorIs(t, err, ErrOwnerProof)
			for _, edit := range []func(*RouteComponent){
				func(c *RouteComponent) { c.Owner = UserManagement },
				func(c *RouteComponent) { c.Route = "UNKNOWN" },
				func(c *RouteComponent) { c.Part = "COUNT_ZERO" },
				func(c *RouteComponent) { c.Generation = 0 },
				func(c *RouteComponent) { c.Digest = nil },
				func(c *RouteComponent) { c.AdmissionGeneration = -1 },
				func(c *RouteComponent) { c.QualifiedRosterDigest = make([]byte, 32) },
				func(c *RouteComponent) { c.QualifiedRosterDigest = make([]byte, 33) },
			} {
				m := manifestFixture()
				edit(&m.Components[i])
				_, err := m.Encode()
				require.ErrorIs(t, err, ErrOwnerProof)
			}
		})
	}
}

func TestRouteDuplicate(t *testing.T) {
	m := manifestFixture()
	m.Components[1] = m.Components[0]
	_, err := m.Encode()
	require.ErrorIs(t, err, ErrOwnerProof)
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	_, err = DecodeRouteManifest(raw)
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestRouteWrongGeneration(t *testing.T) {
	for _, i := range []int{2, 4, 6, 7, 10, 11, 13} {
		m := manifestFixture()
		m.Components[i].Generation++
		_, err := m.Encode()
		require.ErrorIs(t, err, ErrOwnerProof, m.Components[i].Part)
	}
	m := manifestFixture()
	m.Components[5].Generation++ // independent DM type closure
	_, err := m.Encode()
	require.NoError(t, err)
	m.Components[6].Digest[0]++
	_, err = m.Encode()
	require.ErrorIs(t, err, ErrOwnerProof)
	m = manifestFixture()
	m.Components[11].QualifiedRosterDigest[0]++
	_, err = m.Encode()
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestRouteManifestStrictWire(t *testing.T) {
	m := manifestFixture()
	good, err := m.Encode()
	require.NoError(t, err)
	slices.Reverse(m.Components)
	unordered, err := json.Marshal(m)
	require.NoError(t, err)
	for _, bad := range []string{
		string(unordered), string(good) + " ", string(good) + "{}",
		strings.Replace(string(good), `"Version":1`, `"Version":2`, 1),
		strings.Replace(string(good), `"Device":0,`, "", 1),
		strings.Replace(string(good), `"Instance"`, `"instance"`, 1),
		strings.Replace(string(good), `"Generation":11`, `"Generation":11,"Generation":11`, 1),
		strings.Replace(string(good), `"Generation"`, `"Expiry":null,"Generation"`, 1),
	} {
		_, err := DecodeRouteManifest([]byte(bad))
		require.ErrorIs(t, err, ErrOwnerProof)
	}
}

func FuzzDecodeRouteManifest(f *testing.F) {
	raw, err := manifestFixture().Encode()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(raw)
	f.Add([]byte(`{"Version":1,"Components":[null]}`))
	f.Add(append(bytes.Clone(raw), ' '))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := DecodeRouteManifest(data)
		if err != nil {
			return
		}
		if len(data) > MaxOwnerBytes {
			t.Fatal("oversized manifest")
		}
		got, err := m.Encode()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatal("accepted noncanonical manifest")
		}
	})
}

func routeStatement(t *testing.T, f *operationFixture, p RouteProof) RouteContinuity {
	t.Helper()
	hash, err := p.CensusHash()
	require.NoError(t, err)
	um := f.op.ActivationProof
	um.CensusHash, um.ErasureEpoch = hash, nil
	return RouteContinuity{Continuity{
		ActivationProof: um, Instance: f.op.Boot.Instance, FirstEpoch: 1, VPartition: 4, Generation: 9,
		IssuedAt: f.now, Deadline: f.now.Add(ContinuityLifetime), Floors: &ErasureFloors{Command: 7},
	}, p}
}

func routeRequest(t *testing.T, f *operationFixture, m RouteManifest) RouteOperation {
	t.Helper()
	p, err := m.Bind(bytes.Repeat([]byte{3}, 32))
	require.NoError(t, err)
	s := routeStatement(t, f, p)
	raw, err := s.Encode(m.RoutePin)
	require.NoError(t, err)
	o := f.op
	o.CensusHash = s.Placement.CensusHash
	o.Continuity = signed(t, PurposeContinuity, f.issuer, raw)
	o.Deadline = s.Placement.Deadline
	q, err := NewRouteOperation(o, p)
	require.NoError(t, err)
	return q
}

func TestRouteWrongFloor(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	for _, edit := range []func(*RoutePin){
		func(p *RoutePin) { p.Floors.Device++ },
		func(p *RoutePin) { p.Floors.Command++ },
		func(p *RoutePin) { p.IssuerFloor++ },
		func(p *RoutePin) { p.VPartition++ },
		func(p *RoutePin) { p.Instance = "peer" },
		func(p *RoutePin) { p.Incarnation++ },
		func(p *RoutePin) { p.TenantId = "peer" },
		func(p *RoutePin) { p.PlacementEpoch = 9 },
		func(p *RoutePin) { p.PlacementGroup++ },
	} {
		pin := m.RoutePin
		edit(&pin)
		_, err := q.Encode(pin, f.keys().Live, f.now)
		require.ErrorIs(t, err, ErrOwnerProof)
	}
	*q.Operation.ErasureEpoch++
	_, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestRouteReplay(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	sign := func(q RouteOperation) []byte {
		raw, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
		require.NoError(t, err)
		return signed(t, PurposeActivationBinding, f.issuer, raw)
	}
	request := sign(q)
	sum := sha256.Sum256(request)
	raw, err := ownerBytes(OwnerReceipt{sum[:], f.p.evidence, f.now})
	require.NoError(t, err)
	answer := signed(t, PurposeOwnerOperation, f.p.key, raw)
	got, err := q.VerifyReceipt(request, answer, f.keys(), m.RoutePin, f.now)
	require.NoError(t, err)
	require.Equal(t, q.Operation.CensusHash, got.CensusHash)

	next := routeRequest(t, f, m)
	require.NotEqual(t, q.Nonce, next.Nonce)
	require.Equal(t, q.ManifestHash, next.ManifestHash)
	require.Equal(t, q.Operation.CensusHash, next.Operation.CensusHash)
	_, err = next.VerifyReceipt(request, answer, f.keys(), m.RoutePin, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = next.VerifyReceipt(sign(next), answer, f.keys(), m.RoutePin, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = q.VerifyReceipt(request, answer, f.keys(), m.RoutePin, f.now.Add(ContinuityLifetime))
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = q.VerifyReceipt(request, answer, f.keys(), m.RoutePin, q.Operation.Deadline)
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestRouteFrozenProof(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	want := routeRequest(t, f, m)
	for _, edit := range []func(*RouteComponent){
		func(c *RouteComponent) { c.Generation++ },
		func(c *RouteComponent) { c.AdmissionGeneration++ },
		func(c *RouteComponent) { c.Digest[0]++ },
		func(c *RouteComponent) { c.QualifiedRosterDigest[0]++ },
	} {
		changed := manifestFixture()
		edit(&changed.Components[0])
		got := routeRequest(t, f, changed)
		require.NotEqual(t, want.Operation.CensusHash, got.Operation.CensusHash)
		raw, err := got.Encode(m.RoutePin, f.keys().Live, f.now)
		require.NoError(t, err)
		auth := signed(t, PurposeActivationBinding, f.issuer, raw)
		_, _, err = VerifyRouteOperation(auth, f.op.Boot, f.keys().Live, m.RoutePin, want.ManifestHash, f.now)
		require.ErrorIs(t, err, ErrOwnerProof)
		got.ManifestHash = want.ManifestHash
		_, err = got.Encode(m.RoutePin, f.keys().Live, f.now)
		require.ErrorIs(t, err, ErrOwnerProof)
	}
}

func TestRouteOversize(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	_, err := DecodeRouteManifest(make([]byte, MaxOwnerBytes+1))
	require.ErrorIs(t, err, ErrOwnerProof)
	m.Components[0].Digest = bytes.Repeat([]byte{1}, MaxOwnerBytes)
	_, err = m.Encode()
	require.ErrorIs(t, err, ErrOwnerProof)
	// A valid request that would fit as JSON alone must leave space
	// for its signature, too.
	raw, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
	require.NoError(t, err)
	q.Operation.Boot.PodName += strings.Repeat("x", MaxOwnerBytes-len(raw))
	_, err = q.Encode(m.RoutePin, f.keys().Live, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestRouteWireSeparation(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	live := f.keys().Live
	old := f.authorize(t, f.op)
	_, err := openOperation(old, f.op.Boot, live, f.now)
	require.NoError(t, err)
	_, _, err = VerifyRouteOperation(old, f.op.Boot, live, m.RoutePin, q.ManifestHash, f.now)
	require.Error(t, err)
	_, err = VerifyRouteContinuity(f.op.Continuity, live, m.RoutePin, f.now)
	require.Error(t, err)
	_, err = openContinuity(q.Operation.Continuity, live, f.now)
	require.Error(t, err)
	raw, err := q.Encode(m.RoutePin, live, f.now)
	require.NoError(t, err)
	auth := signed(t, PurposeActivationBinding, f.issuer, raw)
	_, err = openOperation(auth, f.op.Boot, live, f.now)
	require.Error(t, err)
	_, err = openDelivery(auth, f.op.Boot, live, f.now)
	require.Error(t, err)
	for _, bad := range [][]byte{
		bytes.Replace(raw, []byte(`"Version":2`), []byte(`"Version":3`), 1),
		bytes.Replace(raw, []byte(`"Operation"`), []byte(`"New":1,"Operation"`), 1),
		bytes.Replace(raw, []byte(`"ProofRound":6`), []byte(`"ProofRound":7`), 1),
	} {
		_, _, err := VerifyRouteOperation(signed(t, PurposeActivationBinding, f.issuer, bad), f.op.Boot, live, m.RoutePin, q.ManifestHash, f.now)
		require.Error(t, err)
	}
}

func TestRouteObservationWindow(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	payload, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
	require.NoError(t, err)
	request := signed(t, PurposeActivationBinding, f.issuer, payload)
	sum := sha256.Sum256(request)
	end := f.now.Add(ContinuityLifetime)
	for _, at := range []time.Time{f.now.Add(-OwnerClockSkew - time.Microsecond), end} {
		raw, err := ownerBytes(OwnerReceipt{sum[:], f.p.evidence, at})
		require.NoError(t, err)
		answer := signed(t, PurposeOwnerOperation, f.p.key, raw)
		_, err = q.VerifyReceipt(request, answer, f.keys(), m.RoutePin, end.Add(-time.Microsecond))
		require.ErrorIs(t, err, ErrOwnerProof)
	}
}

// The dispatch gate on CD carries both floors even when one is zero.
// A later closure may not replace the proof in the original RELEASE.
func TestRouteCommandRelease(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	o := &q.Operation
	o.Boot.Area, o.Owner = CommandDelivery, CommandDelivery
	o.ErasureEpoch = &m.Floors.Command
	o.DeviceErasureEpoch = new(int64)
	o.Action = ReceiptAck
	check := func() error {
		_, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
		return err
	}
	require.NoError(t, check())
	*o.DeviceErasureEpoch = 1
	require.ErrorIs(t, check(), ErrOwnerProof)
	*o.DeviceErasureEpoch = 0
	o.Action = ReceiptReleased
	f.op.CensusHash = o.CensusHash
	o.Release = f.release(t, nil)
	require.NoError(t, check())
	m.Components[0].Generation++
	f.op.CensusHash = routeRequest(t, f, m).Operation.CensusHash
	o.Release = f.release(t, nil)
	require.ErrorIs(t, check(), ErrOwnerProof)
}

func TestRouteAbortFloorPair(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	p := q.Operation.ActivationProof
	p.ErasureEpoch = nil
	a := AbortAuthorization{ActivationReceipt: ActivationReceipt{ActivationProof: p, Owner: UserManagement, Kind: ReceiptAbort, Subject: StoreSubject, ObservedAt: f.now},
		Actor: "operator", Reason: "cancel", CommandFloor: m.Floors.Command}
	q.Operation.Action = ReceiptAborted
	check := func() error {
		payload, err := a.Encode()
		require.NoError(t, err)
		auth := signed(t, PurposeAbortAuthorization, f.rotated, payload)
		require.NoError(t, q.Operation.BindAbort(auth, f.keys().Stored))
		_, err = q.Encode(m.RoutePin, f.keys().Live, f.now)
		return err
	}
	require.NoError(t, check())
	a.CommandFloor++
	require.ErrorIs(t, check(), ErrOwnerProof)
}

func routeReceipt(t *testing.T, f *operationFixture, m RouteManifest, q RouteOperation, at time.Time) (request, answer []byte) {
	t.Helper()
	payload, err := q.Encode(m.RoutePin, f.keys().Live, f.now)
	require.NoError(t, err)
	request = signed(t, PurposeActivationBinding, f.issuer, payload)
	sum := sha256.Sum256(request)
	raw, err := ownerBytes(OwnerReceipt{sum[:], f.p.evidence, at})
	require.NoError(t, err)
	return request, signed(t, PurposeOwnerOperation, f.p.key, raw)
}

// The operation deadline is the only one persisted, so it may not pass the
// placement deadline, and it must bind on its own while placement is live.
func TestRouteOperationDeadline(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	live := f.keys().Live
	placement := q.Operation.Deadline
	require.Equal(t, f.now.Add(ContinuityLifetime), placement)

	// One tick past the placement deadline is refused, though the
	// operation lifetime itself would allow it.
	late := q
	late.Operation.Deadline = placement.Add(time.Microsecond)
	_, err := late.Encode(m.RoutePin, live, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
	late.Operation.Deadline = f.now.Add(time.Minute)
	_, err = late.Encode(m.RoutePin, live, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)

	// Operation expiry on its own: the placement statement is still live.
	short := q
	short.Operation.Deadline = f.now.Add(10 * time.Second)
	request, answer := routeReceipt(t, f, m, short, f.now)
	before := short.Operation.Deadline.Add(-time.Microsecond)
	require.True(t, before.Before(placement))
	_, err = short.VerifyReceipt(request, answer, f.keys(), m.RoutePin, before)
	require.NoError(t, err)
	_, _, err = VerifyRouteOperation(request, f.op.Boot, live, m.RoutePin, short.ManifestHash, short.Operation.Deadline)
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = short.VerifyReceipt(request, answer, f.keys(), m.RoutePin, short.Operation.Deadline)
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = VerifyRouteContinuity(short.Operation.Continuity, live, m.RoutePin, short.Operation.Deadline)
	require.NoError(t, err)
}

// A nonce names one request. The answer covers the exact signed bytes, so
// reusing a nonce with anything else changed does not carry an answer over.
func TestRouteNonceReuse(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	q := routeRequest(t, f, m)
	request, answer := routeReceipt(t, f, m, q, f.now)
	_, err := q.VerifyReceipt(request, answer, f.keys(), m.RoutePin, f.now)
	require.NoError(t, err)

	same := routeRequest(t, f, m)
	same.Nonce = bytes.Clone(q.Nonce)
	same.Operation.Deadline = q.Operation.Deadline.Add(-time.Second)
	sameRequest, _ := routeReceipt(t, f, m, same, f.now)
	require.NotEqual(t, request, sameRequest)
	_, err = same.VerifyReceipt(sameRequest, answer, f.keys(), m.RoutePin, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
	_, err = same.VerifyReceipt(request, answer, f.keys(), m.RoutePin, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)

	// A request is bound to its own bytes: nonce and answer both.
	for _, nonce := range [][]byte{nil, make([]byte, 32), q.Nonce[:31]} {
		bad := q
		bad.Nonce = nonce
		_, err := bad.Encode(m.RoutePin, f.keys().Live, f.now)
		require.ErrorIs(t, err, ErrOwnerProof)
	}
}

// Two rounds can share a manifest and differ in who may write. The manifest
// hash alone cannot tell them apart; the combined census hash does.
func TestRouteSameManifestOtherWriters(t *testing.T) {
	f := newOperationFixture(t)
	m := manifestFixture()
	p1, err := m.Bind(bytes.Repeat([]byte{3}, 32))
	require.NoError(t, err)
	p2, err := m.Bind(bytes.Repeat([]byte{4}, 32))
	require.NoError(t, err)
	require.Equal(t, p1.ManifestHash, p2.ManifestHash)
	h1, err := p1.CensusHash()
	require.NoError(t, err)
	h2, err := p2.CensusHash()
	require.NoError(t, err)
	require.NotEqual(t, h1, h2)

	want := routeRequest(t, f, m)
	o := want.Operation
	s := routeStatement(t, f, p2)
	raw, err := s.Encode(m.RoutePin)
	require.NoError(t, err)
	o.CensusHash = s.Placement.CensusHash
	o.Continuity = signed(t, PurposeContinuity, f.issuer, raw)
	got, err := NewRouteOperation(o, p2)
	require.NoError(t, err)
	require.NotEqual(t, want.Operation.CensusHash, got.Operation.CensusHash)

	// The manifest comparison alone passes; the owner must compare the
	// whole proof (ENABLEMENT BLOCKER in ACTIVATION_CONTRACT.md). The
	// combined hash does tell the two apart, and the continuity binds it.
	payload, err := got.Encode(m.RoutePin, f.keys().Live, f.now)
	require.NoError(t, err)
	auth := signed(t, PurposeActivationBinding, f.issuer, payload)
	q, _, err := VerifyRouteOperation(auth, f.op.Boot, f.keys().Live, m.RoutePin, want.ManifestHash, f.now)
	require.NoError(t, err)
	require.NotEqual(t, want.Operation.ActivationProof, q.Operation.ActivationProof)
	require.Equal(t, h2, q.Operation.CensusHash)
	// Swapping the census hash for the other round's, with the signed
	// continuity left as it was, is refused.
	swap := got
	swap.Operation.CensusHash = h1
	_, err = swap.Encode(m.RoutePin, f.keys().Live, f.now)
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestRouteOwnerMapping(t *testing.T) {
	want := map[string]string{
		"CONFIRM_COMMAND_DISPATCH/CLOSED":        CommandDelivery,
		"DESIRED_CONFIGURATION/CLOSED":           DeviceManagement,
		"DESIRED_CONFIGURATION/PUBLISHERS_CLEAR": DeviceManagement,
		"HTTP_PULL/CLAIMS_CLOSED":                CommandDelivery,
		"HTTP_PULL/RESPONSES_CLEAR":              CommandDelivery,
		"HTTP_PULL/TYPES_CLOSED":                 DeviceManagement,
		"LORAWAN/CLEAN":                          CommandDelivery,
		"LWM2M/CLEAN":                            CommandDelivery,
		"MARK_COMMAND_SENT/CLOSED":               CommandDelivery,
		"MQTT5/LEASE_CLOSED":                     DeviceManagement,
		"MQTT5/LISTENERS_CLEAR":                  "event-sources",
		"MQTT5/POLICY_PROBED":                    "event-sources",
		"OTA/READY_TO_FENCE":                     UpdateManagement,
		"SPARKPLUG/CLEAN":                        CommandDelivery,
	}
	got := map[string]string{}
	for _, r := range RouteRequirements() {
		got[r.Route+"/"+r.Part] = r.Owner
	}
	require.Equal(t, want, got)
	// A component that names another owner is refused.
	for i, r := range RouteRequirements() {
		m := manifestFixture()
		for _, other := range []string{CommandDelivery, DeviceManagement, UpdateManagement, "event-sources"} {
			if other == r.Owner {
				continue
			}
			m.Components[i].Owner = other
			_, err := m.Encode()
			require.ErrorIs(t, err, ErrOwnerProof, r.Route+"/"+r.Part)
		}
	}
}
