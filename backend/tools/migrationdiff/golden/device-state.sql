ALTER SEQUENCE "device-state".audit_events_id_seq OWNED BY "device-state".audit_events.id;
ALTER SEQUENCE "device-state".device_states_id_seq OWNED BY "device-state".device_states.id;
ALTER SEQUENCE "device-state".dropped_measurements_id_seq OWNED BY "device-state".dropped_measurements.id;
ALTER SEQUENCE "device-state".latest_locations_id_seq OWNED BY "device-state".latest_locations.id;
ALTER SEQUENCE "device-state".latest_measurements_id_seq OWNED BY "device-state".latest_measurements.id;
ALTER TABLE ONLY "device-state".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "device-state".audit_events ALTER COLUMN id SET DEFAULT nextval('"device-state".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "device-state".device_state_migrations
 ADD CONSTRAINT device_state_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "device-state".device_states
 ADD CONSTRAINT device_states_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "device-state".device_states ALTER COLUMN id SET DEFAULT nextval('"device-state".device_states_id_seq'::regclass);
ALTER TABLE ONLY "device-state".dropped_measurements
 ADD CONSTRAINT dropped_measurements_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "device-state".dropped_measurements ALTER COLUMN id SET DEFAULT nextval('"device-state".dropped_measurements_id_seq'::regclass);
ALTER TABLE ONLY "device-state".latest_locations
 ADD CONSTRAINT latest_locations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "device-state".latest_locations ALTER COLUMN id SET DEFAULT nextval('"device-state".latest_locations_id_seq'::regclass);
ALTER TABLE ONLY "device-state".latest_measurements
 ADD CONSTRAINT latest_measurements_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "device-state".latest_measurements ALTER COLUMN id SET DEFAULT nextval('"device-state".latest_measurements_id_seq'::regclass);
ALTER TABLE ONLY "device-state".projection_affinity_bootstrap
 ADD CONSTRAINT projection_affinity_bootstrap_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY "device-state".projection_affinity_bucket_checkpoints
 ADD CONSTRAINT projection_affinity_bucket_checkpoints_pkey PRIMARY KEY (routing_version, bucket);
ALTER TABLE ONLY "device-state".projection_affinity_bucket_leases
 ADD CONSTRAINT projection_affinity_bucket_leases_pkey PRIMARY KEY (routing_version, bucket);
ALTER TABLE ONLY "device-state".projection_affinity_relay_leases
 ADD CONSTRAINT projection_affinity_relay_leases_pkey PRIMARY KEY (source_stream);
ALTER TABLE ONLY "device-state".projection_affinity_relay_progress
 ADD CONSTRAINT projection_affinity_relay_progress_pkey PRIMARY KEY (source_stream);
ALTER TABLE ONLY "device-state".projection_affinity_source_dedup
 ADD CONSTRAINT projection_affinity_source_dedup_pkey PRIMARY KEY (source_stream, source_seq, member_index);
ALTER TABLE ONLY "device-state".projection_affinity_source_dispositions
 ADD CONSTRAINT projection_affinity_source_dispositions_pkey PRIMARY KEY (source_stream, source_seq, member_index);
ALTER TABLE ONLY "device-state".projection_affinity_worker_leases
 ADD CONSTRAINT projection_affinity_worker_leases_pkey PRIMARY KEY (worker_id);
ALTER TABLE ONLY "device-state".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
CREATE CONSTRAINT TRIGGER restore_pending_ownership AFTER UPDATE OF deleted_at ON "device-state".device_states DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (((old.deleted_at = to_timestamp((0)::double precision)) AND (new.deleted_at IS NULL))) EXECUTE FUNCTION "device-state".inherit_pending_ownership();
CREATE FUNCTION "device-state".inherit_pending_ownership() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF TG_OP = 'UPDATE' THEN
 UPDATE "device-state".device_states SET deleted_at = OLD.deleted_at
 WHERE tenant_id = NEW.tenant_id AND id = NEW.id AND deleted_at IS NULL
 AND last_activity_time IS NULL AND presence_time IS NULL;
 RETURN NULL;
 END IF;
 IF EXISTS (SELECT FROM "device-state".device_states
 WHERE tenant_id = NEW.tenant_id AND device_token = NEW.device_token AND deleted_at IS NULL) THEN
 RETURN NEW;
 END IF;
 PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device_token));
 IF NEW.deleted_at IS NULL THEN
 UPDATE "device-state".device_states SET deleted_at = NULL
 WHERE tenant_id = NEW.tenant_id AND device_token = NEW.device_token AND deleted_at = 'epoch';
 IF FOUND THEN
 RETURN NULL;
 END IF;
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "device-state".sync_inactivity_alarm_time() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
 IF NEW.inactivity_alarm_time IS NULL THEN
 NEW.inactivity_alarm_time := NEW.inactivity_alarm_time_v2;
 ELSIF NEW.inactivity_alarm_time_v2 IS NULL THEN
 NEW.inactivity_alarm_time_v2 := NEW.inactivity_alarm_time;
 ELSIF NEW.inactivity_alarm_time IS DISTINCT FROM NEW.inactivity_alarm_time_v2 THEN
 RAISE EXCEPTION 'conflicting inactivity_alarm_time columns';
 END IF;
 ELSIF NEW.inactivity_alarm_time IS DISTINCT FROM OLD.inactivity_alarm_time THEN
 IF NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2
 AND NEW.inactivity_alarm_time_v2 IS DISTINCT FROM NEW.inactivity_alarm_time THEN
 RAISE EXCEPTION 'conflicting inactivity_alarm_time columns';
 END IF;
 NEW.inactivity_alarm_time_v2 := NEW.inactivity_alarm_time;
 ELSIF NEW.inactivity_alarm_time_v2 IS DISTINCT FROM OLD.inactivity_alarm_time_v2 THEN
 NEW.inactivity_alarm_time := NEW.inactivity_alarm_time_v2;
 END IF;
 RETURN NEW;
