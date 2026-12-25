// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
)

var updatePod = Writer{Name: "um", UID: "um", IP: "127.0.0.3", ContainerID: "c", ExpectedArea: true, Trusted: true}

func TestScannerKeepsFirmwareEvidenceAndNeverBlocksOnIt(t *testing.T) {
	var down bool
	peer := queryFunc(func(_ context.Context, url, tenant, _ string, vars map[string]any, out any) error {
		if !strings.Contains(url, updatePod.IP) || down {
			return errors.New("unreachable")
		}
		reply := cj.ReadinessEvidence{Tenant: tenant, WriterUID: updatePod.UID, WriterProtocol: cj.WriterProtocol, CanEnforce: true}
		if vars["probe"] == false {
			reply.Floor = "0"
		}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": reply})
		require.NoError(t, err)
		return json.Unmarshal(data, out)
	})
	writers := map[string][]Writer{cj.UpdateManagement: {updatePod}}
	scan := NewScanner(peer, issueTestToken, func(context.Context) (map[string][]Writer, error) { return writers, nil },
		config.ServiceEndpoint{Port: 8080}, config.ServiceEndpoint{Port: 8080})

	census := scan(t.Context(), "acme", "1")
	require.Equal(t, "acme", census.Evidence[cj.UpdateManagement].Tenant)
	require.NotNil(t, census.IssuerFloor, "a floor of zero is a floor")
	require.Zero(t, *census.IssuerFloor)

	down = true
	census = scan(t.Context(), "acme", "1")
	require.NotContains(t, census.Evidence, cj.UpdateManagement)
	require.Nil(t, census.IssuerFloor)
	for _, b := range census.Blockers {
		require.NotEqual(t, cj.UpdateManagement, b.Area)
	}
}

func TestFirmwareRouteIsAskedOfUpdateManagement(t *testing.T) {
	var asked []string
	other := RouteControls(func(_ context.Context, _ Census, area string, _ cj.RouteControl) ([]cj.RouteState, error) {
		asked = append(asked, area)
		return nil, nil
	})
	peer := queryFunc(func(_ context.Context, url, _, _ string, vars map[string]any, out any) error {
		require.Equal(t, "http://127.0.0.3:8080/graphql", url)
		require.Equal(t, cj.RouteClose, vars["verb"])
		return json.Unmarshal([]byte(`{"controlFirmwareRoute":{"state":"CLOSED","note":"draining","since":"2026-01-02T03:04:05Z"}}`), out)
	})
	routes := WithFirmwareRoute(other, peer, issueTestToken, config.ServiceEndpoint{Port: 8080})
	q := cj.RouteControl{Verb: cj.RouteClose, Tenant: "acme"}
	installed := Census{Writers: map[string][]Writer{cj.UpdateManagement: {updatePod}}}

	got, err := routes(t.Context(), installed, cj.UpdateManagement, q)
	require.NoError(t, err)
	require.Equal(t, []cj.RouteState{{Route: "OTA", State: "CLOSED", Note: "draining", Since: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}}, got)

	got, err = routes(t.Context(), Census{}, cj.UpdateManagement, q)
	require.NoError(t, err)
	require.Empty(t, got, "an instance without the area has no firmware route")

	unverified := updatePod
	unverified.Trusted = false
	_, err = routes(t.Context(), Census{Writers: map[string][]Writer{cj.UpdateManagement: {unverified}}}, cj.UpdateManagement, q)
	require.Error(t, err)

	_, err = routes(t.Context(), installed, cj.CommandDelivery, q)
	require.NoError(t, err)
	require.Equal(t, []string{cj.CommandDelivery}, asked)
}
