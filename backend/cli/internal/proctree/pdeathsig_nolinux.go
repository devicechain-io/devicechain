// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix && !linux

package proctree

import "os/exec"

// armParentDeath does nothing off Linux: there is no parent-death signal to ask for
// (see pdeathsig_linux.go for what Linux gets and what it does not cover).
func armParentDeath(*exec.Cmd) (release func()) { return func() {} }
