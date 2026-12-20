// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/devicechain-io/dc-simulator/sim"
)

func runDroneRace(hs *sim.Handshake, driver sim.Sim, load sim.Load, start time.Time, output string) error {
	if output == "" {
		return fmt.Errorf("--race-output is required for drone-race")
	}
	rt, err := sim.NewRuntime(hs, load, sim.DeviceCount(driver.Manifest()))
	if err != nil {
		return err
	}
	if err := os.Mkdir(output, 0o700); err != nil {
		return fmt.Errorf("create race output directory: %w", err)
	}
	telemetry, err := os.Create(filepath.Join(output, "telemetry.ndjson"))
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	truth, runErr := sim.RunDroneRace(ctx, driver, rt, start, telemetry)
	if err := errors.Join(runErr, telemetry.Close()); err != nil {
		return err
	}
	data, err := json.MarshalIndent(truth, "", "  ")
	if err != nil {
		return err
	}
	pending := filepath.Join(output, ".truth.json.tmp")
	defer os.Remove(pending)
	if err := os.WriteFile(pending, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(pending, filepath.Join(output, "truth.json"))
}
