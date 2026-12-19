// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/secrets/escrow"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestActivationKeyWrongRootRefused(t *testing.T) {
	db := keysTestDB(t)
	ctx := t.Context()
	rdbm := &rdb.RdbManager{Database: db}
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	signer, err := OpenActivationSigner(ctx, rdbm, store)
	require.NoError(t, err)
	var row activationSigningKey
	require.NoError(t, signer.database(ctx).Where("active").Take(&row).Error)
	checkActivationWrongRoot(t, rdbm, row.KeyID)
	require.Len(t, storedSecrets(t, db), 1)
	require.NoError(t, store.Delete(ctx, row.ref()))
	_, err = OpenActivationSigner(ctx, rdbm, store)
	require.ErrorIs(t, err, secrets.ErrSecretNotFound)
	require.ErrorContains(t, err, row.KeyID)
}

func TestActivationSignerBootReusesCommittedKey(t *testing.T) {
	db := keysTestDB(t)
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	ctx := t.Context()
	var signer *ActivationSigner
	for range 2 {
		var err error
		signer, err = OpenActivationSigner(ctx, &rdb.RdbManager{Database: db}, store)
		require.NoError(t, err)
	}
	var rows []activationSigningKey
	require.NoError(t, signer.database(ctx).Find(&rows).Error)
	require.Equal(t, 1, len(rows)) // a count only: never print the rows
	require.True(t, rows[0].Active)
	require.Len(t, storedSecrets(t, db), 1)
}

