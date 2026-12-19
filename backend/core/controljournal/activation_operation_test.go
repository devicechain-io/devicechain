// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/control"
)

// operationFixture is one enrolled owner process and a request for it.
type operationFixture struct {
	issuer, rotated ed25519.PrivateKey
	p               *OwnerProcess
	op              OwnerOperation
	now             time.Time
}

func newOperationFixture(t *testing.T) *operationFixture {
	t.Helper()
	t.Setenv("DC_OWNER_POD_NAME", "")
	f := &operationFixture{p: NewOwner(nil, DeviceManagement), now: time.Now().UTC().Truncate(time.Microsecond)}
	for _, key := range []*ed25519.PrivateKey{&f.issuer, &f.rotated} {
		var err error
		_, *key, err = ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
	}
	boot := testOwnerBoot(f.p.hello.PublicKey, f.now.Add(-time.Hour))
	f.enrol(t, boot, f.issuer)
	f.op = OwnerOperation{ActivationProof: ActivationProof{ActivationBinding: ActivationBinding{TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2,
		ErasureEpoch: new(int64), Epoch: 4, Revision: 5, RequestID: "req", Target: control.ModeEnforce}, ProofRound: 6, CensusHash: make([]byte, 32)},
		Owner: DeviceManagement, Action: ReceiptStaged, Subject: StoreSubject, Boot: boot, Deadline: f.now.Add(time.Minute)}
	return f
}

// enrol does what a renewal leaves behind.
func (f *operationFixture) enrol(t *testing.T, boot OwnerBoot, issuer ed25519.PrivateKey) {
	statement, err := EndorseOwner(boot, f.p.hello.PublicKey, f.now, f.now.Add(OwnerLifetime))
	require.NoError(t, err)
	evidence := signed(t, PurposeKeyEndorsement, issuer, statement)
	public := issuer.Public().(ed25519.PublicKey)
	c, err := VerifyOwnerEndorsement(boot, evidence, registryOf(public), f.now)
	require.NoError(t, err)
	f.p.boot, f.p.current, f.p.evidence, f.p.issuer = boot, c, evidence, public
}

func (f *operationFixture) keys() KeyLookup {
	return registryOf(f.issuer.Public().(ed25519.PublicKey), f.rotated.Public().(ed25519.PublicKey))
}

func (f *operationFixture) authorize(t *testing.T, o OwnerOperation) []byte {
	t.Helper()
	raw, err := o.Encode()
	require.NoError(t, err)
	return signed(t, PurposeActivationBinding, f.issuer, raw)
}

func (f *operationFixture) release(t *testing.T, change func(*ActivationReceipt)) []byte {
	proof := f.op.ActivationProof
	proof.ErasureEpoch = nil
	r := ActivationReceipt{ActivationProof: proof, Owner: UserManagement, Kind: ReceiptRelease, Subject: StoreSubject, ObservedAt: f.now}
	if change != nil {
		change(&r)
	}
	payload, err := json.Marshal(r)
	require.NoError(t, err)
	return signed(t, PurposeReleaseAuthorization, f.rotated, payload)
}

func TestOwnerAnswersOneRequest(t *testing.T) {
	f := newOperationFixture(t)
	calls := 0
	apply := func(o OwnerOperation) (time.Time, error) {
		calls++
		require.Equal(t, f.op, o)
		return f.now.Add(time.Nanosecond), nil
	}
	authorization := f.authorize(t, f.op)
	evidence, err := f.p.Answer(authorization, apply)
	require.NoError(t, err)
	r, err := f.op.VerifyReceipt(authorization, evidence, f.keys(), time.Now())
	require.NoError(t, err)
	require.Equal(t, ActivationReceipt{ActivationProof: f.op.ActivationProof, Owner: DeviceManagement, Kind: ReceiptStaged, Subject: StoreSubject,
		Evidence: evidence, ObservedAt: f.now, ValidUntil: &f.op.Deadline}, r)

	// A receipt given after COMMIT does not expire, and RELEASED carries the decision.
	for _, kind := range []ReceiptKind{ReceiptAck, ReceiptReleased} {
		f.op.Action = kind
		if kind == ReceiptReleased {
			f.op.Release = f.release(t, nil)
		}
		authorization := f.authorize(t, f.op)
		evidence, err := f.p.Answer(authorization, apply)
		require.NoError(t, err)
		r, err := f.op.VerifyReceipt(authorization, evidence, f.keys(), time.Now())
		require.NoError(t, err)
		require.Nil(t, r.ValidUntil)
	}
	require.Equal(t, 3, calls)

	fault := errors.New("database down")
	_, err = f.p.Answer(f.authorize(t, f.op), func(OwnerOperation) (time.Time, error) { return time.Time{}, fault })
	require.ErrorIs(t, err, fault)
}

