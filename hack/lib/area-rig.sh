# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
# The cluster half reads its caller's variables (the CONTRACT below); this file cannot see them assigned.
# shellcheck disable=SC2154
#
# Sourced, not run. The judges and the evidence readers an area-bound area's REPAIR is checked with,
# shared by two rigs that reach the same question from two kinds of loss:
#
#   hack/intent-rig.sh  S5b: the area's Secrets and its database login deleted in place (a
#                       database-only restore, simulated), then `dcctl upgrade`
#   hack/dr-rig.sh      DC_DRRIG_AREAS=automation: a PHYSICAL restore into a rebuilt cluster (the
#                       login comes back from the archive with its old verifier, every Secret is
#                       gone), judged straight after the recovery bootstrap, then credentials removed
#                       and `dcctl upgrade`
#
# One copy, so the two rigs cannot drift into judging "repaired" differently.
#
# WHAT "REPAIRED" MEANS (the ids are the ones both rigs' controls name):
#
#   r2a-r2d  each of the area's four Secrets (mint, rdb, runtime config, migrate config) is present
#            and carries dcctl's own stamp for THIS instance            (j_secret_ok, one judge each)
#   r2e      the area's database login exists and can log in            (j_role_login, a catalog read)
#   r2f      a REAL connection with the rdb Secret's password authenticates as that login
#                                                                       (j_login_works)
#   r3       the area's pods exist and every one is Ready               (j_pods_ready)
#   r4a      the DRAFT intent seeded before the loss reads back through the area, unchanged
#                                                                       (j_same over draft digests)
#   r4b      a mint with the area's credential returns a token          (j_token)
#
# r2e and r2f are separate on purpose. A physical restore brings the login back FROM THE ARCHIVE with
# the verifier it had before the disaster, so "the role exists and can log in" is true after a
# recovery that repaired nothing; only a real connection with the password dcctl wrote into the NEW
# Secret shows the login was re-passworded. dr-rig's planted-repair control turns r2f red and leaves
# r2e green, which is that difference, measured.
#
# Every judgement is its own call (area_repair_judgement <id>), so a caller can require one green, or
# one red, without a compound judge absorbing it. The evidence is a plain associative array (AREA_EV),
# so area_repair_selftest can feed every judgement a recorded good record and a record with exactly
# one defect, with no cluster.
#
# CONTRACT. The pure half (judges, AREA_EV, the self-test, scrub, digest_b64, gql_error_line) needs
# bash, grep, sed, sha256sum and base64 and nothing else. The cluster half reads these from its
# caller, at CALL time:
#   functions  k (kubectl on the rig's own context), fail, note, curl_api (curl to the instance's API)
#   variables  namespace instance area role state_dir rig_tmp um auto curl_image um_internal_port
#              member_role admin_token tenant_token
# area_rig_names sets role and the four Secret names from instance and area.

# ---------------------------------------------------------------------------
# Output hygiene
# ---------------------------------------------------------------------------

# NOTHING a rig prints may carry a secret. scrub removes bearer headers, JWT-shaped strings,
# "password"/"token"/... JSON pairs, password lines, credential headers and any long base64-looking
# run (a value read from a Secret).
SCRUB_RULES=(
  -e 's#([Bb]earer|[Bb]asic)[[:space:]]+[A-Za-z0-9._~+/=-]+#\1 [redacted]#g'
  -e 's#[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}#[redacted-jwt]#g'
  -e 's#("(password|passwd|pass|secret|token|accessToken|identityToken|refreshToken|credential|apiKey|api_key|authorization|privateKey)"[[:space:]]*:[[:space:]]*)"[^"]*"#\1"[redacted]"#Ig'
  -e 's#((password|passwd|pwd|token|apikey|api_key|secret)[[:space:]]*[:=][[:space:]]*)[^[:space:]",}]+#\1[redacted]#Ig'
  -e 's#((x-dc-area-credential|authorization)[[:space:]]*:[[:space:]]*).+$#\1[redacted]#Ig'
  -e 's#[A-Za-z0-9+/=]{32,}#[redacted-blob]#g'
)
scrub() { sed -u -E "${SCRUB_RULES[@]}"; }
scrub_str() { printf '%s' "$*" | scrub; }

# ---------------------------------------------------------------------------
# THE JUDGES. Plain functions of plain evidence strings: no cluster. Each prints one line of evidence
# and returns 0 (green) or 1 (red). EMPTY evidence is never green: a judge that read nothing has
# measured nothing.
# ---------------------------------------------------------------------------

is_num() { [[ "${1:-}" =~ ^[0-9]+$ ]]; }

