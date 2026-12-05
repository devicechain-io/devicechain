// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

var fenceSchemaV2 = []string{
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.raise_operations (
		epoch bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
		targets jsonb NOT NULL,
		state text NOT NULL CHECK (state IN ('pending', 'committed', 'aborted'))
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS one_pending_raise
		ON dc_rollout_fence.raise_operations (state) WHERE state = 'pending'`,
	`CREATE TABLE IF NOT EXISTS dc_rollout_fence.write_guards (
		area text NOT NULL CHECK (area <> ''),
		name text NOT NULL CHECK (name <> ''),
		protected_table regclass NOT NULL UNIQUE,
		ack_epoch bigint REFERENCES dc_rollout_fence.raise_operations (epoch),
		PRIMARY KEY (area, name)
	)`,
	readFloorStateSQL,
	guardInstalledSQL,
	registerGuardSQL,
	acknowledgeGuardSQL,
	guardGapsSQL,
	prepareRaiseSQL,
	commitRaiseSQL,
	abortRaiseSQL,
	legacyEvaluateInventorySQL,
}

const readFloorStateSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.read_floor_state(p_instance text)
RETURNS TABLE (area text, level bigint, epoch bigint, target bigint)
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
	SELECT area, coalesce(f.level, 0), coalesce(p.epoch, 0), coalesce(p.target, 0)
	FROM (SELECT f.area, f.level FROM dc_rollout_fence.rollout_protocol_floors AS f
		WHERE f.instance = p_instance) AS f
	FULL JOIN (
		SELECT t.area, o.epoch, t.level::bigint AS target FROM dc_rollout_fence.raise_operations AS o
		CROSS JOIN LATERAL jsonb_each_text(o.targets) AS t(area, level)
		WHERE o.state = 'pending'
	) AS p USING (area)
	WHERE p_instance = current_database()
$fence$`

// Only owner-controlled ordinary tables may be registered. A guard for an
// inherited or partitioned table would also have to cover direct child writes.
const guardInstalledSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.guard_installed(p_area text, p_table oid)
RETURNS boolean
LANGUAGE sql STABLE
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
	SELECT EXISTS (
		SELECT FROM pg_catalog.pg_class AS c
		JOIN pg_catalog.pg_trigger AS t ON t.tgrelid = c.oid
		WHERE c.oid = p_table AND c.relowner = current_user::regrole AND c.relkind = 'r'
			AND c.relpersistence = 'p'
			AND NOT EXISTS (SELECT FROM pg_catalog.pg_inherits WHERE c.oid IN (inhrelid, inhparent))
			AND NOT EXISTS (
				SELECT FROM dc_rollout_fence.writer_generations AS w
				JOIN pg_catalog.pg_roles AS r ON r.oid = w.principal AND r.rolname = w.role_name
				WHERE w.area = p_area AND pg_has_role(r.oid, c.relowner, 'MEMBER')
			)
			AND t.tgname = 'dc_rollout_fence_writer' AND t.tgenabled = 'A'
			AND t.tgtype = 62 AND t.tgqual IS NULL AND t.tgattr::text = '' AND t.tgnargs = 1
			AND t.tgfoid = 'dc_rollout_fence.enforce_writer()'::regprocedure
			AND t.tgargs = convert_to(p_area, current_setting('server_encoding')) || decode('00', 'hex')
	)
$fence$`

const registerGuardSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.register_guard(p_area text, p_name text, p_table regclass)
RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
SET lock_timeout = '250ms'
AS $fence$
BEGIN
	IF coalesce(p_area, '') = '' OR coalesce(p_name, '') = '' OR p_table IS NULL THEN
		RAISE EXCEPTION 'rollout fence: area, guard name and protected table are required';
	END IF;
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || current_database(), 0));
	IF EXISTS (SELECT FROM dc_rollout_fence.write_guards WHERE area = p_area AND name = p_name) THEN
		IF EXISTS (SELECT FROM dc_rollout_fence.write_guards
			WHERE area = p_area AND name = p_name AND protected_table = p_table)
			AND dc_rollout_fence.guard_installed(p_area, p_table) THEN
			RETURN;
		END IF;
		RAISE EXCEPTION 'rollout fence: guard name already registered or guard modified';
	END IF;
	EXECUTE format('CREATE TRIGGER dc_rollout_fence_writer BEFORE INSERT OR UPDATE OR DELETE OR TRUNCATE ON %s'
		' FOR EACH STATEMENT EXECUTE FUNCTION dc_rollout_fence.enforce_writer(%L)', p_table, p_area);
	EXECUTE format('ALTER TABLE %s ENABLE ALWAYS TRIGGER dc_rollout_fence_writer', p_table);
	IF NOT dc_rollout_fence.guard_installed(p_area, p_table) THEN
		RAISE EXCEPTION 'rollout fence: guard requires a permanent owner-controlled table without inheritance';
	END IF;
	INSERT INTO dc_rollout_fence.write_guards (area, name, protected_table) VALUES (p_area, p_name, p_table);
END
$fence$`

const acknowledgeGuardSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.acknowledge_guard(p_epoch bigint, p_area text, p_name text)
RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
SET lock_timeout = '250ms'
AS $fence$
BEGIN
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || current_database(), 0));
	IF NOT EXISTS (SELECT FROM dc_rollout_fence.raise_operations
		WHERE epoch = p_epoch AND state = 'pending' AND targets ? p_area) THEN
		RAISE EXCEPTION 'rollout fence: epoch is not pending for the guard area' USING ERRCODE = 'P0F03';
	END IF;
	UPDATE dc_rollout_fence.write_guards SET ack_epoch = p_epoch
	WHERE area = p_area AND name = p_name
		AND dc_rollout_fence.guard_installed(area, protected_table);
	IF NOT FOUND THEN
		RAISE EXCEPTION 'rollout fence: registered guard is unavailable' USING ERRCODE = 'P0F04';
	END IF;
