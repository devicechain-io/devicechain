#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# S8 of intent-rig.sh. The parent supplies the cluster, fleet and evidence variables.
# shellcheck disable=SC2016,SC2154

review_fields='digest version state round reviewers expiresAt revokedAt standingCheckedAt priorApproval{round expiresAt reviewers}'

review_refused() { # <exact code> <command...>
  local code="$1" response
  shift
  if response="$("$@" 2>&1)"; then fail "review unexpectedly accepted; wanted $code"; fi
  green "review refused with $code" j_text_has 'GraphQL error code' "$response" "code(s) [$code]"
}

review_preview() {
  aq 'query($t:String!){previewIntentActivation(token:$t,version:1){digest version cohortSize requiredApprovals maxDevicesPerWave maxWavesPerHour maxOpenWaves shadowReport{from to shadowDwellSeconds}}}' \
    "$(jq -cn --arg t "$1" '{t:$t}')" | jq -ce '.previewIntentActivation'
}

review_request() {
  aq 'mutation($t:String!,$d:String!,$r:Boolean!){requestIntentActivation(token:$t,version:1,evidenceDigest:$d,renew:$r){'"$review_fields"'}}' \
    "$(jq -cn --arg t "$1" --arg d "$2" --argjson r "$3" '{t:$t,d:$d,r:$r}')" | jq -ce '.requestIntentActivation'
}

review_receipt() {
  aq 'query($t:String!,$d:String!){previewIntentActivation(token:$t,version:1,approvalDigest:$d){approval{'"$review_fields"'}}}' \
    "$(jq -cn --arg t "$1" --arg d "$2" '{t:$t,d:$d}')" | jq -ce '.previewIntentActivation.approval'
}

review_vote() { # <intent> <digest> <round> <reviewer's tenant access token>
  gql "$auto/graphql" "$4" 'mutation($t:String!,$d:String!,$r:Int!){approveIntentActivation(token:$t,version:1,approvalDigest:$d,round:$r){'"$review_fields"'}}' \
    "$(jq -cn --arg t "$1" --arg d "$2" --argjson r "$3" '{t:$t,d:$d,r:$r}')" | jq -ce '.approveIntentActivation'
}

review_open() { # Re-preview only when a completed tick moved the evidence between the reads.
  local tok="$1" preview digest receipt attempt
  for ((attempt = 1; attempt <= 4; attempt++)); do
    preview="$(review_preview "$tok")" || return 1
    jq -e 'def utc_seconds: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
      .version == 1 and .cohortSize == 101 and .requiredApprovals == 2 and
      .maxDevicesPerWave == 50 and .maxWavesPerHour == 4 and .maxOpenWaves == 1 and
      (.shadowReport | .shadowDwellSeconds >= 86400 and ((.to | utc_seconds) - (.from | utc_seconds) == 86400))' \
      <<<"$preview" >/dev/null || return 1
    digest="$(jq -er '.digest | select(test("^sha256:[0-9a-f]{64}$"))' <<<"$preview")" || return 1
    if receipt="$(review_request "$tok" "$digest" false 2>&1)"; then
      jq -ce --arg d "$digest" 'select(.digest == $d and .version == 1 and .state == "REQUESTED" and .round == 1 and .reviewers == [])' <<<"$receipt"
      return
    fi
    [[ "$receipt" == *'code(s) [APPROVAL_DIGEST_MISMATCH]'* ]] || return 1
  done
  return 1
}

review_select_tenant() {
  gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -cn --arg i "$1" --arg t "$tenant_a" '{i:$i,t:$t}')" | jq -er '.selectTenant.accessToken | strings | select(length > 0)'
}

review_make_voter() { # New persons in each walk. Enrollment responses and tokens stay in memory.
  local email="$1" pw="$2" role="$3"
  adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -cn --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" >/dev/null || return 1
  adm 'mutation($e:String!,$t:String!,$r:String!){addMembership(email:$e,tenant:$t,roleTokens:[$r]){email}}' \
    "$(jq -cn --arg e "$email" --arg t "$tenant_a" --arg r "$role" '{e:$e,t:$t,r:$r}')" >/dev/null || return 1
  login "$email" "$pw"
}

