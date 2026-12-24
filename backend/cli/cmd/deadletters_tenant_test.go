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
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/stretchr/testify/require"
)

func TestDeadLettersTenantFilterTakesAnIDOrAVisibleName(t *testing.T) {
	for _, tc := range []struct {
		name, selection, registry, id, refusal string
	}{
		{name: "name", selection: "Acme Manufacturing", registry: `[{"tenant":"a","tenantName":"Acme Manufacturing"}]`, id: "a"},
		{name: "exact ID beats a name", selection: "a", registry: `[{"tenant":"b","tenantName":"a"},{"tenant":"a","tenantName":"First"}]`, id: "a"},
		{name: "an unlisted ID stays literal", selection: "retired-id", registry: `[]`, id: "retired-id"},
		{name: "duplicate names", selection: "Acme", registry: `[{"tenant":"a","tenantName":"Acme"},{"tenant":"b","tenantName":"Acme"}]`, refusal: `"a" "b"`},
		{name: "unknown name", selection: "No Such Tenant", registry: `[]`, refusal: "no visible tenant matched"},
		{name: "no filter", selection: "", registry: `[]`, id: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodOptions {
					_ = json.NewEncoder(w).Encode(map[string]any{"format": 1, "schema": "type Query { tenants: [Tenant!]! }\ntype Tenant { token: String! name: String }"})
					return
				}
				var req struct{ Query string }
				_ = json.NewDecoder(r.Body).Decode(&req)
				switch {
				case strings.Contains(req.Query, "login("):
					fmt.Fprintf(w, `{"data":{"login":{"identityToken":"identity","expiresAt":%q}}}`, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
				case strings.Contains(req.Query, "tenants{"):
					reads++
					fmt.Fprintf(w, `{"data":{"tenants":%s}}`, tc.registry)
				default:
					fmt.Fprint(w, `{"errors":[{"message":"denied"}]}`)
				}
			}))
			defer server.Close()
			cmd := newIntentCommand()
			cmd.SetContext(t.Context())
			cmd.SetErr(&bytes.Buffer{})
			session := apiclient.NewAdminSession(nil, server.URL, "ops", "fixture")
			id, err := resolveAdminTenant(cmd, session, server.URL, tc.selection)
			if tc.refusal != "" {
				require.ErrorContains(t, err, tc.refusal)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.id, id)
			if tc.selection == "" {
				require.Zero(t, reads, "no filter asks the registry nothing")
			}
		})
	}
}

// The filter reaches the server only after resolveAdminTenant has turned a name into its ID.
func TestDeadLettersListResolvesItsTenantFilter(t *testing.T) {
	src, err := os.ReadFile("deadletters.go")
	require.NoError(t, err)
	require.Regexp(t, `opts\.Tenant, err = resolveAdminTenant\(`, string(src))
}