END
$fence$`

const guardGapsSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.guard_gaps(p_epoch bigint)
RETURNS TABLE (area text, guard text)
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
	SELECT a.area, coalesce(g.name, '')
	FROM dc_rollout_fence.raise_operations AS o
	CROSS JOIN LATERAL jsonb_object_keys(o.targets) AS a(area)
	LEFT JOIN dc_rollout_fence.write_guards AS g ON g.area = a.area
	WHERE o.epoch = p_epoch AND o.state = 'pending'
		AND (g.ack_epoch IS DISTINCT FROM p_epoch OR NOT dc_rollout_fence.guard_installed(g.area, g.protected_table))
	ORDER BY a.area, g.name
$fence$`

const prepareRaiseSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.prepare_raise(
	p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint
)
RETURNS TABLE (epoch bigint, blockers jsonb)
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
SET lock_timeout = '250ms'
AS $fence$
DECLARE
	v_targets jsonb;
BEGIN
	-- Validate the instance, requirements and TTL before filtering committed areas.
	PERFORM dc_rollout_fence.inventory_blockers(p_instance, p_required, p_inventory, p_lifetime);
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || p_instance, 0));
	IF current_setting('transaction_isolation') <> 'read committed' THEN
		RAISE EXCEPTION 'rollout fence prepare requires read committed isolation';
	END IF;
	SELECT coalesce(jsonb_object_agg(r.area, r.level), '{}'::jsonb) INTO p_required
	FROM jsonb_each(p_required) AS r(area, level)
	WHERE NOT EXISTS (SELECT FROM dc_rollout_fence.rollout_protocol_floors AS f
		WHERE f.instance = p_instance AND f.area = r.area AND f.level >= r.level::bigint);
	blockers := '[]'::jsonb;
	IF p_required <> '{}'::jsonb THEN
		SELECT o.epoch, o.targets INTO epoch, v_targets
		FROM dc_rollout_fence.raise_operations AS o WHERE o.state = 'pending';
		IF FOUND THEN
			IF v_targets <> p_required THEN
				RAISE EXCEPTION 'rollout fence: epoch % has different pending targets', epoch USING ERRCODE = 'P0F03';
			END IF;
		ELSE
			blockers := dc_rollout_fence.record_inventory(p_instance, p_required, p_inventory, p_lifetime);
			IF blockers = '[]'::jsonb THEN
				INSERT INTO dc_rollout_fence.raise_operations AS o (targets, state)
				VALUES (p_required, 'pending') RETURNING o.epoch INTO epoch;
				-- The inventory transaction holds all affected area locks. Invalidate
				-- repeatable-read writers that took their snapshot before prepare.
				UPDATE dc_rollout_fence.fence_state SET revision = revision + 1 WHERE p_required ? area;
			END IF;
		END IF;
	END IF;
	epoch := coalesce(epoch, 0);
	RETURN NEXT;
