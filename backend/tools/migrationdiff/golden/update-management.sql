ALTER SEQUENCE "update-management".artifact_signatures_id_seq OWNED BY "update-management".artifact_signatures.id;
ALTER SEQUENCE "update-management".artifact_signers_id_seq OWNED BY "update-management".artifact_signers.id;
ALTER SEQUENCE "update-management".artifacts_id_seq OWNED BY "update-management".artifacts.id;
ALTER SEQUENCE "update-management".audit_events_id_seq OWNED BY "update-management".audit_events.id;
ALTER SEQUENCE "update-management".device_installed_components_id_seq OWNED BY "update-management".device_installed_components.id;
ALTER SEQUENCE "update-management".secrets_id_seq OWNED BY "update-management".secrets.id;
ALTER SEQUENCE "update-management".update_assignments_id_seq OWNED BY "update-management".update_assignments.id;
ALTER SEQUENCE "update-management".update_attempts_id_seq OWNED BY "update-management".update_attempts.id;
ALTER SEQUENCE "update-management".update_rollout_targets_id_seq OWNED BY "update-management".update_rollout_targets.id;
ALTER SEQUENCE "update-management".update_rollouts_id_seq OWNED BY "update-management".update_rollouts.id;
ALTER TABLE ONLY "update-management".artifact_signatures
 ADD CONSTRAINT artifact_signatures_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".artifact_signatures ALTER COLUMN id SET DEFAULT nextval('"update-management".artifact_signatures_id_seq'::regclass);
ALTER TABLE ONLY "update-management".artifact_signers
 ADD CONSTRAINT artifact_signers_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".artifact_signers ALTER COLUMN id SET DEFAULT nextval('"update-management".artifact_signers_id_seq'::regclass);
ALTER TABLE ONLY "update-management".artifacts
 ADD CONSTRAINT artifacts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".artifacts ALTER COLUMN id SET DEFAULT nextval('"update-management".artifacts_id_seq'::regclass);
ALTER TABLE ONLY "update-management".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".audit_events ALTER COLUMN id SET DEFAULT nextval('"update-management".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "update-management".control_firmware_closures
 ADD CONSTRAINT control_firmware_closures_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "update-management".control_issuer_boots
 ADD CONSTRAINT control_issuer_boots_generation_key UNIQUE (generation);
ALTER TABLE ONLY "update-management".control_issuer_boots
 ADD CONSTRAINT control_issuer_boots_pkey PRIMARY KEY (boot_id);
ALTER TABLE ONLY "update-management".control_issuer_fences
 ADD CONSTRAINT control_issuer_fences_pkey PRIMARY KEY (tenant_id, generation);
ALTER TABLE ONLY "update-management".control_issuer_receipts
 ADD CONSTRAINT control_issuer_receipts_pkey PRIMARY KEY (tenant_id, incarnation, epoch, proof_round, pod_uid);
ALTER TABLE ONLY "update-management".control_issuer_work
 ADD CONSTRAINT control_issuer_work_pkey PRIMARY KEY (tenant_id, work_id);
ALTER TABLE ONLY "update-management".device_deletion_works
 ADD CONSTRAINT device_deletion_works_pkey PRIMARY KEY (tenant_id, device_token, device_incarnation, deleted_at);
ALTER TABLE ONLY "update-management".device_installed_components
 ADD CONSTRAINT device_installed_components_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".device_installed_components ALTER COLUMN id SET DEFAULT nextval('"update-management".device_installed_components_id_seq'::regclass);
ALTER TABLE ONLY "update-management".ota_assignment_receipts
 ADD CONSTRAINT ota_assignment_receipts_pkey PRIMARY KEY (tenant_id, source_instance, operation_id, line_id);
ALTER TABLE ONLY "update-management".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
ALTER TABLE ONLY "update-management".sbom_advisory_pairs
 ADD CONSTRAINT sbom_advisory_pairs_pkey PRIMARY KEY (tenant_id, generation, package_url, advisory_id);
ALTER TABLE ONLY "update-management".sbom_components
 ADD CONSTRAINT sbom_components_pkey PRIMARY KEY (tenant_id, revision, ordinal);
ALTER TABLE ONLY "update-management".sbom_feed_generations
 ADD CONSTRAINT sbom_feed_generations_pkey PRIMARY KEY (tenant_id, generation);
ALTER TABLE ONLY "update-management".sbom_feed_heads
 ADD CONSTRAINT sbom_feed_heads_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "update-management".sbom_finding_pages
 ADD CONSTRAINT sbom_finding_pages_pkey PRIMARY KEY (tenant_id, artifact_id, number);
