// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

// Asked for with nobody to check a certificate, the HTTPS device address stops the start. It has
// no unchecked form, unlike the checks of the plain address.
func TestDeviceHTTPSNeedsItsCheck(t *testing.T) {
	sealingFixture(t)
	infra := &Microservice.InstanceConfiguration.Infrastructure
	saved := *infra
	t.Cleanup(func() { *infra = saved })
	open := func(dir string) error {
		return openDeviceHTTPS(&processor.HttpEventSource{}, func(string) string { return dir }, svcclient.NewPeers(*infra, "event-sources"))
	}
	infra.ServiceAuth.Secret = t.Name()
	infra.UserManagement = config.UserManagementConfiguration{Hostname: "user-management", Port: 8080}
	infra.DeviceManagement = config.DeviceManagementConfiguration{Hostname: "device-management", Port: 8080}
	require.NoError(t, open("/certs"))
	complete := *infra
	for _, missing := range []func(){
		func() { infra.ServiceAuth.Secret = "" },
		func() { infra.UserManagement = config.UserManagementConfiguration{} },
		func() { infra.DeviceManagement = config.DeviceManagementConfiguration{} },
	} {
		missing()
		require.NoError(t, open(""), "not asked for")
		require.Error(t, open("/certs"))
		*infra = complete
	}
}
