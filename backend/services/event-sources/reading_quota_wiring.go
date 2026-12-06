// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"

	"github.com/devicechain-io/dc-event-sources/credcheck"
	"github.com/devicechain-io/dc-event-sources/integration"
	"github.com/devicechain-io/dc-event-sources/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/readingquota"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

var readingPublisher *readingquota.Publisher

func loadReadingPublisher() error {
	publisher, err := readingquota.LoadActivatedPublisher(Microservice.InstanceId)
	readingPublisher = publisher
	return err
}

func quotaHTTPBinding(peers *svcclient.Peers) processor.CredentialVerifier {
	infra := Microservice.InstanceConfiguration.Infrastructure
	if infra.ServiceAuth.Secret == "" || !infra.UserManagement.Endpoint().Configured() ||
		!infra.DeviceManagement.Endpoint().Configured() {
		return nil
	}
	// DeviceDecoder authenticates the tenant, device and credential even on
	// instances whose ordinary HTTP credential check uses AuthModeDisabled.
	backend := integration.NewDM(peers.Client(auth.DeviceRead), infra.DeviceManagement.Endpoint().GraphQLURL())
	return httpQuotaBinding{plans: integration.NewDeviceDecoders(backend, integration.DeviceDecoderConfig{})}
}

type httpQuotaBinding struct{ plans *integration.DeviceDecoders }

func (v httpQuotaBinding) Verify(ctx context.Context, tenant string, p credcheck.Presented) credcheck.Verdict {
	if p.Device == "" {
		return credcheck.Unknown
	}
	cred := integration.DeviceCredential{Type: p.Type, ID: p.Id}
	if p.Secret != "" {
		cred.Secret = &p.Secret
	}
	result, err := v.plans.Lookup(ctx, tenant, p.Device, cred)
	if err != nil || result.Stale {
		return credcheck.Unknown
	}
	if result.Authenticated {
		return credcheck.Accepted
	}
	return credcheck.Rejected
}
