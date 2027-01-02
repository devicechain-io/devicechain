ALTER SEQUENCE "notification-management".audit_events_id_seq OWNED BY "notification-management".audit_events.id;
ALTER SEQUENCE "notification-management".board_report_deliveries_id_seq OWNED BY "notification-management".board_report_deliveries.id;
ALTER SEQUENCE "notification-management".board_report_recipients_id_seq OWNED BY "notification-management".board_report_recipients.id;
ALTER SEQUENCE "notification-management".board_report_runs_id_seq OWNED BY "notification-management".board_report_runs.id;
ALTER SEQUENCE "notification-management".board_reports_id_seq OWNED BY "notification-management".board_reports.id;
ALTER SEQUENCE "notification-management".notification_attempts_id_seq OWNED BY "notification-management".notification_attempts.id;
ALTER SEQUENCE "notification-management".notification_channels_id_seq OWNED BY "notification-management".notification_channels.id;
ALTER SEQUENCE "notification-management".notification_deferrals_id_seq OWNED BY "notification-management".notification_deferrals.id;
ALTER SEQUENCE "notification-management".notification_policies_id_seq OWNED BY "notification-management".notification_policies.id;
ALTER SEQUENCE "notification-management".notification_rules_id_seq OWNED BY "notification-management".notification_rules.id;
ALTER SEQUENCE "notification-management".notification_states_id_seq OWNED BY "notification-management".notification_states.id;
ALTER SEQUENCE "notification-management".secrets_id_seq OWNED BY "notification-management".secrets.id;
ALTER SEQUENCE "notification-management".sms_sends_id_seq OWNED BY "notification-management".sms_sends.id;
ALTER TABLE ONLY "notification-management".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".audit_events ALTER COLUMN id SET DEFAULT nextval('"notification-management".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".board_report_deliveries
 ADD CONSTRAINT board_report_deliveries_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".board_report_deliveries ALTER COLUMN id SET DEFAULT nextval('"notification-management".board_report_deliveries_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".board_report_recipients
 ADD CONSTRAINT board_report_recipients_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".board_report_recipients ALTER COLUMN id SET DEFAULT nextval('"notification-management".board_report_recipients_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".board_report_runs
 ADD CONSTRAINT board_report_runs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".board_report_runs ALTER COLUMN id SET DEFAULT nextval('"notification-management".board_report_runs_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".board_reports
 ADD CONSTRAINT board_reports_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".board_reports ALTER COLUMN id SET DEFAULT nextval('"notification-management".board_reports_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".notification_attempts
 ADD CONSTRAINT notification_attempts_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_attempts ALTER COLUMN id SET DEFAULT nextval('"notification-management".notification_attempts_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".notification_channels
 ADD CONSTRAINT notification_channels_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_channels ALTER COLUMN id SET DEFAULT nextval('"notification-management".notification_channels_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".notification_deferrals
 ADD CONSTRAINT notification_deferrals_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_deferrals ALTER COLUMN id SET DEFAULT nextval('"notification-management".notification_deferrals_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".notification_management_migrations
 ADD CONSTRAINT notification_management_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_policies
 ADD CONSTRAINT notification_policies_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_policies ALTER COLUMN id SET DEFAULT nextval('"notification-management".notification_policies_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".notification_rules
 ADD CONSTRAINT notification_rules_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_rules ALTER COLUMN id SET DEFAULT nextval('"notification-management".notification_rules_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".notification_states
 ADD CONSTRAINT notification_states_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".notification_states ALTER COLUMN id SET DEFAULT nextval('"notification-management".notification_states_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
ALTER TABLE ONLY "notification-management".secrets
 ADD CONSTRAINT secrets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".secrets ALTER COLUMN id SET DEFAULT nextval('"notification-management".secrets_id_seq'::regclass);
ALTER TABLE ONLY "notification-management".sms_daily
 ADD CONSTRAINT sms_daily_pkey PRIMARY KEY (tenant_id, day);
ALTER TABLE ONLY "notification-management".sms_sends
 ADD CONSTRAINT sms_sends_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "notification-management".sms_sends ALTER COLUMN id SET DEFAULT nextval('"notification-management".sms_sends_id_seq'::regclass);
CREATE FUNCTION "notification-management".sync_policy_device_type_token() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
 IF NEW.device_type_token IS NULL THEN
 NEW.device_type_token := NEW.device_type_token_v2;
 ELSIF NEW.device_type_token_v2 IS NULL THEN
 NEW.device_type_token_v2 := NEW.device_type_token;
 ELSIF NEW.device_type_token IS DISTINCT FROM NEW.device_type_token_v2 THEN
 RAISE EXCEPTION 'conflicting device_type_token columns';
 END IF;
 ELSIF NEW.device_type_token IS DISTINCT FROM OLD.device_type_token THEN
 IF NEW.device_type_token_v2 IS DISTINCT FROM OLD.device_type_token_v2
 AND NEW.device_type_token_v2 IS DISTINCT FROM NEW.device_type_token THEN
 RAISE EXCEPTION 'conflicting device_type_token columns';
 END IF;
 NEW.device_type_token_v2 := NEW.device_type_token;
 ELSIF NEW.device_type_token_v2 IS DISTINCT FROM OLD.device_type_token_v2 THEN
 NEW.device_type_token := NEW.device_type_token_v2;
 END IF;
 RETURN NEW;
END;
$$;
CREATE INDEX "idx_notification-management_notification_channels_channel_type" ON "notification-management".notification_channels USING btree (channel_type);
CREATE INDEX "idx_notification-management_notification_channels_deleted_at" ON "notification-management".notification_channels USING btree (deleted_at);
CREATE INDEX "idx_notification-management_notification_channels_tenant_id" ON "notification-management".notification_channels USING btree (tenant_id);
CREATE INDEX "idx_notification-management_notification_channels_token" ON "notification-management".notification_channels USING btree (token);
CREATE INDEX "idx_notification-management_notification_deferrals_policy_id" ON "notification-management".notification_deferrals USING btree (policy_id);
CREATE INDEX "idx_notification-management_notification_deferrals_release_at" ON "notification-management".notification_deferrals USING btree (release_at);
CREATE INDEX "idx_notification-management_notification_deferrals_tenant_id" ON "notification-management".notification_deferrals USING btree (tenant_id);
CREATE INDEX "idx_notification-management_notification_policies_deleted_at" ON "notification-management".notification_policies USING btree (deleted_at);
CREATE INDEX "idx_notification-management_notification_policies_devic2f007773" ON "notification-management".notification_policies USING btree (device_type_token);
CREATE INDEX "idx_notification-management_notification_policies_tenant_id" ON "notification-management".notification_policies USING btree (tenant_id);
CREATE INDEX "idx_notification-management_notification_policies_token" ON "notification-management".notification_policies USING btree (token);
CREATE INDEX "idx_notification-management_notification_rules_channel_id" ON "notification-management".notification_rules USING btree (channel_id);
CREATE INDEX "idx_notification-management_notification_rules_deleted_at" ON "notification-management".notification_rules USING btree (deleted_at);
CREATE INDEX "idx_notification-management_notification_rules_policy_id" ON "notification-management".notification_rules USING btree (policy_id);
CREATE INDEX "idx_notification-management_notification_rules_tenant_id" ON "notification-management".notification_rules USING btree (tenant_id);
CREATE INDEX "idx_notification-management_notification_states_alarm_key" ON "notification-management".notification_states USING btree (alarm_key);
CREATE INDEX "idx_notification-management_notification_states_deleted_at" ON "notification-management".notification_states USING btree (deleted_at);
CREATE INDEX "idx_notification-management_notification_states_pending_clear" ON "notification-management".notification_states USING btree (tenant_id, updated_at) WHERE ((cleared_at IS NOT NULL) AND (paged_targets IS NOT NULL));
CREATE INDEX "idx_notification-management_notification_states_tenant_id" ON "notification-management".notification_states USING btree (tenant_id);
CREATE INDEX "idx_notification-management_secrets_deleted_at" ON "notification-management".secrets USING btree (deleted_at);
CREATE INDEX "idx_notification-management_secrets_name" ON "notification-management".secrets USING btree (name);
CREATE INDEX "idx_notification-management_secrets_scope" ON "notification-management".secrets USING btree (scope);
CREATE INDEX "idx_notification-management_secrets_tenant_id" ON "notification-management".secrets USING btree (tenant_id);
CREATE INDEX idx_audit_tenant_time ON "notification-management".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_board_report_runs_due ON "notification-management".board_report_runs USING btree (tenant_id, next_attempt_at) WHERE (next_attempt_at IS NOT NULL);
CREATE INDEX ix_notification_attempts_tenant_alarm ON "notification-management".notification_attempts USING btree (tenant_id, alarm_token, created_at DESC, id DESC);
CREATE INDEX ix_notification_attempts_tenant_channel ON "notification-management".notification_attempts USING btree (tenant_id, channel_token, status, created_at DESC, id DESC);
CREATE INDEX ix_notification_attempts_tenant_time ON "notification-management".notification_attempts USING btree (tenant_id, created_at DESC, id DESC);
CREATE INDEX ix_notification_policies_device_type_token_v2 ON "notification-management".notification_policies USING btree (device_type_token_v2) WHERE (device_type_token_v2 IS NOT NULL);
CREATE SCHEMA "notification-management";
CREATE SEQUENCE "notification-management".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".board_report_deliveries_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".board_report_recipients_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".board_report_runs_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".board_reports_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".notification_attempts_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".notification_channels_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".notification_deferrals_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".notification_policies_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".notification_rules_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".notification_states_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".secrets_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "notification-management".sms_sends_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "notification-management".audit_events (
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
CREATE TABLE "notification-management".board_report_deliveries (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 run_id bigint NOT NULL,
 email character varying(320) NOT NULL,
 status character varying(16) NOT NULL,
 reason character varying(32),
 message_id character varying(64) NOT NULL,
 attempted_at timestamp with time zone
);
CREATE TABLE "notification-management".board_report_recipients (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 report_id bigint NOT NULL,
 email character varying(320) NOT NULL,
 stopped_at timestamp with time zone,
 removed_at timestamp with time zone
);
CREATE TABLE "notification-management".board_report_runs (
 id bigint NOT NULL,
 created_at timestamp with time zone NOT NULL,
 tenant_id character varying(128) NOT NULL,
 report_id bigint NOT NULL,
 scheduled_for timestamp with time zone NOT NULL,
 status character varying(16) NOT NULL,
 reason character varying(32),
 attempts smallint DEFAULT 0 NOT NULL,
 next_attempt_at timestamp with time zone,
 finished_at timestamp with time zone,
 csv_permission character varying(36)
);
CREATE TABLE "notification-management".board_reports (
 id bigint NOT NULL,
 created_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 slot smallint NOT NULL,
 name character varying(256) NOT NULL,
 dashboard_id bigint NOT NULL,
 dashboard_token character varying(128) NOT NULL,
 channel_id bigint NOT NULL,
 owner character varying(320) NOT NULL,
 permission character varying(36) NOT NULL,
 permission_expires_at timestamp with time zone NOT NULL,
 cron character varying(128) NOT NULL,
 time_zone character varying(64) NOT NULL,
 window_days smallint NOT NULL,
 paused_at timestamp with time zone,
 pause_reason character varying(32),
 test_window timestamp with time zone,
 test_count smallint DEFAULT 0 NOT NULL,
 next_fire_at timestamp with time zone,
 csv_permission character varying(36)
);
CREATE TABLE "notification-management".notification_attempts (
 id bigint NOT NULL,
 created_at timestamp with time zone NOT NULL,
 tenant_id character varying(128) NOT NULL,
 alarm_token character varying(128) NOT NULL,
 trigger_kind character varying(32) NOT NULL,
 policy_token character varying(128),
 channel_token character varying(128) NOT NULL,
 channel_type character varying(32) NOT NULL,
 recipients jsonb,
 subject_hash character varying(64),
 status character varying(32) NOT NULL,
 attempt bigint DEFAULT 0 NOT NULL,
 max_attempts bigint DEFAULT 0 NOT NULL,
 latency_millis bigint,
 error_code character varying(32),
 error_message character varying(512)
);
CREATE TABLE "notification-management".notification_channels (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128),
 description character varying(1024),
 metadata jsonb,
 channel_type character varying(32) NOT NULL,
 config jsonb,
 enabled boolean DEFAULT true NOT NULL
);
CREATE TABLE "notification-management".notification_deferrals (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 alarm_token character varying(128) NOT NULL,
 policy_id bigint NOT NULL,
 alarm_key character varying(256) NOT NULL,
 severity character varying(16),
 occurred_time timestamp with time zone,
 release_at timestamp with time zone NOT NULL,
 attempts bigint DEFAULT 0 NOT NULL,
 event jsonb NOT NULL,
 held_by_window character varying(128),
 lease_until timestamp with time zone,
 hold_until timestamp with time zone
);
CREATE TABLE "notification-management".notification_management_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "notification-management".notification_policies (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 token character varying(128) NOT NULL,
 name character varying(128),
 description character varying(1024),
 metadata jsonb,
 device_type_token character varying(128),
 throttle_seconds bigint,
 enabled boolean DEFAULT true NOT NULL,
 escalate_after_seconds bigint,
 max_escalations bigint,
 quiet_hours_timezone character varying(64),
 quiet_hours_slots jsonb,
 quiet_hours_bypass_severity character varying(16),
 notify_on_clear boolean DEFAULT false NOT NULL,
 notify_on_clear_since timestamp with time zone,
 device_type_token_v2 character varying(128)
);
CREATE TABLE "notification-management".notification_rules (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 policy_id bigint NOT NULL,
 severity character varying(16) NOT NULL,
 channel_id bigint NOT NULL,
 recipients jsonb
);
CREATE TABLE "notification-management".notification_states (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 alarm_token character varying(128) NOT NULL,
 alarm_key character varying(256) NOT NULL,
 severity character varying(16),
 first_notified_at timestamp with time zone,
 last_notified_at timestamp with time zone,
 notify_count bigint DEFAULT 0 NOT NULL,
 acknowledged_at timestamp with time zone,
 cleared_at timestamp with time zone,
 escalation_level bigint DEFAULT 0 NOT NULL,
 last_escalated_at timestamp with time zone,
 cycle_raised_at timestamp with time zone,
 clear_notified_at timestamp with time zone,
 clear_notified_cycle timestamp with time zone,
 paged_targets jsonb,
 paged_cycle timestamp with time zone,
 originator_type text,
 originator_id bigint,
 device_token text,
 device_name text,
 device_type_token text,
 source_at timestamp with time zone,
 escalation_base_at timestamp with time zone,
 position_derived boolean,
 severity_at timestamp with time zone,
 ordered_severity character varying(16),
 severity_cycle timestamp with time zone,
 severity_unverified boolean DEFAULT false NOT NULL,
 severity_checked_at timestamp with time zone,
 pending_escalation_tier bigint,
 pending_escalation_lease timestamp with time zone,
 pending_escalation_attempts bigint,
 pending_escalation_owner text
);
CREATE TABLE "notification-management".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TABLE "notification-management".secrets (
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
CREATE TABLE "notification-management".sms_daily (
 tenant_id character varying(128) NOT NULL,
 day character varying(10) NOT NULL,
 ceiling bigint NOT NULL,
 used bigint NOT NULL
);
CREATE TABLE "notification-management".sms_sends (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 channel_id bigint NOT NULL,
 alarm_token character varying(128) NOT NULL,
 cycle_us bigint NOT NULL,
 step character varying(16) NOT NULL,
 step_ref bigint NOT NULL,
 reserved_at timestamp with time zone NOT NULL,
 status character varying(16) NOT NULL,
 reason character varying(32),
 settled_at timestamp with time zone
);
CREATE TRIGGER sync_policy_device_type_token BEFORE INSERT OR UPDATE OF device_type_token, device_type_token_v2 ON "notification-management".notification_policies FOR EACH ROW EXECUTE FUNCTION "notification-management".sync_policy_device_type_token();
CREATE UNIQUE INDEX uix_board_report_deliveries_run_email ON "notification-management".board_report_deliveries USING btree (tenant_id, run_id, email);
CREATE UNIQUE INDEX uix_board_report_recipients_report_email ON "notification-management".board_report_recipients USING btree (tenant_id, report_id, email);
CREATE UNIQUE INDEX uix_board_report_runs_firing ON "notification-management".board_report_runs USING btree (tenant_id, report_id, scheduled_for);
CREATE UNIQUE INDEX uix_board_reports_tenant_slot ON "notification-management".board_reports USING btree (tenant_id, slot);
CREATE UNIQUE INDEX uix_board_reports_tenant_token ON "notification-management".board_reports USING btree (tenant_id, token);
CREATE UNIQUE INDEX uix_notification_channels_tenant_token ON "notification-management".notification_channels USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_notification_deferrals_tenant_alarm_policy ON "notification-management".notification_deferrals USING btree (tenant_id, alarm_token, policy_id);
CREATE UNIQUE INDEX uix_notification_policies_tenant_token ON "notification-management".notification_policies USING btree (tenant_id, token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_notification_states_tenant_alarm_token ON "notification-management".notification_states USING btree (tenant_id, alarm_token) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_secrets_tenant_scope_name ON "notification-management".secrets USING btree (tenant_id, scope, name) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uix_sms_sends_step ON "notification-management".sms_sends USING btree (tenant_id, channel_id, alarm_token, cycle_us, step, step_ref);
