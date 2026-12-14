// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"

	"github.com/devicechain-io/dc-notification-management/model"
)

func TestDeliverWithRetryStopsWhenTenantIsDeletedBetweenAttempts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		deleted   bool
		want      deliveryResult
		wantCalls int
	}{
		{"deleted", true, deliveryRefused, 1},
		{"live", false, deliveryOK, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fa := &fakeAdapter{failTimes: 1}
			n := testNotifier(map[string]ChannelAdapter{model.ChannelTypeSMTP: fa})
			n.TenantDeleted = func(tenant string) bool {
				return tenant == "acme" && tc.deleted && fa.calls > 0
			}
			d := delivery{channel: enabledChannel("smtp-1", model.ChannelTypeSMTP)}
			got := n.deliverWithRetry(deletedTenantCtx(), d, &RenderedNotification{})
			if got != tc.want || fa.calls != tc.wantCalls {
				t.Fatalf("result %v after %d calls, want %v after %d", got, fa.calls, tc.want, tc.wantCalls)
			}
		})
	}
}
