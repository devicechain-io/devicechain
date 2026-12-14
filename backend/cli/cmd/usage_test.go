// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

const usageLoginPath = "/api/user-management/graphql"
const usageRegistryPath = "/api/user-management/admin/graphql"
const usageEventsPath = "/api/event-management/admin/graphql"
const usageAIPath = "/api/ai-inference/admin/graphql"
const usageConnectorsPath = "/api/outbound-connectors/admin/graphql"

const usageAdmissionSDL = `
type Query { %s(tenant: String!, from: String!, to: String!): [AdmissionDay!]! }
type AdmissionDay { tenant: String!, day: String!, count: Float!, quality: String! }
`

// Only expose the v1.14 fields used by the export. The two disjoint schemas
// also exercise negotiation on each admin URL.
const usageRegistrySDL = `
type Query { tenants: [AdminTenant!]! }
type AdminTenant { id: ID!, token: String!, purgeState: String!, tier: AdminTenantTier! }
type AdminTenantTier { token: String! }
`

const usageEventsSDL = `
type Query { tenantEventUsage(tenant: String!, from: String!, to: String!): [TenantEventUsageDay!]! }
type TenantEventUsageDay {
  tenant: String!, day: String!, eventsIngested: Float!, devicesActive: Int!,
  devicesPeak: Int!, devicesAvg: Float!, complete: Boolean!
}
`

const usageRegistryData = `{"data":{"tenants":[
  {"id":"b1","token":"beta","purgeState":"active","tier":{"token":"basic"}},
  {"id":"a1","token":"alpha","purgeState":"active","tier":{"token":"partner"}},
  {"id":"a2","token":"alpha-copy","purgeState":"active","tier":{"token":"basic"}}
]}}`

type usageHTTPFixture struct {
	mu         sync.Mutex
	calls      []string
	refuse     string
	legacy     string
	wantTo     string
	dimensions bool
}

