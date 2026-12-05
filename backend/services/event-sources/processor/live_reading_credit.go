// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import "github.com/devicechain-io/dc-event-sources/model"

// LiveReadingSpend spends local credits from an authority-bound reservation.
// It has no control-plane or broker dependency on the publish goroutine.
type LiveReadingSpend func(tenant, source string, readings int) bool

func (s LiveReadingSpend) bind(event *model.UnresolvedEvent, tenant, source string, readings int) {
	if s != nil && readings > 0 {
		event.LiveReadingCredit = func() bool { return s(tenant, source, readings) }
		event.LiveReadingUnits = readings
	}
}
