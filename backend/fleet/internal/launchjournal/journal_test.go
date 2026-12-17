// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package launchjournal

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-fleet/opjournal"
)

func request() Request {
	return Request{
		Project:      "p",
		RequestID:    "first",
		Requester:    opjournal.Actor{Issuer: "issuer", Subject: "person", Incarnation: "1", Sid: "session"},
		ClusterUID:   "11111111-1111-4111-8111-111111111111",
		CloudProject: "cloud-project",
		Location:     "us-central1",
		CloudName:    "dcf-abcdefghijklmnopqrstuvwxyz",
		Instance:     "alpha",
		Shape:        "small",
		Profile:      "default",
		Release:      "v1.18.0",
	}
}

func TestCanonicalLaunch(t *testing.T) {
	in := request()
	body, digest, err := in.canonical()
	require.NoError(t, err)
	_, want, err := opjournal.CanonicalRequest(body)
	require.NoError(t, err)
	require.Equal(t, want, digest)
	in.Shape = "large"
	_, changed, err := in.canonical()
	require.NoError(t, err)
	require.NotEqual(t, digest, changed)
	in = request()
	in.CloudProject = "other"
	_, changed, err = in.canonical()
	require.NoError(t, err)
	require.NotEqual(t, digest, changed)
	in.Requester.Sid = ""
	_, _, err = in.canonical()
	require.ErrorIs(t, err, opjournal.ErrInvalid)
}

func TestLaunchTransitions(t *testing.T) {
	for _, from := range []State{Requested, Unknown, Succeeded, Failed, Cancelled, "FUTURE"} {
		for _, to := range []State{Requested, Unknown, Succeeded, Failed, Cancelled, "FUTURE"} {
			want := from == Requested && (to == Unknown || to == Cancelled) || from == Unknown && (to == Succeeded || to == Failed)
			require.Equal(t, want, legal(from, to), "%s -> %s", from, to)
		}
	}
}

func TestIntentBeforeSubmission(t *testing.T) {
	ctx := context.Background()
	lost := errors.New("lost response")
	calls := 0
	committed := false
	submit := func(context.Context) (string, error) {
		require.True(t, committed, "provider called before commit")
		calls++
		return "op", lost
	}
	_, err := dispatch(ctx, func() error { return lost }, submit)
	require.ErrorIs(t, err, lost)
	require.Zero(t, calls)
	_, err = dispatch(ctx, func() error {
		committed = true
		return nil
	}, submit)
	require.ErrorIs(t, err, lost)
	require.Equal(t, 1, calls)
	_, err = dispatch(ctx, func() error { return nil }, func(context.Context) (string, error) { return "", nil })
	require.ErrorIs(t, err, ErrUnknown, "an answer without an operation name is a lost response")
}
