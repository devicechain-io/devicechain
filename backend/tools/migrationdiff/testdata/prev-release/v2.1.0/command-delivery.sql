ALTER SEQUENCE "command-delivery".agent_proposals_id_seq OWNED BY "command-delivery".agent_proposals.id;
ALTER SEQUENCE "command-delivery".audit_events_id_seq OWNED BY "command-delivery".audit_events.id;
ALTER SEQUENCE "command-delivery".campaign_cycles_id_seq OWNED BY "command-delivery".campaign_cycles.id;
ALTER SEQUENCE "command-delivery".campaign_elements_id_seq OWNED BY "command-delivery".campaign_elements.id;
ALTER SEQUENCE "command-delivery".campaigns_id_seq OWNED BY "command-delivery".campaigns.id;
ALTER SEQUENCE "command-delivery".command_batches_id_seq OWNED BY "command-delivery".command_batches.id;
ALTER SEQUENCE "command-delivery".commands_id_seq OWNED BY "command-delivery".commands.id;
ALTER SEQUENCE "command-delivery".device_gate_syncs_id_seq OWNED BY "command-delivery".device_gate_syncs.id;
ALTER SEQUENCE "command-delivery".device_gates_id_seq OWNED BY "command-delivery".device_gates.id;
ALTER TABLE "command-delivery".command_batches ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".command_batches ENABLE ALWAYS TRIGGER dc_require_control_batch_enqueue;
ALTER TABLE "command-delivery".command_control_floors ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".command_control_verdicts ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".command_control_verdicts ENABLE ALWAYS TRIGGER dc_lock_dispatch_coverage;
ALTER TABLE "command-delivery".command_dispatch_gates ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".command_dispatch_gates ENABLE ALWAYS TRIGGER dc_protect_gate;
ALTER TABLE "command-delivery".command_dispatch_reservations ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".command_dispatch_reservations ENABLE ALWAYS TRIGGER dc_protect_attempt;
ALTER TABLE "command-delivery".command_shadow_boots ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".command_shadow_observations ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".commands DISABLE TRIGGER dc_enforce_dispatch_control;
ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_enforce_dispatch_control_v2;
ALTER TABLE "command-delivery".commands ENABLE ALWAYS TRIGGER dc_require_control_enqueue;
ALTER TABLE "command-delivery".control_activation_aborts ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_activation_identities ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_activation_releases ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_activation_rounds ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_activation_stages ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_activation_undo ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_admission_journal ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_admission_policies ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_budget_scopes ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_delivery_holds ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_external_route_history ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_handoff_receipts ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_http_pull_exclusions ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_route_exclusions ENABLE ALWAYS TRIGGER dc_admit_control_writer;
ALTER TABLE "command-delivery".control_writer_admission ENABLE ALWAYS TRIGGER dc_no_truncate_writer_floor;
ALTER TABLE "command-delivery".control_writer_admission ENABLE ALWAYS TRIGGER dc_preserve_writer_floor;
ALTER TABLE "command-delivery".control_writer_generations ENABLE ALWAYS TRIGGER dc_change_writer_registration;
ALTER TABLE "command-delivery".control_writer_generations ENABLE ALWAYS TRIGGER dc_truncate_writer_registrations;
ALTER TABLE ONLY "command-delivery".agent_actuation_fences
 ADD CONSTRAINT agent_actuation_fences_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".agent_proposals
 ADD CONSTRAINT agent_proposals_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".agent_proposals ALTER COLUMN id SET DEFAULT nextval('"command-delivery".agent_proposals_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".audit_events
 ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".audit_events ALTER COLUMN id SET DEFAULT nextval('"command-delivery".audit_events_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".bulk_command_receipts
 ADD CONSTRAINT bulk_command_receipts_pkey PRIMARY KEY (tenant_id, source_instance, operation_id, line_id);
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
ALTER TABLE ONLY "command-delivery".command_dispatch_attempts
 ADD CONSTRAINT command_dispatch_attempts_pkey PRIMARY KEY (tenant_id, command_id, dispatch_nonce);
ALTER TABLE ONLY "command-delivery".command_dispatch_gates
 ADD CONSTRAINT command_dispatch_gates_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".command_dispatch_reservations
 ADD CONSTRAINT command_dispatch_reservations_pkey PRIMARY KEY (tenant_id, incarnation, request_id);
ALTER TABLE ONLY "command-delivery".command_dispatch_reservations
 ADD CONSTRAINT dispatch_reservation_id UNIQUE (tenant_id, incarnation, reservation_id);
ALTER TABLE ONLY "command-delivery".command_dispatch_reservations
 ADD CONSTRAINT dispatch_winning_nonce UNIQUE (tenant_id, incarnation, winning_nonce);
ALTER TABLE ONLY "command-delivery".command_gateway_dispatches
 ADD CONSTRAINT command_gateway_dispatches_pkey PRIMARY KEY (tenant_id, command_id);
ALTER TABLE ONLY "command-delivery".command_shadow_boots
 ADD CONSTRAINT command_shadow_boots_pkey PRIMARY KEY (boot_id);
ALTER TABLE ONLY "command-delivery".command_shadow_brokers
 ADD CONSTRAINT command_shadow_brokers_pkey PRIMARY KEY (boot_id);
ALTER TABLE ONLY "command-delivery".command_shadow_observations
 ADD CONSTRAINT command_shadow_observations_pkey PRIMARY KEY (boot_id);
ALTER TABLE ONLY "command-delivery".command_shadow_publishers
 ADD CONSTRAINT command_shadow_publishers_pkey PRIMARY KEY (boot_id);
ALTER TABLE ONLY "command-delivery".command_shadow_publishers
 ADD CONSTRAINT shadow_publisher_boot FOREIGN KEY (boot_id) REFERENCES "command-delivery".command_shadow_boots(boot_id) ON DELETE CASCADE;
ALTER TABLE ONLY "command-delivery".command_units
 ADD CONSTRAINT command_units_pkey PRIMARY KEY (tenant_id, command_id);
ALTER TABLE ONLY "command-delivery".commands
 ADD CONSTRAINT commands_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".commands ALTER COLUMN id SET DEFAULT nextval('"command-delivery".commands_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".control_activation_aborts
 ADD CONSTRAINT control_abort_request UNIQUE (tenant_id, incarnation, request_id);
ALTER TABLE ONLY "command-delivery".control_activation_aborts
 ADD CONSTRAINT control_activation_aborts_pkey PRIMARY KEY (tenant_id, incarnation, epoch);
ALTER TABLE ONLY "command-delivery".control_activation_identities
 ADD CONSTRAINT control_activation_identities_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".control_activation_releases
 ADD CONSTRAINT control_activation_releases_pkey PRIMARY KEY (tenant_id, incarnation, epoch);
ALTER TABLE ONLY "command-delivery".control_activation_releases
 ADD CONSTRAINT control_activation_releases_tenant_id_incarnation_request_i_key UNIQUE (tenant_id, incarnation, request_id);
ALTER TABLE ONLY "command-delivery".control_activation_rounds
 ADD CONSTRAINT control_activation_rounds_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".control_activation_stages
 ADD CONSTRAINT control_activation_stages_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".control_activation_undo
 ADD CONSTRAINT control_activation_undo_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".control_admission_journal
 ADD CONSTRAINT control_admission_journal_pkey PRIMARY KEY (tenant_id, stage, effect_id, attempt, point);
ALTER TABLE ONLY "command-delivery".control_admission_policies
 ADD CONSTRAINT control_admission_policies_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".control_budget_scopes
 ADD CONSTRAINT control_budget_scopes_pkey PRIMARY KEY (tenant_id, scope);
ALTER TABLE ONLY "command-delivery".control_delivery_holds
 ADD CONSTRAINT control_delivery_holds_pkey PRIMARY KEY (tenant_id);
ALTER TABLE ONLY "command-delivery".control_external_route_history
 ADD CONSTRAINT control_external_route_history_pkey PRIMARY KEY (tenant_id, placement_group, placement_epoch, erasure_epoch);
ALTER TABLE ONLY "command-delivery".control_handoff_receipts
 ADD CONSTRAINT control_handoff_receipts_pkey PRIMARY KEY (tenant_id, incarnation, request_id, phase);
ALTER TABLE ONLY "command-delivery".control_http_pull_exclusions
 ADD CONSTRAINT control_http_pull_exclusions_pkey PRIMARY KEY (tenant_id, route);
ALTER TABLE ONLY "command-delivery".control_route_exclusions
 ADD CONSTRAINT control_route_exclusions_pkey PRIMARY KEY (tenant_id, route);
