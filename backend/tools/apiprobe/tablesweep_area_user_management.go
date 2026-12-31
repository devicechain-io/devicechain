// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

var tableSweepExemptionsUserManagement = tableSweepArea{
	exemptions: map[string]string{
		"user-management.iam_scim_directories":                "SCIM is a Preview the operator switches on with DC_SCIM_PREVIEW, which the probe's instance does not set. The purge drill seeds both tenants.",
		"user-management.iam_scim_tokens":                     "SCIM tokens belong to the directories above. The purge drill seeds both tenants.",
		"user-management.iam_scim_users":                      "SCIM users belong to the directories above. The purge drill seeds both tenants.",
		"user-management.iam_scim_groups":                     "SCIM groups belong to the directories above. The purge drill seeds both tenants.",
		"user-management.iam_scim_group_members":              "The purge drill seeds a SCIM group member in each directory.",
		"user-management.iam_favourites":                      "Private pins require a live personal session. The tenant purge drill seeds both memberships.",
		"user-management.iam_saml_connections":                "SAML is a Preview the operator switches on with DC_SAML_PREVIEW, which the probe's instance does not set. The purge drill seeds both tenants.",
		"user-management.iam_saml_assertions":                 "assertions used on the SAML connections above. The purge drill seeds both tenants.",
		"user-management.iam_saml_certificates":               "certificates of the SAML connections above. The purge drill seeds both tenants.",
		"user-management.iam_control_activation_events":       "operator-only activation audit trail. The enforcement build gate prevents a live PREPARE.",
		"user-management.iam_control_activation_requests":     "operator-only activation and return requests. The purge drill covers both tenants.",
		"user-management.iam_control_activation_returns":      "operator-only SHADOW return queued behind an unfinished activation. The purge drill seeds both tenants.",
		"user-management.iam_control_activation_signing_keys": "instance-wide public keys with an enforced NULL tenant marker. The purge drill checks that they survive.",
		"user-management.iam_control_delivery_recovery":       "operator-only recovery decisions after ENFORCE commits, for a tenant that enforces claims. The purge drill seeds both tenants.",
		"user-management.iam_control_placement_intervals":     "operator-only routes that owner-assisted activations rely on. The enforcement build gate prevents a live PREPARE; the purge drill seeds both tenants.",
		"user-management.iam_control_policy_epoch_version":    "instance-wide marker with an enforced NULL tenant column, written only when an activation opens. The enforcement build gate prevents a live PREPARE.",
		"user-management.iam_control_activation_receipts":     "operator-only owner proofs and release decisions. The purge drill exercises a release for each tenant.",
		"user-management.iam_control_return_confirmations":    "operator-only confirmations that a SHADOW return ends the claims seen. Enforcement is compiled off. The purge drill seeds both tenants.",
		"user-management.iam_control_shadow_receipts":         "operator-only receipts for explicit SHADOW no-ops. The purge drill seeds both tenants.",

		// ---- instance-wide, never a tenant's row ------------------------------------
		"user-management.iam_tenant_token_reservations": "every tenant token ever used, kept so a deleted " +
			"tenant's token is not used again. Its tenant_id is NULL by a CHECK, so no tenant can own a " +
			"row and a tenant purge leaves the table alone. TestUpgradeTenantTokenRetirement in " +
			"migrationdiff covers it: it fills the table from a v1.18 database and refuses the retired tokens.",

		// ---- written only by the instance operator ----------------------------------
		"user-management.iam_control_admission_policy_revisions": "the revision history of a tenant's " +
			"control admission policy. Only setTenantControlAdmissionPolicy on the admin plane writes it, " +
			"and that requires the instance-level tenant:write a tenant administrator, the principal this " +
			"probe runs as, does not hold; a tenant with no row reads the instance default (SHADOW), which " +
			"is every tenant's state on an instance nobody has changed. The table's tenant column is " +
			"proved by the purge coverage gate.",

		// ---- the record of things that did NOT happen -----------------------------
		"user-management.dead_letters": "a row here means a consumer accepted a message and then " +
			"failed to complete it after every delivery attempt. The drill exercises the platform " +
			"WORKING, so an empty table is the correct outcome — and a drill that produced one would " +
			"be reporting a defect in something else, not coverage of this. It carries tenant_id and " +
			"is swept by the ordinary tenant purge like any other tenant-bearing table.",

		// ---- instance-only secrets ------------------------------------------------
		"user-management.secrets": "user-management's secret store holds only INSTANCE-scoped rows — " +
			"the sealed private half of the active JWT signing key, whose tenant_id is the empty " +
			"instance sentinel. Nothing in user-management writes a tenant-scoped secret, so no " +
			"tenant can own a row here. The table carries tenant_id only because it is core's shared " +
			"secret-store table, which the other secret-store areas do fill per tenant.",

		// ---- instance-level role grants --------------------------------------------
		"user-management.iam_identity_system_roles": "joins an identity to a SYSTEM role, and only the " +
			"operator's catalogue can be one: every path that assigns system roles resolves them through " +
			"CatalogueRolesByScopeTokens (scope system, tenant_id IS NULL), and a tenant can define only " +
			"tenant-scope roles. The table reaches a tenant solely through role_id -> iam_roles.tenant_id, " +
			"the edge tenant-owned roles added, and no system-role row can point at a tenant's role, so it " +
			"is empty for every tenant by construction. The tenant-owned role itself is covered: " +
			"tenant-role writes iam_roles through the real API.",
		// ---- off unless the operator names the tenant ---------------------------------
		"user-management.iam_report_permissions": "a member's agreement that a board report is read with " +
			"their rights. Board reports are off unless the pods list the tenant in DC_BOARD_REPORT_TENANTS, a " +
			"deployment setting rather than tenant data, so the probe's seeded tenant cannot record one; the " +
			"table's tenant column is proved by the purge coverage gate.",
		// ---- single sign-on is NOT here, and it used to be --------------------------
		//
		// iam_idp_connection_tenants and iam_idp_role_mappings were exempt while the drill had no
		// identity provider the instance could create a connection against. It has one now (a
		// stub the rig installs and the instance is configured to trust, hack/lib/
		// sso-stub-idp.sh), and `apiprobe seed --idp-issuer` writes a connection that serves the
		// probe tenant and maps a group to a role (sso.go). Both tables therefore hold rows, and
		// an exemption on either would be reported STALE. A run with no provider named leaves
		// them UNCOVERED, which is the intended signal: a drill that can no longer create a
		// connection has stopped covering them.

		// ---- campaign execution state -------------------------------------------
		//
		// The seeded campaign is created SWITCHED OFF (entities.go, "campaign"), because an
		// enabled one fires commands at the seeded group's devices and a drill row must be inert.
		// The stored definition is what an upgrade must keep, and it is read back through
		// campaign; these two tables are the execution it would have produced.
	},
}
