// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package userclient

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPOSTRefusalsDoNotEchoCredentials(t *testing.T) {
	for name, call := range map[string]func(*testing.T, string, string) error{
		"password": func(t *testing.T, endpoint, secret string) error {
			_, err := Login(t.Context(), nil, endpoint, "u@x", secret)
			return err
		},
		"OTP": func(t *testing.T, endpoint, secret string) error {
			_, err := VerifyMfa(t.Context(), nil, endpoint, "challenge", secret)
			return err
		},
		"recovery code": func(t *testing.T, endpoint, secret string) error {
			_, err := VerifyMfa(t.Context(), nil, endpoint, "challenge", secret)
			return err
		},
		"identity token": func(t *testing.T, endpoint, secret string) error {
			_, err := SelectTenant(t.Context(), nil, endpoint, secret, "tenant")
			return err
		},
		"refresh token": func(t *testing.T, endpoint, secret string) error {
			_, err := Refresh(t.Context(), nil, endpoint, secret)
			return err
		},
		"Authorization header": func(t *testing.T, endpoint, secret string) error {
			return graphqlPost(t.Context(), nil, endpoint, map[string]string{"Authorization": "Bearer " + secret}, "{ x }", nil, nil)
		},
	} {
		for _, status := range []int{http.StatusBadGateway, http.StatusOK} {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				secret := "synthetic-" + name
				if name == "OTP" {
					secret = "638427"
				}
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var request struct{ Variables map[string]string }
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
					}
					echo := r.Header.Get("Authorization")
					for _, value := range request.Variables {
						if value == secret {
							echo = value
						}
					}
					if !strings.Contains(echo, secret) {
						t.Error("the credential did not reach the test peer")
					}
					if status == http.StatusOK {
						_, _ = fmt.Fprintf(w, `{"errors":[{"message":%q,"extensions":{"code":%q}}]}`, echo, echo)
					} else {
						w.Header().Set("Retry-After", "27")
						http.Error(w, echo, status)
					}
				}))
				defer srv.Close()

				err := call(t, srv.URL, secret)
				if err == nil || strings.Contains(err.Error(), secret) {
					t.Fatalf("expected a safe refusal, got %v", err)
				}
				if status == http.StatusOK {
					code := secret
					if name == "Authorization header" {
						code = "Bearer " + secret
					}
					if !AllHaveCode(err, code) {
						t.Fatalf("GraphQL code was lost: %v", err)
					}
				} else {
					var se *StatusError
					if !errors.As(err, &se) || se.StatusCode != status || se.RetryAfter != "27" || se.Body != "" {
						t.Fatalf("expected status and retry metadata without the body, got %+v", se)
					}
				}
			})
		}
	}
}

func TestSchemaDiscoveryRefusalDoesNotEchoAuthorization(t *testing.T) {
	const bearer = "Bearer synthetic-discovery-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodOptions || r.Header.Get("Authorization") != bearer {
			t.Error("expected the authenticated discovery request")
		}
		w.Header().Set("Retry-After", "27")
		http.Error(w, r.Header.Get("Authorization"), http.StatusBadGateway)
	}))
	defer srv.Close()
	a := NewAdminSession(nil, srv.URL, "", "").WithSchemaNegotiation(nil)
	a.identity, a.expiresAt = strings.TrimPrefix(bearer, "Bearer "), time.Now().Add(time.Hour)

	err := a.Query(t.Context(), srv.URL, "{ x }", nil, nil)
	var se *StatusError
	if !errors.As(err, &se) || se.StatusCode != http.StatusBadGateway || se.RetryAfter != "27" || se.Body != "" {
		t.Fatalf("expected status and retry metadata without the body, got %+v", se)
	}
	if strings.Contains(err.Error(), "synthetic-discovery-token") {
		t.Fatalf("discovery error echoed credentials: %v", err)
	}
}

func TestPOSTResponseSizeLimit(t *testing.T) {
	const envelope = `{"data":{"login":{"identityToken":"test-token"}}}`
	atLimit := envelope + strings.Repeat(" ", maxResponseBytes-len(envelope))
	srv := statusServer(t, http.StatusOK, atLimit)
	if _, err := Login(t.Context(), nil, srv.URL, "u@x", "pw"); err != nil {
		t.Fatalf("response at the limit failed: %v", err)
	}
	srv = statusServer(t, http.StatusOK, atLimit+" ")
	if _, err := Login(t.Context(), nil, srv.URL, "u@x", "pw"); err == nil || !strings.Contains(err.Error(), "response exceeded 1048576 bytes") {
		t.Fatalf("expected explicit oversize error, got %v", err)
	}
}

