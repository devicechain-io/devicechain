// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsNotificationManagement = tableSweepArea{
	exemptions: map[string]string{
		"notification-management.notification_deferrals": "a page HELD by a policy's quiet hours. The only " +
			"writer is DeferNotifications, called by the policy notifier when an ALARM state change arrives " +
			"inside a quiet stretch, and the row is deleted when it is released. No alarm is raised in a " +
			"profile without rules (see device-management.alarms), so nothing is held. The policy's " +
			"quiet-hours configuration itself lives on notification_policies, which the seed covers.",
		"notification-management.notification_attempts": "the delivery ledger: one row per attempt to send " +
			"an ALARM's notification through a channel. The only writer is the policy notifier's " +
			"AttemptLedger, after it tries a channel for an alarm state change, an escalation or a quiet-hours " +
			"release. The reading raises no alarm (see device-management.alarms), " +
			"so nothing is attempted and nothing is recorded.",

		// ---- runtime state of a delivery mechanism -------------------------------
		"notification-management.notification_states": "escalation state for a notification the policy has " +
			"actually dispatched. It follows an ALARM, which follows a rule firing, which the drill does " +
			"not do — so it is downstream of two things that are exempt above for their own reasons.",
	},
}