# j_same <label> <before> <after>: two readings are present and identical.
j_same() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a reading is empty (before='${2:-}' after='${3:-}'); nothing was measured"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: changed ('$2' -> '$3')"; return 1; }
  echo "$1: unchanged ($2)"
}

# j_secret_ok <name> <evidence> <area> <instance>: the Secret is present and carries the stamp dcctl itself
# writes (writeOwnedSecret / setAnnotations in backend/cli/bootstrap/ownedsecret.go): the annotations
# devicechain.io/managed-by=dcctl, owner-kind=instance, instance=<this instance> and a non-empty
# instance-uid, and the component label of the area. (These are ANNOTATIONS, and a Secret dcctl writes has
# no ownerReference.) The evidence is secret_ev's line: exists|component|managed-by|owner-kind|instance|uid|...
j_secret_ok() {
  local exists comp managed kind inst uid
  IFS='|' read -r exists comp managed kind inst uid _ <<<"${2:-}" || true
  [[ "$exists" == 1 ]] || { echo "Secret $1: absent"; return 1; }
  [[ -n "${3:-}" && "$comp" == "$3" ]] || { echo "Secret $1: component label '$comp' is not '${3:-}'"; return 1; }
  [[ "$managed" == dcctl ]] || { echo "Secret $1: managed-by is '$managed', not dcctl (not written by dcctl)"; return 1; }
  [[ "$kind" == instance ]] || { echo "Secret $1: owner-kind is '$kind', not instance"; return 1; }
  [[ -n "${4:-}" && "$inst" == "$4" ]] || { echo "Secret $1: it belongs to instance '$inst', not '${4:-}'"; return 1; }
  [[ -n "$uid" ]] || { echo "Secret $1: no instance-uid stamp"; return 1; }
  echo "Secret $1: present, component=$comp, stamped by dcctl for instance $inst"
}

# j_role_login <role> <rolcanlogin as psql prints it: t|f|empty for no such role>: a CATALOG check only
# (pg_roles.rolcanlogin). That a login WORKS is judged by j_login_works, from a real connection.
j_role_login() {
  case "${2:-}" in
  t) echo "role $1: exists and can log in" ;;
  f) echo "role $1: exists but cannot log in"; return 1 ;;
  *) echo "role $1: does not exist"; return 1 ;;
  esac
}

# j_login_works <role> <current_user as a REAL connection with the area credential reported>: the login
# authenticated and is the role. Nothing reported is a failed login (or a probe that never connected).
j_login_works() {
  [[ -n "${2:-}" ]] || { echo "role $1: a real login with its credential did not connect"; return 1; }
  [[ "$2" == "$1" ]] || { echo "role $1: the connection reported user '$2'"; return 1; }
  echo "role $1: a real login with its credential connected"
}

# j_pods_ready <label> <total> <ready>: there are pods and every one is Ready.
j_pods_ready() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: pod counts '${2:-}' '${3:-}' are not numbers"; return 1; }
  ((${2} >= 1)) || { echo "$1: no pods exist"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: $3 of $2 pods Ready"; return 1; }
  echo "$1: $3 of $2 pods Ready"
}

# j_token <label> <http status> <body>: a mint answered 200 with a token in its body. The body is never
# echoed (it is a bearer token).
j_token() {
  [[ "${2:-}" == 200 ]] || { echo "$1: HTTP '${2:-}', wanted 200"; return 1; }
  [[ -n "${3:-}" ]] && grep -qiE '"(access_?)?token"[[:space:]]*:[[:space:]]*"[^"]{8,}' <<<"$3" ||
    { echo "$1: the body carries no token"; return 1; }
  echo "$1: a token was issued"
}

# digest_b64 <base64 of a Secret value>: the first 16 hex digits of the SHA-256 of the DECODED bytes. NOTHING
# for an absent value: the digest of empty input is a perfectly good-looking string, and a judge that
# compares it reads "a new credential".
digest_b64() {
  local out
  [[ -n "${1:-}" ]] || return 0
  out="$(printf '%s' "$1" | base64 -d | sha256sum | cut -c1-16)" || return 0
  printf '%s\n' "$out"
}

# gql_error_line <operation> <response json>: the FIXED summary of a GraphQL error response: the operation,
# the error codes and the scrubbed, truncated message. Never the raw body.
gql_error_line() {
  local codes msgs
  codes="$(jq -r '[.errors[] | (.extensions.code // .extensions.type // "-")] | unique | join(",")' <<<"${2:-}" 2>/dev/null || true)"
  msgs="$(jq -r '[.errors[] | (.message // "")] | join("; ")' <<<"${2:-}" 2>/dev/null | scrub | cut -c1-200 || true)"
  echo "gql ${1:-?}: error code(s) [${codes:-?}]: $msgs"
}