ALTER TABLE ONLY "command-delivery".control_writer_admission
 ADD CONSTRAINT control_writer_admission_pkey PRIMARY KEY (singleton);
ALTER TABLE ONLY "command-delivery".control_writer_generations
 ADD CONSTRAINT control_writer_generations_pkey PRIMARY KEY (role_name);
ALTER TABLE ONLY "command-delivery".control_writer_generations
 ADD CONSTRAINT control_writer_generations_principal_key UNIQUE (principal);
ALTER TABLE ONLY "command-delivery".device_gate_syncs
 ADD CONSTRAINT device_gate_syncs_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".device_gate_syncs ALTER COLUMN id SET DEFAULT nextval('"command-delivery".device_gate_syncs_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".device_gates
 ADD CONSTRAINT device_gates_pkey PRIMARY KEY (id);
ALTER TABLE ONLY "command-delivery".device_gates ALTER COLUMN id SET DEFAULT nextval('"command-delivery".device_gates_id_seq'::regclass);
ALTER TABLE ONLY "command-delivery".purged_tenants
 ADD CONSTRAINT purged_tenants_pkey PRIMARY KEY (token, epoch);
ALTER TABLE ONLY "command-delivery".tenant_usage_command_stripes
 ADD CONSTRAINT tenant_usage_command_stripes_pkey PRIMARY KEY (tenant_id, day, writer);
ALTER TABLE ONLY "command-delivery".tenant_usage_commands
 ADD CONSTRAINT tenant_usage_commands_pkey PRIMARY KEY (tenant_id, day);
ALTER TABLE ONLY "command-delivery".unit_admission_gates
 ADD CONSTRAINT unit_admission_gates_pkey PRIMARY KEY (tenant_id, device_id);
ALTER TABLE ONLY "command-delivery".usage_command_coverage
 ADD CONSTRAINT usage_command_coverage_pkey PRIMARY KEY (singleton);
COMMENT ON TABLE "command-delivery".control_external_route_history IS 'Missing history is UNKNOWN. CLEAN requires monotonic purge epochs per tenant token in user-management and qualified writers since creation.';
CREATE FUNCTION "command-delivery".count_usage_commands() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 DECLARE
 admission_day date := (clock_timestamp() AT TIME ZONE 'UTC')::date;
 BEGIN
 INSERT INTO "command-delivery".tenant_usage_command_stripes AS totals (tenant_id, day, writer, count)
 SELECT tenant_id, admission_day, pg_backend_pid(), count(*) FROM usage_admitted_commands
 GROUP BY tenant_id ORDER BY tenant_id
 ON CONFLICT (tenant_id, day, writer) DO UPDATE SET count = totals.count + EXCLUDED.count;
 RETURN NULL;
 END;
 $$;
CREATE FUNCTION "command-delivery".dc_admit_control_writer() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 minimum bigint;
BEGIN
 LOCK TABLE "command-delivery".control_writer_admission IN ACCESS SHARE MODE;
 IF current_setting('transaction_isolation') IN ('repeatable read', 'serializable') THEN
 SELECT minimum_protocol INTO minimum
 FROM "command-delivery".control_writer_admission WHERE singleton FOR SHARE;
 ELSE
 SELECT minimum_protocol INTO minimum
 FROM "command-delivery".control_writer_admission WHERE singleton;
 END IF;
 IF NOT FOUND THEN
 RAISE EXCEPTION 'this snapshot does not see the control writer floor' USING ERRCODE = '40001';
 END IF;
 IF NOT EXISTS (
 SELECT FROM "command-delivery".control_writer_generations w
 JOIN pg_catalog.pg_roles r ON r.oid = w.principal AND r.rolname = w.role_name
 WHERE r.rolname = session_user AND r.rolcanlogin AND w.protocol >= minimum
 ) THEN
 RAISE EXCEPTION 'writer below control protocol floor' USING ERRCODE = 'DCA01';
 END IF;
 RETURN NULL;
END
$$;
CREATE FUNCTION "command-delivery".dc_change_writer_registration() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF TG_OP = 'TRUNCATE' THEN
 RAISE EXCEPTION 'cannot truncate control writer registrations' USING ERRCODE = 'DCA02';
 END IF;
 LOCK TABLE "command-delivery".control_writer_admission IN ACCESS EXCLUSIVE MODE;
 UPDATE "command-delivery".control_writer_admission SET generation = generation + 1 WHERE singleton;
 IF NOT FOUND THEN
 RAISE EXCEPTION 'missing control writer floor' USING ERRCODE = 'DCA02';
 END IF;
 RETURN NULL;
END
$$;
CREATE FUNCTION "command-delivery".dc_pin_brokers() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF TG_OP <> 'INSERT' THEN
 RAISE EXCEPTION 'immutable broker generation';
 END IF;
 IF NOT EXISTS (SELECT FROM "command-delivery".command_shadow_boots b
 JOIN "command-delivery".command_shadow_publishers p USING (boot_id, pod_uid)
 WHERE b.boot_id = NEW.boot_id AND b.xmin = pg_current_xact_id()::xid AND p.xmin = pg_current_xact_id()::xid) THEN
 RAISE EXCEPTION 'broker generation requires fresh registration';
 END IF;
 RETURN NEW;
END;
$$;
CREATE FUNCTION "command-delivery".dc_preserve_writer_floor() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 guards bigint;
 guarded text;
BEGIN
 IF TG_OP <> 'UPDATE' OR NEW.minimum_protocol < OLD.minimum_protocol THEN
 RAISE EXCEPTION 'cannot remove or lower control writer floor' USING ERRCODE = 'DCA02';
 END IF;
 NEW.generation := OLD.generation + 1;
 NEW.raised_at := OLD.raised_at;
 IF NEW.minimum_protocol > OLD.minimum_protocol THEN
 IF NOT EXISTS (SELECT FROM pg_catalog.pg_locks
 WHERE pid = pg_catalog.pg_backend_pid() AND granted AND locktype = 'relation' AND mode = 'AccessExclusiveLock'
 AND database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
 AND relation = '"command-delivery".control_writer_admission'::pg_catalog.regclass) THEN
 RAISE EXCEPTION 'a raise must hold ACCESS EXCLUSIVE on the control writer floor' USING ERRCODE = 'DCA03',
 HINT = 'In one transaction, set a short lock_timeout, LOCK TABLE the floor IN ACCESS EXCLUSIVE MODE, then raise it.';
 END IF;
 SELECT count(*), string_agg(tgrelid::pg_catalog.regclass::text, ', ' ORDER BY tgrelid) INTO guards, guarded
 FROM pg_catalog.pg_trigger
 WHERE tgfoid = '"command-delivery".dc_admit_control_writer'::pg_catalog.regproc AND tgenabled = 'A';
 IF guards <> 22 THEN
 RAISE EXCEPTION 'the control writer interlock does not guard every table' USING ERRCODE = 'DCA02';
 END IF;
 NEW.raised_at := clock_timestamp();
 IF OLD.minimum_protocol = 0 THEN
 EXECUTE 'LOCK TABLE ' || guarded || ' IN SHARE MODE NOWAIT';
 CREATE SEQUENCE "command-delivery".control_writer_floor_raised;
 END IF;
 END IF;
 RETURN NEW;
END
$$;
CREATE FUNCTION "command-delivery".dc_protect_dispatch() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 held uuid;
BEGIN
 IF TG_TABLE_NAME = 'command_dispatch_gates' THEN
 SELECT request_id INTO held FROM "command-delivery".command_dispatch_reservations
 WHERE tenant_id=OLD.tenant_id AND state IN ('RESERVED','IN_FLIGHT','UNKNOWN') ORDER BY sequence, request_id LIMIT 1;
 ELSIF OLD.state IN ('RESERVED','IN_FLIGHT','UNKNOWN') THEN
 held := OLD.request_id;
 END IF;
 IF held IS NOT NULL THEN
 RAISE EXCEPTION 'DISPATCH_ATTEMPT_UNRESOLVED: request %', held USING ERRCODE = '40001';
 END IF;
 RETURN OLD;
END;
$$;
CREATE FUNCTION "command-delivery".dc_protect_publisher() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
BEGIN
 IF TG_OP = 'UPDATE' OR EXISTS (SELECT FROM "command-delivery".command_shadow_boots WHERE boot_id=OLD.boot_id) THEN
 RAISE EXCEPTION 'immutable publisher identity';
 END IF;
 RETURN OLD;
END;
$$;
CREATE FUNCTION "command-delivery".dc_require_control_enqueue() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 active_epoch bigint;
 active_revision bigint;
 owner_placement bigint;
 owner_erasure bigint;
 owner_tenant text;
 unguarded boolean;
 released boolean;
 marker text := current_setting('dc.control_enqueue', true);
