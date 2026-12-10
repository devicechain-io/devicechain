// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base32"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-user-management/iam"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// putHookKV runs a hook just before the first session record is written: the moment between a
// sign-in's credential check and the token it mints.
type putHookKV struct {
	nats.KeyValue
	beforeSessionPut func()
}

func (h *putHookKV) Put(key string, value []byte) (uint64, error) {
	if h.beforeSessionPut != nil && strings.HasPrefix(key, sessionKeyPrefix) {
		hook := h.beforeSessionPut
		h.beforeSessionPut = nil
		hook()
	}
	return h.KeyValue.Put(key, value)
}

func (h *putHookKV) LeaderGet(key string) (nats.KeyValueEntry, error) {
	return leaderGetOf(h.KeyValue, key)
}

// sessionKeysFor lists the session records and index entries the bucket holds for email.
func sessionKeysFor(t *testing.T, kv nats.KeyValue, email string) []string {
	t.Helper()
	keys, err := kv.Keys()
	if err != nil {
		require.ErrorIs(t, err, nats.ErrNoKeysFound)
		return nil
	}
	var out []string
	for _, k := range keys {
		if strings.HasPrefix(k, sessionKeyPrefix) || strings.HasPrefix(k, sessionIndexPrefix) {
			out = append(out, k)
		}
	}
	return out
}

// An administrator disabled between the credential check and the mint gets no token: the admin
// plane accepts an identity token on its signature, so one minted from the epoch the disable
// ended would work until it expired. Nor is the session record it wrote left behind.
func TestASignInDisabledBeforeItsTokenIsMintedGetsNone(t *testing.T) {
	for name, signIn := range map[string]func(e *mfaEnv, disable bool) error{
		"password": func(e *mfaEnv, disable bool) error {
			if disable {
				e.hook.beforeSessionPut = e.disable
			}
			_, err := e.m.Login(context.Background(), "pat@example.com", "pw-1")
			return err
		},
		"second-factor enrolment": func(e *mfaEnv, disable bool) error {
			ctx := context.Background()
			ia, err := e.m.Login(ctx, "pat@example.com", "pw-1")
			require.NoError(t, err)
			enr, err := e.m.BeginTotpEnrollment(ctx, ia.IdentityToken, "pw-1")
			require.NoError(t, err)
			seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enr.Secret)
			require.NoError(t, err)
			if disable {
				e.hook.beforeSessionPut = e.disable
			}
			_, err = e.m.ConfirmTotpEnrollment(ctx, ia.IdentityToken, "pw-1", credential.GenerateTOTP(seed, time.Now()))
			return err
		},
	} {
		for _, disable := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " control", true: " disabled"}[disable], func(t *testing.T) {
				e := newMfaEnvWithPutHook(t)
				e.createMember(t, "pat@example.com", "pw-1")
				err := signIn(e.mfaEnv, disable)
				if !disable {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, ErrInvalidCredentials)
				require.Empty(t, sessionKeysFor(t, e.m.refreshKV, "pat@example.com"), "the refused sign-in left its session record")
			})
		}
	}
}

type mfaEnvPutHook struct {
	*mfaEnv
}

func newMfaEnvWithPutHook(t *testing.T) *mfaEnvPutHook {
	t.Helper()
	e := newMfaEnv(t)
	h := &putHookKV{KeyValue: e.m.refreshKV}
	e.m.refreshKV = h
	e.hook = h
	e.disable = func() {
		id, err := e.store.IdentityByEmail(context.Background(), "pat@example.com")
		require.NoError(t, err)
		require.NoError(t, e.store.SetIdentityEnabled(context.Background(), id, false))
	}
	return &mfaEnvPutHook{mfaEnv: e}
}

// A confirmation whose sign-in ended before it ran is not charged for a wrong code: it spends
// none of the pending enrolment's budget, so a stale request cannot void it.
func TestAnEndedSignInIsNotChargedForAWrongConfirmationCode(t *testing.T) {
	e := newMfaEnv(t)
	e.createMember(t, "pat@example.com", "pw-1")
	ctx := context.Background()
	ia, err := e.m.Login(ctx, "pat@example.com", "pw-1")
	require.NoError(t, err)
	_, err = e.m.BeginTotpEnrollment(ctx, ia.IdentityToken, "pw-1")
	require.NoError(t, err)
	checked, err := e.store.IdentityByEmail(ctx, "pat@example.com")
	require.NoError(t, err)
	now, err := e.store.IdentityByEmail(ctx, "pat@example.com")
	require.NoError(t, err)
	require.NoError(t, e.store.RotateSessionEpoch(ctx, now))

	reject := func([]byte) (int64, bool, error) { return 0, false, nil }
	for i := 0; i < iam.MfaConfirmBudget; i++ {
		err = e.store.ConfirmMfaEnrollmentRotating(ctx, e.m.secrets, checked, reject, nil, time.Now())
		require.ErrorIs(t, err, iam.ErrMfaSessionEnded)
	}
	f, err := e.store.MfaFactorFor(ctx, checked.ID)
	require.NoError(t, err)
	require.Equal(t, iam.MfaStatePending, f.State, "a stale request voided the enrolment")
	require.Zero(t, f.FailedCount, "a stale request was charged")
}
