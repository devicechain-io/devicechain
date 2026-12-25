// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"strings"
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
		return identity.NewActivationSigner(mgr, store)
	}
	signer := open()
	c := iam.ArmedCoordinatorForTest(s, signer)
	var keys int64
	registered := func() int64 {
		require.NoError(t, iam.SystemDBForTest(ctx, s).Table("iam_control_activation_signing_keys").Count(&keys).Error)
		return keys
	}

	// An older user-management pod blocks the request, and later the first signature.
	for name, pods := range map[string][]cr.Writer{"none found": nil, "an older one": {{Name: "um-old", ExpectedArea: true}}} {
		status, err := iam.WithUserManagementPodsForTest(c, pods).Request(ctx, in)
		require.NoError(t, err)
		require.Equal(t, "BLOCKED", status.Phase, name)
		require.Equal(t, "USER_MANAGEMENT_RELEASE_UNPROVEN", status.Blockers[0].Code, name)
	}
	status, err := c.Request(ctx, in)
	require.NoError(t, err)
	require.Equal(t, iam.PrepareActivationForTest, status.Phase)
	require.Zero(t, registered(), "recording a request signs nothing")
	called := 0
	old := iam.WithUserManagementPodsForTest(c, []cr.Writer{{Name: "um-old", ExpectedArea: true}})
	iam.OnOwnerCallForTest(old, func() { called++ })
	require.ErrorContains(t, old.Resume(ctx), cr.ErrOldIssuer.Error())
	require.Zero(t, registered())
	require.Zero(t, called, "an owner was asked for a receipt nobody could sign")
	iam.ExpireLeaseForTest(t, s)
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
	status, err = active()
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
	other := release
	other.Epoch++
	otherOperation, err := cr.Attest(ctx, signer, other)
	require.NoError(t, err)
	statement := cr.Statement(release)
	sign := func(purpose cj.ActivationPurpose, payload string) []byte {
		evidence, err := signer.Sign(ctx, purpose, []byte(payload))
		require.NoError(t, err)
		return evidence
	}
	nested := strings.Replace(string(statement), `"Evidence":null`, `"Evidence":"AA=="`, 1)
	require.NotEqual(t, string(statement), nested)
	for name, bad := range map[string]struct {
		receipt  cj.ActivationReceipt
		evidence []byte
	}{
		"a key that was never published":   {release, unpublished},
		"another operation":                {release, otherOperation},
		"a release signed as a receipt":    {release, sign(cj.PurposeStoredReceipt, string(statement))},
		"a receipt signed as a release":    {census, sign(cj.PurposeReleaseAuthorization, string(cr.Statement(census)))},
		"a field this build does not know": {release, sign(cj.PurposeReleaseAuthorization, `{"Later":1,`+string(statement[1:]))},
		"a second statement after it":      {release, sign(cj.PurposeReleaseAuthorization, string(statement)+string(statement))},
		"evidence inside the evidence":     {release, sign(cj.PurposeReleaseAuthorization, nested)},
	} {
		iam.ReplaceEvidenceForTest(t, s, bad.receipt.Owner, bad.receipt.Kind, bad.evidence)
		_, err := active()
		require.ErrorIs(t, err, iam.ErrActivationFencedForTest, name)
		iam.ReplaceEvidenceForTest(t, s, bad.receipt.Owner, bad.receipt.Kind, bad.receipt.Evidence)
	}
	status, err = active()
	require.NoError(t, err)
	require.True(t, status.Active)

	// A key that cannot be used blocks the next request and says which fault it is.
	next := in
	next.RequestID, next.ExpectedRevision, next.ExpectedEffectiveRevision = "next", 2, 2
	store, err := secrets.NewFromConfig(ctx, cfg, mgr.Database)
	require.NoError(t, err)
	var names []string
	db := iam.SystemDBForTest(ctx, s)
	require.NoError(t, db.Model(&secrets.Secret{}).Where("name LIKE 'identity/activation-signing-key/%'").Pluck("name", &names).Error)
	require.Len(t, names, 1)
	ref := secrets.SecretRef{Scope: secrets.ScopeInstance, Name: names[0]}
	require.NoError(t, store.Put(ctx, ref, []byte("short")))
	status, err = c.Request(ctx, next)
	require.NoError(t, err)
	require.Equal(t, []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "ACTIVATION_KEY_UNREADABLE"}}, status.Blockers)
	require.NoError(t, store.Delete(ctx, ref))
	status, err = c.Request(ctx, next)
	require.NoError(t, err)
	require.Equal(t, []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "ACTIVATION_KEY_MISSING"}}, status.Blockers)
}

func TestAbortSurvivesRegistryRotation(t *testing.T) {
	ctx := t.Context()
	s, mgr, in := iam.ActivationStoreForTest(t)
	db := iam.SystemDBForTest(ctx, s)
	require.NoError(t, db.AutoMigrate(&secrets.Secret{}))
	require.NoError(t, schema.NewControlSignerV20().Migrate(db))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	root := make([]byte, 32)
	_, err = rand.Read(root)
	require.NoError(t, err)
	vault, err := secrets.NewFromConfig(ctx, config.SecretsConfiguration{RootKey: base64.StdEncoding.EncodeToString(root)}, mgr.Database)
	require.NoError(t, err)
	signer := identity.NewActivationSigner(mgr, vault)
	c := iam.ArmedCoordinatorForTest(s, signer)
	iam.AbortOwnersForTest(ctx, c)
	status, err := c.Request(ctx, in)
	require.NoError(t, err)
	abort := iam.ControlAbort{Tenant: in.Tenant, RequestID: in.RequestID, ExpectedEpoch: status.Epoch, ExpectedIncarnation: status.Incarnation, Actor: "operator", Reason: "stop"}
	_, err = c.Abort(ctx, abort)
	require.NoError(t, err)
	before := iam.StoredReceiptForTest(t, s, cj.UserManagement, cj.ReceiptAbort)
	_, err = signer.Rotate(ctx)
	require.NoError(t, err)
	c = iam.ArmedCoordinatorForTest(s, identity.NewActivationSigner(mgr, vault))
	iam.AbortOwnersForTest(ctx, c)
	require.NoError(t, c.Resume(ctx))
	status, err = c.Abort(ctx, abort)
	require.NoError(t, err)
	require.Equal(t, "ABORTED", status.Phase)
	require.Equal(t, before.Evidence, iam.StoredReceiptForTest(t, s, cj.UserManagement, cj.ReceiptAbort).Evidence)
}
