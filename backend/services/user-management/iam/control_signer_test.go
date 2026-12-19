// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
)

func TestCoordinatorUsesTheDurableSigner(t *testing.T) {
	s, mgr, in := iam.ActivationStoreForTest(t)
	db := iam.SystemDBForTest(t.Context(), s)
	require.NoError(t, db.AutoMigrate(&secrets.Secret{}))
	require.NoError(t, schema.NewControlSignerV20().Migrate(db))
	// Each SQLite :memory: connection is its own database. With one connection, a key read
	// outside the coordinator's transaction would wait for that transaction for ever.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	checkDurableSigner(t, s, mgr, in)
}

// checkDurableSigner drives one activation to the end across a key rotation and a restart,
// then refuses each way the stored evidence can be wrong.
func checkDurableSigner(t *testing.T, s *iam.Store, mgr *rdb.RdbManager, in iam.ControlRequest) {
	t.Helper()
	ctx := t.Context()
	root := make([]byte, 32)
	_, err := rand.Read(root)
	require.NoError(t, err)
	cfg := config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(root)}
	open := func() *identity.ActivationSigner {
		store, err := secrets.NewFromConfig(ctx, cfg, mgr.Database)
		require.NoError(t, err)
		signer, err := identity.OpenActivationSigner(ctx, mgr, store)
		require.NoError(t, err)
		return signer
	}
	signer := open()
	c := iam.ArmedCoordinatorForTest(s, signer)
	_, err = c.Request(ctx, in)
	require.NoError(t, err)
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	_, err = signer.Rotate(ctx)
	require.NoError(t, err)
	c = iam.ArmedCoordinatorForTest(s, open())
	for range 3 {
		require.NoError(t, c.Resume(ctx))
	}
	active := func() (*iam.ControlStatus, error) { return c.Status(ctx, in.Tenant) }
	status, err := active()
	require.NoError(t, err)
	require.Equal(t, iam.CompleteActivationForTest, status.Phase)
	require.Equal(t, control.ModeEnforce, status.Effective)
	require.True(t, status.Active)

	kid := func(r cj.ActivationReceipt) string { return hex.EncodeToString(r.Evidence[1:33]) }
	census := iam.StoredReceiptForTest(t, s, cj.UserManagement, cj.ReceiptCensus)
	release := iam.StoredReceiptForTest(t, s, cj.UserManagement, cj.ReceiptRelease)
	require.NotEqual(t, kid(census), kid(release), "the rotation happened inside the operation")

	_, foreign, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	unpublished, err := cj.SignActivationEvidence(cj.PurposeReleaseAuthorization, foreign, cr.Statement(release))
	require.NoError(t, err)
	wrongPurpose, err := signer.Sign(ctx, cj.PurposeStoredReceipt, cr.Statement(release))
	require.NoError(t, err)
	other := release
	other.Epoch++
	otherOperation, err := cr.Attest(ctx, signer, other)
	require.NoError(t, err)
	unknownField, err := signer.Sign(ctx, cj.PurposeReleaseAuthorization,
		append([]byte(`{"Later":1,`), cr.Statement(release)[1:]...))
	require.NoError(t, err)
	for name, evidence := range map[string][]byte{
		"a key that was never published": unpublished, "another purpose": wrongPurpose,
		"another operation": otherOperation, "a field this build does not know": unknownField,
	} {
		iam.ReplaceEvidenceForTest(t, s, release.Owner, release.Kind, evidence)
		_, err := active()
		require.ErrorIs(t, err, iam.ErrActivationFencedForTest, name)
	}
	iam.ReplaceEvidenceForTest(t, s, release.Owner, release.Kind, release.Evidence)
	status, err = active()
	require.NoError(t, err)
	require.True(t, status.Active)
}
