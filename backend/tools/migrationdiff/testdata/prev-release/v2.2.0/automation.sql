ALTER SEQUENCE automation.agent_proposals_id_seq OWNED BY automation.agent_proposals.id;
ALTER SEQUENCE automation.audit_events_id_seq OWNED BY automation.audit_events.id;
ALTER SEQUENCE automation.intent_evaluation_events_id_seq OWNED BY automation.intent_evaluation_events.id;
ALTER SEQUENCE automation.intent_events_id_seq OWNED BY automation.intent_events.id;
ALTER SEQUENCE automation.intent_plans_id_seq OWNED BY automation.intent_plans.id;
ALTER SEQUENCE automation.intent_versions_id_seq OWNED BY automation.intent_versions.id;
ALTER SEQUENCE automation.intents_id_seq OWNED BY automation.intents.id;
ALTER TABLE ONLY automation.agent_proposals
 ADD CONSTRAINT agent_proposals_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.agent_proposals ALTER COLUMN id SET DEFAULT nextval('automation.agent_proposals_id_seq'::regclass);
ALTER TABLE ONLY automation.audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.audit_events ALTER COLUMN id SET DEFAULT nextval('automation.audit_events_id_seq'::regclass);
ALTER TABLE ONLY automation.automation_migrations
 ADD CONSTRAINT automation_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_actuation_policies
 ADD CONSTRAINT intent_actuation_policies_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY automation.intent_authorship
 ADD CONSTRAINT intent_authorship_pkey PRIMARY KEY (tenant_id, intent_id, version);
ALTER TABLE ONLY automation.intent_configuration_counts
 ADD CONSTRAINT intent_configuration_counts_pkey PRIMARY KEY (tenant_id, intent_id);
ALTER TABLE ONLY automation.intent_evaluation_events
 ADD CONSTRAINT intent_evaluation_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_evaluation_events ALTER COLUMN id SET DEFAULT nextval('automation.intent_evaluation_events_id_seq'::regclass);
ALTER TABLE ONLY automation.intent_events
 ADD CONSTRAINT intent_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_events ALTER COLUMN id SET DEFAULT nextval('automation.intent_events_id_seq'::regclass);
ALTER TABLE ONLY automation.intent_plans
 ADD CONSTRAINT intent_plans_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_plans ALTER COLUMN id SET DEFAULT nextval('automation.intent_plans_id_seq'::regclass);
ALTER TABLE ONLY automation.intent_promotions
 ADD CONSTRAINT intent_promotions_pkey PRIMARY KEY (tenant_id, digest);
ALTER TABLE ONLY automation.intent_prune_queue
 ADD CONSTRAINT intent_prune_queue_pkey PRIMARY KEY (intent_id);
ALTER TABLE ONLY automation.intent_runtime
 ADD CONSTRAINT intent_runtime_pkey PRIMARY KEY (intent_id);
ALTER TABLE ONLY automation.intent_versions
 ADD CONSTRAINT intent_versions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intent_versions ALTER COLUMN id SET DEFAULT nextval('automation.intent_versions_id_seq'::regclass);
ALTER TABLE ONLY automation.intents
 ADD CONSTRAINT intents_pkey PRIMARY KEY (id);
ALTER TABLE ONLY automation.intents ALTER COLUMN id SET DEFAULT nextval('automation.intents_id_seq'::regclass);
ALTER TABLE ONLY automation.outcome_approvals
 ADD CONSTRAINT outcome_approvals_pkey PRIMARY KEY (tenant_id, digest);
ALTER TABLE ONLY automation.outcome_decisions
 ADD CONSTRAINT outcome_decisions_pkey PRIMARY KEY (tenant_id, digest);
ALTER TABLE ONLY automation.outcome_runtime
 ADD CONSTRAINT outcome_runtime_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY automation.outcome_versions
 ADD CONSTRAINT outcome_versions_pkey PRIMARY KEY (tenant_id, token, version);
ALTER TABLE ONLY automation.purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
CREATE FUNCTION automation.invalidate_intent_draft_authors() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
 DECLARE attribution regclass := format('%I.intent_authorship', TG_TABLE_SCHEMA)::regclass;
 BEGIN
 IF (NEW.draft_digest IS DISTINCT FROM OLD.draft_digest OR
 NEW.published_version IS DISTINCT FROM OLD.published_version) AND
 (has_table_privilege(attribution, 'SELECT') OR
 EXISTS (SELECT 1 FROM pg_class c, aclexplode(c.relacl) a JOIN pg_roles r ON r.oid = a.grantee
 WHERE c.oid = attribution AND r.rolname = current_user)) THEN
 EXECUTE format('UPDATE %s SET draft_authors = NULL WHERE tenant_id = $1 AND intent_id = $2 AND version = 0', attribution)
 USING NEW.tenant_id, NEW.id;
 END IF;
 RETURN NEW;
 END; $_$;
