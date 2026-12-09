// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"net/http"
	"os"

	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/readingquota"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog/log"
)

// The replay coverage listener: the route owners' authenticated way to the coverage ledger
// (core/replaycoverage). Its address and its authority mount (server identity plus the owner
// authority) are workload settings of their own, never keys in a shared configuration document,
// and like the reading-quota listener it is neither built nor started while failed-event replay
// is locked off. Nor is it while the instance has failed-event replay turned off: coverage is
// replay's, and an instance that does not replay serves no part of it, whatever is mounted.
const (
	envReplayCoverageListen       = "DC_REPLAY_COVERAGE_LISTEN"
	envReplayCoverageAuthorityDir = "DC_REPLAY_COVERAGE_AUTHORITY_DIR"
)

var replayCoverageServer *http.Server

// requireReplayActivation is the replay lock; a test lifts it to reach the gates behind it.
var requireReplayActivation = readingquota.RequireReplayActivation

// configureReplayCoverage builds the listener when its settings are present, replay can be
// activated, and enabled (the instance's failed-event replay setting) is on.
func configureReplayCoverage(peers *svcclient.Peers, enabled bool) error {
	replayCoverageServer = nil
	addr, dir := os.Getenv(envReplayCoverageListen), os.Getenv(envReplayCoverageAuthorityDir)
	if addr == "" && dir == "" {
		return nil
	}
	if !enabled {
		log.Info().Msg("Ignoring replay coverage listener settings: failed-event replay is turned off on this instance")
		return nil
	}
	if err := requireReplayActivation(); err != nil {
		log.Info().Msg("Ignoring replay coverage listener settings until failed-event replay is activated")
		return nil
	}
	if addr == "" || dir == "" {
		return errors.New("replay coverage requires a listener and a mounted owner authority")
	}
	tlsConfig, err := rc.LoadServerTLS(dir)
	if err != nil {
		return err
	}
	seam, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		return err
	}
	// The directory itself, not one of its readings: the listener needs both (rc.Tenants).
	directory := governance.NewTenantLifecycleResolver(seam.Client, seam.URL)
	replayCoverageServer, err = processor.NewReplayCoverageServer(addr, Microservice.InstanceId, tlsConfig, Api, directory)
	return err
}

func startReplayCoverage() error {
	server := replayCoverageServer
	if server == nil {
		return nil
	}
	listener, err := rc.Listen(server)
	if err != nil {
		return err
	}
	go func() {
		if err := server.ServeTLS(listener, "", ""); !errors.Is(err, http.ErrServerClosed) {
			log.Error().Err(err).Msg("Replay coverage listener stopped")
		}
	}()
	return nil
}