// Nothing is applied for a request that is not exactly this process's, current and genuine.
func TestOwnerRefusesARequestBeforeItApplies(t *testing.T) {
	for name, c := range map[string]func(*testing.T, *operationFixture) []byte{
		"another boot": func(t *testing.T, f *operationFixture) []byte {
			f.op.Boot.ContainerID = "restart"
			return f.authorize(t, f.op)
		},
		"past its deadline": func(t *testing.T, f *operationFixture) []byte {
			f.op.Deadline = f.now.Add(-time.Second)
			return f.authorize(t, f.op)
		},
		"a deadline too far ahead": func(t *testing.T, f *operationFixture) []byte {
			f.op.Deadline = f.now.Add(OperationLifetime + time.Minute)
			return f.authorize(t, f.op)
		},
		"another purpose": func(t *testing.T, f *operationFixture) []byte {
			raw, err := f.op.Encode()
			require.NoError(t, err)
			return signed(t, PurposeStoredReceipt, f.issuer, raw)
		},
		"a key it has not enrolled with": func(t *testing.T, f *operationFixture) []byte {
			raw, err := f.op.Encode()
			require.NoError(t, err)
			return signed(t, PurposeActivationBinding, f.rotated, raw)
		},
		"its own key": func(t *testing.T, f *operationFixture) []byte {
			raw, err := f.op.Encode()
			require.NoError(t, err)
			return signed(t, PurposeActivationBinding, f.p.key, raw)
		},
		"an unknown field": func(t *testing.T, f *operationFixture) []byte {
			raw, err := f.op.Encode()
			require.NoError(t, err)
			return signed(t, PurposeActivationBinding, f.issuer, append([]byte(`{"Extra":0,`), raw[1:]...))
		},
		"an invalid request, signed": func(t *testing.T, f *operationFixture) []byte {
			f.op.Action = ReceiptGrantsClear
			raw, err := ownerBytes(f.op)
			require.NoError(t, err)
			return signed(t, PurposeActivationBinding, f.issuer, raw)
		},
		"no current endorsement": func(t *testing.T, f *operationFixture) []byte {
			f.p.current.ValidUntil = f.now
			return f.authorize(t, f.op)
		},
		"nothing": func(*testing.T, *operationFixture) []byte { return nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newOperationFixture(t)
			_, err := f.p.Answer(c(t, f), func(OwnerOperation) (time.Time, error) {
				t.Error("applied")
				return f.now, nil
			})
			require.ErrorIs(t, err, ErrOwnerProof)
		})
	}
	var none *OwnerProcess
	_, err := none.Answer(nil, nil)
	require.ErrorIs(t, err, ErrOwnerProof)
}

// A renewal while the request is applied keeps the process, or the answer is not signed.
func TestOwnerSignsForTheBootItAppliedFor(t *testing.T) {
	f := newOperationFixture(t)
	authorization := f.authorize(t, f.op)
	evidence, err := f.p.Answer(authorization, func(o OwnerOperation) (time.Time, error) {
		f.enrol(t, o.Boot, f.rotated)
		return f.now, nil
	})
	require.NoError(t, err)
	_, err = f.op.VerifyReceipt(authorization, evidence, f.keys(), time.Now())
	require.NoError(t, err, "the registry rotated in between")

	f.enrol(t, f.op.Boot, f.issuer)
	_, err = f.p.Answer(authorization, func(o OwnerOperation) (time.Time, error) {
		o.Boot.Release = "v3"
		f.enrol(t, o.Boot, f.issuer)
		return f.now, nil
	})
	require.ErrorIs(t, err, ErrOwnerProof)
	f.enrol(t, f.op.Boot, f.issuer)
	_, err = f.p.Answer(authorization, func(OwnerOperation) (time.Time, error) { return f.op.Deadline, nil })
	require.ErrorIs(t, err, ErrOwnerProof, "observed after the evidence expires")
}

