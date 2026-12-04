ALTER SEQUENCE "command-delivery".agent_proposals_id_seq OWNED BY "command-delivery".agent_proposals.id;
ALTER SEQUENCE "command-delivery".audit_events_id_seq OWNED BY "command-delivery".audit_events.id;
ALTER SEQUENCE "command-delivery".campaign_cycles_id_seq OWNED BY "command-delivery".campaign_cycles.id;
ALTER SEQUENCE "command-delivery".campaign_elements_id_seq OWNED BY "command-delivery".campaign_elements.id;
ALTER SEQUENCE "command-delivery".campaigns_id_seq OWNED BY "command-delivery".campaigns.id;
ALTER SEQUENCE "command-delivery".command_batches_id_seq OWNED BY "command-delivery".command_batches.id;
ALTER SEQUENCE "command-delivery".commands_id_seq OWNED BY "command-delivery".commands.id;
ALTER SEQUENCE "command-delivery".device_gate_syncs_id_seq OWNED BY "command-delivery".device_gate_syncs.id;
ALTER SEQUENCE "command-delivery".device_gates_id_seq OWNED BY "command-delivery".device_gates.id;
ALTER TABLE ONLY "command-delivery".agent_actuation_fences
 ADD CONSTRAINT agent_actuation_fences_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".agent_proposals
 ADD CONSTRAINT agent_proposals_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".agent_proposals ALTER COLUMN id SET DEFAULT nextval('"command-delivery".agent_proposals_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".audit_events ALTER COLUMN id SET DEFAULT nextval('"command-delivery".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".campaign_cycles
 ADD CONSTRAINT campaign_cycles_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".campaign_cycles ALTER COLUMN id SET DEFAULT nextval('"command-delivery".campaign_cycles_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".campaign_elements
 ADD CONSTRAINT campaign_elements_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".campaign_elements ALTER COLUMN id SET DEFAULT nextval('"command-delivery".campaign_elements_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".campaigns
 ADD CONSTRAINT campaigns_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".campaigns ALTER COLUMN id SET DEFAULT nextval('"command-delivery".campaigns_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".command_batches
 ADD CONSTRAINT command_batches_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".command_batches ALTER COLUMN id SET DEFAULT nextval('"command-delivery".command_batches_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".command_control_floors
 ADD CONSTRAINT command_control_floors_pkey PRIMARY KEY (tenant_id, placement_epoch, incarnation);
ALTER TABLE ONLY "command-delivery".command_control_verdicts
 ADD CONSTRAINT command_control_verdicts_pkey PRIMARY KEY (tenant_id, placement_epoch, incarnation, command_id);
ALTER TABLE ONLY "command-delivery".command_delivery_migrations
 ADD CONSTRAINT command_delivery_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".commands
 ADD CONSTRAINT commands_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".commands ALTER COLUMN id SET DEFAULT nextval('"command-delivery".commands_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".control_admission_journal
 ADD CONSTRAINT control_admission_journal_pkey PRIMARY KEY (tenant_id, stage, effect_id, attempt, point);
ALTER TABLE ONLY "command-delivery".control_admission_policies
 ADD CONSTRAINT control_admission_policies_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".device_gate_syncs
 ADD CONSTRAINT device_gate_syncs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".device_gate_syncs ALTER COLUMN id SET DEFAULT nextval('"command-delivery".device_gate_syncs_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".device_gates
 ADD CONSTRAINT device_gates_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".device_gates ALTER COLUMN id SET DEFAULT nextval('"command-delivery".device_gates_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
CREATE INDEX "idx_command-delivery_agent_proposals_deleted_at" ON "command-delivery".agent_proposals USING btree (deleted_at);
CREATE INDEX "idx_command-delivery_agent_proposals_expires_at" ON "command-delivery".agent_proposals USING btree (expires_at);
CREATE INDEX "idx_command-delivery_agent_proposals_proposer_client" ON "command-delivery".agent_proposals USING btree (proposer_client);
CREATE INDEX "idx_command-delivery_agent_proposals_proposer_sub" ON "command-delivery".agent_proposals USING btree (proposer_sub);
CREATE INDEX "idx_command-delivery_agent_proposals_state" ON "command-delivery".agent_proposals USING btree (state);
CREATE INDEX "idx_command-delivery_agent_proposals_tenant_id" ON "command-delivery".agent_proposals USING btree (tenant_id);
CREATE INDEX "idx_command-delivery_agent_proposals_token" ON "command-delivery".agent_proposals USING btree (token);
CREATE INDEX "idx_command-delivery_campaign_cycles_tenant_id" ON "command-delivery".campaign_cycles USING btree (tenant_id);
CREATE INDEX "idx_command-delivery_campaign_elements_tenant_id" ON "command-delivery".campaign_elements USING btree (tenant_id);
CREATE INDEX "idx_command-delivery_campaigns_deleted_at" ON "command-delivery".campaigns USING btree (deleted_at);
CREATE INDEX "idx_command-delivery_campaigns_tenant_id" ON "command-delivery".campaigns USING btree (tenant_id);
CREATE INDEX "idx_command-delivery_campaigns_token" ON "command-delivery".campaigns USING btree (token);
CREATE INDEX "idx_command-delivery_command_batches_deleted_at" ON "command-delivery".command_batches USING btree (deleted_at);
CREATE INDEX "idx_command-delivery_command_batches_tenant_id" ON "command-delivery".command_batches USING btree (tenant_id);
CREATE INDEX "idx_command-delivery_command_batches_token" ON "command-delivery".command_batches USING btree (token);
CREATE INDEX "idx_command-delivery_commands_deleted_at" ON "command-delivery".commands USING btree (deleted_at);
CREATE INDEX "idx_command-delivery_commands_device_token" ON "command-delivery".commands USING btree (device_token);
CREATE INDEX "idx_command-delivery_commands_status" ON "command-delivery".commands USING btree (status);
CREATE INDEX "idx_command-delivery_commands_token" ON "command-delivery".commands USING btree (token);
CREATE INDEX control_admission_journal_inserted_at_idx ON "command-delivery".control_admission_journal USING btree (inserted_at);
CREATE INDEX idx_agent_proposals_decided_at ON "command-delivery".agent_proposals USING btree (decided_at, id) WHERE (decided_at IS NOT NULL);
CREATE INDEX idx_audit_tenant_time ON "command-delivery".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_campaign_cycles_created ON "command-delivery".campaign_cycles USING btree (tenant_id, created_at);
CREATE INDEX idx_campaign_elements_batch ON "command-delivery".campaign_elements USING btree (tenant_id, batch_token) WHERE (batch_token IS NOT NULL);
CREATE INDEX idx_campaign_elements_claimed ON "command-delivery".campaign_elements USING btree (tenant_id, claimed_at) WHERE ((status)::text = 'CLAIMED'::text);
CREATE INDEX idx_campaign_elements_cycle ON "command-delivery".campaign_elements USING btree (tenant_id, cycle_id, id);
CREATE INDEX idx_campaign_elements_due ON "command-delivery".campaign_elements USING btree (tenant_id, due_at) WHERE ((status)::text = 'PENDING'::text);
CREATE INDEX idx_campaign_elements_due_campaign ON "command-delivery".campaign_elements USING btree (tenant_id, campaign_id, due_at) WHERE ((status)::text = 'PENDING'::text);
CREATE INDEX idx_command_batches_retry_of ON "command-delivery".command_batches USING btree (tenant_id, retry_of) WHERE (retry_of IS NOT NULL);
CREATE INDEX idx_command_control_verdicts_refresh ON "command-delivery".command_control_verdicts USING btree (refresh_after);
CREATE INDEX idx_commands_batch_token ON "command-delivery".commands USING btree (tenant_id, batch_token) WHERE ((batch_token IS NOT NULL) AND (deleted_at IS NULL));
CREATE INDEX idx_commands_device_time ON "command-delivery".commands USING btree (tenant_id, device_token, COALESCE(sent_time, queued_time)) WHERE (deleted_at IS NULL);
CREATE INDEX idx_commands_dispatchable_status ON "command-delivery".commands USING btree (status, id) WHERE ((deleted_at IS NULL) AND ((status)::text = ANY ((ARRAY['QUEUED'::character varying, 'HELD'::character varying])::text[])));
CREATE INDEX idx_commands_drainable ON "command-delivery".commands USING btree (tenant_id, device_token, id) WHERE ((deleted_at IS NULL) AND ((status)::text = ANY ((ARRAY['HELD'::character varying, 'PARKED'::character varying])::text[])));
CREATE INDEX idx_commands_queued_device ON "command-delivery".commands USING btree (tenant_id, device_token, id) WHERE ((deleted_at IS NULL) AND ((status)::text = 'QUEUED'::text));
CREATE INDEX idx_commands_scope_anchors ON "command-delivery".commands USING gin (scope_anchors);
CREATE INDEX idx_commands_stranded_sent ON "command-delivery".commands USING btree (sent_time, id) WHERE ((deleted_at IS NULL) AND ((status)::text = 'SENT'::text));
CREATE INDEX idx_commands_tenant_status ON "command-delivery".commands USING btree (tenant_id, status) WHERE (deleted_at IS NULL);
CREATE INDEX idx_commands_window_waiting ON "command-delivery".commands USING btree (tenant_id, window_token) WHERE ((deleted_at IS NULL) AND (window_token IS NOT NULL) AND ((status)::text = ANY ((ARRAY['QUEUED'::character varying, 'HELD'::character varying, 'PARKED'::character varying])::text[])));
CREATE INDEX idx_device_gates_disabled ON "command-delivery".device_gates USING btree (tenant_id, device_token) WHERE disabled;
CREATE SCHEMA "command-delivery";
CREATE SEQUENCE "command-delivery".agent_proposals_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".campaign_cycles_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".campaign_elements_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".campaigns_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".command_batches_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".commands_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".device_gate_syncs_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "command-delivery".device_gates_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "command-delivery".agent_actuation_fences (
 tenant_id character varying(128) NOT NULL,
 enabled boolean NOT NULL,
 killed_at_generation bigint NOT NULL,
 epoch bigint NOT NULL,
 updated_at timestamp with time zone NOT NULL
);
CREATE TABLE "command-delivery".agent_proposals (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(64) NOT NULL,
 request_id character varying(128) NOT NULL,
 effect_token character varying(64) NOT NULL,
 kind character varying(32) NOT NULL,
 state character varying(16) NOT NULL,
 payload jsonb NOT NULL,
 target_set jsonb NOT NULL,
 dependencies jsonb NOT NULL,
 digest character varying(80) NOT NULL,
 impact character varying(16) NOT NULL,
 target_count bigint NOT NULL,
 proposer_sub character varying(320) NOT NULL,
 proposer_client character varying(255) NOT NULL,
 client_attested boolean NOT NULL,
 proposer_sid character varying(64),
 provenance jsonb,
 rationale character varying(2048),
 policy_version bigint NOT NULL,
 required_approvals bigint NOT NULL,
 approvals jsonb NOT NULL,
 revision bigint NOT NULL,
 reasons jsonb NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 result_ref character varying(128),
 decided_at timestamp with time zone,
 decided_by character varying(320),
 note character varying(512),
 executed_at timestamp with time zone
);
CREATE TABLE "command-delivery".audit_events (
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
CREATE TABLE "command-delivery".campaign_cycles (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 campaign_id bigint NOT NULL,
 cycle_key character varying(64) NOT NULL,
 day text,
 at timestamp with time zone,
 group_version integer,
 resolved bigint NOT NULL,
 membership_checked_at timestamp with time zone
);
CREATE TABLE "command-delivery".campaign_elements (
 id bigint NOT NULL,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 campaign_id bigint NOT NULL,
 cycle_id bigint NOT NULL,
 step bigint NOT NULL,
 device_token character varying(128) NOT NULL,
 due_at timestamp with time zone NOT NULL,
 status character varying(16) NOT NULL,
 reason text,
 batch_token character varying(128),
 retry_batch_token character varying(128),
 claimed_by character varying(64),
 claimed_at timestamp with time zone,
 origin_class character varying(16)
);
CREATE TABLE "command-delivery".campaigns (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128),
 enabled boolean NOT NULL,
 trigger jsonb,
 steps jsonb,
 target_kind character varying(16) NOT NULL,
 group_token character varying(128) NOT NULL,
 max_lateness_seconds bigint NOT NULL,
 expires_in_seconds bigint NOT NULL,
 planned_through timestamp with time zone,
 last_error character varying(512),
 enabled_at timestamp with time zone
);
CREATE TABLE "command-delivery".command_batches (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 metadata jsonb,
 name character varying(128) NOT NULL,
 payload jsonb,
 target_kind character varying(16) NOT NULL,
 group_token character varying(128),
 group_version integer,
 allow_partial boolean NOT NULL,
 resolved bigint NOT NULL,
 accepted bigint NOT NULL,
 refusals jsonb,
 refusal_counts jsonb,
 cancelled_at timestamp with time zone,
 cancelled_count integer,
 retry_of character varying(128),
 waiting integer,
 origin_class character varying(16),
 control_firing_evidence jsonb
);
CREATE TABLE "command-delivery".command_control_floors (
 tenant_id character varying(128) NOT NULL,
 placement_epoch bigint NOT NULL,
 incarnation bigint NOT NULL,
 presence character varying(8) NOT NULL,
 generation bigint NOT NULL,
 coverage_epoch bigint NOT NULL,
 source_epoch bigint NOT NULL,
 observed_at timestamp with time zone NOT NULL,
 synced_at timestamp with time zone
);
CREATE TABLE "command-delivery".command_control_verdicts (
 tenant_id character varying(128) NOT NULL,
 placement_epoch bigint NOT NULL,
 incarnation bigint NOT NULL,
 command_id bigint NOT NULL,
 token character varying(128) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 status character varying(24) NOT NULL,
 dispatch_nonce text,
 device character varying(128) NOT NULL,
 point character varying(256) NOT NULL,
 class character varying(16),
 kind character varying(16),
 writer text,
 generation bigint NOT NULL,
 coverage_epoch bigint NOT NULL,
 source_epoch bigint NOT NULL,
 read_at timestamp with time zone NOT NULL,
 refresh_after timestamp with time zone NOT NULL,
 decision text NOT NULL
);
CREATE TABLE "command-delivery".command_delivery_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "command-delivery".commands (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 metadata jsonb,
 device_token character varying(128) NOT NULL,
 name character varying(128) NOT NULL,
 payload jsonb,
 status character varying(32) NOT NULL,
 queued_time timestamp with time zone,
 sent_time timestamp with time zone,
 responded_time timestamp with time zone,
 expires_at timestamp with time zone,
 response_payload jsonb,
 error text,
 batch_id bigint,
 batch_token character varying(128),
 dispatch_nonce character varying(64),
 dispatch_failures integer DEFAULT 0 NOT NULL,
 outcome character varying(16),
 dispatch_after timestamp with time zone,
 dispatch_until timestamp with time zone,
 window_token character varying(128),
 scope_anchors text[],
 delivered_time timestamp with time zone,
 delivery_evidence character varying(32),
 delivery_mode character varying(16),
 max_attempts integer,
 delivery_attempts integer,
 device_incarnation bigint,
 cause_kind character varying(16),
 cause_rule_id text,
 cause_detection_kind character varying(64),
 cause_detected_at character varying(64),
 cause_value double precision,
 cause_alarm_key text,
 cause_position_derived boolean,
 proposal_token character varying(64),
 origin_class character varying(16),
 control_would_refuse character varying(32),
 control_generation bigint,
 control_writer text,
 control_kind text
);
CREATE TABLE "command-delivery".control_admission_journal (
 tenant_id character varying(128) NOT NULL,
 stage character varying(32) NOT NULL,
 effect_id character varying(256) NOT NULL,
 attempt bigint NOT NULL,
 point character varying(256) NOT NULL,
 device character varying(128) NOT NULL,
 class character varying(32) NOT NULL,
 kind character varying(16) NOT NULL,
 writer text NOT NULL,
 result character varying(32) NOT NULL,
 reason character varying(32) NOT NULL,
 claim_token character varying(128) NOT NULL,
 observed_at timestamp with time zone,
 valid_until timestamp with time zone,
 generation bigint,
 generation_from character varying(32) NOT NULL,
 mode character varying(16) NOT NULL,
 policy_revision bigint NOT NULL,
 action character varying(16) NOT NULL,
 baseline character varying(32) NOT NULL,
 baseline_reason text NOT NULL,
 inserted_at timestamp with time zone DEFAULT now(),
 policy_revision_source text,
 related_effect_id text,
 floor_coverage_epoch bigint,
 floor_observed_at timestamp with time zone,
 floor_synced_at timestamp with time zone
);
CREATE TABLE "command-delivery".control_admission_policies (
 tenant_id character varying(128) NOT NULL,
 requested character varying(16) NOT NULL,
 effective character varying(16) NOT NULL,
 revision bigint NOT NULL,
 synced_at timestamp with time zone,
 CONSTRAINT control_admission_policies_effective_check CHECK (((effective)::text = 'SHADOW'::text)),
 CONSTRAINT control_admission_policies_requested_check CHECK (((requested)::text = ANY ((ARRAY['INHERIT'::character varying, 'SHADOW'::character varying])::text[]))),
 CONSTRAINT control_admission_policies_revision_check CHECK ((revision >= 0))
);
CREATE TABLE "command-delivery".device_gate_syncs (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 synced_at timestamp with time zone
);
CREATE TABLE "command-delivery".device_gates (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 disabled boolean NOT NULL,
 updated_at timestamp with time zone,
 deleted_through timestamp with time zone,
 deleted_incarnation bigint
);
CREATE TABLE "command-delivery".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE UNIQUE INDEX uix_agent_proposals_request ON "command-delivery".agent_proposals USING btree (tenant_id, proposer_client, proposer_sub, request_id) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_agent_proposals_tenant_token ON "command-delivery".agent_proposals USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_campaign_cycles_key ON "command-delivery".campaign_cycles USING btree (tenant_id, campaign_id, cycle_key);
CREATE UNIQUE INDEX uix_campaign_elements_device ON "command-delivery".campaign_elements USING btree (tenant_id, cycle_id, step, device_token);
CREATE UNIQUE INDEX uix_campaigns_tenant_token ON "command-delivery".campaigns USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_command_batches_tenant_token ON "command-delivery".command_batches USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_commands_batch_device ON "command-delivery".commands USING btree (tenant_id, batch_id, device_token) WHERE ((batch_id IS NOT NULL) AND (deleted_at IS NULL));
CREATE UNIQUE INDEX uix_commands_tenant_proposal ON "command-delivery".commands USING btree (tenant_id, proposal_token) WHERE (proposal_token IS NOT NULL);
CREATE UNIQUE INDEX uix_commands_tenant_token ON "command-delivery".commands USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_device_gate_syncs_tenant ON "command-delivery".device_gate_syncs USING btree (tenant_id);
CREATE UNIQUE INDEX uix_device_gates_tenant_device ON "command-delivery".device_gates USING btree (tenant_id, device_token);
