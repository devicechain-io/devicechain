// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix && !linux

package bootstrap

import "golang.org/x/sys/unix"

func protectEnrollment() bool {
	return unix.Setrlimit(unix.RLIMIT_CORE, &unix.Rlimit{}) == nil
}

const enrollmentSearch = unix.O_RDONLY
