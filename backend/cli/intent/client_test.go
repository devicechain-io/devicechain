// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	coreintent "github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/userclient"
)

func TestAuthenticatedDiscoveryAndRollingPods(t *testing.T) {
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"supported", "route", "field", "preview-absent", "mixed", "dispatched-old", "forbidden", "unconfigured", "invalid", "redirect"} {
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
					if mode == "preview-absent" {
						schema = `type Query { intent(token: String!): Intent! } type Intent { token: String! }`
					}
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
			if mode == "preview-absent" {
				for _, read := range []func() error{
					func() error { _, err := a.Status(t.Context(), "chosen"); return err },
					func() error { _, err := a.Plans(t.Context(), "chosen", 1, 10); return err },
					func() error { _, err := a.ShadowReport(t.Context(), "chosen", "2026-12-01T00:00:00Z", nil); return err },
				} {
					if err := read(); err == nil || !strings.Contains(err.Error(), "still upgrading; retry") {
						t.Fatalf("base intent API is available, want upgrade diagnostic, got %v", err)
					}
				}
				if operations != 0 {
					t.Fatal("unsupported Preview operation dispatched")
				}
				return
			}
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
				want = "returned 403"
			case "unconfigured":
				want = "returned 503"
			}
			if err == nil || !strings.Contains(err.Error(), want) || item != nil {
				t.Fatalf("want %s, got %v / %v", want, item, err)
			}
			if mode == "forbidden" || mode == "unconfigured" {
				var status *userclient.StatusError
				if !errors.As(err, &status) || status.Body != "" || strings.Contains(err.Error(), "OVER_CEILING") || strings.Contains(err.Error(), "mint unconfigured") {
					t.Fatalf("discovery response body reached the refusal: %v", err)
				}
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

func TestIntentProbePreservesAnMFAChallenge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Error("discovery was sent before authentication")
		}
		_, _ = fmt.Fprint(w, `{"errors":[{"message":"reflected-private-text","extensions":{"code":"MFA_CHALLENGE","challenge":"test-challenge"}}]}`)
	}))
	defer srv.Close()

	client := NewClient(userclient.NewTenantSession(nil, srv.URL, "u@x", "pw", "tenant"))
	_, err := client.Probe(t.Context(), srv.URL, statusQuery, nil)
	var mfa *userclient.MfaRequiredError
	if !errors.As(err, &mfa) || mfa.Challenge != "test-challenge" || strings.Contains(err.Error(), "reflected-private-text") {
		t.Fatalf("expected a safe typed MFA challenge, got %v", err)
	}
}

