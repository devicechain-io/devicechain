ALTER SEQUENCE fleet.audit_events_id_seq OWNED BY fleet.audit_events.id;
ALTER SEQUENCE fleet.cloud_identities_id_seq OWNED BY fleet.cloud_identities.id;
ALTER SEQUENCE fleet.cloud_operations_id_seq OWNED BY fleet.cloud_operations.id;
ALTER SEQUENCE fleet.import_records_id_seq OWNED BY fleet.import_records.id;
ALTER SEQUENCE fleet.runs_id_seq OWNED BY fleet.runs.id;
ALTER SEQUENCE fleet.writer_slot_transitions_id_seq OWNED BY fleet.writer_slot_transitions.id;
ALTER TABLE ONLY fleet.audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.audit_events ALTER COLUMN id SET DEFAULT nextval('fleet.audit_events_id_seq'::regclass);
ALTER TABLE ONLY fleet.cloud_identities
 ADD CONSTRAINT cloud_identities_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.cloud_identities ALTER COLUMN id SET DEFAULT nextval('fleet.cloud_identities_id_seq'::regclass);
ALTER TABLE ONLY fleet.cloud_operations
 ADD CONSTRAINT cloud_operations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.cloud_operations
 ADD CONSTRAINT fk_cloud_operations_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.cloud_operations
 ADD CONSTRAINT fk_cloud_operations_run_id FOREIGN KEY (run_id) REFERENCES fleet.runs(id);
ALTER TABLE ONLY fleet.cloud_operations ALTER COLUMN id SET DEFAULT nextval('fleet.cloud_operations_id_seq'::regclass);
ALTER TABLE ONLY fleet.cluster_observations
 ADD CONSTRAINT cluster_observations_pkey PRIMARY KEY (cluster_uid);
ALTER TABLE ONLY fleet.cluster_observations
 ADD CONSTRAINT fk_cluster_observations_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.fleet_migrations
 ADD CONSTRAINT fleet_migrations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.import_records
 ADD CONSTRAINT fk_import_records_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.import_records
 ADD CONSTRAINT fk_import_records_run_id FOREIGN KEY (run_id) REFERENCES fleet.runs(id);
ALTER TABLE ONLY fleet.import_records
 ADD CONSTRAINT import_records_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.import_records ALTER COLUMN id SET DEFAULT nextval('fleet.import_records_id_seq'::regclass);
ALTER TABLE ONLY fleet.manager_lease
 ADD CONSTRAINT manager_lease_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.provider_cluster_launch_events
 ADD CONSTRAINT fk_launch_event FOREIGN KEY (launch_id) REFERENCES fleet.provider_cluster_launches(id);
ALTER TABLE ONLY fleet.provider_cluster_launch_events
 ADD CONSTRAINT provider_cluster_launch_events_pkey PRIMARY KEY (launch_id, seq);
ALTER TABLE ONLY fleet.provider_cluster_launches
 ADD CONSTRAINT fk_launch_observation FOREIGN KEY (operation_id) REFERENCES fleet.cloud_operations(id);
ALTER TABLE ONLY fleet.provider_cluster_launches
 ADD CONSTRAINT fk_launch_project FOREIGN KEY (project_id) REFERENCES fleet.provider_projects(id);
ALTER TABLE ONLY fleet.provider_cluster_launches
 ADD CONSTRAINT fk_launch_target FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.provider_cluster_launches
 ADD CONSTRAINT provider_cluster_launches_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.provider_clusters
 ADD CONSTRAINT provider_clusters_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.provider_clusters
 ADD CONSTRAINT provider_clusters_project_id_fkey FOREIGN KEY (project_id) REFERENCES fleet.provider_projects(id);
ALTER TABLE ONLY fleet.provider_clusters
 ADD CONSTRAINT provider_clusters_project_id_id_key UNIQUE (project_id, id);
ALTER TABLE ONLY fleet.provider_instance_operation_approvals
 ADD CONSTRAINT fk_provider_instance_operation_approvals_operation FOREIGN KEY (operation_id) REFERENCES fleet.provider_instance_operations(id);
ALTER TABLE ONLY fleet.provider_instance_operation_approvals
 ADD CONSTRAINT provider_instance_operation_approvals_pkey PRIMARY KEY (operation_id, terms_digest, approver_issuer, approver_subject, approver_incarnation, approver_sid);
ALTER TABLE ONLY fleet.provider_instance_operation_deliveries
 ADD CONSTRAINT fk_provider_instance_operation_deliveries_dispatch FOREIGN KEY (operation_id) REFERENCES fleet.provider_instance_operation_dispatches(operation_id);
ALTER TABLE ONLY fleet.provider_instance_operation_deliveries
 ADD CONSTRAINT provider_instance_operation_deliveries_pkey PRIMARY KEY (operation_id);
ALTER TABLE ONLY fleet.provider_instance_operation_dispatches
 ADD CONSTRAINT fk_provider_instance_operation_dispatches_operation FOREIGN KEY (operation_id) REFERENCES fleet.provider_instance_operations(id);
ALTER TABLE ONLY fleet.provider_instance_operation_dispatches
 ADD CONSTRAINT provider_instance_operation_dispatches_pkey PRIMARY KEY (operation_id);
ALTER TABLE ONLY fleet.provider_instance_operation_events
 ADD CONSTRAINT fk_provider_instance_operation_events_operation FOREIGN KEY (instance_id, operation_id) REFERENCES fleet.provider_instance_operations(instance_id, id);
ALTER TABLE ONLY fleet.provider_instance_operation_events
 ADD CONSTRAINT provider_instance_operation_events_pkey PRIMARY KEY (instance_id, seq);
ALTER TABLE ONLY fleet.provider_instance_operations
 ADD CONSTRAINT fk_provider_instance_operations_instance FOREIGN KEY (project_id, cluster_id, instance_id) REFERENCES fleet.provider_instances(project_id, cluster_id, id);
ALTER TABLE ONLY fleet.provider_instance_operations
 ADD CONSTRAINT provider_instance_operations_instance_id_id_key UNIQUE (instance_id, id);
ALTER TABLE ONLY fleet.provider_instance_operations
 ADD CONSTRAINT provider_instance_operations_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.provider_instances
 ADD CONSTRAINT provider_instances_cluster_id_enrollment_uid_instance_uid_key UNIQUE (cluster_id, enrollment_uid, instance_uid);
ALTER TABLE ONLY fleet.provider_instances
 ADD CONSTRAINT provider_instances_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.provider_instances
 ADD CONSTRAINT provider_instances_project_cluster_id_key UNIQUE (project_id, cluster_id, id);
ALTER TABLE ONLY fleet.provider_instances
 ADD CONSTRAINT provider_instances_project_id_cluster_id_fkey FOREIGN KEY (project_id, cluster_id) REFERENCES fleet.provider_clusters(project_id, id);
ALTER TABLE ONLY fleet.provider_project_grants
 ADD CONSTRAINT provider_project_grants_pkey PRIMARY KEY (project_id, issuer, subject, incarnation, permission);
ALTER TABLE ONLY fleet.provider_project_grants
 ADD CONSTRAINT provider_project_grants_project_id_fkey FOREIGN KEY (project_id) REFERENCES fleet.provider_projects(id);
ALTER TABLE ONLY fleet.provider_projects
 ADD CONSTRAINT provider_projects_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
ALTER TABLE ONLY fleet.runs
 ADD CONSTRAINT fk_runs_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.runs
 ADD CONSTRAINT runs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.runs ALTER COLUMN id SET DEFAULT nextval('fleet.runs_id_seq'::regclass);
