ALTER SEQUENCE "user-management".audit_events_id_seq OWNED BY "user-management".audit_events.id;
ALTER SEQUENCE "user-management".dead_letters_id_seq OWNED BY "user-management".dead_letters.id;
ALTER SEQUENCE "user-management".iam_agent_policies_id_seq OWNED BY "user-management".iam_agent_policies.id;
ALTER SEQUENCE "user-management".iam_agent_policy_versions_id_seq OWNED BY "user-management".iam_agent_policy_versions.id;
ALTER SEQUENCE "user-management".iam_favourites_id_seq OWNED BY "user-management".iam_favourites.id;
ALTER SEQUENCE "user-management".iam_identities_id_seq OWNED BY "user-management".iam_identities.id;
ALTER SEQUENCE "user-management".iam_identity_links_id_seq OWNED BY "user-management".iam_identity_links.id;
ALTER SEQUENCE "user-management".iam_idp_connection_domains_id_seq OWNED BY "user-management".iam_idp_connection_domains.id;
ALTER SEQUENCE "user-management".iam_idp_connections_id_seq OWNED BY "user-management".iam_idp_connections.id;
ALTER SEQUENCE "user-management".iam_idp_role_mappings_id_seq OWNED BY "user-management".iam_idp_role_mappings.id;
ALTER SEQUENCE "user-management".iam_invitations_id_seq OWNED BY "user-management".iam_invitations.id;
ALTER SEQUENCE "user-management".iam_memberships_id_seq OWNED BY "user-management".iam_memberships.id;
ALTER SEQUENCE "user-management".iam_mfa_factors_id_seq OWNED BY "user-management".iam_mfa_factors.id;
ALTER SEQUENCE "user-management".iam_mfa_recovery_codes_id_seq OWNED BY "user-management".iam_mfa_recovery_codes.id;
ALTER SEQUENCE "user-management".iam_oauth_clients_id_seq OWNED BY "user-management".iam_oauth_clients.id;
ALTER SEQUENCE "user-management".iam_report_permissions_id_seq OWNED BY "user-management".iam_report_permissions.id;
ALTER SEQUENCE "user-management".iam_roles_id_seq OWNED BY "user-management".iam_roles.id;
ALTER SEQUENCE "user-management".iam_saml_certificates_id_seq OWNED BY "user-management".iam_saml_certificates.id;
ALTER SEQUENCE "user-management".iam_scim_directories_id_seq OWNED BY "user-management".iam_scim_directories.id;
ALTER SEQUENCE "user-management".iam_scim_tokens_id_seq OWNED BY "user-management".iam_scim_tokens.id;
ALTER SEQUENCE "user-management".iam_service_account_secrets_id_seq OWNED BY "user-management".iam_service_account_secrets.id;
ALTER SEQUENCE "user-management".iam_service_accounts_id_seq OWNED BY "user-management".iam_service_accounts.id;
ALTER SEQUENCE "user-management".iam_sso_link_requests_id_seq OWNED BY "user-management".iam_sso_link_requests.id;
ALTER SEQUENCE "user-management".iam_tenant_purge_stores_id_seq OWNED BY "user-management".iam_tenant_purge_stores.id;
ALTER SEQUENCE "user-management".iam_tenant_purges_id_seq OWNED BY "user-management".iam_tenant_purges.id;
ALTER SEQUENCE "user-management".iam_tenant_tiers_id_seq OWNED BY "user-management".iam_tenant_tiers.id;
ALTER SEQUENCE "user-management".iam_tenants_id_seq OWNED BY "user-management".iam_tenants.id;
ALTER SEQUENCE "user-management".secrets_id_seq OWNED BY "user-management".secrets.id;
ALTER SEQUENCE "user-management".signing_keys_id_seq OWNED BY "user-management".signing_keys.id;
ALTER TABLE "user-management".iam_control_activation_requests ENABLE ALWAYS TRIGGER mark_control_policy_epoch;
ALTER TABLE "user-management".iam_control_admission_policy_revisions ENABLE ALWAYS TRIGGER guard_control_policy_epoch;
ALTER TABLE "user-management".iam_tenant_vpartition_overrides ENABLE ALWAYS TRIGGER guard_control_placement_override;
ALTER TABLE "user-management".iam_vpartition_assignments ENABLE ALWAYS TRIGGER guard_control_placement_assignment;
ALTER TABLE ONLY "user-management".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".audit_events ALTER COLUMN id SET DEFAULT nextval('"user-management".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "user-management".dead_letters
 ADD CONSTRAINT dead_letters_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".dead_letters ALTER COLUMN id SET DEFAULT nextval('"user-management".dead_letters_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_agent_policies
 ADD CONSTRAINT iam_agent_policies_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_agent_policies ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_agent_policies_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_agent_policy_versions
 ADD CONSTRAINT iam_agent_policy_versions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_agent_policy_versions ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_agent_policy_versions_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_control_activation_events
 ADD CONSTRAINT iam_control_activation_events_pkey PRIMARY KEY (tenant_id, epoch, step);
ALTER TABLE ONLY "user-management".iam_control_activation_receipts
 ADD CONSTRAINT control_receipt_request FOREIGN KEY (tenant_id, incarnation, epoch, revision, request_id, target) REFERENCES "user-management".iam_control_activation_requests(tenant_id, incarnation, epoch, revision, request_id, target) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_control_activation_receipts
 ADD CONSTRAINT iam_control_activation_receipts_pkey PRIMARY KEY (tenant_id, incarnation, epoch, proof_round, owner, kind, subject);
ALTER TABLE ONLY "user-management".iam_control_activation_requests
 ADD CONSTRAINT iam_control_activation_requests_pkey PRIMARY KEY (tenant_id, incarnation, request_id);
ALTER TABLE ONLY "user-management".iam_control_activation_requests
 ADD CONSTRAINT ux_control_request_binding UNIQUE (tenant_id, incarnation, epoch, revision, request_id, target);
ALTER TABLE ONLY "user-management".iam_control_activation_requests
 ADD CONSTRAINT ux_control_request_epoch UNIQUE (tenant_id, epoch);
ALTER TABLE ONLY "user-management".iam_control_activation_returns
 ADD CONSTRAINT iam_control_activation_returns_pkey PRIMARY KEY (tenant_id, incarnation, after_epoch);
ALTER TABLE ONLY "user-management".iam_control_activation_signing_keys
 ADD CONSTRAINT iam_control_activation_signing_keys_pkey PRIMARY KEY (key_id);
ALTER TABLE ONLY "user-management".iam_control_admission_policy_revisions
 ADD CONSTRAINT iam_control_admission_policy_revisions_pkey PRIMARY KEY (tenant_id, revision);
ALTER TABLE ONLY "user-management".iam_control_delivery_recovery
 ADD CONSTRAINT iam_control_delivery_recovery_pkey PRIMARY KEY (tenant_id, incarnation, epoch);
ALTER TABLE ONLY "user-management".iam_control_placement_intervals
 ADD CONSTRAINT iam_control_placement_intervals_pkey PRIMARY KEY (tenant_id, incarnation, first_epoch);
ALTER TABLE ONLY "user-management".iam_control_policy_epoch_version
 ADD CONSTRAINT iam_control_policy_epoch_version_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY "user-management".iam_control_return_confirmations
 ADD CONSTRAINT iam_control_return_confirmations_pkey PRIMARY KEY (tenant_id, incarnation, request_id, claim_generation);
ALTER TABLE ONLY "user-management".iam_control_shadow_receipts
 ADD CONSTRAINT iam_control_shadow_receipts_pkey PRIMARY KEY (tenant_id, incarnation, request_id);
