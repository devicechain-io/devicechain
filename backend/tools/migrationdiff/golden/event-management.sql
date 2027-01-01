ALTER SEQUENCE "event-management".audit_events_id_seq OWNED BY "event-management".audit_events.id;
ALTER SEQUENCE "event-management".calculated_backfills_id_seq OWNED BY "event-management".calculated_backfills.id;
ALTER SEQUENCE "event-management".export_batch_seq OWNED BY "event-management".parquet_markers.batch_id;
ALTER SEQUENCE "event-management".secrets_id_seq OWNED BY "event-management".secrets.id;
ALTER TABLE ONLY "event-management".analytics_surface_generation
 ADD CONSTRAINT analytics_surface_generation_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "event-management".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "event-management".audit_events ALTER COLUMN id SET DEFAULT nextval('"event-management".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "event-management".calculated_backfills
 ADD CONSTRAINT calculated_backfills_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "event-management".calculated_backfills ALTER COLUMN id SET DEFAULT nextval('"event-management".calculated_backfills_id_seq'::regclass);
ALTER TABLE ONLY "event-management".device_token_holders
 ADD CONSTRAINT device_token_holders_pkey PRIMARY KEY (tenant_id, device_token);
ALTER TABLE ONLY "event-management".entity_deletion_watermarks
 ADD CONSTRAINT entity_deletion_watermarks_pkey PRIMARY KEY (tenant_id, entity_type, entity_token);
ALTER TABLE ONLY "event-management".event_management_migrations
 ADD CONSTRAINT event_management_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "event-management".events
 ADD CONSTRAINT events_pkey PRIMARY KEY (tenant_id, occurred_time, event_id);
ALTER TABLE ONLY "event-management".parquet_destinations
 ADD CONSTRAINT parquet_destinations_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "event-management".parquet_exports
 ADD CONSTRAINT parquet_exports_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "event-management".parquet_gaps
 ADD CONSTRAINT parquet_gaps_pkey PRIMARY KEY (tenant_id, run_id, batch_id);
ALTER TABLE ONLY "event-management".parquet_jobs
 ADD CONSTRAINT parquet_jobs_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "event-management".parquet_markers
 ADD CONSTRAINT parquet_markers_pkey PRIMARY KEY (tenant_id, export_id, batch_id);
ALTER TABLE ONLY "event-management".parquet_parts
 ADD CONSTRAINT parquet_parts_pkey PRIMARY KEY (tenant_id, run_id, kind, ordinal);
ALTER TABLE ONLY "event-management".parquet_run_markers
 ADD CONSTRAINT parquet_run_markers_pkey PRIMARY KEY (tenant_id, export_id, batch_id);
ALTER TABLE ONLY "event-management".parquet_runs
 ADD CONSTRAINT parquet_runs_pkey PRIMARY KEY (tenant_id, run_id);
ALTER TABLE ONLY "event-management".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
ALTER TABLE ONLY "event-management".replay_budgets
 ADD CONSTRAINT replay_budgets_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "event-management".replay_coverage_inventories
 ADD CONSTRAINT replay_coverage_inventories_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "event-management".replay_coverage_owners
 ADD CONSTRAINT replay_coverage_owners_pkey PRIMARY KEY (tenant_id, owner);
ALTER TABLE ONLY "event-management".replay_coverage_proofs
 ADD CONSTRAINT replay_coverage_proofs_pkey PRIMARY KEY (tenant_id, owner, route_key);
ALTER TABLE ONLY "event-management".replay_coverage_replica_routes
 ADD CONSTRAINT replay_coverage_replica_routes_pkey PRIMARY KEY (tenant_id, owner, replica, route_key, hooked);
ALTER TABLE ONLY "event-management".replay_coverage_replicas
 ADD CONSTRAINT replay_coverage_replicas_pkey PRIMARY KEY (tenant_id, owner, replica);
ALTER TABLE ONLY "event-management".replay_coverage_routes
 ADD CONSTRAINT replay_coverage_routes_pkey PRIMARY KEY (tenant_id, owner, route_key);
ALTER TABLE ONLY "event-management".replay_cutoffs
 ADD CONSTRAINT replay_cutoffs_pkey PRIMARY KEY (route, generation);
ALTER TABLE ONLY "event-management".replay_items
 ADD CONSTRAINT replay_items_pkey PRIMARY KEY (job_id, "position");
ALTER TABLE ONLY "event-management".replay_jobs
 ADD CONSTRAINT replay_jobs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "event-management".replay_jobs
 ADD CONSTRAINT replay_jobs_tenant_id_request_id_key UNIQUE (tenant_id, request_id);
ALTER TABLE ONLY "event-management".replay_quota_accounts
 ADD CONSTRAINT replay_quota_accounts_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "event-management".replay_quota_registrations
 ADD CONSTRAINT replay_quota_registrations_pkey PRIMARY KEY (tenant_id, holder, scope);
ALTER TABLE ONLY "event-management".replay_quota_reservations
 ADD CONSTRAINT replay_quota_reservations_pkey PRIMARY KEY (tenant_id, id);
ALTER TABLE ONLY "event-management".replay_quota_reservations
 ADD CONSTRAINT replay_quota_reservations_tenant_id_request_id_key UNIQUE (tenant_id, request_id);
ALTER TABLE ONLY "event-management".replay_receipts
 ADD CONSTRAINT replay_receipts_pkey PRIMARY KEY (tenant_id, incarnation, source);
ALTER TABLE ONLY "event-management".rollup_levels
 ADD CONSTRAINT rollup_levels_pkey PRIMARY KEY (level);
ALTER TABLE ONLY "event-management".secrets
 ADD CONSTRAINT secrets_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "event-management".secrets ALTER COLUMN id SET DEFAULT nextval('"event-management".secrets_id_seq'::regclass);
ALTER TABLE ONLY "event-management".tenant_usage_coverage_generations
 ADD CONSTRAINT tenant_usage_coverage_generations_pkey PRIMARY KEY (tenant_id, epoch, generation);
ALTER TABLE ONLY "event-management".tenant_usage_coverage_hours
 ADD CONSTRAINT tenant_usage_coverage_hours_pkey PRIMARY KEY (tenant_id, epoch, generation, hour);
ALTER TABLE ONLY "event-management".tenant_usage_coverage_receipts
 ADD CONSTRAINT tenant_usage_coverage_receipts_pkey PRIMARY KEY (tenant_id, epoch, generation, source, receipt);
ALTER TABLE ONLY "event-management".tenant_usage_daily
 ADD CONSTRAINT tenant_usage_daily_pkey PRIMARY KEY (tenant_id, day);
ALTER TABLE ONLY "event-management".tenant_usage_devices
 ADD CONSTRAINT tenant_usage_devices_pkey PRIMARY KEY (tenant_id, day, device_token);
ALTER TABLE ONLY "event-management".tenant_usage_dimensions
 ADD CONSTRAINT tenant_usage_dimensions_pkey PRIMARY KEY (tenant_id, day, kind);
ALTER TABLE ONLY "event-management".tenant_usage_hourly
 ADD CONSTRAINT tenant_usage_hourly_pkey PRIMARY KEY (tenant_id, hour);
ALTER TABLE ONLY "event-management".tenant_usage_ledger
 ADD CONSTRAINT tenant_usage_ledger_pkey PRIMARY KEY (day);
ALTER TABLE ONLY "event-management".tenant_usage_state
 ADD CONSTRAINT tenant_usage_state_pkey PRIMARY KEY (name);
CREATE FUNCTION analytics.reader_tenant() RETURNS text
 LANGUAGE sql STABLE
 AS $$
 SELECT CASE
 WHEN session_user::text NOT IN ('analytics_reader', 'analytics_location_reader')
 AND session_user::text LIKE 'analytics=_%' ESCAPE '='
 THEN substring(session_user::text from 11)
 END
 $$;
CREATE INDEX "idx_event-management_secrets_deleted_at" ON "event-management".secrets USING btree (deleted_at);
CREATE INDEX "idx_event-management_secrets_name" ON "event-management".secrets USING btree (name);
CREATE INDEX "idx_event-management_secrets_scope" ON "event-management".secrets USING btree (scope);
CREATE INDEX "idx_event-management_secrets_tenant_id" ON "event-management".secrets USING btree (tenant_id);
CREATE INDEX idx_audit_tenant_time ON "event-management".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_calculated_backfills_status_updated ON "event-management".calculated_backfills USING btree (status, updated_at);
CREATE INDEX idx_calculated_backfills_tenant_profile ON "event-management".calculated_backfills USING btree (tenant_id, profile_token, created_at DESC);
CREATE INDEX idx_entity_deletion_watermarks_resweep ON "event-management".entity_deletion_watermarks USING btree (resweep_after) WHERE (resweep_after IS NOT NULL);
CREATE INDEX idx_event_anchors_lookup ON "event-management".event_anchors USING btree (tenant_id, anchor_type, anchor_token, occurred_time DESC);
CREATE INDEX idx_events_processed_time_brin ON "event-management".events USING brin (processed_time);
CREATE INDEX idx_events_tenant_device_time ON "event-management".events USING btree (tenant_id, device_token, occurred_time DESC);
CREATE INDEX idx_failed_event_records_device ON "event-management".failed_event_records USING btree (tenant_id, device_token, reason, occurred_time DESC);
CREATE INDEX idx_failed_event_records_tenant_time ON "event-management".failed_event_records USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_measurement_tenant_device_name_time ON "event-management".measurement_events USING btree (tenant_id, device_token, name, occurred_time DESC);
CREATE INDEX idx_parquet_markers_pending ON "event-management".parquet_markers USING btree (tenant_id, export_id, batch_id) WHERE (assigned IS NULL);
CREATE INDEX idx_parquet_parts_receipts ON "event-management".parquet_parts USING btree (tenant_id, day, last_occurred_time, first_occurred_time) WHERE ((kind = 'DATA'::text) AND (state = 'VERIFIED'::text));
CREATE INDEX idx_parquet_run_markers_run ON "event-management".parquet_run_markers USING btree (tenant_id, run_id);
CREATE INDEX idx_replay_coverage_proofs_stream ON "event-management".replay_coverage_proofs USING btree (tenant_id, stream);
CREATE INDEX idx_replay_coverage_replica_routes_route ON "event-management".replay_coverage_replica_routes USING btree (tenant_id, owner, route_key);
CREATE INDEX idx_replay_items_pending ON "event-management".replay_items USING btree (tenant_id, claim_until) WHERE (status = 'PENDING'::text);
CREATE INDEX idx_replay_items_recovered ON "event-management".replay_items USING btree (tenant_id, failure_id) WHERE (status = ANY (ARRAY['REPLAYED'::text, 'DUPLICATE'::text]));
CREATE INDEX idx_replay_quota_reservations_closed ON "event-management".replay_quota_reservations USING btree (closed_at) WHERE (state = 'CLOSED'::text);
CREATE INDEX idx_replay_quota_reservations_open ON "event-management".replay_quota_reservations USING btree (tenant_id, holder) WHERE (state = 'OPEN'::text);
CREATE INDEX idx_replay_receipts_created ON "event-management".replay_receipts USING btree (created_at);
CREATE INDEX idx_usage_coverage_receipts_hour ON "event-management".tenant_usage_coverage_receipts USING btree (tenant_id, epoch, generation, hour, source, receipt);
CREATE INDEX measurement_events_occurred_time_idx ON "event-management".measurement_events USING btree (occurred_time DESC);
CREATE SCHEMA "event-management";
CREATE SCHEMA analytics;
CREATE SEQUENCE "event-management".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "event-management".calculated_backfills_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "event-management".export_batch_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "event-management".secrets_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "event-management".alert_events (
 tenant_id character varying(128) NOT NULL,
 event_id bytea NOT NULL,
 payload_id bytea NOT NULL,
 device_token character varying(128) NOT NULL COLLATE pg_catalog."C",
 event_type bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 type text NOT NULL,
 level bigint NOT NULL,
 message text,
 source text
);
CREATE TABLE "event-management".analytics_surface_generation (
 id integer NOT NULL,
 generation integer NOT NULL,
 CONSTRAINT analytics_surface_generation_generation_check CHECK ((generation >= 0)),
 CONSTRAINT analytics_surface_generation_id_check CHECK ((id = 1))
);
CREATE TABLE "event-management".audit_events (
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
CREATE TABLE "event-management".calculated_backfills (
 id bigint NOT NULL,
 tenant_id character varying(128) NOT NULL,
 token text NOT NULL,
 profile_token text NOT NULL,
 profile_version_token text NOT NULL,
 profile_version bigint NOT NULL,
 metric_keys jsonb NOT NULL,
 plan jsonb NOT NULL,
 warnings jsonb DEFAULT '[]'::jsonb NOT NULL,
 device_filter jsonb,
 range_from timestamp with time zone NOT NULL,
 range_to timestamp with time zone NOT NULL,
 status text NOT NULL,
 claim_epoch bigint DEFAULT 0 NOT NULL,
 phase text DEFAULT 'FILL'::text NOT NULL,
 roster_after_id bigint DEFAULT 0 NOT NULL,
 cursor_window timestamp with time zone,
 refresh_cursor timestamp with time zone,
 devices_total bigint,
 devices_done bigint DEFAULT 0 NOT NULL,
 samples bigint DEFAULT 0 NOT NULL,
 computed bigint DEFAULT 0 NOT NULL,
 written bigint DEFAULT 0 NOT NULL,
 already_present bigint DEFAULT 0 NOT NULL,
 windows_compressed bigint DEFAULT 0 NOT NULL,
 windows_beyond_retention bigint DEFAULT 0 NOT NULL,
 windows_refreshed bigint DEFAULT 0 NOT NULL,
 skipped jsonb DEFAULT '{}'::jsonb NOT NULL,
 failure text,
 created_by text,
 created_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 started_at timestamp with time zone,
 finished_at timestamp with time zone,
 cancel_requested_at timestamp with time zone,
 CONSTRAINT chk_calculated_backfills_phase CHECK ((phase = ANY (ARRAY['FILL'::text, 'REFRESH'::text]))),
 CONSTRAINT chk_calculated_backfills_status CHECK ((status = ANY (ARRAY['QUEUED'::text, 'RUNNING'::text, 'SUCCEEDED'::text, 'CANCELLED'::text, 'FAILED'::text])))
);
CREATE TABLE "event-management".device_token_holders (
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 held_since timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".entity_deletion_watermarks (
 tenant_id character varying(128) NOT NULL,
 entity_type character varying(64) NOT NULL,
 entity_token character varying(128) NOT NULL,
 deleted_time timestamp with time zone NOT NULL,
 resweep_after timestamp with time zone,
 armed_at timestamp with time zone,
 holder_checked_deletion timestamp with time zone,
 holder_check_after timestamp with time zone,
 holder_check_delay_seconds integer DEFAULT 0 NOT NULL
);
CREATE TABLE "event-management".event_anchors (
 tenant_id character varying(128) NOT NULL,
 event_id bytea NOT NULL,
 device_token character varying(128) NOT NULL COLLATE pg_catalog."C",
 event_type bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 anchor_type text NOT NULL,
 anchor_token character varying(128) NOT NULL COLLATE pg_catalog."C"
);
CREATE TABLE "event-management".event_management_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "event-management".events (
 tenant_id character varying(128) NOT NULL,
 event_id bytea NOT NULL,
 device_token character varying(128) NOT NULL COLLATE pg_catalog."C",
 event_type bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 source text,
 alt_id text,
 processed_time timestamp with time zone,
 device_incarnation bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "event-management".failed_event_records (
 tenant_id character varying(128) NOT NULL,
 row_id character varying(32) NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 record_seq bigint NOT NULL,
 source_area character varying(64) NOT NULL,
 reason integer NOT NULL,
 device_token character varying(128) DEFAULT ''::character varying NOT NULL COLLATE pg_catalog."C",
 event_type bigint,
 error character varying(512) DEFAULT ''::character varying NOT NULL,
 correlation character varying(128) DEFAULT ''::character varying NOT NULL,
 payload_retained boolean NOT NULL,
 suppressed bigint DEFAULT 0 NOT NULL,
 principal_kind integer,
 principal_id character varying(128),
 failure_stage integer,
 target_device_token character varying(128),
 target_device_incarnation bigint,
 archive_time_nanos bigint
);
CREATE TABLE "event-management".location_events (
 tenant_id character varying(128) NOT NULL,
 event_id bytea NOT NULL,
 payload_id bytea NOT NULL,
 device_token character varying(128) NOT NULL COLLATE pg_catalog."C",
 event_type bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 latitude numeric(10,8),
 longitude numeric(11,8),
 elevation numeric(12,4),
 accuracy numeric(12,4),
 speed numeric(12,4),
 heading numeric(7,4)
);
CREATE TABLE "event-management".measurement_events (
 tenant_id character varying(128) NOT NULL,
 event_id bytea NOT NULL,
 payload_id bytea NOT NULL,
 device_token character varying(128) NOT NULL COLLATE pg_catalog."C",
 event_type bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 name text NOT NULL,
 value numeric(20,8),
 classifier bigint,
 unit text,
 data_type character varying(32),
 text_value text,
 batch_id bigint
);
CREATE TABLE "event-management".parquet_destinations (
 tenant_id character varying(128) NOT NULL,
 incarnation timestamp with time zone NOT NULL,
 destination_id text NOT NULL,
 endpoint text NOT NULL,
 region text NOT NULL,
 bucket text NOT NULL,
 prefix text NOT NULL,
 generation bigint NOT NULL,
 credential_ref text NOT NULL,
 probed_generation bigint NOT NULL,
 probed_at timestamp with time zone
);
CREATE TABLE "event-management".parquet_exports (
 tenant_id character varying(128) NOT NULL,
 token text NOT NULL,
 enabled boolean NOT NULL,
 coverage_start timestamp with time zone NOT NULL,
 revision bigint NOT NULL,
 incarnation timestamp with time zone NOT NULL,
 generation bigint DEFAULT 0 NOT NULL,
 delivery text DEFAULT 'CLOSED'::text NOT NULL
);
CREATE TABLE "event-management".parquet_gaps (
 tenant_id character varying(128) NOT NULL,
 run_id text NOT NULL,
 batch_id bigint NOT NULL,
 earliest timestamp with time zone NOT NULL,
 latest timestamp with time zone NOT NULL,
 expected bigint NOT NULL,
 new_rows bigint NOT NULL,
 already_published bigint NOT NULL,
 missing bigint NOT NULL,
 reason text NOT NULL,
 CONSTRAINT parquet_gaps_reason CHECK ((reason = 'SOURCE_MISSING'::text))
);
CREATE TABLE "event-management".parquet_jobs (
 tenant_id character varying(128) NOT NULL,
 incarnation timestamp with time zone NOT NULL,
 export_id text NOT NULL,
 revision bigint NOT NULL,
 destination_id text NOT NULL,
 schedule text NOT NULL,
 next_cycle timestamp with time zone NOT NULL,
 last_turn timestamp with time zone,
 CONSTRAINT parquet_jobs_schedule CHECK ((schedule = ANY (ARRAY['HOURLY'::text, 'DAILY'::text])))
);
CREATE TABLE "event-management".parquet_markers (
 tenant_id character varying(128) NOT NULL,
 export_id text NOT NULL,
 batch_id bigint NOT NULL,
 earliest timestamp with time zone NOT NULL,
 latest timestamp with time zone NOT NULL,
 count bigint NOT NULL,
 assigned boolean,
 CONSTRAINT parquet_markers_positive CHECK ((count > 0))
);
CREATE TABLE "event-management".parquet_parts (
 tenant_id character varying(128) NOT NULL,
 run_id text NOT NULL,
 kind text NOT NULL,
 ordinal bigint NOT NULL,
 state text NOT NULL,
 day date NOT NULL,
 window_start timestamp with time zone NOT NULL,
 window_end timestamp with time zone NOT NULL,
 after_occurred_time timestamp with time zone,
 after_payload_id bytea,
 first_occurred_time timestamp with time zone NOT NULL,
 first_payload_id bytea NOT NULL,
 last_occurred_time timestamp with time zone NOT NULL,
 last_payload_id bytea NOT NULL,
 encoder_version text NOT NULL,
 object_key text NOT NULL,
 length bigint NOT NULL,
 sha256 bytea NOT NULL,
 row_count bigint NOT NULL,
 deltas bytea,
 CONSTRAINT parquet_parts_state CHECK ((state = ANY (ARRAY['FROZEN'::text, 'VERIFIED'::text, 'ABANDONED'::text])))
);
CREATE TABLE "event-management".parquet_run_markers (
 tenant_id character varying(128) NOT NULL,
 export_id text NOT NULL,
 batch_id bigint NOT NULL,
 run_id text NOT NULL,
 found bigint DEFAULT 0 NOT NULL,
 new_rows bigint DEFAULT 0 NOT NULL,
 already_published bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "event-management".parquet_runs (
 tenant_id character varying(128) NOT NULL,
 run_id text NOT NULL,
 incarnation timestamp with time zone NOT NULL,
 export_id text NOT NULL,
 revision bigint NOT NULL,
 destination_id text NOT NULL,
 cycle timestamp with time zone NOT NULL,
 part bigint NOT NULL,
 state text NOT NULL,
 lease_owner text NOT NULL,
 epoch bigint NOT NULL,
 lease_until timestamp with time zone NOT NULL,
 next_retry timestamp with time zone,
 error_class character varying(64) NOT NULL,
 created_at timestamp with time zone NOT NULL,
 finished_at timestamp with time zone,
 window_start timestamp with time zone,
 window_end timestamp with time zone,
 seek_occurred_time timestamp with time zone,
 seek_payload_id bytea,
 scan_complete boolean DEFAULT false NOT NULL,
 next_ordinal bigint DEFAULT 0 NOT NULL,
 encoder_version text,
 root_key text,
 root_bytes bytea,
 root_sha256 bytea,
 root_length bigint,
 marker_count bigint,
 new_rows bigint,
 already_published bigint,
 missing bigint,
 replay bytea,
 CONSTRAINT parquet_runs_state CHECK ((state = ANY (ARRAY['ACTIVE'::text, 'HOLD'::text, 'PUBLISHED'::text])))
);
CREATE TABLE "event-management".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TABLE "event-management".replay_budgets (
 tenant_id character varying(128) NOT NULL,
 attempt_at timestamp with time zone,
 attempt_tokens double precision,
 reading_at timestamp with time zone,
 reading_tokens double precision,
 admission_at timestamp with time zone,
 admission_tokens double precision,
 dry_run_at timestamp with time zone,
 dry_run_tokens double precision
);
CREATE TABLE "event-management".replay_coverage_inventories (
 tenant_id character varying(128) NOT NULL,
 revision bigint NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 CONSTRAINT replay_coverage_inventories_revision CHECK ((revision >= 0))
);
CREATE TABLE "event-management".replay_coverage_owners (
 tenant_id character varying(128) NOT NULL,
 owner character varying(64) NOT NULL,
 revision bigint NOT NULL,
 taken_at timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".replay_coverage_proofs (
 tenant_id character varying(128) NOT NULL,
 owner character varying(64) NOT NULL,
 route_key character varying(200) NOT NULL,
 stream character varying(200) NOT NULL,
 stream_generation bigint NOT NULL,
 accounting_generation bigint NOT NULL,
 source_holder character varying(200) NOT NULL,
 first_sequence bigint NOT NULL,
 revision bigint NOT NULL,
 attested_at timestamp with time zone NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 CONSTRAINT replay_coverage_proofs_positive CHECK (((stream_generation > 0) AND (accounting_generation > 0) AND (first_sequence > 0) AND (revision > 0)))
);
CREATE TABLE "event-management".replay_coverage_replica_routes (
 tenant_id character varying(128) NOT NULL,
 owner character varying(64) NOT NULL,
 replica character varying(200) NOT NULL,
 route_key character varying(200) NOT NULL,
 class character varying(64) NOT NULL,
 bypassable boolean NOT NULL,
 hooked boolean DEFAULT false NOT NULL,
 binding character varying(200) DEFAULT ''::character varying NOT NULL
);
CREATE TABLE "event-management".replay_coverage_replicas (
 tenant_id character varying(128) NOT NULL,
 owner character varying(64) NOT NULL,
 replica character varying(200) NOT NULL,
 incarnation bigint NOT NULL,
 revision bigint NOT NULL,
 taken_at timestamp with time zone NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 CONSTRAINT replay_coverage_replicas_positive CHECK (((incarnation > 0) AND (revision > 0)))
);
CREATE TABLE "event-management".replay_coverage_routes (
 tenant_id character varying(128) NOT NULL,
 owner character varying(64) NOT NULL,
 route_key character varying(200) NOT NULL,
 class character varying(64) NOT NULL,
 bypassable boolean NOT NULL,
 declared_at timestamp with time zone NOT NULL,
 binding character varying(200) DEFAULT ''::character varying NOT NULL
);
CREATE TABLE "event-management".replay_cutoffs (
 route text NOT NULL,
 generation bigint NOT NULL,
 last_sequence bigint NOT NULL,
 tenant_id text,
 CONSTRAINT replay_cutoffs_instance_scope CHECK ((tenant_id IS NULL))
);
CREATE TABLE "event-management".replay_items (
 tenant_id character varying(128) NOT NULL,
 job_id character varying(32) NOT NULL,
 "position" integer NOT NULL,
 failure_id character varying(128) NOT NULL,
 status text NOT NULL,
 detail_code text NOT NULL,
 original_reason integer,
 new_reason integer,
 generation bigint NOT NULL,
 claim_until timestamp with time zone NOT NULL,
 device_incarnation bigint,
 event_id bytea,
 event_occurred_time timestamp with time zone
);
CREATE TABLE "event-management".replay_jobs (
 tenant_id character varying(128) NOT NULL,
 id character varying(32) NOT NULL,
 request_id character varying(128) NOT NULL,
 selectors text NOT NULL,
 actor text NOT NULL,
 truncated boolean NOT NULL,
 created_at timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".replay_quota_accounts (
 tenant_id character varying(128) NOT NULL,
 generation bigint NOT NULL,
 rate_per_second double precision NOT NULL,
 burst double precision NOT NULL,
 free double precision NOT NULL,
 reserved bigint NOT NULL,
 refill_at timestamp with time zone NOT NULL,
 pending_rate double precision,
 pending_burst double precision,
 ceiling_version bigint DEFAULT 0 NOT NULL,
 epoch text DEFAULT ''::text NOT NULL
);
CREATE TABLE "event-management".replay_quota_registrations (
 tenant_id character varying(128) NOT NULL,
 holder character varying(200) NOT NULL,
 scope character varying(64) NOT NULL
);
CREATE TABLE "event-management".replay_quota_reservations (
 tenant_id character varying(128) NOT NULL,
 id character varying(32) NOT NULL,
 request_id character varying(128) NOT NULL,
 holder character varying(200) NOT NULL,
 scope character varying(64) NOT NULL,
 generation bigint NOT NULL,
 tokens bigint NOT NULL,
 state text NOT NULL,
 spent bigint,
 close_reason text,
 created_at timestamp with time zone NOT NULL,
 closed_at timestamp with time zone,
 epoch text DEFAULT ''::text NOT NULL,
 CONSTRAINT replay_quota_reservations_positive CHECK ((tokens > 0))
);
CREATE TABLE "event-management".replay_receipts (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 source character varying(128) NOT NULL,
 created_at timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".rollup_levels (
 level character varying(32) NOT NULL,
 complete_from timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".secrets (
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
CREATE TABLE "event-management".state_change_events (
 tenant_id character varying(128) NOT NULL,
 event_id bytea NOT NULL,
 device_token character varying(128) NOT NULL COLLATE pg_catalog."C",
 event_type bigint NOT NULL,
 occurred_time timestamp with time zone NOT NULL,
 state character varying(16) NOT NULL,
 reason text,
 session_id bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "event-management".tenant_usage_coverage_generations (
 tenant_id character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 generation character varying(128) NOT NULL,
 first_hour timestamp with time zone NOT NULL,
 sources text NOT NULL
);
CREATE TABLE "event-management".tenant_usage_coverage_hours (
 tenant_id character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 generation character varying(128) NOT NULL,
 hour timestamp with time zone NOT NULL,
 sources text NOT NULL
);
CREATE TABLE "event-management".tenant_usage_coverage_receipts (
 tenant_id character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 generation character varying(128) NOT NULL,
 source character varying(128) NOT NULL,
 receipt character varying(256) NOT NULL COLLATE pg_catalog."C",
 hour timestamp with time zone NOT NULL,
 outcome character varying(16),
 device_token character varying(128)
);
CREATE TABLE "event-management".tenant_usage_daily (
 tenant_id character varying(128) NOT NULL,
 day date NOT NULL,
 events_ingested bigint DEFAULT 0 NOT NULL,
 devices_active integer DEFAULT 0 NOT NULL,
 devices_peak integer DEFAULT 0 NOT NULL,
 device_hours bigint DEFAULT 0 NOT NULL,
 rolled_up_at timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".tenant_usage_devices (
 tenant_id character varying(128) NOT NULL,
 day date NOT NULL,
 device_token character varying(128) NOT NULL
);
CREATE TABLE "event-management".tenant_usage_dimensions (
 tenant_id character varying(128) NOT NULL,
 day date NOT NULL,
 kind text NOT NULL,
 epoch timestamp with time zone NOT NULL,
 count bigint NOT NULL,
 CONSTRAINT tenant_usage_dimensions_count_check CHECK ((count >= 0)),
 CONSTRAINT tenant_usage_dimensions_kind_check CHECK ((kind = ANY (ARRAY['registered_devices'::text, 'commands_accepted'::text])))
);
CREATE TABLE "event-management".tenant_usage_hourly (
 tenant_id character varying(128) NOT NULL,
 hour timestamp with time zone NOT NULL,
 events bigint DEFAULT 0 NOT NULL,
 devices integer DEFAULT 0 NOT NULL
);
CREATE TABLE "event-management".tenant_usage_ledger (
 day date NOT NULL,
 hours integer DEFAULT 0 NOT NULL,
 updated_at timestamp with time zone NOT NULL
);
CREATE TABLE "event-management".tenant_usage_state (
 name character varying(64) NOT NULL,
 next_hour timestamp with time zone NOT NULL,
 scan_floor timestamp with time zone,
 updated_at timestamp with time zone NOT NULL
);
CREATE UNIQUE INDEX idx_events_tenant_device_alt_id ON "event-management".events USING btree (tenant_id, device_token, alt_id, occurred_time) WHERE (alt_id IS NOT NULL);
CREATE UNIQUE INDEX uix_calculated_backfills_tenant_active ON "event-management".calculated_backfills USING btree (tenant_id) WHERE (status = ANY (ARRAY['QUEUED'::text, 'RUNNING'::text]));
CREATE UNIQUE INDEX uix_calculated_backfills_tenant_token ON "event-management".calculated_backfills USING btree (tenant_id, token);
CREATE UNIQUE INDEX uix_parquet_parts_frozen ON "event-management".parquet_parts USING btree (tenant_id, run_id) WHERE (state = 'FROZEN'::text);
CREATE UNIQUE INDEX uix_parquet_runs_active ON "event-management".parquet_runs USING btree (tenant_id) WHERE (state <> 'PUBLISHED'::text);
CREATE UNIQUE INDEX uix_parquet_runs_cycle ON "event-management".parquet_runs USING btree (tenant_id, export_id, cycle, part);
CREATE UNIQUE INDEX uix_secrets_tenant_scope_name ON "event-management".secrets USING btree (tenant_id, scope, name) WHERE (deleted_at IS NULL);
CREATE UNIQUE INDEX uq_alert_events_idem ON "event-management".alert_events USING btree (tenant_id, occurred_time, payload_id);
CREATE UNIQUE INDEX uq_event_anchors_idem ON "event-management".event_anchors USING btree (tenant_id, occurred_time, event_id, anchor_type, anchor_token);
CREATE UNIQUE INDEX uq_failed_event_records_seq ON "event-management".failed_event_records USING btree (tenant_id, record_seq, occurred_time);
CREATE UNIQUE INDEX uq_location_events_idem ON "event-management".location_events USING btree (tenant_id, occurred_time, payload_id);
CREATE UNIQUE INDEX uq_measurement_events_idem ON "event-management".measurement_events USING btree (tenant_id, occurred_time, payload_id);
CREATE UNIQUE INDEX uq_state_change_events_idem ON "event-management".state_change_events USING btree (tenant_id, device_token, occurred_time, state, session_id);
CREATE VIEW "event-management".measurement_rollups AS
 SELECT _materialized_hypertable_N.tenant_id,
 _materialized_hypertable_N.device_token,
 _materialized_hypertable_N.event_type,
 _materialized_hypertable_N.name,
 _materialized_hypertable_N.bucket,
 _materialized_hypertable_N.sum_value,
 _materialized_hypertable_N.min_value,
 _materialized_hypertable_N.max_value,
 _materialized_hypertable_N.count_value
 FROM _timescaledb_internal._materialized_hypertable_N
 WHERE (_materialized_hypertable_N.bucket < COALESCE(_timescaledb_functions.to_timestamp(_timescaledb_functions.cagg_watermark(N)), '-infinity'::timestamp with time zone))
UNION ALL
 SELECT measurement_events.tenant_id,
 measurement_events.device_token,
 measurement_events.event_type,
 measurement_events.name,
 public.time_bucket('00:01:00'::interval, measurement_events.occurred_time) AS bucket,
 sum(measurement_events.value) AS sum_value,
 min(measurement_events.value) AS min_value,
 max(measurement_events.value) AS max_value,
 count(measurement_events.value) AS count_value
 FROM "event-management".measurement_events
 WHERE (measurement_events.occurred_time >= COALESCE(_timescaledb_functions.to_timestamp(_timescaledb_functions.cagg_watermark(N)), '-infinity'::timestamp with time zone))
 GROUP BY measurement_events.tenant_id, measurement_events.device_token, measurement_events.event_type, measurement_events.name, (public.time_bucket('00:01:00'::interval, measurement_events.occurred_time));
CREATE VIEW "event-management".measurement_rollups_1h AS
 SELECT _materialized_hypertable_N.tenant_id,
 _materialized_hypertable_N.device_token,
 _materialized_hypertable_N.event_type,
 _materialized_hypertable_N.name,
 _materialized_hypertable_N.bucket,
 _materialized_hypertable_N.sum_value,
 _materialized_hypertable_N.min_value,
 _materialized_hypertable_N.max_value,
 _materialized_hypertable_N.count_value
 FROM _timescaledb_internal._materialized_hypertable_N
 WHERE (_materialized_hypertable_N.bucket < COALESCE(_timescaledb_functions.to_timestamp(_timescaledb_functions.cagg_watermark(N)), '-infinity'::timestamp with time zone))
UNION ALL
 SELECT measurement_rollups.tenant_id,
 measurement_rollups.device_token,
 measurement_rollups.event_type,
 measurement_rollups.name,
 public.time_bucket('01:00:00'::interval, measurement_rollups.bucket) AS bucket,
 sum(measurement_rollups.sum_value) AS sum_value,
 min(measurement_rollups.min_value) AS min_value,
 max(measurement_rollups.max_value) AS max_value,
 (sum(measurement_rollups.count_value))::bigint AS count_value
 FROM "event-management".measurement_rollups
 WHERE (measurement_rollups.bucket >= COALESCE(_timescaledb_functions.to_timestamp(_timescaledb_functions.cagg_watermark(N)), '-infinity'::timestamp with time zone))
 GROUP BY measurement_rollups.tenant_id, measurement_rollups.device_token, measurement_rollups.event_type, measurement_rollups.name, (public.time_bucket('01:00:00'::interval, measurement_rollups.bucket));
CREATE VIEW analytics.alert_events WITH (security_barrier='true') AS
 SELECT tenant_id,
 event_id,
 payload_id,
 device_token,
 event_type,
 occurred_time,
 type,
 level,
 message,
 source
 FROM "event-management".alert_events
 WHERE ((tenant_id)::text = analytics.reader_tenant());
CREATE VIEW analytics.event_anchors WITH (security_barrier='true') AS
 SELECT tenant_id,
 event_id,
 device_token,
 event_type,
 occurred_time,
 anchor_type,
 anchor_token
 FROM "event-management".event_anchors
 WHERE ((tenant_id)::text = analytics.reader_tenant());
CREATE VIEW analytics.events WITH (security_barrier='true') AS
 SELECT tenant_id,
 event_id,
 device_token,
 event_type,
 occurred_time,
 source,
 alt_id,
 processed_time
 FROM "event-management".events
 WHERE ((tenant_id)::text = analytics.reader_tenant());
CREATE VIEW analytics.location_events WITH (security_barrier='true') AS
 SELECT tenant_id,
 event_id,
 payload_id,
 device_token,
 event_type,
 occurred_time,
 latitude,
 longitude,
 elevation,
 accuracy,
 speed,
 heading
 FROM "event-management".location_events
 WHERE ((tenant_id)::text = analytics.reader_tenant());
CREATE VIEW analytics.measurement_events WITH (security_barrier='true') AS
 SELECT tenant_id,
 event_id,
 payload_id,
 device_token,
 event_type,
 occurred_time,
 name,
 value,
 classifier,
 unit,
 data_type
 FROM "event-management".measurement_events
 WHERE ((tenant_id)::text = analytics.reader_tenant());
CREATE VIEW analytics.measurement_rollups WITH (security_barrier='true') AS
 SELECT tenant_id,
 device_token,
 event_type,
 name,
 bucket,
 sum_value,
 min_value,
 max_value,
 count_value
 FROM "event-management".measurement_rollups
 WHERE ((tenant_id)::text = analytics.reader_tenant());
CREATE VIEW analytics.state_change_events WITH (security_barrier='true') AS
 SELECT tenant_id,
 event_id,
 device_token,
 event_type,
 occurred_time,
 state,
 reason,
 session_id
 FROM "event-management".state_change_events
 WHERE ((tenant_id)::text = analytics.reader_tenant());
TIMESCALE CONTINUOUS AGGREGATE measurement_rollups MATERIALIZED_ONLY f MATERIALIZATION _materialized_hypertable_N;
TIMESCALE CONTINUOUS AGGREGATE measurement_rollups_1h MATERIALIZED_ONLY f MATERIALIZATION _materialized_hypertable_N;
TIMESCALE HYPERTABLE alert_events DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE HYPERTABLE event_anchors DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE HYPERTABLE events DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE HYPERTABLE failed_event_records DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE HYPERTABLE location_events DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE HYPERTABLE measurement_events DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE HYPERTABLE state_change_events DIMENSION occurred_time INTERVAL 7 days COMPRESSION f;
TIMESCALE POLICY policy_refresh_continuous_aggregate ON measurement_rollups SCHEDULE 00:01:00 CONFIG {"end_offset": "00:01:00", "start_offset": "30 days", "mat_hypertable_id": N};
TIMESCALE POLICY policy_refresh_continuous_aggregate ON measurement_rollups_1h SCHEDULE 00:01:00 CONFIG {"end_offset": "01:00:00", "start_offset": "30 days", "mat_hypertable_id": N};
