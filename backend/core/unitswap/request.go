// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package unitswap

import "time"

// MaxRequestAge bounds how far ahead a request's deadline may be.
const MaxRequestAge = 30 * time.Second

// Request is one step of the replacement exchange, signed by device-management. Generation is zero
// for close and the committed Next generation for release. Target is the command-delivery pod it was
// signed for. Close and release are answered with the owner's Receipt. Settle asks which sends to the
// outgoing unit have not ended, under the claims activation it names, and is answered with Settled.
type Request struct {
	Binding
	Generation uint
	Target     string
	Deadline   time.Time
	// Epoch and Revision are set for settle only. A pod that predates settle refuses them.
	Epoch, Revision int64 `json:",omitempty"`
}

// Settled counts the sends to the outgoing unit that have not ended once its closure has committed.
// Pods are the UIDs of the pods that hold them. No send can start after a count of zero.
type Settled struct {
	Binding
	Epoch, Revision int64
	Open            int
	Pods            []string
}