func TestOwnerReceiptIsForItsRequestOnly(t *testing.T) {
	f := newOperationFixture(t)
	authorization := f.authorize(t, f.op)
	evidence, err := f.p.Answer(authorization, func(OwnerOperation) (time.Time, error) { return f.now, nil })
	require.NoError(t, err)
	refused := func(t *testing.T, o OwnerOperation, authorization, evidence []byte, keys KeyLookup, at time.Time) {
		t.Helper()
		_, err := o.VerifyReceipt(authorization, evidence, keys, at)
		require.ErrorIs(t, err, ErrOwnerProof)
	}
	for name, change := range map[string]func(*OwnerOperation){
		"tenant":      func(o *OwnerOperation) { o.TenantId = "other" },
		"incarnation": func(o *OwnerOperation) { o.Incarnation++ },
		"placement":   func(o *OwnerOperation) { o.PlacementGroup++ },
		"generation":  func(o *OwnerOperation) { o.PlacementEpoch++ },
		"erasure":     func(o *OwnerOperation) { floor := int64(1); o.ErasureEpoch = &floor },
		"epoch":       func(o *OwnerOperation) { o.Epoch++ },
		"revision":    func(o *OwnerOperation) { o.Revision++ },
		"request":     func(o *OwnerOperation) { o.RequestID = "other" },
		"target":      func(o *OwnerOperation) { o.Target = control.ModeShadow },
		"round":       func(o *OwnerOperation) { o.ProofRound++ },
		"census":      func(o *OwnerOperation) { o.CensusHash = bytes.Repeat([]byte{1}, 32) },
		"action":      func(o *OwnerOperation) { o.Action = ReceiptWritersIdle },
		"deadline":    func(o *OwnerOperation) { o.Deadline = f.now.Add(30 * time.Second) },
	} {
		t.Run(name, func(t *testing.T) {
			other := f.op
			change(&other)
			refused(t, other, authorization, evidence, f.keys(), f.now)
			// The same process's answer, offered for another request it was also sent.
			refused(t, other, f.authorize(t, other), evidence, f.keys(), f.now)
		})
	}
	restarted := f.op
	restarted.Boot.ContainerID = "restart"
	refused(t, restarted, f.authorize(t, restarted), evidence, f.keys(), f.now)
	refused(t, f.op, authorization, evidence, registryOf(f.rotated.Public().(ed25519.PublicKey)), f.now)
	refused(t, f.op, authorization, evidence, f.keys(), f.op.Deadline)
	for _, short := range [][]byte{nil, evidence[:activationEvidenceHeader]} {
		refused(t, f.op, authorization, short, f.keys(), f.now)
	}

	var r OwnerReceipt
	require.NoError(t, decodeOwner(evidence[activationEvidenceHeader:], &r))
	forge := func(purpose ActivationPurpose, key ed25519.PrivateKey, change func(*OwnerReceipt)) []byte {
		forged := r
		if change != nil {
			change(&forged)
		}
		payload, err := ownerBytes(forged)
		require.NoError(t, err)
		return signed(t, purpose, key, payload)
	}
	_, err = f.op.VerifyReceipt(authorization, forge(PurposeOwnerOperation, f.p.key, nil), f.keys(), f.now)
	require.NoError(t, err, "control: the forge itself is sound")
	refused(t, f.op, authorization, forge(PurposeStoredReceipt, f.p.key, nil), f.keys(), f.now)
	refused(t, f.op, authorization, forge(PurposeOwnerOperation, f.issuer, nil), f.keys(), f.now)
	for _, at := range []time.Time{f.op.Boot.StartedAt.Add(-time.Microsecond), f.now.Add(ownerClockSkew + time.Microsecond), f.now.Add(time.Nanosecond)} {
		refused(t, f.op, authorization, forge(PurposeOwnerOperation, f.p.key, func(r *OwnerReceipt) { r.ObservedAt = at }), f.keys(), f.now)
	}
	refused(t, f.op, authorization, forge(PurposeOwnerOperation, f.p.key, func(r *OwnerReceipt) { r.Endorsement = authorization }), f.keys(), f.now)

	// A key that only endorses itself, even for a request that names it.
	stranger := NewOwner(nil, DeviceManagement)
	named := f.op
	named.Boot = testOwnerBoot(stranger.hello.PublicKey, f.op.Boot.StartedAt)
	authorization = f.authorize(t, named)
	for signer, want := range map[*ed25519.PrivateKey]error{&f.issuer: nil, &stranger.key: ErrOwnerProof} {
		statement, err := EndorseOwner(named.Boot, stranger.hello.PublicKey, f.now, f.now.Add(OwnerLifetime))
		require.NoError(t, err)
		sum := sha256.Sum256(authorization)
		_, err = named.VerifyReceipt(authorization, forge(PurposeOwnerOperation, stranger.key, func(r *OwnerReceipt) {
			r.Operation, r.Endorsement = sum[:], signed(t, PurposeKeyEndorsement, *signer, statement)
		}), f.keys(), f.now)
		require.ErrorIs(t, err, want)
	}
}

