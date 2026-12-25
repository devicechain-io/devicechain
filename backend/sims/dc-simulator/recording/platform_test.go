// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package recording

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/stretchr/testify/require"
)

func TestLocationHistoryReadsElevation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Query string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch {
		case strings.Contains(body.Query, "login("):
			_, _ = w.Write([]byte(`{"data":{"login":{"identityToken":"identity"}}}`))
		case strings.Contains(body.Query, "selectTenant("):
			_, _ = w.Write([]byte(`{"data":{"selectTenant":{"accessToken":"access","refreshToken":"refresh","expiresAt":"2099-01-01T00:00:00Z"}}}`))
		default:
			if !strings.Contains(body.Query, "longitude elevation heading") {
				t.Error("history query omitted elevation")
			}
			_, _ = w.Write([]byte(`{"data":{"locationEvents":{"results":[
				{"deviceToken":"d","occurredTime":"2026-10-15T18:00:00Z","latitude":39,"longitude":-117,"elevation":-12.3456},
				{"deviceToken":"d","occurredTime":"2026-10-15T18:00:01Z","latitude":39,"longitude":-117,"elevation":null}
			],"pagination":{"pageEnd":2,"totalRecords":2}}}}`))
		}
	}))
	defer server.Close()
	platform := GraphQLPlatform{Session: userclient.NewTenantSession(server.Client(), server.URL, "a@b", "p", "t"), EventURL: server.URL}
	got, err := platform.Locations(t.Context(), "d", t0, t0.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, []Fix{
		{Device: "d", At: t0, Latitude: 39, Longitude: -117, Elevation: ptr(-12.3456)},
		{Device: "d", At: t0.Add(time.Second), Latitude: 39, Longitude: -117},
	}, got)
}
