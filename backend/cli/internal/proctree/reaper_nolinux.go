// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix && !linux

package proctree

import "os/exec"

// reaper is Linux's (reaper_linux.go): there is no child subreaper here, and RunWith
// refuses Options.Sweep before it would be wanted (CanSweep).
type reaper struct{ running, complete bool }

func wrapInReaper(*exec.Cmd) (*reaper, error) { return nil, nil }

func (*reaper) started() {}

func (*reaper) close() {}

func (*reaper) finish() error { return nil }

func (*reaper) stop(int) {}