review_enroll_voter() {
  local identity="$1" pw="$2" secret otp
  secret="$(gql "$um/graphql" - 'mutation($i:String!,$p:String!){beginTotpEnrollment(identityToken:$i,password:$p){secret}}' \
    "$(jq -cn --arg i "$identity" --arg p "$pw" '{i:$i,p:$p}')" | jq -er '.beginTotpEnrollment.secret | strings')" || return 1
  # Standard 30-second, six-digit TOTP for the rig's own throwaway authenticator.
  otp="$("$review_python" -c '
import base64, hmac, sys, time
seed = sys.stdin.read().strip().upper()
key = base64.b32decode(seed.ljust((len(seed) + 7) // 8 * 8, "="))
mac = hmac.digest(key, (int(time.time()) // 30).to_bytes(8, "big"), "sha1")
offset = mac[-1] & 15
number = int.from_bytes(mac[offset:offset + 4], "big") & 0x7fffffff
print(f"{number % 1000000:06d}")' <<<"$secret")" || return 1
  identity="$(gql "$um/graphql" - 'mutation($i:String!,$p:String!,$c:String!){confirmTotpEnrollment(identityToken:$i,password:$p,code:$c){auth{identityToken}}}' \
    "$(jq -cn --arg i "$identity" --arg p "$pw" --arg c "$otp" '{i:$i,p:$p,c:$c}')" | jq -er '.confirmTotpEnrollment.auth.identityToken | strings')" || return 1
  review_select_tenant "$identity"
}

review_receipt_summary() {
  jq -er '[.digest, .round, .state, (.reviewers | join(","))] | join(" ")' <<<"$1"
}

review_assert_approved() { # <receipt> <digest> <round> <first person> <second person>
  green "two independent people reached quorum in round $3" j_same 'approval' "$2 $3 APPROVED $4,$5" "$(review_receipt_summary "$1")"
  jq -e 'def utc_seconds: sub("\\.[0-9]+Z$"; "Z") | fromdateiso8601;
    ((.expiresAt | utc_seconds) - (.standingCheckedAt | utc_seconds)) as $term | $term >= 604790 and $term <= 604810' \
    <<<"$1" >/dev/null || fail 'quorum did not confirm current standing and a seven-day approval term'
}

review_channel_evidence() { # Reads into the evidence variables local to s8_promotion_review.
  local now
  state="$(aq 'query($t:String!){intent(token:$t){lifecycle status{shadow plan{shadow}}}}' \
    "$(jq -cn --arg t "$1" '{t:$t}')" |
    jq -er 'select(.intent.lifecycle != null) | "\(.intent.lifecycle) \(.intent.status.shadow == true and .intent.status.plan.shadow == true)"')" || fail 'could not read the live lifecycle and plan'
  bulk="$(bulk_ev "$base_ops" "$base_lines")" || fail 'could not read bulk operation and line evidence'
  [[ -n "$bulk" ]] || fail 'bulk operation and line evidence was empty'
  commands="$(commands_since "$base_cmds")" || fail 'could not read command evidence'
  need_num 'commands since before the first vote' "$commands"
  current_heads="$(heads)" || fail 'could not read desired heads'
  [[ -n "$current_heads" ]] || fail 'desired heads were incomplete'
  effects="$(shadow_effects)" || fail 'could not read permits and effect outboxes'
  now="$(channel_snapshot)" || fail 'could not read actuation channels'
  delta="$(channel_delta "$channels" "$now")" || fail 'actuation readings changed sources or reset'
}

review_zero_effects() { # <label>: the one judge, over everything sampled since the baseline taken before the first vote
  review_channel_evidence "$tok"
  green "$1" j_approved_shadow "$state" "$bulk" "$commands" "$original_heads" "$current_heads" "$delta" "$effects0" "$effects"
}

review_plant_command() { # <tag>: a person sends one command to a member; the planted command moves only the command baseline afterwards
  local st
  enter_owner "$tenant_a"
  st="$(cdq 'mutation($r:CommandCreateRequest!){createCommand(request:$r){command{token} rejection{code}}}' \
    "$(jq -n --arg t "rig-cmd-$1-$rid" --arg d "$(dev_tok 1)" '{r:{token:$t,deviceToken:$d,name:"rig-probe"}}')" |
    jq -r '.createCommand.command.token // ("rejected " + (.createCommand.rejection.code // "?"))')" || fail "control N26: could not create the planted $1 command"
  [[ "$st" == "rig-cmd-$1-$rid" ]] || fail "control N26: the planted $1 command was not created: $st"
}

review_plant_duplicate() { # <digest> <plant|undo>. Change only the isolated review's first-round fixture.
  local digest="$1" expr count result
  if [[ "$2" == plant ]]; then
    expr="jsonb_insert(reviews::jsonb, '{0,Votes,1}', reviews::jsonb #> '{0,Votes,0}')"
    count=1
  else
    expr="reviews::jsonb #- '{0,Votes,1}'"
    count=2
  fi
  result="$(psql_in "$auto_db" "UPDATE automation.intent_promotions SET reviews = ($expr)::text
    WHERE tenant_id = '$tenant_a' AND digest = '$digest' AND revoked_at IS NULL
    AND jsonb_array_length(reviews::jsonb) = 1 AND jsonb_array_length(reviews::jsonb #> '{0,Votes}') = $count
    AND reviews::jsonb #> '{0,ExpiresAt}' = 'null'::jsonb RETURNING 1")" || fail 'N26 could not change the duplicate-vote fixture'
  need_eq 'N26 touched the one intended row' "$result" 1
}

s8_promotion_review() {
  stage_begin S8 'two people review real SHADOW evidence without actuating a device'
  local rid tok iid remaining digest new_digest receipt prior old_mint new_mint completions voted expiry
  local owner_policy='{intentActuationPolicy{enabled activationServed}}'
  local policy_mutation='mutation{setIntentActuationPolicy(enabled:true){enabled activationServed}}'
  # The parent rig's fleet helpers read these locals through Bash dynamic scope.
  # shellcheck disable=SC2034
  local review_python tenant_a FLEET_N=101 FLEET_SYNC=100 fleet_prefix='' fleet_group='' zone_key=''
  local first second first_pw second_pw first_id second_id first_token second_token
  local base_ops base_lines base_cmds original_heads channels restarted state bulk commands current_heads delta effects0 effects host_t0
  review_python="$(command -v python3 || command -v python)" || fail 'S8 needs Python for the reviewer authenticators'
  resolve_dbs
  rid="${mode:0:1}$(date -u +%m%d%H%M%S)$RANDOM"
  tenant_a="rig-review-$rid"
  tok="rig-review-$rid"
  make_tenant "$tenant_a"
  make_owner "$tenant_a" "$(jq -c '. + ["intent:actuation-policy"]' <<<"$owner_authorities")"
  plant_fleet "$rid"
  host_t0="$(date +%s)"
  publish_intent "$tok" "$fleet_group" "$FLEET_N"
  iid="$(intent_id "$tok")"
  need_num 'published intent id' "$iid"
  green 'promotion starts off' j_same 'tenant policy' 'false true' "$(aq "$owner_policy" | jq -r '.intentActuationPolicy | "\(.enabled) \(.activationServed)"')"
  review_refused INTENT_ACTUATION_OFF review_preview "$tok"
  green 'opt-in enables review only' j_same 'tenant policy' 'true true' "$(aq "$policy_mutation" | jq -r '.setIntentActuationPolicy | "\(.enabled) \(.activationServed)"')"
  review_refused SHADOW_DWELL_TOO_SHORT review_preview "$tok"
  wait_for 240 'the first real SHADOW plan' status_has_plan "$tok"
  green 'the exact planted cohort is in SHADOW with one drifted device' j_same 'first plan' "$(ledger_plan1)" "$(served_status "$tok")"

  remaining="$(psql_in "$auto_db" "SELECT greatest(0, ceil(extract(epoch FROM shadow_since + interval '24 hours' - clock_timestamp())))::bigint
    FROM automation.intents WHERE id = $iid AND tenant_id = '$tenant_a' AND lifecycle = 'SHADOW'")" || fail 'could not read the published SHADOW start'
  need_num 'remaining genuine SHADOW dwell' "$remaining"
  ((remaining <= 86400)) || fail 'SHADOW start is ahead of the database clock'
  note "waiting ${remaining}s for the database's full 24-hour SHADOW dwell"
  sleep "$remaining"
  enter_owner "$tenant_a"
  wait_for 240 'a completed observation after 24 hours of SHADOW' review_preview "$tok"
  green 'a clock other than the database saw the whole 24-hour observation' j_host_elapsed "$host_t0" "$(date +%s)" 86400
  receipt="$(review_open "$tok")" || fail 'could not open an exact, two-person review on the 24-hour report'
  digest="$(jq -er .digest <<<"$receipt")"
  # Every effect baseline is taken HERE, before any vote, and is never rebased by the walk (a planted
  # control moves only the one baseline it plants against).
  read -r base_ops base_lines base_cmds <<<"$(actuation_bases)"
  need_num 'bulk-operation baseline' "$base_ops"
  need_num 'bulk-line baseline' "$base_lines"
  need_num 'command baseline' "$base_cmds"
  original_heads="$(heads)" || fail 'could not read the desired heads before the first vote'
  [[ -n "$original_heads" ]] || fail 'desired heads before the first vote were incomplete'
  effects0="$(shadow_effects)" || fail 'could not read permits and effect outboxes before the first vote'
  channels="$(channel_snapshot)" || fail 'could not read the actuation channels before the first vote'

  # Give the two reviewers exactly the review authorities. The tenant's bootstrap member authors
  # this role under tenant-admin, then goes back to its original narrow membership.
  local member="intent-rig@$tenant_a.test" reviewer_role=intent-rig-reviewer
  adm 'mutation($e:String!,$t:String!){setMembershipRoles(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -cn --arg e "$member" --arg t "$tenant_a" '{e:$e,t:$t}')" >/dev/null || fail 'could not allow the rig member to author the reviewer role'
  enter "$tenant_a"
  gql "$um/graphql" "$tenant_token" 'mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}' \
    "$(jq -cn --arg t "$reviewer_role" '{r:{token:$t,name:"Intent rig reviewer",authorities:["intent:read","device:read","device:write","fleet:operate"]}}')" >/dev/null || fail 'could not create the reviewer role'
  adm 'mutation($e:String!,$t:String!,$r:String!){setMembershipRoles(email:$e,tenant:$t,roleTokens:[$r]){email}}' \
    "$(jq -cn --arg e "$member" --arg t "$tenant_a" --arg r "$member_role" '{e:$e,t:$t,r:$r}')" >/dev/null || fail 'could not restore the rig member role'
  enter_owner "$tenant_a"
  first="review-one@$tenant_a.test"
  second="review-two@$tenant_a.test"
  first_pw="$(openssl rand -hex 18)Aa1"
  second_pw="$(openssl rand -hex 18)Aa1"
  first_id="$(review_make_voter "$first" "$first_pw" "$reviewer_role")" || fail 'could not create reviewer one'
  second_id="$(review_make_voter "$second" "$second_pw" "$reviewer_role")" || fail 'could not create reviewer two'
  first_token="$(review_select_tenant "$first_id")" || fail 'could not read the first password-only session'
  review_refused INVALID_STANDING review_vote "$tok" "$digest" 1 "$first_token"
  first_token="$(review_enroll_voter "$first_id" "$first_pw")" || fail 'could not verify the first reviewer TOTP code'
  second_token="$(review_enroll_voter "$second_id" "$second_pw")" || fail 'could not verify the second reviewer TOTP code'
  voted="$(review_vote "$tok" "$digest" 1 "$first_token")" || fail 'the first qualified vote was refused'
  review_zero_effects 'the first vote leaves SHADOW with zero device effects'
  if [[ "$mode" == control ]]; then
    review_plant_command vote
    review_channel_evidence "$tok"
    expect_red N26 cmdvote 'a command sent on the first vote' j_approved_shadow "$state" "$bulk" "$commands" "$original_heads" "$current_heads" "$delta" "$effects0" "$effects"
    read -r _ _ base_cmds <<<"$(actuation_bases)"
  fi
  green 'one vote does not reach quorum' j_same 'first vote' "$digest 1 REQUESTED $first" "$(review_receipt_summary "$voted")"
  review_refused INDEPENDENT_REVIEW_REQUIRED review_vote "$tok" "$digest" 1 "$first_token"
  green 'only the first vote was stored' j_same 'stored votes' "$digest 1 REQUESTED $first" "$(review_receipt_summary "$(review_receipt "$tok" "$digest")")"
  if [[ "$mode" == control ]]; then
    review_plant_duplicate "$digest" plant
    voted="$(review_receipt_summary "$(review_receipt "$tok" "$digest")")"
    need_eq 'N26 served the planted duplicate vote' "$voted" "$digest 1 REQUESTED $first,$first"
    expect_red N26 vote 'a duplicate counts as an unauthorized vote' j_same 'stored votes' "$digest 1 REQUESTED $first" "$voted"
    review_plant_duplicate "$digest" undo
    green 'restored the authorized vote ledger' j_same 'stored votes' "$digest 1 REQUESTED $first" "$(review_receipt_summary "$(review_receipt "$tok" "$digest")")"
  fi

  receipt="$(review_vote "$tok" "$digest" 1 "$second_token")" || fail 'the second qualified vote was refused'
  review_assert_approved "$receipt" "$digest" 1 "$first" "$second"
  completions="$(unchanged_count "$iid")"
  need_num 'completed evaluations at quorum' "$completions"
  wait_for 240 'a completed reconciliation after quorum' unchanged_above "$iid" "$completions"
  review_zero_effects 'quorum leaves the reconciler in SHADOW with zero device effects'

  review_refused INTENT_REVIEW_CLOSED review_request "$tok" "$digest" true
  # Exercise the final-day boundary without waiting six more days. Only this test receipt's
  # expiry is moved. The first term, real observation, standing and both new votes are checked above/below.
  expiry="$(psql_in "$auto_db" "UPDATE automation.intent_promotions
    SET reviews = jsonb_set(reviews::jsonb, '{0,ExpiresAt}', to_jsonb(clock_timestamp() + interval '12 hours'), false)::text
    WHERE tenant_id = '$tenant_a' AND digest = '$digest' AND revoked_at IS NULL
    AND jsonb_array_length(reviews::jsonb) = 1 AND (reviews::jsonb #>> '{0,ExpiresAt}')::timestamptz > clock_timestamp() + interval '1 day'
    RETURNING reviews::jsonb #>> '{0,ExpiresAt}'")" || fail 'could not set the renewal-window fixture'
  [[ -n "$expiry" ]] || fail 'no approval expiry changed for the renewal fixture'
  prior="$(review_receipt "$tok" "$digest")" || fail 'could not read the live final-day approval'
  green 'the final-day approval is still live' j_same 'prior round' "$digest 1 APPROVED $first,$second" "$(review_receipt_summary "$prior")"
  receipt="$(review_request "$tok" "$digest" true)" || fail 'renewal was refused in the final day'
  jq -e --arg d "$digest" --argjson old "$prior" '
    .digest == $d and .round == 2 and .state == "REQUESTED" and .reviewers == [] and .expiresAt == null and
    .priorApproval == ($old | {round, expiresAt, reviewers})' <<<"$receipt" >/dev/null || fail 'renewal did not preserve the prior approval pending fresh votes'
  review_refused INTENT_REVIEW_ROUND_MISMATCH review_vote "$tok" "$digest" 1 "$second_token"
  voted="$(review_vote "$tok" "$digest" 2 "$first_token")" || fail 'the first renewal vote was refused'
  green 'one fresh vote cannot renew the approval' j_same 'first renewal vote' "$digest 2 REQUESTED $first" "$(review_receipt_summary "$voted")"
  receipt="$(review_vote "$tok" "$digest" 2 "$second_token")" || fail 'the second renewal vote was refused'
  review_assert_approved "$receipt" "$digest" 2 "$first" "$second"
  review_zero_effects 'renewal leaves the intent in SHADOW with zero device effects'

  old_mint="$(secret_digest "$mint_secret" "$mint_key")"
  disable_area
  ((DC_RC == 0)) || fail "S8 could not disable automation ($DC_RC)"
  wait_for 300 'the old automation installation to drain' automation_drained
  ensure_enabled
  # The re-enable replaces every service's pods. What is stored is still judged against the first baseline.
  wait_for 300 'the replaced device-management pods to settle' dm_settled
  restarted="$(channel_snapshot)" || fail 'could not read the actuation channels after the re-enable'
  channels="$(channel_restart "$channels" "$restarted")" || fail 'could not carry the channel baseline across the re-enable'
  review_zero_effects 'the re-enable changed nothing on a device'
  new_mint="$(secret_digest "$mint_secret" "$mint_key")"
  green 're-enable uses a new installation credential' j_differs 'mint credential digest' "$old_mint" "$new_mint"
  enter_owner "$tenant_a"
  green 'rotation closes the opt-in' j_same 'tenant policy' 'false true' "$(aq "$owner_policy" | jq -r '.intentActuationPolicy | "\(.enabled) \(.activationServed)"')"
  green 'rotation expires the approved round' j_same 'rotated approval' "$digest 2 EXPIRED $first,$second" "$(review_receipt_summary "$(review_receipt "$tok" "$digest")")"
  review_refused INTENT_ACTUATION_OFF review_preview "$tok"
  green 'the new installation needs renewed opt-in' j_same 'tenant policy' 'true true' "$(aq "$policy_mutation" | jq -r '.setIntentActuationPolicy | "\(.enabled) \(.activationServed)"')"
  green 'renewed opt-in does not revive the old receipt' j_same 'old approval' "$digest 2 EXPIRED $first,$second" "$(review_receipt_summary "$(review_receipt "$tok" "$digest")")"
  wait_for 240 'a promotable observation on the new installation' review_preview "$tok"
  receipt="$(review_open "$tok")" || fail 'could not open a fresh review after installation rotation'
  new_digest="$(jq -er .digest <<<"$receipt")"
  green 'the new installation has distinct review evidence' j_differs 'approval digest' "$digest" "$new_digest"
  # Reviewer sessions may have expired during the installation rotation. Fresh people keep this
  # check independent of token lifetime and prove that a new live approval can be revoked.
  first="review-three@$tenant_a.test"
  second="review-four@$tenant_a.test"
  first_pw="$(openssl rand -hex 18)Aa1"
  second_pw="$(openssl rand -hex 18)Aa1"
  first_id="$(review_make_voter "$first" "$first_pw" "$reviewer_role")" || fail 'could not create reviewer three'
  second_id="$(review_make_voter "$second" "$second_pw" "$reviewer_role")" || fail 'could not create reviewer four'
  first_token="$(review_enroll_voter "$first_id" "$first_pw")" || fail 'could not verify the third reviewer TOTP code'
  second_token="$(review_enroll_voter "$second_id" "$second_pw")" || fail 'could not verify the fourth reviewer TOTP code'
  review_vote "$tok" "$new_digest" 1 "$first_token" >/dev/null || fail 'the first vote on the new installation was refused'
  receipt="$(review_vote "$tok" "$new_digest" 1 "$second_token")" || fail 'quorum on the new installation was refused'
  review_assert_approved "$receipt" "$new_digest" 1 "$first" "$second"
  s8_revoke_and_retire
  stage_end S8
}

# The end of S8, from an approved receipt on the new installation. It uses s8_promotion_review's variables.
s8_revoke_and_retire() {
  review_zero_effects 'the new receipt is still SHADOW with zero device effects'

  # N26 write: a person's real configuration write after quorum. Afterwards only the desired-head and
  # channel readings are rebased (to isolate the next control); the command and bulk baselines are untouched.
  if [[ "$mode" == control ]]; then
    set_attr "$(dev_tok 1)" "$pin_key" LONG 41
    review_channel_evidence "$tok"
    [[ "$current_heads" != "$original_heads" ]] || fail 'N26 did not change a desired head'
    expect_red N26 write 'a planted post-quorum configuration write' j_approved_shadow "$state" "$bulk" "$commands" "$original_heads" "$current_heads" "$delta" "$effects0" "$effects"
    original_heads="$current_heads"
    channels="$(channel_snapshot)" || fail 'could not rebase the channels after the planted write'
    review_plant_command revoke
  fi
  receipt="$(aq 'mutation($t:String!,$d:String!){revokeIntentApproval(token:$t,approvalDigest:$d){'"$review_fields"'}}' \
    "$(jq -cn --arg t "$tok" --arg d "$new_digest" '{t:$t,d:$d}')" | jq -ce '.revokeIntentApproval | select(.revokedAt != null)')" || fail 'could not revoke the live approval'
  green 'revocation returns the revoked receipt' j_same 'revocation' "$new_digest 1 REVOKED $first,$second" "$(review_receipt_summary "$receipt")"
  green 'the stored approval is revoked' j_same 'revoked receipt' "$new_digest 1 REVOKED $first,$second" "$(review_receipt_summary "$(review_receipt "$tok" "$new_digest")")"
  # The final sample comes AFTER the revocation, against the baseline taken before the first vote.
  if [[ "$mode" == control ]]; then
    review_channel_evidence "$tok"
    expect_red N26 cmdrevoke 'a command sent while the approval was revoked' j_approved_shadow "$state" "$bulk" "$commands" "$original_heads" "$current_heads" "$delta" "$effects0" "$effects"
  else
    review_zero_effects 'revocation leaves SHADOW with zero device effects'
  fi
  # Approve checks revocation before current subject, even if the control's write moved the plan.
  review_refused INTENT_REVIEW_CLOSED review_vote "$tok" "$new_digest" 1 "$first_token"
  green 'retire the reviewed intent' j_same 'final lifecycle' RETIRED "$(lifecycle_op retireIntent "$tok")"
}