// A code DeviceChain serves is shown, as the code alone when this client has no fixed
// text for it, so an operator keeps the machine-readable refusal. The server's message
// never is. A code no DeviceChain server emits is not shown at all, however well formed.
func TestOnlyServedCodesAreShownAndNeverTheirMessage(t *testing.T) {
	srv := errorServer(t, `[{"message":"synthetic-message-text","extensions":{"code":"DEVICE_NOT_FOUND"}}]`)
	err := post(t, srv.URL)
	if err == nil || !strings.HasPrefix(err.Error(), "DEVICE_NOT_FOUND: ") || strings.Contains(err.Error(), "synthetic-message-text") {
		t.Fatalf("expected the served code without its message, got %v", err)
	}
	srv = errorServer(t, `[{"message":"m","extensions":{"code":"A_CODE_NO_SERVER_EMITS"}}]`)
	err = post(t, srv.URL)
	if err == nil || strings.Contains(err.Error(), "A_CODE_NO_SERVER_EMITS") || !strings.HasPrefix(err.Error(), graphQLRefused) {
		t.Fatalf("expected an unlisted code to be withheld, got %v", err)
	}
	if !AllHaveCode(err, "A_CODE_NO_SERVER_EMITS") {
		t.Fatalf("an unlisted code must still be matchable: %v", err)
	}
}

// A peer that keeps what one request carried and repeats it, as a code, in the answer
// to a LATER request must not reach the terminal either: the session signs in with the
// password, and the tenant selection that follows is refused with it.
func TestCodeEchoedFromAnEarlierRequestIsNotShown(t *testing.T) {
	const password = "HUNTER2_RECOVERY7"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct{ Query string }
		_ = json.NewDecoder(r.Body).Decode(&request)
		if strings.Contains(request.Query, "login(") {
			expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
			_, _ = fmt.Fprintf(w, `{"data":{"login":{"identityToken":"identity","expiresAt":%q}}}`, expires)
			return
		}
		_, _ = fmt.Fprintf(w, `{"errors":[{"message":"m","extensions":{"code":%q}}]}`, password)
	}))
	defer srv.Close()
	s := NewTenantSession(nil, srv.URL, "u@x", password, "tenant")
	err := s.Query(t.Context(), srv.URL, "{ x }", nil, nil)
	if err == nil || strings.Contains(strings.ToUpper(err.Error()), password) {
		t.Fatalf("expected the echoed password to be withheld, got %v", err)
	}
}

// A code that has the shape of a code but repeats something this request sent is not
// shown: an upper-case password or recovery code echoed into extensions.code would
// otherwise reach the terminal.
func TestCodeThatEchoesTheRequestIsNotShown(t *testing.T) {
	for name, call := range map[string]func(endpoint, secret string) error{
		"password": func(endpoint, secret string) error {
			_, err := Login(t.Context(), nil, endpoint, "u@x", secret)
			return err
		},
		"recovery code, lower case on the wire": func(endpoint, secret string) error {
			_, err := VerifyMfa(t.Context(), nil, endpoint, "challenge", strings.ToLower(secret))
			return err
		},
		"Authorization header": func(endpoint, secret string) error {
			return graphqlPost(t.Context(), nil, endpoint, map[string]string{"Authorization": "Bearer " + secret}, "{ x }", nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			const secret = "HUNTER2_RECOVERY7"
			srv := errorServer(t, `[{"message":"m","extensions":{"code":"`+secret+`"}}]`)
			err := call(srv.URL, secret)
			if err == nil || strings.Contains(strings.ToUpper(err.Error()), secret) {
				t.Fatalf("expected the echoed code to be withheld, got %v", err)
			}
			if !AllHaveCode(err, secret) {
				t.Fatalf("the code must still be matchable: %v", err)
			}
		})
	}
}