END
$fence$`

const commitRaiseSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.commit_raise(
	p_instance text, p_epoch bigint, p_inventory jsonb, p_lifetime bigint
)
RETURNS jsonb
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
SET lock_timeout = '250ms'
AS $fence$
DECLARE
	v_operation dc_rollout_fence.raise_operations%ROWTYPE;
	v_table text;
	v_blockers jsonb;
BEGIN
	IF p_instance IS DISTINCT FROM current_database()::text OR current_setting('transaction_isolation') <> 'read committed' THEN
		RAISE EXCEPTION 'rollout fence commit requires the instance database and read committed isolation';
	END IF;
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || p_instance, 0));
	SELECT * INTO v_operation FROM dc_rollout_fence.raise_operations WHERE epoch = p_epoch;
	IF NOT FOUND OR v_operation.state = 'aborted' THEN
		RAISE EXCEPTION 'rollout fence: epoch % is unavailable', p_epoch USING ERRCODE = 'P0F03';
	END IF;
	IF v_operation.state = 'committed' THEN
		RETURN '[]'::jsonb;
	END IF;
	-- Keep trigger DDL serialized with commit while permitting ordinary writes
	-- to reach CheckWriter and observe the pending epoch.
	FOR v_table IN
		SELECT format('%I.%I', n.nspname, c.relname)
		FROM dc_rollout_fence.write_guards AS g
		JOIN pg_catalog.pg_class AS c ON c.oid = g.protected_table
		JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
		WHERE v_operation.targets ? g.area ORDER BY g.protected_table
	LOOP
		BEGIN
			EXECUTE format('LOCK TABLE %s IN SHARE UPDATE EXCLUSIVE MODE', v_table);
		EXCEPTION WHEN undefined_table OR invalid_schema_name THEN
			RAISE EXCEPTION 'rollout fence: protected table for epoch % is unavailable', p_epoch USING ERRCODE = 'P0F04';
		END;
	END LOOP;
	IF EXISTS (SELECT FROM dc_rollout_fence.guard_gaps(p_epoch)) THEN
		RAISE EXCEPTION 'rollout fence: guards not acknowledged for epoch %', p_epoch USING ERRCODE = 'P0F04';
	END IF;
	v_blockers := dc_rollout_fence.record_inventory(p_instance, v_operation.targets, p_inventory, p_lifetime);
	IF v_blockers = '[]'::jsonb THEN
		INSERT INTO dc_rollout_fence.rollout_protocol_floors AS f (instance, area, level)
		SELECT p_instance, area, level::bigint FROM jsonb_each_text(v_operation.targets) AS r(area, level)
		ON CONFLICT (instance, area) DO UPDATE SET level = EXCLUDED.level
		WHERE f.level < EXCLUDED.level;
		UPDATE dc_rollout_fence.raise_operations SET state = 'committed' WHERE epoch = p_epoch;
	END IF;
	RETURN v_blockers;
END
$fence$`

const abortRaiseSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.abort_raise(p_epoch bigint)
RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
SET lock_timeout = '250ms'
AS $fence$
DECLARE
	v_targets jsonb;
BEGIN
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || current_database(), 0));
	IF current_setting('transaction_isolation') <> 'read committed' THEN
		RAISE EXCEPTION 'rollout fence abort requires read committed isolation';
	END IF;
	IF EXISTS (SELECT FROM dc_rollout_fence.raise_operations WHERE epoch = p_epoch AND state = 'aborted') THEN
		RETURN;
	END IF;
	UPDATE dc_rollout_fence.raise_operations SET state = 'aborted'
	WHERE epoch = p_epoch AND state = 'pending' RETURNING targets INTO v_targets;
	IF NOT FOUND THEN
		RAISE EXCEPTION 'rollout fence: epoch % is not pending', p_epoch USING ERRCODE = 'P0F03';
	END IF;
	UPDATE dc_rollout_fence.fence_state SET revision = revision + 1 WHERE v_targets ? area;
END
$fence$`

// Older Preview clients must fail for an actual raise. Keep their committed
// no-op and argument validation without providing a way around the epoch.
const legacyEvaluateInventorySQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.evaluate_inventory(
	p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint
)
RETURNS jsonb
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
BEGIN
	PERFORM dc_rollout_fence.inventory_blockers(p_instance, p_required, p_inventory, p_lifetime);
	IF EXISTS (SELECT FROM jsonb_each_text(p_required) AS r(area, level) WHERE NOT EXISTS (
		SELECT FROM dc_rollout_fence.rollout_protocol_floors AS f
		WHERE f.instance = p_instance AND f.area = r.area AND f.level >= r.level::bigint
	)) THEN
		RAISE EXCEPTION 'rollout fence: upgrade dcctl to prepare and commit an epoch' USING ERRCODE = 'P0F03';
	END IF;
	RETURN '[]'::jsonb;
END
$fence$`
