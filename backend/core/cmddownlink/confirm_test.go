// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmddownlink

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/handoff"
)

func TestConfirmOnceRequiresIdentity(t *testing.T) {
	q := &rawQuerier{data: `{"confirmCommandDispatch":"new"}`}
	for _, ref := range []DispatchRef{{"", "cmd", "old"}, {"t", "", "old"}, {"t", "cmd", ""}} {
		d, err := ConfirmOnce(t.Context(), NewClaimer(q, ""), ref)
		require.Error(t, err)
		require.Nil(t, d)
	}
	require.Empty(t, q.gotQuery)
	d, err := ConfirmOnce(t.Context(), nil, DispatchRef{"t", "cmd", "old"})
	require.Error(t, err)
	require.Nil(t, d)
}

func TestConfirmOnceRequiresRotation(t *testing.T) {
	for _, reply := range []string{`null`, `""`, `"old"`} {
		q := &rawQuerier{data: `{"confirmCommandDispatch":` + reply + `}`}
		d, err := ConfirmOnce(t.Context(), NewClaimer(q, ""), DispatchRef{"t", "cmd", "old"})
		require.Error(t, err, reply)
		require.Nil(t, d)
		require.Equal(t, reply == "null", errors.Is(err, ErrDispatchLost))
	}
}

// Hold the first wire attempt open. A concurrent copy and a retry after
// the lost reply must both fail without entering the callback.
func TestConfirmOnceConsumesBeforeSend(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		q := &rawQuerier{data: `{"confirmCommandDispatch":"new"}`}
		d, err := ConfirmOnce(ctx, NewClaimer(q, ""), DispatchRef{"t", "cmd", "old"})
		require.NoError(t, err)
		require.Equal(t, "t", q.gotTenant)
		require.Equal(t, map[string]any{"token": "cmd", "dispatchNonce": "old"}, q.gotVars)
		duplicate := *d
		var calls int
		release := make(chan struct{})
		lost := errors.New("reply lost")
		send := func(context.Context) (handoff.Outcome, error) {
			calls++
			if calls == 1 {
				<-release
			}
			return handoff.Indeterminate, lost
		}
		var result handoff.Outcome
		var sendErr error
		go func() { result, sendErr = d.Send(ctx, send) }()
		synctest.Wait()
		require.Equal(t, 1, calls)
		_, err = duplicate.Send(ctx, send)
		close(release)
		synctest.Wait()
		require.ErrorIs(t, sendErr, lost)
		require.Equal(t, handoff.Indeterminate, result)
		require.Error(t, err)
		_, err = d.Send(ctx, send)
		require.Error(t, err)
		require.Equal(t, 1, calls)
		require.Equal(t, "new", d.Nonce())
	})
}

func TestConfirmOnceRefusesInvalidSend(t *testing.T) {
	ctx := t.Context()
	q := &rawQuerier{data: `{"confirmCommandDispatch":"new"}`}
	d, err := ConfirmOnce(ctx, NewClaimer(q, ""), DispatchRef{"t", "cmd", "old"})
	require.NoError(t, err)
	_, err = d.Send(ctx, nil)
	require.Error(t, err)
	for _, invalid := range []*ConfirmedDispatch{nil, {}, d} {
		_, err := invalid.Send(ctx, func(context.Context) (handoff.Outcome, error) {
			t.Fatal("sent without a usable confirmation")
			return "", nil
		})
		require.Error(t, err)
	}
}