BEGIN
 FOR owner_tenant IN SELECT DISTINCT tenant_id FROM inserted ORDER BY tenant_id LOOP
 PERFORM pg_advisory_xact_lock_shared(hashtextextended(owner_tenant, 20270405000106));
 unguarded := NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_identities WHERE tenant_id = owner_tenant)
 AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_releases WHERE tenant_id = owner_tenant)
 AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_stages WHERE tenant_id = owner_tenant)
 AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_admission_policies
 WHERE tenant_id = owner_tenant AND effective = 'ENFORCE');
 IF NOT unguarded THEN
 SELECT p.activation_epoch, p.revision, i.placement_epoch, i.erasure_epoch,
 (s.tenant_id IS NULL AND i.state = 'RELEASED' AND i.target = p.effective
 AND (i.incarnation, i.placement_group, i.placement_epoch, i.erasure_epoch, i.epoch,
 i.revision, i.request_id, i.target, i.binding_hash, i.released_at) =
 (r.incarnation, r.placement_group, r.placement_epoch, r.erasure_epoch, r.epoch,
 r.revision, r.request_id, r.target, r.binding_hash, r.released_at)
 AND r.release_hash = sha256(r.authorization)
 AND i.erasure_epoch = COALESCE((SELECT CASE WHEN completed_at IS NULL THEN -1
 ELSE (extract(epoch FROM epoch) * 1000000)::bigint END
 FROM "command-delivery".purged_tenants WHERE token = owner_tenant
 ORDER BY (completed_at IS NULL) DESC, epoch DESC LIMIT 1), 0)
 AND ((p.effective = 'ENFORCE' AND p.activation_epoch = i.epoch AND p.revision = i.revision)
 OR (p.effective = 'SHADOW' AND p.activation_epoch IS NULL AND p.revision >= i.revision))) IS TRUE
 INTO active_epoch, active_revision, owner_placement, owner_erasure, released
 FROM (VALUES (owner_tenant)) t(tenant_id)
 LEFT JOIN "command-delivery".control_admission_policies p USING (tenant_id)
 LEFT JOIN "command-delivery".control_activation_stages s USING (tenant_id)
 LEFT JOIN "command-delivery".control_activation_identities i USING (tenant_id)
 LEFT JOIN LATERAL (SELECT * FROM "command-delivery".control_activation_releases
 WHERE tenant_id = owner_tenant ORDER BY incarnation DESC, epoch DESC LIMIT 1) r ON true;
 unguarded := released AND active_epoch IS NULL;
 END IF;
 CONTINUE WHEN unguarded;
 IF released AND TG_TABLE_NAME = 'command_batches' THEN
 released := NOT EXISTS (SELECT 1 FROM inserted n WHERE n.tenant_id = owner_tenant
 AND (n.token <> '' AND marker = jsonb_build_array(
 owner_tenant, active_epoch, active_revision, 'batch', n.token)::text) IS NOT TRUE);
 ELSIF released THEN
 released := NOT EXISTS (SELECT 1 FROM inserted n
 LEFT JOIN "command-delivery".command_batches b
 ON b.tenant_id = n.tenant_id AND b.id = n.batch_id AND b.token = n.batch_token
 CROSS JOIN LATERAL (SELECT CASE WHEN n.batch_id IS NULL THEN 'direct' ELSE 'batch' END AS path,
 CASE WHEN n.batch_id IS NULL THEN n.token ELSE b.token END AS token) admitted
 WHERE n.tenant_id = owner_tenant
 AND (admitted.token <> '' AND marker = jsonb_build_array(
 owner_tenant, active_epoch, active_revision, admitted.path, admitted.token)::text) IS NOT TRUE);
 END IF;
 IF released IS NOT TRUE THEN
 RAISE EXCEPTION 'command enqueue requires admission' USING ERRCODE = '40001';
 END IF;
 END LOOP;
 RETURN NULL;
END;
$$;
CREATE FUNCTION "command-delivery".dc_require_dispatch_control() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
DECLARE
 active_epoch bigint;
 active_revision bigint;
 previous_tenant text;
BEGIN
 IF NEW.status IS DISTINCT FROM 'SENT' THEN
 RETURN NEW;
 END IF;
 IF TG_OP = 'UPDATE' THEN
 IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce THEN
 RETURN NEW;
 END IF;
 previous_tenant := OLD.tenant_id;
 END IF;
 SELECT p.activation_epoch, p.revision INTO active_epoch, active_revision
 FROM "command-delivery".control_admission_policies p
 WHERE p.tenant_id IN (previous_tenant, NEW.tenant_id) AND p.effective = 'ENFORCE' AND p.activation_epoch > 0
 LIMIT 1;
 IF NOT FOUND THEN
 RETURN NEW;
 END IF;
 IF TG_OP = 'INSERT' THEN
 RETURN NULL;
 END IF;
 IF NEW.dispatch_nonce IS NOT NULL AND NEW.dispatch_nonce <> ''
 AND NEW.dispatch_nonce IS DISTINCT FROM OLD.dispatch_nonce
 AND (NEW.tenant_id, NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.name,
 NEW.origin_class, NEW.control_kind, NEW.control_writer)
 IS NOT DISTINCT FROM
 (OLD.tenant_id, OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.name,
 OLD.origin_class, OLD.control_kind, OLD.control_writer)
 AND EXISTS (
 SELECT 1 FROM "command-delivery".command_control_verdicts v
 JOIN "command-delivery".command_control_floors f
 USING (tenant_id, placement_epoch, incarnation, generation, coverage_epoch, source_epoch)
 WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
 AND v.token = OLD.token AND v.created_at = OLD.created_at
 AND v.device = OLD.device_token AND v.point = OLD.name
 AND v.status = OLD.status AND v.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce
 AND v.activation_epoch = active_epoch AND v.policy_revision = active_revision
 AND f.synced_at > statement_timestamp() - interval '2 seconds'
 AND v.refresh_after > statement_timestamp()
 AND v.decision::jsonb ->> 'Result' IN ('ADMITTED', 'MANUAL_OVER_HOLD')
 ) THEN
 RETURN NEW;
 END IF;
 RETURN NULL;
END;
$$;
CREATE FUNCTION "command-delivery".dc_require_dispatch_control_v2() RETURNS trigger
 LANGUAGE plpgsql
 AS $_$
DECLARE
 active_epoch bigint;
 active_revision bigint;
 owner_placement bigint;
 owner_erasure bigint;
 owner_tenant text;
 unguarded boolean;
 released boolean;
 checked_at timestamptz;
