// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

func TestProviderRotateSigner(t *testing.T) {
	ctx := t.Context()
	p, m, temp := realmFixture(t)
	require.NoError(t, p.Seed(ctx, "seed", temp, false))
	before, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	old, done, err := p.ProviderSigner(ctx, "rotate", "", true, false)
	require.NoError(t, err)
	require.False(t, done)
	p.BeforeCommit = func(context.Context) error { return errRealm }
	_, _, err = p.ProviderSigner(ctx, "rotate", old, true, true)
	require.Error(t, err)
	p.BeforeCommit = func(context.Context) error { return nil }
	next, done, err := p.ProviderSigner(ctx, "rotate", old, true, true)
	require.NoError(t, err)
	require.True(t, done)
	require.NotEqual(t, old, next)
	after, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.NotEqual(t, before.SessionEpoch, after.SessionEpoch)
	replay, done, err := p.ProviderSigner(ctx, "rotate", old, true, true)
	require.NoError(t, err)
	require.True(t, done)
	require.Equal(t, next, replay)
	last, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.Equal(t, after.SessionEpoch, last.SessionEpoch)
	_, _, err = p.ProviderSigner(ctx, "rotate", old, false, true)
	require.Error(t, err)
	_, _, err = p.ProviderSigner(ctx, "other", old, true, true)
	require.Error(t, err)
}

func TestProviderSignerBoundedRead(t *testing.T) {
	p, _, temporary := realmFixture(t)
	require.NoError(t, p.Seed(t.Context(), "install", temporary, false))
	checked := false
	p.BeforeCommit = func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 5*time.Second)
		checked = true
		return nil
	}
	kid, done, err := p.ProviderSigner(context.Background(), "detach", "", false, false)
	require.NoError(t, err)
	require.True(t, checked)
	require.NotEmpty(t, kid)
	require.False(t, done)

	checked = false
	require.NoError(t, p.VerifyAccount(context.Background(), false))
	require.True(t, checked)
	require.Error(t, p.VerifyAccount(context.Background(), true), "pending enrollment")
}

// The enrolled check reads the factor through the IAM store, inside the same
// snapshot as the realm and the account.
func TestProviderVerifyEnrolledAccount(t *testing.T) {
	ctx := t.Context()
	p, m, temporary := realmFixture(t)
	require.NoError(t, p.Seed(ctx, "install", temporary, false))
	first, err := m.iam.IdentityByEmail(ctx, p.First)
	require.NoError(t, err)
	require.NoError(t, m.iam.SetIdentityEnabled(ctx, first, true))
	require.NoError(t, p.DB.Where("identity_id = ?", first.ID).Delete(&providerEnrollment{}).Error)
	require.Error(t, p.VerifyAccount(ctx, true), "no factor")

	now := time.Now()
	factor := iam.MfaFactor{IdentityID: first.ID, Kind: iam.MfaKindTotp, State: iam.MfaStateActive, SecretName: "seed", ConfirmedAt: &now}
	require.NoError(t, p.DB.Create(&factor).Error)
	require.NoError(t, p.VerifyAccount(ctx, true))

	require.NoError(t, p.DB.Model(&factor).Update("state", iam.MfaStatePending).Error)
	require.Error(t, p.VerifyAccount(ctx, true), "factor not active")
}

// A caller can hold an IAM snapshot of another service database, where the
// same numeric identity does have an active factor. The check must refuse
// that context rather than take the factor from there.
func TestProviderVerifyRefusesForeignSnapshot(t *testing.T) {
	ctx := t.Context()
	enroll := func(state string) (ProviderOperator, *Manager) {
		p, m, temporary := realmFixture(t)
		require.NoError(t, p.Seed(ctx, "install", temporary, false))
		first, err := m.iam.IdentityByEmail(ctx, p.First)
		require.NoError(t, err)
		require.EqualValues(t, 1, first.ID, "both databases use the same identity ID")
		require.NoError(t, m.iam.SetIdentityEnabled(ctx, first, true))
		require.NoError(t, p.DB.Where("identity_id = ?", first.ID).Delete(&providerEnrollment{}).Error)
		now := time.Now()
		require.NoError(t, p.DB.Create(&iam.MfaFactor{IdentityID: first.ID, Kind: iam.MfaKindTotp, State: state, SecretName: "seed", ConfirmedAt: &now}).Error)
		return p, m
	}
	realm, _ := enroll(iam.MfaStatePending)
	_, other := enroll(iam.MfaStateActive)
	require.Error(t, realm.VerifyAccount(ctx, true), "the realm's own factor is pending")
	require.NoError(t, other.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		require.ErrorIs(t, realm.VerifyAccount(ctx, true), iam.ErrOutsideSnapshot)
		require.ErrorIs(t, realm.VerifyUpgrade(ctx), iam.ErrOutsideSnapshot)
		return nil
	}))
	require.NoError(t, realm.VerifyUpgrade(ctx), "the same check outside the snapshot")
}