func TestOwnerOperationShape(t *testing.T) {
	f := newOperationFixture(t)
	floor := int64(7)
	cd := func(kind ReceiptKind) func(*OwnerOperation) {
		return func(o *OwnerOperation) { o.Owner, o.Boot.Area, o.Action = CommandDelivery, CommandDelivery, kind }
	}
	both := func(changes ...func(*OwnerOperation)) func(*OwnerOperation) {
		return func(o *OwnerOperation) {
			for _, change := range changes {
				change(o)
			}
		}
	}
	withFloor := func(o *OwnerOperation) { o.DeviceErasureEpoch = &floor }
	released := func(change func(*ActivationReceipt)) func(*OwnerOperation) {
		return func(o *OwnerOperation) { o.Action, o.Release = ReceiptReleased, f.release(t, change) }
	}
	for name, c := range map[string]struct {
		change func(*OwnerOperation)
		want   bool
	}{
		"staged":                             {func(*OwnerOperation) {}, true},
		"area and owner differ":              {func(o *OwnerOperation) { o.Owner = CommandDelivery }, false},
		"no deadline":                        {func(o *OwnerOperation) { o.Deadline = time.Time{} }, false},
		"deadline finer than the database":   {func(o *OwnerOperation) { o.Deadline = o.Deadline.Add(1) }, false},
		"no erasure floor":                   {func(o *OwnerOperation) { o.ErasureEpoch = nil }, false},
		"device-management has no grants":    {func(o *OwnerOperation) { o.Action = ReceiptGrantsClear }, false},
		"command-delivery grants":            {cd(ReceiptGrantsClear), true},
		"handoffs of another pod":            {both(cd(ReceiptHandoffsClear), func(o *OwnerOperation) { o.Subject = "other" }), false},
		"handoffs of its own pod":            {both(cd(ReceiptHandoffsClear), func(o *OwnerOperation) { o.Subject = o.Boot.PodUID }), true},
		"command ACK without a device floor": {cd(ReceiptAck), false},
		"command ACK":                        {both(cd(ReceiptAck), withFloor), true},
		"command ACK, negative floor":        {both(cd(ReceiptAck), func(o *OwnerOperation) { n := int64(-1); o.DeviceErasureEpoch = &n }), false},
		"a floor nobody stores":              {both(cd(ReceiptStaged), withFloor), false},
		"a floor for device-management":      {both(func(o *OwnerOperation) { o.Action = ReceiptAck }, withFloor), false},
		"released":                           {released(nil), true},
		"released without the decision":      {func(o *OwnerOperation) { o.Action = ReceiptReleased }, false},
		"the decision with another receipt":  {func(o *OwnerOperation) { o.Release = f.release(t, nil) }, false},
		"an abort":                           {released(func(r *ActivationReceipt) { r.Kind = ReceiptAbort }), false},
		"another owner's decision":           {released(func(r *ActivationReceipt) { r.Owner = DeviceManagement }), false},
		"another tenant's decision":          {released(func(r *ActivationReceipt) { r.TenantId = "other" }), false},
		"another epoch's decision":           {released(func(r *ActivationReceipt) { r.Epoch-- }), false},
		"another round's decision":           {released(func(r *ActivationReceipt) { r.ProofRound-- }), false},
		"a decision that is no statement":    {func(o *OwnerOperation) { o.Action, o.Release = ReceiptReleased, []byte("release") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			o := f.op
			c.change(&o)
			require.Equal(t, c.want, o.Valid())
			_, err := o.Encode()
			require.Equal(t, c.want, err == nil)
		})
	}

	// A later round of the same operation has the same binding. Another operation has not.
	first, err := f.op.ActivationBinding.Canonical()
	require.NoError(t, err)
	f.op.ProofRound++
	again, err := f.op.ActivationBinding.Canonical()
	require.NoError(t, err)
	require.Equal(t, sha256.Sum256(first), sha256.Sum256(again))
	f.op.Incarnation++
	other, err := f.op.ActivationBinding.Canonical()
	require.NoError(t, err)
	require.NotEqual(t, first, other)
}