# ---------------------------------------------------------------------------
# THE REPAIR JUDGEMENTS over one evidence record
# ---------------------------------------------------------------------------

# The record: AREA_EV[instance], [area], [role], [secret0..3] (names) and [ev0..3] (secret_ev lines),
# [role_login], [login_as], [pods_total], [pods_ready], [draft_saved], [draft_now], [mint_status],
# [mint_body].
declare -gA AREA_EV=()
AREA_REPAIR_IDS=(r2a r2b r2c r2d r2e r2f r3 r4a r4b)

# area_repair_label <id> prints what the judgement is about, for PASS/RED lines.
area_repair_label() {
  case "$1" in
  r2a | r2b | r2c | r2d) echo "$1 Secret ${AREA_EV[secret$(area_repair_secret_index "$1")]:-?} present and stamped" ;;
  r2e) echo "r2e the database login exists" ;;
  r2f) echo "r2f the login works with the area's own credential" ;;
  r3) echo "r3 the area is Ready" ;;
  r4a) echo "r4a the DRAFT intent reads back unchanged" ;;
  r4b) echo "r4b a mint returns a token" ;;
  *) echo "unknown judgement $1" ;;
  esac
}
area_repair_secret_index() { case "$1" in r2a) echo 0 ;; r2b) echo 1 ;; r2c) echo 2 ;; r2d) echo 3 ;; *) echo x ;; esac; }

# area_repair_judgement <id>: the ONE judge for that id, over AREA_EV. Green 0, red 1, an unknown id red.
area_repair_judgement() {
  local i
  case "${1:-}" in
  r2a | r2b | r2c | r2d)
    i="$(area_repair_secret_index "$1")"
    j_secret_ok "${AREA_EV[secret$i]:-?}" "${AREA_EV[ev$i]:-}" "${AREA_EV[area]:-}" "${AREA_EV[instance]:-}"
    ;;
  r2e) j_role_login "${AREA_EV[role]:-?}" "${AREA_EV[role_login]:-}" ;;
  r2f) j_login_works "${AREA_EV[role]:-?}" "${AREA_EV[login_as]:-}" ;;
  r3) j_pods_ready "${AREA_EV[area]:-?} pods" "${AREA_EV[pods_total]:-}" "${AREA_EV[pods_ready]:-}" ;;
  r4a) j_same "draft digest" "${AREA_EV[draft_saved]:-}" "${AREA_EV[draft_now]:-}" ;;
  r4b) j_token "mint" "${AREA_EV[mint_status]:-}" "${AREA_EV[mint_body]:-}" ;;
  *) echo "area_repair_judgement: unknown id '${1:-}'"; return 1 ;;
  esac
}

# area_repair_reds prints the ids whose judgement is RED over the current AREA_EV, space-separated.
area_repair_reds() {
  local id out=""
  for id in "${AREA_REPAIR_IDS[@]}"; do
    area_repair_judgement "$id" >/dev/null || out+=" $id"
  done
  printf '%s\n' "${out# }"
}

# ---------------------------------------------------------------------------
# The self-test of the repair judgements: NO cluster.
# ---------------------------------------------------------------------------

# area_ev_fixture_good fills AREA_EV with a recorded good record (what a repaired area reads as).
area_ev_fixture_good() {
  AREA_EV=(
    [instance]=x [area]=automation [role]=x_automation
    [secret0]=dci-x-mint-automation [secret1]=dci-x-rdb-automation
    [secret2]=dci-x-config-automation [secret3]=dci-x-config-automation-migrate
    [ev0]="1|automation|dcctl|instance|x|uid-1|41|" [ev1]="1|automation|dcctl|instance|x|uid-1|42|g7"
    [ev2]="1|automation|dcctl|instance|x|uid-1|43|" [ev3]="1|automation|dcctl|instance|x|uid-1|44|"
    [role_login]=t [login_as]=x_automation [pods_total]=1 [pods_ready]=1
    [draft_saved]=9e107d9d372bb682 [draft_now]=9e107d9d372bb682
    [mint_status]=200 [mint_body]='{"token":"abcdefghijklmnop","expiresAt":"2030-01-01T00:00:00Z"}'
  )
}