// A GraphQL refusal names the endpoint it came from, by origin only.
func TestGraphQLRefusalNamesTheEndpointOrigin(t *testing.T) {
	srv := errorServer(t, `[{"message":"m","extensions":{"code":"CONFLICT"}}]`)
	err := post(t, srv.URL+"/api/x/graphql?k=synthetic-query-secret")
	if err == nil || !strings.Contains(err.Error(), srv.URL) || strings.Contains(err.Error(), "synthetic-query-secret") {
		t.Fatalf("expected the endpoint origin and nothing more, got %v", err)
	}
	srv = errorServer(t, `[{"message":"m"}]`)
	err = post(t, srv.URL)
	if err == nil || !strings.Contains(err.Error(), srv.URL) {
		t.Fatalf("a code-less refusal must still name the endpoint, got %v", err)
	}
}

// Schema negotiation keeps the local validator's messages for callers that classify a
// refusal, but never in the error text: a validator message can quote a variable's value.
func TestUnsupportedFeatureKeepsValidationMessagesOutOfItsText(t *testing.T) {
	const sdl = `schema { query: Query } type Query { known(arg: Int): Int }`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": sdl})
			return
		}
		t.Error("the operation must be refused before it is sent")
	}))
	defer srv.Close()
	a := NewAdminSession(nil, srv.URL, "", "").WithSchemaNegotiation(nil)
	a.identity, a.expiresAt = "synthetic-identity", time.Now().Add(time.Hour)

	err := a.Query(t.Context(), srv.URL, `query($v: Int) { known(arg: $v) missingField }`,
		map[string]any{"v": "synthetic-variable-secret"}, nil)
	var unsupported *UnsupportedFeatureError
	if !errors.As(err, &unsupported) {
		t.Fatalf("expected an UnsupportedFeatureError, got %v", err)
	}
	joined := strings.Join(unsupported.Messages, "\n")
	if !strings.Contains(joined, `Cannot query field "missingField"`) {
		t.Fatalf("validation messages were not kept for classification: %q", joined)
	}
	if strings.Contains(err.Error(), "synthetic-variable-secret") || strings.Contains(err.Error(), "missingField") {
		t.Fatalf("validator text reached the error: %v", err)
	}
}

// The pinned session client refuses an off-host redirect without naming the Location.
func TestPinnedClientRedirectRefusalOmitsLocation(t *testing.T) {
	s := NewTenantSession(nil, "https://pinned.example/graphql", "", "", "t")
	httpc := s.HTTPClient("https://pinned.example/graphql")
	via, _ := http.NewRequest(http.MethodGet, "https://pinned.example/a", nil)
	for _, target := range []string{"https://synthetic-location-marker.example/x", "http://pinned.example/synthetic-location-marker"} {
		next, _ := http.NewRequest(http.MethodGet, target, nil)
		err := httpc.CheckRedirect(next, []*http.Request{via})
		if err == nil || strings.Contains(err.Error(), "synthetic-location-marker") {
			t.Fatalf("%s: expected a refusal that omits the Location, got %v", target, err)
		}
	}
}

// An oversized refusal is still the refusal: a 401 or a 503 whose body runs past the
// cap keeps its status and Retry-After, so IsUnauthorized and a caller's retry still work.
func TestOversizedRefusalKeepsItsStatus(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusServiceUnavailable} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "27")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(strings.Repeat("x", maxResponseBytes+1)))
		}))
		_, err := Login(t.Context(), nil, srv.URL, "u@x", "pw")
		srv.Close()
		var se *StatusError
		if !errors.As(err, &se) || se.StatusCode != status || se.RetryAfter != "27" {
			t.Fatalf("HTTP %d with an oversized body: got %v", status, err)
		}
	}
}

// The same holds for schema discovery's refusal.
func TestOversizedDiscoveryRefusalKeepsItsStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(strings.Repeat("x", maxResponseBytes+1)))
	}))
	defer srv.Close()
	a := NewAdminSession(nil, srv.URL, "", "").WithSchemaNegotiation(nil)
	a.identity, a.expiresAt = "synthetic-identity", time.Now().Add(time.Hour)
	if err := a.Query(t.Context(), srv.URL, "{ x }", nil, nil); !IsUnauthorized(err) {
		t.Fatalf("an oversized 401 from discovery lost its status: %v", err)
	}
}
