// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// dc-loadtest-soak is the L4 soak/spike endurance run: it drives a scenario through a
// fixed schedule of four phases (baseline, sustained, spike, recovery) with the live
// safety monitor watching throughout, then reconciles every accepted event by identity
// and waits for the live device state to catch up. Each phase records its boundaries and
// the load it achieved; a phase below its load floor fails the run. Exit 0: every
// invariant held. Exit 1: one failed. A run that could not be carried out exits non-zero
// with no report.
//
// Like dc-loadtest it is an untrusted external client: no service framework, no database,
// no service token.
package main

import (
	"context"
	"flag"
	"os"
	"strconv"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-simulator/internal/stopsig"
	"github.com/devicechain-io/dc-simulator/loadtest"
	"github.com/devicechain-io/dc-simulator/sim"
)

func main() {
	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stderr, TimeFormat: time.RFC3339})

	handshakePath := flag.String("handshake", envOr("DC_SIM_HANDSHAKE", ""),
		"path to the handshake JSON written by 'dcctl sim create' (or set DC_SIM_HANDSHAKE)")
	manifest := flag.String("manifest", envOr("DC_LOADTEST_MANIFEST", ""),
		"scenario id to drive (default: the handshake's manifestId, else devicepulse)")
	devices := flag.Int("devices", envIntOr("DC_LOADTEST_DEVICES", 0),
		"override the scenario's device count (0 keeps its own sizing)")
	emitInterval := flag.Duration("emit-interval", envDurationOr("DC_LOADTEST_EMIT_INTERVAL", 0),
		"the BASE emit cadence per device, which each phase's multiplier divides (0 keeps the 5s demo cadence)")
	concurrency := flag.Int("concurrency", envIntOr("DC_LOADTEST_CONCURRENCY", 0),
		"max emits in flight per tick (0 derives it from the device count); size it for the spike")
	phases := flag.String("phases", envOr("DC_LOADTEST_SOAK_PHASES", loadtest.DefaultSoakPhases),
		"the schedule: baseline, sustained, spike, recovery, each name=duration@multiplier of the base rate")
	loadFloor := flag.Float64("load-floor", envFloatOr("DC_LOADTEST_SOAK_LOAD_FLOOR", loadtest.DefaultSoakLoadFloor),
		"share (0,1] of each phase's planned events it must accept; below it the run fails")
	minAccepted := flag.Int64("min-accepted", int64(envIntOr("DC_LOADTEST_MIN_ACCEPTED", loadtest.DefaultMinAccepted)),
		"floor of accepted events over the whole run")
	cohort := flag.Int("cohort", envIntOr("DC_LOADTEST_COHORT", loadtest.DefaultMonitorCohort),
		"number of devices the live safety monitor watches")
	quiesceTimeout := flag.Duration("quiesce-timeout", envDurationOr("DC_LOADTEST_QUIESCE_TIMEOUT", loadtest.DefaultQuiesceTimeout),
		"max time to wait for the persisted count to settle after recovery")
	quiesceSettle := flag.Duration("quiesce-settle", envDurationOr("DC_LOADTEST_QUIESCE_SETTLE", loadtest.DefaultQuiesceSettle),
		"how long to keep watching the count after it reaches the target")
	stateTimeout := flag.Duration("state-timeout", envDurationOr("DC_LOADTEST_STATE_TIMEOUT", loadtest.DefaultStateTimeout),
		"how long after recovery the live device state may take to catch up (must be positive)")
	reportPath := flag.String("report", envOr("DC_LOADTEST_REPORT", ""),
		"write the JSON report to this path (the summary is printed to stderr)")
	flag.Parse()

	if *handshakePath == "" {
		log.Fatal().Msg("--handshake (or DC_SIM_HANDSHAKE) is required")
	}
	schedule, err := loadtest.ParseSoakPhases(*phases)
	if err != nil {
		log.Fatal().Err(err).Msg("--phases")
	}
	hs, err := sim.LoadHandshake(*handshakePath)
	if err != nil {
		log.Fatal().Err(err).Msg("load handshake")
	}
	manifestId := *manifest
	if manifestId == "" {
		manifestId = hs.ManifestId
	}
	if manifestId == "" {
		manifestId = "devicepulse"
	}

	profile := loadtest.SoakProfile{
		Profile: loadtest.Profile{
			Manifest:       manifestId,
			Seed:           hs.Seed,
			Devices:        *devices,
			EmitInterval:   *emitInterval,
			Concurrency:    *concurrency,
			MinAccepted:    *minAccepted,
			QuiesceTimeout: *quiesceTimeout,
			QuiesceSettle:  *quiesceSettle,
			StateTimeout:   *stateTimeout,
		},
		Phases:        schedule,
		LoadFloor:     *loadFloor,
		MonitorCohort: *cohort,
	}

	ctx, cancel, stop := stopsig.Notify(context.Background())
	defer cancel()

	log.Info().Str("tenant", hs.Tenant).Str("manifest", manifestId).Int("devices", *devices).
		Str("phases", *phases).Msg("soak starting")

	report, err := loadtest.RunSoak(ctx, hs, profile)
	if err != nil {
		if code, ok := stop.ExitCode(); ok {
			log.Warn().Err(err).Int("exit", code).Msg("soak stopped by a signal: no verdict")
			os.Exit(code)
		}
		log.Fatal().Err(err).Msg("soak failed to run")
	}
	if *reportPath != "" {
		data, jerr := report.JSON()
		if jerr != nil {
			log.Fatal().Err(jerr).Msg("render report")
		}
		if werr := os.WriteFile(*reportPath, append(data, '\n'), 0o644); werr != nil {
			log.Fatal().Err(werr).Str("path", *reportPath).Msg("write report")
		}
		log.Info().Str("path", *reportPath).Msg("wrote JSON report")
	}
	os.Stderr.WriteString("\n" + report.Human() + "\n")
	if !report.Passed() {
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

// The env readers FAIL on a malformed value rather than falling back: a soak must run the
// schedule it was told.
func envIntOr(key string, fallback int) int {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		log.Fatal().Str(key, v).Msg("not an integer")
	}
	return n
}

func envFloatOr(key string, fallback float64) float64 {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		log.Fatal().Str(key, v).Msg("not a number")
	}
	return f
}

func envDurationOr(key string, fallback time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok || v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		log.Fatal().Str(key, v).Msg("not a duration (want e.g. 200ms, 5s)")
	}
	return d
}
