-- Copyright The DeviceChain Authors
-- SPDX-License-Identifier: Apache-2.0

BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL search_path TO "device-management", public;
SET LOCAL statement_timeout TO '90s';

SELECT json_build_object('DBUS', (extract(epoch FROM clock_timestamp()) * 1000000)::bigint,
  'ServerMajor', current_setting('server_version_num')::integer / 10000,
  'PostingTransactions', (SELECT count(*) FROM pg_locks
    WHERE locktype = 'advisory' AND granted AND mode = 'ShareLock' AND objsubid = 1
      AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
      AND classid::bigint = ((:'fence'::bigint >> 32) & 4294967295)
      AND objid::bigint = (:'fence'::bigint & 4294967295)));

\if :seed
SELECT json_build_object('SnapshotID', id, 'Count', device_count)
FROM fleet_target_snapshots WHERE tenant_id = :'tenant' AND token = :'snapshot'
  AND completed_at IS NOT NULL;

SELECT json_build_object('Ordinal', m.ordinal, 'DeviceID', d.id,
  'Incarnation', d.id, 'Token', d.token, 'Before',
  json_build_object('Value', r.document::jsonb ->> :'key',
    'Revision', r.revision, 'Generation', g.generation))
FROM fleet_target_snapshots s
JOIN fleet_target_snapshot_members m ON (m.tenant_id, m.snapshot_id) = (s.tenant_id, s.id)
JOIN devices d ON (d.tenant_id, d.id, d.id, d.token) =
  (m.tenant_id, m.device_id, m.device_incarnation, m.device_token) AND d.deleted_at IS NULL
JOIN LATERAL (SELECT revision, document FROM device_configuration_revisions r
  WHERE (r.tenant_id, r.device_id) = (d.tenant_id, d.id) ORDER BY revision DESC LIMIT 1) r ON true
JOIN entity_attribute_generations g ON (g.tenant_id, g.device_id, g.scope, g.attr_key) =
  (d.tenant_id, d.id, 'SHARED', :'key')
JOIN entity_attributes a ON (a.tenant_id, a.entity_id, a.entity_type, a.scope, a.attr_key) =
  (d.tenant_id, d.id, 'device', 'SHARED', :'key') AND a.deleted_at IS NULL
  AND a.value_type = 'STRING' AND a.value = (r.document::jsonb ->> :'key')
WHERE s.tenant_id = :'tenant' AND s.token = :'snapshot' ORDER BY m.ordinal;
\else
SELECT json_build_object(
  'Dispatch', o.dispatch, 'Evidence', o.evidence, 'Epoch', o.execution_epoch, 'ActiveWave', o.active_wave,
  'ContractBody', c.body, 'ContractRowDigest', c.digest,
  'Safety', json_build_array(o.max_posts_per_second, o.eff_posts_per_second, o.settle_deadline_s),
  'Waves', (SELECT json_agg(json_build_array(w.wave_no, w.frozen_size, w.opened_at IS NOT NULL,
    w.drained_at IS NOT NULL) ORDER BY w.wave_no) FROM fleet_operation_waves w
    WHERE (w.tenant_id, w.operation_id) = (o.tenant_id, o.id)),
  'Operation', json_build_object('ID', o.id, 'SnapshotID', o.snapshot_id, 'Tenant', o.tenant_id,
    'Token', o.token, 'Kind', o.kind, 'TargetKind', o.target_kind, 'RequestDigest', o.request_digest,
    'PlanDigest', o.plan_digest, 'ContractDigest', o.contract_digest, 'Initiator', o.initiator,
    'Grantee', o.grantee, 'ContractVersion', o.contract_version, 'DriverProtocol', o.driver_protocol,
    'Copied', o.planning_copied, 'Verified', rt.verified_cursor, 'PlanningDigest', o.planning_digest,
    'VerifiedDigest', rt.verified_digest, 'Key', :'key',
    'Value', CASE WHEN o.intent::jsonb #>> '{keys,0,key}' = :'key'
      THEN o.intent::jsonb #>> '{keys,0,value}' END,
    'StartedUS', (extract(epoch FROM o.started_at) * 1000000)::bigint,
    'GrantBoundUS', (extract(epoch FROM o.grant_bound_at) * 1000000)::bigint,
    'ApprovedUS', (extract(epoch FROM c.approved_at) * 1000000)::bigint,
    'ApprovedBy', c.approved_by, 'ApprovalKind', c.approval_kind,
    'ContractCount', (SELECT count(*) FROM fleet_operation_contracts x
      WHERE (x.tenant_id, x.operation_id) = (o.tenant_id, o.id))),
  'Controls', (SELECT json_agg(json_build_object('Kind', e.kind, 'Epoch', coalesce(e.epoch, 0)) ORDER BY e.id)
    FROM fleet_operation_events e WHERE (e.tenant_id, e.operation_id) = (o.tenant_id, o.id)
      AND e.line_id IS NULL),
  'Pacing', json_build_object(
    'Operation', json_build_object('WindowUS', (extract(epoch FROM rt.pace_window_start)*1000000)::bigint,
      'Issued', rt.pace_issued),
    'TenantSnapshot', (SELECT json_build_object('WindowUS', (extract(epoch FROM window_start)*1000000)::bigint,
      'Issued', issued) FROM fleet_scale_pace_windows WHERE scope='snapshot' AND tenant_id=o.tenant_id),
    'Instance', (SELECT json_build_object('WindowUS', (extract(epoch FROM window_start)*1000000)::bigint,
      'Issued', issued) FROM fleet_scale_pace_windows WHERE scope='instance' AND tenant_id='')))
