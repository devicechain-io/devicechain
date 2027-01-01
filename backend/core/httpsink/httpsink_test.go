// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package httpsink

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDefaultClientBlocksRedirects(t *testing.T) {
	if DefaultClient.CheckRedirect == nil {
		t.Fatal("expected a CheckRedirect that blocks redirects")
	}
	if err := DefaultClient.CheckRedirect(nil, nil); err != http.ErrUseLastResponse {
		t.Fatalf("CheckRedirect = %v, want ErrUseLastResponse", err)
	}
}

func TestIsReservedHeader(t *testing.T) {
	for _, name := range []string{"Authorization", "authorization", "X-DC-Tenant", "x-dc-service"} {
		if !IsReservedHeader(name) {
			t.Errorf("IsReservedHeader(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"X-Custom", "Content-Type", "X-Api-Key"} {
		if IsReservedHeader(name) {
			t.Errorf("IsReservedHeader(%q) = true, want false", name)
		}
	}
}

func TestAuthHeaderValue(t *testing.T) {
	// Bearer ⇒ Authorization: Bearer <secret>.
	if n, v := (Auth{Mode: AuthBearer}).headerValue("s3cr3t"); n != "Authorization" || v != "Bearer s3cr3t" {
		t.Fatalf("bearer = (%q,%q), want (Authorization, Bearer s3cr3t)", n, v)
	}
	// Custom header, empty scheme ⇒ raw token.
	if n, v := (Auth{Mode: AuthHeader, Header: "X-API-Key"}).headerValue("raw"); n != "X-API-Key" || v != "raw" {
		t.Fatalf("custom = (%q,%q), want (X-API-Key, raw)", n, v)
	}
	// A custom scheme on Authorization.
	if n, v := (Auth{Mode: AuthHeader, Header: "Authorization", Scheme: "Token"}).headerValue("t"); n != "Authorization" || v != "Token t" {
		t.Fatalf("scheme = (%q,%q), want (Authorization, Token t)", n, v)
	}
}

func TestValidateURL(t *testing.T) {
	for _, ok := range []string{"http://x/y", "https://x.example/z"} {
		if _, err := ValidateURL(ok); err != nil {
			t.Errorf("ValidateURL(%q) errored: %v", ok, err)
		}
	}
	for _, bad := range []string{"ftp://x", "file:///etc/passwd", "not a url", "", "https://", "https://user:pass@host/x", "http://bob@host/x"} {
		if _, err := ValidateURL(bad); err == nil {
			t.Errorf("ValidateURL(%q) = nil, want error", bad)
		}
	}
}

func TestValidateHeader(t *testing.T) {
	ok := []struct{ name, value string }{
		{"X-Custom", "ok"},
		{"X-Api-Key", "abc-123"},
		{"Content-Type", "application/json"},
		{"X-Tab", "a\tb"}, // HTAB is allowed in a value
	}
	for _, h := range ok {
		if err := ValidateHeader(h.name, h.value); err != nil {
			t.Errorf("ValidateHeader(%q,%q) errored: %v", h.name, h.value, err)
		}
	}
	bad := []struct{ name, value string }{
		{"", "v"},               // empty name
		{"bad name", "v"},       // space in name
		{"X-Bad\n", "v"},        // newline in name
		{"X-CRLF", "a\r\nEvil"}, // CRLF injection in value
		{"X-Nul", "a\x00b"},     // NUL in value
	}
	for _, h := range bad {
		if err := ValidateHeader(h.name, h.value); err == nil {
			t.Errorf("ValidateHeader(%q,%q) = nil, want error", h.name, h.value)
		}
	}
}

func TestValidateHeaders(t *testing.T) {
	for name, ok := range map[string]map[string]string{
		"nil":       nil,
		"empty":     {},
		"custom":    {"X-Custom": "ok"},
		"two":       {"X-A": "1", "X-B": "2"},
		"tab":       {"X-Tab": "a\tb"},
		"empty val": {"X-Ok": ""},
	} {
		if err := ValidateHeaders(ok); err != nil {
			t.Errorf("%s: unexpected error %v", name, err)
		}
	}
	for name, c := range map[string]struct {
		in   map[string]string
		want string
	}{
		"empty name":    {map[string]string{"": "v"}, "empty"},
		"bad name char": {map[string]string{"bad name": "v"}, `"bad name"`},
		"CR in value":   {map[string]string{"X-A": "a\rb"}, `"X-A"`},
		"LF in value":   {map[string]string{"X-A": "a\nb"}, `"X-A"`},
		"NUL in value":  {map[string]string{"X-A": "a\x00b"}, `"X-A"`},
		"Authorization": {map[string]string{"authorization": "x"}, `"authorization"`},
		"X-DC-*":        {map[string]string{"X-DC-Tenant": "v"}, `"X-DC-Tenant"`},
		"canonical dup": {map[string]string{"x-custom": "1", "X-Custom": "2"}, "canonicalizes to"},
	} {
		err := ValidateHeaders(c.in)
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %q does not mention %s", name, err, c.want)
		}
	}
}

func TestSendPostsWithAuthAndIdempotencyKey(t *testing.T) {
	var gotAuth, gotCT, gotKey, gotCustom string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotCT = r.Header.Get("Content-Type")
		gotKey = r.Header.Get("X-DC-Idempotency-Key")
		gotCustom = r.Header.Get("X-Custom")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	err := Send(context.Background(), srv.Client(), Request{
		URL:            srv.URL,
		Headers:        map[string]string{"X-Custom": "ok"},
		Body:           []byte(`{"a":1}`),
		Secret:         "s3cr3t",
		Auth:           Auth{Mode: AuthBearer},
		IdempotencyKey: "idem-1",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotAuth != "Bearer s3cr3t" {
		t.Errorf("auth = %q", gotAuth)
	}
	if gotCT != "application/json" {
		t.Errorf("content-type = %q", gotCT)
	}
	if gotKey != "idem-1" {
		t.Errorf("idempotency key = %q", gotKey)
	}
	if gotCustom != "ok" {
		t.Errorf("custom header = %q", gotCustom)
	}
	if string(gotBody) != `{"a":1}` {
		t.Errorf("body = %q", gotBody)
	}
}

func TestSendDropsReservedHeaders(t *testing.T) {
	var gotAuth, gotTenant string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get("X-DC-Tenant")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	// A caller-supplied Authorization / X-DC-* must never reach the wire; the secret
	// still populates Authorization.
	err := Send(context.Background(), srv.Client(), Request{
		URL:     srv.URL,
		Headers: map[string]string{"Authorization": "Bearer forged", "X-DC-Tenant": "victim"},
		Secret:  "real",
		Auth:    Auth{Mode: AuthBearer},
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotAuth != "Bearer real" {
		t.Errorf("Authorization = %q, want the secret (forged config dropped)", gotAuth)
	}
	if gotTenant != "" {
		t.Errorf("X-DC-Tenant should be dropped, got %q", gotTenant)
	}
}

func TestSendSuppressesBodyOnSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "leaked-secret-echo", http.StatusInternalServerError)
	}))
	defer srv.Close()

	// With a secret, the response body is never surfaced (it could reflect the auth header).
	err := Send(context.Background(), srv.Client(), Request{URL: srv.URL, Secret: "s", Auth: Auth{Mode: AuthBearer}})
	if err == nil {
		t.Fatal("expected an error on 500")
	}
	if strings.Contains(err.Error(), "leaked-secret-echo") {
		t.Fatalf("error leaked the response body: %v", err)
	}

	// A credential in the URL or the body (AuthNone, no Secret) suppresses it too when the
	// caller says so: the endpoint can echo the path or the routing key back.
	err = Send(context.Background(), srv.Client(), Request{URL: srv.URL, Auth: Auth{Mode: AuthNone}, SuppressBody: true})
	if err == nil || strings.Contains(err.Error(), "leaked-secret-echo") || !strings.Contains(err.Error(), "500") {
		t.Fatalf("SuppressBody must keep the body out and the status in: %v", err)
	}

	// Without a secret, the body snippet is included for diagnostics.
	err = Send(context.Background(), srv.Client(), Request{URL: srv.URL, Auth: Auth{Mode: AuthNone}})
	if err == nil || !strings.Contains(err.Error(), "leaked-secret-echo") {
		t.Fatalf("non-secret error should include the body snippet: %v", err)
	}
}

