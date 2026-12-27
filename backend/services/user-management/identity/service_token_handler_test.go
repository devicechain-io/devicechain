// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestServiceMintRefusesDelegatedAlarmAckGrantsInObserveMode(t *testing.T) {
	const secret = "shared-service-secret"
	h := ServiceTokenHandler(func() string { return secret }, func(string, []string) (auth.IssuedToken, error) {
		t.Error("the service mint signed a console-only grant")
		return auth.IssuedToken{}, nil
	}, nil, ServiceTokenCeilingObserve)
	for _, grant := range []auth.Authority{auth.AlarmDelegatedAckPropose, auth.AlarmDelegatedAckReview} {
		body, err := json.Marshal(auth.ServiceTokenRequest{Subject: "device-management", Authorities: []string{string(grant)}})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, auth.ServiceTokenPath, bytes.NewReader(body))
		req.Header.Set(auth.ServiceSecretHeader, secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	}
}

func TestServiceTokenHandlerEnforcesCeilingBeforeSigning(t *testing.T) {
	const secret = "shared-service-secret"
	cases := []struct {
		subject     string
		authority   auth.Authority
		caller      string
		verdict     auth.ServiceCeilingVerdict
		wantStatus  int
		wantSigning int
	}{
		{"event-management", auth.CommandWrite, "event-management", auth.CeilingOver, http.StatusForbidden, 0},
		{"event-management", auth.UsageRead, "event-management", auth.CeilingWithin, http.StatusOK, 1},
		{"event-processing", auth.UsageRead, "event-processing", auth.CeilingOver, http.StatusForbidden, 0},
		{"event-management", auth.AuthorityAll, "event-management", auth.CeilingWildcard, http.StatusForbidden, 0},
		{"unknown-service", auth.DeviceRead, auth.UnknownCallerLabel, auth.CeilingUnknownCaller, http.StatusForbidden, 0},
		{"event-processing", auth.CommandWrite, "event-processing", auth.CeilingWithin, http.StatusOK, 1},
		{"dashboard-management", auth.MemberVerify, "dashboard-management", auth.CeilingWithin, http.StatusOK, 1},
		{"device-management", auth.MemberVerify, "device-management", auth.CeilingOver, http.StatusForbidden, 0},
		{"dashboard-management", auth.MemberRead, "dashboard-management", auth.CeilingOver, http.StatusForbidden, 0},
	}

	observers := map[string]*ServiceCeilingObserver{
		"with recorder":    NewServiceCeilingObserver(prometheus.NewRegistry(), "usermanagement"),
		"without recorder": nil,
	}
	for name, observer := range observers {
		t.Run(name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.subject+"/"+string(tc.authority), func(t *testing.T) {
					signed := 0
					issue := func(subject string, authorities []string) (auth.IssuedToken, error) {
						signed++
						if subject != tc.subject || len(authorities) != 1 || authorities[0] != string(tc.authority) {
							t.Fatalf("signer got %q %v, want %q [%s]", subject, authorities, tc.subject, tc.authority)
						}
						return auth.IssuedToken{Token: "signed", ExpiresAt: time.Now().Add(time.Minute)}, nil
					}
					h := ServiceTokenHandler(func() string { return secret }, issue, observer, ServiceTokenCeilingEnforce)
					var body bytes.Buffer
					if err := json.NewEncoder(&body).Encode(auth.ServiceTokenRequest{
						Subject: tc.subject, Authorities: []string{string(tc.authority)},
					}); err != nil {
						t.Fatal(err)
					}
					req := httptest.NewRequest(http.MethodPost, auth.ServiceTokenPath, &body)
					req.Header.Set(auth.ServiceSecretHeader, secret)
					rec := httptest.NewRecorder()
					h.ServeHTTP(rec, req)
					if rec.Code != tc.wantStatus || signed != tc.wantSigning {
						t.Fatalf("status %d, signer calls %d, body %s, want status %d and signer calls %d",
							rec.Code, signed, rec.Body.String(), tc.wantStatus, tc.wantSigning)
					}
					if tc.wantStatus == http.StatusForbidden {
						var refusal struct {
							Code string `json:"code"`
						}
						if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil || refusal.Code != "SERVICE_TOKEN_CEILING_VIOLATION" {
							t.Fatalf("unexpected refusal body %s: %v", rec.Body.String(), err)
						}
					}
					if observer != nil {
						if got := counterValue(t, observer.Counter(tc.caller, tc.verdict)); got != 1 {
							t.Fatalf("%s{%s} count = %v, want 1", tc.verdict, tc.caller, got)
						}
					}
				})
			}
		})
	}
}

