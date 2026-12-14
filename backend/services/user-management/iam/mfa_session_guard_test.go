// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A self-service change to the second factor is decided on an identity read when the request
// began, and its password is re-checked against that copy. A password reset, a revoke or a
// disable that commits in between ends the sign-in: the write must see that under the identity's
// lock and change nothing, as a confirmation does (ErrMfaSessionEnded).
func TestMfaSelfServiceWritesRefuseASignInThatEnded(t *testing.T) {
	ends := map[string]func(t *testing.T, s *Store, live *Identity){
		"password reset": func(t *testing.T, s *Store, live *Identity) {
			require.NoError(t, s.SetPasswordHash(context.Background(), live, "new-hash"))
		},
		"sessions revoked": func(t *testing.T, s *Store, live *Identity) {
			require.NoError(t, s.RotateSessionEpoch(context.Background(), live))
		},
		"identity disabled": func(t *testing.T, s *Store, live *Identity) {
			require.NoError(t, s.SetIdentityEnabled(context.Background(), live, false))
		},
		// SetIdentityEnabled also rotates the epoch; this one leaves it, so the enabled
		// condition is checked on its own.
		"identity disabled, epoch unchanged": func(t *testing.T, s *Store, live *Identity) {
			require.NoError(t, s.sys(context.Background()).Model(live).Update("enabled", false).Error)
		},
	}
	for endName, end := range ends {
		t.Run(endName, func(t *testing.T) {
			ctx := context.Background()

			t.Run("disable", func(t *testing.T) {
				s, store := newSsoFixture(t)
				stale, f := enrolled(t, s, store, "disable@example.com")
				live, err := s.IdentityByID(ctx, stale.ID)
				require.NoError(t, err)
				end(t, s, live)
				require.ErrorIs(t, s.DisableMfa(ctx, store, stale), ErrMfaSessionEnded)
				after, err := s.IdentityByID(ctx, stale.ID)
				require.NoError(t, err)
				require.Equal(t, live.SessionEpoch, after.SessionEpoch, "the newer epoch must stand")
				require.True(t, secretExists(t, store, MfaSeedRef(f.ID)), "the factor must stay")
				require.EqualValues(t, 3, count(t, s, &MfaRecoveryCode{}))
			})

			t.Run("recovery codes", func(t *testing.T) {
				s, store := newSsoFixture(t)
				stale, _ := enrolled(t, s, store, "codes@example.com")
				live, err := s.IdentityByID(ctx, stale.ID)
				require.NoError(t, err)
				end(t, s, live)
				require.ErrorIs(t, s.ReplaceMfaRecoveryCodes(ctx, stale, []string{"x1", "x2"}), ErrMfaSessionEnded)
				ok, err := s.RedeemMfaRecoveryCode(ctx, stale.ID, "d1", time.Now())
				require.NoError(t, err)
				require.True(t, ok, "the owner's codes must survive")
			})

			t.Run("begin enrolment", func(t *testing.T) {
				s, store := newSsoFixture(t)
				stale := ssoIdentity(t, s, "begin@example.com")
				live, err := s.IdentityByID(ctx, stale.ID)
				require.NoError(t, err)
				end(t, s, live)
				_, err = s.BeginMfaEnrollmentFor(ctx, store, stale, mfaSeed)
				require.ErrorIs(t, err, ErrMfaSessionEnded)
				require.Zero(t, count(t, s, &MfaFactor{}))
			})
		})
	}

	// The twin: a sign-in that has not ended still does all three.
	t.Run("standing sign-in", func(t *testing.T) {
		ctx := context.Background()
		s, store := newSsoFixture(t)
		id, _ := enrolled(t, s, store, "standing@example.com")
		id, err := s.IdentityByID(ctx, id.ID)
		require.NoError(t, err)
		require.NoError(t, s.ReplaceMfaRecoveryCodes(ctx, id, []string{"x1"}))
		require.NoError(t, s.DisableMfa(ctx, store, id))
		fresh := ssoIdentity(t, s, "fresh@example.com")
		_, err = s.BeginMfaEnrollmentFor(ctx, store, fresh, mfaSeed)
		require.NoError(t, err)
	})
}
