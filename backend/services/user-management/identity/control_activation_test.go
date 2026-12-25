// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/secrets/escrow"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// thisRelease is a census in which every user-management pod is attested.
func thisRelease() claimreadiness.Census {
	return claimreadiness.Census{Writers: map[string][]claimreadiness.Writer{
		controljournal.UserManagement: {{Name: "um-0", UID: "um-0", ExpectedArea: true, Trusted: true}},
	}}
}

func registry(ctx context.Context, s *ActivationSigner) *gorm.DB {
	return s.db.DB(core.WithSystemContext(ctx))
}

func mintedSigner(t *testing.T, db *rdb.RdbManager, store secrets.SecretStore) *ActivationSigner {
	t.Helper()
	signer := NewActivationSigner(db, store)
	require.NoError(t, signer.Check(t.Context()))
	require.NoError(t, signer.Mint(t.Context(), thisRelease()))
	return signer
}

func keyCount(t *testing.T, s *ActivationSigner) (keys int64) {
	t.Helper()
	require.NoError(t, registry(t.Context(), s).Model(&activationSigningKey{}).Count(&keys).Error)
	return keys
}

// Starting, checking, signing and rotating create nothing. The first key needs a census in
// which every user-management pod runs this release.
func TestActivationSignerCreatesItsFirstKeyOnlyOnProof(t *testing.T) {
	db, ctx := keysTestDB(t), t.Context()
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	signer := NewActivationSigner(&rdb.RdbManager{Database: db}, store)
	for range 2 {
		require.NoError(t, signer.Check(ctx), "an empty registry is the normal state")
		require.ErrorIs(t, signer.Active(ctx), claimreadiness.ErrNoKey)
	}
	_, err := signer.Sign(ctx, controljournal.PurposeStoredReceipt, []byte("x"))
	require.ErrorIs(t, err, claimreadiness.ErrNoKey)
	_, err = signer.Rotate(ctx)
	require.ErrorIs(t, err, claimreadiness.ErrNoKey)
	old := thisRelease()
	old.Writers[controljournal.UserManagement] = append(old.Writers[controljournal.UserManagement],
		claimreadiness.Writer{Name: "um-old", UID: "um-old", ExpectedArea: true})
	err = signer.Mint(ctx, old)
	require.ErrorIs(t, err, claimreadiness.ErrOldIssuer)
	require.ErrorContains(t, err, "um-old")
	require.ErrorIs(t, signer.Mint(ctx, claimreadiness.Census{}), claimreadiness.ErrOldIssuer)
	require.Zero(t, keyCount(t, signer))
	require.Empty(t, storedSecrets(t, db))

	require.NoError(t, claimreadiness.BootstrapSigner(ctx, func(context.Context) (map[string][]claimreadiness.Writer, error) {
		writers := thisRelease().Writers
		writers[controljournal.CommandDelivery] = []claimreadiness.Writer{{Name: "cd-unready", ExpectedArea: true}}
		return writers, nil
	}, signer.Mint))
	// With a key in place nothing is created, so nothing needs to be proved again.
	restarted := NewActivationSigner(signer.db, store)
	require.NoError(t, restarted.Check(ctx))
	require.NoError(t, restarted.Active(ctx))
	require.NoError(t, claimreadiness.BootstrapSigner(ctx, func(context.Context) (map[string][]claimreadiness.Writer, error) {
		t.Fatal("a restart with a committed key should not need inventory")
		return nil, nil
	}, restarted.Mint))
	require.EqualValues(t, 1, keyCount(t, restarted))
	require.Len(t, storedSecrets(t, db), 1)
}

// An answer in use needs the active key. Evidence from before a rotation finds its own.
func TestCollectorKeysTellARetiredKeyApart(t *testing.T) {
	db, ctx := keysTestDB(t), t.Context()
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	signer := mintedSigner(t, &rdb.RdbManager{Database: db}, store)
	var first activationSigningKey
	require.NoError(t, registry(ctx, signer).Take(&first).Error)
	keys := signer.CollectorKeys(registry(ctx, signer))
	_, err := keys.Live(first.KeyID)
	require.NoError(t, err)
	second, err := signer.Rotate(ctx)
	require.NoError(t, err)
	_, err = keys.Live(first.KeyID)
	require.ErrorIs(t, err, ErrUnknownActivationKey)
	_, err = signer.ActiveKey(ctx, first.KeyID)
	require.ErrorIs(t, err, ErrUnknownActivationKey, "an owner got a retired key")
	for _, kid := range []string{first.KeyID, second} {
		key, err := keys.Stored(kid)
		require.NoError(t, err)
		require.Equal(t, kid, controljournal.ActivationKeyID(key))
	}
	_, err = keys.Live(second)
	require.NoError(t, err)
}

