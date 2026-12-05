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

// Peer serves one registered service operation under a verified tenant. The
// peer address lives inside the deployment and the caller uses its service JWT.
func Peer[T any, R any](validate func(string) (*auth.Claims, error), tenants map[string]bool, document, result string,
	valid func(T) bool, execute func(context.Context, T) (R, error)) http.Handler {
	inflight := make(chan struct{}, 8)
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
		if claims.TokenType != auth.TokenTypeService || claims.Subject != "dashboard-management" ||
			!slices.Contains(claims.Authorities, string(auth.ShareLinkRead)) ||
			core.ValidateToken(tenant) != nil || !tenants[tenant] {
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

// Validator takes the current validator from the readiness gate on each request.
func Validator(gate *core.ReadinessGate) func(string) (*auth.Claims, error) {
	return func(token string) (*auth.Claims, error) {
		if gate != nil {
			if validator := gate.Validator(); validator != nil {
				return validator.Parse(token)
			}
		}
		return nil, auth.ErrUnauthenticated
	}
}