ALTER TABLE ONLY fleet.state_heads
 ADD CONSTRAINT fk_state_heads_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.state_heads
 ADD CONSTRAINT state_heads_pkey PRIMARY KEY (cluster_uid);
ALTER TABLE ONLY fleet.writer_slot_transitions
 ADD CONSTRAINT fk_writer_slot_transitions_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.writer_slot_transitions
 ADD CONSTRAINT writer_slot_transitions_pkey PRIMARY KEY (id);
ALTER TABLE ONLY fleet.writer_slot_transitions ALTER COLUMN id SET DEFAULT nextval('fleet.writer_slot_transitions_id_seq'::regclass);
ALTER TABLE ONLY fleet.writer_slots
 ADD CONSTRAINT fk_writer_slots_cluster_uid FOREIGN KEY (cluster_uid) REFERENCES fleet.cloud_identities(cluster_uid);
ALTER TABLE ONLY fleet.writer_slots
 ADD CONSTRAINT writer_slots_pkey PRIMARY KEY (cluster_uid);
CREATE CONSTRAINT TRIGGER tr_provider_instance_operations_dispatched AFTER UPDATE ON fleet.provider_instance_operations DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fleet.provider_instance_operations_dispatched();
CREATE CONSTRAINT TRIGGER tr_provider_instance_operations_journalled AFTER INSERT OR UPDATE ON fleet.provider_instance_operations DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION fleet.provider_instance_operations_journalled();
CREATE FUNCTION fleet.cloud_identities_immutable() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF NEW.cluster_uid IS DISTINCT FROM OLD.cluster_uid THEN
 RAISE EXCEPTION 'cloud_identities.cluster_uid is immutable' USING ERRCODE = 'integrity_constraint_violation';
 END IF;
 IF NEW.management_mode IS DISTINCT FROM OLD.management_mode THEN
 RAISE EXCEPTION 'cloud_identities.management_mode is immutable' USING ERRCODE = 'integrity_constraint_violation';
 END IF;
 IF NEW.data_class IS DISTINCT FROM OLD.data_class THEN
 RAISE EXCEPTION 'cloud_identities.data_class is immutable' USING ERRCODE = 'integrity_constraint_violation';
 END IF;
 IF OLD.ownership_nonce IS NOT NULL AND NEW.ownership_nonce IS DISTINCT FROM OLD.ownership_nonce THEN
 RAISE EXCEPTION 'cloud_identities.ownership_nonce is immutable once set' USING ERRCODE = 'integrity_constraint_violation';
 END IF;
 IF OLD.cloud_resource_id IS NOT NULL AND NEW.cloud_resource_id IS DISTINCT FROM OLD.cloud_resource_id THEN
 RAISE EXCEPTION 'cloud_identities.cloud_resource_id is immutable once set' USING ERRCODE = 'integrity_constraint_violation';
 END IF;
 RETURN NEW;
END
$$;
CREATE FUNCTION fleet.cloud_identity_name_once() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER
 AS $_$
 DECLARE
 taken boolean;
 BEGIN
 EXECUTE format('SELECT EXISTS (SELECT FROM %1$I.cloud_identities WHERE cluster_uid <> $1
 AND (cloud, project_id, location, cloud_name) = ($2, $3, $4, $5))
 OR EXISTS (SELECT FROM %1$I.provider_cluster_launches WHERE cluster_uid <> $1
 AND (cloud, cloud_project, location, cloud_name) = ($2, $3, $4, $5))', TG_TABLE_SCHEMA)
 INTO taken USING NEW.cluster_uid, NEW.cloud, NEW.project_id, NEW.location, NEW.cloud_name;
 IF taken THEN
 RAISE EXCEPTION 'a managed cloud name is never allocated twice'
 USING ERRCODE = 'unique_violation', CONSTRAINT = 'cloud_identities_name_once';
 END IF;
 RETURN NEW;
 END
 $_$;
CREATE FUNCTION fleet.fleet_evidence_guard() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 DECLARE
 was jsonb := to_jsonb(OLD);
 becomes jsonb := to_jsonb(NEW);
 name text;
 BEGIN
 FOREACH name IN ARRAY TG_ARGV LOOP
 IF was->name IN ('null'::jsonb, 'false'::jsonb) THEN
 CONTINUE; -- Not recorded yet.
 END IF;
 IF becomes->name IS DISTINCT FROM was->name THEN
 RAISE EXCEPTION '%.% is evidence and cannot change once recorded', TG_TABLE_NAME, name
 USING ERRCODE = 'restrict_violation';
 END IF;
 END LOOP;
 RETURN NEW;
 END
 $$;