# area_repair_selftest: the good record is green on every judgement, and each recorded defect turns
# EXACTLY the judgement(s) it names red (so one missing Secret is never absorbed, and never spills into
# another Secret's judge). Prints a summary; calls fail on the first wrong answer.
area_repair_selftest() {
  local reds n=0 defect key val want
  area_ev_fixture_good
  reds="$(area_repair_reds)"
  [[ -z "$reds" ]] || fail "selftest: the recorded good repair record is red on: $reds"
  # "<defect name>|<AREA_EV key>|<value>|<ids that must be red, and only those>"
  local defects=(
    "missing mint Secret|ev0|0||||||||r2a"
    "missing rdb Secret|ev1|0||||||||r2b"
    "missing runtime config Secret|ev2|0||||||||r2c"
    "missing migrate config Secret|ev3|0||||||||r2d"
    "a foreign mint Secret (not dcctl's)|ev0|1|automation|helm|instance|x|uid-1|41||r2a"
    "another instance's rdb Secret|ev1|1|automation|dcctl|instance|y|uid-9|42||r2b"
    "missing role|role_login||r2e"
    "role present but NOLOGIN|role_login|f|r2e"
    "the old verifier: the login does not take the new password|login_as||r2f"
    "the area not Ready|pods_ready|0|r3"
    "no area pods at all|pods_total|0|r3"
    "lost draft (the area cannot answer)|draft_now||r4a"
    "a changed draft|draft_now|0000000000000000|r4a"
    "failed mint (refused)|mint_status|401|r4b"
    "failed mint (no answer)|mint_status||r4b"
  )
  for defect in "${defects[@]}"; do
    area_ev_fixture_good
    key="$(cut -d'|' -f2 <<<"$defect")"
    want="${defect##*|}"
    val="${defect#*|*|}"
    val="${val%|*}"
    AREA_EV[$key]="$val"
    reds="$(area_repair_reds)"
    [[ "$reds" == "$want" ]] || fail "selftest: the recorded defect '${defect%%|*}' is red on '$reds', wanted exactly '$want'"
    n=$((n + 1))
  done
  # A mint that answered 200 with no token in the body is a failed mint, too.
  area_ev_fixture_good
  AREA_EV[mint_body]='{}'
  [[ "$(area_repair_reds)" == r4b ]] || fail "selftest: a 200 with no token is not red on r4b alone"
  # The empty record is red on EVERY judgement: no reading is never a repair.
  AREA_EV=()
  [[ "$(area_repair_reds)" == "${AREA_REPAIR_IDS[*]}" ]] || fail "selftest: the EMPTY record is not red on every judgement: '$(area_repair_reds)'"
  # An id nobody declared is red, never a silent pass.
  area_ev_fixture_good
  if area_repair_judgement r9 >/dev/null; then fail "selftest: an unknown judgement id passed"; fi
  # The mint probe never pairs a fresh status with a stale body: a probe that answers 200 while its body
  # cannot be written reports NO status (the body path is made a directory so the write fails).
  local saved_tmp="${rig_tmp:-}" saved_probe
  saved_probe="$(declare -f mint_probe 2>/dev/null || true)"
  rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-mint-selftest.XXXXXX")"
  mint_probe() { printf '200\n{"token":"fresh"}\n'; }
  [[ "$(mint_status /dev/null)" == 200 && "$(mint_body)" == '{"token":"fresh"}' ]] || fail "selftest: a clean mint probe did not give its own status and body"
  printf 'stale\n' >"$rig_tmp/mint-body"
  mint_probe() { return 1; }
  [[ -z "$(mint_status /dev/null)" && -z "$(mint_body)" ]] || fail "selftest: a failed mint probe kept the previous attempt's body"
  rm -f "$rig_tmp/mint-body"
  mkdir "$rig_tmp/mint-body"
  mint_probe() { printf '200\n{"token":"fresh"}\n'; }
  [[ -z "$(mint_status /dev/null)" ]] || fail "selftest: a 200 was reported although its body could not be recorded"
  rm -rf "${rig_tmp:?}"
  rig_tmp="$saved_tmp"
  if [[ -n "$saved_probe" ]]; then eval "$saved_probe"; else unset -f mint_probe; fi
  echo "area repair judgements: ${#AREA_REPAIR_IDS[@]} judgements green on the good record, $((n + 2)) recorded defects each red on exactly its own judgement, the empty record red on all"
}

# ===========================================================================
# The cluster half. Everything below reads a cluster through the caller's k / curl_api.
# ===========================================================================

# The curl image the in-cluster mint probe runs, pinned by digest (hack/check-image-pins.sh). One pin for both
# rigs; each lets its own variable override it.
# shellcheck disable=SC2034 # read by the scripts that source this
AREA_RIG_CURL_IMAGE="curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b"

