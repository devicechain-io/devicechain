// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package brokerprobe

import "syscall"

// deniedErrnos are the socket errors that mean the network refused or could not route
// the connection. Windows reports them as Winsock codes, which the portable syscall
// constants do not match; the portable ones are kept so the classifier's table test
// reads the same on every platform.
var deniedErrnos = []error{
	syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH,
	syscall.Errno(10061), // WSAECONNREFUSED
	syscall.Errno(10065), // WSAEHOSTUNREACH
	syscall.Errno(10051), // WSAENETUNREACH
}
