// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
)

// maxMintBodyBytes caps the mint request body read.
const maxMintBodyBytes = 1 << 16

// ServiceTokenCeilingMode controls the shared-secret mint's authority ceiling.
type ServiceTokenCeilingMode string

const (
	ServiceTokenCeilingObserve ServiceTokenCeilingMode = "observe"
	ServiceTokenCeilingEnforce ServiceTokenCeilingMode = "enforce"
)

const serviceTokenCeilingViolationCode = "SERVICE_TOKEN_CEILING_VIOLATION"

// ServiceTokenCeilingError is the refusal of an authenticated, validated mint request.
type ServiceTokenCeilingError struct {
	Verdict auth.ServiceCeilingVerdict
}

func (e *ServiceTokenCeilingError) Error() string {
	return "request exceeds the caller's service-token authority ceiling"
}

func (m ServiceTokenCeilingMode) check(result auth.ServiceCeilingResult) *ServiceTokenCeilingError {
	if m == ServiceTokenCeilingEnforce && result.Verdict != auth.CeilingWithin {
		return &ServiceTokenCeilingError{Verdict: result.Verdict}
	}
	return nil
}

// ServiceTokenHandler builds the HTTP handler for the service-token mint endpoint
// (ADR-044 amendment) — the trust root of the synchronous cross-service call
// primitive. secret returns the configured shared service secret (empty disables
// minting, fail-closed); issue signs a service token for the requested subject +
// authorities. It is a standalone function (not an inline closure over main's
// globals) so every branch is unit-testable.
func ServiceTokenHandler(secret func() string, issue func(subject string, authorities []string) (auth.IssuedToken, error), ceiling *ServiceCeilingObserver, mode ServiceTokenCeilingMode) http.Handler {
	return BoundRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		configured := secret()
		if configured == "" {
			http.Error(w, "service-token minting is not configured", http.StatusServiceUnavailable)
			return
		}
		// Compare fixed-width SHA-256 digests under a constant-time compare so the
		// check leaks neither the secret's content nor its length.
		presented := r.Header.Get(auth.ServiceSecretHeader)
		want := sha256.Sum256([]byte(configured))
		got := sha256.Sum256([]byte(presented))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			http.Error(w, "invalid service secret", http.StatusUnauthorized)
			return
		}
		var req auth.ServiceTokenRequest
		if err := json.NewDecoder(io.LimitReader(r.Body, maxMintBodyBytes)).Decode(&req); err != nil {
			http.Error(w, "invalid request body", http.StatusBadRequest)
			return
		}
		if req.Subject == "" || len(req.Authorities) == 0 {
			http.Error(w, "subject and authorities are required", http.StatusBadRequest)
			return
		}
		// An area-bound caller's name is never a subject this endpoint mints. Such an area obtains
		// its tokens only from the area-bound endpoint, under the ceiling it enforces; a token under
		// its name minted here would carry whatever the secret holder asked for, "*" included, and
		// be indistinguishable downstream from one the area obtained. Nothing mints that subject
		// through the shared secret, so refusing it costs no caller anything. Compared without
		// case, so a respelling cannot pass for a different subject here and the same one to a
		// reader that folds case.
		if spellsAreaBoundCaller(req.Subject) {
			http.Error(w, "subject "+req.Subject+" is an area-bound caller and mints only through the area-bound endpoint", http.StatusForbidden)
			return
		}
		// Nor does it mint for a bound service caller, or grant what is reserved to one under any
		// other name. The admin plane answers identitySessionStanding to the fleet manager's token,
		// and command-delivery lets the dispatch reconciler's token end another process's send, so
		// one minted from the secret every peer service holds would let any of them do either.
		if spellsOneOf(req.Subject, auth.BoundServiceCallerNames()) {
			http.Error(w, "subject "+req.Subject+" is not minted through the shared secret", http.StatusForbidden)
			return
		}
		for _, a := range req.Authorities {
			// OTA eligibility is staged in the ceiling, but device-management has
			// no bound credential yet. Deny it for every subject, even in observe mode.
			if strings.EqualFold(a, string(auth.OTAEligibilityRead)) || spellsOneOf(a, boundServiceAuthorities()) {
				http.Error(w, "authority "+a+" is not minted through the shared secret", http.StatusForbidden)
				return
			}
		}
		// Reject unknown authorities up front so a typo (e.g. "device:raed") fails
		// fast here rather than opaquely at the callee's gate. AuthorityAll ("*")
		// passes this shape check and is judged by the ceiling below.
		for _, a := range req.Authorities {
			if !auth.ValidServiceAuthority(a) {
				http.Error(w, "unknown authority: "+a, http.StatusBadRequest)
				return
			}
		}
		// Observe computes the verdict even when no observer is installed.
		result := ceiling.Observe(req.Subject, req.Authorities)
		if err := mode.check(result); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			}{Code: serviceTokenCeilingViolationCode, Message: err.Error()})
			return
		}
		tok, err := issue(req.Subject, req.Authorities)
		if err != nil {
			http.Error(w, "failed to mint service token", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: tok.Token, ExpiresAt: tok.ExpiresAt.Unix()})
	}), maxMintBodyBytes)
}

// spellsAreaBoundCaller reports whether subject names an area-bound caller in any letter case.
func spellsAreaBoundCaller(subject string) bool {
	return spellsOneOf(subject, auth.AreaBoundCallerNames())
}

func spellsOneOf(s string, names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool { return strings.EqualFold(s, name) })
}

// boundServiceAuthorities returns every authority in a bound service caller's ceiling. Each is
// reserved to such callers (core/auth's tests hold that), so no shared-secret caller loses one.
func boundServiceAuthorities() []string {
	var out []string
	for _, caller := range auth.BoundServiceCallerNames() {
		ceiling, _ := auth.ServiceCeiling(caller)
		for _, a := range ceiling {
			out = append(out, string(a))
		}
	}
	return out
}