# area_rig_names sets the login and the four Secrets' names from $instance and $area (what dcctl writes:
# backend/cli/bootstrap/areamintsecret.go, areadbsecret.go, areaconfigsecret.go).
area_rig_names() {
  role="${instance}_${area}"
  mint_secret="dci-$instance-mint-$area"
  rdb_secret="dci-$instance-rdb-$area"
  cfg_secret="dci-$instance-config-$area"
  cfgm_secret="dci-$instance-config-$area-migrate"
  all_secrets=("$mint_secret" "$rdb_secret" "$cfg_secret" "$cfgm_secret")
  mint_key="credential"
  rdb_key="password"
}

# --- the instance's API -------------------------------------------------------

# gql <url> <token|-> <query> [variables-json] prints .data; a GraphQL error prints to stderr, returns 1.
gql() {
  local url="$1" token="$2" query="$3" vars="${4:-}" body resp auth=() op
  [[ -n "$vars" ]] || vars='{}'
  [[ "$token" == "-" ]] || auth=(-H "Authorization: Bearer $token")
  body="$(jq -n --arg q "$query" --argjson v "$vars" '{query: $q, variables: $v}')"
  resp="$(curl_api -X POST "$url" -H 'Content-Type: application/json' "${auth[@]}" --data-binary @- <<<"$body")" || true
  # What is reported is a FIXED summary: the operation, the response size, the error codes and the
  # scrubbed, truncated message. Never the raw body (a response can echo a token or a password).
  op="$(sed -nE 's/^[[:space:]]*(mutation|query)?[^{]*\{[[:space:]]*([A-Za-z_]+).*/\1 \2/p' <<<"$query")"
  read -r op <<<"$op" || true # first line only; no pipe into head under pipefail
  if [[ -z "$resp" ]] || ! jq -e . >/dev/null 2>&1 <<<"$resp"; then
    echo "gql ${op:-?}: no GraphQL response from $url ($(printf '%s' "$resp" | wc -c | tr -d ' ') bytes)" >&2
    return 1
  fi
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then
    gql_error_line "${op:-?}" "$resp" >&2
    return 1
  fi
  jq -c '.data' <<<"$resp"
}

adm() {
  admin_login
  gql "$um/admin/graphql" "$admin_token" "$@"
}
aq() { gql "$auto/graphql" "$tenant_token" "$@"; }
login() {
  gql "$um/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$1" --arg p "$2" '{e:$e,p:$p}')" | jq -r '.login.identityToken'
}

# admin_login signs in as the superuser whose password bootstrap kept in the instance's own Secret.
admin_login() {
  local now="$SECONDS" pw
  # Identity tokens use the instance's default 900s access-token TTL. Renew after ten minutes,
  # before sending a request, so admin mutations are never retried on a 401.
  if [[ -n "$admin_token" && -n "${admin_token_issued_at:-}" ]] &&
    ((now - admin_token_issued_at < 600)); then
    return 0
  fi
  pw="$(k -n "$namespace" get secret "dci-$instance-superuser" -o jsonpath='{.data.password}' | base64 -d)"
  [[ -n "$pw" ]] || fail "Secret $namespace/dci-$instance-superuser holds no superuser password"
  admin_token="$(login "superuser@devicechain.local" "$pw")"
  [[ -n "$admin_token" && "$admin_token" != null ]] || fail "could not sign in as the superuser"
  admin_token_issued_at="$now"
}

# gql_idem <gql args...>: like gql, but an "already exists" answer is success, so a make_tenant that died
# half-way can be run again instead of stranding the rig.
gql_idem() {
  local err rc=0
  err="$(gql "$@" 2>&1 >/dev/null)" || rc=$?
  ((rc == 0)) && return 0
  if grep -qiE 'already|exist|duplicate|conflict|unique' <<<"$err"; then note "already in place (${err:0:100})"; return 0; fi
  scrub_str "${err:0:300}" >&2
  echo >&2
  return 1
}
adm_idem() {
  admin_login
  gql_idem "$um/admin/graphql" "$admin_token" "$@"
}

