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
	"sort"
	"strings"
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
	f.op.Continuity = f.statement(t)
	return f
}

func (f *operationFixture) statement(t *testing.T) []byte {
	p := f.op.ActivationProof
	p.ErasureEpoch = nil
	s := Continuity{ActivationProof: p, Instance: f.op.Boot.Instance, FirstEpoch: 1, Generation: uint64(p.PlacementEpoch),
		IssuedAt: f.now, Deadline: f.now.Add(ContinuityLifetime), Floors: &ErasureFloors{}}
	data, err := s.Encode()
	require.NoError(t, err)
	return signed(t, PurposeContinuity, f.issuer, data)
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

// keys has issuer active and rotated retired.
func (f *operationFixture) keys() CollectorKeys {
	live, retired := f.issuer.Public().(ed25519.PublicKey), f.rotated.Public().(ed25519.PublicKey)
	return CollectorKeys{Live: registryOf(live), Stored: registryOf(live, retired)}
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

func TestHandoffReceiptCannotCrossSamePodRestart(t *testing.T) {
	f := newOperationFixture(t)
	o := f.op
	o.Owner, o.Boot.Area = CommandDelivery, CommandDelivery
	o.Action, o.Subject = ReceiptHandoffsClear, f.p.KeyID()
	f.enrol(t, o.Boot, f.issuer)
	auth := f.authorize(t, o)
	apply := func(OwnerOperation) (time.Time, error) { return f.now, nil }
	answer, err := f.p.Answer(auth, apply)
	require.NoError(t, err)
	_, err = o.VerifyReceipt(auth, answer, f.keys(), time.Now())
	require.NoError(t, err)
	f.p = NewOwner(nil, CommandDelivery)
	o.Boot.KeyID = f.p.KeyID()
	f.enrol(t, o.Boot, f.issuer)
	require.NotEqual(t, o.Subject, o.Boot.KeyID)
	require.False(t, o.Valid(), "a successor cannot be asked for its predecessor's receipt")
	_, err = f.p.Answer(auth, apply)
	require.ErrorIs(t, err, ErrOwnerProof)
	o.Subject = o.Boot.KeyID
	_, err = o.VerifyReceipt(f.authorize(t, o), answer, f.keys(), time.Now())
	require.ErrorIs(t, err, ErrOwnerProof)
}

func TestOwnerAnswersOneRequest(t *testing.T) {
	f := newOperationFixture(t)
	calls := 0
	apply := func(o OwnerOperation) (time.Time, error) {
		calls++
		require.True(t, o.Authenticated())
		o.opened = f.op.opened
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
		"missing statement": func(t *testing.T, f *operationFixture) []byte {
			f.op.Continuity = nil
			return f.authorize(t, f.op)
		},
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
	keys := f.keys()
	_, err = f.op.VerifyReceipt(authorization, evidence, keys, time.Now())
	require.ErrorIs(t, err, ErrOwnerProof, "the endorsement's key is retired")
	keys.Live = keys.Stored
	_, err = f.op.VerifyReceipt(authorization, evidence, keys, time.Now())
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
	refused := func(t *testing.T, o OwnerOperation, authorization, evidence []byte, keys CollectorKeys, at time.Time) {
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
	retired := f.keys()
	retired.Live = registryOf(f.rotated.Public().(ed25519.PublicKey))
	refused(t, f.op, authorization, evidence, retired, f.now)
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
	for _, at := range []time.Time{f.op.Boot.StartedAt.Add(-OwnerClockSkew - time.Microsecond), f.now.Add(OwnerClockSkew + time.Microsecond), f.now.Add(time.Nanosecond)} {
		refused(t, f.op, authorization, forge(PurposeOwnerOperation, f.p.key, func(r *OwnerReceipt) { r.ObservedAt = at }), f.keys(), f.now)
	}
	refused(t, f.op, authorization, forge(PurposeOwnerOperation, f.p.key, func(r *OwnerReceipt) { r.Endorsement = authorization }), f.keys(), f.now)

	// The same process and endorsement, for a request that a retired key signed.
	raw, err := f.op.Encode()
	require.NoError(t, err)
	for signer, want := range map[*ed25519.PrivateKey]error{&f.issuer: nil, &f.rotated: ErrOwnerProof} {
		request := signed(t, PurposeActivationBinding, *signer, raw)
		sum := sha256.Sum256(request)
		_, err := f.op.VerifyReceipt(request, forge(PurposeOwnerOperation, f.p.key, func(r *OwnerReceipt) { r.Operation = sum[:] }), f.keys(), f.now)
		require.ErrorIs(t, err, want)
	}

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

// The release inside a request is checked again by user-management, which keeps retired keys.
func TestReceiptForAReleaseVerifiesTheRelease(t *testing.T) {
	f := newOperationFixture(t)
	f.op.Action, f.op.Release = ReceiptReleased, f.release(t, nil)
	genuine := f.op.Release
	answer := func() error {
		authorization := f.authorize(t, f.op)
		evidence, err := f.p.Answer(authorization, func(OwnerOperation) (time.Time, error) { return f.now, nil })
		require.NoError(t, err)
		_, err = f.op.VerifyReceipt(authorization, evidence, f.keys(), time.Now())
		return err
	}
	require.NoError(t, answer(), "a retired key signed the release")
	payload := genuine[activationEvidenceHeader:]
	_, stranger, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	for name, release := range map[string][]byte{
		"another purpose": signed(t, PurposeStoredReceipt, f.rotated, payload),
		"an unknown key":  signed(t, PurposeReleaseAuthorization, stranger, payload),
		"no signature":    append([]byte{activationEvidenceVersion}, append(make([]byte, activationEvidenceHeader-1), payload...)...),
	} {
		f.op.Release = release
		require.ErrorIs(t, answer(), ErrOwnerProof, name)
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
		"handoffs of its own pod":            {both(cd(ReceiptHandoffsClear), func(o *OwnerOperation) { o.Subject = o.Boot.KeyID }), true},
		"command ACK without a device floor": {cd(ReceiptAck), false},
		"command ACK":                        {both(cd(ReceiptAck), withFloor), true},
		"command ACK, negative floor":        {both(cd(ReceiptAck), func(o *OwnerOperation) { n := int64(-1); o.DeviceErasureEpoch = &n }), false},
		"a floor nobody stores":              {both(cd(ReceiptStaged), withFloor), false},
		"a floor for device-management":      {both(func(o *OwnerOperation) { o.Action = ReceiptAck }, withFloor), false},
		"released":                           {released(nil), true},
		"released without the decision":      {func(o *OwnerOperation) { o.Action = ReceiptReleased }, false},
		"the decision with another receipt":  {func(o *OwnerOperation) { o.Release = f.release(t, nil) }, false},
		"an unknown envelope version": {func(o *OwnerOperation) {
			o.Action, o.Release = ReceiptReleased, f.release(t, nil)
			o.Release[0]++
		}, false},
		"a decision with no time": {released(func(r *ActivationReceipt) { r.ObservedAt = time.Time{} }), false},
		"a decision in local time": {released(func(r *ActivationReceipt) {
			r.ObservedAt = r.ObservedAt.In(time.FixedZone("", 3600))
		}), false},
		"a decision with nanoseconds":     {released(func(r *ActivationReceipt) { r.ObservedAt = r.ObservedAt.Add(1) }), false},
		"a decision that expires":         {released(func(r *ActivationReceipt) { r.ValidUntil = &f.op.Deadline }), false},
		"a decision with evidence":        {released(func(r *ActivationReceipt) { r.Evidence = []byte("more") }), false},
		"a decision about a pod":          {released(func(r *ActivationReceipt) { r.Subject = f.op.Boot.PodUID }), false},
		"an abort":                        {released(func(r *ActivationReceipt) { r.Kind = ReceiptAbort }), false},
		"another owner's decision":        {released(func(r *ActivationReceipt) { r.Owner = DeviceManagement }), false},
		"another tenant's decision":       {released(func(r *ActivationReceipt) { r.TenantId = "other" }), false},
		"another epoch's decision":        {released(func(r *ActivationReceipt) { r.Epoch-- }), false},
		"another round's decision":        {released(func(r *ActivationReceipt) { r.ProofRound-- }), false},
		"a decision that is no statement": {func(o *OwnerOperation) { o.Action, o.Release = ReceiptReleased, []byte("release") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			o := f.op
			c.change(&o)
			require.Equal(t, c.want, o.Valid())
			_, err := o.Encode()
			require.Equal(t, c.want, err == nil)
		})
	}

	// The release travels in base64, so the request fills up before the release alone would.
	// The signer, the owner and Valid have to agree on the last size that fits.
	filled := func(n int) OwnerOperation {
		long := f.op
		long.Action, long.RequestID = ReceiptReleased, strings.Repeat("r", n)
		long.Release = f.release(t, func(r *ActivationReceipt) { r.RequestID = long.RequestID })
		return long
	}
	size := func(o OwnerOperation) int {
		data, err := json.Marshal(o)
		require.NoError(t, err)
		return len(data)
	}
	most := sort.Search(MaxOwnerBytes/2, func(n int) bool { return size(filled(n)) > MaxOwnerBytes }) - 1
	require.Less(t, len(filled(most).Release), maxActivationEvidence)
	for n, want := range map[int]bool{most: true, most + 1: false} {
		long := filled(n)
		_, err := long.Encode()
		require.Equal(t, want, err == nil, "%d bytes", size(long))
		require.Equal(t, want, long.Valid(), "%d bytes", size(long))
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

func TestOwnerDatabaseBehindNewBoot(t *testing.T) {
	f := newOperationFixture(t)
	f.op.Boot.StartedAt = f.now
	f.enrol(t, f.op.Boot, f.issuer)
	auth := f.authorize(t, f.op)
	answer, err := f.p.Answer(auth, func(OwnerOperation) (time.Time, error) { return f.now.Add(-time.Second), nil })
	require.NoError(t, err)
	_, err = f.op.VerifyReceipt(auth, answer, f.keys(), f.now)
	require.NoError(t, err)
}

func TestAbortRequiresItsOwnPurposeBeforeApply(t *testing.T) {
	f := newOperationFixture(t)
	proof := f.op.ActivationProof
	proof.ErasureEpoch = nil
	decision := AbortAuthorization{ActivationReceipt: ActivationReceipt{ActivationProof: proof, Owner: UserManagement, Kind: ReceiptAbort, Subject: StoreSubject, ObservedAt: f.now}, Actor: "operator", Reason: "cancel"}
	payload, err := decision.Encode()
	require.NoError(t, err)
	op := f.op
	op.Action = ReceiptAborted
	require.False(t, op.Valid())
	for _, purpose := range []ActivationPurpose{PurposeStoredReceipt, PurposeReleaseAuthorization} {
		op.Abort = signed(t, purpose, f.rotated, payload)
		op.AbortKey = f.rotated.Public().(ed25519.PublicKey)
		raw, err := json.Marshal(op)
		require.NoError(t, err)
		_, err = f.p.Answer(signed(t, PurposeActivationBinding, f.issuer, raw), func(OwnerOperation) (time.Time, error) {
			t.Fatal("wrong purpose reached the owner")
			return time.Time{}, nil
		})
		require.ErrorIs(t, err, ErrOwnerProof)
	}
	require.NoError(t, op.BindAbort(signed(t, PurposeAbortAuthorization, f.rotated, payload), f.keys().Stored))
	auth := f.authorize(t, op)
	answer, err := f.p.Answer(auth, func(OwnerOperation) (time.Time, error) { return f.now, nil })
	require.NoError(t, err)
	receipt, err := op.VerifyReceipt(auth, answer, f.keys(), time.Now())
	require.NoError(t, err)
	require.Nil(t, receipt.ValidUntil)
	require.Equal(t, ReceiptAborted, receipt.Kind)
	_, err = f.p.Answer(auth, func(OwnerOperation) (time.Time, error) { return op.Deadline, nil })
	require.ErrorIs(t, err, ErrOwnerProof, "owner DB at deadline")
	keys := f.keys()
	keys.Stored = keys.Live
	_, err = op.VerifyReceipt(auth, answer, keys, time.Now())
	require.ErrorIs(t, err, ErrOwnerProof)
	for _, alter := range []func(*OwnerOperation){
		func(o *OwnerOperation) { o.ProofRound++ },
		func(o *OwnerOperation) { o.RequestID = "other" },
		func(o *OwnerOperation) { o.ErasureEpoch = new(int64(1)) },
		func(o *OwnerOperation) { o.Release = f.release(t, nil) },
		func(o *OwnerOperation) { o.Action = ReceiptAck },
	} {
		other := op
		alter(&other)
		require.False(t, other.Valid())
	}
}

// Only an operation that Answer opened, with every field as signed, is authenticated. A change
// that keeps the request valid and its continuity intact is the case the seal exists for.
func TestOnlyAnOpenedOperationIsAuthenticated(t *testing.T) {
	f := newOperationFixture(t)
	t.Run("never opened", func(t *testing.T) {
		require.False(t, OwnerOperation{}.Authenticated())
		require.True(t, f.op.Valid())
		require.False(t, f.op.Authenticated())
	})

	floor := int64(0)
	cases := map[string]struct {
		prepare, change func(*OwnerOperation)
	}{
		"action":       {nil, func(o *OwnerOperation) { o.Action = ReceiptWritersIdle }},
		"deadline":     {nil, func(o *OwnerOperation) { o.Deadline = o.Deadline.Add(time.Second) }},
		"round":        {nil, func(o *OwnerOperation) { o.ProofRound++ }},
		"shared floor": {nil, func(o *OwnerOperation) { *o.ErasureEpoch++ }},
		"boot":         {nil, func(o *OwnerOperation) { o.Boot.ContainerID += "x" }},
		"statement":    {nil, func(o *OwnerOperation) { o.Continuity[len(o.Continuity)-1] ^= 1 }},
		"subject": {func(o *OwnerOperation) {
			o.Owner, o.Boot.Area, o.Action, o.Subject = CommandDelivery, CommandDelivery, ReceiptHandoffsClear, o.Boot.KeyID
		}, func(o *OwnerOperation) { o.Subject, o.Boot.KeyID = "another", "another" }},
		"cleared boots": {func(o *OwnerOperation) {
			o.Owner, o.Boot.Area, o.Action, o.ClearedBoots = CommandDelivery, CommandDelivery, ReceiptGrantsClear, []string{"a"}
		}, func(o *OwnerOperation) { o.ClearedBoots[0] = "b" }},
		"device floor": {func(o *OwnerOperation) {
			o.Owner, o.Boot.Area, o.Action, o.DeviceErasureEpoch = CommandDelivery, CommandDelivery, ReceiptAck, &floor
		}, func(o *OwnerOperation) { *o.DeviceErasureEpoch++ }},
		"release": {func(o *OwnerOperation) {
			o.Action, o.Release = ReceiptReleased, f.release(t, nil)
		}, func(o *OwnerOperation) {
			o.Release = f.release(t, func(r *ActivationReceipt) { r.ObservedAt = r.ObservedAt.Add(time.Second) })
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			o := f.op
			o.ErasureEpoch, o.Continuity = new(int64), bytes.Clone(o.Continuity)
			if c.prepare != nil {
				c.prepare(&o)
			}
			f.enrol(t, o.Boot, f.issuer)
			_, err := f.p.Answer(f.authorize(t, o), func(opened OwnerOperation) (time.Time, error) {
				require.True(t, opened.Authenticated())
				same := opened
				require.True(t, same.Authenticated(), "a copy is the same operation")
				c.change(&opened)
				require.True(t, opened.Valid(), "only the digest may refuse this change")
				require.False(t, opened.Authenticated())
				return f.now, nil
			})
			require.NoError(t, err)
		})
	}
}