ALTER TABLE ONLY "update-management".sbom_heads
 ADD CONSTRAINT sbom_heads_pkey PRIMARY KEY (tenant_id, artifact_id);
ALTER TABLE ONLY "update-management".sbom_import_attempts
 ADD CONSTRAINT sbom_import_attempts_pkey PRIMARY KEY (tenant_id, request_id);
ALTER TABLE ONLY "update-management".sbom_revisions
 ADD CONSTRAINT sbom_revisions_pkey PRIMARY KEY (tenant_id, revision);
ALTER TABLE ONLY "update-management".secrets
 ADD CONSTRAINT secrets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".secrets ALTER COLUMN id SET DEFAULT nextval('"update-management".secrets_id_seq'::regclass);
ALTER TABLE ONLY "update-management".unit_admission_gates
 ADD CONSTRAINT unit_admission_gates_pkey PRIMARY KEY (tenant_id, device_id);
ALTER TABLE ONLY "update-management".update_assignments
 ADD CONSTRAINT update_assignments_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".update_assignments ALTER COLUMN id SET DEFAULT nextval('"update-management".update_assignments_id_seq'::regclass);
ALTER TABLE ONLY "update-management".update_attempts
 ADD CONSTRAINT update_attempts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".update_attempts ALTER COLUMN id SET DEFAULT nextval('"update-management".update_attempts_id_seq'::regclass);
ALTER TABLE ONLY "update-management".update_management_migrations
 ADD CONSTRAINT update_management_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".update_rollout_targets
 ADD CONSTRAINT update_rollout_targets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".update_rollout_targets ALTER COLUMN id SET DEFAULT nextval('"update-management".update_rollout_targets_id_seq'::regclass);
ALTER TABLE ONLY "update-management".update_rollouts
 ADD CONSTRAINT update_rollouts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "update-management".update_rollouts ALTER COLUMN id SET DEFAULT nextval('"update-management".update_rollouts_id_seq'::regclass);