# make_tenant <token>: a tenant, a role holding only intent:read, intent:write and device:read, and a member
# who holds only that role. Credentials live in $state_dir at 0600. Every step is idempotent and the
# member's password is saved BEFORE the identity is created, so a half-done run is simply run again.
make_tenant() {
  local t="$1" tier email="intent-rig@$1.test" pw ident tok mf="$state_dir/member-$1"
  # Keep the renewed token in this shell for the writes after the tier-reading subshell.
  admin_login
  tier="$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')"
  [[ -n "$tier" && "$tier" != null ]] || fail "the instance has no tenant tier"
  adm_idem 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$t" --arg tier "$tier" '{r:{token:$t,name:"Intent rig",tierToken:$tier}}')" || fail "could not create tenant $t"
  if [[ -s "$mf" ]]; then
    pw="$(sed -n 2p "$mf")"
  else
    pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
    printf '%s\n%s\n' "$email" "$pw" >"$mf"
    chmod 600 "$mf" 2>/dev/null || true
  fi
  adm_idem 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" || fail "could not create the member of $t"
  # The member first holds tenant-admin only to author the role; it is then left holding only the role.
  adm_idem 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t}')" || fail "could not add the membership of $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){setMembershipRoles(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t,r:["tenant-admin"]}')" >/dev/null || fail "could not give the member of $t the authoring role"
  ident="$(login "$email" "$pw")"
  tok="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tok" && "$tok" != null ]] || fail "could not enter tenant $t as its member"
  gql_idem "$um/graphql" "$tok" 'mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}' \
    "$(jq -n --arg t "$member_role" '{r:{token:$t,name:"Intent rig",authorities:["intent:read","intent:write","device:read"]}}')" ||
    fail "could not create the tenant role in $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){setMembershipRoles(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" --arg r "$member_role" '{e:$e,t:$t,r:[$r]}')" >/dev/null ||
    fail "could not narrow the member of $t to the intent role"
  : >"$state_dir/tenant-$t.done"
}

# enter <tenant>: a fresh access token for that tenant's member (tokens are short-lived; every stage
# that speaks GraphQL re-enters first).
enter() {
  local t="$1" email pw ident
  [[ -f "$state_dir/member-$t" ]] || fail "no saved member for tenant $t; run 'up'"
  email="$(sed -n 1p "$state_dir/member-$t")"
  pw="$(sed -n 2p "$state_dir/member-$t")"
  ident="$(login "$email" "$pw")"
  tenant_token="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tenant_token" && "$tenant_token" != null ]] || fail "could not enter tenant $t"
}

# A valid DRAFT spec (the shape core/intent accepts). The group need not exist to hold a draft.
draft_spec() {
  printf '%s' '{"target":{"groupToken":"intent-rig-group","groupVersion":1},"point":{"configKey":"dim"},"value":{"valueType":"LONG","value":"40"},"class":"SCHEDULE","ceiling":{"maxDevices":100},"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":50,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}'
}

create_draft() { # <tenant> <token>: idempotent, so a second walk meets the first one's draft and moves on
  enter "$1"
  if aq 'query($t:String!){intent(token:$t){lifecycle}}' "$(jq -n --arg t "$2" '{t:$t}')" 2>/dev/null | jq -e '.intent != null' >/dev/null 2>&1; then
    note "intent $2 already exists in $1"
    return 0
  fi
  aq 'mutation($r:IntentCreateRequest!){createIntent(request:$r){token lifecycle}}' \
    "$(jq -n --arg t "$2" --arg s "$(draft_spec)" '{r:{token:$t,name:"Intent rig draft",spec:$s}}')" >/dev/null ||
    fail "createIntent $2 in $1"
}

# draft_digest <tenant> <token> prints the draft digest, or nothing when the area cannot answer.
draft_digest() {
  enter "$1" 2>/dev/null || return 0
  aq 'query($t:String!){intent(token:$t){lifecycle draftDigest}}' "$(jq -n --arg t "$2" '{t:$t}')" 2>/dev/null |
    jq -r '.intent | select(.lifecycle == "DRAFT") | .draftDigest // empty' || true
}

# --- Secrets and pods ----------------------------------------------------------

# secret_ev <name> prints "exists|component|managed-by|owner-kind|instance|instance-uid|resourceVersion|generation".
secret_ev() {
  local j
  j="$(k -n "$namespace" get secret "$1" --ignore-not-found -o json)" || fail "cannot read Secret $1"
  if [[ -z "$j" ]]; then
    echo "0|||||||"
    return
  fi
  jq -r '(.metadata.annotations // {}) as $a | (.metadata.labels // {}) as $l | "1|\($l["app.kubernetes.io/component"] // "")|\($a["devicechain.io/managed-by"] // "")|\($a["devicechain.io/owner-kind"] // "")|\($a["devicechain.io/instance"] // "")|\($a["devicechain.io/instance-uid"] // "")|\(.metadata.resourceVersion)|\($a["devicechain.io/rdb-login-generation"] // "")"' <<<"$j"
}
ev_field() { cut -d'|' -f"$2" <<<"$1"; }
secret_digest() { # a digest of the DECODED value of one key of a Secret, never the value; NOTHING when absent
  local v
  v="$(k -n "$namespace" get secret "$1" --ignore-not-found -o json | jq -r --arg key "$2" '(.data // {})[$key] // empty')" || return 0
  digest_b64 "$v"
}
# secret_value_to <name> <key> <file>: the DECODED value of one key into a 0600 file (empty when absent).
secret_value_to() {
  local v
  v="$(k -n "$namespace" get secret "$1" --ignore-not-found -o json | jq -r --arg key "$2" '(.data // {})[$key] // empty')" || v=""
  (umask 077 && : >"$3")
  [[ -z "$v" ]] || printf '%s' "$v" | base64 -d >"$3"
}

