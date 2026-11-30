// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package brokerprobe

import "syscall"

// deniedErrnos are the socket errors that mean the network refused or could not route
// the connection.
var deniedErrnos = []error{syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH}
