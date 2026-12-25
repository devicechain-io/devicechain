// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTenantSelector(t *testing.T) {
	for _, tc := range []struct {
		name, selection, roster, id, refusal string
		write, terminal                      bool
	}{
		{name: "exact ID", selection: "a", roster: `[{"tenant":"b","tenantName":"a"},{"tenant":"a","tenantName":"First"}]`, id: "a"},
		{name: "duplicate", selection: "Acme", roster: `[{"tenant":"a","tenantName":"Acme"},{"tenant":"b","tenantName":"Acme"}]`, refusal: `"a" "b"`},
		{name: "no visibility", selection: "legacy-id", id: "legacy-id", write: true},
		{name: "no terminal", selection: "Acme", roster: `[{"tenant":"a","tenantName":"Acme"}]`, write: true, refusal: `exact ID`},
		{name: "rename and reuse", selection: "Acme", roster: `[{"tenant":"a","tenantName":"Acme"}]`, id: "a", write: true, terminal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := stdinIsTerminal
			t.Cleanup(func() { stdinIsTerminal = previous })
			stdinIsTerminal = func() bool { return tc.terminal }
			var roster atomic.Value
			roster.Store(tc.roster)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Query     string
					Variables map[string]string
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch {
				case strings.Contains(req.Query, "login("):
					fmt.Fprint(w, `{"data":{"login":{"identityToken":"identity"}}}`)
				case strings.Contains(req.Query, "tenants{") && tc.name == "exact ID":
					fmt.Fprintf(w, `{"data":{"tenants":%s}}`, tc.roster)
				case strings.Contains(req.Query, "identityMemberships(") && roster.Load().(string) != "":
					fmt.Fprintf(w, `{"data":{"identityMemberships":%s}}`, roster.Load().(string))
				case strings.Contains(req.Query, "selectTenant("):
					fmt.Fprintf(w, `{"data":{"selectTenant":{"accessToken":%q}}}`, req.Variables["tenant"])
				default:
					fmt.Fprint(w, `{"errors":[{"message":"denied","extensions":{"code":"FORBIDDEN"}}]}`)
				}
			}))
			defer server.Close()
			cmd := newIntentCommand()
			cmd.SetContext(t.Context())
			var stderr bytes.Buffer
			cmd.SetErr(&stderr)
			require.NoError(t, cmd.ParseFlags([]string{"--tenant", tc.selection, "--server", strings.TrimPrefix(server.URL, "http://"), "--email", "member", "--password", "fixture"}))
			session, fresh, _, err := tenantSessions(cmd, tc.write)
			if tc.refusal != "" {
				require.ErrorContains(t, err, tc.refusal)
				return
			}
			require.NoError(t, err)
			if tc.terminal {
				require.Contains(t, stderr.String(), `Tenant "Acme" (ID "a")`)
				roster.Store(`[{"tenant":"a","tenantName":"Renamed"},{"tenant":"b","tenantName":"Acme"}]`)
				restarted, _, _, err := tenantSessions(cmd, true)
				require.NoError(t, err)
				require.Equal(t, "b", restarted.Tenant())
				require.Equal(t, "a", fresh().Tenant())
			}
			token, err := session.AccessToken(t.Context())
			require.NoError(t, err)
			require.Equal(t, tc.id, token)
		})
	}
}

// The commands that open their own session pin the tenant through pinnedTenantSession and
// nothing else: a second resolver, or a session built from the raw --tenant text, would let a
// name reach selectTenant as if it were an ID.
func TestDirectSessionCommandsPinTheTenantThroughOneDoor(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "tenant_selector.go" || f == "fleet_op.go" {
			continue
		}
		src, err := os.ReadFile(f)
		require.NoError(t, err)
		require.NotContains(t, string(src), "NewTenantSession(", "%s builds a session from the raw --tenant text", f)
		if strings.Contains(string(src), "pinnedTenantSession(") {
			checked++
		}
	}
	require.GreaterOrEqual(t, checked, 8, "attr, events, replay, presence, product, relationship, rule test, token recovery")
}

func TestPinnedTenantSessionResolvesOnceAndKeepsBareIDsLiteral(t *testing.T) {
	previous := stdinIsTerminal
	t.Cleanup(func() { stdinIsTerminal = previous })
	for _, tc := range []struct {
		name, selection, id, refusal string
		terminal, write              bool
		adminReads                   int32
	}{
		{name: "member ID is literal and asks nothing", selection: "a", id: "a", write: true},
		{name: "name resolves once", selection: "Acme", id: "a", terminal: true, write: true},
		{name: "name without a terminal on a write", selection: "Acme", write: true, refusal: "exact ID"},
		{name: "name on a read needs no terminal", selection: "Acme", id: "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdinIsTerminal = func() bool { return tc.terminal }
			var selected atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Query     string
					Variables map[string]string
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch {
				case strings.Contains(req.Query, "login("):
					fmt.Fprint(w, `{"data":{"login":{"identityToken":"identity","memberships":[{"tenant":"a","tenantName":"Acme","roles":[]}]}}}`)
				case strings.Contains(req.Query, "identityMemberships("):
					fmt.Fprint(w, `{"data":{"identityMemberships":[{"tenant":"a","tenantName":"Acme"}]}}`)
				case strings.Contains(req.Query, "selectTenant("):
					selected.Add(1)
					fmt.Fprintf(w, `{"data":{"selectTenant":{"accessToken":%q}}}`, req.Variables["tenant"])
				default:
					fmt.Fprint(w, `{"errors":[{"message":"denied","extensions":{"code":"FORBIDDEN"}}]}`)
				}
			}))
			defer server.Close()
			cmd := newIntentCommand()
			cmd.SetContext(t.Context())
			cmd.SetErr(&bytes.Buffer{})
			selection := tc.selection
			host := strings.TrimPrefix(server.URL, "http://")
			session, err := pinnedTenantSession(cmd, host, false, server.URL, "member", "fixture", &selection, tc.write)
			if tc.refusal != "" {
				require.ErrorContains(t, err, tc.refusal)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.id, selection, "the resolved ID is written back for the rest of the command")
			token, err := session.AccessToken(t.Context())
			require.NoError(t, err)
			require.Equal(t, tc.id, token)
			require.EqualValues(t, 1, selected.Load())
		})
	}
}