// A listing must survive the largest records the platform can hold. The session
// rejects a response past its cap before decoding it, so a page that could
// outgrow the cap would fail the command on every run, with no retry that helps.
// "valid" serves specs the platform's own parser accepts at their largest;
// "limit" serves the worst case the size limits allow: a spec of MaxSpecBytes
// and a description of 1024 characters, every byte one that JSON encodes sixfold.
func TestListingsOfMaximalRecordsFitTheResponseCap(t *testing.T) {
	raw, err := os.ReadFile("../../services/automation/graphql/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	wide := func(n int) string { return strings.Repeat("<", n) }
	parsed, err := coreintent.Parse([]byte(`{"target":{"groupToken":"` + strings.Repeat("g", coreintent.MaxTokenLen) + `","groupVersion":2147483647},` +
		`"point":{"configKey":"` + strings.Repeat("k", coreintent.MaxTokenLen) + `"},` +
		`"value":{"valueType":"STRING","value":"` + wide(coreintent.MaxIntentValueBytes) + `"},"class":"OPTIMIZATION","ceiling":{"maxDevices":` + fmt.Sprint(coreintent.MaxDevicesPerIntent) + `},` +
		`"reconcile":{"minIntervalSeconds":86400,"maxLinesPerReconcile":10000,"maxActuationsPerDevicePerDay":1440,"manualDwellSeconds":86400}}`))
	if err != nil {
		t.Fatal(err)
	}
	canonical, err := coreintent.Canonical(parsed)
	if err != nil {
		t.Fatal(err)
	}
	const total = 100
	text := func(s string) *string { return &s }
	for _, tc := range []struct {
		name, spec string
		// floor is the least the largest page must weigh for the case to mean anything.
		floor int
	}{
		{"valid", string(canonical), 0},
		{"limit", wide(coreintent.MaxSpecBytes), responseCap / 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intents := make([]Intent, total)
			versions := make([]Version, total)
			for i := range total {
				version := total - i
				intents[i] = Intent{
					Token: fmt.Sprintf("retired-%03d", i), Name: wide(128), Description: text(wide(1024)), Owner: "owner@example.invalid",
					Lifecycle: "RETIRED", Epoch: 7, DraftSpec: &tc.spec, DraftDigest: text("sha256:" + strings.Repeat("a", 64)), PublishedVersion: &version,
					ShadowSince: text("2026-01-02T03:04:05Z"), SuspendCode: text("MANUAL"), CreatedAt: "2026-01-02T03:04:05Z", UpdatedAt: "2026-01-02T03:04:05Z",
					StateChangedBy: text("owner@example.invalid"), StateChangedAt: text("2026-01-02T03:04:05Z"),
				}
				versions[i] = Version{Version: version, Spec: tc.spec, SpecDigest: "sha256:" + strings.Repeat("a", 64), CompilerBuild: "compiler-build", PublishedBy: "owner@example.invalid", CreatedAt: "2026-01-02T03:04:05Z"}
			}
			pages, largest := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodOptions {
					_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": string(raw)})
					return
				}
				var body struct {
					Query     string
					Variables struct {
						Token    string
						Criteria struct {
							PageNumber, PageSize int
							Lifecycle            string
						}
					}
				}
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
					// The server pages exactly as asked: the client alone keeps a page under the cap.
					c := body.Variables.Criteria
					if c.PageNumber < 1 || c.PageSize < 1 {
						t.Errorf("unusable page request: %+v", c)
						return
					}
					start := min((c.PageNumber-1)*c.PageSize, total)
					end := min(start+c.PageSize, total)
					meta := map[string]int{"pageStart": start + 1, "pageEnd": end, "totalRecords": total}
					if body.Variables.Token != "" {
						result = map[string]any{"intentVersions": map[string]any{"results": versions[start:end], "pagination": meta}}
					} else {
						if c.Lifecycle != "RETIRED" {
							t.Errorf("lifecycle filter lost: %q", c.Lifecycle)
						}
						result = map[string]any{"intents": map[string]any{"results": intents[start:end], "pagination": meta}}
					}
					pages++
				}
				var encoded bytes.Buffer
				if err := json.NewEncoder(&encoded).Encode(map[string]any{"data": result}); err != nil {
					t.Error(err)
					return
				}
				largest = max(largest, encoded.Len())
				_, _ = w.Write(encoded.Bytes())
			}))
			defer srv.Close()
			s := userclient.NewTenantSession(srv.Client(), srv.URL, "fixture", "fixture", "tenant")
			a := &API{Client: NewClient(s), Endpoint: srv.URL}

			listed, err := a.List(t.Context(), "RETIRED")
			if err != nil {
				t.Fatalf("list of %d maximal retired intents failed: %v", total, err)
			}
			if !reflect.DeepEqual(listed, intents) {
				t.Fatalf("list returned %d intents, or changed one; %d were served", len(listed), total)
			}
			published, err := a.Versions(t.Context(), "chosen")
			if err != nil {
				t.Fatalf("versions of %d maximal specs failed: %v", total, err)
			}
			if !reflect.DeepEqual(published, versions) {
				t.Fatalf("versions returned %d records, or changed one; %d were served", len(published), total)
			}
			if pages < 4 {
				t.Fatalf("%d pages served: the listings did not cross a page boundary", pages)
			}
			if largest >= responseCap || largest < tc.floor {
				t.Fatalf("largest response was %d bytes; want at least %d and under the %d cap", largest, tc.floor, responseCap)
			}

			// What is printed is the whole listing, not the last page of it.
			var printed bytes.Buffer
			if err := Print(&printed, listed, "json"); err != nil {
				t.Fatal(err)
			}
			var out struct {
				Results      []Intent
				TotalRecords int
			}
			if err := json.Unmarshal(printed.Bytes(), &out); err != nil || out.TotalRecords != total || !reflect.DeepEqual(out.Results, intents) {
				t.Fatalf("printed listing is incomplete: %d of %d, %v", len(out.Results), total, err)
			}
			printed.Reset()
			if err := Print(&printed, listed, "table"); err != nil {
				t.Fatal(err)
			}
			if rows := strings.Count(printed.String(), "\nretired-"); rows != total || !strings.Contains(printed.String(), fmt.Sprintf("totalRecords: %d\n", total)) {
				t.Fatalf("table lists %d of %d intents", rows, total)
			}
		})
	}
}