// The mint endpoint is the trust root of the sync-call primitive, so every branch
// is covered: happy path (and the minted token actually validates), method guard,
// fail-closed on an unconfigured secret, wrong secret, missing subject/authorities,
// and an unknown authority.
func TestServiceTokenHandler(t *testing.T) {
	key, err := auth.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	iss := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	v := auth.NewValidator(&key.PublicKey)
	issue := func(subject string, authorities []string) (auth.IssuedToken, error) {
		return iss.IssueService(subject, authorities, "jti-test")
	}
	const secret = "shared-service-secret"
	withSecret := func() string { return secret }
	noSecret := func() string { return "" }

	do := func(method, presented string, body any, secretFn func() string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, auth.ServiceTokenPath, &buf)
		if presented != "" {
			req.Header.Set(auth.ServiceSecretHeader, presented)
		}
		rec := httptest.NewRecorder()
		ServiceTokenHandler(secretFn, issue, nil, ServiceTokenCeilingEnforce).ServeHTTP(rec, req)
		return rec
	}

	okReq := auth.ServiceTokenRequest{Subject: "command-delivery", Authorities: []string{string(auth.DeviceRead)}}

	t.Run("happy path mints a validatable token", func(t *testing.T) {
		rec := do(http.MethodPost, secret, okReq, withSecret)
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
		}
		var resp auth.ServiceTokenResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		claims, err := v.ValidateService(resp.Token)
		if err != nil {
			t.Fatalf("minted token did not validate as a service token: %v", err)
		}
		if claims.Username != "command-delivery" || !claims.HasAuthority(auth.DeviceRead) || claims.Tenant != "" {
			t.Fatalf("unexpected claims: %+v", claims)
		}
	})

	cases := map[string]struct {
		method    string
		presented string
		body      any
		secretFn  func() string
		want      int
	}{
		"non-POST rejected":          {http.MethodGet, "", nil, noSecret, http.StatusMethodNotAllowed},
		"unconfigured secret 503":    {http.MethodPost, "", nil, noSecret, http.StatusServiceUnavailable},
		"wrong secret 401":           {http.MethodPost, "nope", nil, withSecret, http.StatusUnauthorized},
		"empty presented secret 401": {http.MethodPost, "", okReq, withSecret, http.StatusUnauthorized},
		"invalid body 400":           {http.MethodPost, secret, nil, withSecret, http.StatusBadRequest},
		"missing subject 400":        {http.MethodPost, secret, auth.ServiceTokenRequest{Authorities: []string{string(auth.DeviceRead)}}, withSecret, http.StatusBadRequest},
		"missing authorities 400":    {http.MethodPost, secret, auth.ServiceTokenRequest{Subject: "x"}, withSecret, http.StatusBadRequest},
		"unknown authority 400":      {http.MethodPost, secret, auth.ServiceTokenRequest{Subject: "x", Authorities: []string{"device:raed"}}, withSecret, http.StatusBadRequest},
		"area-bound subject 403":     {http.MethodPost, secret, auth.ServiceTokenRequest{Subject: "automation", Authorities: []string{"device:raed"}}, withSecret, http.StatusForbidden},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if rec := do(tc.method, tc.presented, tc.body, tc.secretFn); rec.Code != tc.want {
				t.Fatalf("code=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

// The shared secret never mints under an area-bound caller's name, in any letter case and whatever
// it asks for; the refusal happens before anything is issued. A different subject still mints "*".
func TestServiceTokenHandlerRefusesAreaBoundSubjects(t *testing.T) {
	const secret = "shared-service-secret"
	issued := 0
	issue := func(subject string, authorities []string) (auth.IssuedToken, error) {
		issued++
		return auth.IssuedToken{Token: "t", ExpiresAt: time.Now().Add(time.Minute)}, nil
	}
	h := ServiceTokenHandler(func() string { return secret }, issue, nil, ServiceTokenCeilingObserve)
	do := func(subject string, authorities ...string) int {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(auth.ServiceTokenRequest{Subject: subject, Authorities: authorities})
		req := httptest.NewRequest(http.MethodPost, auth.ServiceTokenPath, &buf)
		req.Header.Set(auth.ServiceSecretHeader, secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	for _, area := range auth.AreaBoundCallerNames() {
		for _, subject := range []string{area, strings.ToUpper(area), strings.ToUpper(area[:1]) + area[1:]} {
			for _, authorities := range [][]string{{string(auth.AuthorityAll)}, {string(auth.DeviceRead)}} {
				if code := do(subject, authorities...); code != http.StatusForbidden {
					t.Errorf("subject %q with %v: code %d, want %d", subject, authorities, code, http.StatusForbidden)
				}
			}
		}
	}
	if issued != 0 {
		t.Fatalf("%d tokens were issued under an area-bound subject", issued)
	}
	if code := do("command-delivery", string(auth.AuthorityAll)); code != http.StatusOK || issued != 1 {
		t.Fatalf("the control failed: a shared-secret subject got code %d (issued %d)", code, issued)
	}
}

// The shared secret never mints a bound service caller's token: not under its name in any letter case,
// whatever it asks for, and not its authority under any subject, in either ceiling mode. A peer
// service holding the secret could otherwise ask the admin plane about provider sign-ins, or end
// another process's dispatch attempt.
func TestServiceTokenHandlerRefusesBoundServiceCallers(t *testing.T) {
	const secret = "shared-service-secret"
	for _, mode := range []ServiceTokenCeilingMode{ServiceTokenCeilingObserve, ServiceTokenCeilingEnforce} {
		issued := 0
		issue := func(subject string, authorities []string) (auth.IssuedToken, error) {
			issued++
			return auth.IssuedToken{Token: "t", ExpiresAt: time.Now().Add(time.Minute)}, nil
		}
		h := ServiceTokenHandler(func() string { return secret }, issue, nil, mode)
		do := func(subject string, authorities ...string) int {
			var buf bytes.Buffer
			_ = json.NewEncoder(&buf).Encode(auth.ServiceTokenRequest{Subject: subject, Authorities: authorities})
			req := httptest.NewRequest(http.MethodPost, auth.ServiceTokenPath, &buf)
			req.Header.Set(auth.ServiceSecretHeader, secret)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code
		}
		standing := string(auth.IdentitySessionStanding)
		for _, tc := range []struct {
			subject     string
			authorities []string
		}{
			{auth.FleetManagerCaller, []string{standing}},
			{strings.ToUpper(auth.FleetManagerCaller), []string{standing}},
			{"Fleet-Manager", []string{string(auth.DeviceRead)}},
			{auth.FleetManagerCaller, []string{string(auth.AuthorityAll)}},
			{"command-delivery", []string{standing}},
			{"device-management", []string{string(auth.OTAEligibilityRead)}},
			{"command-delivery", []string{string(auth.DeviceRead), string(auth.OTAEligibilityRead)}},
			{strings.ToUpper(auth.FleetOTACaller), []string{string(auth.AuthorityAll)}},
			{"device-management", []string{strings.ToUpper(string(auth.OTAFleetHandoff))}},
			{auth.DispatchReconcilerCaller, []string{string(auth.CommandReconcile)}},
			{"Dispatch-Reconciler", []string{string(auth.CommandClaim)}},
			{"lwm2m-ingest", []string{string(auth.CommandReconcile)}},
			{"lwm2m-ingest", []string{string(auth.CommandClaim), "Command:Reconcile"}},
			{"command-delivery", []string{string(auth.DeviceRead), strings.ToUpper(standing)}},
			{auth.BoardReportCaller, []string{string(auth.ReportToken)}},
			{"Board-Report", []string{string(auth.TenantRead)}},
			{"notification-management", []string{string(auth.ReportToken)}},
			{"notification-management", []string{string(auth.TenantRead), "Report:Token"}},
		} {
			if code := do(tc.subject, tc.authorities...); code != http.StatusForbidden {
				t.Errorf("mode %v, subject %q with %v: code %d, want %d", mode, tc.subject, tc.authorities, code, http.StatusForbidden)
			}
		}
		if issued != 0 {
			t.Errorf("mode %v: %d bound service tokens were issued", mode, issued)
		}
		before := issued
		if code := do("command-delivery", string(auth.DeviceRead)); code != http.StatusOK || issued != before+1 {
			t.Fatalf("mode %v: the control failed: code %d (issued %d)", mode, code, issued)
		}
		// Notification-management hosts the board-report caller and keeps its own two grants.
		if code := do("notification-management", string(auth.TenantRead), string(auth.AlarmRead)); code != http.StatusOK || issued != before+2 {
			t.Fatalf("mode %v: notification-management's own token: code %d (issued %d)", mode, code, issued)
		}
	}
}