func (f *usageHTTPFixture) start(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		bearer := r.Header.Get("Authorization")
		if r.URL.Path != usageLoginPath && bearer != "Bearer identity" {
			t.Errorf("%s %s used bearer %q", r.Method, r.URL.Path, bearer)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodOptions {
			f.calls = append(f.calls, "OPTIONS "+r.URL.Path)
			sdl := map[string]string{
				usageRegistryPath:   usageRegistrySDL,
				usageEventsPath:     usageEventsSDL,
				usageAIPath:         fmt.Sprintf(usageAdmissionSDL, "tenantInferenceUsage"),
				usageConnectorsPath: fmt.Sprintf(usageAdmissionSDL, "tenantConnectorUsage"),
			}[r.URL.Path]
			if r.URL.Path == usageEventsPath && f.dimensions {
				sdl = strings.Replace(sdl, "complete: Boolean!", "complete: Boolean!, registeredDevices: Float, commandsAccepted: Float", 1)
			}
			if f.legacy == r.URL.Path {
				if r.URL.Path == usageConnectorsPath {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				sdl = "type Query { aiProviders: [String!]! }"
			}
			if sdl == "" {
				t.Errorf("unexpected discovery request %s", r.URL.Path)
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": sdl})
			return
		}
		var op struct {
			Query     string
			Variables map[string]string
		}
		if err := json.NewDecoder(r.Body).Decode(&op); err != nil {
			t.Errorf("decode operation: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case usageLoginPath:
			expires := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
			switch {
			case strings.Contains(op.Query, "login(") && op.Variables["email"] == "ops@example.com" && op.Variables["password"] == "pw":
				f.calls = append(f.calls, "login")
				fmt.Fprintf(w, `{"errors":[{"message":"second factor","extensions":{"code":"MFA_CHALLENGE","challenge":"challenge","expiresAt":%q,"methods":["TOTP"]}}]}`, expires)
			case strings.Contains(op.Query, "verifyMfa(") && op.Variables["challenge"] == "challenge" && op.Variables["code"] == "123456":
				f.calls = append(f.calls, "verify MFA")
				fmt.Fprintf(w, `{"data":{"verifyMfa":{"identityToken":"identity","expiresAt":%q,"superuser":false,"memberships":[]}}}`, expires)
			default:
				t.Errorf("unexpected login operation %q", op.Query)
				w.WriteHeader(http.StatusUnauthorized)
			}
		case usageRegistryPath:
			f.calls = append(f.calls, "registry")
			if f.refuse == "registry" {
				fmt.Fprint(w, `{"errors":[{"message":"forbidden"}]}`)
				return
			}
			fmt.Fprint(w, usageRegistryData)
		case usageAIPath, usageConnectorsPath:
			f.calls = append(f.calls, r.URL.Path)
			if f.legacy == r.URL.Path {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			field, count := "tenantInferenceUsage", 0
			if r.URL.Path == usageConnectorsPath {
				field, count = "tenantConnectorUsage", 6
			}
			if op.Variables["tenant"] != "alpha" || op.Variables["from"] != "2024-01-01" || op.Variables["to"] != f.wantTo ||
				!strings.Contains(op.Query, field+"(tenant: $tenant, from: $from, to: $to)") {
				t.Errorf("unexpected admissions operation: %+v", op)
			}
			fmt.Fprintf(w, `{"data":{%q:[{"tenant":"alpha","day":"2024-01-01","count":%d,"quality":"LOWER_BOUND"}]}`, field, count)
			if f.refuse == r.URL.Path {
				fmt.Fprint(w, `,"errors":[{"message":"forbidden"}]`)
			}
			fmt.Fprint(w, "}")
		case usageEventsPath:
			tenant := op.Variables["tenant"]
			f.calls = append(f.calls, "usage "+tenant)
			if op.Variables["from"] != "2024-01-01" || op.Variables["to"] != f.wantTo ||
				!strings.Contains(op.Query, "tenantEventUsage(tenant: $tenant, from: $from, to: $to)") {
				t.Errorf("usage operation did not pass the requested dates and token as variables: %+v", op)
			}
			if selected := strings.Contains(op.Query, "registeredDevices commandsAccepted"); selected != f.dimensions {
				t.Errorf("expected dimension selection %v, got %q", f.dimensions, op.Query)
			}
			days := make([]json.RawMessage, 0)
			from, _ := time.Parse("2006-01-02", "2024-01-01")
			to, _ := time.Parse("2006-01-02", f.wantTo)
			for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
				row := fmt.Sprintf(`{"tenant":%q,"day":%q,"eventsIngested":4294967297,"devicesActive":2,"devicesPeak":1,"devicesAvg":0.5,"complete":true`,
					tenant, day.Format("2006-01-02"))
				if f.dimensions {
					row += `,"registeredDevices":5,"commandsAccepted":null`
				}
				days = append(days, json.RawMessage(row+"}"))
			}
			body := map[string]any{"data": map[string]any{"tenantEventUsage": days}}
			if f.refuse == tenant {
				body["errors"] = []map[string]string{{"message": "forbidden"}}
			}
			_ = json.NewEncoder(w).Encode(body)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

func (f *usageHTTPFixture) assertCalls(t *testing.T, want ...string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if !reflect.DeepEqual(f.calls, want) {
		t.Errorf("requests = %v, want %v", f.calls, want)
	}
}

func executeUsage(t *testing.T, server string, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	var out, diagnostics bytes.Buffer
	root := &cobra.Command{Use: "dcctl"}
	root.AddCommand(newUsageCommand())
	root.SetOut(&out)
	root.SetErr(&diagnostics)
	root.SetArgs(append([]string{"usage", "export", "--server", server,
		"--email", "ops@example.com", "--password", "pw", "--otp", "123456"}, args...))
	if err := root.ExecuteContext(context.Background()); err != nil {
		return out.String(), diagnostics.String(), exitCode(err)
	}
	return out.String(), diagnostics.String(), 0
}

func TestUsageExportUsesBothV114AdminPlanesWithOneMFASignIn(t *testing.T) {
	f := usageHTTPFixture{wantTo: "2024-12-31"}
	out, stderr, status := executeUsage(t, f.start(t), "--tenant", "alpha", "--from", "2024-01-01", "--to", f.wantTo)
	if status != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q", status, stderr)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 367 || lines[0] != "tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete" ||
		lines[1] != "alpha,partner,2024-01-01,4294967297,2,1,0.5,true" ||
		lines[366] != "alpha,partner,2024-12-31,4294967297,2,1,0.5,true" {
		t.Fatalf("unexpected CSV with %d lines", len(lines))
	}
	f.assertCalls(t, "login", "verify MFA", "OPTIONS "+usageRegistryPath, "registry", "OPTIONS "+usageEventsPath, "usage alpha", "registry")
}

func TestUsageExportFlagSelectsAndAppendsTheNewFields(t *testing.T) {
	f := usageHTTPFixture{wantTo: "2024-01-01", dimensions: true}
	out, stderr, status := executeUsage(t, f.start(t), "--tenant", "alpha", "--from", "2024-01-01", "--to", f.wantTo,
		"--include-dimensions")
	want := "tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete,registeredDevices,commandsAccepted\n" +
		"alpha,partner,2024-01-01,4294967297,2,1,0.5,true,5,\n"
	if status != 0 || stderr != "" || out != want {
		t.Fatalf("exit %d, stdout %q, stderr %q", status, out, stderr)
	}
}

func TestUsageExportValidatesBeforeSignIn(t *testing.T) {
	f := usageHTTPFixture{}
	server := f.start(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"from required", []string{"--to", "2024-01-01"}, "--from"},
		{"to required", []string{"--from", "2024-01-01"}, "--to"},
		{"malformed", []string{"--from", "2024-1-01", "--to", "2024-12-31"}, "YYYY-MM-DD"},
		{"impossible day", []string{"--from", "2024-01-01", "--to", "2024-02-30"}, "YYYY-MM-DD"},
		{"reversed", []string{"--from", "2024-01-02", "--to", "2024-01-01"}, "on or after"},
		{"too long", []string{"--from", "2024-01-01", "--to", "2025-01-01"}, "366 days"},
		{"no positional args", []string{"--from", "2024-01-01", "--to", "2024-01-01", "alpha"}, "unknown command"},
		{"empty explicit token", []string{"--from", "2024-01-01", "--to", "2024-01-01", "--tenant="}, "non-empty token"},
		{"unknown format", []string{"--from", "2024-01-01", "--to", "2024-01-01", "--format", "yaml"}, "--format"},
		{"empty dimension", []string{"--from", "2024-01-01", "--to", "2024-01-01", "--include-admissions="}, "--include-admissions"},
		{"unknown dimension", []string{"--from", "2024-01-01", "--to", "2024-01-01", "--include-admissions=ai,other"}, "--include-admissions"},
		{"duplicate dimension", []string{"--from", "2024-01-01", "--to", "2024-01-01", "--include-admissions=ai,ai"}, "--include-admissions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, stderr, status := executeUsage(t, server, tc.args...)
			if status != 1 || out != "" || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q, want %q", status, out, stderr, tc.want)
			}
		})
	}
	f.assertCalls(t)
}

func TestUsageExportOnlyContactsSelectedServices(t *testing.T) {
	for _, tc := range []struct {
		selection, header, values string
		paths                     []string
	}{
		{"ai", "aiAdmissions,aiQuality", "0,LOWER_BOUND", []string{usageAIPath}},
		{"connectors", "connectorAdmissions,connectorQuality", "6,LOWER_BOUND", []string{usageConnectorsPath}},
		{"connectors,ai", "aiAdmissions,aiQuality,connectorAdmissions,connectorQuality", "0,LOWER_BOUND,6,LOWER_BOUND", []string{usageAIPath, usageConnectorsPath}},
	} {
		t.Run(tc.selection, func(t *testing.T) {
			f := usageHTTPFixture{wantTo: "2024-01-01"}
			out, stderr, status := executeUsage(t, f.start(t), "--tenant", "alpha", "--from", f.wantTo, "--to", f.wantTo, "--include-admissions", tc.selection)
			want := "tenant,tier,day,eventsIngested,devicesActive,devicesPeak,devicesAvg,complete," + tc.header + "\n" +
				"alpha,partner,2024-01-01,4294967297,2,1,0.5,true," + tc.values + "\n"
			if status != 0 || stderr != "" || out != want {
				t.Fatalf("exit %d, stderr %q, got %q, want %q", status, stderr, out, want)
			}
			calls := []string{"login", "verify MFA", "OPTIONS " + usageRegistryPath, "registry", "OPTIONS " + usageEventsPath, "usage alpha"}
			for _, path := range tc.paths {
				calls = append(calls, "OPTIONS "+path, path)
			}
			f.assertCalls(t, append(calls, "registry")...)
		})
	}
}

func TestUsageExportUnavailableAdmissionsLeaveNoExport(t *testing.T) {
	for _, tc := range []struct{ name, legacy, refuse, want string }{
		{"old AI schema", usageAIPath, "", "AI admissions"},
		{"missing connector endpoint", usageConnectorsPath, "", "connector admissions"},
		{"AI refused", "", usageAIPath, "AI admissions"},
		{"connectors refused", "", usageConnectorsPath, "connector admissions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "usage.json")
			if err := os.WriteFile(path, []byte("previous"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, output := range []string{"-", path} {
				f := usageHTTPFixture{wantTo: "2024-01-01", legacy: tc.legacy, refuse: tc.refuse}
				out, stderr, status := executeUsage(t, f.start(t), "--tenant", "alpha", "--from", f.wantTo, "--to", f.wantTo,
					"--include-admissions=ai", "--include-admissions=connectors", "--format=json", "--output", output)
				if out != "" || status != 1 || !strings.Contains(stderr, tc.want) || !strings.Contains(stderr, "usage:read") {
					t.Fatalf("exit %d, stdout %q, stderr %q", status, out, stderr)
				}
				if tc.refuse != "" && (!strings.Contains(stderr, "GraphQL request refused") || strings.Contains(stderr, "forbidden")) {
					t.Fatalf("unexpected refusal: %q", stderr)
				}
				if data, err := os.ReadFile(path); err != nil || string(data) != "previous" {
					t.Fatalf("existing export changed: %q, %v", data, err)
				}
			}
		})
	}
}

func TestUsageExportAuthorityRefusalsLeaveNoExport(t *testing.T) {
	for _, tc := range []struct {
		refuse, authority string
		calls             []string
	}{
		{"registry", "tenant:read", []string{"login", "verify MFA", "OPTIONS " + usageRegistryPath, "registry"}},
		{"beta", "usage:read", []string{"login", "verify MFA", "OPTIONS " + usageRegistryPath, "registry",
			"OPTIONS " + usageEventsPath, "usage alpha", "usage alpha-copy", "usage beta"}},
	} {
		t.Run(tc.authority, func(t *testing.T) {
			for _, toFile := range []bool{false, true} {
				f := usageHTTPFixture{refuse: tc.refuse, wantTo: "2024-01-01"}
				args := []string{"--from", "2024-01-01", "--to", f.wantTo, "--format", "json"}
				path := filepath.Join(t.TempDir(), "invoice.json")
				if toFile {
					if err := os.WriteFile(path, []byte("previous invoice"), 0o600); err != nil {
						t.Fatal(err)
					}
					args = append(args, "--output", path)
				}
				out, stderr, status := executeUsage(t, f.start(t), args...)
				if out != "" || status != 1 || !strings.Contains(stderr, tc.authority) ||
					!strings.Contains(stderr, "GraphQL request refused") || strings.Contains(stderr, "forbidden") {
					t.Fatalf("exit %d, stdout %q, stderr %q", status, out, stderr)
				}
				if tc.refuse == "beta" && !strings.Contains(stderr, `tenant "beta"`) {
					t.Fatalf("failure did not name the tenant: %q", stderr)
				}
				if toFile {
					data, err := os.ReadFile(path)
					if err != nil || string(data) != "previous invoice" {
						t.Fatalf("existing invoice changed: %q, %v", data, err)
					}
				}
				f.assertCalls(t, tc.calls...)
			}
		})
	}
}
