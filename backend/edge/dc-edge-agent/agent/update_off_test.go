// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"os"
	"path/filepath"
	"testing"

	"devicechain.io/examples/ota-device/slotupdate"

	"github.com/devicechain-io/dc-edge-agent/config"
)

// GUARD: kills going back to the installed program when remote upgrades are turned off. Off means
// no new upgrade; the version that was installed and confirmed keeps running.
func TestTurningUpgradesOffKeepsTheConfirmedVersion(t *testing.T) {
	t.Setenv(slotupdate.SlotEnv, "")
	var cfg config.Configuration
	cfg.Local.StoreDir = t.TempDir()
	if MustSupervise(cfg) {
		t.Fatal("an agent that never had upgrades on needs no launcher")
	}
	root := filepath.Join(cfg.Local.StoreDir, "agent-update")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := slotupdate.SeedSlots(root, os.Args[0]); err != nil {
		t.Fatal(err)
	}
	if !MustSupervise(cfg) {
		t.Fatal("the confirmed version was abandoned")
	}
}
