// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/devicechain-io/dc-event-sources/coverage"
	"github.com/devicechain-io/dc-event-sources/presence"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/rs/zerolog/log"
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

// coverageStartupBound bounds the census taken before the sources start. A ledger that does not
// answer within it holds the sources back no longer: they start, and the tenants it did not
// confirm are blocked for replay on this replica until the renewal pass censuses them.
const coverageStartupBound = 30 * time.Second

// coverageDepartBound bounds the departure at shutdown. It never takes more than half of what the
// shutdown has left: the broker teardown after it must still run, and a replica that could not
// depart is only held by the ledger until its lease runs out.
const coverageDepartBound = 15 * time.Second

// loadActivatedCoverageClient is replaycoverage.LoadActivatedClient; a test replaces it to see
// whether it was reached.
var loadActivatedCoverageClient = replaycoverage.LoadActivatedClient

// loadReplayCoverage loads the coverage client, or none: while replay is locked off, and while
// the instance has failed-event replay turned off, whatever is mounted. event-management serves
// no coverage listener on such an instance, so a client would only spend the sources' start
// waiting on a census nothing answers.
func loadReplayCoverage() error {
	coverageClient = nil
	if !Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay {
		if os.Getenv(replaycoverage.EnvEndpoint) != "" || os.Getenv(replaycoverage.EnvIdentityDir) != "" {
			log.Info().Msg("Ignoring replay coverage settings: failed-event replay is turned off on this instance")
		}
		return nil
	}
	client, err := loadActivatedCoverageClient(Microservice.InstanceId)
	if err != nil {
		return fmt.Errorf("replay coverage: %w", err)
	}
	coverageClient = client
	return nil
}

// startEventSources starts every source, after a bounded attempt to give the ledger this
// replica's route set for every tenant: the configuration this process serves may differ from
// what the ledger last heard, and the census is what withdraws the proofs made against the old
// one. A census that fails is logged and leaves the sources to start: coverage is a judgement
// about replay, and must never take ordinary ingest down with it.
func startEventSources(ctx context.Context) error {
	CoverageHooks = newCoverageHooks()
	useRecreateHook(CoverageHooks.RecreateHook())
	if CoverageHooks != nil {
		cctx, cancel := context.WithTimeout(ctx, coverageStartupBound)
		err := CoverageHooks.Census(cctx, 0)
		cancel()
		if err != nil {
			log.Warn().Err(err).Msg("The replay coverage census did not complete before the event sources start. " +
				"They start anyway; the tenants it did not confirm are blocked for replay on this replica until a later census succeeds")
		}
	}
	for _, source := range EventSources {
		if err := source.Start(ctx); err != nil {
			return err
		}
	}
	if CoverageHooks != nil {
		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		coverageCancel = func() {
			cancel()
			<-done
		}
		// The goroutine runs the hooks as they are now, not whatever the package variable holds
		// later.
		hooks := CoverageHooks
		go func() {
			defer close(done)
			hooks.Run(runCtx, replaycoverage.RenewEvery, coverage.RetryEvery)
		}()
	}
	return nil
}

// stopReplayCoverage ends the renewal pass and waits for it, so no census is in flight when the
// sources stop. Call it before the sources stop; departReplayCoverage runs after.
func stopReplayCoverage() {
	if coverageCancel != nil {
		coverageCancel()
		coverageCancel = nil
	}
}

// departReplayCoverage withdraws this replica's census for every tenant. Call it only after every
// source has stopped: the routes it declared are then no longer served by it.
func departReplayCoverage(ctx context.Context) {
	if CoverageHooks == nil {
		return
	}
	CoverageHooks.Depart(departContext(ctx))
}

// departContext is the departure's share of the shutdown: coverageDepartBound, or half of the
// time left before ctx's deadline when that is less. It does not inherit ctx's cancellation
// before then (a shutdown cancels its context as it goes), and it is already done when ctx is.
func departContext(ctx context.Context) context.Context {
	bound := coverageDepartBound
	if deadline, ok := ctx.Deadline(); ok {
		bound = min(bound, time.Until(deadline)/2)
	}
	if ctx.Err() != nil {
		bound = 0
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bound)
	context.AfterFunc(dctx, cancel)
	return dctx
}
