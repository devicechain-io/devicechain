// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-command-delivery/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// TestControlEvidenceIsWiredWithTheGates: the service's own wiring gives the store an evidence
// reader that reaches device-management under a token carrying device:read and nothing newer (a
// user-management replica of the previous release refuses to mint an authority it does not know,
// and this must not be the call that finds out), and names this service as the writer of the
// effects it initiates itself.
func TestControlEvidenceIsWiredWithTheGates(t *testing.T) {
	var mu sync.Mutex
	var minted []auth.ServiceTokenRequest
	var asked []string
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == auth.ServiceTokenPath {
			var request auth.ServiceTokenRequest
			_ = json.NewDecoder(r.Body).Decode(&request)
			minted = append(minted, request)
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "svc-token", ExpiresAt: 1 << 40})
			return
		}
		var body struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body.Query)
		_, _ = w.Write([]byte(`{"data":{"controlAdmission":{"claimGeneration":"9","enforced":false,"entries":[
			{"deviceToken":"device","state":"EVALUATED","outcome":"WOULD_REFUSE","wouldRefuseCode":"CONTROL_HOLD"}]}}}`))
	}))
	defer peer.Close()
	addr := peer.Listener.Addr().(*net.TCPAddr)
	infra := fullInfra()
	infra.UserManagement.Hostname = addr.IP.String()
	infra.UserManagement.Port = 1 // The public listener must never receive the mint.
	infra.UserManagement.InternalPort = uint32(addr.Port)
	infra.DeviceManagement.Hostname, infra.DeviceManagement.Port = addr.IP.String(), uint32(addr.Port)
	prevApi := Api
	t.Cleanup(func() { Api = prevApi })
	Api = &model.Api{}
	wireDeviceManagementGates(infra, svcclient.NewPeers(infra, "command-delivery"))

	require.NotNil(t, Api.ControlEvidence, "the evidence reader is not wired")
	require.Equal(t, "service:command-delivery", Api.ServiceWriter)
	require.NoError(t, control.Stamp{Class: control.ClassSchedule, Writer: Api.ServiceWriter}.Validate())

	got, err := Api.ControlEvidence.ReadControlEvidence(core.WithTenant(context.Background(), "tenant"),
		[]string{"device"}, "reboot", model.ControlEffect{Class: control.ClassSchedule, Kind: control.KindBulk, Writer: Api.ServiceWriter})
	require.NoError(t, err)
	require.Equal(t, map[string]model.ControlEvidence{"device": {WouldRefuse: "CONTROL_HOLD", Generation: 9}}, got.Evidence)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, asked, 1)
	require.Contains(t, asked[0], "controlAdmission")
	require.Len(t, minted, 1)
	require.Equal(t, "command-delivery", minted[0].Subject)
	require.Equal(t, []string{string(auth.DeviceRead)}, minted[0].Authorities)
}

// TestControlEvidenceIsNotWiredWithoutTheGates: with no service secret, or no device-management
// endpoint, there is nobody to ask. The reader stays nil, which records no evidence and changes
// nothing else.
func TestControlEvidenceIsNotWiredWithoutTheGates(t *testing.T) {
	prevApi := Api
	t.Cleanup(func() { Api = prevApi })

	noSecret := fullInfra()
	noSecret.DeviceManagement.Hostname, noSecret.DeviceManagement.Port = "device-management", 8080
	noSecret.ServiceAuth.Secret = ""
	Api = &model.Api{}
	wireDeviceManagementGates(noSecret, svcclient.NewPeers(noSecret, "command-delivery"))
	require.Nil(t, Api.ControlEvidence)

	noEndpoint := fullInfra()
	noEndpoint.DeviceManagement.Hostname, noEndpoint.DeviceManagement.Port = "", 0
	Api = &model.Api{}
	wireDeviceManagementGates(noEndpoint, svcclient.NewPeers(noEndpoint, "command-delivery"))
	require.Nil(t, Api.ControlEvidence)
}

func TestBrokerWiringOff(t *testing.T) {
	require.False(t, control.Enforced)
	before, beforeApi := CommandDeliveryProcessor, Api
	t.Cleanup(func() { CommandDeliveryProcessor, Api = before, beforeApi })
	CommandDeliveryProcessor, Api = &processor.CommandDeliveryProcessor{}, &model.Api{}
	require.NoError(t, wireBrokerDispatch(), "no dependencies installed")
	require.Nil(t, CommandDeliveryProcessor.BrokerHandoff, "with enforcement off nothing is built or installed")
}