END;
$$;
CREATE INDEX "idx_device-state_device_states_deleted_at" ON "device-state".device_states USING btree (deleted_at);
CREATE INDEX "idx_device-state_latest_locations_deleted_at" ON "device-state".latest_locations USING btree (deleted_at);
CREATE INDEX "idx_device-state_latest_locations_tenant_id" ON "device-state".latest_locations USING btree (tenant_id);
CREATE INDEX "idx_device-state_latest_measurements_deleted_at" ON "device-state".latest_measurements USING btree (deleted_at);
CREATE INDEX "idx_device-state_latest_measurements_tenant_id" ON "device-state".latest_measurements USING btree (tenant_id);
CREATE INDEX idx_audit_tenant_time ON "device-state".audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX idx_projection_affinity_source_dedup_tenant ON "device-state".projection_affinity_source_dedup USING btree (tenant_id);
CREATE INDEX idx_projection_affinity_source_dispositions_tenant ON "device-state".projection_affinity_source_dispositions USING btree (tenant_id);
CREATE SCHEMA "device-state";
CREATE SEQUENCE "device-state".audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "device-state".device_states_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "device-state".dropped_measurements_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "device-state".latest_locations_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE "device-state".latest_measurements_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE "device-state".audit_events (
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
CREATE TABLE "device-state".device_state_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "device-state".device_states (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 active boolean DEFAULT false NOT NULL,
 last_connect_time timestamp with time zone,
 last_disconnect_time timestamp with time zone,
 last_activity_time timestamp with time zone,
 inactivity_alarm_time timestamp with time zone,
 inactivity_timeout bigint DEFAULT 600 NOT NULL,
 presence_source character varying(16) DEFAULT 'INFERRED'::character varying NOT NULL,
 session_id bigint DEFAULT 0 NOT NULL,
 presence_time timestamp with time zone,
 external_id text,
 source text,
 scope_anchors text[],
 scope_anchors_at timestamp with time zone,
 incarnation bigint,
 inactivity_alarm_time_v2 timestamp with time zone
)
WITH (fillfactor='75', autovacuum_vacuum_scale_factor='0', autovacuum_vacuum_threshold='10000', autovacuum_vacuum_cost_limit='2000', autovacuum_analyze_scale_factor='0.02', autovacuum_analyze_threshold='10000');
CREATE TABLE "device-state".dropped_measurements (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 name character varying(128) NOT NULL,
 reason character varying(32) NOT NULL,
 last_value character varying(64) NOT NULL,
 count bigint DEFAULT 0 NOT NULL,
 first_time timestamp with time zone NOT NULL,
 last_time timestamp with time zone NOT NULL
);
CREATE TABLE "device-state".latest_locations (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 latitude numeric(10,8),
 longitude numeric(11,8),
 elevation numeric(12,4),
 accuracy numeric(12,4),
 speed numeric(12,4),
 heading numeric(7,4),
 occurred_time timestamp with time zone NOT NULL
)
WITH (fillfactor='75', autovacuum_vacuum_scale_factor='0', autovacuum_vacuum_threshold='10000', autovacuum_vacuum_cost_limit='2000', autovacuum_analyze_scale_factor='0.02', autovacuum_analyze_threshold='10000');
CREATE TABLE "device-state".latest_measurement_texts (
 tenant_id character varying(128) NOT NULL,
 device_token text NOT NULL,
 name text NOT NULL,
 text_digest bytea NOT NULL,
 text_value text NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone
)
WITH (fillfactor='75', autovacuum_vacuum_scale_factor='0', autovacuum_vacuum_threshold='10000', autovacuum_vacuum_cost_limit='2000', autovacuum_analyze_scale_factor='0.02', autovacuum_analyze_threshold='10000', toast_tuple_target='8160', toast.autovacuum_vacuum_scale_factor='0', toast.autovacuum_vacuum_threshold='1000', toast.autovacuum_vacuum_cost_limit='2000');
CREATE TABLE "device-state".latest_measurements (
 id bigint NOT NULL,
 created_at timestamp with time zone,
 updated_at timestamp with time zone,
 deleted_at timestamp with time zone,
 tenant_id character varying(128) NOT NULL,
 device_token character varying(128) NOT NULL,
 name character varying(128) NOT NULL,
 value numeric(20,8),
 classifier bigint,
 occurred_time timestamp with time zone NOT NULL,
 unit text,
 data_type character varying(32),
 text_value text,
 text_digest bytea
)
WITH (fillfactor='75', autovacuum_vacuum_scale_factor='0', autovacuum_vacuum_threshold='10000', autovacuum_vacuum_cost_limit='2000', autovacuum_analyze_scale_factor='0.02', autovacuum_analyze_threshold='10000', toast.autovacuum_vacuum_scale_factor='0', toast.autovacuum_vacuum_threshold='1000', toast.autovacuum_vacuum_cost_limit='2000');
CREATE TABLE "device-state".projection_affinity_bootstrap (
 singleton boolean DEFAULT true NOT NULL,
 instance_id text NOT NULL,
 protocol_version integer NOT NULL,
 routing_version integer NOT NULL,
 bucket_count integer NOT NULL,
 topology jsonb NOT NULL,
 source_positions jsonb NOT NULL,
 created_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_bootstrap_bucket_count_check CHECK ((bucket_count > 0)),
 CONSTRAINT projection_affinity_bootstrap_singleton_check CHECK (singleton)
);
CREATE TABLE "device-state".projection_affinity_bucket_checkpoints (
 routing_version integer NOT NULL,
 bucket integer NOT NULL,
 stream_seq bigint NOT NULL,
 updated_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_bucket_checkpoints_bucket_check CHECK ((bucket >= 0)),
 CONSTRAINT projection_affinity_bucket_checkpoints_stream_seq_check CHECK ((stream_seq >= 0))
);
CREATE TABLE "device-state".projection_affinity_bucket_leases (
 routing_version integer NOT NULL,
 bucket integer NOT NULL,
 owner_id text,
 generation bigint NOT NULL,
 expires_at timestamp with time zone,
 updated_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_bucket_leases_bucket_check CHECK ((bucket >= 0)),
 CONSTRAINT projection_affinity_bucket_leases_check CHECK (((owner_id IS NULL) = (expires_at IS NULL))),
 CONSTRAINT projection_affinity_bucket_leases_generation_check CHECK ((generation > 0))
);
CREATE TABLE "device-state".projection_affinity_relay_leases (
 source_stream text NOT NULL,
 owner_id text,
 generation bigint NOT NULL,
 expires_at timestamp with time zone,
 updated_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_relay_leases_check CHECK (((owner_id IS NULL) = (expires_at IS NULL))),
 CONSTRAINT projection_affinity_relay_leases_generation_check CHECK ((generation > 0))
);
CREATE TABLE "device-state".projection_affinity_relay_progress (
 source_stream text NOT NULL,
 window_first_seq bigint NOT NULL,
 window_last_seq bigint NOT NULL,
 committed_seq bigint NOT NULL,
 updated_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_relay_progress_check CHECK ((window_last_seq >= window_first_seq)),
 CONSTRAINT projection_affinity_relay_progress_committed_seq_check CHECK ((committed_seq >= 0)),
 CONSTRAINT projection_affinity_relay_progress_window_first_seq_check CHECK ((window_first_seq > 0))
);
CREATE TABLE "device-state".projection_affinity_source_dedup (
 source_stream text NOT NULL,
 source_seq bigint NOT NULL,
 member_index integer NOT NULL,
 tenant_id character varying(128) NOT NULL,
 routing_version integer NOT NULL,
 bucket integer NOT NULL,
 applied_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_source_dedup_bucket_check CHECK ((bucket >= 0)),
 CONSTRAINT projection_affinity_source_dedup_member_index_check CHECK ((member_index >= 0)),
 CONSTRAINT projection_affinity_source_dedup_source_seq_check CHECK ((source_seq > 0))
);
CREATE TABLE "device-state".projection_affinity_source_dispositions (
 source_stream text NOT NULL,
 source_seq bigint NOT NULL,
 member_index integer NOT NULL,
 tenant_id character varying(128) NOT NULL,
 disposition text NOT NULL,
 detail text,
 recorded_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_source_dispositions_member_index_check CHECK ((member_index >= 0)),
 CONSTRAINT projection_affinity_source_dispositions_source_seq_check CHECK ((source_seq > 0))
);
CREATE TABLE "device-state".projection_affinity_worker_leases (
 worker_id text NOT NULL,
 capacity integer NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone DEFAULT now() NOT NULL,
 CONSTRAINT projection_affinity_worker_leases_capacity_check CHECK ((capacity >= 0))
);
CREATE TABLE "device-state".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TRIGGER inherit_pending_ownership BEFORE INSERT ON "device-state".device_states FOR EACH ROW EXECUTE FUNCTION "device-state".inherit_pending_ownership();
CREATE TRIGGER sync_inactivity_alarm_time BEFORE UPDATE OF inactivity_alarm_time, inactivity_alarm_time_v2 ON "device-state".device_states FOR EACH ROW WHEN (((new.inactivity_alarm_time IS DISTINCT FROM old.inactivity_alarm_time) OR (new.inactivity_alarm_time_v2 IS DISTINCT FROM old.inactivity_alarm_time_v2))) EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time();
CREATE TRIGGER sync_inactivity_alarm_time_insert BEFORE INSERT ON "device-state".device_states FOR EACH ROW WHEN ((new.inactivity_alarm_time IS DISTINCT FROM new.inactivity_alarm_time_v2)) EXECUTE FUNCTION "device-state".sync_inactivity_alarm_time();
CREATE UNIQUE INDEX idx_device_state_tenant_token ON "device-state".device_states USING btree (tenant_id, device_token);
CREATE UNIQUE INDEX idx_dropped_measurement_tenant_device_name_reason ON "device-state".dropped_measurements USING btree (tenant_id, device_token, name, reason);
CREATE UNIQUE INDEX idx_latest_location_tenant_device ON "device-state".latest_locations USING btree (tenant_id, device_token);
CREATE UNIQUE INDEX idx_latest_measurement_tenant_device_name ON "device-state".latest_measurements USING btree (tenant_id, device_token, name);
CREATE UNIQUE INDEX idx_latest_measurement_text_tenant_device_name ON "device-state".latest_measurement_texts USING btree (tenant_id, device_token, name);
