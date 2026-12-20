// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "golang.org/x/sys/unix"

// Linux ignores RLIMIT_CORE when handing a dump to a pipe.
func protectEnrollment() bool {
	return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) == nil
}

// A parent directory such as a 0711 /home can be entered but not listed.
const enrollmentSearch = unix.O_PATH