CREATE FUNCTION fleet.provider_cluster_launch_guard() RETURNS trigger
 LANGUAGE plpgsql SECURITY DEFINER
 AS $_$
 DECLARE
 step bigint;
 matches boolean;
 mutable text[] := ARRAY['state','submission_deadline','operation_name','operation_source','operation_id','last_progress_at',
 'cancelled_issuer','cancelled_subject','cancelled_incarnation','cancelled_sid','cancel_reason'];
 BEGIN
 IF TG_TABLE_NAME = 'provider_cluster_launch_events' AND TG_OP = 'INSERT' THEN
 EXECUTE format('SELECT EXISTS (SELECT FROM %I.provider_cluster_launches
 WHERE id = $1 AND state = $2 AND last_progress_at = $3)', TG_TABLE_SCHEMA)
 INTO matches USING NEW.launch_id, NEW.state, NEW.at;
 IF matches AND NEW.seq = (CASE WHEN NEW.state = 'REQUESTED' THEN 1 WHEN NEW.state IN ('UNKNOWN','CANCELLED') THEN 2 ELSE 3 END) THEN
 RETURN NEW;
 END IF;
 END IF;
 IF TG_TABLE_NAME = 'provider_cluster_launch_events' OR TG_OP IN ('DELETE','TRUNCATE') THEN
 RAISE EXCEPTION 'launch history is immutable' USING ERRCODE = 'restrict_violation';
 END IF;
 IF TG_OP = 'INSERT' AND NEW.state = 'REQUESTED' THEN
 step := 1;
 ELSIF TG_OP = 'UPDATE' THEN
 IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
 RAISE EXCEPTION 'immutable launch request' USING ERRCODE = 'restrict_violation';
 END IF;
 IF OLD.submission_deadline IS NOT NULL AND NEW.submission_deadline IS DISTINCT FROM OLD.submission_deadline THEN
 RAISE EXCEPTION 'launch submission deadline is immutable' USING ERRCODE = 'restrict_violation';
 END IF;
 IF OLD.operation_name IS NOT NULL AND (NEW.operation_name, NEW.operation_source)
 IS DISTINCT FROM (OLD.operation_name, OLD.operation_source) THEN
 RAISE EXCEPTION 'launch operation is already bound' USING ERRCODE = 'restrict_violation';
 END IF;
 IF OLD.state = 'REQUESTED' AND NEW.state = 'CANCELLED' THEN
 step := 2;
 ELSIF OLD.state = 'REQUESTED' AND NEW.state = 'UNKNOWN' THEN
 EXECUTE format('SELECT EXISTS (SELECT FROM %I.cloud_identities WHERE cluster_uid = $1
 AND lifecycle = ''INTENT'' AND tombstoned_at IS NULL AND state_backend = ''pg''
 AND (cloud, project_id, location, cloud_name) = ($2, $3, $4, $5) FOR SHARE)', TG_TABLE_SCHEMA)
 INTO matches USING NEW.cluster_uid, NEW.cloud, NEW.cloud_project, NEW.location, NEW.cloud_name;
 IF NOT matches THEN
 RAISE EXCEPTION 'launch target has changed'
 USING ERRCODE = 'restrict_violation', CONSTRAINT = 'launch_target';
 END IF;
 step := 2;
 ELSIF OLD.state = 'UNKNOWN' AND NEW.state = 'UNKNOWN' AND OLD.operation_name IS NULL AND NEW.operation_source = 'ANSWERED' THEN
 RETURN NULL; -- The submission answered. Its outcome is still unknown.
 ELSIF OLD.state = 'UNKNOWN' AND ((NEW.state = 'UNKNOWN' AND OLD.operation_name IS NULL AND NEW.operation_source = 'ATTRIBUTED')
 OR (NEW.state IN ('SUCCEEDED','FAILED') AND OLD.operation_name IS NOT NULL)) THEN
 -- Recording a new operation needs a key share of the identity. Wait for
 -- those in flight, then hold the recorded ones and count them in a
 -- fresh statement.
 EXECUTE format('SELECT FROM %I.cloud_identities WHERE cluster_uid = $1 FOR UPDATE', TG_TABLE_SCHEMA)
 USING NEW.cluster_uid;
 EXECUTE format('SELECT FROM %I.cloud_operations WHERE cluster_uid = $1 ORDER BY id FOR SHARE', TG_TABLE_SCHEMA)
 USING NEW.cluster_uid;
 -- The one candidate must be this operation.
 EXECUTE format('SELECT coalesce(bool_and(attributable AND operation_name = $2
 AND ($3 = ''UNKNOWN'' OR (operation_id = $4 AND outcome = $3))), false)
 FROM %I.provider_cluster_launch_evidence WHERE launch_id = $1', TG_TABLE_SCHEMA)
 INTO matches USING NEW.id, NEW.operation_name, NEW.state, NEW.operation_id;
 IF matches AND NEW.state = 'UNKNOWN' THEN
 EXECUTE format('SELECT EXISTS (SELECT FROM %I.cluster_observations WHERE cluster_uid = $1
 AND observer_list_complete AND observer_listed_at > $2)', TG_TABLE_SCHEMA)
 INTO matches USING NEW.cluster_uid, NEW.submission_deadline;
 END IF;
 IF NOT matches THEN
 RAISE EXCEPTION 'missing launch observation'
 USING ERRCODE = 'restrict_violation', CONSTRAINT = 'launch_observation';
 END IF;
 IF NEW.state = 'UNKNOWN' THEN
 RETURN NULL;
 END IF;
 step := 3;
 END IF;
 END IF;
 IF step IS NULL THEN
 RAISE EXCEPTION 'illegal launch transition' USING ERRCODE = 'restrict_violation';
 END IF;
 EXECUTE format('INSERT INTO %I.provider_cluster_launch_events (launch_id, seq, state, at)
 VALUES ($1, $2, $3, $4)', TG_TABLE_SCHEMA)
 USING NEW.id, step, NEW.state, NEW.last_progress_at;
 RETURN NULL;
 END
 $_$;
CREATE FUNCTION fleet.provider_instance_operation_approvals_guard() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
 DECLARE
 op_state text;
 BEGIN
 IF TG_OP = 'INSERT' THEN
 EXECUTE format('SELECT state FROM %I.provider_instance_operations WHERE id = $1 FOR SHARE', TG_TABLE_SCHEMA)
 INTO op_state USING NEW.operation_id;
 IF op_state IS DISTINCT FROM 'REQUESTED' THEN
 RAISE EXCEPTION 'provider_instance_operation_approvals: the operation is %, not REQUESTED', op_state
 USING ERRCODE = 'restrict_violation';
 END IF;
 IF NEW.consumed_at IS NOT NULL THEN
 RAISE EXCEPTION 'provider_instance_operation_approvals: an approval is given unconsumed'
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NEW;
 END IF;
 IF TG_OP <> 'UPDATE' THEN
 RAISE EXCEPTION 'provider_instance_operation_approvals: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
 END IF;
 IF OLD.consumed_at IS NOT NULL OR NEW.consumed_at IS NULL
 OR (to_jsonb(NEW) - 'consumed_at') IS DISTINCT FROM (to_jsonb(OLD) - 'consumed_at') THEN
 RAISE EXCEPTION 'provider_instance_operation_approvals: only consumption is written, once'
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NEW;
 END
 $_$;
CREATE FUNCTION fleet.provider_instance_operation_dispatches_guard() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
 DECLARE
 op_state text;
 BEGIN
 IF TG_OP <> 'INSERT' THEN
 RAISE EXCEPTION 'provider_instance_operation_dispatches: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
 END IF;
 EXECUTE format('SELECT state FROM %I.provider_instance_operations WHERE id = $1 FOR SHARE', TG_TABLE_SCHEMA)
 INTO op_state USING NEW.operation_id;
 IF op_state IS DISTINCT FROM 'APPROVED' THEN
 RAISE EXCEPTION 'provider_instance_operation_dispatches: the operation is %, not APPROVED', op_state
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NEW;
 END
 $_$;
CREATE FUNCTION fleet.provider_instance_operation_events_guard() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
 DECLARE
 head bigint;
 op_state text;
 op_progress timestamptz;
 BEGIN
 IF TG_OP <> 'INSERT' THEN
 RAISE EXCEPTION 'provider_instance_operation_events: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
 END IF;
 EXECUTE format('SELECT coalesce(max(seq), 0) FROM %I.provider_instance_operation_events WHERE instance_id = $1',
 TG_TABLE_SCHEMA) INTO head USING NEW.instance_id;
 IF NEW.seq <> head + 1 THEN
 RAISE EXCEPTION 'provider_instance_operation_events: seq % does not follow %', NEW.seq, head
 USING ERRCODE = 'restrict_violation';
 END IF;
 EXECUTE format('SELECT state, last_progress_at FROM %I.provider_instance_operations WHERE id = $1 AND instance_id = $2',
 TG_TABLE_SCHEMA) INTO op_state, op_progress USING NEW.operation_id, NEW.instance_id;
 IF op_state IS DISTINCT FROM NEW.type OR op_progress IS DISTINCT FROM NEW.at THEN
 RAISE EXCEPTION 'provider_instance_operation_events: % at % does not match the operation (% at %)',
 NEW.type, NEW.at, op_state, op_progress USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NEW;
 END
 $_$;
CREATE FUNCTION fleet.provider_instance_operations_dispatched() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
 DECLARE
 found boolean;
 BEGIN
 IF NEW.state <> 'DISPATCHED' OR OLD.state = 'DISPATCHED' THEN
 RETURN NULL;
 END IF;
 EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.provider_instance_operation_dispatches WHERE operation_id = $1)',
 TG_TABLE_SCHEMA) INTO found USING NEW.id;
 IF NOT found THEN
 RAISE EXCEPTION 'provider_instance_operations: % was dispatched with no dispatch record', NEW.id
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NULL;
 END
 $_$;