// A release or abort decision outlives a rotation, so the owner transport still accepts one made with a
// retired key of this registry. It accepts no other key, and an owner's endorsement must be live.
func TestOwnerKeysVerifyADecisionFromBeforeARotation(t *testing.T) {
	db, ctx := keysTestDB(t), t.Context()
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	signer := mintedSigner(t, &rdb.RdbManager{Database: db}, store)
	strangerPub, stranger, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	unknown := func(_ context.Context, p controljournal.ActivationPurpose, data []byte) ([]byte, error) {
		return controljournal.SignActivationEvidence(p, stranger, data)
	}
	ownerPub, ownerKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now().UTC().Truncate(time.Microsecond)
	boot := controljournal.OwnerBoot{Instance: "acme", Namespace: "ns", ServiceAccount: "dm", AccountUID: "account", PodName: "dm-0", PodUID: "dm-0",
		Area: controljournal.DeviceManagement, Release: "v2.0.0", ImageDigest: "sha256:1", ContainerID: "c", StartedAt: now.Add(-time.Hour),
		KeyID: controljournal.ActivationKeyID(ownerPub)}
	proof := controljournal.ActivationProof{ActivationBinding: controljournal.ActivationBinding{TenantId: "acme", Incarnation: 3, PlacementGroup: 1, PlacementEpoch: 2,
		Epoch: 4, Revision: 5, RequestID: "req", Target: "ENFORCE"}, ProofRound: 6, CensusHash: make([]byte, 32)}
	type sign func(context.Context, controljournal.ActivationPurpose, []byte) ([]byte, error)
	signed := func(by sign, p controljournal.ActivationPurpose, v any) []byte {
		t.Helper()
		data, ok := v.([]byte)
		if !ok {
			data, err = json.Marshal(v)
			require.NoError(t, err)
		}
		out, err := by(ctx, p, data)
		require.NoError(t, err)
		return out
	}
	decision := controljournal.ActivationReceipt{ActivationProof: proof, Owner: controljournal.UserManagement, Kind: controljournal.ReceiptRelease,
		Subject: controljournal.StoreSubject, ObservedAt: now}
	abort, err := (controljournal.AbortAuthorization{ActivationReceipt: controljournal.ActivationReceipt{ActivationProof: proof,
		Owner: controljournal.UserManagement, Kind: controljournal.ReceiptAbort, Subject: controljournal.StoreSubject, ObservedAt: now},
		Actor: "operator", Reason: "cancel"}).Encode()
	require.NoError(t, err)
	claim, err := controljournal.EndorseOwner(boot, ownerPub, now, now.Add(time.Minute))
	require.NoError(t, err)
	retired := signed(signer.Sign, controljournal.PurposeReleaseAuthorization, decision)
	retiredAbort := signed(signer.Sign, controljournal.PurposeAbortAuthorization, abort)
	oldEndorsement := signed(signer.Sign, controljournal.PurposeKeyEndorsement, claim)
	_, err = signer.Rotate(ctx)
	require.NoError(t, err)
	statement, err := (controljournal.Continuity{ActivationProof: proof, Instance: boot.Instance, FirstEpoch: 1, Generation: 2, IssuedAt: now,
		Deadline: now.Add(controljournal.ContinuityLifetime), Floors: &controljournal.ErasureFloors{}}).Encode()
	require.NoError(t, err)
	continuity := signed(signer.Sign, controljournal.PurposeContinuity, statement)
	endorsement := signed(signer.Sign, controljournal.PurposeKeyEndorsement, claim)

	verify := func(action controljournal.ReceiptKind, decide func(*controljournal.OwnerOperation), endorsement []byte) error {
		t.Helper()
		bound := proof
		bound.ErasureEpoch = new(int64)
		o := controljournal.OwnerOperation{ActivationProof: bound, Owner: boot.Area, Action: action, Subject: controljournal.StoreSubject,
			Boot: boot, Deadline: now.Add(controljournal.ContinuityLifetime), Continuity: continuity}
		decide(&o)
		payload, err := o.Encode()
		require.NoError(t, err)
		request := signed(signer.Sign, controljournal.PurposeActivationBinding, payload)
		sum := sha256.Sum256(request)
		data, err := json.Marshal(controljournal.OwnerReceipt{Operation: sum[:], Endorsement: endorsement, ObservedAt: now})
		require.NoError(t, err)
		answer, err := controljournal.SignActivationEvidence(controljournal.PurposeOwnerOperation, ownerKey, data)
		require.NoError(t, err)
		_, err = o.VerifyReceipt(request, answer, signer.OwnerKeys(ctx), now)
		return err
	}
	release := func(evidence, endorsement []byte) error {
		return verify(controljournal.ReceiptReleased, func(o *controljournal.OwnerOperation) { o.Release = evidence }, endorsement)
	}
	require.NoError(t, release(signed(signer.Sign, controljournal.PurposeReleaseAuthorization, decision), endorsement))
	require.NoError(t, release(retired, endorsement), "a decision signed before the rotation")
	require.ErrorIs(t, release(signed(unknown, controljournal.PurposeReleaseAuthorization, decision), endorsement), controljournal.ErrOwnerProof)
	require.ErrorIs(t, release(retired, oldEndorsement), controljournal.ErrOwnerProof, "a retired key does not vouch for a live owner")

	stored := signer.OwnerKeys(ctx).Stored
	require.NoError(t, verify(controljournal.ReceiptAborted, func(o *controljournal.OwnerOperation) {
		require.NoError(t, o.BindAbort(retiredAbort, stored))
	}, endorsement), "an abort signed before the rotation")
	foreign := signed(unknown, controljournal.PurposeAbortAuthorization, abort)
	require.ErrorIs(t, verify(controljournal.ReceiptAborted, func(o *controljournal.OwnerOperation) {
		require.ErrorIs(t, o.BindAbort(foreign, stored), ErrUnknownActivationKey)
		// A request that skipped BindAbort and vouches for its own key.
		o.Abort, o.AbortKey = foreign, strangerPub
	}, endorsement), controljournal.ErrOwnerProof)
}

