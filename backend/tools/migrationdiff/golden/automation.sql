ALTER SEQUENCE automation.audit_events_id_seq OWNED BY automation.audit_events.id;
ALTER SEQUENCE automation.intent_events_id_seq OWNED BY automation.intent_events.id;
ALTER SEQUENCE automation.intent_plans_id_seq OWNED BY automation.intent_plans.id;
ALTER SEQUENCE automation.intent_versions_id_seq OWNED BY automation.intent_versions.id;
ALTER SEQUENCE automation.intents_id_seq OWNED BY automation.intents.id;
ALTER TABLE ONLY automation.audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.audit_events ALTER COLUMN id SET DEFAULT nextval('automation.audit_events_id_seq'::regclass);
ALTER TABLE ONLY automation.automation_migrations
 ADD CONSTRAINT automation_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_events
 ADD CONSTRAINT intent_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_events ALTER COLUMN id SET DEFAULT nextval('automation.intent_events_id_seq'::regclass);
ALTER TABLE ONLY automation.intent_plans
 ADD CONSTRAINT intent_plans_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_plans ALTER COLUMN id SET DEFAULT nextval('automation.intent_plans_id_seq'::regclass);
ALTER TABLE ONLY automation.intent_runtime
 ADD CONSTRAINT intent_runtime_pkey PRIMARY KEY (intent_id);
ALTER TABLE ONLY automation.intent_versions
 ADD CONSTRAINT intent_versions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_versions ALTER COLUMN id SET DEFAULT nextval('automation.intent_versions_id_seq'::regclass);
ALTER TABLE ONLY automation.intents
 ADD CONSTRAINT intents_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intents ALTER COLUMN id SET DEFAULT nextval('automation.intents_id_seq'::regclass);
ALTER TABLE ONLY automation.purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
CREATE INDEX idx_audit_tenant_time ON automation.audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_intent_events_intent ON automation.intent_events USING btree (intent_id, id);
CREATE INDEX idx_intent_plans_intent ON automation.intent_plans USING btree (intent_id, id);
CREATE INDEX idx_intent_runtime_due ON automation.intent_runtime USING btree (next_due_at) WHERE (next_due_at IS NOT NULL);
CREATE INDEX idx_intent_versions_subject ON automation.intent_versions USING btree (tenant_id, point_key, class);
CREATE INDEX idx_intents_deleted_at ON automation.intents USING btree (deleted_at);
CREATE SCHEMA automation;
CREATE SEQUENCE automation.audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE automation.intent_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE automation.intent_plans_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE automation.intent_versions_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE automation.intents_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE automation.audit_events (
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
CREATE TABLE automation.automation_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE automation.intent_events (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 intent_id bigint NOT NULL,
 at timestamp with time zone NOT NULL,
 kind character varying(32) NOT NULL,
 code character varying(64) DEFAULT ''::character varying NOT NULL,
 actor character varying(320),
 version integer,
 epoch bigint,
 claim_gen bigint,
 note character varying(1000),
 note_redacted_at timestamp with time zone
);
CREATE TABLE automation.intent_plans (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 intent_id bigint NOT NULL,
 version integer NOT NULL,
 epoch bigint NOT NULL,
 claim_gen bigint NOT NULL,
 mode character varying(8) NOT NULL,
 evaluated_at timestamp with time zone NOT NULL,
 inputs_digest character varying(71) NOT NULL,
 observation_digest character varying(71) NOT NULL,
 request_digest character varying(71) DEFAULT ''::character varying NOT NULL,
 plan_digest character varying(71) DEFAULT ''::character varying NOT NULL,
 contract_digest character varying(71) DEFAULT ''::character varying NOT NULL,
 approval_kind_assumed character varying(16) DEFAULT ''::character varying NOT NULL,
 compiler_build character varying(64) NOT NULL,
 target_count integer DEFAULT 0 NOT NULL,
 drift_count integer DEFAULT 0 NOT NULL,
 planned_lines integer DEFAULT 0 NOT NULL,
 counts text NOT NULL,
 sample text,
 operation_ref character varying(160),
 target_rejected_code character varying(64) DEFAULT ''::character varying NOT NULL,
 ceiling_exceeded boolean DEFAULT false NOT NULL,
 joined_count integer,
 left_count integer,
 backlog_reconciles integer,
 bulk_change_ready boolean,
 CONSTRAINT chk_intent_plans_mode CHECK (((mode)::text = ANY ((ARRAY['SHADOW'::character varying, 'ACTIVE'::character varying])::text[])))
);
CREATE TABLE automation.intent_runtime (
 intent_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 next_due_at timestamp with time zone,
 claim_gen bigint DEFAULT 0 NOT NULL,
 claimed_by character varying(32) DEFAULT ''::character varying NOT NULL,
 claim_until timestamp with time zone,
 backoff_step integer DEFAULT 0 NOT NULL,
 discard_streak integer DEFAULT 0 NOT NULL,
 effective_interval_seconds integer DEFAULT 0 NOT NULL,
 last_inputs_digest character varying(71) DEFAULT ''::character varying NOT NULL,
 last_plan_id bigint,
 last_member_ids bytea,
 unchanged_evaluations bigint DEFAULT 0 NOT NULL,
 last_unchanged_at timestamp with time zone,
 status character varying(16) DEFAULT ''::character varying NOT NULL,
 status_code character varying(64) DEFAULT ''::character varying NOT NULL,
 health character varying(32) DEFAULT ''::character varying NOT NULL,
 owner_qualifies boolean,
 owner_checked_at timestamp with time zone,
 status_at timestamp with time zone,
 observed_at timestamp with time zone,
 bulk_change_ready boolean,
 bulk_change_ready_checked_at timestamp with time zone,
 status_epoch bigint
);
CREATE TABLE automation.intent_versions (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 intent_id bigint NOT NULL,
 version integer NOT NULL,
 spec text NOT NULL,
 spec_digest character varying(71) NOT NULL,
 spec_schema integer NOT NULL,
 compiler_build character varying(64) NOT NULL,
 group_token character varying(255) NOT NULL,
 group_version integer NOT NULL,
 point_key character varying(256) NOT NULL,
 class character varying(16) NOT NULL,
 published_by character varying(320) NOT NULL
);
CREATE TABLE automation.intents (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128) NOT NULL,
 description character varying(1024),
 owner character varying(320) NOT NULL,
 lifecycle character varying(16) NOT NULL,
 suspend_code character varying(32) DEFAULT ''::character varying NOT NULL,
 epoch bigint DEFAULT 0 NOT NULL,
 draft_spec text,
 draft_digest character varying(71),
 published_version integer,
 shadow_since timestamp with time zone,
 created_by character varying(320),
 state_changed_by character varying(320),
 state_changed_at timestamp with time zone,
 CONSTRAINT chk_intents_lifecycle CHECK (((lifecycle)::text = ANY ((ARRAY['DRAFT'::character varying, 'SHADOW'::character varying, 'ACTIVE'::character varying, 'SUSPENDED'::character varying, 'RETIRED'::character varying])::text[])))
);
CREATE TABLE automation.purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE UNIQUE INDEX uix_intent_plans_claim ON automation.intent_plans USING btree (intent_id, claim_gen);
CREATE UNIQUE INDEX uix_intent_versions_version ON automation.intent_versions USING btree (intent_id, version);
CREATE UNIQUE INDEX uix_intents_tenant_token ON automation.intents USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