FROM fleet_operations o
JOIN fleet_operation_runtime rt ON (rt.tenant_id, rt.operation_id) = (o.tenant_id, o.id)
LEFT JOIN fleet_operation_contracts c ON (c.tenant_id, c.operation_id, c.version) =
  (o.tenant_id, o.id, o.contract_version)
WHERE o.tenant_id = :'tenant' AND o.token = :'operation';

SELECT json_build_object('Ordinal', l.ordinal, 'DeviceID', l.target_id,
  'Incarnation', l.target_incarnation, 'Token', l.target_key,
  'Wave', l.wave_no, 'Attempts', l.attempts, 'Posting', l.posting,
  'Head', json_build_object('Value', head.document::jsonb ->> :'key',
    'Revision', head.revision, 'Generation', g.generation),
  'Post', CASE WHEN l.posting = 'POSTED' THEN json_build_object(
    'PostedUS', (extract(epoch FROM l.posted_at)*1000000)::bigint,
    'Epoch', l.posted_epoch, 'ImageVersion', l.image_version,
    'ClaimGeneration', (l.claim_verdict::jsonb #>> ARRAY['generations', :'key'])::bigint,
    'Prior', json_build_object('Value', prior.document::jsonb ->> :'key',
      'Revision', prior.revision, 'Generation', (l.prior::jsonb #>> ARRAY[:'key', 'generation'])::bigint),
    'Posted', json_build_object('Value', l.posted_value::jsonb #>> ARRAY[:'key', 'value'],
      'Revision', l.posted_revision, 'Generation', (l.posted_value::jsonb #>> ARRAY[:'key', 'generation'])::bigint))
    END,
  'Report', CASE WHEN l.settlement IS NOT NULL THEN json_build_object('Decision', l.settlement,
    'Basis', l.evidence_basis, 'Outcome', report.status, 'Revision', l.evidence_revision,
    'SettledUS', (extract(epoch FROM l.settled_at)*1000000)::bigint) END,
  'PriorMatches', l.posting <> 'POSTED' OR
    ((l.prior::jsonb #>> ARRAY[:'key', 'value']) = (prior.document::jsonb ->> :'key')
      AND (l.posted_value::jsonb #>> ARRAY[:'key', 'value']) = (posted.document::jsonb ->> :'key')
      AND (l.claim_verdict::jsonb ->> 'tenant') = o.tenant_id
      AND (l.claim_verdict::jsonb ->> 'action') = 'CONTINUE'),
  'ReportDigest', posted.digest)
FROM fleet_operations o
JOIN fleet_operation_lines l ON (l.tenant_id, l.operation_id) = (o.tenant_id, o.id)
JOIN devices d ON (d.tenant_id, d.id, d.id, d.token) =
  (l.tenant_id, l.target_id, l.target_incarnation, l.target_key) AND d.deleted_at IS NULL
JOIN LATERAL (SELECT revision, document FROM device_configuration_revisions r
  WHERE (r.tenant_id, r.device_id) = (d.tenant_id, d.id) ORDER BY revision DESC LIMIT 1) head ON true
JOIN entity_attribute_generations g ON (g.tenant_id, g.device_id, g.scope, g.attr_key) =
  (d.tenant_id, d.id, 'SHARED', :'key')
JOIN entity_attributes a ON (a.tenant_id, a.entity_id, a.entity_type, a.scope, a.attr_key) =
  (d.tenant_id, d.id, 'device', 'SHARED', :'key') AND a.deleted_at IS NULL
  AND a.value_type = 'STRING' AND a.value = (head.document::jsonb ->> :'key')
LEFT JOIN device_configuration_revisions prior ON (prior.tenant_id, prior.device_id, prior.revision) =
  (d.tenant_id, d.id, l.posted_revision - 1)
LEFT JOIN device_configuration_revisions posted ON (posted.tenant_id, posted.device_id, posted.revision) =
  (d.tenant_id, d.id, l.posted_revision)
LEFT JOIN LATERAL (SELECT r.status FROM device_configuration_reports r
  WHERE (r.tenant_id, r.device_id, r.revision) = (d.tenant_id, d.id, l.evidence_revision)
    AND r.digest = posted.digest ORDER BY r.id LIMIT 1) report ON true
WHERE o.tenant_id = :'tenant' AND o.token = :'operation'
  AND (:'first' = '0' OR (l.posting = 'POSTED'
    AND l.posted_at > to_timestamp(:'after_us'::numeric / 1000000)))
ORDER BY CASE WHEN :'first' = '1' THEN l.posted_at END, l.ordinal
LIMIT CASE WHEN :'first' = '1' THEN 1 ELSE NULL END;
\endif
COMMIT;
