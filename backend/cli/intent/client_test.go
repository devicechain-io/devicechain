// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

func TestAuthenticatedDiscoveryAndRollingPods(t *testing.T) {
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"supported", "route", "field", "mixed", "dispatched-old", "forbidden", "unconfigured", "invalid", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			probes, operations, redirects := 0, 0, 0
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirects++; w.WriteHeader(500) }))
			defer target.Close()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodOptions {
					probes++
					if r.Header.Get("Authorization") != "Bearer fixture-access" || r.Header.Get("Accept") != "application/vnd.devicechain.schema+json" {
						t.Error("discovery lost caller identity or media type")
					}
					switch mode {
					case "route":
						w.WriteHeader(404)
						return
					case "forbidden":
						w.WriteHeader(403)
						_, _ = w.Write([]byte("OVER_CEILING"))
						return
					case "unconfigured":
						w.WriteHeader(503)
						_, _ = w.Write([]byte("mint unconfigured"))
						return
					case "invalid":
						_, _ = w.Write([]byte(`{"format":1,"schema":"invalid"}`))
						return
					case "redirect":
						http.Redirect(w, r, target.URL, 307)
						return
					}
					schema := string(raw)
					if mode == "field" || mode == "mixed" && probes%2 == 1 {
						schema = `type Query { old: String }`
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": schema})
					return
				}
				var body struct{ Query string }
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				expiry := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
				var result any
				switch {
				case strings.Contains(body.Query, "login("):
					result = map[string]any{"login": map[string]any{"identityToken": "fixture-identity", "expiresAt": expiry}}
				case strings.Contains(body.Query, "selectTenant("):
					result = map[string]any{"selectTenant": map[string]any{"accessToken": "fixture-access", "expiresAt": expiry}}
				default:
					operations++
					if r.Header.Get("Authorization") != "Bearer fixture-access" {
						t.Error("operation lost caller identity")
					}
					if mode == "dispatched-old" {
						_ = json.NewEncoder(w).Encode(map[string]any{"errors": []any{map[string]any{"message": "Cannot query field intent"}}})
						return
					}
					result = map[string]any{"intent": Intent{Token: "chosen", Lifecycle: "SHADOW"}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": result})
			}))
			defer srv.Close()
			s := userclient.NewTenantSession(srv.Client(), srv.URL, "fixture", "fixture", "tenant")
			a := &API{Client: NewClient(s), Endpoint: srv.URL}
			item, err := a.Get(t.Context(), "chosen")
			want := "still upgrading; retry"
			switch mode {
			case "supported":
				if err != nil || item.Token != "chosen" || probes != 4 || operations != 1 {
					t.Fatalf("read failed: %v %v probes=%d operations=%d", item, err, probes, operations)
				}
				return
			case "route":
				want = "this instance does not serve intents (automation route absent)"
			case "field":
				want = "this instance does not serve intents (intent field absent)"
			case "forbidden":
				want = "returned 403: OVER_CEILING"
			case "unconfigured":
				want = "returned 503: mint unconfigured"
			}
			if err == nil || !strings.Contains(err.Error(), want) || item != nil {
				t.Fatalf("want %s, got %v / %v", want, item, err)
			}
			if mode != "dispatched-old" && operations != 0 {
				t.Fatal("unsupported/unknown operation dispatched")
			}
			if redirects != 0 {
				t.Fatal("discovery followed redirect")
			}
		})
	}
}