# pods_ev <name prefix> prints "total ready started".
pods_ev() {
  k -n "$namespace" get pods -o json | jq -r --arg p "$1-" '
    [.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p))))] as $pods |
    "\($pods | length) \([$pods[] | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | length) \([$pods[].status.containerStatuses[]? | select(.state.running or .lastState.terminated or .started)] | length)"'
}

# --- the database -----------------------------------------------------------

pg_primary=""
pg_ns=""
find_pg() {
  [[ -z "$pg_primary" ]] || return 0
  local j
  j="$(k get clusters.postgresql.cnpg.io -A -o json | jq -r '[.items[] | select(.metadata.name == "dc-rdb")][0] // empty | "\(.metadata.namespace) \(.status.currentPrimary)"')"
  [[ -n "$j" ]] || fail "no CNPG cluster dc-rdb: cannot reach the relational database"
  pg_ns="${j% *}"
  pg_primary="${j#* }"
}
psql_in() { # <db> <sql>
  find_pg
  k -n "$pg_ns" exec "$pg_primary" -c postgres -- psql -U postgres -d "$1" -v ON_ERROR_STOP=1 -Atqc "$2" | tr -d '\r'
}
rdb_name=""
rdb_db() { # the database that holds the area's schema
  [[ -z "$rdb_name" ]] || {
    echo "$rdb_name"
    return
  }
  find_pg
  local d hit="" n
  for d in $(k -n "$pg_ns" exec "$pg_primary" -c postgres -- psql -U postgres -d postgres -Atqc "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'" | tr -d '\r'); do
    n="$(psql_in "$d" "SELECT count(*) FROM pg_namespace WHERE nspname = '$area'")" || continue
    if [[ "$n" == 1 ]]; then
      [[ -z "$hit" ]] || fail "more than one database holds the $area schema"
      hit="$d"
    fi
  done
  [[ -n "$hit" ]] || fail "no database holds the $area schema"
  rdb_name="$hit"
  echo "$hit"
}
# area_forget_db forgets the primary and the database found so far: after a rebuild they are another
# cluster's.
area_forget_db() {
  pg_primary=""
  pg_ns=""
  rdb_name=""
}
role_login() { psql_in postgres "SELECT rolcanlogin::text FROM pg_roles WHERE rolname = '$role'" | sed 's/^true$/t/;s/^false$/f/'; }
# role_login_as prints current_user as seen by a REAL connection that authenticates with the area's rdb
# Secret (over TCP from the CNPG primary's own pod, the password on stdin, never in an argument or a log);
# NOTHING when the login does not work.
role_login_as() {
  local pw out
  find_pg
  pw="$(k -n "$namespace" get secret "$rdb_secret" --ignore-not-found -o json | jq -r --arg key "$rdb_key" '(.data // {})[$key] // empty' | base64 -d)" || return 0
  [[ -n "$pw" ]] || return 0
  out="$(printf '%s\n' "$pw" | k -n "$pg_ns" exec -i "$pg_primary" -c postgres -- sh -c 'read -r PGPASSWORD; export PGPASSWORD; psql -h 127.0.0.1 -U "$1" -d "$2" -Atqc "SELECT current_user"' sh "$role" "$(rdb_db)" 2>/dev/null)" || return 0
  tr -d '\r' <<<"$out"
}
role_count() { psql_in postgres "SELECT count(*) FROM pg_roles WHERE rolname = '$role'"; }

# end_role_sessions_and_drop: what a database-only restore without globals leaves (no login), made in place.
end_role_sessions_and_drop() {
  psql_in postgres "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = '$role'" >/dev/null
  psql_in "$(rdb_db)" "DROP OWNED BY \"$role\"" >/dev/null
  psql_in postgres "DROP ROLE \"$role\"" >/dev/null
}

# --- the mint endpoint -------------------------------------------------------

