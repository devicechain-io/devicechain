// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

const readFloorsSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.read_floors(p_instance text)
RETURNS TABLE (area text, level bigint)
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
	SELECT f.area, f.level
	FROM dc_rollout_fence.rollout_protocol_floors AS f
	WHERE f.instance = p_instance AND p_instance = current_database()
$fence$`

const checkWriterSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.check_writer(p_area text)
RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
DECLARE
	v_instance text;
	v_level bigint;
	v_floor bigint;
BEGIN
	-- A raise updates this row in the same transaction as the floors. It
	-- waits for admitted writers, and an older repeatable-read snapshot
	-- receives a serialization failure when it tries to lock the new row.
	SELECT instance INTO v_instance
	FROM dc_rollout_fence.fence_state WHERE singleton FOR SHARE;
	IF v_instance IS DISTINCT FROM current_database()::text THEN
		RAISE EXCEPTION 'rollout fence state is unavailable' USING ERRCODE = 'P0F01';
	END IF;

	SELECT w.protocol INTO v_level FROM dc_rollout_fence.writer_generations AS w
	JOIN pg_catalog.pg_roles AS r ON r.oid = w.principal AND r.rolname = w.role_name
	WHERE w.area = p_area AND r.rolname = session_user;
	SELECT coalesce((
		SELECT level FROM dc_rollout_fence.rollout_protocol_floors
		WHERE instance = v_instance AND area = p_area
	), 0) INTO v_floor;
	IF v_level IS NULL OR v_level < v_floor THEN
		RAISE EXCEPTION 'authenticated writer generation is below the floor for %', p_area
			USING ERRCODE = 'P0F01';
	END IF;
END
$fence$`

// A feature's schema owner can attach this function to a protected table in
// a BEFORE STATEMENT trigger with the area fixed in the trigger definition.
// This enforces the same check on raw writes from legacy sessions.
const enforceWriterSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.enforce_writer()
RETURNS trigger
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
BEGIN
	PERFORM dc_rollout_fence.check_writer(TG_ARGV[0]);
	RETURN NULL;
END
$fence$`

const preserveFloorSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.preserve_floor()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
BEGIN
	IF TG_OP = 'UPDATE' THEN
		IF NEW.instance = OLD.instance AND NEW.area = OLD.area AND NEW.level >= OLD.level THEN
			RETURN NEW;
		END IF;
	END IF;
	RAISE EXCEPTION 'committed rollout fence floors cannot be removed or lowered'
		USING ERRCODE = 'P0F02';
END
$fence$`

const advertiseSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.advertise(
	p_instance text, p_area text, p_pod text, p_incarnation text, p_digest text, p_level bigint, p_register boolean
)
RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
DECLARE
	v_now bigint;
BEGIN
	IF p_instance IS DISTINCT FROM current_database()::text
		OR coalesce(p_area, '') = '' OR coalesce(p_pod, '') = '' OR coalesce(p_incarnation, '') = ''
		OR coalesce(p_digest, '') !~ '^sha256:[0-9a-f]{64}$' OR coalesce(p_level, 0) <= 0
		OR p_register IS NULL THEN
		RAISE EXCEPTION 'invalid rollout fence advertisement';
	END IF;
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || p_instance, 0));
	v_now := floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint;
	IF p_register THEN
		INSERT INTO dc_rollout_fence.rollout_protocol_advertisements AS a
			(instance, area, pod_uid, incarnation, image_digest, level, last_seen, trusted)
		VALUES (p_instance, p_area, p_pod, p_incarnation, p_digest, p_level, v_now, true)
		ON CONFLICT (instance, area, pod_uid, incarnation) DO UPDATE
			SET image_digest = EXCLUDED.image_digest, level = EXCLUDED.level,
				last_seen = EXCLUDED.last_seen, trusted = true
		WHERE NOT a.drain_trusted
			AND (NOT a.trusted OR (a.image_digest = p_digest AND a.level = p_level));
	ELSE
		UPDATE dc_rollout_fence.rollout_protocol_advertisements AS a SET last_seen = v_now
		WHERE a.instance = p_instance AND a.area = p_area AND a.pod_uid = p_pod
			AND a.incarnation = p_incarnation AND a.trusted
			AND a.image_digest = p_digest AND a.level = p_level;
	END IF;
	IF NOT FOUND THEN
		RAISE EXCEPTION 'incarnation has no matching rollout fence registration';
	END IF;
