// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

func TestDeviceInventoryUsesCallerMaskingAndWorksWithPreviousRelease(t *testing.T) {
	oldSDL, err := os.ReadFile("../../../core/graphql/testdata/previous-release/device-management/schema.graphql")
	require.NoError(t, err)
	currentSDL, served, err := schemaplane.SDLAt("../../device-management/graphql", schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served)

	for _, tc := range []struct {
		name string
		sdl  string
		eid  string
	}{
		{"previous", string(oldSDL), ""},
		{"masked", currentSDL, "****5678"},
		{"full", currentSDL, "89012345678901234567890123455678"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			schema, err := graphql.ParseSchema(tc.sdl, nil)
			require.NoError(t, err)
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Header.Get("Authorization") != "Bearer "+tc.name {
					t.Error("the request did not forward the caller's own token")
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				var body struct {
					Query     string
					Variables map[string]any
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if errs := schema.ValidateWithVariables(body.Query, body.Variables); len(errs) != 0 {
					_ = json.NewEncoder(w).Encode(map[string]any{"errors": errs})
					return
				}
				device := map[string]any{"token": "pier-04"}
				if tc.eid != "" && strings.Contains(body.Query, deviceESIMSelection) {
					device["esim"] = map[string]string{
						"eid": tc.eid, "connectivityProvider": "Harbor Mobile", "activeProfile": "Primary",
						"source": "DEVICE_REPORT", "observedAt": "2026-12-18T10:00:00Z",
					}
				}
				devices := []map[string]any{device}
				data := map[string]any{"devicesByToken": devices}
				if strings.Contains(body.Query, "devices(criteria:") {
					data = map[string]any{"devices": map[string]any{
						"results": devices, "pagination": map[string]int{"totalRecords": 1},
					}}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			}))
			defer server.Close()

			tools := NewTools(testClient(server.URL))
			req := authedReq(tc.name)
			_, detail, err := tools.GetDevice(t.Context(), req, GetDeviceInput{Tokens: []string{"pier-04"}})
			require.NoError(t, err)
			_, list, err := tools.ListDevices(t.Context(), req, ListDevicesInput{})
			require.NoError(t, err)
			require.Equal(t, 1, list.TotalRecords)
			require.Len(t, detail.Devices, 1)
			require.Equal(t, detail.Devices, list.Devices)
			require.Equal(t, "pier-04", detail.Devices[0].Token)

			esim := detail.Devices[0].ESIM
			require.Equal(t, tc.eid == "", detail.ESIMUnavailable)
			require.Equal(t, detail.ESIMUnavailable, list.ESIMUnavailable)
			if tc.eid == "" {
				require.Nil(t, esim)
				require.Equal(t, int32(4), calls.Load())
				return
			}
			require.NotNil(t, esim)
			require.Equal(t, tc.eid, esim.Untrusted.EID.Value)
			require.Equal(t, "Harbor Mobile", esim.Untrusted.ConnectivityProvider.Value)
			require.Equal(t, SourceDevice, esim.Untrusted.ActiveProfile.Source)
			require.Equal(t, "2026-12-18T10:00:00Z", esim.ObservedAt)
			require.Equal(t, int32(2), calls.Load())
		})
	}
}