BEGIN
 IF TG_TABLE_NAME = 'command_control_verdicts' THEN
 IF TG_OP = 'UPDATE' AND (NEW.tenant_id, NEW.device, NEW.command_id, NEW.placement_epoch, NEW.incarnation)
 IS DISTINCT FROM (OLD.tenant_id, OLD.device, OLD.command_id, OLD.placement_epoch, OLD.incarnation) THEN
 RAISE EXCEPTION 'cannot move command coverage' USING ERRCODE = '40001';
 END IF;
 PERFORM pg_advisory_xact_lock(hashtext(NEW.tenant_id), hashtext(NEW.device));
 RETURN NEW;
 END IF;
 IF TG_OP = 'INSERT' AND NEW.status <> 'SENT' THEN
 RETURN NEW;
 END IF;
 IF TG_OP = 'UPDATE' AND NEW.tenant_id IS DISTINCT FROM OLD.tenant_id THEN
 RAISE EXCEPTION 'cannot move command between tenants' USING ERRCODE = '40001';
 END IF;
 IF TG_OP = 'UPDATE' AND OLD.status = 'SENT' AND NEW.status IN ('QUEUED','HELD','PARKED')
 AND EXISTS (SELECT FROM "command-delivery".command_dispatch_reservations
 WHERE tenant_id=OLD.tenant_id AND command_id=OLD.id
 AND (state IN ('RESERVED','IN_FLIGHT','UNKNOWN') OR rejected AND winning_nonce=OLD.dispatch_nonce)) THEN
 RETURN NULL;
 END IF;
 IF TG_OP = 'UPDATE' AND NEW.status <> 'SENT' AND
 (NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.device_incarnation, NEW.name, NEW.payload,
 NEW.origin_class, NEW.control_kind, NEW.control_writer, NEW.batch_id, NEW.batch_token)
 IS NOT DISTINCT FROM
 (OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.device_incarnation, OLD.name, OLD.payload,
 OLD.origin_class, OLD.control_kind, OLD.control_writer, OLD.batch_id, OLD.batch_token) THEN
 RETURN NEW;
 END IF;
 owner_tenant := NEW.tenant_id;
 PERFORM pg_advisory_xact_lock_shared(hashtextextended(owner_tenant, 20270405000106));
 unguarded := NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_identities WHERE tenant_id = owner_tenant)
 AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_releases WHERE tenant_id = owner_tenant)
 AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_activation_stages WHERE tenant_id = owner_tenant)
 AND NOT EXISTS (SELECT 1 FROM "command-delivery".control_admission_policies
 WHERE tenant_id = owner_tenant AND effective = 'ENFORCE');
 IF NOT unguarded THEN
 SELECT p.activation_epoch, p.revision, i.placement_epoch, i.erasure_epoch,
 (s.tenant_id IS NULL AND i.state = 'RELEASED' AND i.target = p.effective
 AND (i.incarnation, i.placement_group, i.placement_epoch, i.erasure_epoch, i.epoch,
 i.revision, i.request_id, i.target, i.binding_hash, i.released_at) =
 (r.incarnation, r.placement_group, r.placement_epoch, r.erasure_epoch, r.epoch,
 r.revision, r.request_id, r.target, r.binding_hash, r.released_at)
 AND r.release_hash = sha256(r.authorization)
 AND i.erasure_epoch = COALESCE((SELECT CASE WHEN completed_at IS NULL THEN -1
 ELSE (extract(epoch FROM epoch) * 1000000)::bigint END
 FROM "command-delivery".purged_tenants WHERE token = owner_tenant
 ORDER BY (completed_at IS NULL) DESC, epoch DESC LIMIT 1), 0)
 AND ((p.effective = 'ENFORCE' AND p.activation_epoch = i.epoch AND p.revision = i.revision)
 OR (p.effective = 'SHADOW' AND p.activation_epoch IS NULL AND p.revision >= i.revision))) IS TRUE
 INTO active_epoch, active_revision, owner_placement, owner_erasure, released
 FROM (VALUES (owner_tenant)) t(tenant_id)
 LEFT JOIN "command-delivery".control_admission_policies p USING (tenant_id)
 LEFT JOIN "command-delivery".control_activation_stages s USING (tenant_id)
 LEFT JOIN "command-delivery".control_activation_identities i USING (tenant_id)
 LEFT JOIN LATERAL (SELECT * FROM "command-delivery".control_activation_releases
 WHERE tenant_id = owner_tenant ORDER BY incarnation DESC, epoch DESC LIMIT 1) r ON true;
 unguarded := released AND active_epoch IS NULL;
 END IF;
 IF unguarded THEN
 RETURN NEW;
 END IF;
 IF TG_OP = 'INSERT' THEN
 RETURN NULL;
 END IF;
 IF (NEW.id, NEW.token, NEW.created_at, NEW.device_token, NEW.device_incarnation, NEW.name, NEW.payload,
 NEW.origin_class, NEW.control_kind, NEW.control_writer, NEW.batch_id, NEW.batch_token)
 IS DISTINCT FROM
 (OLD.id, OLD.token, OLD.created_at, OLD.device_token, OLD.device_incarnation, OLD.name, OLD.payload,
 OLD.origin_class, OLD.control_kind, OLD.control_writer, OLD.batch_id, OLD.batch_token) THEN
 RAISE EXCEPTION 'cannot move protected command' USING ERRCODE = '40001';
 END IF;
 IF TG_OP = 'UPDATE' AND OLD.status = 'SENT' AND NEW.status = 'SENT'
 AND OLD.delivered_time IS NULL AND NEW.delivered_time IS NULL
 AND NEW.dispatch_nonce = OLD.dispatch_nonce AND NEW.delivery_attempts = OLD.delivery_attempts - 1
 AND EXISTS (SELECT FROM "command-delivery".command_dispatch_reservations a
 CROSS JOIN LATERAL (SELECT a.attempt::jsonb AS doc, a.original::jsonb AS before) x
 WHERE a.tenant_id=OLD.tenant_id AND a.command_id=OLD.id AND a.state='NOT_SENT' AND NOT a.rejected
 AND a.winning_nonce=OLD.dispatch_nonce AND a.xmin = pg_current_xact_id()::xid
 AND x.doc->>'PreviousStatus' = 'SENT' AND x.doc#>>'{Request,Site}' = 'HTTP_PULL'
 AND (x.before#>>'{SentTime,Time}')::timestamptz = NEW.sent_time) THEN
 RETURN NEW;
 END IF;
 IF OLD.status = 'SENT' AND NEW.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce
 AND NEW.sent_time IS NOT DISTINCT FROM OLD.sent_time
 AND NEW.delivery_attempts IS NOT DISTINCT FROM OLD.delivery_attempts
 AND NEW.delivered_time IS NOT NULL AND OLD.delivered_time IS NULL THEN
 RETURN NEW;
 END IF;
 IF released AND OLD.status IN ('QUEUED','HELD','PARKED','SENT')
 AND NEW.dispatch_nonce IS NOT NULL AND NEW.dispatch_nonce <> ''
 AND NEW.dispatch_nonce IS DISTINCT FROM OLD.dispatch_nonce
 AND current_setting('dc.dispatch_nonce', true) = NEW.dispatch_nonce
 AND EXISTS (SELECT 1 FROM pg_catalog.pg_trigger
 WHERE tgrelid = '"command-delivery".command_control_verdicts'::regclass
 AND tgname = 'dc_lock_dispatch_coverage' AND tgenabled = 'A' AND tgtype = 23
 AND tgqual IS NULL AND tgattr::text = '' AND tgnargs = 0
 AND tgfoid = '"command-delivery".dc_require_dispatch_control_v2()'::regprocedure) THEN
 PERFORM pg_advisory_xact_lock(hashtext(OLD.tenant_id), hashtext(OLD.device_token));
 PERFORM 1 FROM "command-delivery".command_control_floors f
 WHERE f.tenant_id = OLD.tenant_id AND f.placement_epoch = owner_placement
 AND f.incarnation = owner_erasure FOR SHARE;
 PERFORM 1 FROM "command-delivery".command_control_verdicts v
 WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
 AND v.placement_epoch = owner_placement AND v.incarnation = owner_erasure FOR SHARE;
 checked_at := clock_timestamp();
 IF EXISTS (
 SELECT 1 FROM "command-delivery".command_control_verdicts v
 JOIN "command-delivery".command_control_floors f
 USING (tenant_id, placement_epoch, incarnation, generation, coverage_epoch, source_epoch)
 CROSS JOIN LATERAL (
 SELECT regexp_replace(v.decision::jsonb ->> 'ObservedAt', '([.][0-9]{6})[0-9]+', '\1')::timestamptz AS observed,
 (v.decision::jsonb ->> 'ValidUntil')::timestamptz AS expires
 ) times
 WHERE v.tenant_id = OLD.tenant_id AND v.command_id = OLD.id
 AND v.placement_epoch = owner_placement AND v.incarnation = owner_erasure
 AND v.token = OLD.token AND v.created_at = OLD.created_at
 AND v.device = OLD.device_token AND v.point = OLD.name
 AND v.class = CASE WHEN OLD.origin_class IN ('EMERGENCY', 'SAFETY', 'MANUAL', 'SCHEDULE')
 THEN OLD.origin_class ELSE 'OPTIMIZATION' END
 AND v.kind = COALESCE(OLD.control_kind, CASE WHEN OLD.batch_id IS NULL THEN 'DIRECT' ELSE 'BULK' END)
 AND v.writer = CASE WHEN OLD.control_kind IS NULL THEN '' ELSE COALESCE(OLD.control_writer, '') END
 AND v.status = OLD.status AND v.dispatch_nonce IS NOT DISTINCT FROM OLD.dispatch_nonce
 AND v.activation_epoch = active_epoch AND v.policy_revision = active_revision
 AND ((f.presence = 'ABSENT' AND f.generation = 0 AND f.coverage_epoch = 0)
 OR (f.presence = 'PRESENT' AND f.generation > 0 AND f.coverage_epoch >= 0))
 AND f.synced_at > checked_at - interval '2 seconds'
 AND f.synced_at <= checked_at + interval '250 milliseconds'
 AND f.observed_at > checked_at - interval '2 seconds'
 AND f.observed_at <= checked_at + interval '250 milliseconds'
 AND v.refresh_after > checked_at
 AND v.read_at > checked_at - interval '2 seconds'
 AND v.read_at <= checked_at + interval '250 milliseconds'
 AND v.decision::jsonb ->> 'ObservedAt' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]+)?(Z|[-+][0-9]{2}:[0-9]{2})$'
 AND v.decision::jsonb ->> 'ValidUntil' ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]+)?(Z|[-+][0-9]{2}:[0-9]{2})$'
 AND observed = v.read_at AND expires > checked_at AND expires > observed
 AND isfinite(expires)
 AND v.decision::jsonb -> 'Generation' = to_jsonb(f.generation)
 AND v.decision::jsonb -> 'FloorCoverageEpoch' = to_jsonb(f.coverage_epoch)
 AND v.decision::jsonb ->> 'Result' IN ('ADMITTED', 'MANUAL_OVER_HOLD')
 AND jsonb_typeof(v.decision::jsonb -> 'DeviceCoverage') = 'object'
 AND jsonb_typeof(v.decision::jsonb #> '{DeviceCoverage,Device}') = 'number'
 AND v.decision::jsonb #>> '{DeviceCoverage,Device}' ~ '^[1-9][0-9]*$'
 AND (v.decision::jsonb #>> '{DeviceCoverage,Device}')::numeric <= 18446744073709551615
 AND jsonb_typeof(v.decision::jsonb #> '{DeviceCoverage,Generation}') = 'number'
 AND v.decision::jsonb #>> '{DeviceCoverage,Generation}' ~ '^[0-9]+$'
 AND (v.decision::jsonb #>> '{DeviceCoverage,Generation}')::numeric <= 9223372036854775807
 AND jsonb_typeof(v.decision::jsonb -> 'CoverageEpoch') = 'string'
 AND v.decision::jsonb ->> 'CoverageEpoch' <> ''
 AND NOT EXISTS (
 SELECT 1 FROM "command-delivery".command_control_verdicts peer
 WHERE peer.tenant_id = v.tenant_id AND peer.device = v.device AND peer.command_id <> v.command_id
 AND peer.placement_epoch = v.placement_epoch AND peer.incarnation = v.incarnation
 AND peer.generation = v.generation AND peer.coverage_epoch = v.coverage_epoch
 AND peer.source_epoch = v.source_epoch AND peer.refresh_after > checked_at
 AND (peer.decision::jsonb -> 'DeviceCoverage' IS DISTINCT FROM v.decision::jsonb -> 'DeviceCoverage'
 OR peer.decision::jsonb ->> 'CoverageEpoch' IS DISTINCT FROM v.decision::jsonb ->> 'CoverageEpoch')
 )
 AND EXISTS (
 SELECT FROM "command-delivery".command_dispatch_gates g
 JOIN "command-delivery".command_dispatch_reservations a USING (tenant_id, incarnation, sequence)
 JOIN "command-delivery".control_activation_identities i USING (tenant_id, incarnation)
 CROSS JOIN LATERAL (SELECT a.attempt::jsonb AS doc) x
 WHERE g.tenant_id = OLD.tenant_id AND g.state = 'OPEN'
 AND (g.epoch,g.revision,g.placement_group,g.placement_epoch,g.cd_erasure_epoch,g.dm_erasure_epoch)
 = (active_epoch,active_revision,i.placement_group,owner_placement,owner_erasure,f.source_epoch)
 AND f.generation >= g.generation AND f.coverage_epoch >= g.coverage_epoch
 AND a.command_id = OLD.id AND a.device = OLD.device_token AND a.state = 'RESERVED'
 AND a.xmin = pg_current_xact_id()::xid AND a.start_before > checked_at
 AND a.winning_nonce = NEW.dispatch_nonce AND x.doc->>'WinningNonce' = NEW.dispatch_nonce
 AND x.doc->>'ReservationID' = a.reservation_id::text
 AND x.doc#>>'{Request,Binding,RequestID}' = a.request_id::text
 AND x.doc#>>'{Request,Binding,GateSequence}' = g.sequence::text
 AND x.doc#>>'{Request,CommandToken}' = OLD.token
 AND x.doc#>>'{Request,PreviousNonce}' = COALESCE(OLD.dispatch_nonce,'')
 AND x.doc->>'PreviousStatus' = OLD.status AND x.doc->>'CommandID' = OLD.id::text
 AND (x.doc->>'CreatedAt')::timestamptz = OLD.created_at
 AND x.doc->>'DeviceToken' = OLD.device_token AND x.doc->>'Point' = OLD.name
 AND x.doc#>>'{Effect,Kind}' = v.kind AND x.doc#>>'{Effect,Stamp,Class}' = v.class
 AND x.doc#>>'{Effect,Stamp,Writer}' = v.writer
 AND x.doc->'PayloadHash' = to_jsonb(ARRAY(SELECT get_byte(sha256(convert_to(COALESCE(OLD.payload::text,''),'UTF8')),n) FROM generate_series(0,31) n))
 AND x.doc#>>'{Admission,Generation}' = f.generation::text
 AND x.doc#>>'{Admission,FloorCoverageEpoch}' = f.coverage_epoch::text
 AND x.doc#>'{Admission,DeviceCoverage}' = v.decision::jsonb->'DeviceCoverage'
 AND x.doc#>>'{Admission,CoverageEpoch}' = v.decision::jsonb->>'CoverageEpoch'
 AND x.doc#>>'{Admission,Result}' = v.decision::jsonb->>'Result'
 AND (x.doc#>>'{Admission,ObservedAt}')::timestamptz = v.read_at
 AND (x.doc->>'StartBefore')::timestamptz = a.start_before
 AND a.start_before <= expires
 FOR UPDATE OF g
 )
 FOR SHARE OF f, v
 ) THEN
 RETURN NEW;
 END IF;
 END IF;
 IF OLD.status = 'SENT' THEN
 RAISE EXCEPTION 'dispatch confirmation requires admission' USING ERRCODE = '40001';
 END IF;
 RETURN NULL;
END;
$_$;
CREATE FUNCTION "command-delivery".seal_usage_commands() RETURNS trigger
 LANGUAGE plpgsql
 AS $$
 BEGIN
 WITH closed AS (
 DELETE FROM "command-delivery".tenant_usage_command_stripes
 WHERE day <= NEW.sealed_through RETURNING tenant_id, day, count
 )
 INSERT INTO "command-delivery".tenant_usage_commands AS totals (tenant_id, day, count)
 SELECT tenant_id, day, sum(count) FROM closed GROUP BY tenant_id, day
 ON CONFLICT (tenant_id, day) DO UPDATE SET count = totals.count + EXCLUDED.count;
 RETURN NEW;
 END;
 $$;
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
CREATE INDEX idx_command_gateway_dispatches_due ON "command-delivery".command_gateway_dispatches USING btree (tenant_id, repeat_at) WHERE (repeat_at IS NOT NULL);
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
CREATE INDEX idx_usage_command_stripes_day ON "command-delivery".tenant_usage_command_stripes USING btree (day);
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
CREATE TABLE "command-delivery".bulk_command_receipts (
 tenant_id character varying(128) NOT NULL,
 source_instance character varying(128) NOT NULL,
 operation_id bigint NOT NULL,
 line_id bigint NOT NULL,
 request_digest character varying(64) NOT NULL,
 device_token character varying(128) NOT NULL,
 command_token character varying(128) NOT NULL,
 refusal_code character varying(64) NOT NULL,
 refusal_detail text NOT NULL,
 created_at timestamp with time zone NOT NULL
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
 origin_class character varying(16),
 planned_device_id bigint,
 planned_unit_generation bigint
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
 decision text NOT NULL,
 activation_epoch bigint,
 policy_revision bigint
);
CREATE TABLE "command-delivery".command_delivery_migrations (
 id character varying(255) NOT NULL
);
CREATE TABLE "command-delivery".command_dispatch_attempts (
 tenant_id character varying(128) NOT NULL,
 command_id bigint NOT NULL,
 dispatch_nonce text NOT NULL,
 route text NOT NULL,
 provenance text NOT NULL,
 recovery_only boolean DEFAULT false NOT NULL,
 CONSTRAINT attempt_nonce CHECK ((dispatch_nonce <> ''::text)),
 CONSTRAINT attempt_route CHECK ((route = 'lwm2m'::text))
);
CREATE TABLE "command-delivery".command_dispatch_gates (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 placement_group integer NOT NULL,
 placement_epoch bigint NOT NULL,
 dm_erasure_epoch bigint NOT NULL,
 cd_erasure_epoch bigint NOT NULL,
 epoch bigint NOT NULL,
 revision bigint NOT NULL,
 sequence bigint NOT NULL,
 state text NOT NULL,
 intent_id text NOT NULL,
 operation_sequence bigint NOT NULL,
 generation bigint NOT NULL,
 coverage_epoch bigint NOT NULL,
 decision_hash bytea,
 CONSTRAINT command_dispatch_gates_cd_erasure_epoch_check CHECK ((cd_erasure_epoch >= 0)),
 CONSTRAINT command_dispatch_gates_check CHECK (((state = 'OPEN'::text) = (intent_id = ''::text))),
 CONSTRAINT command_dispatch_gates_coverage_epoch_check CHECK ((coverage_epoch >= 0)),
 CONSTRAINT command_dispatch_gates_decision_hash_check CHECK ((octet_length(decision_hash) = 32)),
 CONSTRAINT command_dispatch_gates_dm_erasure_epoch_check CHECK ((dm_erasure_epoch >= 0)),
 CONSTRAINT command_dispatch_gates_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT command_dispatch_gates_generation_check CHECK ((generation >= 0)),
 CONSTRAINT command_dispatch_gates_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT command_dispatch_gates_operation_sequence_check CHECK ((operation_sequence >= 0)),
 CONSTRAINT command_dispatch_gates_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT command_dispatch_gates_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT command_dispatch_gates_revision_check CHECK ((revision > 0)),
 CONSTRAINT command_dispatch_gates_sequence_check CHECK ((sequence > 0)),
 CONSTRAINT command_dispatch_gates_state_check CHECK ((state = ANY (ARRAY['OPEN'::text, 'SEALED'::text, 'DRAINED'::text]))),
 CONSTRAINT command_dispatch_gates_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "command-delivery".command_dispatch_reservations (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 request_id uuid NOT NULL,
 reservation_id uuid NOT NULL,
 winning_nonce text NOT NULL,
 sequence bigint NOT NULL,
 command_id bigint NOT NULL,
 device text NOT NULL,
 attempt text NOT NULL,
 original text NOT NULL,
 state text NOT NULL,
 start_before timestamp with time zone NOT NULL,
 send_hash bytea,
 rejected boolean DEFAULT false NOT NULL,
 CONSTRAINT command_dispatch_reservations_check CHECK ((reservation_id <> request_id)),
 CONSTRAINT command_dispatch_reservations_command_id_check CHECK ((command_id > 0)),
 CONSTRAINT command_dispatch_reservations_device_check CHECK ((device <> ''::text)),
 CONSTRAINT command_dispatch_reservations_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT command_dispatch_reservations_send_hash_check CHECK ((octet_length(send_hash) = 32)),
 CONSTRAINT command_dispatch_reservations_sequence_check CHECK ((sequence > 0)),
 CONSTRAINT command_dispatch_reservations_start_before_check CHECK (isfinite(start_before)),
 CONSTRAINT command_dispatch_reservations_state_check CHECK ((state = ANY (ARRAY['RESERVED'::text, 'IN_FLIGHT'::text, 'UNKNOWN'::text, 'NOT_SENT'::text, 'HANDED_OFF'::text]))),
 CONSTRAINT command_dispatch_reservations_tenant_id_check CHECK (((tenant_id)::text <> ''::text)),
 CONSTRAINT command_dispatch_reservations_winning_nonce_check CHECK ((winning_nonce <> ''::text)),
 CONSTRAINT dispatch_rejected_send CHECK (((NOT rejected) OR ((state = 'NOT_SENT'::text) AND (send_hash IS NOT NULL))))
);
CREATE TABLE "command-delivery".command_gateway_dispatches (
 tenant_id character varying(128) NOT NULL,
 command_id bigint NOT NULL,
 dispatch_nonce text NOT NULL,
 gateway character varying(128) NOT NULL,
 store_id character varying(36) NOT NULL,
 device_id bigint NOT NULL,
 first_sent_at timestamp with time zone NOT NULL,
 repeats bigint DEFAULT 0 NOT NULL,
 repeat_at timestamp with time zone
);
CREATE TABLE "command-delivery".command_shadow_boots (
 boot_id text NOT NULL,
 pod_name text NOT NULL,
 pod_uid text NOT NULL,
 node_name text NOT NULL,
 release text NOT NULL,
 process_key_id text NOT NULL,
 started_at timestamp with time zone NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT shadow_instance_only CHECK ((tenant_id IS NULL)),
 CONSTRAINT shadow_process_key CHECK ((process_key_id = boot_id))
);
CREATE TABLE "command-delivery".command_shadow_brokers (
 boot_id text NOT NULL,
 generation text NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT command_shadow_brokers_generation_check CHECK ((generation <> ''::text)),
 CONSTRAINT command_shadow_brokers_tenant_id_check CHECK ((tenant_id IS NULL))
);
CREATE TABLE "command-delivery".command_shadow_observations (
 boot_id text NOT NULL,
 registration text NOT NULL,
 state text NOT NULL,
 look_id text NOT NULL,
 began_at timestamp with time zone NOT NULL,
 first_at timestamp with time zone,
 first_look text NOT NULL,
 observed_at timestamp with time zone,
 second_look text NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT shadow_observation_instance CHECK ((tenant_id IS NULL))
);
CREATE TABLE "command-delivery".command_shadow_publishers (
 boot_id text NOT NULL,
 pod_uid text NOT NULL,
 node_uid text NOT NULL,
 container_id text NOT NULL,
 container_started_at timestamp with time zone NOT NULL,
 process_started_at timestamp with time zone NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT shadow_publisher_instance CHECK ((tenant_id IS NULL))
);
CREATE TABLE "command-delivery".command_units (
 tenant_id character varying(128) NOT NULL,
 command_id bigint NOT NULL,
 unit_generation bigint,
 closure_reason character varying(32),
 closing_operation character varying(36),
 scope_anchors text[],
 reissued_from_id bigint,
 CONSTRAINT command_units_unit_generation_check CHECK ((unit_generation >= 0))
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
CREATE TABLE "command-delivery".control_activation_aborts (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 epoch bigint NOT NULL,
 binding_hash bytea NOT NULL,
 request_id character varying(128) NOT NULL,
 "authorization" bytea NOT NULL,
 CONSTRAINT control_activation_aborts_authorization_check CHECK (((octet_length("authorization") >= 1) AND (octet_length("authorization") <= 65536))),
 CONSTRAINT control_activation_aborts_binding_hash_check CHECK ((octet_length(binding_hash) = 32)),
 CONSTRAINT control_activation_aborts_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_activation_aborts_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_activation_aborts_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT control_activation_aborts_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "command-delivery".control_activation_identities (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 placement_group integer NOT NULL,
 placement_epoch bigint NOT NULL,
 erasure_epoch bigint NOT NULL,
 epoch bigint NOT NULL,
 revision bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 target character varying(16) NOT NULL,
 binding_hash bytea NOT NULL,
 state character varying(16) NOT NULL,
 prepared_at timestamp with time zone NOT NULL,
 committed_at timestamp with time zone,
 released_at timestamp with time zone,
 CONSTRAINT control_activation_identities_binding_hash_check CHECK ((octet_length(binding_hash) = 32)),
 CONSTRAINT control_activation_identities_check CHECK ((((state)::text = ANY ((ARRAY['COMMITTED'::character varying, 'RELEASED'::character varying])::text[])) = (committed_at IS NOT NULL))),
 CONSTRAINT control_activation_identities_check1 CHECK ((((state)::text = 'RELEASED'::text) = (released_at IS NOT NULL))),
 CONSTRAINT control_activation_identities_check2 CHECK (((committed_at IS NULL) OR (isfinite(committed_at) AND (committed_at >= prepared_at)))),
 CONSTRAINT control_activation_identities_check3 CHECK (((released_at IS NULL) OR (isfinite(released_at) AND (released_at >= committed_at)))),
 CONSTRAINT control_activation_identities_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_activation_identities_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_activation_identities_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_activation_identities_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT control_activation_identities_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT control_activation_identities_prepared_at_check CHECK (isfinite(prepared_at)),
 CONSTRAINT control_activation_identities_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT control_activation_identities_revision_check CHECK ((revision > 0)),
 CONSTRAINT control_activation_identities_state_check CHECK (((state)::text = ANY ((ARRAY['PREPARED'::character varying, 'COMMITTED'::character varying, 'RELEASED'::character varying])::text[]))),
 CONSTRAINT control_activation_identities_target_check CHECK (((target)::text = ANY ((ARRAY['SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))),
 CONSTRAINT control_activation_identities_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "command-delivery".control_activation_releases (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 placement_group integer NOT NULL,
 placement_epoch bigint NOT NULL,
 erasure_epoch bigint NOT NULL,
 epoch bigint NOT NULL,
 revision bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 target character varying(16) NOT NULL,
 binding_hash bytea NOT NULL,
 release_hash bytea NOT NULL,
 "authorization" bytea NOT NULL,
 released_at timestamp with time zone NOT NULL,
 CONSTRAINT control_activation_releases_authorization_check CHECK (((octet_length("authorization") >= 1) AND (octet_length("authorization") <= 65536))),
 CONSTRAINT control_activation_releases_binding_hash_check CHECK ((octet_length(binding_hash) = 32)),
 CONSTRAINT control_activation_releases_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_activation_releases_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_activation_releases_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_activation_releases_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT control_activation_releases_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT control_activation_releases_release_hash_check CHECK ((octet_length(release_hash) = 32)),
 CONSTRAINT control_activation_releases_released_at_check CHECK (isfinite(released_at)),
 CONSTRAINT control_activation_releases_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT control_activation_releases_revision_check CHECK ((revision > 0)),
 CONSTRAINT control_activation_releases_target_check CHECK (((target)::text = ANY ((ARRAY['SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))),
 CONSTRAINT control_activation_releases_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "command-delivery".control_activation_rounds (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 epoch bigint NOT NULL,
 proof_round bigint NOT NULL,
 request_id character varying(128) NOT NULL,
 census_hash bytea NOT NULL,
 manifest bytea NOT NULL,
 CONSTRAINT control_activation_rounds_census_hash_check CHECK ((octet_length(census_hash) = 32)),
 CONSTRAINT control_activation_rounds_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_activation_rounds_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_activation_rounds_manifest_check CHECK (((octet_length(manifest) >= 1) AND (octet_length(manifest) <= 65536))),
 CONSTRAINT control_activation_rounds_proof_round_check CHECK ((proof_round > 0)),
 CONSTRAINT control_activation_rounds_request_id_check CHECK ((length(btrim((request_id)::text)) > 0)),
 CONSTRAINT control_activation_rounds_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "command-delivery".control_activation_stages (
 tenant_id character varying(128) NOT NULL,
 prepared_epoch bigint NOT NULL,
 prepared_revision bigint NOT NULL,
 CONSTRAINT control_prepared_stamp CHECK (((prepared_epoch > 0) AND (prepared_revision > 0)))
);
CREATE TABLE "command-delivery".control_activation_undo (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 epoch bigint NOT NULL,
 binding_hash bytea NOT NULL,
 previous bytea NOT NULL,
 previous_hash bytea NOT NULL,
 CONSTRAINT control_activation_undo_binding_hash_check CHECK ((octet_length(binding_hash) = 32)),
 CONSTRAINT control_activation_undo_check CHECK ((previous_hash = sha256(previous))),
 CONSTRAINT control_activation_undo_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_activation_undo_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_activation_undo_previous_check CHECK (((octet_length(previous) >= 1) AND (octet_length(previous) <= 65536))),
 CONSTRAINT control_activation_undo_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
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
 activation_epoch bigint,
 CONSTRAINT control_admission_policies_effective_check CHECK (((effective)::text = ANY ((ARRAY['SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))),
 CONSTRAINT control_admission_policies_requested_check CHECK (((requested)::text = ANY ((ARRAY['INHERIT'::character varying, 'SHADOW'::character varying, 'ENFORCE'::character varying])::text[]))),
 CONSTRAINT control_admission_policies_revision_check CHECK ((revision >= 0)),
 CONSTRAINT control_policy_stamp_v20 CHECK (((((effective)::text = 'SHADOW'::text) AND ((requested)::text = ANY ((ARRAY['INHERIT'::character varying, 'SHADOW'::character varying])::text[])) AND (activation_epoch IS NULL) AND (revision >= 0)) OR (((effective)::text = 'ENFORCE'::text) AND ((requested)::text = 'ENFORCE'::text) AND (activation_epoch IS NOT NULL) AND (activation_epoch > 0) AND (revision > 0))))
);
CREATE TABLE "command-delivery".control_budget_scopes (
 tenant_id character varying(128) NOT NULL,
 scope character varying(128) NOT NULL,
 leases text NOT NULL
);
CREATE TABLE "command-delivery".control_delivery_holds (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 epoch bigint NOT NULL,
 binding_hash bytea NOT NULL,
 returned_epoch bigint,
 CONSTRAINT control_delivery_holds_binding_hash_check CHECK ((octet_length(binding_hash) = 32)),
 CONSTRAINT control_delivery_holds_check CHECK ((returned_epoch > epoch)),
 CONSTRAINT control_delivery_holds_epoch_check CHECK ((epoch > 0)),
 CONSTRAINT control_delivery_holds_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_delivery_holds_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "command-delivery".control_external_route_history (
 tenant_id character varying(128) NOT NULL,
 placement_group bigint NOT NULL,
 placement_epoch bigint NOT NULL,
 erasure_epoch bigint NOT NULL,
 state character varying(16) NOT NULL,
 generation bigint NOT NULL,
 CONSTRAINT control_external_route_history_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_external_route_history_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_external_route_history_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT control_external_route_history_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT control_external_route_history_state_check CHECK (((state)::text = ANY ((ARRAY['UNKNOWN'::character varying, 'CLEAN'::character varying, 'EXPOSED'::character varying])::text[]))),
 CONSTRAINT control_external_route_history_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "command-delivery".control_handoff_receipts (
 tenant_id character varying(128) NOT NULL,
 incarnation bigint NOT NULL,
 request_id uuid NOT NULL,
 phase text NOT NULL,
 sequence bigint NOT NULL,
 producer text NOT NULL,
 envelope text NOT NULL,
 digest bytea NOT NULL,
 CONSTRAINT control_handoff_receipts_digest_check CHECK ((octet_length(digest) = 32)),
 CONSTRAINT control_handoff_receipts_envelope_check CHECK ((envelope <> ''::text)),
 CONSTRAINT control_handoff_receipts_incarnation_check CHECK ((incarnation > 0)),
 CONSTRAINT control_handoff_receipts_phase_check CHECK ((phase <> ''::text)),
 CONSTRAINT control_handoff_receipts_producer_check CHECK ((producer <> ''::text)),
 CONSTRAINT control_handoff_receipts_sequence_check CHECK ((sequence > 0)),
 CONSTRAINT control_handoff_receipts_tenant_id_check CHECK (((tenant_id)::text <> ''::text))
);
CREATE TABLE "command-delivery".control_http_pull_exclusions (
 tenant_id character varying(128) NOT NULL,
 route character varying(64) NOT NULL,
 state character varying(16) NOT NULL,
 generation bigint NOT NULL,
 placement_group bigint NOT NULL,
 placement_epoch bigint NOT NULL,
 erasure_epoch bigint NOT NULL,
 closing_at timestamp with time zone NOT NULL,
 closed_at timestamp with time zone,
 reopened_at timestamp with time zone,
 evidence_digest bytea,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 CONSTRAINT control_http_pull_exclusion_closed CHECK (((((state)::text = 'CLOSING'::text) AND (closed_at IS NULL) AND (evidence_digest IS NULL) AND (reopened_at IS NULL)) OR (((state)::text = 'CLOSED'::text) AND (closed_at IS NOT NULL) AND (evidence_digest IS NOT NULL) AND (reopened_at IS NULL) AND (closed_at >= closing_at) AND (octet_length(evidence_digest) = 32)) OR (((state)::text = 'OPEN'::text) AND (reopened_at IS NOT NULL) AND (reopened_at >= closing_at)))),
 CONSTRAINT control_http_pull_exclusions_actor_check CHECK ((length(btrim((actor)::text)) > 0)),
 CONSTRAINT control_http_pull_exclusions_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_http_pull_exclusions_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_http_pull_exclusions_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT control_http_pull_exclusions_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT control_http_pull_exclusions_reason_check CHECK ((length(btrim((reason)::text)) > 0)),
 CONSTRAINT control_http_pull_exclusions_route_check CHECK (((route)::text = 'HTTP_PULL'::text)),
 CONSTRAINT control_http_pull_exclusions_state_check CHECK (((state)::text = ANY ((ARRAY['OPEN'::character varying, 'CLOSING'::character varying, 'CLOSED'::character varying])::text[]))),
 CONSTRAINT control_http_pull_exclusions_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "command-delivery".control_route_exclusions (
 tenant_id character varying(128) NOT NULL,
 route character varying(64) NOT NULL,
 state character varying(16) NOT NULL,
 generation bigint NOT NULL,
 placement_group bigint NOT NULL,
 placement_epoch bigint NOT NULL,
 erasure_epoch bigint NOT NULL,
 closing_at timestamp with time zone NOT NULL,
 closed_at timestamp with time zone,
 reopened_at timestamp with time zone,
 evidence_digest bytea,
 actor character varying(256) NOT NULL,
 reason character varying(1024) NOT NULL,
 CONSTRAINT control_route_exclusion_closed CHECK (((((state)::text = 'CLOSING'::text) AND (closed_at IS NULL) AND (evidence_digest IS NULL) AND (reopened_at IS NULL)) OR (((state)::text = 'CLOSED'::text) AND (closed_at IS NOT NULL) AND (evidence_digest IS NOT NULL) AND (reopened_at IS NULL) AND (closed_at >= closing_at) AND (octet_length(evidence_digest) = 32)) OR (((state)::text = 'OPEN'::text) AND (reopened_at IS NOT NULL) AND (reopened_at >= closing_at)))),
 CONSTRAINT control_route_exclusions_actor_check CHECK ((length(btrim((actor)::text)) > 0)),
 CONSTRAINT control_route_exclusions_erasure_epoch_check CHECK ((erasure_epoch >= 0)),
 CONSTRAINT control_route_exclusions_generation_check CHECK ((generation > 0)),
 CONSTRAINT control_route_exclusions_placement_epoch_check CHECK ((placement_epoch >= 0)),
 CONSTRAINT control_route_exclusions_placement_group_check CHECK ((placement_group >= 0)),
 CONSTRAINT control_route_exclusions_reason_check CHECK ((length(btrim((reason)::text)) > 0)),
 CONSTRAINT control_route_exclusions_route_check CHECK (((route)::text = ANY ((ARRAY['MARK_COMMAND_SENT'::character varying, 'CONFIRM_COMMAND_DISPATCH'::character varying])::text[]))),
 CONSTRAINT control_route_exclusions_state_check CHECK (((state)::text = ANY ((ARRAY['OPEN'::character varying, 'CLOSING'::character varying, 'CLOSED'::character varying])::text[]))),
 CONSTRAINT control_route_exclusions_tenant_id_check CHECK ((length(btrim((tenant_id)::text)) > 0))
);
CREATE TABLE "command-delivery".control_writer_admission (
 singleton boolean NOT NULL,
 minimum_protocol bigint NOT NULL,
 generation bigint NOT NULL,
 raised_at timestamp with time zone,
 tenant_id character varying(128),
 CONSTRAINT control_writer_admission_check CHECK ((((minimum_protocol = 0) = (raised_at IS NULL)) AND ((raised_at IS NULL) OR isfinite(raised_at)))),
 CONSTRAINT control_writer_admission_generation_check CHECK ((generation >= 0)),
 CONSTRAINT control_writer_admission_minimum_protocol_check CHECK ((minimum_protocol >= 0)),
 CONSTRAINT control_writer_admission_singleton_check CHECK (singleton),
 CONSTRAINT control_writer_admission_tenant_id_check CHECK ((tenant_id IS NULL))
);
CREATE TABLE "command-delivery".control_writer_generations (
 role_name name NOT NULL,
 principal oid NOT NULL,
 protocol bigint NOT NULL,
 tenant_id character varying(128),
 CONSTRAINT control_writer_generations_principal_check CHECK ((principal <> (0)::oid)),
 CONSTRAINT control_writer_generations_protocol_check CHECK ((protocol > 0)),
 CONSTRAINT control_writer_generations_role_name_check CHECK ((role_name <> ''::name)),
 CONSTRAINT control_writer_generations_tenant_id_check CHECK ((tenant_id IS NULL))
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
 deleted_incarnation bigint,
 roster_incarnation bigint,
 roster_generation bigint
);
CREATE TABLE "command-delivery".purged_tenants (
 token character varying(128) NOT NULL,
 epoch timestamp with time zone NOT NULL,
 planted_at timestamp with time zone NOT NULL,
 completed_at timestamp with time zone
);
CREATE TABLE "command-delivery".tenant_usage_command_stripes (
 tenant_id character varying(128) NOT NULL,
 day date NOT NULL,
 writer integer NOT NULL,
 count bigint NOT NULL,
 CONSTRAINT tenant_usage_command_stripes_count_check CHECK ((count >= 0))
);
CREATE TABLE "command-delivery".tenant_usage_commands (
 tenant_id character varying(128) NOT NULL,
 day date NOT NULL,
 count bigint NOT NULL,
 CONSTRAINT tenant_usage_commands_count_check CHECK ((count >= 0))
);
CREATE TABLE "command-delivery".unit_admission_gates (
 tenant_id character varying(128) NOT NULL,
 device_id bigint NOT NULL,
 generation bigint DEFAULT 0 NOT NULL,
 operation character varying(36) DEFAULT ''::character varying NOT NULL,
 closed_at timestamp with time zone,
 released_at timestamp with time zone,
 expected bigint DEFAULT 0 NOT NULL
);
CREATE TABLE "command-delivery".usage_command_coverage (
 singleton boolean NOT NULL,
 first_day date NOT NULL,
 sealed_through date,
 drained_through date,
 CONSTRAINT usage_command_coverage_singleton_check CHECK (singleton)
);
CREATE TRIGGER count_usage_commands AFTER INSERT ON "command-delivery".commands REFERENCING NEW TABLE AS usage_admitted_commands FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".count_usage_commands();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_batches FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_control_floors FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_control_verdicts FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_dispatch_gates FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_dispatch_reservations FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_shadow_boots FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".command_shadow_observations FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".commands FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_activation_aborts FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_activation_identities FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_activation_releases FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_activation_rounds FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_activation_stages FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_activation_undo FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_admission_journal FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_admission_policies FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_budget_scopes FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_delivery_holds FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_external_route_history FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_handoff_receipts FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_http_pull_exclusions FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_admit_control_writer BEFORE INSERT OR DELETE OR UPDATE OR TRUNCATE ON "command-delivery".control_route_exclusions FOR EACH STATEMENT WHEN ((to_regclass('"command-delivery".control_writer_floor_raised'::text) IS NOT NULL)) EXECUTE FUNCTION "command-delivery".dc_admit_control_writer();
CREATE TRIGGER dc_change_writer_registration AFTER INSERT OR DELETE OR UPDATE ON "command-delivery".control_writer_generations FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_change_writer_registration();
CREATE TRIGGER dc_enforce_dispatch_control BEFORE INSERT OR UPDATE ON "command-delivery".commands FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control();
CREATE TRIGGER dc_enforce_dispatch_control_v2 BEFORE INSERT OR UPDATE ON "command-delivery".commands FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control_v2();
CREATE TRIGGER dc_keep_brokers BEFORE TRUNCATE ON "command-delivery".command_shadow_brokers FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_pin_brokers();
CREATE TRIGGER dc_lock_dispatch_coverage BEFORE INSERT OR UPDATE ON "command-delivery".command_control_verdicts FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_require_dispatch_control_v2();
CREATE TRIGGER dc_no_truncate_writer_floor BEFORE TRUNCATE ON "command-delivery".control_writer_admission FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_preserve_writer_floor();
CREATE TRIGGER dc_pin_brokers BEFORE INSERT OR DELETE OR UPDATE ON "command-delivery".command_shadow_brokers FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_pin_brokers();
CREATE TRIGGER dc_preserve_writer_floor BEFORE DELETE OR UPDATE ON "command-delivery".control_writer_admission FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_preserve_writer_floor();
CREATE TRIGGER dc_protect_attempt BEFORE DELETE ON "command-delivery".command_dispatch_reservations FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_protect_dispatch();
CREATE TRIGGER dc_protect_gate BEFORE DELETE ON "command-delivery".command_dispatch_gates FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_protect_dispatch();
CREATE TRIGGER dc_protect_publisher BEFORE DELETE OR UPDATE ON "command-delivery".command_shadow_publishers FOR EACH ROW EXECUTE FUNCTION "command-delivery".dc_protect_publisher();
CREATE TRIGGER dc_require_control_batch_enqueue AFTER INSERT ON "command-delivery".command_batches REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_require_control_enqueue();
CREATE TRIGGER dc_require_control_enqueue AFTER INSERT ON "command-delivery".commands REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_require_control_enqueue();
CREATE TRIGGER dc_truncate_writer_registrations BEFORE TRUNCATE ON "command-delivery".control_writer_generations FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".dc_change_writer_registration();
CREATE TRIGGER seal_usage_commands BEFORE UPDATE OF sealed_through ON "command-delivery".usage_command_coverage FOR EACH ROW EXECUTE FUNCTION "command-delivery".seal_usage_commands();
CREATE UNIQUE INDEX dispatch_unresolved_command ON "command-delivery".command_dispatch_reservations USING btree (tenant_id, command_id) WHERE (state = ANY (ARRAY['RESERVED'::text, 'IN_FLIGHT'::text, 'UNKNOWN'::text]));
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