# mint_probe <path> <credential file> prints the HTTP status, then the body on the following lines, from a pod
# IN the cluster (the endpoint is on the internal listener only). The credential goes in on stdin.
mint_probe() {
  local path="$1" file="$2"
  k -n "$namespace" run "area-rig-curl" --rm -i --quiet --restart=Never --image="$curl_image" --command -- sh -c \
    'read -r c; curl -s -o /tmp/b -w "%{http_code}\n" -X POST -H "X-DC-Area-Credential: $c" -H "Content-Type: application/json" -d "{\"authorities\":[\"device:read\"]}" "http://user-management.'"$namespace"'.svc:'"$um_internal_port$path"'"; cat /tmp/b' \
    <"$file" 2>/dev/null
}

# mint_status <credential file> [path] prints the HTTP status; the body goes to a file (a variable set inside
# the $(...) that captures the status would never reach the caller).
mint_status() {
  local out path="${2:-/auth/area-service-token}" body="$rig_tmp/mint-body"
  # One attempt, one body: an earlier attempt's body is removed first and a failed write prints NO status, so a
  # fresh status is never paired with a stale body (mint_body then reads empty and every judge is red).
  rm -f "$body" 2>/dev/null || true
  out="$(mint_probe "$path" "$1")" || out=""
  sed '1d' <<<"$out" 2>/dev/null >"$body" || { rm -f "$body" 2>/dev/null || true; return 0; }
  head -n1 <<<"$out" | tr -d '\r'
}
mint_body() { cat "$rig_tmp/mint-body" 2>/dev/null || true; }

# --- waits and restarts --------------------------------------------------------

# wait_for <seconds> <description> <command...>: poll, bounded; a timeout is a FAIL naming what was awaited.
wait_for() {
  local secs="$1" what="$2" t=0
  shift 2
  until "$@" >/dev/null 2>&1; do
    t=$((t + 3))
    ((t <= secs)) || fail "timed out after ${secs}s waiting for $what"
    sleep 3
  done
}

automation_ready() {
  local total ready
  read -r total ready _ <<<"$(pods_ev "$area")"
  [[ "${total:-0}" -ge 1 && "$total" == "$ready" ]]
}
pods_stuck_creating() {
  k -n "$namespace" get pods -o json | jq -e --arg p "$area-" '
    [.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p))))] as $pods |
    ($pods | length) >= 1 and all($pods[]; (.status.phase == "Pending") and ((.status.containerStatuses // []) | all(.state.waiting.reason == "ContainerCreating" or .state.waiting.reason == "PodInitializing")))'
}

# restart_area deletes the area's live pods. NOT `rollout restart`: the chart renders RollingUpdate with
# maxUnavailable 0 / maxSurge 1, so at replicas 1 the old pod keeps serving while the new one cannot become
# Ready, and every judge would be reading the surviving old pod.
restart_area() {
  local pods pod
  pods="$(k -n "$namespace" get pods -o json | jq -r --arg p "$area-" '.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.name')"
  [[ -n "$pods" ]] || fail "no live $area pod to delete"
  for pod in $pods; do k -n "$namespace" delete pod "$pod" --wait=true >/dev/null; done
}

# --- the repair evidence ---------------------------------------------------------

# area_repair_gather <tenant> <draft token> <saved draft digest> [credential file]: reads the cluster into
# AREA_EV, one reading per judgement. The mint is probed with the credential file given, or, with none,
# with the value the area's mint Secret holds NOW (written to a 0600 file under $rig_tmp, never printed).
area_repair_gather() {
  local tenant="$1" token="$2" saved="$3" cred="${4:-}" i s total ready
  AREA_EV=([instance]="$instance" [area]="$area" [role]="$role")
  i=0
  for s in "${all_secrets[@]}"; do
    AREA_EV[secret$i]="$s"
    AREA_EV[ev$i]="$(secret_ev "$s")"
    i=$((i + 1))
  done
  AREA_EV[role_login]="$(role_login)"
  AREA_EV[login_as]="$(role_login_as)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  AREA_EV[pods_total]="${total:-}"
  AREA_EV[pods_ready]="${ready:-}"
  AREA_EV[draft_saved]="$saved"
  AREA_EV[draft_now]="$(draft_digest "$tenant" "$token")"
  if [[ -z "$cred" ]]; then
    cred="$rig_tmp/mint-now"
    secret_value_to "$mint_secret" "$mint_key" "$cred"
  fi
  AREA_EV[mint_status]="$(mint_status "$cred")"
  AREA_EV[mint_body]="$(mint_body)"
}
