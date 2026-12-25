// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package handoffqual observes the claims handoff qualification's receiving
// peers and owner databases. It is used by disposable qualification drivers.
//
// Pattern: park a test worker at a selected checkpoint
// Use: Arm, ArmCheckpoint, Pause.Hit, Pause.Wait, Pause.Release
// Replaces: timed sleeps to guess whether an operation reached a fault boundary
// Example: backend/core/test/restarttest/restart.go waits for the selected checkpoint before killing a child
// Not for: production coordination or a worker that cannot stop on a cancelled Hit
package handoffqual