CREATE FUNCTION automation.mark_intent_epoch_due() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 BEGIN
 NEW.epoch_due_at := CASE
 WHEN NEW.deleted_at IS NOT NULL OR NEW.lifecycle <> 'SHADOW' THEN NULL
 WHEN TG_OP = 'INSERT' THEN clock_timestamp()
 WHEN OLD.epoch IS DISTINCT FROM NEW.epoch OR OLD.lifecycle IS DISTINCT FROM NEW.lifecycle
 OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at THEN clock_timestamp()
 ELSE NEW.epoch_due_at
 END; RETURN NEW; END; $$;
CREATE INDEX idx_agent_proposals_deleted_at ON automation.agent_proposals USING btree (deleted_at);
CREATE INDEX idx_agent_proposals_expires_at ON automation.agent_proposals USING btree (expires_at);
CREATE INDEX idx_agent_proposals_proposer_client ON automation.agent_proposals USING btree (proposer_client);
CREATE INDEX idx_agent_proposals_proposer_sub ON automation.agent_proposals USING btree (proposer_sub);
CREATE INDEX idx_agent_proposals_state ON automation.agent_proposals USING btree (state);
CREATE INDEX idx_agent_proposals_tenant_id ON automation.agent_proposals USING btree (tenant_id);
CREATE INDEX idx_agent_proposals_token ON automation.agent_proposals USING btree (token);
CREATE INDEX idx_audit_tenant_time ON automation.audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_eval_checkpoint ON automation.intent_evaluation_events USING btree (tenant_id, intent_id, at, id) WHERE ((kind)::text = 'STATUS'::text);
CREATE INDEX idx_eval_event_time ON automation.intent_evaluation_events USING btree (tenant_id, intent_id, at, id);
CREATE INDEX idx_eval_status_time ON automation.intent_evaluation_events USING btree (tenant_id, intent_id, epoch, at, id) WHERE ((kind)::text = 'STATUS'::text);
CREATE INDEX idx_intent_configuration_counts_due ON automation.intent_configuration_counts USING btree (next_eligible_at, tenant_id, intent_id);
CREATE INDEX idx_intent_epoch_due ON automation.intents USING btree (epoch_due_at, id) WHERE (epoch_due_at IS NOT NULL);
CREATE INDEX idx_intent_event_opening ON automation.intent_events USING btree (tenant_id, intent_id, at, id) WHERE (epoch IS NOT NULL);
CREATE INDEX idx_intent_event_time ON automation.intent_events USING btree (tenant_id, intent_id, at, id);
CREATE INDEX idx_intent_events_intent ON automation.intent_events USING btree (intent_id, id);
CREATE INDEX idx_intent_plans_intent ON automation.intent_plans USING btree (intent_id, id);
CREATE INDEX idx_intent_runtime_due ON automation.intent_runtime USING btree (next_due_at) WHERE (next_due_at IS NOT NULL);
CREATE INDEX idx_intent_runtime_queue ON automation.intent_runtime USING btree (GREATEST(COALESCE(next_due_at, '2000-01-01 00:00:00+00'::timestamp with time zone), COALESCE(claim_until, '2000-01-01 00:00:00+00'::timestamp with time zone)), intent_id) WHERE ((claim_epoch IS NOT NULL) OR (next_due_at IS NOT NULL) OR (claim_until IS NOT NULL));
CREATE INDEX idx_intent_versions_subject ON automation.intent_versions USING btree (tenant_id, point_key, class);
CREATE INDEX idx_intents_deleted_at ON automation.intents USING btree (deleted_at);
CREATE INDEX idx_legacy_status_time ON automation.intent_events USING btree (tenant_id, intent_id, epoch, at, id) WHERE ((kind)::text = 'STATUS'::text);
CREATE INDEX idx_outcome_pins ON automation.outcome_approvals USING btree (tenant_id, decision_digest) WHERE (revoked_at IS NULL);
CREATE INDEX idx_outcome_retention ON automation.outcome_decisions USING btree (tenant_id, evaluated_at, digest);
CREATE INDEX idx_plan_report_time ON automation.intent_plans USING btree (tenant_id, intent_id, evaluated_at, id);
CREATE INDEX idx_prune_due ON automation.intent_prune_queue USING btree (due_at, intent_id) WHERE (due_at IS NOT NULL);
CREATE SCHEMA automation;
CREATE SEQUENCE automation.agent_proposals_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE automation.audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE automation.intent_evaluation_events_id_seq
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
CREATE TABLE automation.agent_proposals (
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
CREATE TABLE automation.intent_actuation_policies (
 tenant_id character varying(128) NOT NULL,
 enabled boolean NOT NULL,
 generation bigint NOT NULL,
 installation character varying(64) NOT NULL,
 changed_at timestamp with time zone NOT NULL,
 changed_by character varying(320) NOT NULL
);
CREATE TABLE automation.intent_authorship (
 tenant_id character varying(128) NOT NULL,
 intent_id bigint NOT NULL,
 version integer NOT NULL,
 draft_authors text,
 authors text
);
CREATE TABLE automation.intent_configuration_counts (
 tenant_id character varying(128) NOT NULL,
 intent_id bigint NOT NULL,
 requested_at timestamp with time zone NOT NULL,
 next_eligible_at timestamp with time zone NOT NULL,
 lease_until timestamp with time zone,
 lease_generation bigint DEFAULT 0 NOT NULL,
 epoch bigint NOT NULL,
 version integer NOT NULL,
 snapshot text,
 reason character varying(64) DEFAULT ''::character varying NOT NULL
);
CREATE TABLE automation.intent_evaluation_events (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 intent_id bigint NOT NULL,
 at timestamp with time zone NOT NULL,
 kind character varying(32) NOT NULL,
 code character varying(96) NOT NULL,
 epoch bigint NOT NULL,
 claim_gen bigint NOT NULL,
 version integer NOT NULL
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
 bulk_change_eligible boolean,
 CONSTRAINT chk_intent_plans_mode CHECK (((mode)::text = ANY ((ARRAY['SHADOW'::character varying, 'ACTIVE'::character varying])::text[])))
);
CREATE TABLE automation.intent_promotions (
 tenant_id character varying(128) NOT NULL,
 digest character varying(71) NOT NULL,
 evidence text NOT NULL,
 reviews text NOT NULL,
 revoked_at timestamp with time zone,
 revoked_by character varying(320)
);
CREATE TABLE automation.intent_prune_queue (
 intent_id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 due_at timestamp with time zone,
 journal_from timestamp with time zone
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
 status_epoch bigint,
 claim_epoch bigint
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
 epoch_due_at timestamp with time zone,
 CONSTRAINT chk_intents_lifecycle CHECK (((lifecycle)::text = ANY ((ARRAY['DRAFT'::character varying, 'SHADOW'::character varying, 'ACTIVE'::character varying, 'SUSPENDED'::character varying, 'RETIRED'::character varying])::text[])))
);
CREATE TABLE automation.outcome_approvals (
 tenant_id character varying(128) NOT NULL,
 digest character varying(71) NOT NULL,
 decision_digest character varying(71) NOT NULL,
 evidence text NOT NULL,
 reviews text NOT NULL,
 revoked_at timestamp with time zone,
 revoked_by character varying(320)
);
CREATE TABLE automation.outcome_decisions (
 tenant_id character varying(128) NOT NULL,
 digest character varying(71) NOT NULL,
 token character varying(128) NOT NULL,
 version integer NOT NULL,
 evaluated_at timestamp with time zone NOT NULL,
 evidence text NOT NULL,
 action character varying(16) NOT NULL,
 next bigint,
 reason character varying(64) NOT NULL
);
CREATE TABLE automation.outcome_runtime (
 tenant_id character varying(128) NOT NULL,
 claim_gen bigint NOT NULL,
 claim_until timestamp with time zone NOT NULL,
 due_at timestamp with time zone NOT NULL,
 state text NOT NULL
);
CREATE TABLE automation.outcome_versions (
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 version integer NOT NULL,
 spec text NOT NULL,
 spec_digest character varying(71) NOT NULL,
 compiler_build character varying(64) NOT NULL,
 published_by character varying(320) NOT NULL,
 published_at timestamp with time zone NOT NULL
);
CREATE TABLE automation.purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TRIGGER intent_draft_authors AFTER UPDATE OF draft_digest, published_version ON automation.intents FOR EACH ROW EXECUTE FUNCTION automation.invalidate_intent_draft_authors();
CREATE TRIGGER intent_epoch_due BEFORE INSERT OR UPDATE OF epoch, lifecycle, deleted_at ON automation.intents FOR EACH ROW EXECUTE FUNCTION automation.mark_intent_epoch_due();
CREATE UNIQUE INDEX uix_agent_proposals_request ON automation.agent_proposals USING btree (tenant_id, proposer_client, proposer_sub, request_id) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_agent_proposals_tenant_token ON automation.agent_proposals USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_intent_plans_claim ON automation.intent_plans USING btree (intent_id, claim_gen);
CREATE UNIQUE INDEX uix_intent_versions_version ON automation.intent_versions USING btree (intent_id, version);
CREATE UNIQUE INDEX uix_intents_tenant_token ON automation.intents USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