// The three ways to lack a key read differently, and none of them creates another.
func TestActivationKeyFaultsReadDifferently(t *testing.T) {
	db, ctx := keysTestDB(t), t.Context()
	rdbm := &rdb.RdbManager{Database: db}
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	signer := mintedSigner(t, rdbm, store)
	var row activationSigningKey
	require.NoError(t, registry(ctx, signer).Where("active").Take(&row).Error)
	refused := func(s *ActivationSigner) error {
		t.Helper()
		err := s.Check(ctx)
		require.ErrorContains(t, err, row.KeyID)
		require.EqualError(t, s.Mint(ctx, thisRelease()), err.Error())
		_, rotate := s.Rotate(ctx)
		require.EqualError(t, rotate, err.Error())
		require.EqualValues(t, 1, keyCount(t, s))
		return err
	}
	checkActivationWrongRoot(t, rdbm, refused)

	const read = "test:secret_read_failed"
	lost := errors.New("connection reset")
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register(read, func(tx *gorm.DB) {
		if tx.Statement.Table == "secrets" {
			_ = tx.AddError(lost)
		}
	}))
	err := refused(signer)
	require.ErrorIs(t, err, lost)
	require.NotErrorIs(t, err, claimreadiness.ErrKeyMissing)
	require.NotErrorIs(t, err, claimreadiness.ErrKeyUnreadable)
	require.NotContains(t, err.Error(), "root key")
	require.NoError(t, db.Callback().Query().Remove(read))

	require.NoError(t, store.Put(ctx, row.ref(), make([]byte, ed25519.SeedSize-1)))
	err = refused(signer)
	require.ErrorIs(t, err, claimreadiness.ErrKeyUnreadable)
	require.ErrorContains(t, err, "invalid sealed seed")

	require.NoError(t, store.Delete(ctx, row.ref()))
	err = refused(signer)
	require.ErrorIs(t, err, claimreadiness.ErrKeyMissing)
	require.NotErrorIs(t, err, claimreadiness.ErrKeyUnreadable)
	require.NotContains(t, err.Error(), "root key")
}

