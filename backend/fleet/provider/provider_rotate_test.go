// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

func TestProviderRotatePasswordProof(t *testing.T) {
	for _, tc := range []struct {
		old, next bool
		err       error
	}{{true, true, nil}, {false, false, nil}, {false, true, errors.New("timeout")}} {
		_, e := passwordState(tc.old, tc.next, tc.err, nil)
		require.Error(t, e)
		// Only a refusal of both passwords names the administrator step.
		require.Equal(t, !tc.old && !tc.next && tc.err == nil, errors.Is(e, ErrRuntimePasswordUnknown))
	}
	ok, e := passwordState(false, true, nil, nil)
	require.NoError(t, e)
	require.True(t, ok)
}

func TestProviderRotateAdoption(t *testing.T) {
	ctx := t.Context()
	g := grantFixture(t)
	require.NoError(t, g.Finalize(ctx, "admin", "epoch"))
	old, next := make([]byte, 32), bytes.Repeat([]byte{1}, 32)
	g.BeforeCommit = func(context.Context) error { return nil }
	for _, apply := range []bool{false, true, true} {
		done, err := g.RotateAdoption(ctx, old, next, apply)
		require.NoError(t, err)
		require.Equal(t, apply, done)
	}
	require.False(t, g.matchesVerifier(g.DB, old))
	require.NoError(t, g.DB.Create(&providerAdoptionKey{ProjectID: g.Project, KeyHash: old}).Error)
	_, err := g.RotateAdoption(ctx, old, next, true)
	require.Error(t, err)
}

func TestProviderRotateSignerSnapshot(t *testing.T) {
	ctx := t.Context()
	old, next := trustKey(t), trustKey(t)
	f := newTrustFixture(t, &old.PublicKey)
	trust, advance := newFixtureTrust(t, KeyTrustConfig{Builtin: &f.pins, Managed: noManagedKeys})
	require.Empty(t, trust.BuiltinSigner())
	require.NoError(t, trust.Refresh(ctx, IdentityIssuerBuiltin))
	require.Equal(t, auth.Thumbprint(&old.PublicKey), trust.BuiltinSigner())
	advance(2 * time.Second)
	f.setKeys(t, &old.PublicKey, &next.PublicKey)
	require.NoError(t, trust.Refresh(ctx, IdentityIssuerBuiltin))
	require.Empty(t, trust.BuiltinSigner())
	advance(2 * time.Second)
	f.setKeys(t, &next.PublicKey)
	require.NoError(t, trust.Refresh(ctx, IdentityIssuerBuiltin))
	require.Equal(t, auth.Thumbprint(&next.PublicKey), trust.BuiltinSigner())
	advance(keyHardAge)
	require.Empty(t, trust.BuiltinSigner())
}

func TestProviderRotateEndBrowserSessions(t *testing.T) {
	ctx := t.Context()
	g := grantFixture(t)
	require.NoError(t, g.Finalize(ctx, "admin", "epoch"))
	require.NoError(t, g.DB.AutoMigrate(&providerBrowserState{}))
	for _, mode := range []IdentityIssuerMode{IdentityIssuerBuiltin, IdentityIssuerExternal} {
		require.NoError(t, g.DB.Create(&providerBrowserState{FlowID: string(mode), IssuerKind: mode}).Error)
	}
	require.Error(t, g.EndBrowserSessions(ctx, false))
	g.BeforeCommit = func(context.Context) error { return nil }
	require.NoError(t, g.EndBrowserSessions(ctx, true))
	require.NoError(t, g.EndBrowserSessions(ctx, false))
}

func TestProviderRotatePasswordLoggingRefusal(t *testing.T) {
	for _, pair := range [][2]error{{ErrAdoptionKeyLogging, nil}, {nil, ErrAdoptionKeyLogging}} {
		_, err := passwordState(false, false, pair[0], pair[1])
		require.ErrorIs(t, err, ErrAdoptionKeyLogging)
	}
}

func TestAdoptionLoggingNamesPlanSetting(t *testing.T) {
	require.ErrorContains(t, ErrAdoptionKeyLogging, "auto_explain.log_min_duration")
}

func TestCancelledPasswordRecovery(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	changed, err := recoverPasswordChange(ctx, func() (bool, error) {
		cancel()
		return false, errRotation
	})
	require.False(t, changed)
	require.ErrorIs(t, err, context.Canceled)
	_, err = recoverPasswordChange(ctx, func() (bool, error) {
		t.Fatal("retried on a cancelled context")
		return false, nil
	})
	require.ErrorIs(t, err, context.Canceled)
}

// A refusal names the failed step, and of the cause only a timeout or the
// server's code: the server's text can hold a verifier or a login.
func TestRotationRefusalNamesTheStepOnly(t *testing.T) {
	const secret = "SCRAM-SHA-256$verifier"
	for want, cause := range map[string]error{
		"the change failed with SQLSTATE 25006": &pgconn.PgError{Code: "25006", Message: secret, Where: secret},
		"the change timed out":                  fmt.Errorf("%s: %w", secret, context.DeadlineExceeded),
		"the change failed":                     errors.New(secret),
	} {
		err := unverified("the change", cause)
		require.ErrorIs(t, err, errRotation)
		require.Equal(t, errRotation.Error()+": "+want, err.Error())
	}
	_, err := passwordState(true, false, nil, unverified("the login", context.DeadlineExceeded))
	require.ErrorIs(t, err, errRotation)
	require.ErrorContains(t, err, "the login timed out, with the candidate password")
}
