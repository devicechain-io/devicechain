// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

const sbomPreviewOnly = "The probe runs with parts lists disabled. The purge drill seeds both tenants."

var tableSweepExemptionsUpdateManagement = tableSweepArea{
	exemptions: map[string]string{
		"update-management.control_firmware_closures": "Only closing firmware updates for an enforcing tenant writes it, and nothing serves that operation yet. The purge drill seeds both tenants.",
		"update-management.control_issuer_boots":      "Instance-wide OTA boots have a NULL tenant marker. Only enforcing issuers register. The purge drill checks survival.",
		"update-management.control_issuer_fences":     "Only the dormant OTA owner installs a fence. The purge drill seeds both tenants.",
		"update-management.control_issuer_receipts":   "Idle evidence requires a fenced OTA tenant and qualified boots. Activation is off. The purge drill covers both tenants.",
		"update-management.control_issuer_work":       "Only enforcing publishers and downloads record outstanding work. The purge drill seeds both tenants.",
		// Remove this entry when F8 PR 2/3 makes the ota.assign fleet-operation kind executable.
		"update-management.ota_assignment_receipts": "written only by AssignWithOTAReceipt " +
			"(backend/services/update-management/model/api_ota_assignment_receipts.go), the receiver for an ota.assign " +
			"fleet-operation line. No served operation writes it in this release: the ota.assign kind is not executable, so " +
			"nothing calls the receiver. The table's tenant column is proved by the purge coverage gate, and the receipt by " +
			"the update-management receipt suites.",
		"update-management.device_deletion_works":       "The retained device-deletion consumer writes cleanup receipts asynchronously. The PostgreSQL deletion work suite exercises recovery and purge.",
		"update-management.device_installed_components": "the versions a device reported running, written by update-management's consumer of the device-reports channel (an inventory report, or an update attempt reaching UPDATED) and by nothing else, so it is empty for the reason update_attempts are: no GraphQL mutation reaches it and the drill opens no device session. The write, its newer-wins rule, the incarnation key and the deletion cascade are proven by update-management's own tests.",
		"update-management.sbom_advisory_pairs":         sbomPreviewOnly,
		"update-management.sbom_components":             sbomPreviewOnly,
		"update-management.sbom_feed_generations":       sbomPreviewOnly,
		"update-management.sbom_feed_heads":             sbomPreviewOnly,
		"update-management.sbom_finding_pages":          sbomPreviewOnly,
		"update-management.sbom_heads":                  sbomPreviewOnly,
		"update-management.sbom_import_attempts":        sbomPreviewOnly,
		"update-management.sbom_revisions":              sbomPreviewOnly,
		"update-management.secrets": "the per-tenant download-capability signing key, created on first " +
			"use by GrantDownload -- and the only caller is update-management's consumer of the " +
			"device-reports channel, answering a DEVICE's request to download its current assignment. " +
			"No GraphQL mutation mints a capability, so seeding a key would mean a device session this " +
			"drill deliberately does not open. The assignment and attempt that a grant would answer are " +
			"covered: update-assignment writes both through the real API.",
	},
}
