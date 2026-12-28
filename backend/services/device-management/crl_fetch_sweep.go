// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"time"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
)

const (
	// Service constants, like the fleet expiry sweep's: no configuration key a pod of the previous
	// release would refuse. Each source's own interval is in its row.
	crlFetchSweepInterval = time.Minute
	crlFetchConcurrency   = 4
)

var CrlFetchSweep *core.PeriodicTask

// newCrlFetcher downloads through the instance's egress boundary. The address is the tenant's own,
// so it has the reach of the tenant's webhooks and of an anchor's own OCSP responder: no private,
// loopback, link-local or metadata address, except what the operator allowed.
func newCrlFetcher(infra mscfg.InfrastructureConfiguration) (*ocspclient.CRLFetcher, error) {
	guard, err := egress.FromConfig(infra.Egress)
	if err != nil {
		return nil, err
	}
	return ocspclient.NewCRLFetcher(ocspclient.NewHTTPClient(guard.Transport()), crlFetchConcurrency), nil
}

func initCrlFetchSweep() error {
	fetcher, err := newCrlFetcher(Microservice.InstanceConfiguration.Infrastructure)
	if err != nil {
		return err
	}
	Api.CrlFetcher = fetcher
	CrlFetchSweep = core.NewPeriodicTask(Microservice.FunctionalArea, "crl-fetch-sweep", crlFetchSweepInterval,
		Api.FetchDueRevocationLists, core.NewNoOpLifecycleCallbacks(),
		Microservice.NewPeriodicTaskMetrics("crl_fetch_sweep"), core.WithImmediateFirstPass())
	return CrlFetchSweep.Initialize(context.Background())
}
