// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bulkchange

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// The version probe's failures are printed by dcctl ("version probe failed: ..."), so
// none of them may repeat what the peer sent: a schema or manifest that echoes the
// bearer would otherwise reach the terminal through a parser's diagnostic.
func TestVersionProbeFailuresDoNotRepeatPeerText(t *testing.T) {
	const marker = "SyntheticBearerMarker"
	for name, manifest := range map[string]string{
		"unparseable schema":   `{"format":1,"schema":"type Query { ` + marker + ` ` + marker + `!! }"}`,
		"undecodable manifest": `{"format":1,"schema":` + marker + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodOptions {
					_, _ = w.Write([]byte(manifest))
					return
				}
				expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
					"login":        map[string]any{"identityToken": "identity", "expiresAt": expires},
					"selectTenant": map[string]any{"accessToken": "access", "expiresAt": expires},
				}})
			}))
			defer srv.Close()
			client := NewClient(userclient.NewTenantSession(srv.Client(), srv.URL, "email", "password", "tenant")).(*sessionClient)
			_, err := client.ServesType(t.Context(), srv.URL, "BulkChange")
			if err == nil || strings.Contains(err.Error(), marker) {
				t.Fatalf("expected a probe failure without the peer's text, got %v", err)
			}
		})
	}
}
