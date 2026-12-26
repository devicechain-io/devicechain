// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharelink

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

// peerConcurrency bounds the reads one reader pod runs at once.
const peerConcurrency = 8

// Peer serves one share operation to dashboard-management. It answers only a SERVICE token
// whose subject is dashboard-management and that carries authority by name (a wildcard does
// not count), for the tenant named in the service-tenant header. The body must be exactly
// {"query": document, "variables": {"input": ...}}; the input is decoded with unknown fields
// refused and must pass valid before execute runs under the tenant.
//
// validate verifies a service token; it returns an error for anything else.
func Peer[T any, R any](validate func(string) (*auth.Claims, error), authority auth.Authority, document, result string,
	valid func(T) bool, execute func(context.Context, T) (R, error)) http.Handler {
	return PeerFor(validate, func(c *auth.Claims) bool { return Admits(c, authority) }, document, result, valid, execute)
}

// PeerFor is Peer with the caller rule given by admits, for an internal operation that is not a
// share link's (core/boardreport). Everything else, from the body rule to the limits, is the same.
func PeerFor[T any, R any](validate func(string) (*auth.Claims, error), admits func(*auth.Claims) bool, document, result string,
	valid func(T) bool, execute func(context.Context, T) (R, error)) http.Handler {
	inflight := make(chan struct{}, peerConcurrency)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		token, ok := auth.BearerToken(r.Header)
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		claims, err := validate(token)
		if err != nil || claims == nil {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		tenant := r.Header.Get(auth.ServiceTenantHeader)
		if !admits(claims) || core.ValidateToken(tenant) != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		select {
		case inflight <- struct{}{}:
			defer func() { <-inflight }()
		default:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		deadline := time.Now().Add(PeerTimeout)
		controller := http.NewResponseController(w)
		_ = controller.SetReadDeadline(deadline)
		_ = controller.SetWriteDeadline(deadline)
		ctx, cancel := context.WithDeadline(core.WithTenant(r.Context(), tenant), deadline)
		defer cancel()
		var input struct {
			Query     string `json:"query"`
			Variables struct {
				Input T `json:"input"`
			} `json:"variables"`
		}
		r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBytes)
		if err := Decode(r.Body, &input); err != nil || input.Query != document || !valid(input.Variables.Input) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		value, err := execute(ctx, input.Variables.Input)
		if err != nil || ctx.Err() != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		response, err := json.Marshal(map[string]any{"data": map[string]R{result: value}})
		if err != nil || len(response) > MaxResponseBytes {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(response)
	})
}

// Admits is the caller rule every share peer applies: a service token minted for
// dashboard-management that names authority itself. Only share-link:read and member:verify
// are accepted as that authority, so a peer cannot be wired to answer a general grant.
func Admits(claims *auth.Claims, authority auth.Authority) bool {
	if authority != auth.ShareLinkRead && authority != auth.MemberVerify {
		return false
	}
	return claims != nil && claims.TokenType == auth.TokenTypeService && claims.Subject == Subject &&
		slices.Contains(claims.Authorities, string(authority))
}

// ServiceValidator verifies a service token with the validator the readiness gate holds now,
// and refuses everything while the gate has none.
func ServiceValidator(gate *core.ReadinessGate) func(string) (*auth.Claims, error) {
	return func(token string) (*auth.Claims, error) {
		if gate != nil {
			if v := gate.Validator(); v != nil {
				return v.ValidateService(token)
			}
		}
		return nil, auth.ErrUnauthenticated
	}
}
