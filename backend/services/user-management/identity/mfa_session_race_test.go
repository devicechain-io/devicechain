// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base32"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func enrollForMfaSessionRace(t *testing.T, m *Manager, email, password string) (*TotpConfirmation, string) {
	t.Helper()
	ctx := context.Background()
	login, err := m.Login(ctx, email, password)
	require.NoError(t, err)
	enrollment, err := m.BeginTotpEnrollment(ctx, login.IdentityToken, password)
	require.NoError(t, err)
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enrollment.Secret)
	require.NoError(t, err)
	confirmed, err := m.ConfirmTotpEnrollment(ctx, login.IdentityToken, password, credential.GenerateTOTP(seed, time.Now()))
	require.NoError(t, err)
	// The next step, so the re-authentication code is not the one the confirmation spent.
	now := time.Now().Add(30 * time.Second)
	m.now = func() time.Time { return now }
	return confirmed, credential.GenerateTOTP(seed, now)
}

func TestMfaReauthenticationLeavesCodesUntouchedWhenSessionEnds(t *testing.T) {
	for _, method := range []string{"recovery", "totp"} {
		t.Run(method, func(t *testing.T) {
			e := newMfaEnv(t)
			// The newMfaEnv checker again, counting: an attempt the ended sign-in stopped
			// before its code was evaluated must not be counted as a successful check.
			checks := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "credential_checks_total"}, []string{"kind", "outcome"})
			generous := credential.Policy{Free: 1000, Base: time.Second, Cap: time.Minute}
			checker, err := credential.NewChecker(credentialtest.NewStore(), map[credential.Kind]credential.Policy{
				credential.KindIdentity: generous, credential.KindOAuthClient: generous,
				credential.KindTotp: {Unthrottled: true},
			}, credential.WithCounter(checks))
			require.NoError(t, err)
			e.m.credentials = checker
			ctx := context.Background()
			const email, password = "pat@example.com", "pw-1"
			e.createMember(t, email, password)
			confirmed, totp := enrollForMfaSessionRace(t, e.m, email, password)
			totpError := checks.WithLabelValues(string(credential.KindTotp), credential.OutcomeError)
			require.Zero(t, testutil.ToFloat64(totpError))
			id, err := e.store.IdentityByEmail(ctx, email)
			require.NoError(t, err)
			before, err := e.store.ActiveMfaFactorFor(ctx, id.ID)
			require.NoError(t, err)
			const callback = "test:rotate-before-mfa-reauthentication"
			var rotated bool
			require.NoError(t, e.db().Callback().Query().After("gorm:after_query").Register(callback, func(q *gorm.DB) {
				if q.Statement.Table == "iam_mfa_factors" && !rotated {
					rotated = true
					require.NoError(t, e.store.RotateSessionEpoch(ctx, id))
				}
			}))
			t.Cleanup(func() { _ = e.db().Callback().Query().Remove(callback) })

			if method == "recovery" {
				codes, err := e.m.RegenerateRecoveryCodes(ctx, confirmed.Auth.IdentityToken, password, confirmed.RecoveryCodes[0], "203.0.113.5")
				require.Equal(t, ErrInvalidToken, err)
				require.Nil(t, codes)
			} else {
				err := e.m.DisableTotp(ctx, confirmed.Auth.IdentityToken, password, totp, "203.0.113.5")
				require.Equal(t, ErrInvalidToken, err)
			}
			require.True(t, rotated)
			totpSuccess := testutil.ToFloat64(checks.WithLabelValues(string(credential.KindTotp), credential.OutcomeSuccess))
			// Exactly one TOTP success: the enrolment's confirmation, never the stopped attempt.
			require.EqualValues(t, 1, totpSuccess, "an attempt stopped by the ended sign-in was counted as a success")
			require.EqualValues(t, 1, testutil.ToFloat64(totpError), "the unevaluated attempt must be counted once as an error")
			after, err := e.store.ActiveMfaFactorFor(ctx, id.ID)
			require.NoError(t, err)
			require.Equal(t, before.LastStep, after.LastStep, "the stale sign-in spent a TOTP step")
			remaining, err := e.store.MfaRecoveryCodesRemaining(ctx, id.ID)
			require.NoError(t, err)
			require.EqualValues(t, MfaRecoveryCodeCount, remaining, "the stale sign-in spent a recovery code")
		})
	}
}
