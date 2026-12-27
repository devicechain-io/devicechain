// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package slotupdate is the reference device's updater for a program that lives in another module.
// The edge agent updates itself with it, so there is one implementation of the device's side of a
// signed update: this one.
package slotupdate

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"devicechain.io/examples/ota-device/internal/boot"
	"devicechain.io/examples/ota-device/internal/device"
	"devicechain.io/examples/ota-device/internal/fsutil"
	"devicechain.io/examples/ota-device/internal/verify"
)

type (
	Config     = device.Config
	Updater    = device.Agent
	Supervisor = boot.Supervisor
	Identity   = verify.Identity
	TrustSet   = verify.TrustSet
)

// ExitReboot is the exit status by which the program asks the launcher to start the new image.
const ExitReboot = boot.ExitReboot

// The launcher tells the program which slot it runs from in these environment variables.
const (
	SlotEnv = "OTA_SLOT"
	RootEnv = "OTA_ROOT"
)

var (
	New           = device.New
	NewHTTPClient = device.NewHTTPClient
	LoadTrust     = verify.LoadTrust
	ProcessRunner = boot.ProcessRunner
)

// SeedSlots makes the slots under root usable by a launcher installed as the program base. When
// base is not the program the slots were made from (a first start, or somebody installed another
// version by hand), or the slots cannot be used, base goes into slot a and becomes the confirmed
// version. The record of an update in progress is left alone: the program reports how it ended.
func SeedSlots(root, base string) (seeded bool, err error) {
	digest, _, err := verify.FileDigest(base)
	if err != nil {
		return false, err
	}
	marker := filepath.Join(root, "base.sha256")
	if held, err := os.ReadFile(marker); err == nil && string(held) == digest && slotsUsable(root) {
		return false, nil
	}
	if err := os.MkdirAll(boot.SlotDir(root, boot.SlotA), 0o700); err != nil {
		return false, err
	}
	// The marker goes first and comes back last, so a power cut anywhere between seeds again.
	for _, p := range []string{marker, boot.RollbackPath(root)} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	if err := installImage(base, boot.ImagePath(root, boot.SlotA)); err != nil {
		return false, fmt.Errorf("install %s into slot a: %w", base, err)
	}
	if err := boot.Save(root, boot.State{Confirmed: boot.SlotA}); err != nil {
		return false, err
	}
	return true, fsutil.WriteFileAtomic(marker, []byte(digest), 0o600)
}

// Seeded reports whether root holds slots that a launcher has used before.
func Seeded(root string) bool { return slotsUsable(root) }

// DropPending forgets an installed version that has not confirmed itself.
func DropPending(root string) error {
	st, _, err := boot.Load(root)
	if err != nil || st.Pending == "" {
		return err
	}
	return boot.Save(root, boot.State{Confirmed: st.Confirmed})
}

func slotsUsable(root string) bool {
	st, _, err := boot.Load(root)
	if err != nil {
		return false
	}
	_, err = os.Stat(boot.ImagePath(root, st.Confirmed))
	return err == nil
}

func installImage(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".new"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	return fsutil.SyncDir(filepath.Dir(to))
}
