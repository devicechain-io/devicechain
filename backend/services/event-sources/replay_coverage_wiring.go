// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-event-sources/coverage"
	"github.com/devicechain-io/dc-event-sources/presence"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/replaycoverage"
)

// Failed-event replay's coverage ledger, from event-sources' side (see package coverage for what
// a route is here and why every one is bypassable). While replay is locked off the client is nil,
// the hooks are nil, and nothing below calls, lists or waits on anything.
var (
	// CoverageRoutes is the route set buildEventSources wired, declared to the ledger for every
	// tenant before any source starts.
	CoverageRoutes []replaycoverage.Route
	// CoverageHooks makes the ledger calls; nil while replay is locked off.
	CoverageHooks *coverage.Hooks

	coverageClient *replaycoverage.Client
	coverageCancel context.CancelFunc
	// newCoverageHooks builds the hooks; a test replaces it to put a ledger of its own behind them.
	newCoverageHooks = func() *coverage.Hooks {
		if coverageClient == nil {
			return nil
		}
		infra := Microservice.InstanceConfiguration.Infrastructure
		tenants := presence.NewGraphQLTenantLister(servicePeers.Client(auth.TenantRead),
			infra.UserManagement.Endpoint().GraphQLURL(), Microservice.InstanceId)
		return coverage.New(coverageClient, tenants, CoverageRoutes)
	}
)

// useRecreateHook installs the hook the capture stream's migration runs before it recreates the
// stream; nil (replay locked) installs none. A test replaces it to see what is installed.
var useRecreateHook = func(hook messaging.RecreateHook) {
	if NatsManager != nil {
		NatsManager.UseRecreateHook(hook)
	}
}

// coverageStartupBound bounds the census that gates the sources' start.
const coverageStartupBound = 5 * time.Minute

func loadReplayCoverage() error {
	client, err := replaycoverage.LoadActivatedClient(Microservice.InstanceId)
	if err != nil {
		return fmt.Errorf("replay coverage: %w", err)
	}
	coverageClient = client
	return nil
}

// startEventSources starts every source, but only after the ledger holds this process's route
// set for every tenant: the configuration this process serves may differ from what the ledger
// last heard, and the census is what withdraws the proofs made against the old one. A census that
// fails stops the start (and so the service, which restarts and tries again).
func startEventSources(ctx context.Context) error {
	CoverageHooks = newCoverageHooks()
	useRecreateHook(CoverageHooks.RecreateHook())
	if CoverageHooks != nil {
		cctx, cancel := context.WithTimeout(ctx, coverageStartupBound)
		err := CoverageHooks.CensusNew(cctx)
		cancel()
		if err != nil {
			return fmt.Errorf("event sources not started: %w", err)
		}
	}
	for _, source := range EventSources {
		if err := source.Start(ctx); err != nil {
			return err
		}
	}
	if CoverageHooks != nil {
		runCtx, cancel := context.WithCancel(context.Background())
		coverageCancel = cancel
		go CoverageHooks.Run(runCtx, coverage.DefaultInterval)
	}
	return nil
}

func stopReplayCoverage() {
	if coverageCancel != nil {
		coverageCancel()
		coverageCancel = nil
	}
}