ALTER TABLE ONLY "user-management".iam_favourites
 ADD CONSTRAINT fk_iam_favourites_membership FOREIGN KEY (membership_id) REFERENCES "user-management".iam_memberships(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_favourites
 ADD CONSTRAINT iam_favourites_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_favourites ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_favourites_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_identities
 ADD CONSTRAINT iam_identities_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_identities ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_identities_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_identity_links
 ADD CONSTRAINT fk_iam_identity_links_connection FOREIGN KEY (connection_id) REFERENCES "user-management".iam_idp_connections(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_identity_links
 ADD CONSTRAINT fk_iam_identity_links_identity FOREIGN KEY (identity_id) REFERENCES "user-management".iam_identities(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_identity_links
 ADD CONSTRAINT iam_identity_links_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_identity_links ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_identity_links_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_identity_system_roles
 ADD CONSTRAINT "fk_user-management_iam_identity_system_roles_identity" FOREIGN KEY (identity_id) REFERENCES "user-management".iam_identities(id);
ALTER TABLE ONLY "user-management".iam_identity_system_roles
 ADD CONSTRAINT "fk_user-management_iam_identity_system_roles_role" FOREIGN KEY (role_id) REFERENCES "user-management".iam_roles(id);
ALTER TABLE ONLY "user-management".iam_identity_system_roles
 ADD CONSTRAINT iam_identity_system_roles_pkey PRIMARY KEY (identity_id, role_id);
ALTER TABLE ONLY "user-management".iam_idp_connection_domains
 ADD CONSTRAINT fk_iam_idp_connection_domains_connection FOREIGN KEY (connection_id) REFERENCES "user-management".iam_idp_connections(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_idp_connection_domains
 ADD CONSTRAINT iam_idp_connection_domains_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_idp_connection_domains ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_idp_connection_domains_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_idp_connection_tenants
 ADD CONSTRAINT fk_iam_idp_connection_tenants_connection FOREIGN KEY (connection_id) REFERENCES "user-management".iam_idp_connections(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_idp_connection_tenants
 ADD CONSTRAINT iam_idp_connection_tenants_pkey PRIMARY KEY (connection_id, tenant_id);
ALTER TABLE ONLY "user-management".iam_idp_connections
 ADD CONSTRAINT iam_idp_connections_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_idp_connections ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_idp_connections_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_idp_role_mappings
 ADD CONSTRAINT fk_iam_idp_connection_tenants_mappings FOREIGN KEY (connection_id, tenant_id) REFERENCES "user-management".iam_idp_connection_tenants(connection_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_idp_role_mappings
 ADD CONSTRAINT fk_iam_idp_role_mappings_role FOREIGN KEY (role_id) REFERENCES "user-management".iam_roles(id) ON DELETE RESTRICT;
ALTER TABLE ONLY "user-management".iam_idp_role_mappings
 ADD CONSTRAINT iam_idp_role_mappings_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_idp_role_mappings ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_idp_role_mappings_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_invitations
 ADD CONSTRAINT fk_iam_invitations_inviter FOREIGN KEY (invited_by) REFERENCES "user-management".iam_identities(id) ON DELETE SET NULL;
ALTER TABLE ONLY "user-management".iam_invitations
 ADD CONSTRAINT fk_iam_invitations_membership FOREIGN KEY (membership_id) REFERENCES "user-management".iam_memberships(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_invitations
 ADD CONSTRAINT iam_invitations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_invitations ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_invitations_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_membership_tenant_roles
 ADD CONSTRAINT "fk_user-management_iam_membership_tenant_roles_membership" FOREIGN KEY (membership_id) REFERENCES "user-management".iam_memberships(id);
ALTER TABLE ONLY "user-management".iam_membership_tenant_roles
 ADD CONSTRAINT "fk_user-management_iam_membership_tenant_roles_role" FOREIGN KEY (role_id) REFERENCES "user-management".iam_roles(id);
ALTER TABLE ONLY "user-management".iam_membership_tenant_roles
 ADD CONSTRAINT iam_membership_tenant_roles_pkey PRIMARY KEY (membership_id, role_id);
ALTER TABLE ONLY "user-management".iam_memberships
 ADD CONSTRAINT fk_iam_identities_memberships FOREIGN KEY (identity_id) REFERENCES "user-management".iam_identities(id);
ALTER TABLE ONLY "user-management".iam_memberships
 ADD CONSTRAINT iam_memberships_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_memberships ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_memberships_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_mfa_factors
 ADD CONSTRAINT fk_iam_mfa_factors_identity FOREIGN KEY (identity_id) REFERENCES "user-management".iam_identities(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_mfa_factors
 ADD CONSTRAINT iam_mfa_factors_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_mfa_factors ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_mfa_factors_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_mfa_recovery_codes
 ADD CONSTRAINT fk_iam_mfa_recovery_codes_identity FOREIGN KEY (identity_id) REFERENCES "user-management".iam_identities(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_mfa_recovery_codes
 ADD CONSTRAINT iam_mfa_recovery_codes_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_mfa_recovery_codes ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_mfa_recovery_codes_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_mfa_source_failures
 ADD CONSTRAINT fk_iam_mfa_source_failures_factor FOREIGN KEY (factor_id) REFERENCES "user-management".iam_mfa_factors(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_mfa_source_failures
 ADD CONSTRAINT iam_mfa_source_failures_pkey PRIMARY KEY (factor_id, source_key);
ALTER TABLE ONLY "user-management".iam_oauth_clients
 ADD CONSTRAINT iam_oauth_clients_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_oauth_clients ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_oauth_clients_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_partition_config
 ADD CONSTRAINT iam_partition_config_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_report_permissions
 ADD CONSTRAINT fk_iam_report_permissions_membership FOREIGN KEY (membership_id) REFERENCES "user-management".iam_memberships(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_report_permissions
 ADD CONSTRAINT iam_report_permissions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_report_permissions ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_report_permissions_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_roles
 ADD CONSTRAINT iam_roles_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_roles ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_roles_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_saml_assertions
 ADD CONSTRAINT fk_iam_saml_connections_assertions FOREIGN KEY (connection_id, tenant_id) REFERENCES "user-management".iam_saml_connections(connection_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_saml_assertions
 ADD CONSTRAINT iam_saml_assertions_pkey PRIMARY KEY (connection_id, assertion_id);
ALTER TABLE ONLY "user-management".iam_saml_certificates
 ADD CONSTRAINT fk_iam_saml_connections_certificates FOREIGN KEY (connection_id, tenant_id) REFERENCES "user-management".iam_saml_connections(connection_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_saml_certificates
 ADD CONSTRAINT iam_saml_certificates_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_saml_certificates ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_saml_certificates_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_saml_connections
 ADD CONSTRAINT fk_iam_idp_connection_tenants_settings FOREIGN KEY (connection_id, tenant_id) REFERENCES "user-management".iam_idp_connection_tenants(connection_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_saml_connections
 ADD CONSTRAINT iam_saml_connections_pkey PRIMARY KEY (connection_id);
ALTER TABLE ONLY "user-management".iam_scim_directories
 ADD CONSTRAINT fk_iam_idp_connection_tenants_directory FOREIGN KEY (connection_id, tenant_id) REFERENCES "user-management".iam_idp_connection_tenants(connection_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_directories
 ADD CONSTRAINT iam_scim_directories_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_scim_directories ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_scim_directories_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_scim_group_members
 ADD CONSTRAINT fk_iam_scim_group_members_group FOREIGN KEY (group_id, directory_id, tenant_id) REFERENCES "user-management".iam_scim_groups(id, directory_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_group_members
 ADD CONSTRAINT fk_iam_scim_group_members_user FOREIGN KEY (user_id, directory_id, tenant_id) REFERENCES "user-management".iam_scim_users(id, directory_id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_group_members
 ADD CONSTRAINT iam_scim_group_members_pkey PRIMARY KEY (group_id, user_id);
ALTER TABLE ONLY "user-management".iam_scim_groups
 ADD CONSTRAINT fk_iam_scim_groups_directory FOREIGN KEY (directory_id, tenant_id) REFERENCES "user-management".iam_scim_directories(id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_groups
 ADD CONSTRAINT iam_scim_groups_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_scim_tokens
 ADD CONSTRAINT fk_iam_scim_directories_tokens FOREIGN KEY (directory_id, tenant_id) REFERENCES "user-management".iam_scim_directories(id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_tokens
 ADD CONSTRAINT iam_scim_tokens_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_scim_tokens ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_scim_tokens_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_scim_users
 ADD CONSTRAINT fk_iam_scim_users_directory FOREIGN KEY (directory_id, tenant_id) REFERENCES "user-management".iam_scim_directories(id, tenant_id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_users
 ADD CONSTRAINT fk_iam_scim_users_identity FOREIGN KEY (identity_id) REFERENCES "user-management".iam_identities(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_scim_users
 ADD CONSTRAINT iam_scim_users_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_service_account_roles
 ADD CONSTRAINT fk_iam_service_account_roles_role FOREIGN KEY (role_id) REFERENCES "user-management".iam_roles(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_service_account_roles
 ADD CONSTRAINT fk_iam_service_account_roles_service_account FOREIGN KEY (service_account_id) REFERENCES "user-management".iam_service_accounts(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_service_account_roles
 ADD CONSTRAINT iam_service_account_roles_pkey PRIMARY KEY (service_account_id, role_id);
ALTER TABLE ONLY "user-management".iam_service_account_secrets
 ADD CONSTRAINT fk_iam_service_account_secrets_service_account FOREIGN KEY (service_account_id) REFERENCES "user-management".iam_service_accounts(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_service_account_secrets
 ADD CONSTRAINT iam_service_account_secrets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_service_account_secrets ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_service_account_secrets_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_service_accounts
 ADD CONSTRAINT iam_service_accounts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_service_accounts ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_service_accounts_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_sso_link_requests
 ADD CONSTRAINT fk_iam_sso_link_requests_connection FOREIGN KEY (connection_id) REFERENCES "user-management".iam_idp_connections(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_sso_link_requests
 ADD CONSTRAINT iam_sso_link_requests_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_sso_link_requests ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_sso_link_requests_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_tenant_purge_stores
 ADD CONSTRAINT fk_iam_tenant_purge_stores_tenant_purge FOREIGN KEY (tenant_purge_id) REFERENCES "user-management".iam_tenant_purges(id) ON DELETE CASCADE;
ALTER TABLE ONLY "user-management".iam_tenant_purge_stores
 ADD CONSTRAINT iam_tenant_purge_stores_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_tenant_purge_stores ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_tenant_purge_stores_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_tenant_purges
 ADD CONSTRAINT iam_tenant_purges_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_tenant_purges ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_tenant_purges_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_tenant_tiers
 ADD CONSTRAINT iam_tenant_tiers_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_tenant_tiers ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_tenant_tiers_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_tenant_token_reservations
 ADD CONSTRAINT iam_tenant_token_reservations_pkey PRIMARY KEY (token);
ALTER TABLE ONLY "user-management".iam_tenant_vpartition_overrides
 ADD CONSTRAINT iam_tenant_vpartition_overrides_pkey PRIMARY KEY (tenant_token);
ALTER TABLE ONLY "user-management".iam_tenants
 ADD CONSTRAINT fk_iam_tenants_tier FOREIGN KEY (tier_id) REFERENCES "user-management".iam_tenant_tiers(id) ON DELETE RESTRICT;
ALTER TABLE ONLY "user-management".iam_tenants
 ADD CONSTRAINT iam_tenants_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".iam_tenants ALTER COLUMN id SET DEFAULT nextval('"user-management".iam_tenants_id_seq'::regclass);
ALTER TABLE ONLY "user-management".iam_vpartition_assignments
 ADD CONSTRAINT iam_vpartition_assignments_pkey PRIMARY KEY (vpartition);
ALTER TABLE ONLY "user-management".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
ALTER TABLE ONLY "user-management".secrets
 ADD CONSTRAINT secrets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".secrets ALTER COLUMN id SET DEFAULT nextval('"user-management".secrets_id_seq'::regclass);
ALTER TABLE ONLY "user-management".signing_keys
 ADD CONSTRAINT signing_keys_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "user-management".signing_keys ALTER COLUMN id SET DEFAULT nextval('"user-management".signing_keys_id_seq'::regclass);
ALTER TABLE ONLY "user-management".system_settings
 ADD CONSTRAINT system_settings_pkey PRIMARY KEY (key);
ALTER TABLE ONLY "user-management".user_management_migrations
 ADD CONSTRAINT user_management_migrations_pkey PRIMARY KEY (id);
CREATE FUNCTION "user-management".guard_control_placement_assignment() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 next bigint;
 vp integer;
BEGIN
 IF TG_OP = 'UPDATE' AND OLD.vpartition = NEW.vpartition AND OLD.shard_group = NEW.shard_group THEN
 RETURN NEW;
 END IF;
 IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
 RAISE EXCEPTION 'placement changes need READ COMMITTED transactions, this one is %',
 upper(current_setting('transaction_isolation'))
 USING ERRCODE = '55006', HINT = 'Reset default_transaction_isolation to read committed, then retry the change.';
 END IF;
 BEGIN
 SELECT generation + 1 INTO next FROM "user-management".iam_partition_config WHERE id = 1 FOR UPDATE NOWAIT;
 EXCEPTION WHEN lock_not_available THEN
 RAISE EXCEPTION 'placement changes must lock iam_partition_config before the route they change'
 USING ERRCODE = '55006', HINT = 'Lock the config row FOR UPDATE, change the route, then bump its generation, in one transaction.';
 END;
 FOREACH vp IN ARRAY ARRAY[OLD.vpartition, CASE WHEN TG_OP = 'UPDATE' THEN NEW.vpartition END] LOOP
 CONTINUE WHEN vp IS NULL;
 IF EXISTS (SELECT FROM "user-management".iam_control_placement_intervals
 WHERE vpartition = vp AND broken_generation IS NULL AND protected) THEN
 RAISE EXCEPTION 'vpartition % is held by a control activation and cannot move', vp USING ERRCODE = '55006';
 END IF;
 UPDATE "user-management".iam_control_placement_intervals SET broken_generation = next
 WHERE vpartition = vp AND broken_generation IS NULL;
 END LOOP;
 IF TG_OP = 'DELETE' THEN
 RETURN OLD;
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "user-management".guard_control_placement_override() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 next bigint;
 who text;
BEGIN
 IF TG_OP = 'UPDATE' AND OLD.tenant_token = NEW.tenant_token AND OLD.vpartition = NEW.vpartition THEN
 RETURN NEW;
 END IF;
 IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
 RAISE EXCEPTION 'placement changes need READ COMMITTED transactions, this one is %',
 upper(current_setting('transaction_isolation'))
 USING ERRCODE = '55006', HINT = 'Reset default_transaction_isolation to read committed, then retry the change.';
 END IF;
 BEGIN
 SELECT generation + 1 INTO next FROM "user-management".iam_partition_config WHERE id = 1 FOR UPDATE NOWAIT;
 EXCEPTION WHEN lock_not_available THEN
 RAISE EXCEPTION 'placement changes must lock iam_partition_config before the route they change'
 USING ERRCODE = '55006', HINT = 'Lock the config row FOR UPDATE, change the route, then bump its generation, in one transaction.';
 END;
 FOREACH who IN ARRAY ARRAY[CASE WHEN TG_OP <> 'INSERT' THEN OLD.tenant_token END, CASE WHEN TG_OP <> 'DELETE' THEN NEW.tenant_token END] LOOP
 CONTINUE WHEN who IS NULL;
 IF EXISTS (SELECT FROM "user-management".iam_control_placement_intervals
 WHERE tenant_id = who AND broken_generation IS NULL AND protected)
 AND EXISTS (SELECT FROM "user-management".iam_tenants WHERE token = who AND purge_state = 'active') THEN
 RAISE EXCEPTION 'tenant % is held by a control activation and cannot move', who USING ERRCODE = '55006';
 END IF;
 UPDATE "user-management".iam_control_placement_intervals SET broken_generation = next, protected = false
 WHERE tenant_id = who AND broken_generation IS NULL;
 END LOOP;
 IF TG_OP = 'DELETE' THEN
 RETURN OLD;
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "user-management".guard_control_policy_epoch() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF current_setting('transaction_isolation') NOT IN ('read committed', 'read uncommitted') THEN
 BEGIN
 INSERT INTO "user-management".iam_control_policy_epoch_version VALUES (true)
 ON CONFLICT (singleton) DO NOTHING;
 IF FOUND THEN
 -- Roll back just the probe now, releasing its unique key.
 RAISE SQLSTATE 'ZP001';
 END IF;
 EXCEPTION WHEN SQLSTATE 'ZP001' THEN NULL;
 END;
 END IF;
 IF EXISTS (
 SELECT FROM "user-management".iam_control_activation_requests r
 WHERE r.finished_at IS NULL AND (NEW.tenant_id = '' OR r.tenant_id = NEW.tenant_id)
 AND NOT (
 r.tenant_id = NEW.tenant_id AND r.phase = 'QUIESCE'
 AND r.target = NEW.requested AND r.expected_revision = NEW.revision - 1
 AND r.actor = NEW.actor AND r.reason = NEW.reason
 AND EXISTS (
 SELECT FROM "user-management".iam_control_activation_events e
 WHERE e.tenant_id = r.tenant_id AND e.incarnation = r.incarnation
 AND e.epoch = r.epoch AND e.revision = r.revision AND e.step = 'COMMIT'
 AND EXISTS (
 SELECT FROM pg_locks WHERE locktype = 'transactionid'
 AND transactionid = e.xmin AND pid = pg_backend_pid()
 AND mode = 'ExclusiveLock' AND granted
 )
 )
 )
 ) THEN
 RAISE EXCEPTION 'control policy is fenced by an open activation' USING ERRCODE = '23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "user-management".guard_tenant_purge_epoch() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF NEW.purge_epoch IS NULL OR NEW.purge_epoch <= (
 SELECT max(epoch) FROM "user-management".iam_tenant_purges WHERE token = NEW.token
 ) THEN
 RAISE EXCEPTION 'tenant purge epoch must advance' USING ERRCODE = '23514';
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "user-management".guard_tenant_token() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE folded text;
 allocated boolean;
BEGIN
 IF TG_OP = 'UPDATE' AND OLD.token IS NOT DISTINCT FROM NEW.token THEN
 RETURN NEW;
 ELSIF TG_TABLE_NAME IN ('iam_tenant_purges', 'iam_tenant_token_reservations') THEN
 RAISE EXCEPTION 'tenant token history must be retained';
 ELSIF TG_OP = 'DELETE' AND OLD.purge_state = 'purging'
 AND EXISTS (SELECT FROM "user-management".iam_tenant_purges
 WHERE token = OLD.token AND epoch = OLD.purge_epoch AND completed_at IS NOT NULL) THEN
 RETURN OLD;
 ELSIF TG_OP <> 'INSERT' THEN
 RAISE EXCEPTION 'tenant tokens must be retained';
 END IF;
 folded := lower(NEW.token COLLATE "C");
 INSERT INTO "user-management".iam_tenant_token_reservations (token)
 VALUES (folded) ON CONFLICT DO NOTHING;
 allocated := FOUND;
 -- Lock the exact live row and let its ordinary unique index answer a retry.
 PERFORM FROM "user-management".iam_tenants
 WHERE token = NEW.token AND purge_state IS DISTINCT FROM 'purging' FOR SHARE;
 IF FOUND THEN
 RETURN NEW;
 END IF;
 IF NOT EXISTS (SELECT FROM "user-management".iam_tenant_purges WHERE lower(token COLLATE "C") = folded)
 AND NOT EXISTS (SELECT FROM "user-management".purged_tenants WHERE lower(token COLLATE "C") = folded)
 AND NOT EXISTS (SELECT FROM "user-management".iam_tenants
 WHERE lower(token COLLATE "C") = folded AND purge_state = 'purging') THEN
 IF EXISTS (SELECT FROM "user-management".iam_tenants WHERE lower(token COLLATE "C") = folded) THEN
 RAISE EXCEPTION 'A tenant uses this token with different capitalization. Choose another token.';
 END IF;
 IF allocated THEN
 RETURN NEW;
 END IF;
 END IF;
 RAISE EXCEPTION 'This token was used by a deleted tenant. Choose another token for the new tenant. The display name can stay the same.' USING ERRCODE = 'PT001';
END;
$$;
CREATE FUNCTION "user-management".mark_control_policy_epoch() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF NEW.finished_at IS NULL AND (TG_OP = 'INSERT' OR OLD.finished_at IS NOT NULL OR OLD.tenant_id <> NEW.tenant_id) THEN
 INSERT INTO "user-management".iam_control_policy_epoch_version VALUES (true)
 ON CONFLICT (singleton) DO UPDATE SET singleton = true;
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "user-management".preserve_tier_fleet_limits() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 fleet CONSTANT text[] := ARRAY[
 'fleetTargetsPerOperation', 'fleetUnpostedLines', 'fleetEvidenceOpenLines',
 'fleetRetainedLines', 'fleetAttemptsPerSecond'
 ];
 incoming jsonb := COALESCE(NULLIF(NULLIF(btrim(NEW.config), '')::jsonb, 'null'), '{}');
 retained jsonb;
BEGIN
 IF jsonb_typeof(incoming) <> 'object' THEN
 RAISE EXCEPTION 'expected a tier config object';
 END IF;
 SELECT jsonb_object_agg(key, value) INTO retained
 FROM jsonb_each(NULLIF(NULLIF(btrim(OLD.config), '')::jsonb, 'null'))
 WHERE key = ANY(fleet);
 IF retained IS NOT NULL OR jsonb_exists_any(incoming, fleet) THEN
 NEW.config := NULLIF((incoming - fleet) || COALESCE(retained, '{}'), '{}')::text;
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "user-management".refuse_control_signer_key_removal() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 BEGIN
 RAISE EXCEPTION 'activation verification keys are retained' USING ERRCODE = '23514';
 END;
 $$;
CREATE FUNCTION "user-management".scim_user_removal() RETURNS trigger
 LANGUAGE plpgsql
 AS $$ BEGIN
 -- In one order, or two users of the same groups deleted at once deadlock.
 PERFORM 1 FROM iam_scim_groups WHERE id IN (SELECT group_id FROM iam_scim_group_members WHERE user_id = OLD.id)
 ORDER BY id FOR NO KEY UPDATE;
 UPDATE iam_scim_groups SET version = version + 1, updated_at = CURRENT_TIMESTAMP
 WHERE id IN (SELECT group_id FROM iam_scim_group_members WHERE user_id = OLD.id); RETURN OLD; END; $$;
CREATE INDEX "idx_user-management_secrets_deleted_at" ON "user-management".secrets USING btree (deleted_at);
CREATE INDEX "idx_user-management_secrets_name" ON "user-management".secrets USING btree (name);
CREATE INDEX "idx_user-management_secrets_scope" ON "user-management".secrets USING btree (scope);
CREATE INDEX "idx_user-management_secrets_tenant_id" ON "user-management".secrets USING btree (tenant_id);
CREATE INDEX "idx_user-management_signing_keys_active" ON "user-management".signing_keys USING btree (active);
CREATE INDEX "idx_user-management_signing_keys_deleted_at" ON "user-management".signing_keys USING btree (deleted_at);
CREATE INDEX "idx_user-management_signing_keys_retired_at" ON "user-management".signing_keys USING btree (retired_at);
CREATE INDEX idx_audit_tenant_time ON "user-management".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_dead_letters_kind_time ON "user-management".dead_letters USING btree (kind, occurred_time DESC);
CREATE INDEX idx_dead_letters_tenant_time ON "user-management".dead_letters USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_dead_letters_time ON "user-management".dead_letters USING btree (occurred_time DESC);
CREATE INDEX idx_iam_favourites_tenant_id ON "user-management".iam_favourites USING btree (tenant_id);
CREATE INDEX idx_iam_identities_deleted_at ON "user-management".iam_identities USING btree (deleted_at);
CREATE INDEX idx_iam_idp_connection_domains_connection ON "user-management".iam_idp_connection_domains USING btree (connection_id);
CREATE INDEX idx_iam_invitations_invited_by ON "user-management".iam_invitations USING btree (invited_by);
CREATE INDEX idx_iam_invitations_membership ON "user-management".iam_invitations USING btree (membership_id);
CREATE INDEX idx_iam_invitations_tenant ON "user-management".iam_invitations USING btree (tenant_id);
CREATE INDEX idx_iam_memberships_deleted_at ON "user-management".iam_memberships USING btree (deleted_at);
CREATE INDEX idx_iam_memberships_managed_by ON "user-management".iam_memberships USING btree (managed_by);
CREATE INDEX idx_iam_mfa_source_failures_updated_at ON "user-management".iam_mfa_source_failures USING btree (updated_at);
CREATE INDEX idx_iam_oauth_clients_deleted_at ON "user-management".iam_oauth_clients USING btree (deleted_at);
CREATE INDEX idx_iam_report_permissions_membership ON "user-management".iam_report_permissions USING btree (membership_id);
CREATE INDEX idx_iam_report_permissions_tenant ON "user-management".iam_report_permissions USING btree (tenant_id);
CREATE INDEX idx_iam_roles_deleted_at ON "user-management".iam_roles USING btree (deleted_at);
CREATE INDEX idx_iam_saml_assertions_expires ON "user-management".iam_saml_assertions USING btree (connection_id, expires_at);
CREATE INDEX idx_iam_saml_assertions_tenant_id ON "user-management".iam_saml_assertions USING btree (tenant_id);
CREATE INDEX idx_iam_saml_certificates_tenant_id ON "user-management".iam_saml_certificates USING btree (tenant_id);
CREATE INDEX idx_iam_scim_directories_tenant_id ON "user-management".iam_scim_directories USING btree (tenant_id);
CREATE INDEX idx_iam_scim_group_members_tenant_id ON "user-management".iam_scim_group_members USING btree (tenant_id);
CREATE INDEX idx_iam_scim_group_members_user_id ON "user-management".iam_scim_group_members USING btree (user_id);
CREATE INDEX idx_iam_scim_groups_tenant_id ON "user-management".iam_scim_groups USING btree (tenant_id);
CREATE INDEX idx_iam_scim_live ON "user-management".iam_scim_tokens USING btree (directory_id, revoked_at, expires_at);
CREATE INDEX idx_iam_scim_tokens_tenant_id ON "user-management".iam_scim_tokens USING btree (tenant_id);
CREATE INDEX idx_iam_scim_users_tenant_id ON "user-management".iam_scim_users USING btree (tenant_id);
CREATE INDEX idx_iam_service_account_secrets_account ON "user-management".iam_service_account_secrets USING btree (service_account_id);
CREATE INDEX idx_iam_tenant_purges_completed_at ON "user-management".iam_tenant_purges USING btree (completed_at);
CREATE INDEX idx_iam_tenant_tiers_deleted_at ON "user-management".iam_tenant_tiers USING btree (deleted_at);
CREATE INDEX idx_iam_tenants_deleted_at ON "user-management".iam_tenants USING btree (deleted_at);
CREATE INDEX idx_iam_tenants_purge_state ON "user-management".iam_tenants USING btree (purge_state);
CREATE INDEX idx_iam_tenants_tier_id ON "user-management".iam_tenants USING btree (tier_id);
CREATE INDEX ix_control_interval_vpartition ON "user-management".iam_control_placement_intervals USING btree (vpartition) WHERE (broken_generation IS NULL);
CREATE INDEX ix_control_request_resume ON "user-management".iam_control_activation_requests USING btree (lease_until NULLS FIRST, updated_at, tenant_id) WHERE (finished_at IS NULL);
CREATE SCHEMA "user-management";
CREATE SEQUENCE "user-management".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".dead_letters_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_agent_policies_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_agent_policy_versions_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_favourites_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_identities_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_identity_links_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_idp_connection_domains_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_idp_connections_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_idp_role_mappings_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_invitations_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_memberships_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_mfa_factors_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_mfa_recovery_codes_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_oauth_clients_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_report_permissions_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_roles_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_saml_certificates_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_scim_directories_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_scim_tokens_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_service_account_secrets_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_service_accounts_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_sso_link_requests_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_tenant_purge_stores_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_tenant_purges_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_tenant_tiers_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".iam_tenants_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".secrets_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "user-management".signing_keys_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "user-management".audit_events (
 id bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 tenant_id text,
 category text NOT NULL,
 actor text,
 table_name text,
 operation text NOT NULL,
 entity_pk text,
 entity_label text,
 rows_affected bigint,
 client_id text,
 session_id text,
 on_behalf_of text,
 proposal text
);
CREATE TABLE "user-management".dead_letters (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 kind character varying(64) NOT NULL,
 reason character varying(32) NOT NULL,
 source character varying(64) NOT NULL,
 summary text NOT NULL,
 detail text,
 attempts bigint,
 subject character varying(512),
 sequence bigint,
 correlation character varying(128),
 reference character varying(256),
 stream_seq bigint NOT NULL,
 append_time timestamp with time zone NOT NULL,
 payload bytea
);
CREATE TABLE "user-management".iam_agent_policies (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 draft jsonb,
 draft_updated_at timestamp with time zone,
 draft_updated_by character varying(256),
 published_version bigint DEFAULT 0 NOT NULL,
 operator_suspended boolean DEFAULT false NOT NULL,
 suspended_at timestamp with time zone,
 suspended_by character varying(256),
 tenant_actuation_off boolean DEFAULT false NOT NULL,
 actuation_off_at timestamp with time zone,
 actuation_off_by character varying(256),
 actuation_generation bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "user-management".iam_agent_policy_versions (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 version bigint NOT NULL,
 document jsonb NOT NULL,
 origin character varying(32) NOT NULL,
 published_by character varying(256) NOT NULL
);
CREATE TABLE "user-management".iam_control_activation_events (
 tenant_id character varying(128) NOT NULL,
 epoch bigint NOT NULL,
 step text NOT NULL,
 incarnation bigint NOT NULL,
 revision bigint NOT NULL,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 CONSTRAINT control_epoch_positive CHECK ((epoch > 0)),
 CONSTRAINT control_incarnation_positive CHECK ((incarnation > 0)),
 CONSTRAINT control_revision_positive CHECK ((revision > 0)),
 CONSTRAINT control_step_known CHECK ((step = ANY (ARRAY['PREPARE'::text, 'QUIESCE'::text, 'COMMIT'::text, 'device-management'::text, 'command-delivery'::text])))
);
CREATE TABLE "user-management".iam_control_activation_receipts (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 placement_group integer NOT NULL,
 placement_epoch bigint NOT NULL,
 epoch bigint NOT NULL,
 revision bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 target character varying(16) NOT NULL,
 proof_round bigint NOT NULL,
 owner character varying(32) NOT NULL,
 subject character varying(128) NOT NULL,
 kind character varying(32) NOT NULL,
 erasure_epoch bigint,
 census_hash bytea NOT NULL,
 evidence_hash bytea NOT NULL,
 evidence bytea NOT NULL,
 observed_at timestamp with time zone NOT NULL,
 created_at timestamp with time zone NOT NULL,
 valid_until timestamp with time zone,
 CONSTRAINT control_receipt_erasure CHECK ((((owner)::text = 'user-management'::text) = (erasure_epoch IS NULL))),
 CONSTRAINT control_receipt_producer CHECK (((((owner)::text = 'user-management'::text) AND ((kind)::text = ANY ((ARRAY['CENSUS'::character varying, 'RELEASE'::character varying, 'ABORT'::character varying])::text[]))) OR (((owner)::text = 'device-management'::text) AND ((kind)::text = ANY ((ARRAY['STAGED'::character varying, 'WRITERS_IDLE'::character varying, 'ACK'::character varying, 'RELEASED'::character varying, 'ABORTED'::character varying])::text[]))) OR (((owner)::text = 'command-delivery'::text) AND ((kind)::text = ANY ((ARRAY['STAGED'::character varying, 'WRITERS_IDLE'::character varying, 'GRANTS_CLEAR'::character varying, 'HANDOFFS_CLEAR'::character varying, 'ACK'::character varying, 'RELEASED'::character varying, 'ABORTED'::character varying])::text[]))) OR (((owner)::text = 'update-management'::text) AND ((kind)::text = ANY ((ARRAY['STAGED'::character varying, 'ISSUER_IDLE'::character varying, 'GRANTS_CLEAR'::character varying, 'RELEASED'::character varying])::text[]))))),
 CONSTRAINT control_receipt_subject CHECK ((((kind)::text = ANY ((ARRAY['ISSUER_IDLE'::character varying, 'HANDOFFS_CLEAR'::character varying])::text[])) = ((subject)::text <> 'store'::text))),
 CONSTRAINT iam_control_activation_receipts_census_hash_check CHECK ((octet_length(census_hash) = 32)),
 CONSTRAINT iam_control_activation_receipts_check CHECK ((isfinite(valid_until) AND (valid_until > observed_at))),
 CONSTRAINT iam_control_activation_receipts_created_at_check CHECK (isfinite(created_at)),
 CONSTRAINT iam_control_activation_receipts_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT iam_control_activation_receipts_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT iam_control_activation_receipts_evidence_check CHECK (((octet_length(evidence) >= 1) AND (octet_length(evidence) <= 65536))),
 CONSTRAINT iam_control_activation_receipts_evidence_hash_check CHECK ((octet_length(evidence_hash) = 32)),
 CONSTRAINT iam_control_activation_receipts_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_activation_receipts_observed_at_check CHECK (isfinite(observed_at)),
 CONSTRAINT iam_control_activation_receipts_owner_check CHECK (((owner)::text = ANY ((ARRAY['user-management'::character varying, 'device-management'::character varying, 'command-delivery'::character varying, 'update-management'::character varying])::text[]))),
 CONSTRAINT iam_control_activation_receipts_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT iam_control_activation_receipts_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT iam_control_activation_receipts_proof_round_check CHECK ((proof_round > 0)),
 CONSTRAINT iam_control_activation_receipts_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT iam_control_activation_receipts_revision_check CHECK ((revision > 0)),
 CONSTRAINT iam_control_activation_receipts_subject_check CHECK (((subject)::text <> ''::text)),
 CONSTRAINT iam_control_activation_receipts_target_check CHECK (((target)::text = ANY ((ARRAY['SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))),
 CONSTRAINT iam_control_activation_receipts_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "user-management".iam_control_activation_requests (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 placement_group integer NOT NULL,
 placement_epoch bigint NOT NULL,
 epoch bigint NOT NULL,
 revision bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 target character varying(16) NOT NULL,
 expected_revision bigint NOT NULL,
 expected_effective_revision bigint NOT NULL,
 request_hash bytea NOT NULL,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 phase character varying(16) NOT NULL,
 proof_round bigint NOT NULL,
 lease_owner character varying(128),
 lease_until timestamp with time zone,
 lease_generation bigint NOT NULL,
 created_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 finished_at timestamp with time zone,
 CONSTRAINT control_request_expected CHECK ((expected_effective_revision >= expected_revision)),
 CONSTRAINT control_request_finished CHECK ((finished_at >= created_at)),
 CONSTRAINT control_request_lease CHECK (((lease_owner IS NULL) = (lease_until IS NULL))),
 CONSTRAINT control_request_revision CHECK ((revision > expected_effective_revision)),
 CONSTRAINT control_request_terminal CHECK ((((phase)::text = ANY ((ARRAY['COMPLETE'::character varying, 'ABORTED'::character varying])::text[])) = (finished_at IS NOT NULL))),
 CONSTRAINT control_request_unleased CHECK (((finished_at IS NULL) OR (lease_owner IS NULL))),
 CONSTRAINT control_request_updated CHECK ((updated_at >= created_at)),
 CONSTRAINT iam_control_activation_requests_actor_check CHECK ((length(btrim((actor)::text)) > 0)),
 CONSTRAINT iam_control_activation_requests_created_at_check CHECK (isfinite(created_at)),
 CONSTRAINT iam_control_activation_requests_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT iam_control_activation_requests_expected_revision_check CHECK ((expected_revision >= 0)),
 CONSTRAINT iam_control_activation_requests_finished_at_check CHECK (isfinite(finished_at)),
 CONSTRAINT iam_control_activation_requests_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_activation_requests_lease_generation_check CHECK ((lease_generation >= 0)),
 CONSTRAINT iam_control_activation_requests_lease_owner_check CHECK ((length(btrim((lease_owner)::text)) > 0)),
 CONSTRAINT iam_control_activation_requests_lease_until_check CHECK (isfinite(lease_until)),
 CONSTRAINT iam_control_activation_requests_phase_check CHECK (((phase)::text = ANY ((ARRAY['PREPARE'::character varying, 'DRAIN'::character varying, 'QUIESCE'::character varying, 'COMMIT'::character varying, 'ACK'::character varying, 'RELEASE'::character varying, 'COMPLETE'::character varying, 'ABORTED'::character varying])::text[]))),
 CONSTRAINT iam_control_activation_requests_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT iam_control_activation_requests_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT iam_control_activation_requests_proof_round_check CHECK ((proof_round > 0)),
 CONSTRAINT iam_control_activation_requests_reason_check CHECK ((length(btrim((reason)::text)) > 0)),
 CONSTRAINT iam_control_activation_requests_request_hash_check CHECK ((octet_length(request_hash) = 32)),
 CONSTRAINT iam_control_activation_requests_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT iam_control_activation_requests_revision_check CHECK ((revision > 0)),
 CONSTRAINT iam_control_activation_requests_target_check CHECK (((target)::text = ANY ((ARRAY['SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))),
 CONSTRAINT iam_control_activation_requests_tenant_id_check CHECK (((tenant_id)::text <> ''::text)),
 CONSTRAINT iam_control_activation_requests_updated_at_check CHECK (isfinite(updated_at))
);
CREATE TABLE "user-management".iam_control_activation_returns (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 after_epoch bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 request_hash bytea NOT NULL,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 CONSTRAINT iam_control_activation_returns_actor_check CHECK ((length(btrim((actor)::text)) > 0)),
 CONSTRAINT iam_control_activation_returns_after_epoch_check CHECK ((after_epoch > 0)),
 CONSTRAINT iam_control_activation_returns_created_at_check CHECK (isfinite(created_at)),
 CONSTRAINT iam_control_activation_returns_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_activation_returns_reason_check CHECK ((length(btrim((reason)::text)) > 0)),
 CONSTRAINT iam_control_activation_returns_request_hash_check CHECK ((octet_length(request_hash) = 32)),
 CONSTRAINT iam_control_activation_returns_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT iam_control_activation_returns_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "user-management".iam_control_activation_signing_keys (
 key_id character varying(64) NOT NULL,
 public_key bytea NOT NULL,
 active boolean NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT control_signer_instance_scope CHECK ((tenant_id IS NULL)),
 CONSTRAINT control_signer_kid_length CHECK ((length((key_id)::text) = 64)),
 CONSTRAINT control_signer_public_length CHECK ((length(public_key) = 32))
);
CREATE TABLE "user-management".iam_control_admission_policy_revisions (
 tenant_id character varying(128) NOT NULL,
 revision bigint NOT NULL,
 requested character varying(16) NOT NULL,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 CONSTRAINT iam_control_admission_policy_revisions_requested_check CHECK (((((tenant_id)::text = ''::text) AND ((requested)::text = 'SHADOW'::text)) OR (((tenant_id)::text <> ''::text) AND ((requested)::text = ANY ((ARRAY['INHERIT'::character varying, 'SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))))),
 CONSTRAINT iam_control_admission_policy_revisions_revision_check CHECK ((revision > 0))
);
CREATE TABLE "user-management".iam_control_delivery_recovery (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 epoch bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 target character varying(16) NOT NULL,
 revision bigint NOT NULL,
 placement_group integer NOT NULL,
 placement_epoch bigint NOT NULL,
 proof_round bigint NOT NULL,
 census_hash bytea NOT NULL,
 device_floor bigint NOT NULL,
 command_floor bigint NOT NULL,
 reason character varying(32) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 device_hold_ack bytea,
 command_hold_ack bytea,
 CONSTRAINT iam_control_delivery_recovery_census_hash_check CHECK ((octet_length(census_hash) = 32)),
 CONSTRAINT iam_control_delivery_recovery_command_floor_check CHECK ((command_floor >= 0)),
 CONSTRAINT iam_control_delivery_recovery_command_hold_ack_check CHECK (((octet_length(command_hold_ack) >= 1) AND (octet_length(command_hold_ack) <= 65536))),
 CONSTRAINT iam_control_delivery_recovery_created_at_check CHECK (isfinite(created_at)),
 CONSTRAINT iam_control_delivery_recovery_device_floor_check CHECK ((device_floor >= 0)),
 CONSTRAINT iam_control_delivery_recovery_device_hold_ack_check CHECK (((octet_length(device_hold_ack) >= 1) AND (octet_length(device_hold_ack) <= 65536))),
 CONSTRAINT iam_control_delivery_recovery_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT iam_control_delivery_recovery_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_delivery_recovery_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT iam_control_delivery_recovery_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT iam_control_delivery_recovery_proof_round_check CHECK ((proof_round > 0)),
 CONSTRAINT iam_control_delivery_recovery_reason_check CHECK (((reason)::text = ANY ((ARRAY['PARTICIPATION_LOST'::character varying, 'EXCLUSION_LOST'::character varying])::text[]))),
 CONSTRAINT iam_control_delivery_recovery_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT iam_control_delivery_recovery_revision_check CHECK ((revision > 0)),
 CONSTRAINT iam_control_delivery_recovery_target_check CHECK (((target)::text = 'ENFORCE'::text)),
 CONSTRAINT iam_control_delivery_recovery_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "user-management".iam_control_placement_intervals (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 first_epoch bigint NOT NULL,
 vpartition integer NOT NULL,
 shard_group integer NOT NULL,
 from_generation bigint NOT NULL,
 broken_generation bigint,
 protected boolean DEFAULT true NOT NULL,
 created_at timestamp with time zone NOT NULL,
 CONSTRAINT control_interval_closed_unprotected CHECK (((broken_generation IS NULL) OR (NOT protected))),
 CONSTRAINT iam_control_placement_intervals_check CHECK ((broken_generation > from_generation)),
 CONSTRAINT iam_control_placement_intervals_first_epoch_check CHECK ((first_epoch > 0)),
 CONSTRAINT iam_control_placement_intervals_from_generation_check CHECK ((from_generation >= 0)),
 CONSTRAINT iam_control_placement_intervals_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_placement_intervals_shard_group_check CHECK ((shard_group >= 0)),
 CONSTRAINT iam_control_placement_intervals_tenant_id_check CHECK (((tenant_id)::text <> ''::text)),
 CONSTRAINT iam_control_placement_intervals_vpartition_check CHECK ((vpartition >= 0))
);
CREATE TABLE "user-management".iam_control_policy_epoch_version (
 singleton boolean NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT iam_control_policy_epoch_version_singleton_check CHECK (singleton),
 CONSTRAINT iam_control_policy_epoch_version_tenant_id_check CHECK ((tenant_id IS NULL))
);
CREATE TABLE "user-management".iam_control_return_confirmations (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 claim_generation bigint NOT NULL,
 epoch bigint NOT NULL,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 incident character varying(256) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 CONSTRAINT iam_control_return_confirmations_actor_check CHECK (((actor)::text <> ''::text)),
 CONSTRAINT iam_control_return_confirmations_claim_generation_check CHECK ((claim_generation >= 0)),
 CONSTRAINT iam_control_return_confirmations_created_at_check CHECK (isfinite(created_at)),
 CONSTRAINT iam_control_return_confirmations_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT iam_control_return_confirmations_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_return_confirmations_incident_check CHECK ((length(btrim((incident)::text)) > 0)),
 CONSTRAINT iam_control_return_confirmations_reason_check CHECK ((length(btrim((reason)::text)) > 0)),
 CONSTRAINT iam_control_return_confirmations_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT iam_control_return_confirmations_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "user-management".iam_control_shadow_receipts (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 request_hash bytea NOT NULL,
 revision bigint NOT NULL,
 CONSTRAINT iam_control_shadow_receipts_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT iam_control_shadow_receipts_request_hash_check CHECK ((octet_length(request_hash) = 32)),
 CONSTRAINT iam_control_shadow_receipts_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT iam_control_shadow_receipts_revision_check CHECK ((revision > 0)),
 CONSTRAINT iam_control_shadow_receipts_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "user-management".iam_favourites (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 membership_id bigint NOT NULL,
 kind character varying(16) NOT NULL,
 page_key character varying(64) NOT NULL,
 record_id bigint NOT NULL
);
CREATE TABLE "user-management".iam_identities (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 email character varying(256) NOT NULL,
 first_name character varying(128),
 last_name character varying(128),
 enabled boolean DEFAULT true NOT NULL,
 password_hash character varying(256) NOT NULL,
 session_epoch character varying(64) DEFAULT ''::character varying NOT NULL,
 password_from_invitation boolean DEFAULT false NOT NULL
);
CREATE TABLE "user-management".iam_identity_links (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 identity_id bigint NOT NULL,
 connection_id bigint NOT NULL,
 subject character varying(512) NOT NULL,
 created_by character varying(256) DEFAULT ''::character varying NOT NULL
);
CREATE TABLE "user-management".iam_identity_system_roles (
 identity_id bigint NOT NULL,
 role_id bigint NOT NULL
);
CREATE TABLE "user-management".iam_idp_connection_domains (
 id bigint NOT NULL,
 domain character varying(253) NOT NULL,
 connection_id bigint NOT NULL,
 verified_at timestamp with time zone NOT NULL,
 verified_by character varying(256) NOT NULL
);
CREATE TABLE "user-management".iam_idp_connection_tenants (
 connection_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL
);
CREATE TABLE "user-management".iam_idp_connections (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 token character varying(128) NOT NULL,
 name character varying(256) NOT NULL,
 kind character varying(16) NOT NULL,
 enabled boolean DEFAULT false NOT NULL,
 issuer character varying(512) NOT NULL,
 client_id character varying(256) NOT NULL,
 client_secret_ref character varying(256) DEFAULT ''::character varying NOT NULL,
 scopes text,
 email_claim character varying(64) DEFAULT 'email'::character varying NOT NULL,
 groups_claim character varying(64) DEFAULT ''::character varying NOT NULL,
 required_claims text,
 required_amr text,
 jit_enabled boolean DEFAULT false NOT NULL,
 default_tenant_roles text,
 session_max_age_seconds bigint DEFAULT 43200 NOT NULL,
 discovery_snapshot text,
 discovery_approved_at timestamp with time zone,
 discovery_approved_by character varying(256) DEFAULT ''::character varying NOT NULL,
 provider_sign_out boolean DEFAULT false NOT NULL,
 ca_bundle text DEFAULT ''::text NOT NULL,
 protocol character varying(16) DEFAULT 'oidc'::character varying NOT NULL,
 CONSTRAINT chk_iam_idp_connections_protocol CHECK ((((protocol)::text = 'oidc'::text) OR (((protocol)::text = 'saml'::text) AND ((kind)::text = 'tenant'::text) AND (enabled = false) AND (jit_enabled = false) AND (discovery_snapshot IS NULL) AND (discovery_approved_at IS NULL))))
);
CREATE TABLE "user-management".iam_idp_role_mappings (
 id bigint NOT NULL,
 connection_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 group_value character varying(512) NOT NULL,
 role_id bigint NOT NULL
);
CREATE TABLE "user-management".iam_invitations (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 membership_id bigint NOT NULL,
 token_digest bytea NOT NULL,
 invited_by bigint,
 expires_at timestamp with time zone NOT NULL,
 accepted_at timestamp with time zone,
 revoked_at timestamp with time zone
);
CREATE TABLE "user-management".iam_membership_tenant_roles (
 membership_id bigint NOT NULL,
 role_id bigint NOT NULL
);
CREATE TABLE "user-management".iam_memberships (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 identity_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 enabled boolean DEFAULT true NOT NULL,
 managed_by bigint,
 scope jsonb,
 admits_invited_password boolean DEFAULT false NOT NULL
);
CREATE TABLE "user-management".iam_mfa_factors (
 id bigint NOT NULL,
 identity_id bigint NOT NULL,
 kind character varying(16) NOT NULL,
 state character varying(16) NOT NULL,
 secret_name character varying(128) NOT NULL,
 last_step bigint DEFAULT 0 NOT NULL,
 failed_count bigint DEFAULT 0 NOT NULL,
 locked_until timestamp with time zone,
 created_at timestamp with time zone,
 confirmed_at timestamp with time zone,
 last_used_at timestamp with time zone,
 CONSTRAINT chk_iam_mfa_factors_kind CHECK (((kind)::text = 'totp'::text)),
 CONSTRAINT chk_iam_mfa_factors_state CHECK (((state)::text = ANY ((ARRAY['pending'::character varying, 'active'::character varying])::text[])))
);
CREATE TABLE "user-management".iam_mfa_recovery_codes (
 id bigint NOT NULL,
 identity_id bigint NOT NULL,
 digest character varying(64) NOT NULL,
 used_at timestamp with time zone
);
CREATE TABLE "user-management".iam_mfa_source_failures (
 factor_id bigint NOT NULL,
 source_key character varying(64) NOT NULL,
 failed_count bigint DEFAULT 0 NOT NULL,
 locked_until timestamp with time zone,
 updated_at timestamp with time zone NOT NULL
);
CREATE TABLE "user-management".iam_oauth_clients (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 name character varying(128),
 description character varying(1024),
 client_id character varying(128) NOT NULL,
 redirect_uris text,
 scopes text,
 enabled boolean DEFAULT true NOT NULL,
 secret_hash character varying(100)
);
CREATE TABLE "user-management".iam_partition_config (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 p bigint NOT NULL,
 generation bigint DEFAULT 0 NOT NULL,
 CONSTRAINT chk_iam_partition_config_generation CHECK ((generation >= 0)),
 CONSTRAINT chk_iam_partition_config_p CHECK (((p >= 1) AND (p <= 1024))),
 CONSTRAINT chk_iam_partition_config_singleton CHECK ((id = 1))
);
CREATE TABLE "user-management".iam_report_permissions (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 token character varying(36) NOT NULL,
 tenant_id character varying(128) NOT NULL,
 membership_id bigint NOT NULL,
 scope jsonb,
 identity_incarnation character varying(128) NOT NULL,
 sign_in_method character varying(16) NOT NULL,
 second_factor boolean DEFAULT false NOT NULL,
 connection_id bigint DEFAULT 0 NOT NULL,
 link_id bigint DEFAULT 0 NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 revoked_at timestamp with time zone
);
CREATE TABLE "user-management".iam_roles (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 name character varying(128),
 description character varying(1024),
 scope character varying(16) NOT NULL,
 token character varying(128) NOT NULL,
 authorities text,
 tenant_id character varying(128)
);
CREATE TABLE "user-management".iam_saml_assertions (
 connection_id bigint NOT NULL,
 assertion_id character varying(256) NOT NULL,
 tenant_id character varying(128) NOT NULL,
 expires_at timestamp with time zone NOT NULL
);
CREATE TABLE "user-management".iam_saml_certificates (
 id bigint NOT NULL,
 connection_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 fingerprint character varying(64) NOT NULL,
 key_digest character varying(64) NOT NULL,
 certificate text NOT NULL,
 not_before timestamp with time zone NOT NULL,
 not_after timestamp with time zone NOT NULL,
 state character varying(16) NOT NULL,
 staged_at timestamp with time zone NOT NULL,
 staged_by character varying(256) NOT NULL,
 confirmed_at timestamp with time zone,
 confirmed_by character varying(256) DEFAULT ''::character varying NOT NULL,
 retired_at timestamp with time zone,
 retired_by character varying(256) DEFAULT ''::character varying NOT NULL,
 CONSTRAINT chk_iam_saml_certificates_state CHECK (((((state)::text = 'staged'::text) AND (confirmed_at IS NULL) AND (retired_at IS NULL)) OR (((state)::text = 'active'::text) AND (confirmed_at IS NOT NULL) AND ((confirmed_by)::text <> ''::text) AND (retired_at IS NULL)) OR (((state)::text = 'retired'::text) AND (retired_at IS NOT NULL))))
);
CREATE TABLE "user-management".iam_saml_connections (
 connection_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 tenant_incarnation bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 sso_url character varying(2048) DEFAULT ''::character varying NOT NULL,
 sso_url_approved_at timestamp with time zone,
 sso_url_approved_by character varying(256) DEFAULT ''::character varying NOT NULL,
 pending_sso_url character varying(2048) DEFAULT ''::character varying NOT NULL,
 enabled boolean DEFAULT false NOT NULL,
 trust_revision bigint DEFAULT 1 NOT NULL,
 allowed_authn_contexts text DEFAULT '[]'::text NOT NULL,
 CONSTRAINT chk_iam_saml_connections_enabled CHECK (((NOT enabled) OR ((sso_url)::text <> ''::text))),
 CONSTRAINT chk_iam_saml_connections_sso_url CHECK ((((sso_url)::text = ''::text) OR ((sso_url_approved_at IS NOT NULL) AND ((sso_url_approved_by)::text <> ''::text))))
);
CREATE TABLE "user-management".iam_scim_directories (
 id bigint NOT NULL,
 connection_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 tenant_incarnation bigint NOT NULL,
 active boolean DEFAULT false NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 grants_from_scim boolean DEFAULT false NOT NULL
);
CREATE TABLE "user-management".iam_scim_group_members (
 group_id character varying(36) NOT NULL,
 user_id character varying(36) NOT NULL,
 directory_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL
);
CREATE TABLE "user-management".iam_scim_groups (
 id character varying(36) NOT NULL,
 directory_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 display_name character varying(256) NOT NULL,
 external_id character varying(512) NOT NULL,
 version bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone
);
CREATE TABLE "user-management".iam_scim_tokens (
 id bigint NOT NULL,
 directory_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 digest character varying(128) NOT NULL,
 key_id character varying(32) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 revoked_at timestamp with time zone,
 created_by character varying(256) NOT NULL
);
CREATE TABLE "user-management".iam_scim_users (
 id character varying(36) NOT NULL,
 directory_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 external_id character varying(512) NOT NULL,
 identity_id bigint NOT NULL,
 user_name character varying(256) NOT NULL,
 display_name character varying(256) NOT NULL,
 active boolean NOT NULL,
 version bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone
);
CREATE TABLE "user-management".iam_service_account_roles (
 service_account_id bigint NOT NULL,
 role_id bigint NOT NULL
);
CREATE TABLE "user-management".iam_service_account_secrets (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 service_account_id bigint NOT NULL,
 digest character varying(128) NOT NULL,
 hint character varying(8) NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 last_used_at timestamp with time zone
);
CREATE TABLE "user-management".iam_service_accounts (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 name character varying(128),
 description character varying(1024),
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 client_id character varying(64) NOT NULL,
 enabled boolean NOT NULL,
 scope jsonb,
 created_by character varying(256),
 agent boolean DEFAULT false NOT NULL
);
CREATE TABLE "user-management".iam_sso_link_requests (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 connection_id bigint NOT NULL,
 subject character varying(512) NOT NULL,
 email character varying(256) NOT NULL,
 claims_digest character varying(128) DEFAULT ''::character varying NOT NULL
);
CREATE TABLE "user-management".iam_tenant_purge_stores (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_purge_id bigint NOT NULL,
 store character varying(32) NOT NULL,
 complete boolean DEFAULT false NOT NULL,
 rows bigint DEFAULT 0 NOT NULL,
 deferred text,
 failure text,
 attempted_at timestamp with time zone,
 clean_since timestamp with time zone,
 note text
);
CREATE TABLE "user-management".iam_tenant_purges (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 completed_at timestamp with time zone,
 rows bigint DEFAULT 0 NOT NULL,
 erased_at timestamp with time zone,
 erased_verified_at timestamp with time zone
);
CREATE TABLE "user-management".iam_tenant_tiers (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 name character varying(128),
 description character varying(1024),
 token character varying(128) NOT NULL,
 config text,
 display_order bigint DEFAULT 0 NOT NULL,
 color character varying(32),
 revision bigint DEFAULT 1 NOT NULL
);
CREATE TABLE "user-management".iam_tenant_token_reservations (
 token character varying NOT NULL COLLATE pg_catalog."C",
 tenant_id character varying,
 CONSTRAINT iam_tenant_token_reservations_tenant_id_check CHECK ((tenant_id IS NULL))
);
CREATE TABLE "user-management".iam_tenant_vpartition_overrides (
 tenant_token character varying(128) NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 vpartition bigint NOT NULL,
 CONSTRAINT chk_iam_tenant_vpartition_overrides_vp CHECK ((vpartition >= 0))
);
CREATE TABLE "user-management".iam_tenants (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 name character varying(128),
 description character varying(1024),
 token character varying(128) NOT NULL,
 enabled boolean DEFAULT true NOT NULL,
 config text,
 tier_id bigint NOT NULL,
 ingest_readings_per_second numeric,
 ingest_burst bigint,
 outbound_calls_per_second numeric,
 outbound_burst bigint,
 branding_title text,
 branding_logo text,
 branding_logo_max_height bigint,
 branding_primary text,
 branding_background text,
 branding_foreground text,
 branding_accent text,
 ai_external_enabled boolean,
 ai_inference_requests_per_minute numeric,
 ai_inference_burst bigint,
 shed_priority bigint,
 purge_state character varying(16) DEFAULT 'active'::character varying NOT NULL,
 purge_epoch timestamp with time zone,
 basemap_tile_url text,
 basemap_attribution text,
 basemap_center_lat numeric,
 basemap_center_lon numeric,
 basemap_zoom numeric,
 held_command_ceiling bigint,
 geo_fence_position_ceiling bigint,
 geo_fence_ceiling bigint,
 geo_fence_position_budget bigint,
 locale text,
 sso_enforced boolean DEFAULT false NOT NULL,
 provisioning_registrations_per_second numeric,
 provisioning_burst bigint,
 mfa_required boolean DEFAULT false NOT NULL,
 revision bigint DEFAULT 1 NOT NULL,
 control_creation_pending boolean,
 CONSTRAINT chk_iam_tenants_creation_restricted CHECK (((NOT control_creation_pending) OR (NOT enabled)))
);
CREATE TABLE "user-management".iam_vpartition_assignments (
 vpartition bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 shard_group bigint DEFAULT 0 NOT NULL,
 CONSTRAINT chk_iam_vpartition_assignments_group CHECK ((shard_group >= 0)),
 CONSTRAINT chk_iam_vpartition_assignments_vp CHECK ((vpartition >= 0))
);
CREATE TABLE "user-management".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TABLE "user-management".secrets (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 scope character varying(16) NOT NULL,
 name character varying(256) NOT NULL,
 ciphertext bytea NOT NULL,
 nonce bytea NOT NULL,
 wrapped_dek bytea NOT NULL,
 kek_version bigint NOT NULL,
 alg character varying(32) NOT NULL
);
CREATE TABLE "user-management".signing_keys (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 active boolean DEFAULT true NOT NULL,
 public_key_pem text NOT NULL,
 retired_at timestamp with time zone
);
CREATE TABLE "user-management".system_settings (
 key character varying(190) NOT NULL,
 value jsonb NOT NULL,
 updated_at timestamp with time zone,
 updated_by character varying(190)
);
CREATE TABLE "user-management".user_management_migrations (
 id character varying(255) NOT NULL
);
CREATE TRIGGER guard_control_placement_assignment AFTER DELETE OR UPDATE ON "user-management".iam_vpartition_assignments FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_placement_assignment();
CREATE TRIGGER guard_control_placement_override AFTER INSERT OR DELETE OR UPDATE ON "user-management".iam_tenant_vpartition_overrides FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_placement_override();
CREATE TRIGGER guard_control_policy_epoch BEFORE INSERT ON "user-management".iam_control_admission_policy_revisions FOR EACH ROW EXECUTE FUNCTION "user-management".guard_control_policy_epoch();
CREATE TRIGGER guard_tenant_purge_epoch BEFORE UPDATE ON "user-management".iam_tenants FOR EACH ROW WHEN ((((new.purge_state)::text = 'purging'::text) AND ((old.purge_state)::text IS DISTINCT FROM (new.purge_state)::text))) EXECUTE FUNCTION "user-management".guard_tenant_purge_epoch();
CREATE TRIGGER guard_tenant_token BEFORE INSERT OR DELETE OR UPDATE OF token ON "user-management".iam_tenants FOR EACH ROW EXECUTE FUNCTION "user-management".guard_tenant_token();
CREATE TRIGGER mark_control_policy_epoch AFTER INSERT OR UPDATE ON "user-management".iam_control_activation_requests FOR EACH ROW EXECUTE FUNCTION "user-management".mark_control_policy_epoch();
CREATE TRIGGER preserve_tier_fleet_limits BEFORE UPDATE OF config ON "user-management".iam_tenant_tiers FOR EACH ROW WHEN (((new.revision = old.revision) AND (new.config IS DISTINCT FROM old.config))) EXECUTE FUNCTION "user-management".preserve_tier_fleet_limits();
CREATE TRIGGER retain_control_signer_keys BEFORE DELETE OR UPDATE OF key_id, public_key ON "user-management".iam_control_activation_signing_keys FOR EACH ROW EXECUTE FUNCTION "user-management".refuse_control_signer_key_removal();
CREATE TRIGGER retain_control_signer_table BEFORE TRUNCATE ON "user-management".iam_control_activation_signing_keys FOR EACH STATEMENT EXECUTE FUNCTION "user-management".refuse_control_signer_key_removal();
CREATE TRIGGER retain_tenant_token BEFORE DELETE OR UPDATE OF token ON "user-management".iam_tenant_purges FOR EACH ROW EXECUTE FUNCTION "user-management".guard_tenant_token();
CREATE TRIGGER retain_tenant_token_reservation BEFORE DELETE OR UPDATE OF token ON "user-management".iam_tenant_token_reservations FOR EACH ROW EXECUTE FUNCTION "user-management".guard_tenant_token();
CREATE TRIGGER scim_user_removal BEFORE DELETE ON "user-management".iam_scim_users FOR EACH ROW EXECUTE FUNCTION "user-management".scim_user_removal();
CREATE UNIQUE INDEX idx_dead_letters_stream_seq ON "user-management".dead_letters USING btree (stream_seq, append_time);
CREATE UNIQUE INDEX idx_iam_agent_policies_tenant ON "user-management".iam_agent_policies USING btree (tenant_id);
CREATE UNIQUE INDEX idx_iam_agent_policy_versions_tenant_version ON "user-management".iam_agent_policy_versions USING btree (tenant_id, version);
CREATE UNIQUE INDEX idx_iam_favourite_target ON "user-management".iam_favourites USING btree (membership_id, kind, page_key, record_id);
CREATE UNIQUE INDEX idx_iam_identities_email ON "user-management".iam_identities USING btree (email);
CREATE UNIQUE INDEX idx_iam_identity_links_connection_identity ON "user-management".iam_identity_links USING btree (connection_id, identity_id);
CREATE UNIQUE INDEX idx_iam_identity_links_connection_subject ON "user-management".iam_identity_links USING btree (connection_id, subject);
CREATE UNIQUE INDEX idx_iam_idp_connection_domains_domain ON "user-management".iam_idp_connection_domains USING btree (domain);
CREATE UNIQUE INDEX idx_iam_idp_connections_token ON "user-management".iam_idp_connections USING btree (token);
CREATE UNIQUE INDEX idx_iam_idp_role_mappings_unique ON "user-management".iam_idp_role_mappings USING btree (connection_id, tenant_id, group_value, role_id);
CREATE UNIQUE INDEX idx_iam_invitations_digest ON "user-management".iam_invitations USING btree (token_digest);
CREATE UNIQUE INDEX idx_iam_membership_identity_tenant ON "user-management".iam_memberships USING btree (identity_id, tenant_id);
CREATE UNIQUE INDEX idx_iam_mfa_factors_identity_kind ON "user-management".iam_mfa_factors USING btree (identity_id, kind);
CREATE UNIQUE INDEX idx_iam_mfa_recovery_codes_identity_digest ON "user-management".iam_mfa_recovery_codes USING btree (identity_id, digest);
CREATE UNIQUE INDEX idx_iam_oauth_clients_client_id ON "user-management".iam_oauth_clients USING btree (client_id);
CREATE UNIQUE INDEX idx_iam_report_permissions_token ON "user-management".iam_report_permissions USING btree (token);
CREATE UNIQUE INDEX idx_iam_roles_catalogue_token ON "user-management".iam_roles USING btree (scope, token) WHERE (tenant_id IS NULL);
CREATE UNIQUE INDEX idx_iam_roles_owned_token ON "user-management".iam_roles USING btree (scope, tenant_id, token) WHERE (tenant_id IS NOT NULL);
CREATE UNIQUE INDEX idx_iam_saml_certificates_fingerprint ON "user-management".iam_saml_certificates USING btree (connection_id, fingerprint);
CREATE UNIQUE INDEX idx_iam_saml_connections_pair ON "user-management".iam_saml_connections USING btree (connection_id, tenant_id);
CREATE UNIQUE INDEX idx_iam_scim_directories_connection_id ON "user-management".iam_scim_directories USING btree (connection_id);
CREATE UNIQUE INDEX idx_iam_scim_pair ON "user-management".iam_scim_directories USING btree (id, tenant_id);
CREATE UNIQUE INDEX idx_iam_scim_subject ON "user-management".iam_scim_users USING btree (directory_id, external_id);
CREATE UNIQUE INDEX idx_iam_scim_tokens_digest ON "user-management".iam_scim_tokens USING btree (digest);
CREATE UNIQUE INDEX idx_iam_scim_users_identity_id ON "user-management".iam_scim_users USING btree (identity_id);
CREATE UNIQUE INDEX idx_iam_scim_users_user_name ON "user-management".iam_scim_users USING btree (user_name);
CREATE UNIQUE INDEX idx_iam_service_accounts_client_id ON "user-management".iam_service_accounts USING btree (client_id);
CREATE UNIQUE INDEX idx_iam_service_accounts_tenant_token ON "user-management".iam_service_accounts USING btree (tenant_id, token);
CREATE UNIQUE INDEX idx_iam_sso_link_requests_connection_subject ON "user-management".iam_sso_link_requests USING btree (connection_id, subject);
CREATE UNIQUE INDEX idx_iam_tenant_tiers_token ON "user-management".iam_tenant_tiers USING btree (token);
CREATE UNIQUE INDEX idx_iam_tenants_token ON "user-management".iam_tenants USING btree (token);
CREATE UNIQUE INDEX idx_scim_group_ext ON "user-management".iam_scim_groups USING btree (directory_id, external_id) WHERE ((external_id)::text <> ''::text);
CREATE UNIQUE INDEX idx_scim_group_name ON "user-management".iam_scim_groups USING btree (directory_id, display_name);
CREATE UNIQUE INDEX idx_scim_group_scope ON "user-management".iam_scim_groups USING btree (id, directory_id, tenant_id);
CREATE UNIQUE INDEX idx_scim_user_scope ON "user-management".iam_scim_users USING btree (id, directory_id, tenant_id);
CREATE UNIQUE INDEX idx_tenant_purge_stores_purge_store ON "user-management".iam_tenant_purge_stores USING btree (tenant_purge_id, store);
CREATE UNIQUE INDEX idx_tenant_purges_token_epoch ON "user-management".iam_tenant_purges USING btree (token, epoch);
CREATE UNIQUE INDEX uix_secrets_tenant_scope_name ON "user-management".secrets USING btree (tenant_id, scope, name) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX ux_control_epoch_decision ON "user-management".iam_control_activation_receipts USING btree (tenant_id, incarnation, epoch) WHERE (((owner)::text = 'user-management'::text) AND ((kind)::text = ANY ((ARRAY['RELEASE'::character varying, 'ABORT'::character varying])::text[])));
CREATE UNIQUE INDEX ux_control_interval_open ON "user-management".iam_control_placement_intervals USING btree (tenant_id, incarnation) WHERE (broken_generation IS NULL);
CREATE UNIQUE INDEX ux_control_request_open ON "user-management".iam_control_activation_requests USING btree (tenant_id) WHERE (finished_at IS NULL);
CREATE UNIQUE INDEX ux_control_signer_active ON "user-management".iam_control_activation_signing_keys USING btree (active) WHERE active;
