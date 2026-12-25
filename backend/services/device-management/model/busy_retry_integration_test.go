// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// busyRetryAttempts bounds retryWhileBusy: a device that stays busy through all of them is a
// failure the test reports, not a pass.
const busyRetryAttempts = 40

// isBusyRefusal reports whether err is one of the typed refusals a writer gets when device-first
// writers held its rows through every bounded attempt. Each is a retryable refusal of a
// transaction that rolled back: nothing was written, and the same request may succeed when
// repeated. It matches on type, never on message text; a deadlock (40P01), any other database
// error and every domain refusal are not busy.
func isBusyRefusal(err error) bool {
	var busy *DeviceBusyError
	var stale *rdb.StaleWriteError
	return errors.As(err, &busy) || errors.As(err, &stale) ||
		errors.Is(err, ErrProvisioningBusy) ||
		errors.Is(err, errDevicesBusy) || errors.Is(err, errDeviceBusy) || errors.Is(err, errDeviceOfTypeBusy)
}

// retryWhileBusy repeats op while it is refused as busy, as a client would, up to
// busyRetryAttempts times. It returns the first outcome that is not a busy refusal, or the last
// busy refusal once the attempts run out, so a test that demands success still fails then.
func retryWhileBusy(op func() error) error {
	var err error
	for attempt := 0; attempt < busyRetryAttempts; attempt++ {
		if err = op(); !isBusyRefusal(err) {
			return err
		}
		time.Sleep(time.Duration(1+attempt%10) * 2 * time.Millisecond)
	}
	return err
}
