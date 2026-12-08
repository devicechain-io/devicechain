// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharelink

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
)

type echoInput struct {
	Value string `json:"value"`
}

func peerFixture(t *testing.T) (*auth.Issuer, http.Handler, *[]string) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issuer := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	validator := auth.NewValidator(&key.PublicKey)
	var tenants []string
	handler := Peer(validator.ValidateService, auth.ShareLinkRead, "query Echo($input: EchoInput!) { echo(input: $input) }", "echo",
		func(in echoInput) bool { return in.Value != "" },
		func(ctx context.Context, in echoInput) (string, error) {
			tenant, _ := core.TenantFromContext(ctx)
			tenants = append(tenants, tenant)
			return in.Value, nil
		})
	return issuer, handler, &tenants
}

func peerCall(t *testing.T, handler http.Handler, token, tenant, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, EligibilityPath, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if tenant != "" {
		r.Header.Set(auth.ServiceTenantHeader, tenant)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

const echoBody = `{"query":"query Echo($input: EchoInput!) { echo(input: $input) }","variables":{"input":{"value":"x"}}}`

func TestPeerAnswersOnlyDashboardManagementWithShareLinkRead(t *testing.T) {
	issuer, handler, tenants := peerFixture(t)
	mint := func(subject string, authorities ...string) string {
		token, err := issuer.IssueService(subject, authorities, "jti")
		if err != nil {
			t.Fatal(err)
		}
		return token.Token
	}
	access, err := issuer.IssueTenantAccess("tenant-a", "admin@example.com", nil, []string{"*", string(auth.ShareLinkRead)}, false, "jti")
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]struct {
		token, tenant string
		status        int
	}{
		"no credential":            {"", "tenant-a", http.StatusUnauthorized},
		"tenant access token":      {access.Token, "tenant-a", http.StatusUnauthorized},
		"another service":          {mint("event-processing", string(auth.ShareLinkRead)), "tenant-a", http.StatusForbidden},
		"no share-link:read":       {mint(Subject, string(auth.DeviceRead), string(auth.MemberVerify)), "tenant-a", http.StatusForbidden},
		"wildcard is not the name": {mint(Subject, string(auth.AuthorityAll)), "tenant-a", http.StatusForbidden},
		"no tenant":                {mint(Subject, string(auth.ShareLinkRead)), "", http.StatusForbidden},
		"malformed tenant":         {mint(Subject, string(auth.ShareLinkRead)), "a b", http.StatusForbidden},
	}
	for name, c := range refused {
		if w := peerCall(t, handler, c.token, c.tenant, echoBody); w.Code != c.status {
			t.Errorf("%s: status %d, want %d", name, w.Code, c.status)
		}
	}
	if len(*tenants) != 0 {
		t.Fatalf("a refused caller reached the read: %v", *tenants)
	}
	w := peerCall(t, handler, mint(Subject, string(auth.ShareLinkRead)), "tenant-a", echoBody)
	if w.Code != http.StatusOK {
		t.Fatalf("admitted caller: status %d", w.Code)
	}
	var out struct {
		Data struct {
			Echo string `json:"echo"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Data.Echo != "x" {
		t.Fatalf("answer %q: %v", w.Body.String(), err)
	}
	if len(*tenants) != 1 || (*tenants)[0] != "tenant-a" {
		t.Fatalf("the read ran under %v, want the header's tenant", *tenants)
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control %q", got)
	}
}

func TestPeerRunsOnlyItsOwnDocumentWithKnownFields(t *testing.T) {
	issuer, handler, tenants := peerFixture(t)
	token, err := issuer.IssueService(Subject, []string{string(auth.ShareLinkRead)}, "jti")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"other document": `{"query":"{ echo }","variables":{"input":{"value":"x"}}}`,
		"unknown field":  `{"query":"query Echo($input: EchoInput!) { echo(input: $input) }","variables":{"input":{"value":"x","tenant":"b"}}}`,
		"invalid input":  `{"query":"query Echo($input: EchoInput!) { echo(input: $input) }","variables":{"input":{"value":""}}}`,
		"two values":     echoBody + echoBody,
	} {
		if w := peerCall(t, handler, token.Token, "tenant-a", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, w.Code)
		}
	}
	if len(*tenants) != 0 {
		t.Fatalf("a refused body reached the read: %v", *tenants)
	}
}

func TestReadableFromAddsTheFutureSkew(t *testing.T) {
	since := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if got := ReadableFrom(since, 5*time.Minute); !got.Equal(since.Add(5 * time.Minute)) {
		t.Fatalf("ReadableFrom = %s", got)
	}
	if got := ReadableFrom(since, -time.Minute); !got.Equal(since) {
		t.Fatalf("a negative skew moved the bound to %s", got)
	}
}

func TestInputsAreBounded(t *testing.T) {
	devices := make([]Ref, MaxManifestSeries+1)
	for i := range devices {
		devices[i] = Ref{ID: int64(i + 1), Token: "d" + strings.Repeat("x", i%5) + string(rune('a'+i%26))}
	}
	if (EligibilityInput{Customer: Ref{Token: "c"}, Devices: devices}).Valid() {
		t.Fatal("an eligibility question over the manifest bound passed")
	}
	if (EligibilityInput{Customer: Ref{Token: "c"}, Devices: []Ref{{Token: "d"}, {Token: "d"}}}).Valid() {
		t.Fatal("a duplicated device passed")
	}
	from := time.Now()
	series := make([]SeriesRead, MaxRequestSeries+1)
	for i := range series {
		series[i] = SeriesRead{DeviceToken: "d", Measurement: "m", ReadableFrom: from}
	}
	if (ReadingsInput{Series: series}).Valid() {
		t.Fatal("a read over the request bound passed")
	}
	if (ReadingsInput{Series: series[:1], Preset: "WEEK"}).Valid() {
		t.Fatal("an unknown preset passed")
	}
	if (ReadingsInput{Series: []SeriesRead{{DeviceToken: "d", Measurement: "m"}}}).Valid() {
		t.Fatal("a series without a lower time bound passed")
	}
	if !(ReadingsInput{Series: series[:1], Preset: Day}).Valid() {
		t.Fatal("a bounded read was refused")
	}
}
