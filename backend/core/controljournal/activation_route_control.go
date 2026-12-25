// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"time"
)

// The verbs of a RouteControl.
const (
	RouteCheck = "CHECK"
	RouteClose = "CLOSE"
	RouteOpen  = "OPEN"
)

// RouteRequestReason begins the reason of every closure a request for
// enforcement makes. Reopening lifts only those.
const RouteRequestReason = "claims enforcement request "

// RouteControl asks one owner process to report, close or reopen the command
// routes it owns for a tenant. It is signed under its own purpose, so no other
// owner request can be replayed as one. Closing only refuses more; reopening is
// fenced again by the owner's own rows.
type RouteControl struct {
	Verb, Tenant, RequestID, Actor, Reason string
	Boot                                   OwnerBoot
	Deadline                               time.Time
}

// RouteState is one route as its owner left or found it.
type RouteState struct {
	Route, State string
	// Since is when a route that is not open began closing.
	Since time.Time `json:",omitzero"`
	// Users names what still uses the route, at most 20 of Total.
	Users []string `json:",omitempty"`
	Total int64    `json:",omitempty"`
	// Note says what Users cannot, or why the owner is still waiting.
	Note string `json:",omitempty"`
	// Refusal is why the route must not be closed.
	Refusal string `json:",omitempty"`
}

// RouteFencedRefusal is the refusal of a close that would replace a record an
// activation still relies on.
const RouteFencedRefusal = "an activation relies on this route's record; return the tenant to SHADOW first"

// routeControlAnswer is bound to its request by digest. The owner's TLS key,
// which the caller pinned to the boot it asked, authenticates it.
type routeControlAnswer struct {
	Request []byte
	Routes  []RouteState
}

// Encode returns the bytes to sign as PurposeRouteControl.
func (q RouteControl) Encode() ([]byte, error) {
	if (q.Verb != RouteCheck && q.Verb != RouteClose && q.Verb != RouteOpen) || q.Tenant == "" || q.Actor == "" ||
		q.Reason == "" || !q.Boot.valid() || q.Deadline.IsZero() || q.Deadline.Location() != time.UTC {
		return nil, ErrOwnerProof
	}
	return ownerBytes(q)
}

// AnswerRoutes opens a request addressed to this boot and encodes what apply reports.
func (p *OwnerProcess) AnswerRoutes(raw []byte, apply func(RouteControl) ([]RouteState, error)) ([]byte, error) {
	boot, issuer, _, err := p.endorsed(time.Now())
	if err != nil {
		return nil, err
	}
	q, err := openRouteControl(raw, boot, func(string) (ed25519.PublicKey, error) { return issuer, nil }, time.Now())
	if err != nil {
		return nil, err
	}
	routes, err := apply(q)
	if err != nil {
		return nil, err
	}
	// A query that finds no user leaves an empty list, which the encoding omits
	// and so could not read back.
	for i := range routes {
		if len(routes[i].Users) == 0 {
			routes[i].Users = nil
		}
	}
	sum := sha256.Sum256(raw)
	return ownerBytes(routeControlAnswer{sum[:], routes})
}

func openRouteControl(raw []byte, boot OwnerBoot, keys KeyLookup, now time.Time) (RouteControl, error) {
	var q RouteControl
	data, err := VerifyActivationEvidence(PurposeRouteControl, raw, keys)
	if err != nil || decodeOwner(data, &q) != nil || q.Boot != boot ||
		!now.Before(q.Deadline) || q.Deadline.After(now.Add(OperationLifetime)) {
		return RouteControl{}, ErrOwnerProof
	}
	if _, err := q.Encode(); err != nil {
		return RouteControl{}, err
	}
	return q, nil
}

// OpenRouteControlAnswer checks that answer replies to request and returns its routes.
func OpenRouteControlAnswer(request, answer []byte) ([]RouteState, error) {
	var a routeControlAnswer
	sum := sha256.Sum256(request)
	if decodeOwner(answer, &a) != nil || string(a.Request) != string(sum[:]) || len(a.Routes) == 0 {
		return nil, ErrOwnerProof
	}
	return a.Routes, nil
}

// RouteControlFunc is an owner's answer to a RouteControl.
type RouteControlFunc func(context.Context, *OwnerProcess, []byte) ([]byte, error)