func TestSendRejectsNonHTTPURL(t *testing.T) {
	if err := Send(context.Background(), nil, Request{URL: "file:///etc/passwd", Auth: Auth{Mode: AuthNone}}); err == nil {
		t.Fatal("expected a scheme-validation error")
	}
}

// A caller-supplied client that does NOT set a no-redirect policy must still not
// follow a 3xx onto another target — Send forces the policy on.
func TestSendForcesNoRedirectOnCallerClient(t *testing.T) {
	var internalHit bool
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		internalHit = true
		w.WriteHeader(http.StatusOK)
	}))
	defer internal.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL, http.StatusFound)
	}))
	defer redirector.Close()

	// A plain client follows redirects by default; Send must override that.
	err := Send(context.Background(), &http.Client{}, Request{URL: redirector.URL, Auth: Auth{Mode: AuthNone}})
	if err == nil {
		t.Fatal("expected the 302 to surface as a non-2xx error, not be followed")
	}
	if !strings.Contains(err.Error(), "302") {
		t.Fatalf("error should report the 302, got %v", err)
	}
	if internalHit {
		t.Fatal("Send followed the redirect onto the internal target (SSRF guard defeated)")
	}
}

// A URL-embedded credential is rejected outright, and the rejection error never echoes the
// password (nor does the defense-in-depth redaction on the transport path).
func TestSendRejectsAndRedactsURLCredentials(t *testing.T) {
	err := Send(context.Background(), nil, Request{URL: "https://user:sup3rsecret@127.0.0.1:1/x", Auth: Auth{Mode: AuthNone}})
	if err == nil {
		t.Fatal("expected a userinfo URL to be rejected")
	}
	if strings.Contains(err.Error(), "sup3rsecret") {
		t.Fatalf("error leaked the URL password: %v", err)
	}
}

// A caller that must not repeat a request tells an answer from no answer by the error's type.
func TestSendReportsTheStatusOfARefusal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("short and stout"))
	}))
	req := Request{URL: srv.URL, Auth: Auth{Mode: AuthNone}}
	err := Send(context.Background(), srv.Client(), req)
	var status *StatusError
	if !errors.As(err, &status) || status.Code != http.StatusTeapot || err.Error() != "returned 418: short and stout" {
		t.Fatalf("got %v", err)
	}
	req.SuppressBody = true
	if err = Send(context.Background(), srv.Client(), req); err == nil || err.Error() != "returned 418" {
		t.Fatalf("got %v", err)
	}
	srv.Close()
	var none *StatusError
	if err = Send(context.Background(), srv.Client(), req); err == nil || errors.As(err, &none) {
		t.Fatalf("a transport error claims an answer: %v", err)
	}
}
