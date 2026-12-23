// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
)

// closedRoute is a tenant policy whose MQTT5 route is closed for one tenant.
type closedRoute struct {
	tenant string
	checks int
}

func (r *closedRoute) CheckMQTT5Session(ctx context.Context) error {
	r.checks++
	if tenant, _ := core.TenantFromContext(ctx); tenant == r.tenant {
		return model.ErrDeviceRouteExcluded
	}
	return nil
}

func (r *closedRoute) DownlinkMode(context.Context) (control.Mode, error) {
	return control.ModeShadow, nil
}

func (r *closedRoute) DeviceTokenQuarantineStatus(context.Context, string) (*model.DeviceTokenTombstone, *model.TokenQuarantinedError, error) {
	return nil, nil, nil
}

// A CONNECT for a tenant whose MQTT5 route is closed gets no grant from a build that can enforce.
// This build asks nothing and grants it, as before.
func TestMQTT5ConnectDoorRefusesAClosedRoute(t *testing.T) {
	r, _ := newTestResponder(t, func(context.Context, *model.PresentedCredential) (*model.Device, error) {
		device := &model.Device{}
		device.Token = "sensor-001"
		return device, nil
	})
	req := testRequest(t, "acme-corp:token", "")
	ask := func(route *closedRoute) frontendAuthReply {
		return r.authorizeFrontend(t.Context(), messaging.MQTT5DoorRequest{
			Username: req.ConnectOptions.Username, ClientID: testClientID, UserNkey: req.UserNkey}, route)
	}
	require.False(t, sessionExclusionRequired, "this build cannot enforce")
	dormant := &closedRoute{tenant: "acme-corp"}
	require.NotEmpty(t, ask(dormant).JWT)
	require.Zero(t, dormant.checks, "a build that cannot enforce read the route")

	sessionExclusionRequired = true
	t.Cleanup(func() { sessionExclusionRequired = control.Enforced })
	reply := ask(&closedRoute{tenant: "acme-corp"})
	require.Equal(t, genericAuthFailure, reply.Error)
	require.Empty(t, reply.JWT)
	require.NotEmpty(t, ask(&closedRoute{tenant: "peer"}).JWT, "another tenant's closure refused this one")
}
