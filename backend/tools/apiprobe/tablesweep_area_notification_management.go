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

		// ---- off unless the operator names the tenant -----------------------------
		"notification-management.board_reports": "a scheduled board report. Board reports are off unless " +
			"the pods list the tenant in DC_BOARD_REPORT_TENANTS, a deployment setting rather than tenant " +
			"data, so the probe's seeded tenant cannot save one; the table's tenant column is proved by the " +
			"purge coverage gate.",
		"notification-management.board_report_recipients": "the people a board report is sent to, written " +
			"only with the report (see board_reports).",
		"notification-management.board_report_runs": "one firing of a board report's schedule, written " +
			"only for a report (see board_reports).",
		"notification-management.board_report_deliveries": "one person's mail of a board report's run " +
			"(see board_report_runs).",
		"notification-management.sms_sends": "one alarm sent as a text message. The probe has neither " +
			"an enabled tenant nor a provider. TestSMSPreviewOnTheWire checks tenant usage and the " +
			"tenant column is proved by the purge drill.",
		"notification-management.sms_daily": "what a tenant has used of its daily text message limit, " +
			"reserved only with a text (see sms_sends). The probe runs with SMS off.",

		// ---- runtime state of a delivery mechanism -------------------------------
		"notification-management.notification_states": "escalation state for a notification the policy has " +
			"actually dispatched. It follows an ALARM, which follows a rule firing, which the drill does " +
			"not do — so it is downstream of two things that are exempt above for their own reasons.",
	},
}
