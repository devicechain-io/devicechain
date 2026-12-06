// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// LiveReadingSpend spends local credits from an authority-bound reservation.
// The publisher's bounded control workers acquire the reservations.
type LiveReadingSpend func(tenant, source string, readings int) error

func (s LiveReadingSpend) bind(event *model.UnresolvedEvent, tenant, source string, readings int) {
	if s != nil && readings > 0 {
		if event.ReadingAdmission == nil {
			event.ReadingAdmission = new(messaging.ReadingAdmission)
		}
		event.LiveReadingCredit = func() error {
			return event.ReadingAdmission.Debit(func() error { return messaging.LiveReadingResult(s(tenant, source, readings)) })
		}
		event.LiveReadingUnits = readings
	}
}