CREATE FUNCTION fleet.provider_instance_operations_guard() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 BEGIN
 IF TG_OP = 'INSERT' THEN
 IF NEW.state <> 'REQUESTED' THEN
 RAISE EXCEPTION 'provider_instance_operations: an operation starts REQUESTED, not %', NEW.state
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NEW;
 END IF;
 IF TG_OP <> 'UPDATE' THEN
 RAISE EXCEPTION 'provider_instance_operations: % is not permitted', TG_OP USING ERRCODE = 'restrict_violation';
 END IF;
 IF NEW.id IS DISTINCT FROM OLD.id OR NEW.project_id IS DISTINCT FROM OLD.project_id
 OR NEW.cluster_id IS DISTINCT FROM OLD.cluster_id OR NEW.instance_id IS DISTINCT FROM OLD.instance_id
 OR NEW.action IS DISTINCT FROM OLD.action OR NEW.request IS DISTINCT FROM OLD.request
 OR NEW.request_digest IS DISTINCT FROM OLD.request_digest
 OR NEW.requester_issuer IS DISTINCT FROM OLD.requester_issuer
 OR NEW.requester_subject IS DISTINCT FROM OLD.requester_subject
 OR NEW.requester_incarnation IS DISTINCT FROM OLD.requester_incarnation
 OR NEW.requester_sid IS DISTINCT FROM OLD.requester_sid
 OR NEW.request_id IS DISTINCT FROM OLD.request_id OR NEW.created_at IS DISTINCT FROM OLD.created_at THEN
 RAISE EXCEPTION 'provider_instance_operations: the request is immutable' USING ERRCODE = 'restrict_violation';
 END IF;
 IF OLD.state NOT IN ('REQUESTED','APPROVED','DISPATCHED') THEN
 RAISE EXCEPTION 'provider_instance_operations: % is terminal', OLD.state USING ERRCODE = 'restrict_violation';
 END IF;
 IF (OLD.state, NEW.state) NOT IN (('REQUESTED','APPROVED'),('REQUESTED','REFUSED'),('REQUESTED','EXPIRED'),('REQUESTED','CANCELLED'),('APPROVED','DISPATCHED'),('APPROVED','EXPIRED'),('APPROVED','CANCELLED'),('DISPATCHED','SUCCEEDED'),('DISPATCHED','FAILED')) THEN
 RAISE EXCEPTION 'provider_instance_operations: % to % is illegal', OLD.state, NEW.state
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NEW;
 END
 $$;
CREATE FUNCTION fleet.provider_instance_operations_journalled() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
 DECLARE
 found boolean;
 BEGIN
 EXECUTE format('SELECT EXISTS (SELECT 1 FROM %I.provider_instance_operation_events
 WHERE operation_id = $1 AND type = $2 AND at = $3)', TG_TABLE_SCHEMA)
 INTO found USING NEW.id, NEW.state, NEW.last_progress_at;
 IF NOT found THEN
 RAISE EXCEPTION 'provider_instance_operations: % entered % with no event', NEW.id, NEW.state
 USING ERRCODE = 'restrict_violation';
 END IF;
 RETURN NULL;
 END
 $_$;
CREATE FUNCTION fleet.writer_slot_transitions_append_only() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 RAISE EXCEPTION 'writer_slot_transitions is append-only' USING ERRCODE = 'integrity_constraint_violation';
END
$$;
CREATE INDEX idx_audit_tenant_time ON fleet.audit_events USING btree (tenant_id, occurred_time DESC);
CREATE INDEX ix_cloud_identities_onboarding_id ON fleet.cloud_identities USING btree (onboarding_id);
CREATE INDEX ix_cloud_operations_unsettled ON fleet.cloud_operations USING btree (cluster_uid) WHERE (NOT ((status = 'DONE'::text) AND ((error_code IS NULL) OR COALESCE((resolution = ANY (ARRAY['RECONCILED'::text, 'QUARANTINED'::text])), false))));
CREATE INDEX ix_import_records_cluster_uid ON fleet.import_records USING btree (cluster_uid);
CREATE INDEX ix_provider_instance_operations_project_instance ON fleet.provider_instance_operations USING btree (project_id, instance_id, created_at);
CREATE INDEX ix_provider_instance_operations_state_expires ON fleet.provider_instance_operations USING btree (state, expires_at);
CREATE INDEX ix_provider_instances_project_id ON fleet.provider_instances USING btree (project_id, id);
CREATE INDEX ix_writer_slot_transitions_cluster_uid ON fleet.writer_slot_transitions USING btree (cluster_uid);
CREATE SCHEMA fleet;
CREATE SEQUENCE fleet.audit_events_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE fleet.cloud_identities_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE fleet.cloud_operations_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE fleet.import_records_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE fleet.runs_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE SEQUENCE fleet.writer_slot_transitions_id_seq
 START WITH 1
 INCREMENT BY 1
 NO MINVALUE
 NO MAXVALUE
 CACHE 1;
