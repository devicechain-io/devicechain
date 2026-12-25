// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

// holdSignIn is ctx with a person whose sign-in has this long left.
func holdSignIn(ctx context.Context, left time.Duration) context.Context {
	claims, _ := auth.ClaimsFromContext(ctx)
	own := *claims
	own.ExpiresAt = jwt.NewNumericDate(time.Now().Add(left))
	return auth.WithClaims(ctx, &own)
}

func TestHoldAuthorizeNamesACurrentCaller(t *testing.T) {
	now := time.Now()
	person := func(name string, left time.Duration) context.Context {
		return auth.WithClaims(t.Context(), &auth.Claims{Username: name, TokenType: auth.TokenTypeAccess,
			RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(now.Add(left))}})
	}
	service := auth.WithClaims(t.Context(), &auth.Claims{TokenType: auth.TokenTypeService,
		RegisteredClaims: jwt.RegisteredClaims{Subject: "automation", ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute))}})
	forever := auth.WithClaims(t.Context(), &auth.Claims{Username: "ann", TokenType: auth.TokenTypeAccess})
	ann, late, platform := person("ann", time.Minute), person("ann", -time.Second), t.Context()
	for _, c := range []struct {
		op, actor string
		ctx       context.Context
		want      bool
	}{
		{holdPlace, "principal:ann", ann, true}, {holdExtend, "principal:ann", ann, true}, {holdJoin, "principal:ann", ann, true},
		{holdPlace, "principal:ann", late, false}, {holdExtend, "principal:ann", late, false}, {holdJoin, "principal:ann", late, false},
		{holdPlace, "principal:bob", ann, false}, {holdExtend, "principal:bob", ann, false}, {holdJoin, "principal:bob", ann, false},
		{holdPlace, "principal:ann", platform, false}, {holdExtend, "principal:ann", platform, false}, {holdJoin, "principal:ann", platform, false},
		{holdPlace, "", platform, false}, {holdPlace, "principal:ann", forever, false},
		{holdJoin, "service:automation", service, true}, {holdJoin, "fleetop:op-1", platform, true}, {holdJoin, "fleetop:op-1", late, false},
		{holdLoss, "principal:ann", platform, true}, {holdLoss, "principal:ann", ann, false},
		{holdPurge, "tenant-purge", platform, false}, {holdPurge, "tenant-purge", ann, false},
		{holdRepair, "membership-repair", platform, true}, {holdRepair, "membership-repair", ann, false},
		{"", "principal:ann", ann, false}, {"NEW", "principal:ann", ann, false},
	} {
		ok, err := (&holdEvidence{}).Authorize(c.ctx, holdRequest{Operation: c.op, Actor: c.actor}, handoff.Binding{}, now)
		require.NoError(t, err)
		require.Equal(t, c.want, ok, "%s by %q", c.op, c.actor)
	}
}

// A decision signed long after the gate was read asks for its credential first, outside the locks.
// While user-management does not answer, nothing is decided and the next pass tries again.
func TestHoldDecisionWaitsForItsCredential(t *testing.T) {
	e := claimsPost(t)
	f := installHoldFake(e.api)
	f.onSeal = blockSeal
	req := deviceHold(e.dev.Token)
	req.RequestID = "5b0c4ac5-94e4-4e38-9a0f-0a4c4c1b2d11"
	ctx := holdCaller(e.ctx)
	_, err := e.api.PlaceControlHold(ctx, req)
	require.Error(t, err)
	f.unprepared = errors.New("user-management does not answer")
	require.ErrorIs(t, e.api.CancelPendingControlHold(ctx, req.RequestID), f.unprepared)
	row, err := outstandingHold(e.api.RDB.DB(e.ctx))
	require.NoError(t, err)
	require.Equal(t, holdPending, row.Phase)
	require.Empty(t, f.answers)
	f.unprepared = nil
	require.NoError(t, e.api.CancelPendingControlHold(ctx, req.RequestID))
	require.Len(t, f.answers, 1)
}
