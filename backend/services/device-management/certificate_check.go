// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/devicechain-io/dc-device-management/processor"
)

// certificateChecker is the auth callout responder, for checkDeviceCertificate. GraphQL is served
// before the responder is built, and not at all by an instance whose broker runs no callout.
var certificateChecker atomic.Pointer[processor.CalloutResponder]

func checkDeviceCertificate(ctx context.Context, tenant string, device *string, certificates []string) (bool, error) {
	responder := certificateChecker.Load()
	if responder == nil {
		return false, errors.New("device certificates cannot be checked: device sign-in at the broker is not running")
	}
	return responder.CheckDeviceCertificate(ctx, tenant, device, certificates)
}