func TestActivationSignerRequiresRegistryCommit(t *testing.T) {
	db := keysTestDB(t)
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_test_signing_key BEFORE INSERT ON iam_control_activation_signing_keys
		BEGIN SELECT RAISE(ABORT, 'fixture: registry write refused'); END`).Error)
	signer := NewActivationSigner(&rdb.RdbManager{Database: db}, store)
	require.ErrorContains(t, signer.Mint(t.Context(), thisRelease()), "fixture: registry write refused")
	require.Empty(t, storedSecrets(t, db))
}

// A key created in a caller's transaction could sign before it is committed.
func TestActivationSignerRefusesACallersTransaction(t *testing.T) {
	db := keysTestDB(t)
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	signer := mintedSigner(t, &rdb.RdbManager{Database: db}, store)
	require.NoError(t, registry(t.Context(), signer).Transaction(func(tx *gorm.DB) error {
		_, err := NewActivationSigner(&rdb.RdbManager{Database: tx}, store).Rotate(t.Context())
		require.ErrorContains(t, err, "requires its own transaction")
		return nil
	}))
}

// A registry that was restored or edited wrongly stops the signer. It never mints over it.
func TestActivationSignerRefusesAnInconsistentRegistry(t *testing.T) {
	fixture := func(t *testing.T) (*ActivationSigner, secrets.SecretStore) {
		db := keysTestDB(t)
		_, store := keysTestManager(t, db, rootKeyConfig(t))
		return mintedSigner(t, &rdb.RdbManager{Database: db}, store), store
	}
	t.Run("no active key", func(t *testing.T) {
		signer, _ := fixture(t)
		ctx := t.Context()
		require.NoError(t, registry(ctx, signer).Model(&activationSigningKey{}).Where("active").UpdateColumn("active", false).Error)
		require.ErrorIs(t, signer.Check(ctx), claimreadiness.ErrKeyMissing)
		require.ErrorIs(t, signer.Mint(ctx, thisRelease()), claimreadiness.ErrKeyMissing)
		_, err := signer.Sign(ctx, controljournal.PurposeStoredReceipt, []byte("x"))
		require.ErrorIs(t, err, claimreadiness.ErrKeyMissing)
		require.EqualValues(t, 1, keyCount(t, signer))
	})
	t.Run("public half of another key", func(t *testing.T) {
		signer, store := fixture(t)
		db := registry(t.Context(), signer)
		require.NoError(t, db.Model(&activationSigningKey{}).Where("active").UpdateColumn("active", false).Error)
		public, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		row := activationSigningKey{KeyID: controljournal.ActivationKeyID(public), PublicKey: public, Active: true}
		require.NoError(t, db.Create(&row).Error)
		require.NoError(t, store.Put(t.Context(), row.ref(), make([]byte, ed25519.SeedSize)))
		err = signer.Check(t.Context())
		require.ErrorIs(t, err, claimreadiness.ErrKeyUnreadable)
		require.ErrorContains(t, err, "public and sealed halves differ")
	})
	t.Run("key ID of another key", func(t *testing.T) {
		signer, _ := fixture(t)
		public, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		kid := strings.Repeat("a", 64)
		db := registry(t.Context(), signer)
		require.NoError(t, db.Create(&activationSigningKey{KeyID: kid, PublicKey: public}).Error)
		_, err = signer.CollectorKeys(db).Stored(kid)
		require.ErrorContains(t, err, "invalid activation registry public key")
	})
}

// Even when the service-wide secret self-test is bypassed, the signer must refuse the wrong
// root and name the key.
func checkActivationWrongRoot(t *testing.T, rdbm *rdb.RdbManager, refused func(*ActivationSigner) error) {
	t.Helper()
	root, err := rootKeyConfig(t).DecodedRootKey()
	require.NoError(t, err)
	defer zero(root)
	provider, err := secrets.NewInstanceKeyProvider(root)
	require.NoError(t, err)
	err = refused(NewActivationSigner(rdbm, secrets.NewStore(rdbm.Database, provider)))
	require.ErrorIs(t, err, claimreadiness.ErrKeyUnreadable)
	require.NotErrorIs(t, err, claimreadiness.ErrKeyMissing)
	require.ErrorContains(t, err, "instance root key")
}

func TestActivationKeyEscrowRestartAfterJWTPrune(t *testing.T) {
	checkActivationKeyEscrowRestart(t, keysTestDB(t), nil, nil)
}

// The untagged gate exercises signer and JWT paths with SQLite. The Postgres
// witness additionally stores the identical envelope in the real journal.
func checkActivationKeyEscrowRestart(t *testing.T, db *gorm.DB, restart func(*gorm.DB) *gorm.DB, journal func(*gorm.DB, []byte, controljournal.ActivationPurpose) []byte) {
	t.Helper()
	ctx := t.Context()
	cfg := rootKeyConfig(t)
	manager, store := keysTestManager(t, db, cfg)
	jwt, err := manager.loadSigningKeysLocked(ctx)
	require.NoError(t, err)
	signer := mintedSigner(t, manager.db, store)
	var first activationSigningKey
	require.NoError(t, registry(ctx, signer).Where("active").Take(&first).Error)

	payloads := map[controljournal.ActivationPurpose][]byte{
		controljournal.PurposeStoredReceipt:        []byte("{ \"kind\": \"ACK\" }\n"),
		controljournal.PurposeReleaseAuthorization: []byte("{ \"kind\": \"RELEASE\" }\n"),
	}
	proofs := make(map[controljournal.ActivationPurpose][]byte)
	for purpose, payload := range payloads {
		proofs[purpose], err = signer.Sign(ctx, purpose, payload)
		require.NoError(t, err)
		if journal != nil {
			journal(registry(ctx, signer), proofs[purpose], purpose)
		}
	}
	keyID, err := signer.Rotate(ctx)
	require.NoError(t, err)
	require.NotEqual(t, first.KeyID, keyID)
	_, err = store.Resolve(ctx, first.ref())
	require.ErrorIs(t, err, secrets.ErrSecretNotFound)
	err = registry(ctx, signer).Delete(&first).Error
	require.ErrorContains(t, err, "activation verification keys are retained")
	require.ErrorContains(t, registry(ctx, signer).Model(&first).UpdateColumn("public_key", make([]byte, ed25519.PublicKeySize)).Error,
		"activation verification keys are retained")
	require.NoError(t, schema.NewControlSignerV20().Migrate(registry(ctx, signer)))

	// Age out the original JWT key via the real rotation and retention path.
	now := time.Now().UTC()
	manager.now = func() time.Time { return now }
	_, err = manager.rotateSigningKeyLocked(ctx, time.Hour)
	require.NoError(t, err)
	manager.now = func() time.Time { return now.Add(2 * time.Hour) }
	final, err := manager.rotateSigningKeyLocked(ctx, time.Hour)
	require.NoError(t, err)
	require.Len(t, final.publicKeys, 2)
	for _, key := range final.publicKeys {
		require.False(t, jwt.active.PublicKey.Equal(key))
	}

	// Exercise escrow wrap/encode/decode/open and construct the same secret
	// store that startup builds from an escrow-restored instance root key.
	raw, err := cfg.DecodedRootKey()
	require.NoError(t, err)
	defer zero(raw)
	const passphrase = "test-escrow-passphrase"
	params := escrow.KDFParams{Alg: escrow.KDFArgon2id, Time: 1, Memory: 8, Threads: 1}
	artifact, err := escrow.Wrap(raw, passphrase, "test-instance", params, now)
	require.NoError(t, err)
	encoded, err := artifact.Encode()
	require.NoError(t, err)
	decoded, err := escrow.Decode(encoded)
	require.NoError(t, err)
	restored, err := escrow.Open(decoded, passphrase)
	require.NoError(t, err)
	defer zero(restored)
	cfg.RootKey = base64.StdEncoding.EncodeToString(restored)
	if restart != nil {
		db = restart(db)
	}
	newManager, restoredStore := keysTestManager(t, db, cfg)
	restarted := NewActivationSigner(newManager.db, restoredStore)
	require.NoError(t, restarted.Check(ctx))
	for purpose, proof := range proofs {
		if journal != nil {
			persisted := journal(registry(ctx, restarted), nil, purpose)
			require.Equal(t, proof, persisted)
			proof = persisted
		}
		got, err := restarted.Verify(registry(ctx, restarted), purpose, proof)
		require.NoError(t, err)
		require.Equal(t, payloads[purpose], got)
	}
	newEvidence, err := restarted.Sign(ctx, controljournal.PurposeStoredReceipt, payloads[controljournal.PurposeStoredReceipt])
	require.NoError(t, err)
	newPublic, err := restarted.ActiveKey(ctx, keyID)
	require.NoError(t, err)
	_, err = controljournal.VerifyActivationEvidence(controljournal.PurposeStoredReceipt, newEvidence,
		func(id string) (ed25519.PublicKey, error) {
			require.Equal(t, keyID, id)
			return newPublic, nil
		})
	require.NoError(t, err)
}
