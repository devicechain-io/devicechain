-- Copyright The DeviceChain Authors
-- SPDX-License-Identifier: Apache-2.0
-- Isolated D32 dispatch. Install a legacy queued row before switching the
-- fixture tenant to its exact released projection. Exercise the installed
-- ALWAYS triggers, including the reservation made in this transaction.
BEGIN;
INSERT INTO commands (tenant_id, token, name, status, device_token, created_at, origin_class)
  VALUES ('s7-probe','probe','reboot','QUEUED','pump',now(),'SCHEDULE');
INSERT INTO control_activation_identities
  VALUES ('s7-probe',1,0,0,0,17,3,'enable','ENFORCE',sha256('binding'),'RELEASED',now(),now(),now());
INSERT INTO control_activation_releases
  VALUES ('s7-probe',1,0,0,0,17,3,'enable','ENFORCE',sha256('binding'),sha256('release'),'release',now());
INSERT INTO control_admission_policies VALUES ('s7-probe','ENFORCE','ENFORCE',3,now(),17);
INSERT INTO command_control_floors VALUES ('s7-probe',0,0,'PRESENT',1,0,0,now(),now());
INSERT INTO command_control_verdicts
  SELECT tenant_id,0,0,id,token,created_at,status,dispatch_nonce,device_token,name,origin_class,'DIRECT','',1,0,0,
    now(),now()+interval '2 seconds',jsonb_build_object('ObservedAt',now(),'ValidUntil',now()+interval '2 seconds',
      'Result','ADMITTED','Generation',1,'FloorCoverageEpoch',0,'CoverageEpoch','a',
      'DeviceCoverage',jsonb_build_object('Device',1,'Generation',1))::text,17,3
    FROM commands WHERE tenant_id='s7-probe';
INSERT INTO command_dispatch_gates VALUES ('s7-probe',1,0,0,0,0,17,3,1,'OPEN','',0,0,0,NULL);
INSERT INTO command_dispatch_reservations
  SELECT tenant_id,1,'00000000-0000-4000-8000-000000000001','00000000-0000-4000-8000-000000000002','new',1,id,'pump',
    jsonb_build_object('WinningNonce','new','ReservationID','00000000-0000-4000-8000-000000000002',
      'Request',jsonb_build_object('Binding',jsonb_build_object('RequestID','00000000-0000-4000-8000-000000000001',
        'GateSequence',1),'CommandToken',token,'PreviousNonce',''),
      'PreviousStatus','QUEUED','CommandID',id,'CreatedAt',created_at,'DeviceToken','pump','Point','reboot',
      'Effect',jsonb_build_object('Kind','DIRECT','Stamp',jsonb_build_object('Class','SCHEDULE','Writer','')),
      'PayloadHash',to_jsonb(ARRAY(SELECT get_byte(sha256(''),n) FROM generate_series(0,31) n)),
      'Admission',(SELECT decision::jsonb FROM command_control_verdicts WHERE tenant_id='s7-probe'),
      'StartBefore',now()+interval '1 second')::text,'{}','RESERVED',now()+interval '1 second',NULL
  FROM commands WHERE tenant_id='s7-probe';
SET LOCAL dc.dispatch_nonce='new';
-- challenge
WITH won AS (
  UPDATE commands SET status='SENT',dispatch_nonce='new' WHERE tenant_id='s7-probe' RETURNING id
) SELECT count(*) FROM won;
ROLLBACK;
