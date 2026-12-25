// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsOutboundConnectors = tableSweepArea{
	exemptions: map[string]string{
		"outbound-connectors.lpwan_pending_acks": "a CONFIRMED LoRaWAN downlink waiting for the device's " +
			"acknowledgement. The only writer is the downlink adapter, after a network server accepted the " +
			"downlink, and a row is deleted when the network server's report (or the row's deadline) answers " +
			"the command. The drill runs no network server and the adapter is off by default, so the table " +
			"is empty by construction; seeding a row would assert it rather than the path that writes it. Its " +
			"tenant column is proved by the purge coverage gate, and the matching, settling and deadline " +
			"paths by the lpwan package's store, feed and adapter tests.",

		// ---- usage receipts of actions the drill does not take -------------------
		"outbound-connectors.tenant_usage_connector_receipts": "one row per REACT connector dispatch handed " +
			"to a sender, written only by the dispatch executor. A dispatch follows a rule firing a connector " +
			"action, and both seeded detection rules are authored disabled (detect_rules above), so no dispatch " +
			"exists to record. The connector itself is seeded and read back; the purge coverage gate proves " +
			"the table's tenant column.",
	},
}
