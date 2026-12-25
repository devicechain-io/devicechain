// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsDeviceState = tableSweepArea{
	exemptions: map[string]string{
		"device-state.latest_locations": "the sweep sends only a measurement. The load harness " +
			"exercises location projection.",
		"device-state.latest_measurement_texts": "the short STRING reading fits inline in latest_measurements. " +
			"Device-state projection tests cover long values.",
		"device-state.projection_affinity_source_dedup": "the device-state affinity applied-member ledger, which " +
			"only the fenced affinity bucket writers write: they are not in this build, and an affinity instance " +
			"refuses to serve without them. It is also off on the drill instance (projection.deviceAffinity defaults " +
			"to off), where the migration creates the table empty. Its tenant column is proved by the purge " +
			"coverage gate and the affinity purge integration test.",
		"device-state.projection_affinity_source_dispositions": "the affinity relay's poison-member record " +
			"(backend/services/device-state/affinity/relay_store.go, sqlRelayTx.dispose), written only by the " +
			"relay, which runs only with projection.deviceAffinity on, on an instance provisioned for it by the " +
			"affinity bootstrap Job. The drill instance runs with it off (the default), where the migration " +
			"creates the table empty. Its tenant column is proved by the purge coverage gate and the affinity " +
			"purge integration test.",
		"device-state.dropped_measurements": "the record of measurement keys the platform discarded at resolution, " +
			"written from device traffic (a key the profile does not declare, with a value that is not a number). " +
			"The reading uses a declared STRING key, so nothing is discarded.",

		// ---- per-area journals, correctly empty ----------------------------------
		//
		// 🔑 Confirmed rather than assumed: device-management.audit_events is NOT among the
		// uncovered tables, which is what shows the mechanism is per-area rather than broken.
		"device-state.audit_events": "the audit journal is written by the core mutation callbacks in the " +
			"area that handled the write, and device-state serves no tenant create/update/delete at all " +
			"(its only mutation is demoteAssertedPresence). An empty journal there is the correct state.",
	},
}
