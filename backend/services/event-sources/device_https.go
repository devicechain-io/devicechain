// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"

	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// DeviceHTTPSDirEnv names the directory holding the HTTPS device listener's certificate. The
// chart sets it from eventSources.deviceHttps. Unset, there is no listener. It is an environment
// variable and not a configuration key because a pod of an earlier release refuses a key it does
// not know.
const DeviceHTTPSDirEnv = "EVENT_SOURCES_DEVICE_HTTPS_DIR"

// deviceHTTPSPort is the chart's device-https container port.
const deviceHTTPSPort = 8443

// openDeviceHTTPS gives the source the HTTPS listener for client certificates when it is asked
// for. Asked for and impossible to check, it stops the start: there is no unchecked form of it.
// A second HTTP source would find the port taken and stop the start as well.
func openDeviceHTTPS(source *processor.HttpEventSource, getenv func(string) string, peers *svcclient.Peers) error {
	dir := getenv(DeviceHTTPSDirEnv)
	if dir == "" {
		return nil
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	if infra.ServiceAuth.Secret == "" || !infra.UserManagement.Endpoint().Configured() ||
		!infra.DeviceManagement.Endpoint().Configured() {
		return errors.New("the HTTPS device address needs the service secret and the user-management and device-management endpoints")
	}
	backend := credcheck.NewCertificateDM(peers.Client(auth.DeviceRead), infra.DeviceManagement.Endpoint().GraphQLURL())
	verifier, err := credcheck.New(backend, credcheck.Config{
		AcceptedTTL: processor.CertificateVerdictTTL,
		RejectedTTL: processor.CertificateVerdictTTL,
		Timeout:     processor.CertificateCheckTimeout,
		OnCall:      countCredentialCheck,
		OnSkip:      countCredentialSkip,
	})
	if err != nil {
		return err
	}
	return source.UseClientCertificates(&processor.CertificateListener{Port: deviceHTTPSPort, Dir: dir, Verifier: verifier})
}

func countCredentialCheck(outcome string) {
	if CredentialCheckCounter != nil {
		CredentialCheckCounter.WithLabelValues(outcome).Inc()
	}
}

func countCredentialSkip(reason string) {
	if CredentialCheckSkippedCounter != nil {
		CredentialCheckSkippedCounter.WithLabelValues(reason).Inc()
	}
}