CREATE INDEX "idx_update-management_artifact_signatures_artifact_id" ON "update-management".artifact_signatures USING btree (artifact_id);
CREATE INDEX "idx_update-management_artifact_signatures_signer_id" ON "update-management".artifact_signatures USING btree (signer_id);
CREATE INDEX "idx_update-management_artifact_signatures_tenant_id" ON "update-management".artifact_signatures USING btree (tenant_id);
CREATE INDEX "idx_update-management_artifact_signers_tenant_id" ON "update-management".artifact_signers USING btree (tenant_id);
CREATE INDEX "idx_update-management_artifacts_deleted_at" ON "update-management".artifacts USING btree (deleted_at);
CREATE INDEX "idx_update-management_artifacts_tenant_id" ON "update-management".artifacts USING btree (tenant_id);
CREATE INDEX "idx_update-management_artifacts_token" ON "update-management".artifacts USING btree (token);
CREATE INDEX "idx_update-management_secrets_deleted_at" ON "update-management".secrets USING btree (deleted_at);
CREATE INDEX "idx_update-management_secrets_name" ON "update-management".secrets USING btree (name);
CREATE INDEX "idx_update-management_secrets_scope" ON "update-management".secrets USING btree (scope);
CREATE INDEX "idx_update-management_secrets_tenant_id" ON "update-management".secrets USING btree (tenant_id);
CREATE INDEX "idx_update-management_update_assignments_artifact_id" ON "update-management".update_assignments USING btree (artifact_id);
CREATE INDEX "idx_update-management_update_assignments_device_token" ON "update-management".update_assignments USING btree (device_token);
CREATE INDEX "idx_update-management_update_assignments_tenant_id" ON "update-management".update_assignments USING btree (tenant_id);
CREATE INDEX "idx_update-management_update_attempts_tenant_id" ON "update-management".update_attempts USING btree (tenant_id);
CREATE INDEX "idx_update-management_update_rollout_targets_tenant_id" ON "update-management".update_rollout_targets USING btree (tenant_id);
CREATE INDEX "idx_update-management_update_rollouts_artifact_id" ON "update-management".update_rollouts USING btree (artifact_id);
CREATE INDEX "idx_update-management_update_rollouts_tenant_id" ON "update-management".update_rollouts USING btree (tenant_id);
CREATE INDEX idx_audit_tenant_time ON "update-management".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_installed_component_version ON "update-management".device_installed_components USING btree (tenant_id, component, version);
CREATE INDEX idx_update_assignments_scope_anchors ON "update-management".update_assignments USING gin (scope_anchors);
CREATE INDEX ix_device_deletion_works_attempt ON "update-management".device_deletion_works USING btree (tenant_id, attempted_at, deleted_at, device_token, device_incarnation);
CREATE INDEX ix_sbom_artifact ON "update-management".sbom_revisions USING btree (tenant_id, artifact_id, uploaded_at);
CREATE INDEX ix_sbom_package ON "update-management".sbom_components USING btree (tenant_id, revision, package_url);
CREATE INDEX ix_update_assignments_window_due ON "update-management".update_assignments USING btree (window_due_at) WHERE (window_due_at IS NOT NULL);
CREATE INDEX ix_update_attempts_state_report ON "update-management".update_attempts USING btree (state, last_report_at);
CREATE INDEX ix_update_rollout_targets_assignment ON "update-management".update_rollout_targets USING btree (assignment_id) WHERE (assignment_id IS NOT NULL);
CREATE INDEX ix_update_rollout_targets_rollout_status ON "update-management".update_rollout_targets USING btree (rollout_id, status, id);
CREATE INDEX ix_update_rollouts_state ON "update-management".update_rollouts USING btree (state);
CREATE SCHEMA "update-management";
CREATE SEQUENCE "update-management".artifact_signatures_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".artifact_signers_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".artifacts_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".device_installed_components_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".secrets_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".update_assignments_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".update_attempts_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".update_rollout_targets_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "update-management".update_rollouts_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "update-management".artifact_signatures (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 artifact_id bigint NOT NULL,
 signer_id bigint NOT NULL,
 signature bytea NOT NULL,
 actor character varying(256)
);
CREATE TABLE "update-management".artifact_signers (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128) NOT NULL,
 algorithm character varying(32) NOT NULL,
 public_key_pem character varying(4096) NOT NULL,
 key_id character varying(64) NOT NULL,
 state character varying(16) NOT NULL,
 revoked_at timestamp with time zone,
 created_by character varying(256),
 revoked_by character varying(256)
);
CREATE TABLE "update-management".artifacts (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 kind character varying(16) NOT NULL,
 name character varying(128) NOT NULL,
 version character varying(64) NOT NULL,
 component character varying(64) NOT NULL,
 size_bytes bigint NOT NULL,
 digest character varying(71) NOT NULL,
 media_type character varying(127) NOT NULL,
 compatible_profiles jsonb NOT NULL,
 trust_status character varying(16) NOT NULL,
 provenance jsonb,
 blob_ref character varying(512),
 state character varying(16) NOT NULL,
 uploading_since timestamp with time zone,
 upload_lease_id text
);
CREATE TABLE "update-management".audit_events (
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
CREATE TABLE "update-management".control_firmware_closures (
 tenant_id character varying(128) NOT NULL,
 state text NOT NULL,
 withdrawn boolean NOT NULL,
 generation bigint NOT NULL,
 placement_group bigint NOT NULL,
 placement_epoch bigint NOT NULL,
 erasure_epoch bigint NOT NULL,
 closed_at timestamp with time zone NOT NULL,
 reopened_at timestamp with time zone,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 CONSTRAINT control_firmware_closures_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_firmware_closures_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_firmware_closures_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT control_firmware_closures_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT control_firmware_closures_state_check CHECK ((state = ANY (ARRAY['OPEN'::text, 'CLOSED'::text]))),
 CONSTRAINT control_firmware_closures_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "update-management".control_issuer_boots (
 tenant_id character varying(128),
 pod_uid text NOT NULL,
 boot_id text NOT NULL,
 generation bigint NOT NULL,
 retired boolean NOT NULL,
 CONSTRAINT control_issuer_boots_boot_id_check CHECK ((length(btrim(boot_id)) > 0)),
 CONSTRAINT control_issuer_boots_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_issuer_boots_pod_uid_check CHECK ((length(btrim(pod_uid)) > 0)),
 CONSTRAINT control_issuer_boots_tenant_id_check CHECK ((tenant_id IS NULL))
);
CREATE TABLE "update-management".control_issuer_fences (
 tenant_id character varying(128) NOT NULL,
 state text NOT NULL,
 generation bigint NOT NULL,
 registry bigint NOT NULL,
 proof_round bigint NOT NULL,
 binding_hash bytea NOT NULL,
 census_hash bytea NOT NULL,
 fenced_at timestamp with time zone NOT NULL,
 quiesced_at timestamp with time zone,
 committed_at timestamp with time zone,
 released_at timestamp with time zone,
 CONSTRAINT control_issuer_fences_binding_hash_check CHECK ((octet_length(binding_hash) = 32)),
 CONSTRAINT control_issuer_fences_census_hash_check CHECK ((octet_length(census_hash) = 32)),
 CONSTRAINT control_issuer_fences_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_issuer_fences_proof_round_check CHECK ((proof_round > 0)),
 CONSTRAINT control_issuer_fences_registry_check CHECK ((registry > 0)),
 CONSTRAINT control_issuer_fences_state_check CHECK ((state = ANY (ARRAY['FENCED'::text, 'QUIESCED'::text, 'COMMITTED'::text, 'RELEASED'::text]))),
 CONSTRAINT control_issuer_fences_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0)),
 CONSTRAINT issuer_times CHECK ((((quiesced_at IS NULL) = (state = 'FENCED'::text)) AND ((committed_at IS NOT NULL) = (state = ANY (ARRAY['COMMITTED'::text, 'RELEASED'::text]))) AND ((released_at IS NOT NULL) = (state = 'RELEASED'::text)) AND (quiesced_at >= fenced_at) AND (committed_at >= (quiesced_at + '00:15:10'::interval)) AND (released_at >= committed_at)))
);
CREATE TABLE "update-management".control_issuer_receipts (
 tenant_id character varying(128) NOT NULL,
 pod_uid text NOT NULL,
 boot_id text NOT NULL,
 incarnation bigint NOT NULL,
 epoch bigint NOT NULL,
 proof_round bigint NOT NULL,
 generation bigint NOT NULL,
 census_hash bytea NOT NULL,
 evidence bytea NOT NULL,
 observed_at timestamp with time zone NOT NULL,
 valid_until timestamp with time zone NOT NULL,
 CONSTRAINT control_issuer_receipts_boot_id_check CHECK ((length(btrim(boot_id)) > 0)),
 CONSTRAINT control_issuer_receipts_census_hash_check CHECK ((octet_length(census_hash) = 32)),
 CONSTRAINT control_issuer_receipts_check CHECK ((valid_until > observed_at)),
 CONSTRAINT control_issuer_receipts_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_issuer_receipts_evidence_check CHECK (((octet_length(evidence) >= 1) AND (octet_length(evidence) <= 65536))),
 CONSTRAINT control_issuer_receipts_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_issuer_receipts_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_issuer_receipts_pod_uid_check CHECK ((length(btrim(pod_uid)) > 0)),
 CONSTRAINT control_issuer_receipts_proof_round_check CHECK ((proof_round > 0)),
 CONSTRAINT control_issuer_receipts_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "update-management".control_issuer_work (
 tenant_id character varying(128) NOT NULL,
 work_id text NOT NULL,
 boot_id text NOT NULL,
 erasure_epoch bigint NOT NULL,
 CONSTRAINT control_issuer_work_boot_id_check CHECK ((length(btrim(boot_id)) > 0)),
 CONSTRAINT control_issuer_work_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_issuer_work_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0)),
 CONSTRAINT control_issuer_work_work_id_check CHECK ((length(btrim(work_id)) > 0))
);
CREATE TABLE "update-management".device_deletion_works (
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 device_incarnation bigint NOT NULL,
 deleted_at timestamp with time zone NOT NULL,
 attempted_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
 claim_id character varying(64) NOT NULL
);
CREATE TABLE "update-management".device_installed_components (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 device_incarnation bigint NOT NULL,
 component character varying(64) NOT NULL,
 version character varying(128) NOT NULL,
 digest character varying(71) DEFAULT ''::character varying NOT NULL,
 observed_at timestamp with time zone NOT NULL,
 source character varying(16) NOT NULL,
 CONSTRAINT chk_installed_component_source CHECK (((source)::text = ANY ((ARRAY['INVENTORY'::character varying, 'UPDATED'::character varying])::text[])))
);
CREATE TABLE "update-management".ota_assignment_receipts (
 tenant_id character varying(128) NOT NULL,
 source_instance character varying(128) NOT NULL,
 operation_id bigint NOT NULL,
 line_id bigint NOT NULL,
 device_token character varying(128) NOT NULL,
 device_incarnation bigint NOT NULL,
 artifact_id bigint NOT NULL,
 artifact_token character varying(128) NOT NULL,
 digest character varying(71) NOT NULL,
 component character varying(64) NOT NULL,
 minimum_trust character varying(16) NOT NULL,
 assignment_token character varying(128) NOT NULL,
 attempt_token character varying(128) NOT NULL,
 refusal_code character varying(64) NOT NULL,
 refusal_detail text NOT NULL,
 signer_token character varying(128) DEFAULT ''::character varying NOT NULL,
 unit_generation bigint
);
CREATE TABLE "update-management".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TABLE "update-management".sbom_advisory_pairs (
 tenant_id character varying(128) NOT NULL,
 generation bigint NOT NULL,
 package_url character varying(1024) NOT NULL,
 advisory_id character varying(1024) NOT NULL,
 aliases text NOT NULL,
 revision character varying(1024) NOT NULL,
 published_at timestamp with time zone NOT NULL,
 severity character varying(64) NOT NULL,
 fix character varying(1024)
);
CREATE TABLE "update-management".sbom_components (
 tenant_id character varying(128) NOT NULL,
 revision character varying(128) NOT NULL,
 ordinal bigint NOT NULL,
 name character varying(1024) NOT NULL,
 version character varying(1024) NOT NULL,
 package_url character varying(1024),
 unmatched_reason character varying(64) NOT NULL
);
CREATE TABLE "update-management".sbom_feed_generations (
 tenant_id character varying(128) NOT NULL,
 generation bigint NOT NULL,
 source character varying(1024) NOT NULL,
 revision character varying(1024) NOT NULL,
 digest character varying(71) NOT NULL,
 published_at timestamp with time zone NOT NULL,
 imported_at timestamp with time zone NOT NULL,
 imported_by character varying(256) NOT NULL,
 pair_count bigint NOT NULL
);
CREATE TABLE "update-management".sbom_feed_heads (
 tenant_id character varying(128) NOT NULL,
 generation bigint NOT NULL,
 activated_at timestamp with time zone NOT NULL
);
CREATE TABLE "update-management".sbom_finding_pages (
 tenant_id character varying(128) NOT NULL,
 artifact_id bigint NOT NULL,
 number integer NOT NULL,
 snapshot character varying(192) NOT NULL,
 exact integer NOT NULL,
 possible integer NOT NULL,
 items text NOT NULL
);
CREATE TABLE "update-management".sbom_heads (
 tenant_id character varying(128) NOT NULL,
 artifact_id bigint NOT NULL,
 revision character varying(128) NOT NULL
);
CREATE TABLE "update-management".sbom_import_attempts (
 tenant_id character varying(128) NOT NULL,
 request_id character varying(128) NOT NULL,
 tenant_epoch timestamp with time zone NOT NULL,
 kind character varying(32) NOT NULL,
 actor character varying(256) NOT NULL,
 started_at timestamp with time zone NOT NULL,
 lease_until timestamp with time zone,
 reserved_bytes bigint NOT NULL,
 state character varying(32) NOT NULL,
 rejection_code character varying(64) NOT NULL,
 finished_at timestamp with time zone,
 lease_id text,
 body_digest text
);
CREATE TABLE "update-management".sbom_revisions (
 tenant_id character varying(128) NOT NULL,
 revision character varying(128) NOT NULL,
 artifact_id bigint NOT NULL,
 artifact_digest character varying(71) NOT NULL,
 blob_ref character varying(512) NOT NULL,
 digest character varying(71) NOT NULL,
 size_bytes bigint NOT NULL,
 format character varying(32) NOT NULL,
 parser_version character varying(64) NOT NULL,
 uploaded_by character varying(256) NOT NULL,
 uploaded_at timestamp with time zone NOT NULL,
 component_count bigint NOT NULL,
 identified_count bigint NOT NULL
);
CREATE TABLE "update-management".secrets (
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
CREATE TABLE "update-management".unit_admission_gates (
 tenant_id character varying(128) NOT NULL,
 device_id bigint NOT NULL,
 generation bigint DEFAULT 0 NOT NULL,
 operation character varying(36) DEFAULT ''::character varying NOT NULL,
 closed_at timestamp with time zone,
 released_at timestamp with time zone,
 expected bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "update-management".update_assignments (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 component character varying(64) NOT NULL,
 artifact_id bigint NOT NULL,
 actor character varying(256),
 superseded_at timestamp with time zone,
 signature_id bigint,
 scope_anchors text[],
 device_incarnation bigint,
 unit_generation bigint,
 install_window text,
 window_due_at timestamp with time zone
);
CREATE TABLE "update-management".update_attempts (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 assignment_id bigint NOT NULL,
 device_token character varying(128) NOT NULL,
 component character varying(64) NOT NULL,
 target_version character varying(64) NOT NULL,
 target_digest character varying(71) NOT NULL,
 requires_reboot boolean NOT NULL,
 state character varying(16) NOT NULL,
 version bigint NOT NULL,
 last_seq bigint NOT NULL,
 last_report_at timestamp with time zone NOT NULL,
 boot_id_at_start character varying(128) NOT NULL,
 install_boot_id character varying(128) NOT NULL,
 last_boot_id character varying(128) NOT NULL,
 last_stage character varying(16) NOT NULL,
 cancel_requested boolean NOT NULL,
 reconciled boolean NOT NULL,
 progress_bytes bigint,
 progress_total bigint,
 failure_stage character varying(16) NOT NULL,
 failure_code character varying(64) NOT NULL,
 failure_detail character varying(512) NOT NULL,
 failure_platform boolean NOT NULL,
 updated_observed_at timestamp with time zone,
 window_hold_until timestamp with time zone
);
CREATE TABLE "update-management".update_management_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "update-management".update_rollout_targets (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 rollout_id bigint NOT NULL,
 device_token character varying(128) NOT NULL,
 status character varying(16) NOT NULL,
 assignment_id bigint,
 dispatched_at timestamp with time zone,
 skip_code character varying(64) NOT NULL,
 skip_detail character varying(512) NOT NULL,
 device_incarnation bigint,
 cohort bigint DEFAULT 0 NOT NULL,
 unit_generation bigint,
 not_before timestamp with time zone
);
CREATE TABLE "update-management".update_rollouts (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128) NOT NULL,
 artifact_id bigint NOT NULL,
 group_token character varying(128) NOT NULL,
 group_version integer,
 max_in_flight bigint NOT NULL,
 failure_threshold integer,
 state character varying(16) NOT NULL,
 pause_reason character varying(32) NOT NULL,
 target_count bigint NOT NULL,
 created_by character varying(256),
 started_at timestamp with time zone,
 finished_at timestamp with time zone,
 state_changed_by character varying(256),
 state_changed_at timestamp with time zone,
 cohort_plan text,
 current_cohort bigint DEFAULT 0 NOT NULL,
 failure_rate_plan text,
 halt_sequence bigint DEFAULT 0 NOT NULL,
 halt_failures bigint DEFAULT 0 NOT NULL,
 halt_samples bigint DEFAULT 0 NOT NULL,
 rate_override_at timestamp with time zone,
 halt_failure_evidence text,
 start_at timestamp with time zone,
 window_plan text
);
CREATE UNIQUE INDEX uix_artifact_signatures_artifact_signer ON "update-management".artifact_signatures USING btree (artifact_id, signer_id);
CREATE UNIQUE INDEX uix_artifact_signers_tenant_key ON "update-management".artifact_signers USING btree (tenant_id, key_id);
CREATE UNIQUE INDEX uix_artifact_signers_tenant_token ON "update-management".artifact_signers USING btree (tenant_id, token);
CREATE UNIQUE INDEX uix_artifacts_tenant_identity ON "update-management".artifacts USING btree (tenant_id, name, component, version) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_artifacts_tenant_token ON "update-management".artifacts USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_installed_component ON "update-management".device_installed_components USING btree (tenant_id, device_token, device_incarnation, component);
CREATE UNIQUE INDEX uix_sbom_lease ON "update-management".sbom_import_attempts USING btree (tenant_id) WHERE (lease_until IS NOT NULL);
CREATE UNIQUE INDEX uix_secrets_tenant_scope_name ON "update-management".secrets USING btree (tenant_id, scope, name) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_update_assignments_current ON "update-management".update_assignments USING btree (tenant_id, device_token, component) WHERE (superseded_at IS NULL);
CREATE UNIQUE INDEX uix_update_assignments_tenant_token ON "update-management".update_assignments USING btree (tenant_id, token);
CREATE UNIQUE INDEX uix_update_attempts_assignment ON "update-management".update_attempts USING btree (assignment_id);
CREATE UNIQUE INDEX uix_update_attempts_tenant_token ON "update-management".update_attempts USING btree (tenant_id, token);
CREATE UNIQUE INDEX uix_update_rollout_targets_rollout_device ON "update-management".update_rollout_targets USING btree (rollout_id, device_token);
CREATE UNIQUE INDEX uix_update_rollouts_tenant_token ON "update-management".update_rollouts USING btree (tenant_id, token);
