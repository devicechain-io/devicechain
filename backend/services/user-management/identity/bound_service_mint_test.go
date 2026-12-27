// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
)

const fleetManagerCredential = "fleet-manager-credential-0123456789abcdefghijkl" // ≥ MinAreaCredentialLen

// boundFixture is the mint as main.go wires it: every bound caller, the production ceiling table.
// mounted lists the callers with a credential; every other caller answers ErrAreaMintNotMounted, as
// readAreaMintCredential does for a directory nothing mounted.
func boundFixture(t *testing.T, mounted map[string]string) (*areaMintFixture, http.Handler) {
	t.Helper()
	f := newAreaMintFixture(t)
	f.check = auth.CheckServiceCeiling
	read := func(caller string) (string, error) {
		c, ok := mounted[caller]
		if !ok {
			return "", ErrAreaMintNotMounted
		}
		return c, nil
	}
	return f, AreaServiceTokenHandler(auth.BoundCallerNames(), read, f.issue, f.check, f.metrics)
}

// serve posts one bound-mint request to h.
func serve(h http.Handler, presented, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, auth.AreaServiceTokenPath, strings.NewReader(body))
	if presented != "" {
		req.Header.Set(auth.AreaCredentialHeader, presented)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// With its own credential mounted, the fleet manager is issued exactly its standing authority, under
// its own name, as a service token the admin plane's gate reads as the fleet manager. Nothing else is
// issued to it, and no other caller's credential obtains its authority.
func TestFleetManagerMintIssuesOnlyItsStandingGrant(t *testing.T) {
	f, h := boundFixture(t, map[string]string{"automation": automationCredential, auth.FleetManagerCaller: fleetManagerCredential})

	rec := serve(h, fleetManagerCredential, `{"authorities":["identity:session-standing"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp auth.ServiceTokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	claims, err := f.v.ValidateService(resp.Token)
	if err != nil {
		t.Fatalf("the minted token does not validate as a service token: %v", err)
	}
	if claims.Subject != auth.FleetManagerCaller || claims.Username != auth.FleetManagerCaller {
		t.Fatalf("subject = %q / %q, want %s", claims.Subject, claims.Username, auth.FleetManagerCaller)
	}
	if !slices.Equal(claims.Authorities, []string{string(auth.IdentitySessionStanding)}) {
		t.Fatalf("authorities = %v", claims.Authorities)
	}

	for _, tc := range []struct {
		name, credential, body string
		want                   int
	}{
		{"a tenant read", fleetManagerCredential, `{"authorities":["tenant:read"]}`, http.StatusForbidden},
		{"standing with more", fleetManagerCredential, `{"authorities":["identity:session-standing","device:read"]}`, http.StatusForbidden},
		{"another reserved authority", fleetManagerCredential, `{"authorities":["member:verify"]}`, http.StatusForbidden},
		{"the super-authority", fleetManagerCredential, `{"authorities":["*"]}`, http.StatusForbidden},
		{"a named subject", fleetManagerCredential, `{"subject":"fleet-manager","authorities":["identity:session-standing"]}`, http.StatusBadRequest},
		{"automation asks for standing", automationCredential, `{"authorities":["identity:session-standing"]}`, http.StatusForbidden},
		{"a wrong credential", fleetManagerCredential + "x", `{"authorities":["identity:session-standing"]}`, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if rec := serve(h, tc.credential, tc.body); rec.Code != tc.want {
				t.Fatalf("code=%d body=%s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
	if !slices.Equal(f.issued, []string{auth.FleetManagerCaller}) {
		t.Fatalf("issued = %v, want only the first request", f.issued)
	}
	if got := f.count(auth.FleetManagerCaller, AreaMintIssued); got != 1 {
		t.Fatalf("fleet-manager issued = %v, want 1", got)
	}
	if got := f.count(auth.FleetManagerCaller, AreaMintOverCeiling); got != 3 {
		t.Fatalf("fleet-manager over_ceiling = %v, want 3", got)
	}
	if got := f.count(auth.FleetManagerCaller, AreaMintWildcard); got != 1 {
		t.Fatalf("fleet-manager wildcard = %v, want 1", got)
	}
	if got := f.count("automation", AreaMintOverCeiling); got != 1 {
		t.Fatalf("automation over_ceiling = %v, want 1", got)
	}
}

// A data-plane user-management mounts no credential for the fleet manager. Whatever is presented, it
// is never issued the fleet manager's subject or authority: with automation's credential mounted, and
// with nothing mounted at all.
func TestFleetManagerMintIsRefusedWhenItsCredentialIsNotMounted(t *testing.T) {
	for name, mounted := range map[string]map[string]string{
		"automation mounted": {"automation": automationCredential},
		"nothing mounted":    {},
	} {
		t.Run(name, func(t *testing.T) {
			f, h := boundFixture(t, mounted)
			for _, presented := range []string{fleetManagerCredential, "", automationCredential + "x"} {
				rec := serve(h, presented, `{"authorities":["identity:session-standing"]}`)
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("presented %d chars: code=%d body=%s, want 401", len(presented), rec.Code, rec.Body.String())
				}
			}
			if len(f.issued) != 0 {
				t.Fatalf("issued %v with no fleet-manager credential mounted", f.issued)
			}
			if got := f.count(auth.FleetManagerCaller, AreaMintIssued); got != 0 {
				t.Fatalf("fleet-manager issued = %v", got)
			}
		})
	}
}

// The control for the test above: the same request, with the fleet manager's credential mounted, is
// issued. Without it, a handler that refused the fleet manager everything would pass as well.
func TestFleetManagerMintRefusalIsTheMountNotTheCaller(t *testing.T) {
	f, h := boundFixture(t, map[string]string{auth.FleetManagerCaller: fleetManagerCredential})
	if rec := serve(h, fleetManagerCredential, `{"authorities":["identity:session-standing"]}`); rec.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
	}
	if !slices.Equal(f.issued, []string{auth.FleetManagerCaller}) {
		t.Fatalf("issued = %v", f.issued)
	}
}

// The board-report caller is issued report:token for its own credential and nothing else, and with
// that credential not mounted, as on every install today, nobody is.
func TestBoardReportMintNeedsItsOwnCredential(t *testing.T) {
	const credential = "board-report-mint-0123456789abcdefghijklmnopq"
	const ask = `{"authorities":["report:token"]}`
	f, h := boundFixture(t, map[string]string{"automation": automationCredential, auth.BoardReportCaller: credential})
	for name, tc := range map[string]struct {
		credential, body string
		want             int
	}{
		"its own grant":        {credential, ask, http.StatusOK},
		"another authority":    {credential, `{"authorities":["report:token","tenant:read"]}`, http.StatusForbidden},
		"the super-authority":  {credential, `{"authorities":["*"]}`, http.StatusForbidden},
		"another's credential": {automationCredential, ask, http.StatusForbidden},
	} {
		if rec := serve(h, tc.credential, tc.body); rec.Code != tc.want {
			t.Errorf("%s: code=%d body=%s, want %d", name, rec.Code, rec.Body.String(), tc.want)
		}
	}
	if !slices.Equal(f.issued, []string{auth.BoardReportCaller}) {
		t.Fatalf("issued = %v", f.issued)
	}

	f, h = boundFixture(t, map[string]string{"automation": automationCredential})
	if rec := serve(h, credential, ask); rec.Code != http.StatusUnauthorized || len(f.issued) != 0 {
		t.Fatalf("not mounted: code=%d issued=%v", rec.Code, f.issued)
	}
}
