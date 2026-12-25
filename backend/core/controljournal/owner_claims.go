// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"time"
)

// MaxClaimsPage bounds the claims in one answer. A page also ends early once
// its rows would not leave room for the signed envelope.
const MaxClaimsPage = 50

// ClaimsLook asks DM which claims hold commands back in one tenant. A return
// to SHADOW stops applying them, so an operator reads them first and confirms
// the generation read.
type ClaimsLook struct {
	Tenant string
	After  uint64 `json:",omitempty"`
}

// ClaimsSeen is one page of live claims. DM moves Generation with every change
// of a claim, and refuses such a change while it holds a stage. Generation is
// 0 for a tenant that never had a claim.
type ClaimsSeen struct {
	Generation int64
	Live       int64
	Claims     []LiveClaim `json:",omitempty"`
	Next       uint64      `json:",omitempty"`
}

type LiveClaim struct {
	ID               uint64
	Token            string
	Holder           string
	ScopeKind, Scope string
	Reason           string
	ExpiresAt        time.Time
}

func (s ClaimsSeen) answers(q ClaimsLook) bool {
	last := q.After
	for _, c := range s.Claims {
		if c.ID <= last {
			return false
		}
		last = c.ID
	}
	return s.Generation >= 0 && s.Live >= int64(len(s.Claims)) && len(s.Claims) <= MaxClaimsPage &&
		(s.Next == 0 || len(s.Claims) != 0 && s.Next == last)
}

type claimsReader interface {
	LookAtClaims(context.Context, ClaimsLook) (ClaimsSeen, error)
}

func NewClaimsChallenge(boot OwnerBoot, deadline time.Time, look ClaimsLook) ([]byte, error) {
	return newOwnerChallenge(OwnerChallengeRequest{Boot: boot, Deadline: deadline, Claims: &look})
}

func VerifyClaimsLook(boot OwnerBoot, request, answer []byte, live KeyLookup, now time.Time) (ClaimsSeen, error) {
	a, err := verifyOwnerChallenge(boot, false, request, answer, live, now)
	if err != nil || a.Claims == nil {
		return ClaimsSeen{}, ErrOwnerProof
	}
	return *a.Claims, nil
}
