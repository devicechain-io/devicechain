// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type enrollmentAttemptStore struct {
	*credentialtest.Store
	afterMatch func()
}

func (s *enrollmentAttemptStore) Delete(key string, opts ...nats.DeleteOpt) error {
	if err := s.Store.Delete(key, opts...); err != nil {
		return err
	}
	s.afterMatch()
	return nil
}

func TestBeginTotpEnrollmentRefusesRevocationAfterPasswordCheck(t *testing.T) {
	e := newMfaEnv(t)
	e.createMember(t, "pat@example.com", "pw-1")
	checkEnrollmentRevocation(t, e.m, e.db())
}

func checkEnrollmentRevocation(t *testing.T, m *Manager, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	const email, password = "pat@example.com", "pw-1"
	signedIn, err := m.Login(ctx, email, password)
	require.NoError(t, err)
	live, err := m.iam.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	epoch := live.SessionEpoch

	// The checker clears the attempt only after the password has matched. Rotate a
	// separately loaded identity here, after enrollment has validated its token.
	attempts := &enrollmentAttemptStore{
		Store: credentialtest.NewStore(),
		afterMatch: func() {
			require.NoError(t, m.iam.RotateSessionEpoch(ctx, live))
		},
	}
	now := func() time.Time { return time.Unix(1_700_000_000, 0) }
	m.credentials, err = credential.NewChecker(attempts, map[credential.Kind]credential.Policy{
		credential.KindIdentity: {Free: 3, Base: time.Second, Cap: time.Minute},
	}, credential.WithClock(now))
	require.NoError(t, err)

	enrollment, err := m.BeginTotpEnrollment(ctx, signedIn.IdentityToken, password)
	assert.ErrorIs(t, err, ErrInvalidToken, "a sign-in ended after the password check")
	assert.True(t, enrollment == nil, "the ended sign-in was issued an enrollment")
	current, err := m.iam.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	require.NotEqual(t, epoch, current.SessionEpoch, "the password-check hook must have revoked the session")
	_, err = m.iam.MfaFactorFor(ctx, live.ID)
	assert.ErrorIs(t, err, iam.ErrMfaFactorNotFound, "the ended sign-in left a factor row")
	var sealed int64
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).Unscoped().Model(&secrets.Secret{}).Count(&sealed).Error)
	assert.Zero(t, sealed, "the ended sign-in left a sealed seed")
}