END
$fence$`

// The authenticated control principal supplies the observed inventory. The database
// independently joins it with registration and drain history and decides whether to raise.
const evaluateInventorySQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.evaluate_inventory(
	p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint, p_raise boolean
)
RETURNS jsonb
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
DECLARE
	v_now bigint;
	v_cutoff bigint;
	v_blockers jsonb[];
BEGIN
	IF p_instance IS DISTINCT FROM current_database()::text
		OR coalesce(jsonb_typeof(p_required), '') <> 'object' OR p_required = '{}'::jsonb
		OR coalesce(jsonb_typeof(p_inventory), '') <> 'array'
		OR coalesce(p_lifetime, 0) <= 0 OR p_raise IS NULL
		OR EXISTS (SELECT FROM jsonb_each_text(p_required) AS r(area, level)
			WHERE area = '' OR coalesce(level::bigint, 0) <= 0) THEN
		RAISE EXCEPTION 'invalid rollout fence inventory or requirements';
	END IF;
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || p_instance, 0));
	IF current_setting('transaction_isolation') <> 'read committed' THEN
		RAISE EXCEPTION 'rollout fence inventory requires read committed isolation';
	END IF;
	IF p_raise AND EXISTS (
		SELECT FROM dc_rollout_fence.rollout_protocol_floors AS f
		JOIN jsonb_each_text(p_required) AS r(area, level) ON r.area = f.area
		WHERE f.instance = p_instance AND f.level > r.level::bigint
	) THEN
		RAISE EXCEPTION 'committed rollout fence floor cannot be lowered' USING ERRCODE = 'P0F02';
	END IF;
	IF p_raise THEN
		PERFORM FROM dc_rollout_fence.fence_state
		WHERE singleton AND instance = p_instance FOR UPDATE;
		IF NOT FOUND THEN
			RAISE EXCEPTION 'rollout fence state is unavailable';
		END IF;
	END IF;

	v_now := floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint;
	v_cutoff := v_now - p_lifetime;
	INSERT INTO dc_rollout_fence.rollout_protocol_advertisements AS a
		(instance, area, pod_uid, incarnation, image_digest, level, last_seen, drain_trusted)
	SELECT p_instance, p."Area", p."PodUID", p."Incarnation",
		CASE WHEN p."State" = 3 THEN 'drained' ELSE '' END, 1, 1, p."State" = 3
	FROM jsonb_to_recordset(p_inventory)
		AS p("Area" text, "PodUID" text, "Incarnation" text, "State" integer)
	WHERE p_required ? p."Area" AND (p."State" <> 0 OR p."Incarnation" <> '')
	ON CONFLICT (instance, area, pod_uid, incarnation) DO UPDATE
		SET image_digest = 'drained', drain_trusted = true
		WHERE EXCLUDED.drain_trusted;

	WITH required AS (
		SELECT area, level::bigint AS level FROM jsonb_each_text(p_required) AS r(area, level)
	), observed AS (
		SELECT p."Area" AS area, p."PodUID" AS pod_uid, p."Incarnation" AS incarnation,
			p."ImageDigest" AS digest, p."State" AS state, r.level
		FROM jsonb_to_recordset(p_inventory)
			AS p("Area" text, "PodUID" text, "Incarnation" text, "ImageDigest" text, "State" integer)
		JOIN required AS r ON r.area = p."Area"
	), ads AS (
		SELECT a.* FROM dc_rollout_fence.rollout_protocol_advertisements AS a
		JOIN required AS r ON r.area = a.area
		WHERE a.instance = p_instance
	), blockers AS (
		SELECT p.area, p.pod_uid, p.incarnation,
			CASE
				WHEN p.state = 3 AND a.last_seen <> 1 AND a.last_seen > v_cutoff
					THEN 'departed or unobserved process still has a recent advertisement'
				WHEN p.state = 3 THEN NULL
				WHEN p.state IS DISTINCT FROM 1 THEN 'process is not running'
				WHEN p.pod_uid IS NULL OR p.pod_uid = '' OR p.incarnation IS NULL OR p.incarnation = ''
					OR a.trusted IS DISTINCT FROM true OR a.image_digest IN ('', 'drained')
					THEN 'missing advertisement'
				WHEN a.last_seen <= v_cutoff OR a.last_seen > v_now THEN 'stale advertisement'
				WHEN a.image_digest IS DISTINCT FROM p.digest THEN 'running image differs from advertisement'
				WHEN a.level < p.level THEN 'protocol below required level'
			END AS reason
		FROM observed AS p LEFT JOIN ads AS a USING (area, pod_uid, incarnation)
		UNION ALL
		SELECT a.area, a.pod_uid, a.incarnation,
			CASE
				WHEN a.last_seen <> 1 AND a.last_seen > v_cutoff
					THEN 'departed or unobserved process still has a recent advertisement'
				WHEN NOT a.drain_trusted THEN 'previously observed process has no recorded drain'
			END
		FROM ads AS a
		WHERE NOT EXISTS (
			SELECT FROM observed AS p
			WHERE (p.area, p.pod_uid, p.incarnation) = (a.area, a.pod_uid, a.incarnation)
		)
		UNION ALL
		SELECT r.area, '', '', 'no observed process'
		FROM required AS r
		WHERE NOT EXISTS (SELECT FROM observed AS p WHERE p.area = r.area AND p.state <> 3)
	)
	SELECT coalesce(array_agg(jsonb_build_object(
		'Area', area, 'PodUID', pod_uid, 'Incarnation', incarnation, 'Reason', reason
	) ORDER BY area, pod_uid, incarnation, reason), ARRAY[]::jsonb[])
	INTO v_blockers FROM blockers WHERE reason IS NOT NULL;

	IF cardinality(v_blockers) = 0 AND p_raise THEN
		-- The writer's FOR SHARE lock keeps the floor stable through its commit.
		UPDATE dc_rollout_fence.fence_state SET revision = revision + 1
		WHERE singleton AND instance = p_instance;
		INSERT INTO dc_rollout_fence.rollout_protocol_floors AS f (instance, area, level)
		SELECT p_instance, area, level::bigint FROM jsonb_each_text(p_required) AS r(area, level)
		ON CONFLICT (instance, area) DO UPDATE SET level = EXCLUDED.level
		WHERE f.level < EXCLUDED.level;
	END IF;
	RETURN to_jsonb(v_blockers);
END
$fence$`
