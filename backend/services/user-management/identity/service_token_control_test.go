// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/prometheus/client_golang/prometheus"
)

// Observe mode preserves the minted claims even if the ceiling would refuse the request
// in enforce mode. Follow the issued token through verification to its command origin class.
func TestObserveModeTokenOutsideTheCeilingStillDerivesSchedule(t *testing.T) {
	key, err := auth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	iss := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	v := auth.NewValidator(&key.PublicKey)
	issue := func(subject string, a []string) (auth.IssuedToken, error) {
		return iss.IssueService(subject, a, "jti-control")
	}
	obs := NewServiceCeilingObserver(prometheus.NewRegistry(), "usermanagement")
	h := ServiceTokenHandler(func() string { return "s3cret" }, issue, obs, ServiceTokenCeilingObserve)

	mint := func(subject string, authorities ...string) *auth.Claims {
		t.Helper()
		b, err := json.Marshal(auth.ServiceTokenRequest{Subject: subject, Authorities: authorities})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, auth.ServiceTokenPath, bytes.NewReader(b))
		req.Header.Set(auth.ServiceSecretHeader, "s3cret")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("observe mint %s %v: code %d, body %s",
				subject, authorities, rec.Code, rec.Body.String())
		}
		var resp auth.ServiceTokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		claims, err := v.ValidateService(resp.Token)
		if err != nil {
			t.Fatalf("mint %s %v: the token did not verify as a service token: %v", subject, authorities, err)
		}
		return claims
	}

	// The precondition, read from the same table the control pin reads: event-management is a
	// known caller whose ceiling does not hold command:write.
	ceiling, ok := auth.ServiceCeiling("event-management")
	if !ok {
		t.Fatal("event-management is not in the service-token ceiling; pick another known caller")
	}
	for _, a := range ceiling {
		if a == auth.CommandWrite || a == auth.AuthorityAll {
			t.Fatalf("event-management's ceiling now holds %s; pick a caller it does not grant", a)
		}
	}

	before := counterValue(t, obs.Counter("event-management", auth.CeilingOver))
	claims := mint("event-management", string(auth.CommandWrite))
	if got := counterValue(t, obs.Counter("event-management", auth.CeilingOver)); got != before+1 {
		t.Fatalf("over_ceiling{event-management} went %v -> %v; the mint was not judged over the ceiling", before, got)
	}
	if claims.TokenType != auth.TokenTypeService || claims.Subject != "event-management" || !claims.HasAuthority(auth.CommandWrite) {
		t.Fatalf("unexpected claims: %+v", claims)
	}
	if got := control.FromClaims(claims, true); got != control.ClassSchedule {
		t.Fatalf("FromClaims(over-ceiling event-management token, cause) = %s, want %s",
			got, control.ClassSchedule)
	}
	if got := control.FromClaims(claims, false); got != control.ClassOptimization {
		t.Fatalf("FromClaims(over-ceiling event-management token, no cause) = %s, want %s", got, control.ClassOptimization)
	}

	// The within-ceiling caller derives the same class.
	ep := mint("event-processing", string(auth.CommandWrite))
	if got := control.FromClaims(ep, true); got != control.ClassSchedule {
		t.Fatalf("FromClaims(event-processing token, cause) = %s, want %s", got, control.ClassSchedule)
	}
}
