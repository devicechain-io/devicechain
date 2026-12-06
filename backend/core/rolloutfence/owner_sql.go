// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import "fmt"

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
	v_level bigint;
	v_floor bigint;
BEGIN
	-- A raise updates this row in the same transaction as the floors. It
	-- waits for admitted writers, and an older repeatable-read snapshot
	-- receives a serialization failure when it tries to lock the new row.
	PERFORM
	FROM dc_rollout_fence.fence_state WHERE area = p_area FOR SHARE;
	IF NOT FOUND THEN
		RAISE EXCEPTION 'rollout fence state is unavailable' USING ERRCODE = 'P0F01';
	END IF;
	IF EXISTS (SELECT FROM dc_rollout_fence.raise_operations WHERE state = 'pending' AND targets ? p_area) THEN
		RAISE EXCEPTION 'rollout fence raise is pending for %', p_area USING ERRCODE = 'P0F05';
	END IF;

	SELECT w.protocol INTO v_level FROM dc_rollout_fence.writer_generations AS w
	JOIN pg_catalog.pg_roles AS r ON r.oid = w.principal AND r.rolname = w.role_name
	WHERE w.area = p_area AND r.rolname = session_user;
	SELECT coalesce((
		SELECT level FROM dc_rollout_fence.rollout_protocol_floors
		WHERE instance = current_database() AND area = p_area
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

// Register the area's lock row before any transactions can use that generation.
const seedWriterAreaSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.seed_writer_area()
RETURNS trigger
LANGUAGE plpgsql
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
BEGIN
	INSERT INTO dc_rollout_fence.fence_state (area) VALUES (NEW.area)
	ON CONFLICT (area) DO NOTHING;
	RETURN NEW;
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
		IF NEW.instance IS DISTINCT FROM OLD.instance OR NEW.area IS DISTINCT FROM OLD.area
			OR NEW.level < OLD.level THEN
			RAISE EXCEPTION 'committed rollout fence floors cannot be removed or lowered'
				USING ERRCODE = 'P0F02';
		END IF;
		IF NEW.level = OLD.level THEN
			RETURN NEW;
		END IF;
	ELSIF TG_OP <> 'INSERT' THEN
		RAISE EXCEPTION 'committed rollout fence floors cannot be removed or lowered'
			USING ERRCODE = 'P0F02';
	END IF;

	INSERT INTO dc_rollout_fence.fence_state AS s (area, revision)
	VALUES (NEW.area, 1)
	ON CONFLICT (area) DO UPDATE SET revision = s.revision + 1;
	RETURN NEW;
END
$fence$`

const advertiseSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.advertise(
	p_instance text, p_area text, p_pod text, p_pod_name text, p_incarnation text, p_digest text, p_level bigint, p_register boolean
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
		OR coalesce(p_pod_name, '') = ''
		OR coalesce(p_digest, '') !~ '^sha256:[0-9a-f]{64}$' OR coalesce(p_level, 0) <= 0
		OR p_register IS NULL THEN
		RAISE EXCEPTION 'invalid rollout fence advertisement';
	END IF;
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || p_instance, 0));
	v_now := floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint;
	IF p_register THEN
		INSERT INTO dc_rollout_fence.rollout_protocol_advertisements AS a
			(instance, area, pod_uid, pod_name, incarnation, image_digest, level, last_seen, trusted)
		VALUES (p_instance, p_area, p_pod, p_pod_name, p_incarnation, p_digest, p_level, v_now, true)
		ON CONFLICT (instance, area, pod_uid, incarnation) DO UPDATE
			SET pod_name = EXCLUDED.pod_name, image_digest = EXCLUDED.image_digest, level = EXCLUDED.level,
				last_seen = EXCLUDED.last_seen, trusted = true
		WHERE NOT a.drain_trusted AND (a.pod_name = '' OR a.pod_name = p_pod_name)
			AND (NOT a.trusted OR (a.image_digest = p_digest AND a.level = p_level));
	ELSE
		UPDATE dc_rollout_fence.rollout_protocol_advertisements AS a SET last_seen = v_now, pod_name = p_pod_name
		WHERE a.instance = p_instance AND a.area = p_area AND a.pod_uid = p_pod
			AND a.incarnation = p_incarnation AND a.trusted AND NOT a.drain_trusted
			AND (a.pod_name = '' OR a.pod_name = p_pod_name)
			AND a.image_digest = p_digest AND a.level = p_level;
	END IF;
	IF NOT FOUND THEN
		RAISE EXCEPTION 'incarnation has no matching rollout fence registration';
	END IF;
END
$fence$`

// Evidence is available only to the fence operator, through a read-only routine.
const readEvidenceSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.read_evidence(p_instance text, p_areas jsonb)
RETURNS TABLE (area text, pod_uid text, pod_name text, incarnation text, image_digest text,
	level bigint, last_seen_millis bigint, drained boolean)
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
	SELECT a.area, a.pod_uid, a.pod_name, a.incarnation,
		CASE WHEN a.trusted AND a.image_digest <> 'drained' THEN a.image_digest ELSE '' END,
		CASE WHEN a.trusted THEN a.level ELSE 0 END,
		CASE WHEN a.trusted THEN a.last_seen ELSE 0 END,
		a.drain_trusted
	FROM dc_rollout_fence.rollout_protocol_advertisements AS a
	WHERE a.instance = p_instance AND p_instance = current_database() AND p_areas ? a.area
$fence$`

// Keep the existing entry point for older Preview operators and SQL validation.
const legacyInventoryBlockersSQL = `
CREATE OR REPLACE FUNCTION dc_rollout_fence.inventory_blockers(
	p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint
)
RETURNS jsonb
LANGUAGE sql STABLE SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
	SELECT dc_rollout_fence.inventory_blockers_at(p_instance, p_required, p_inventory, p_lifetime,
		floor(extract(epoch FROM transaction_timestamp()) * 1000)::bigint)
$fence$`

// Both the read-only snapshot and the locked write path supply their clock.
// Render Go's state and reason constants into the SQL used by both paths.
var inventoryBlockersSQL = fmt.Sprintf(`
CREATE OR REPLACE FUNCTION dc_rollout_fence.inventory_blockers_at(
	p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint, p_now bigint
)
RETURNS jsonb
LANGUAGE plpgsql STABLE SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
AS $fence$
DECLARE
	v_cutoff bigint;
	v_drain_cutoff bigint;
	v_blockers jsonb;
BEGIN
	IF p_instance IS DISTINCT FROM current_database()::text
		OR coalesce(jsonb_typeof(p_required), '') <> 'object' OR p_required = '{}'::jsonb
		OR coalesce(jsonb_typeof(p_inventory), '') <> 'array'
		OR p_lifetime IS DISTINCT FROM %[15]d
		OR coalesce(p_now, 0) <= 0
		OR EXISTS (SELECT FROM jsonb_each_text(p_required) AS r(area, level)
			WHERE area = '' OR coalesce(level::bigint, 0) <= 0) THEN
		RAISE EXCEPTION 'invalid rollout fence inventory or requirements';
	END IF;
	v_cutoff := p_now - p_lifetime;
	v_drain_cutoff := v_cutoff - p_lifetime;
	WITH required AS (
		SELECT area, level::bigint AS level FROM jsonb_each_text(p_required) AS r(area, level)
	), observed AS (
		SELECT p."Area" AS area, p."PodUID" AS pod_uid, p."PodName" AS pod_name, p."Incarnation" AS incarnation,
			p."ImageDigest" AS digest, p."State" AS state
		FROM jsonb_to_recordset(p_inventory)
			AS p("Area" text, "PodUID" text, "PodName" text, "Incarnation" text, "ImageDigest" text, "State" integer)
	), ads AS (
		SELECT a.* FROM dc_rollout_fence.rollout_protocol_advertisements AS a
		JOIN required AS r ON r.area = a.area
		WHERE a.instance = p_instance
	), blockers AS (
		SELECT p.area, p.pod_uid, p.incarnation,
			CASE
				WHEN p.state IN (%[1]d, %[16]d) THEN CASE
					WHEN coalesce(p.pod_name, '') = '' OR a.pod_name IS DISTINCT FROM p.pod_name
						OR EXISTS (SELECT FROM observed AS live WHERE live.pod_uid = p.pod_uid
							AND live.state NOT IN (%[1]d, %[16]d)
							AND (p.state = %[1]d OR coalesce(live.incarnation, '') IN ('', p.incarnation)))
						THEN '%[4]s'
					WHEN NOT a.drain_trusted AND a.last_seen >= v_drain_cutoff THEN '%[5]s'
				END
				WHEN p.state = %[13]d THEN '%[14]s'
				WHEN p.state = %[2]d THEN '%[6]s'
				WHEN p.state IS DISTINCT FROM %[3]d THEN '%[7]s'
				WHEN p.pod_uid IS NULL OR p.pod_uid = '' OR p.incarnation IS NULL OR p.incarnation = ''
					OR a.trusted IS DISTINCT FROM true OR a.drain_trusted OR a.image_digest IN ('', 'drained')
					THEN '%[8]s'
				WHEN a.last_seen <= v_cutoff OR a.last_seen > p_now THEN '%[9]s'
				WHEN a.image_digest IS DISTINCT FROM p.digest THEN '%[10]s'
				WHEN a.level < r.level THEN '%[11]s'
			END AS reason
		FROM observed AS p LEFT JOIN ads AS a USING (area, pod_uid, incarnation)
		JOIN required AS r ON r.area = p.area
		UNION ALL
		SELECT a.area, a.pod_uid, a.incarnation,
			CASE
				WHEN a.trusted AND a.last_seen > v_cutoff THEN '%[5]s'
				ELSE '%[4]s'
			END
		FROM ads AS a
		WHERE NOT a.drain_trusted AND NOT EXISTS (
			SELECT FROM observed AS p
			WHERE (p.area, p.pod_uid, p.incarnation) = (a.area, a.pod_uid, a.incarnation)
		)
		UNION ALL
		SELECT r.area, '', '', '%[12]s'
		FROM required AS r
		WHERE NOT EXISTS (SELECT FROM observed AS p WHERE p.area = r.area AND p.state NOT IN (%[1]d, %[16]d))
	)
	SELECT coalesce(jsonb_agg(jsonb_build_object(
		'Area', area, 'PodUID', pod_uid, 'Incarnation', incarnation, 'Reason', reason
	) ORDER BY area, pod_uid, incarnation, reason), '[]'::jsonb)
	INTO v_blockers FROM blockers WHERE reason IS NOT NULL;

	RETURN v_blockers;
END
$fence$`, Departed, UnknownController, Running, UnconfirmedDeparture, UnexpiredDeparture,
	UnrecognizedOwner, ProcessNotRunning, MissingAdvertisement, StaleAdvertisement, ChangedImage,
	ProtocolTooLow, NoObservedProcess, ActiveJob, JobStillActive, DefaultHeartbeatLifetime.Milliseconds(), ContainerExited)

// Both raise phases record inventory under the instance and area locks.
var recordInventorySQL = fmt.Sprintf(`
CREATE OR REPLACE FUNCTION dc_rollout_fence.record_inventory(
	p_instance text, p_required jsonb, p_inventory jsonb, p_lifetime bigint
)
RETURNS jsonb
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = pg_catalog, dc_rollout_fence, pg_temp
SET lock_timeout = '250ms'
AS $fence$
DECLARE
	v_now bigint;
BEGIN
	IF p_instance IS DISTINCT FROM current_database()::text
		OR coalesce(jsonb_typeof(p_required), '') <> 'object' OR p_required = '{}'::jsonb
		OR coalesce(jsonb_typeof(p_inventory), '') <> 'array'
		OR p_lifetime IS DISTINCT FROM %[7]d
		OR EXISTS (SELECT FROM jsonb_each_text(p_required) AS r(area, level)
			WHERE area = '' OR coalesce(level::bigint, 0) <= 0) THEN
		RAISE EXCEPTION 'invalid rollout fence inventory or requirements';
	END IF;
	PERFORM pg_advisory_xact_lock(hashtextextended('devicechain/rollout-fence/' || p_instance, 0));
	IF current_setting('transaction_isolation') <> 'read committed' THEN
		RAISE EXCEPTION 'rollout fence inventory requires read committed isolation';
	END IF;

	IF EXISTS (
		SELECT FROM jsonb_to_recordset(p_inventory) AS p("State" integer)
		WHERE p."State" IS NULL OR p."State" NOT IN (%[1]d, %[2]d, %[3]d, %[4]d, %[5]d, %[6]d, %[8]d)
	) THEN
		RAISE EXCEPTION 'invalid rollout fence process state';
	END IF;

	INSERT INTO dc_rollout_fence.fence_state (area)
	SELECT area FROM jsonb_object_keys(p_required) AS r(area) ORDER BY area
	ON CONFLICT (area) DO NOTHING;
	PERFORM FROM dc_rollout_fence.fence_state AS s
	WHERE p_required ? s.area ORDER BY s.area FOR UPDATE;

	v_now := floor(extract(epoch FROM clock_timestamp()) * 1000)::bigint;
	INSERT INTO dc_rollout_fence.rollout_protocol_advertisements AS a
		(instance, area, pod_uid, pod_name, incarnation, image_digest, level, last_seen)
	SELECT p_instance, p."Area", p."PodUID", coalesce(p."PodName", ''), p."Incarnation", '', 1, v_now
	FROM jsonb_to_recordset(p_inventory)
		AS p("Area" text, "PodUID" text, "PodName" text, "Incarnation" text, "State" integer)
	WHERE p_required ? p."Area" AND p."State" NOT IN (%[4]d, %[6]d, %[8]d) AND p."Incarnation" <> '' AND p."PodUID" <> ''
	ON CONFLICT (instance, area, pod_uid, incarnation) DO UPDATE
		SET pod_name = CASE WHEN a.pod_name = '' THEN EXCLUDED.pod_name ELSE a.pod_name END,
			last_seen = CASE WHEN NOT a.trusted THEN greatest(a.last_seen, EXCLUDED.last_seen) ELSE a.last_seen END
		WHERE NOT a.drain_trusted AND (NOT a.trusted OR a.pod_name = '');

	-- Departure observations can only drain a recorded process. Compare the
	-- current row under the same lock used by advertise, including any heartbeat
	-- that arrived after the observer started its Kubernetes calls. The owner
	-- routine validates the lifetime against the instance's fixed heartbeat TTL.
	WITH observed AS (
		SELECT * FROM jsonb_to_recordset(p_inventory)
			AS p("Area" text, "PodUID" text, "PodName" text, "Incarnation" text, "State" integer)
	)
	UPDATE dc_rollout_fence.rollout_protocol_advertisements AS a SET drain_trusted = true
	FROM observed AS p
	WHERE a.instance = p_instance AND p_required ? a.area
		AND (a.area, a.pod_uid, a.pod_name, a.incarnation) = (p."Area", p."PodUID", p."PodName", p."Incarnation")
		AND p."State" IN (%[4]d, %[8]d) AND p."PodName" <> '' AND NOT a.drain_trusted
		AND a.last_seen < v_now - p_lifetime - p_lifetime
		AND NOT EXISTS (SELECT FROM observed AS live WHERE live."PodUID" = a.pod_uid
			AND live."State" NOT IN (%[4]d, %[8]d)
			AND (p."State" = %[4]d OR coalesce(live."Incarnation", '') IN ('', a.incarnation)));

	RETURN dc_rollout_fence.inventory_blockers_at(p_instance, p_required, p_inventory, p_lifetime, v_now);
END
$fence$`, Pending, Running, Terminating, Departed, UnknownController, ActiveJob, DefaultHeartbeatLifetime.Milliseconds(), ContainerExited)
