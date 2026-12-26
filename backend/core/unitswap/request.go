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
	// The rest is for settle only, and a pod that predates settle refuses it. Epoch and Revision are
	// zero for a tenant that does not enforce claims. DeviceToken finds the commands and sends that
	// were stored without a device ID.
	Epoch, Revision int64  `json:",omitempty"`
	DeviceToken     string `json:",omitempty"`
}

// Settled counts the sends to the outgoing unit that have not ended once its closure has committed.
// Pods are the UIDs of the pods that hold them. No send can start after a count of zero.
// Update-management names each one in Updates instead.
type Settled struct {
	Binding
	Epoch, Revision int64
	Open            int
	Pods            []string
	Updates         []OpenUpdate `json:",omitempty"`
}

// OpenUpdate is a firmware publication to the outgoing unit whose end is not proven. Live means that
// nothing shows that the process which holds it has ended, so it can still send.
type OpenUpdate struct {
	Ticket, PodUID string
	Live           bool `json:",omitempty"`
}
