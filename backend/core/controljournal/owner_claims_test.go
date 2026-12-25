// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type claimsAPI struct {
	*wireAPI
	look func(ClaimsLook) ClaimsSeen
}

func (a claimsAPI) LookAtClaims(_ context.Context, q ClaimsLook) (ClaimsSeen, error) {
	return a.look(q), nil
}

func TestOwnerClaimsLook(t *testing.T) {
	f := newOperationFixture(t)
	device := f.op.Boot
	device.Area = DeviceManagement
	command := f.op.Boot
	command.Area = CommandDelivery
	page := func(next uint64, ids ...uint64) ClaimsSeen {
		s := ClaimsSeen{Generation: 4, Live: int64(len(ids)), Next: next}
		for _, id := range ids {
			s.Claims = append(s.Claims, LiveClaim{ID: id, Token: "hold", ExpiresAt: time.Unix(9, 0).UTC()})
		}
		return s
	}
	long := make([]uint64, MaxClaimsPage+1)
	for i := range long {
		long[i] = uint64(i + 6)
	}
	fewer := page(0, 6, 7)
	fewer.Live = 1
	for name, c := range map[string]struct {
		boot  OwnerBoot
		q     ClaimsLook
		reply ClaimsSeen
		ok    bool
	}{
		"page":                {device, ClaimsLook{Tenant: "acme", After: 5}, page(9, 6, 9), true},
		"last page":           {device, ClaimsLook{Tenant: "acme"}, page(0, 6), true},
		"never a claim":       {device, ClaimsLook{Tenant: "acme"}, ClaimsSeen{}, true},
		"no tenant":           {device, ClaimsLook{}, page(0, 6), false},
		"another area":        {command, ClaimsLook{Tenant: "acme"}, page(0, 6), false},
		"before the cursor":   {device, ClaimsLook{Tenant: "acme", After: 6}, page(0, 6), false},
		"out of order":        {device, ClaimsLook{Tenant: "acme"}, page(0, 7, 6), false},
		"skips to a later":    {device, ClaimsLook{Tenant: "acme"}, page(8, 6), false},
		"next without a page": {device, ClaimsLook{Tenant: "acme"}, page(8), false},
		"too long":            {device, ClaimsLook{Tenant: "acme"}, page(0, long...), false},
		"more than are live":  {device, ClaimsLook{Tenant: "acme"}, fewer, false},
		"negative generation": {device, ClaimsLook{Tenant: "acme"}, ClaimsSeen{Generation: -1}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f.enrol(t, c.boot, f.issuer)
			addr := serveWire(t, NewOwnerTransport(f.p, claimsAPI{&wireAPI{}, func(got ClaimsLook) ClaimsSeen {
				require.Equal(t, c.q, got)
				return c.reply
			}}), nil)
			data, err := NewClaimsChallenge(c.boot, time.Now().UTC().Add(time.Second), c.q)
			require.NoError(t, err)
			request := signed(t, PurposeIdentify, f.issuer, data)
			answer, peer, err := callOwner(t.Context(), addr, c.boot, f.keys(), "identify", request)
			var seen ClaimsSeen
			if err == nil {
				seen, err = VerifyClaimsLook(peer, request, answer, f.keys().Live, time.Now())
			}
			if !c.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, c.reply, seen)
			_, err = VerifyPublisherReview(peer, request, answer, f.keys().Live, time.Now())
			require.Error(t, err)
		})
	}

	// An owner that cannot answer, such as one from before this look, refuses it.
	f.enrol(t, device, f.issuer)
	data, err := NewClaimsChallenge(device, time.Now().UTC().Add(time.Second), ClaimsLook{Tenant: "acme"})
	require.NoError(t, err)
	_, _, err = callOwner(t.Context(), serveWire(t, NewOwnerTransport(f.p, &wireAPI{}), nil), device, f.keys(), "identify", signed(t, PurposeIdentify, f.issuer, data))
	require.Error(t, err)
}
