// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitswap

import "time"

// MaxRequestAge bounds how far ahead a request's deadline may be.
const MaxRequestAge = 30 * time.Second

// Request is one step of the replacement exchange, signed by device-management. Generation is zero
// for close and the committed Next generation for release. Target is the command-delivery pod it was
// signed for. The answer is the owner's Receipt.
type Request struct {
	Binding
	Generation uint
	Target     string
	Deadline   time.Time
}
