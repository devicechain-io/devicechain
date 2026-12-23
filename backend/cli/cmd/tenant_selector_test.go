// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
