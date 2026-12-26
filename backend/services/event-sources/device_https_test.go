// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/devicechain-io/dc-event-sources/credcheck"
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

type slowTenant struct {
	arrived chan struct{}
	release chan struct{}
}

func (s *slowTenant) Check(_ context.Context, tenant string, p credcheck.Presented) (bool, error) {
	if tenant == "slow" && p.Id != "one-more" {
		s.arrived <- struct{}{}
		<-s.release
	}
	return p.Device == "d" && p.Id == "good", nil
}

// Attack: a stranger sends one tenant many certificates of its own, or one device's certificate for
// many wrong devices, to have the checks of valid certificates refused for want of an answer.
func TestCertificateChecksOfAStrangerDoNotRefuseAValidOne(t *testing.T) {
	dm := &slowTenant{arrived: make(chan struct{}, certificateChecks), release: make(chan struct{})}
	v, err := newCertificateVerifier(dm)
	require.NoError(t, err)
	ask := func(tenant, device, cert string) credcheck.Verdict {
		return v.Verify(context.Background(), tenant, credcheck.Presented{Device: device, Id: cert})
	}

	var asking sync.WaitGroup
	defer asking.Wait()
	defer close(dm.release)
	share := certificateChecks / 4
	for i := 0; i < share; i++ {
		asking.Add(1)
		go func() { defer asking.Done(); ask("slow", "d", fmt.Sprintf("own-%d", i)) }()
		<-dm.arrived
	}
	require.Equal(t, credcheck.Unknown, ask("slow", "d", "one-more"), "a tenant has its share")

	for i := 0; i < 20; i++ {
		require.Equal(t, credcheck.Rejected, ask("acme", "d", fmt.Sprintf("own-%d", i)))
		require.Equal(t, credcheck.Rejected, ask("acme", fmt.Sprintf("other-%d", i), "good"))
	}
	require.Equal(t, credcheck.Accepted, ask("acme", "d", "good"))
}