func TestActivationSignerRequiresRegistryCommit(t *testing.T) {
	db := keysTestDB(t)
	_, store := keysTestManager(t, db, rootKeyConfig(t))
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_test_signing_key BEFORE INSERT ON iam_control_activation_signing_keys
		BEGIN SELECT RAISE(ABORT, 'fixture: registry write refused'); END`).Error)
	signer, err := OpenActivationSigner(t.Context(), &rdb.RdbManager{Database: db}, store)
	require.ErrorContains(t, err, "fixture: registry write refused")
	require.Nil(t, signer)
	require.Empty(t, storedSecrets(t, db))
}

// A registry that was restored or edited wrongly stops the signer. It never mints over it.
func TestActivationSignerRefusesAnInconsistentRegistry(t *testing.T) {
	fixture := func(t *testing.T) (*ActivationSigner, secrets.SecretStore, *rdb.RdbManager) {
		db := keysTestDB(t)
		_, store := keysTestManager(t, db, rootKeyConfig(t))
		mgr := &rdb.RdbManager{Database: db}
		signer, err := OpenActivationSigner(t.Context(), mgr, store)
		require.NoError(t, err)
		return signer, store, mgr
	}
	t.Run("no active key", func(t *testing.T) {
		signer, store, mgr := fixture(t)
		require.NoError(t, signer.database(t.Context()).Model(&activationSigningKey{}).Where("active").UpdateColumn("active", false).Error)
		_, err := OpenActivationSigner(t.Context(), mgr, store)
		require.ErrorIs(t, err, ErrActivationSigningKey)
		_, err = signer.Sign(t.Context(), controljournal.PurposeStoredReceipt, []byte("x"))
		require.ErrorIs(t, err, ErrActivationSigningKey)
	})
	t.Run("public half of another key", func(t *testing.T) {
		signer, store, mgr := fixture(t)
		db := signer.database(t.Context())
		require.NoError(t, db.Model(&activationSigningKey{}).Where("active").UpdateColumn("active", false).Error)
		public, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		row := activationSigningKey{KeyID: controljournal.ActivationKeyID(public), PublicKey: public, Active: true}
		require.NoError(t, db.Create(&row).Error)
		require.NoError(t, store.Put(t.Context(), row.ref(), make([]byte, ed25519.SeedSize)))
		_, err = OpenActivationSigner(t.Context(), mgr, store)
		require.ErrorIs(t, err, ErrActivationSigningKey)
		require.ErrorContains(t, err, "public and sealed halves differ")
	})
	t.Run("key ID of another key", func(t *testing.T) {
		signer, _, _ := fixture(t)
		public, _, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		kid := strings.Repeat("a", 64)
		require.NoError(t, signer.database(t.Context()).Create(&activationSigningKey{KeyID: kid, PublicKey: public}).Error)
		_, err = signer.PublicKey(t.Context(), kid)
		require.ErrorContains(t, err, "invalid activation registry public key")
	})
}

func checkActivationWrongRoot(t *testing.T, rdbm *rdb.RdbManager, keyID string) {
	t.Helper()
	// Even when the service-wide secret self-test is bypassed, opening the
	// signer must refuse the wrong root and identify the failing handle.
	root, err := rootKeyConfig(t).DecodedRootKey()
	require.NoError(t, err)
	defer zero(root)
	provider, err := secrets.NewInstanceKeyProvider(root)
	require.NoError(t, err)
	wrong, err := OpenActivationSigner(t.Context(), rdbm, secrets.NewStore(rdbm.Database, provider))
	require.ErrorIs(t, err, ErrActivationSigningKey)
	require.ErrorContains(t, err, keyID)
	require.ErrorContains(t, err, "instance root key")
	require.Nil(t, wrong)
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
	signer, err := OpenActivationSigner(ctx, manager.db, store)
	require.NoError(t, err)
	var first activationSigningKey
	require.NoError(t, signer.database(ctx).Where("active").Take(&first).Error)

	payloads := map[controljournal.ActivationPurpose][]byte{
		controljournal.PurposeStoredReceipt:        []byte("{ \"kind\": \"ACK\" }\n"),
		controljournal.PurposeReleaseAuthorization: []byte("{ \"kind\": \"RELEASE\" }\n"),
	}
	proofs := make(map[controljournal.ActivationPurpose][]byte)
	for purpose, payload := range payloads {
		proofs[purpose], err = signer.Sign(ctx, purpose, payload)
		require.NoError(t, err)
		if journal != nil {
			journal(signer.database(ctx), proofs[purpose], purpose)
		}
	}
	keyID, err := signer.Rotate(ctx)
	require.NoError(t, err)
	require.NotEqual(t, first.KeyID, keyID)
	_, err = store.Resolve(ctx, first.ref())
	require.ErrorIs(t, err, secrets.ErrSecretNotFound)
	err = signer.database(ctx).Delete(&first).Error
	require.ErrorContains(t, err, "activation verification keys are retained")
	require.ErrorContains(t, signer.database(ctx).Model(&first).UpdateColumn("public_key", make([]byte, ed25519.PublicKeySize)).Error,
		"activation verification keys are retained")
	require.NoError(t, schema.NewControlSignerV20().Migrate(signer.database(ctx)))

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
	restarted, err := OpenActivationSigner(ctx, newManager.db, restoredStore)
	require.NoError(t, err)
	for purpose, proof := range proofs {
		if journal != nil {
			persisted := journal(restarted.database(ctx), nil, purpose)
			require.Equal(t, proof, persisted)
			proof = persisted
		}
		got, err := restarted.Verify(restarted.database(ctx), purpose, proof)
		require.NoError(t, err)
		require.Equal(t, payloads[purpose], got)
	}
	newEvidence, err := restarted.Sign(ctx, controljournal.PurposeStoredReceipt, payloads[controljournal.PurposeStoredReceipt])
	require.NoError(t, err)
	newPublic, err := restarted.PublicKey(ctx, keyID)
	require.NoError(t, err)
	_, err = controljournal.VerifyActivationEvidence(controljournal.PurposeStoredReceipt, newEvidence,
		func(id string) (ed25519.PublicKey, error) {
			require.Equal(t, keyID, id)
			return newPublic, nil
		})
	require.NoError(t, err)
}