CREATE TABLE fleet.audit_events (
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
CREATE TABLE fleet.cloud_identities (
 id bigint NOT NULL,
 cluster_uid uuid NOT NULL,
 onboarding_id uuid NOT NULL,
 management_mode text NOT NULL,
 cloud text NOT NULL,
 project_id text NOT NULL,
 location text NOT NULL,
 cloud_name text NOT NULL,
 ownership_nonce text,
 state_backend text,
 state_ref text,
 data_class text NOT NULL,
 lifecycle text DEFAULT 'INTENT'::text NOT NULL,
 tombstoned_at timestamp with time zone,
 intent_recorded_at timestamp with time zone NOT NULL,
 first_submit_at timestamp with time zone,
 cloud_resource_id text,
 recovered_via text,
 recovered_at timestamp with time zone,
 created_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_cloud_identities_cloud_resource_id_nonempty_v1 CHECK (((cloud_resource_id IS NULL) OR (cloud_resource_id <> ''::text))),
 CONSTRAINT ck_cloud_identities_cloud_v1 CHECK ((cloud = 'gke'::text)),
 CONSTRAINT ck_cloud_identities_data_class_v1 CHECK ((data_class = ANY (ARRAY['disposable'::text, 'retained'::text]))),
 CONSTRAINT ck_cloud_identities_lifecycle_v1 CHECK ((lifecycle = ANY (ARRAY['INTENT'::text, 'ACTIVE'::text, 'TEARING_DOWN'::text, 'DESTROYED'::text]))),
 CONSTRAINT ck_cloud_identities_management_mode_v1 CHECK ((management_mode = ANY (ARRAY['managed'::text, 'observe_only'::text]))),
 CONSTRAINT ck_cloud_identities_mode_columns_v1 CHECK ((((management_mode = 'managed'::text) AND (ownership_nonce IS NOT NULL) AND (state_backend IS NOT NULL) AND (state_ref IS NOT NULL)) OR ((management_mode = 'observe_only'::text) AND (ownership_nonce IS NULL) AND (state_backend IS NULL) AND (state_ref IS NULL)))),
 CONSTRAINT ck_cloud_identities_nonce_shape_v1 CHECK (((ownership_nonce IS NULL) OR (ownership_nonce ~ '^[a-z2-7]{26}$'::text))),
 CONSTRAINT ck_cloud_identities_recovered_via_v1 CHECK (((recovered_via IS NULL) OR (recovered_via = ANY (ARRAY['apply'::text, 'import'::text])))),
 CONSTRAINT ck_cloud_identities_recovery_pair_v1 CHECK (((cloud_resource_id IS NULL) = (recovered_via IS NULL))),
 CONSTRAINT ck_cloud_identities_state_backend_v1 CHECK (((state_backend IS NULL) OR (state_backend = ANY (ARRAY['gcs'::text, 'pg'::text]))))
);
CREATE TABLE fleet.cloud_operations (
 id bigint NOT NULL,
 cluster_uid uuid NOT NULL,
 run_id bigint,
 operation_name text NOT NULL,
 operation_type text,
 target_link text,
 status text NOT NULL,
 error_code text,
 error_message text,
 resolution text,
 cloud_start_time timestamp with time zone,
 cloud_end_time timestamp with time zone,
 source text NOT NULL,
 first_seen_at timestamp with time zone NOT NULL,
 last_seen_at timestamp with time zone NOT NULL,
 observer_status text,
 observer_type text,
 observer_target text,
 observer_run_id bigint,
 conflicted boolean DEFAULT false NOT NULL,
 CONSTRAINT ck_cloud_operations_resolution_v1 CHECK (((resolution IS NULL) OR (resolution = ANY (ARRAY['RECONCILED'::text, 'QUARANTINED'::text])))),
 CONSTRAINT ck_cloud_operations_source_v1 CHECK ((source = ANY (ARRAY['RUNNER_LOG'::text, 'OBSERVER_LIST'::text]))),
 CONSTRAINT ck_cloud_operations_status_v1 CHECK ((status = ANY (ARRAY['PENDING'::text, 'RUNNING'::text, 'DONE'::text, 'ABORTING'::text, 'UNKNOWN'::text])))
);
CREATE TABLE fleet.cluster_observations (
 cluster_uid uuid NOT NULL,
 observer_listed_at timestamp with time zone,
 observer_list_complete boolean DEFAULT false NOT NULL,
 observer_error text,
 cluster_status text,
 updated_at timestamp with time zone NOT NULL
);
CREATE TABLE fleet.fleet_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE fleet.import_records (
 id bigint NOT NULL,
 cluster_uid uuid NOT NULL,
 run_id bigint NOT NULL,
 address text NOT NULL,
 cloud_id text,
 evidence jsonb,
 decision text NOT NULL,
 reason text NOT NULL,
 actor_id text NOT NULL,
 actor_issuer text NOT NULL,
 request_id uuid NOT NULL,
 decided_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_import_records_decision_v1 CHECK ((decision = ANY (ARRAY['IMPORTED'::text, 'REFUSED'::text]))),
 CONSTRAINT ck_import_records_reason_v1 CHECK ((reason = ANY (ARRAY['VERIFIED'::text, 'NAME_MISMATCH'::text, 'PROJECT_MISMATCH'::text, 'LOCATION_MISMATCH'::text, 'NONCE_MISMATCH'::text, 'CREATE_TIME_BEFORE_INTENT'::text, 'IDENTITY_MISMATCH'::text, 'POOL_PARENT_NOT_VERIFIED'::text, 'POOL_NOT_DECLARED'::text]))),
 CONSTRAINT ck_import_records_verdict_matches_reason_v1 CHECK ((((decision = 'IMPORTED'::text) AND (reason = 'VERIFIED'::text)) OR ((decision = 'REFUSED'::text) AND (reason <> 'VERIFIED'::text))))
);
CREATE TABLE fleet.manager_lease (
 id smallint NOT NULL,
 holder_id text NOT NULL,
 lease_epoch bigint DEFAULT 0 NOT NULL,
 expires_at timestamp with time zone NOT NULL,
 updated_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_manager_lease_singleton_v1 CHECK ((id = 1))
);
CREATE TABLE fleet.provider_cluster_launch_events (
 launch_id uuid NOT NULL,
 seq bigint NOT NULL,
 state text NOT NULL,
 at timestamp with time zone NOT NULL
);
CREATE TABLE fleet.provider_cluster_launches (
 id uuid NOT NULL,
 project_id text NOT NULL,
 cluster_uid uuid NOT NULL,
 cloud text NOT NULL,
 cloud_project text NOT NULL,
 location text NOT NULL,
 cloud_name text NOT NULL,
 request_id text NOT NULL,
 request text NOT NULL,
 request_digest text NOT NULL,
 requester_issuer text NOT NULL,
 requester_subject text NOT NULL,
 requester_incarnation text NOT NULL,
 requester_sid text NOT NULL,
 state text NOT NULL,
 submission_deadline timestamp with time zone,
 operation_name text,
 operation_source text,
 operation_id bigint,
 cancelled_issuer text,
 cancelled_subject text,
 cancelled_incarnation text,
 cancelled_sid text,
 cancel_reason text,
 last_progress_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_launch_cancel_v1 CHECK (((num_nonnulls(cancelled_issuer, cancelled_subject, cancelled_incarnation, cancelled_sid, cancel_reason) =
CASE state
 WHEN 'CANCELLED'::text THEN 5
 ELSE 0
END) AND (cancelled_issuer <> ''::text) AND (cancelled_subject <> ''::text) AND (cancelled_incarnation <> ''::text) AND (cancelled_sid <> ''::text) AND (cancel_reason <> ''::text))),
 CONSTRAINT ck_launch_cloud_v1 CHECK (((cloud = 'gke'::text) AND (NOT (((request)::jsonb ->> 'cloudProject'::text) IS DISTINCT FROM cloud_project)) AND (NOT (((request)::jsonb ->> 'location'::text) IS DISTINCT FROM location)) AND (NOT (((request)::jsonb ->> 'cloudName'::text) IS DISTINCT FROM cloud_name)))),
 CONSTRAINT ck_launch_operation_name_v1 CHECK ((operation_name <> ''::text)),
 CONSTRAINT ck_launch_operation_source_v1 CHECK ((((operation_name IS NULL) = (operation_source IS NULL)) AND (operation_source = ANY (ARRAY['ANSWERED'::text, 'ATTRIBUTED'::text])))),
 CONSTRAINT ck_launch_person_v1 CHECK (((requester_issuer <> ''::text) AND (requester_subject <> ''::text) AND (requester_incarnation <> ''::text) AND (requester_sid <> ''::text))),
 CONSTRAINT ck_launch_request_v1 CHECK (((request_id <> ''::text) AND (jsonb_typeof((request)::jsonb) = 'object'::text) AND (request_digest ~ '^sha256:[0-9a-f]{64}$'::text))),
 CONSTRAINT ck_launch_state_v1 CHECK ((((state = ANY (ARRAY['REQUESTED'::text, 'CANCELLED'::text])) AND (submission_deadline IS NULL) AND (operation_name IS NULL) AND (operation_id IS NULL)) OR ((state = 'UNKNOWN'::text) AND (submission_deadline IS NOT NULL) AND (operation_id IS NULL)) OR ((state = ANY (ARRAY['SUCCEEDED'::text, 'FAILED'::text])) AND (submission_deadline IS NOT NULL) AND (operation_name IS NOT NULL) AND (operation_id IS NOT NULL))))
);
CREATE TABLE fleet.provider_clusters (
 id text NOT NULL,
 project_id text NOT NULL,
 registered_enrollment_uid text NOT NULL,
 current_enrollment_uid text DEFAULT ''::text NOT NULL,
 enrollment_verified boolean DEFAULT false NOT NULL,
 connected boolean DEFAULT false NOT NULL,
 checked_at timestamp with time zone
);
CREATE TABLE fleet.provider_instance_operation_approvals (
 operation_id text NOT NULL,
 terms_digest text NOT NULL,
 approver_issuer text NOT NULL,
 approver_subject text NOT NULL,
 approver_incarnation text NOT NULL,
 approver_sid text NOT NULL,
 step_up_at timestamp with time zone,
 at timestamp with time zone NOT NULL,
 self_approved boolean DEFAULT false NOT NULL,
 confirmation text DEFAULT ''::text NOT NULL,
 consumed_at timestamp with time zone,
 CONSTRAINT ck_provider_instance_operation_approvals_approver_v1 CHECK (((approver_issuer <> ''::text) AND (approver_subject <> ''::text) AND (approver_incarnation <> ''::text) AND (approver_sid <> ''::text))),
 CONSTRAINT ck_provider_instance_operation_approvals_terms_digest_v1 CHECK ((terms_digest ~ '^sha256:[0-9a-f]{64}$'::text))
);
CREATE TABLE fleet.provider_instance_operation_deliveries (
 operation_id text NOT NULL,
 dispatch_digest text NOT NULL,
 revision bigint NOT NULL,
 attempted boolean NOT NULL,
 observed_uid text NOT NULL,
 failures bigint NOT NULL,
 retry_at timestamp with time zone,
 quarantine text NOT NULL
);
CREATE TABLE fleet.provider_instance_operation_dispatches (
 operation_id text NOT NULL,
 terms_digest text NOT NULL,
 record text NOT NULL,
 record_digest text NOT NULL,
 dispatched_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_provider_instance_operation_dispatches_record_digest_v1 CHECK ((record_digest ~ '^sha256:[0-9a-f]{64}$'::text)),
 CONSTRAINT ck_provider_instance_operation_dispatches_record_v1 CHECK ((jsonb_typeof((record)::jsonb) = 'object'::text)),
 CONSTRAINT ck_provider_instance_operation_dispatches_terms_digest_v1 CHECK ((terms_digest ~ '^sha256:[0-9a-f]{64}$'::text))
);
CREATE TABLE fleet.provider_instance_operation_events (
 instance_id text NOT NULL,
 seq bigint NOT NULL,
 operation_id text NOT NULL,
 type text NOT NULL,
 detail jsonb DEFAULT '{}'::jsonb NOT NULL,
 actor_issuer text DEFAULT ''::text NOT NULL,
 actor_subject text DEFAULT ''::text NOT NULL,
 actor_incarnation text DEFAULT ''::text NOT NULL,
 actor_sid text DEFAULT ''::text NOT NULL,
 request_id text DEFAULT ''::text NOT NULL,
 at timestamp with time zone NOT NULL,
 CONSTRAINT ck_provider_instance_operation_events_actor_v1 CHECK ((((actor_issuer <> ''::text) AND (actor_subject <> ''::text) AND (actor_incarnation <> ''::text) AND (actor_sid <> ''::text)) OR ((actor_issuer = ''::text) AND (actor_subject = ''::text) AND (actor_incarnation = ''::text) AND (actor_sid = ''::text)))),
 CONSTRAINT ck_provider_instance_operation_events_detail_v1 CHECK ((jsonb_typeof(detail) = 'object'::text)),
 CONSTRAINT ck_provider_instance_operation_events_seq_v1 CHECK ((seq >= 1)),
 CONSTRAINT ck_provider_instance_operation_events_type_v1 CHECK ((type = ANY (ARRAY['REQUESTED'::text, 'APPROVED'::text, 'DISPATCHED'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'REFUSED'::text, 'EXPIRED'::text, 'CANCELLED'::text])))
);
CREATE TABLE fleet.provider_instance_operations (
 id text NOT NULL,
 project_id text NOT NULL,
 cluster_id text NOT NULL,
 instance_id text NOT NULL,
 action text NOT NULL,
 request text NOT NULL,
 request_digest text NOT NULL,
 state text NOT NULL,
 state_reason text DEFAULT ''::text NOT NULL,
 requester_issuer text NOT NULL,
 requester_subject text NOT NULL,
 requester_incarnation text NOT NULL,
 requester_sid text NOT NULL,
 request_id text NOT NULL,
 created_at timestamp with time zone NOT NULL,
 last_progress_at timestamp with time zone NOT NULL,
 expires_at timestamp with time zone,
 CONSTRAINT ck_provider_instance_operations_action_v1 CHECK ((action = ANY (ARRAY['Bootstrap'::text, 'Upgrade'::text, 'AreaChange'::text, 'Restore'::text, 'Teardown'::text]))),
 CONSTRAINT ck_provider_instance_operations_id_v1 CHECK ((id <> ''::text)),
 CONSTRAINT ck_provider_instance_operations_request_digest_v1 CHECK ((request_digest ~ '^sha256:[0-9a-f]{64}$'::text)),
 CONSTRAINT ck_provider_instance_operations_request_id_v1 CHECK ((request_id <> ''::text)),
 CONSTRAINT ck_provider_instance_operations_request_v1 CHECK ((jsonb_typeof((request)::jsonb) = 'object'::text)),
 CONSTRAINT ck_provider_instance_operations_requester_v1 CHECK (((requester_issuer <> ''::text) AND (requester_subject <> ''::text) AND (requester_incarnation <> ''::text) AND (requester_sid <> ''::text))),
 CONSTRAINT ck_provider_instance_operations_state_v1 CHECK ((state = ANY (ARRAY['REQUESTED'::text, 'APPROVED'::text, 'DISPATCHED'::text, 'SUCCEEDED'::text, 'FAILED'::text, 'REFUSED'::text, 'EXPIRED'::text, 'CANCELLED'::text])))
);
CREATE TABLE fleet.provider_instances (
 id text NOT NULL,
 project_id text NOT NULL,
 cluster_id text NOT NULL,
 enrollment_uid text NOT NULL,
 instance_name text NOT NULL,
 instance_uid text,
 adopted boolean DEFAULT false NOT NULL,
 deleting boolean DEFAULT false NOT NULL,
 generation bigint DEFAULT 0 NOT NULL,
 observed_at timestamp with time zone,
 spec jsonb,
 status jsonb
);
CREATE TABLE fleet.provider_project_grants (
 project_id text NOT NULL,
 issuer text NOT NULL,
 subject text NOT NULL,
 incarnation text NOT NULL,
 permission text NOT NULL
);
CREATE TABLE fleet.provider_projects (
 id text NOT NULL
);
CREATE TABLE fleet.purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TABLE fleet.runs (
 id bigint NOT NULL,
 run_uid uuid NOT NULL,
 cluster_uid uuid NOT NULL,
 epoch bigint NOT NULL,
 request_id uuid NOT NULL,
 actor_id text NOT NULL,
 actor_issuer text NOT NULL,
 kind text NOT NULL,
 phase text NOT NULL,
 job_namespace text,
 job_uid text,
 pod_uid text,
 node_name text,
 credential_mode text NOT NULL,
 cloud_identity_role text NOT NULL,
 cloud_principal text NOT NULL,
 ksa_token_ttl_s bigint NOT NULL,
 sts_token_ttl_s bigint NOT NULL,
 access_token_ttl_s bigint NOT NULL,
 state_role_name text,
 runner_image_digest text,
 tofu_version text,
 provider_lock_hash text,
 module_digest text,
 manager_lease_epoch bigint NOT NULL,
 started_at timestamp with time zone,
 last_observed_at timestamp with time zone,
 ended_at timestamp with time zone,
 CONSTRAINT ck_runs_cloud_identity_role_v1 CHECK ((cloud_identity_role = ANY (ARRAY['apply'::text, 'destroy'::text]))),
 CONSTRAINT ck_runs_credential_mode_v1 CHECK ((credential_mode = ANY (ARRAY['kind_jwks'::text, 'gke_wi'::text]))),
 CONSTRAINT ck_runs_kind_v1 CHECK ((kind = ANY (ARRAY['CREATE'::text, 'CHANGE'::text, 'UPGRADE'::text, 'DRIFT_CHECK'::text, 'DESTROY'::text, 'RECOVER'::text]))),
 CONSTRAINT ck_runs_phase_v1 CHECK ((phase = ANY (ARRAY['INTENT'::text, 'JOB_CREATING'::text, 'RUNNING'::text, 'EXITED_OK'::text, 'EXITED_FAILED'::text, 'UNCERTAIN'::text, 'EXCLUDED'::text, 'RECONCILED'::text]))),
 CONSTRAINT ck_runs_token_ttls_positive_v1 CHECK (((ksa_token_ttl_s > 0) AND (sts_token_ttl_s > 0) AND (access_token_ttl_s > 0)))
);
CREATE TABLE fleet.state_heads (
 cluster_uid uuid NOT NULL,
 lineage text NOT NULL,
 serial bigint NOT NULL,
 recorded_run_uid uuid,
 recorded_at timestamp with time zone NOT NULL
);
CREATE TABLE fleet.writer_slot_transitions (
 id bigint NOT NULL,
 cluster_uid uuid NOT NULL,
 epoch bigint NOT NULL,
 run_uid uuid,
 from_state text,
 to_state text NOT NULL,
 cloud_cut_proof text,
 state_cut_method text,
 evidence jsonb,
 reason text,
 actor_id text NOT NULL,
 actor_issuer text NOT NULL,
 request_id uuid,
 manager_lease_epoch bigint NOT NULL,
 at timestamp with time zone NOT NULL,
 CONSTRAINT ck_writer_slot_transitions_from_state_v1 CHECK (((from_state IS NULL) OR (from_state = ANY (ARRAY['FREE'::text, 'HELD'::text, 'UNCERTAIN'::text, 'EXCLUDED'::text, 'RECOVERING'::text, 'QUARANTINED'::text])))),
 CONSTRAINT ck_writer_slot_transitions_proof_v1 CHECK (((cloud_cut_proof IS NULL) OR (cloud_cut_proof = ANY (ARRAY['TERMINATION'::text, 'EXPIRY'::text])))),
 CONSTRAINT ck_writer_slot_transitions_state_cut_v1 CHECK (((state_cut_method IS NULL) OR (state_cut_method = ANY (ARRAY['PROCESS_TERMINATED'::text, 'PG_ROLE_REVOKED'::text, 'CLOUD_CREDENTIAL'::text])))),
 CONSTRAINT ck_writer_slot_transitions_to_state_v1 CHECK ((to_state = ANY (ARRAY['FREE'::text, 'HELD'::text, 'UNCERTAIN'::text, 'EXCLUDED'::text, 'RECOVERING'::text, 'QUARANTINED'::text])))
);
CREATE TABLE fleet.writer_slots (
 cluster_uid uuid NOT NULL,
 epoch bigint DEFAULT 0 NOT NULL,
 state text DEFAULT 'FREE'::text NOT NULL,
 holder_run_uid uuid,
 doubted_from text,
 uncertain_since timestamp with time zone,
 refresh_cut_at timestamp with time zone,
 cloud_cut_proof text,
 cloud_cut_at timestamp with time zone,
 state_cut_method text,
 state_cut_at timestamp with time zone,
 containment text,
 containment_observed_at timestamp with time zone,
 quarantine_reason text,
 updated_at timestamp with time zone NOT NULL,
 CONSTRAINT ck_writer_slots_cloud_cut_proof_v1 CHECK (((cloud_cut_proof IS NULL) OR (cloud_cut_proof = ANY (ARRAY['TERMINATION'::text, 'EXPIRY'::text])))),
 CONSTRAINT ck_writer_slots_containment_v1 CHECK (((containment IS NULL) OR (containment = 'IDENTITY_DISABLED'::text))),
 CONSTRAINT ck_writer_slots_doubted_from_v1 CHECK (((doubted_from IS NULL) OR (doubted_from = ANY (ARRAY['HELD'::text, 'RECOVERING'::text])))),
 CONSTRAINT ck_writer_slots_excluded_both_cuts_v1 CHECK (((state <> 'EXCLUDED'::text) OR ((cloud_cut_proof IS NOT NULL) AND (cloud_cut_at IS NOT NULL) AND (state_cut_method IS NOT NULL) AND (state_cut_at IS NOT NULL)))),
 CONSTRAINT ck_writer_slots_expiry_v1 CHECK (((cloud_cut_proof IS DISTINCT FROM 'EXPIRY'::text) OR ((refresh_cut_at IS NOT NULL) AND (state_cut_method IS DISTINCT FROM 'PROCESS_TERMINATED'::text)))),
 CONSTRAINT ck_writer_slots_free_is_clear_v1 CHECK (((state <> 'FREE'::text) OR ((holder_run_uid IS NULL) AND (cloud_cut_proof IS NULL) AND (cloud_cut_at IS NULL) AND (state_cut_method IS NULL) AND (state_cut_at IS NULL) AND (refresh_cut_at IS NULL)))),
 CONSTRAINT ck_writer_slots_holder_v1 CHECK (((state <> ALL (ARRAY['HELD'::text, 'UNCERTAIN'::text, 'RECOVERING'::text])) OR (holder_run_uid IS NOT NULL))),
 CONSTRAINT ck_writer_slots_quarantine_has_reason_v1 CHECK (((state <> 'QUARANTINED'::text) OR (quarantine_reason IS NOT NULL))),
 CONSTRAINT ck_writer_slots_quarantine_reason_v1 CHECK (((quarantine_reason IS NULL) OR (quarantine_reason = ANY (ARRAY['NO_PROOF_OBTAINABLE'::text, 'IDENTITY_MISMATCH'::text, 'STATE_HEAD_MISMATCH'::text, 'FOREIGN_LOCK_HOLDER'::text, 'UNSETTLED_ERRORED_OPERATION'::text, 'SECOND_POD_FOR_RUN'::text, 'CREATE_TIME_BEFORE_INTENT'::text])))),
 CONSTRAINT ck_writer_slots_state_cut_method_v1 CHECK (((state_cut_method IS NULL) OR (state_cut_method = ANY (ARRAY['PROCESS_TERMINATED'::text, 'PG_ROLE_REVOKED'::text, 'CLOUD_CREDENTIAL'::text])))),
 CONSTRAINT ck_writer_slots_state_v1 CHECK ((state = ANY (ARRAY['FREE'::text, 'HELD'::text, 'UNCERTAIN'::text, 'EXCLUDED'::text, 'RECOVERING'::text, 'QUARANTINED'::text]))),
 CONSTRAINT ck_writer_slots_termination_v1 CHECK (((cloud_cut_proof IS DISTINCT FROM 'TERMINATION'::text) OR (state_cut_method = 'PROCESS_TERMINATED'::text))),
 CONSTRAINT ck_writer_slots_uncertain_v1 CHECK (((state <> 'UNCERTAIN'::text) OR (doubted_from IS NOT NULL)))
);
CREATE TRIGGER tr_cloud_identities_immutable BEFORE UPDATE ON fleet.cloud_identities FOR EACH ROW EXECUTE FUNCTION fleet.cloud_identities_immutable();
CREATE TRIGGER tr_cloud_identities_name_once BEFORE INSERT OR UPDATE OF cloud, project_id, location, cloud_name ON fleet.cloud_identities FOR EACH ROW WHEN ((new.management_mode = 'managed'::text)) EXECUTE FUNCTION fleet.cloud_identity_name_once();
CREATE TRIGGER tr_cloud_operations_evidence BEFORE UPDATE ON fleet.cloud_operations FOR EACH ROW EXECUTE FUNCTION fleet.fleet_evidence_guard('cluster_uid', 'operation_name', 'operation_type', 'target_link', 'run_id', 'observer_type', 'observer_target', 'observer_run_id', 'conflicted');
CREATE TRIGGER tr_launch_event_guard BEFORE INSERT OR DELETE OR UPDATE ON fleet.provider_cluster_launch_events FOR EACH ROW EXECUTE FUNCTION fleet.provider_cluster_launch_guard();
CREATE TRIGGER tr_launch_event_no_truncate BEFORE TRUNCATE ON fleet.provider_cluster_launch_events FOR EACH STATEMENT EXECUTE FUNCTION fleet.provider_cluster_launch_guard();
CREATE TRIGGER tr_launch_guard AFTER INSERT OR DELETE OR UPDATE ON fleet.provider_cluster_launches FOR EACH ROW EXECUTE FUNCTION fleet.provider_cluster_launch_guard();
CREATE TRIGGER tr_launch_no_truncate BEFORE TRUNCATE ON fleet.provider_cluster_launches FOR EACH STATEMENT EXECUTE FUNCTION fleet.provider_cluster_launch_guard();
CREATE TRIGGER tr_provider_instance_operation_approvals_guard BEFORE INSERT OR DELETE OR UPDATE ON fleet.provider_instance_operation_approvals FOR EACH ROW EXECUTE FUNCTION fleet.provider_instance_operation_approvals_guard();
CREATE TRIGGER tr_provider_instance_operation_approvals_no_truncate BEFORE TRUNCATE ON fleet.provider_instance_operation_approvals FOR EACH STATEMENT EXECUTE FUNCTION fleet.provider_instance_operation_approvals_guard();
CREATE TRIGGER tr_provider_instance_operation_dispatches_guard BEFORE INSERT OR DELETE OR UPDATE ON fleet.provider_instance_operation_dispatches FOR EACH ROW EXECUTE FUNCTION fleet.provider_instance_operation_dispatches_guard();
CREATE TRIGGER tr_provider_instance_operation_dispatches_no_truncate BEFORE TRUNCATE ON fleet.provider_instance_operation_dispatches FOR EACH STATEMENT EXECUTE FUNCTION fleet.provider_instance_operation_dispatches_guard();
CREATE TRIGGER tr_provider_instance_operation_events_guard BEFORE INSERT OR DELETE OR UPDATE ON fleet.provider_instance_operation_events FOR EACH ROW EXECUTE FUNCTION fleet.provider_instance_operation_events_guard();
CREATE TRIGGER tr_provider_instance_operation_events_no_truncate BEFORE TRUNCATE ON fleet.provider_instance_operation_events FOR EACH STATEMENT EXECUTE FUNCTION fleet.provider_instance_operation_events_guard();
CREATE TRIGGER tr_provider_instance_operations_guard BEFORE INSERT OR DELETE OR UPDATE ON fleet.provider_instance_operations FOR EACH ROW EXECUTE FUNCTION fleet.provider_instance_operations_guard();
CREATE TRIGGER tr_provider_instance_operations_no_truncate BEFORE TRUNCATE ON fleet.provider_instance_operations FOR EACH STATEMENT EXECUTE FUNCTION fleet.provider_instance_operations_guard();
CREATE TRIGGER tr_runs_evidence BEFORE UPDATE ON fleet.runs FOR EACH ROW EXECUTE FUNCTION fleet.fleet_evidence_guard('run_uid', 'cluster_uid', 'epoch', 'request_id', 'actor_id', 'actor_issuer', 'kind');
CREATE TRIGGER tr_writer_slot_transitions_append_only BEFORE DELETE OR UPDATE ON fleet.writer_slot_transitions FOR EACH ROW EXECUTE FUNCTION fleet.writer_slot_transitions_append_only();
CREATE TRIGGER tr_writer_slot_transitions_no_truncate BEFORE TRUNCATE ON fleet.writer_slot_transitions FOR EACH STATEMENT EXECUTE FUNCTION fleet.writer_slot_transitions_append_only();
CREATE UNIQUE INDEX uix_provider_cluster_launches_cloud ON fleet.provider_cluster_launches USING btree (cloud, cloud_project, location, cloud_name) WHERE (state = ANY (ARRAY['REQUESTED'::text, 'UNKNOWN'::text, 'SUCCEEDED'::text]));
CREATE UNIQUE INDEX uix_provider_cluster_launches_request ON fleet.provider_cluster_launches USING btree (project_id, request_id);
CREATE UNIQUE INDEX uix_provider_cluster_launches_target ON fleet.provider_cluster_launches USING btree (cluster_uid) WHERE (state = ANY (ARRAY['REQUESTED'::text, 'UNKNOWN'::text, 'SUCCEEDED'::text]));
CREATE UNIQUE INDEX uix_provider_instance_operation_events_operation_type ON fleet.provider_instance_operation_events USING btree (operation_id, type);
CREATE UNIQUE INDEX uix_provider_instance_operations_one_active ON fleet.provider_instance_operations USING btree (instance_id) WHERE (state = ANY (ARRAY['REQUESTED'::text, 'APPROVED'::text, 'DISPATCHED'::text]));
CREATE UNIQUE INDEX uix_provider_instance_operations_request_id ON fleet.provider_instance_operations USING btree (project_id, request_id);
CREATE UNIQUE INDEX ux_cloud_identities_cluster_uid ON fleet.cloud_identities USING btree (cluster_uid);
CREATE UNIQUE INDEX ux_cloud_identities_live_cloud_name ON fleet.cloud_identities USING btree (cloud, project_id, location, cloud_name) WHERE (lifecycle <> 'DESTROYED'::text);
CREATE UNIQUE INDEX ux_cloud_identities_ownership_nonce ON fleet.cloud_identities USING btree (ownership_nonce) WHERE (ownership_nonce IS NOT NULL);
CREATE UNIQUE INDEX ux_cloud_operations_cluster_uid_operation_name ON fleet.cloud_operations USING btree (cluster_uid, operation_name);
CREATE UNIQUE INDEX ux_import_records_imported_address ON fleet.import_records USING btree (cluster_uid, address) WHERE (decision = 'IMPORTED'::text);
CREATE UNIQUE INDEX ux_runs_cluster_uid_epoch ON fleet.runs USING btree (cluster_uid, epoch);
CREATE UNIQUE INDEX ux_runs_run_uid ON fleet.runs USING btree (run_uid);
CREATE VIEW fleet.provider_cluster_launch_evidence AS
 SELECT l.id AS launch_id,
 o.id AS operation_id,
 o.operation_name,
 COALESCE(((o.operation_type = 'CREATE_CLUSTER'::text) AND (o.observer_type = 'CREATE_CLUSTER'::text) AND (NOT o.conflicted) AND (r.id IS NOT NULL) AND (EXISTS ( SELECT
 FROM unnest(ARRAY['/locations/'::text, '/zones/'::text, '/regions/'::text]) kind(part)
 WHERE ("right"(o.observer_target, length((((kind.part || l.location) || '/clusters/'::text) || l.cloud_name))) = (((kind.part || l.location) || '/clusters/'::text) || l.cloud_name))))), false) AS attributable,
 CASE
 WHEN (o.observer_status IS DISTINCT FROM 'DONE'::text) THEN 'UNKNOWN'::text
 WHEN ((o.error_code IS NULL) AND (o.error_message IS NULL) AND (o.resolution IS NULL)) THEN 'SUCCEEDED'::text
 WHEN ((o.error_code <> ''::text) AND (o.resolution = 'RECONCILED'::text)) THEN 'FAILED'::text
 ELSE 'UNKNOWN'::text
 END AS outcome
 FROM ((fleet.provider_cluster_launches l
 JOIN fleet.cloud_operations o ON ((o.cluster_uid = l.cluster_uid)))
 LEFT JOIN fleet.runs r ON (((r.id = o.run_id) AND (r.cluster_uid = l.cluster_uid) AND (r.request_id = l.id) AND (r.kind = 'CREATE'::text))))
 WHERE (((o.operation_type IS NULL) OR (o.operation_type = 'CREATE_CLUSTER'::text) OR (o.observer_type = 'CREATE_CLUSTER'::text) OR o.conflicted) AND (NOT (EXISTS ( SELECT
 FROM fleet.provider_cluster_launches other
 WHERE ((other.operation_id = o.id) AND (other.id <> l.id))))));
