# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Sourced, not run. The judges, the tables and the verdict of the public share-link rig, shared by
# the two scripts that run its stages:
#
#   hack/sharelink-rig.sh   S-LOG and S-HDR, on a fresh instance built from this tree (kind cluster
#                           dc-sharerig), and the verdict over all three stages
#   hack/upgrade-rig.sh     S-ROLL (`sharelinks-seed` before the upgrade, `sharelinks` after it), on
#                           the upgrade drill's v1.13.0 baseline, because only that rig installs a
#                           previous release and keeps one of its pods serving beside the new ones
#
# One copy, so the stage that writes a mark and the verdict that reads it cannot disagree on what a
# stage or a control is. Every mark is tied to the commit it was recorded at (as hack/intent-rig.sh
# does): a mark from another commit says nothing about this tree, and the verdict refuses it.
#
# THE JUDGES are plain functions of recorded evidence (strings, or files a stage wrote). Each prints
# one line and returns 0 (green) or 1 (red). EMPTY evidence is never green: a judge that read nothing
# measured nothing. NO JUDGE PRINTS A CREDENTIAL: the leak judge names the file, the line number and
# which form of which credential it found, never the line.
#
# CONTRACT. The pure half needs bash 4+, grep, sed, awk, tr, base64, od, jq and git (git only for the
# HEAD sha). The cluster half (sl_plant_go_image) also needs go, ko and the caller's `fail` and `note`.
# The caller sets sl_repo_root before sourcing; sl_state defaults under it.

# ---------------------------------------------------------------------------
# Output hygiene
# ---------------------------------------------------------------------------

# A share-link credential is dcsl1_ and 43 base64url characters. Nothing either rig prints may carry
# one (or a bearer value, or a JWT): every say/note/pass/red line goes through sl_scrub_str.
SL_SCRUB_RULES=(
  -e 's#dcsl1_[A-Za-z0-9_-]+#dcsl1_[redacted]#g'
  -e 's#([Bb]earer|[Bb]asic)[[:space:]]+[A-Za-z0-9._~+/=-]+#\1 [redacted]#g'
  -e 's#[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}#[redacted-jwt]#g'
  -e 's#("(password|secret|token|accessToken|identityToken|credential|authorization)"[[:space:]]*:[[:space:]]*)"[^"]*"#\1"[redacted]"#Ig'
)
sl_scrub() { sed -u -E "${SL_SCRUB_RULES[@]}"; }
sl_scrub_str() { printf '%s' "$*" | sl_scrub; }

sl_is_num() { [[ "${1:-}" =~ ^[0-9]+$ ]]; }

# jq on Windows writes CRLF unless told not to; -b is that switch where it exists.
sl_jq() { if command jq -b -n 1 >/dev/null 2>&1; then command jq -b "$@"; else command jq "$@"; fi; }

# ---------------------------------------------------------------------------
# The tables. Data, so the selftest can check them against each other.
# ---------------------------------------------------------------------------

SL_STAGES=(S-LOG S-HDR S-ROLL)

# The rig each stage runs in, for the verdict's "how to run it" line.
declare -A SL_STAGE_RUNNER=(
  [S-LOG]="hack/sharelink-rig.sh run"
  [S-HDR]="hack/sharelink-rig.sh run"
  [S-ROLL]="hack/sharelink-rig.sh roll"
)

declare -A SL_STAGE_CONTROLS=(
  [S-LOG]="N1 N2"
  [S-HDR]="N3 N4"
  [S-ROLL]="N5 N6"
)

# The judge(s) that must go red for each planted defect.
declare -A SL_CONTROL_JUDGES=(
  [N1]="sl_j_no_credential"
  [N2]="sl_j_no_credential"
  [N3]="sl_j_headers"
  [N4]="sl_j_headers"
  [N5]="sl_j_pod_ready"
  [N6]="sl_j_http"
)

# The expectations of each control, one mark each (control-<N>-<key>). The verdict requires every one.
#   N1 leak    the credential is found in the capture (Traefik's access log keeps the request headers)
#   N2 leak    the credential is found in the capture (dashboard-management logs a refused request's headers)
#   N3 page    /dash/share.html is served without its header policy (the image's nginx runs its stock config)
#   N4 s400    the 400 (bad document) goes out without the security headers
#   N4 s405    the 405 (GET) goes out without the security headers
#   N5 ready   a v1.13 dashboard-management pod, its opt-in planted in the shared instance document, is not Ready
#   N6 hazard  the link survives the old pod's re-save of the audience (no ShareSince comparison): not 404
declare -A SL_CONTROL_EXPECT=(
  [N1]="leak"
  [N2]="leak"
  [N3]="page"
  [N4]="s400 s405"
  [N5]="ready"
  [N6]="hazard"
)

# Every judge. The selftest requires each to have at least one recorded pass and one recorded fail.
SL_JUDGES=(
  sl_j_http sl_j_text_has sl_j_count_ge sl_j_sources sl_j_correlated sl_j_no_credential sl_j_headers
  sl_j_values sl_j_gql sl_j_pod_through sl_j_pod_ready sl_j_marks_current sl_j_verdict
)

# The header policy each response must carry, as sl_j_headers specs (see there).
# The anonymous viewer document (frontend/deploy/nginx.conf, location = /dash/share.html).
SL_PAGE_HEADERS=(
  "csp:frame-ancestors 'none'" "csp:script-src 'self'" "csp:default-src 'none'"
  "x-frame-options=DENY" "referrer-policy=no-referrer" "x-content-type-options=nosniff" "cache-control=no-store"
)
# The public endpoint, on every status it answers (model/public_share.go). `cache-control=no-store`
# requires exactly ONE Cache-Control header with exactly that value, so an ingress that adds a cache
# header of its own beside it, or replaces it, is red; Expires and Age are an ingress cache speaking.
SL_API_HEADERS=(
  "cache-control=no-store" "referrer-policy=no-referrer" "x-content-type-options=nosniff"
  "csp:default-src 'none'" "csp:frame-ancestors 'none'" "x-robots-tag=noindex" "!expires" "!age"
)
SL_API_429_HEADERS=("${SL_API_HEADERS[@]}" "retry-after?")

# ---------------------------------------------------------------------------
# The judges
# ---------------------------------------------------------------------------

# sl_j_http <label> <got> <want>: an HTTP status was exactly the wanted one.
sl_j_http() {
  [[ "${2:-}" =~ ^[0-9]{3}$ && "${3:-}" =~ ^[0-9]{3}$ ]] || { echo "$1: HTTP status '${2:-}' (wanted '${3:-}') is not a status; the probe did not answer"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: HTTP $2, wanted $3"; return 1; }
  echo "$1: HTTP $2"
}

# sl_j_text_has <label> <text> <needle>
sl_j_text_has() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: no output to read (or no needle)"; return 1; }
  grep -qF -- "$3" <<<"$2" || { echo "$1: the output does not contain '$3'"; return 1; }
  echo "$1: the output contains '$3'"
}

# sl_j_count_ge <label> <got> <min>
sl_j_count_ge() {
  sl_is_num "${2:-}" && sl_is_num "${3:-}" || { echo "$1: '${2:-}' or minimum '${3:-}' is not a number"; return 1; }
  ((${2} >= ${3})) || { echo "$1: $2, wanted at least $3"; return 1; }
  echo "$1: $2 (at least $3)"
}

# sl_j_sources <label> <capture dir> <source>...: every named source was captured, as <dir>/<source>.log,
# and holds at least one line. A source that is missing or empty means the capture did not read it, and
# "the credential appears nowhere" over a source never read is the way a broken capture passes.
sl_j_sources() {
  local label="$1" dir="${2:-}" s missing="" n=0
  shift 2 || true
  [[ -n "$dir" && -d "$dir" ]] || { echo "$label: no capture directory '$dir'"; return 1; }
  (($# >= 1)) || { echo "$label: no source was named"; return 1; }
  for s in "$@"; do
    if [[ ! -s "$dir/$s.log" ]] || ! grep -q '[^[:space:]]' "$dir/$s.log"; then missing+=" $s"; else n=$((n + 1)); fi
  done
  [[ -z "$missing" ]] || { echo "$label: nothing captured from:$missing"; return 1; }
  echo "$label: $n sources captured, each non-empty"
}

# sl_j_correlated <label> <requests file> <ingress access log> <upstream pod IPs> <slack ms>
#
# Every request the stage sent must have a line in the ingress's access log (Traefik, JSON format): the
# same method, path (or the path the route rewrote it to) and status, a start time within <slack> of the moment the rig sent it, and an
# upstream service whose name carries the expected area. A request answered by dashboard-management must
# name, as its upstream address, one of <upstream pod IPs>: the pods whose own logs the capture holds, so
# each request is tied to a log that was read. All the matched lines must share ONE client address (the
# rig's own): a correlation that matched lines from several clients matched something else.
#
# The requests file has one request per line: <name> <epoch ms> <method> <path> <status> <service>.
sl_j_correlated() {
  local label="$1" reqs="${2:-}" alog="${3:-}" ips=" ${4:-} " slack="${5:-}" name t method path status svc
  local hit addr n=0 bad="" hosts=""
  [[ -s "$reqs" ]] || { echo "$label: no request was recorded"; return 1; }
  [[ -s "$alog" ]] || { echo "$label: the ingress access log is empty"; return 1; }
  sl_is_num "$slack" || { echo "$label: slack '$slack' is not a number"; return 1; }
  [[ -n "${4:-}" ]] || { echo "$label: no upstream pod address to tie the requests to"; return 1; }
  while read -r name t method path status svc; do
    [[ -n "${name:-}" ]] || continue
    n=$((n + 1))
    hit="$(sl_jq -rR --argjson t "$t" --argjson slack "$slack" --arg m "$method" --arg p "$path" --argjson s "$status" --arg svc "$svc" '
      fromjson? // empty
      | select(type == "object" and (.StartUTC | type) == "string")
      | ((.RequestPath // "") | split("?")[0]) as $rp
      | select(.RequestMethod == $m and .DownstreamStatus == $s
               and ($rp == $p or ($rp != "" and $rp != "/" and ($p | endswith($rp)))))
      | select(((.ServiceName // "") + " " + (.ServiceURL // "")) | contains($svc))
      | ((.StartUTC | sub("[.][0-9]+"; "") | fromdateiso8601) * 1000) as $ms
      | select(($ms - $t) <= ($slack + 1000) and ($t - $ms) <= ($slack + 1000))
      | [(.ClientHost // ""), ((.ServiceAddr // "") | split(":")[0])] | join("|")' <"$alog" 2>/dev/null | sed -n '1p')"
    if [[ -z "$hit" ]]; then bad+=" $name($method $path $status)"; continue; fi
    [[ -n "${hit%%|*}" ]] || { bad+=" $name(no client address)"; continue; }
    hosts+="${hit%%|*}"$'\n'
    addr="${hit#*|}"
    if [[ "$svc" == dashboard-management && ( -z "$addr" || "$ips" != *" $addr "* ) ]]; then
      bad+=" $name(served by ${addr:-no recorded upstream}, not a pod whose log was captured)"
    fi
  done <"$reqs"
  ((n >= 1)) || { echo "$label: no request was recorded"; return 1; }
  [[ -z "$bad" ]] || { echo "$label: no correlated ingress line for:$bad"; return 1; }
  [[ "$(sort -u <<<"${hosts%$'\n'}" | wc -l | tr -d ' ')" == 1 ]] ||
    { echo "$label: the matched lines come from more than one client address"; return 1; }
  echo "$label: all $n requests have a correlated ingress line from one client, each API request served by a captured pod"
}

# sl_needles <credential> prints the forms the leak judge searches for, one per line as <form>\t<needle>:
# the whole credential; its base64url body without the dcsl1_ prefix; the decoded secret re-encoded as
# standard base64 (unpadded, so the padded form matches too) and as hex; and the body's first 20
# characters (120 bits: a truncated log line still leaks most of the secret, and no accident matches it).
sl_needles() {
  local cred="$1" body std pad hex
  [[ "$cred" == dcsl1_?* ]] || return 1
  body="${cred#dcsl1_}"
  printf 'credential\t%s\n' "$cred"
  printf 'body\t%s\n' "$body"
  std="$(tr '_-' '/+' <<<"$body")"
  [[ "$std" == "$body" ]] || printf 'std-base64\t%s\n' "$std"
  pad="$std"
  while ((${#pad} % 4)); do pad+="="; done
  # GNU base64 refuses a body whose last character carries stray bits (an issued credential has none),
  # so its status does not decide whether there is a hex form: the bytes it printed do.
  hex="$({ base64 -d <<<"$pad" 2>/dev/null || true; } | od -An -tx1 | tr -d ' \n')" || hex=""
  [[ -z "$hex" ]] || printf 'hex\t%s\n' "$hex"
  ((${#body} < 20)) || printf 'body-prefix\t%s\n' "${body:0:20}"
}

# sl_j_no_credential <label> <capture dir> <credentials file>: no file of the capture holds any form of any
# credential of the file (one per line). It names where a form was found, never the line itself. An empty
# capture or no credential to look for is red: it would be a pass over nothing.
sl_j_no_credential() {
  local label="$1" dir="${2:-}" creds="${3:-}" f cred form needle line k=0 nfiles=0 found=""
  [[ -n "$dir" && -d "$dir" ]] || { echo "$label: no capture directory '$dir'"; return 1; }
  [[ -s "$creds" ]] || { echo "$label: no credential to look for"; return 1; }
  for f in "$dir"/*; do [[ -s "$f" ]] && nfiles=$((nfiles + 1)); done
  ((nfiles >= 1)) || { echo "$label: the capture is empty"; return 1; }
  while IFS= read -r cred; do
    [[ -n "$cred" ]] || continue
    k=$((k + 1))
    sl_needles "$cred" >/dev/null || { echo "$label: credential #$k is not a share-link credential"; return 1; }
    while IFS=$'\t' read -r form needle; do
      for f in "$dir"/*; do
        [[ -s "$f" ]] || continue
        line="$(grep -nF -- "$needle" "$f" 2>/dev/null | sed -n '1p' | cut -d: -f1)" || line=""
        [[ -z "$line" ]] || found+=" the $form of credential #$k in ${f##*/}:$line;"
      done
    done < <(sl_needles "$cred")
  done <"$creds"
  ((k >= 1)) || { echo "$label: no credential to look for"; return 1; }
  [[ -z "$found" ]] || { echo "$label: FOUND${found%;}"; return 1; }
  echo "$label: no form of $k credential(s) in $nfiles captured file(s)"
}

# sl_j_headers <label> <wanted status> <response header dump> <spec>...
#
# The dump is what `curl -D` wrote (CRLF lines; when there are several blocks, the last is the response).
# Each spec is one of:
#   name=value      exactly ONE header of that name, with exactly that value
#   name?           the header is present
#   !name           the header is absent
#   csp:directive   the (single) Content-Security-Policy has exactly that directive
# Names are matched case-insensitively. A status other than the wanted one is red on its own: the
# probe did not produce the response it was meant to judge.
sl_j_headers() {
  local label="$1" want="${2:-}" dump="${3:-}" status spec name value got n bad="" block csp d have
  shift 3 || true
  [[ -n "$dump" ]] || { echo "$label: no response headers were recorded"; return 1; }
  block="$(tr -d '\r' <<<"$dump" | awk '/^HTTP\// { buf = "" } { buf = buf $0 "\n" } END { printf "%s", buf }')"
  status="$(awk 'NR == 1 { print $2 }' <<<"$block")"
  [[ "$status" =~ ^[0-9]{3}$ ]] || { echo "$label: the dump has no status line"; return 1; }
  [[ "$status" == "$want" ]] || { echo "$label: HTTP $status, wanted $want"; return 1; }
  (($# >= 1)) || { echo "$label: no header was required"; return 1; }
  # header_values <name>: every value of that header, one per line.
  header_values() { awk -v want="$1" 'NR > 1 && index($0, ":") { n = tolower(substr($0, 1, index($0, ":") - 1)); v = substr($0, index($0, ":") + 1); sub(/^[ \t]+/, "", v); sub(/[ \t]+$/, "", v); if (n == want) print v }' <<<"$block"; }
  for spec in "$@"; do
    case "$spec" in
    csp:*)
      d="${spec#csp:}"
      csp="$(header_values content-security-policy)"
      n="$(grep -c . <<<"$csp" || true)"
      if [[ "$n" != 1 ]]; then bad+=" Content-Security-Policy ($n headers, wanted one);"; continue; fi
      have=0
      while IFS= read -r got; do
        got="$(sed -E 's/^[[:space:]]+//; s/[[:space:]]+$//; s/[[:space:]]+/ /g' <<<"$got")"
        [[ "$got" != "$d" ]] || have=1
      done < <(tr ';' '\n' <<<"$csp")
      ((have)) || bad+=" CSP directive \"$d\";"
      ;;
    '!'*)
      name="$(tr '[:upper:]' '[:lower:]' <<<"${spec#!}")"
      [[ -z "$(header_values "$name")" ]] || bad+=" $name present;"
      ;;
    *'?')
      name="$(tr '[:upper:]' '[:lower:]' <<<"${spec%\?}")"
      [[ -n "$(header_values "$name")" ]] || bad+=" $name;"
      ;;
    *=*)
      name="$(tr '[:upper:]' '[:lower:]' <<<"${spec%%=*}")" value="${spec#*=}"
      got="$(header_values "$name")"
      n="$(grep -c . <<<"$got" || true)"
      if [[ "$n" == 0 ]]; then bad+=" $name: $value;"
      elif [[ "$n" != 1 ]]; then bad+=" $name ($n headers, wanted exactly one);"
      elif [[ "$got" != "$value" ]]; then bad+=" $name is '$got', wanted '$value';"
      fi
      ;;
    *) echo "$label: unreadable spec '$spec'"; return 1 ;;
    esac
  done
  [[ -z "$bad" ]] || { echo "$label: HTTP $status is missing or wrong:${bad%;}"; return 1; }
  echo "$label: HTTP $status carries all $# required header facts"
}

# sl_j_values <label> <board response> <latest response> <history response> <expect "widget=value,...">
#
# The reads a viewer makes return REAL answers: every series of the board is available; the latest
# sample of each named widget's series is exactly the value the rig's device posted last; every
# series has at least one history bucket. The widget ids map to series ids through the board's own
# payload, since the public answer does not say which measurement a series is.
sl_j_values() {
  local label="$1" board="${2:-}" latest="${3:-}" history="${4:-}" expect="${5:-}" pair w v sid got bad="" nser
  [[ -n "$board" && -n "$latest" && -n "$history" && -n "$expect" ]] || { echo "$label: a read or the expectation is empty"; return 1; }
  nser="$(sl_jq -r '.data.sharedDashboard.series | if type == "array" then length else empty end' <<<"$board" 2>/dev/null)" || nser=""
  sl_is_num "$nser" && ((nser >= 1)) || { echo "$label: the board lists no series"; return 1; }
  [[ "$(sl_jq -r '[.data.sharedDashboard.series[].available] | all' <<<"$board" 2>/dev/null)" == true ]] ||
    bad+=" a series of the board is not available;"
  IFS=',' read -ra pairs <<<"$expect"
  for pair in "${pairs[@]}"; do
    w="${pair%%=*}" v="${pair#*=}"
    sid="$(sl_jq -r --arg w "$w" '.data.sharedDashboard.payload.widgets[]? | select(.id == $w) | .series[0] // empty' <<<"$board" 2>/dev/null)" || sid=""
    if [[ -z "$sid" ]]; then bad+=" widget $w reads no series;"; continue; fi
    got="$(sl_jq -r --arg s "$sid" '.data.sharedLatest[]? | select(.seriesId == $s) | .sample.value // "none"' <<<"$latest" 2>/dev/null)" || got=""
    awk -v a="$got" -v b="$v" 'BEGIN { exit !(a != "" && a != "none" && a + 0 == b + 0) }' ||
      bad+=" latest of $w is '${got:-absent}', wanted $v;"
  done
  [[ "$(sl_jq -r --argjson n "$nser" '(.data.sharedHistory // []) as $h | ($h | length) == $n and ([$h[].buckets | length >= 1] | all)' <<<"$history" 2>/dev/null)" == true ]] ||
    bad+=" a series has no history bucket;"
  [[ -z "$bad" ]] || { echo "$label:${bad%;}"; return 1; }
  echo "$label: $nser series available, latest values exact, history present"
}

# sl_j_gql <label> <HTTP status> <response body> <jq filter that must print true>
sl_j_gql() {
  local label="$1" status="${2:-}" body="${3:-}" filter="${4:-}" errs
  [[ "$status" =~ ^[0-9]{3}$ ]] || { echo "$label: no HTTP status; the request did not answer"; return 1; }
  [[ "$status" == 200 ]] || { echo "$label: HTTP $status"; return 1; }
  [[ -n "$body" ]] && sl_jq -e . >/dev/null 2>&1 <<<"$body" || { echo "$label: the response is not JSON"; return 1; }
  errs="$(sl_jq -r '[.errors[]?.message] | join("; ")' <<<"$body" 2>/dev/null)" || errs=""
  [[ -z "$errs" ]] || { echo "$label: errors: $(sl_scrub_str "$errs")"; return 1; }
  [[ -n "$filter" && "$(sl_jq -r "$filter" <<<"$body" 2>/dev/null)" == true ]] || { echo "$label: the answer does not satisfy $filter"; return 1; }
  echo "$label: HTTP 200, $filter"
}

# sl_j_pod_through <label> <pod UID recorded before> <pod UID now> <restarts> <ready true|false>: the SAME
# pod is still there, never restarted, and Ready. A missing reading is red.
sl_j_pod_through() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a pod UID was not read"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: the pod was replaced ($2 -> $3)"; return 1; }
  sl_is_num "${4:-}" || { echo "$1: restart count '${4:-}' is not a number"; return 1; }
  ((${4} == 0)) || { echo "$1: the pod restarted $4 time(s)"; return 1; }
  [[ "${5:-}" == true ]] || { echo "$1: the pod is not Ready (${5:-no reading})"; return 1; }
  echo "$1: the same pod, never restarted, Ready"
}

# sl_j_pod_ready <label> <ready true|false> <restarts>: a pod that has just (re)started is Ready and has not
# crashed on its way there.
sl_j_pod_ready() {
  case "${2:-}" in
  true) ;;
  false) echo "$1: not Ready"; return 1 ;;
  *) echo "$1: readiness '${2:-}' was not read"; return 1 ;;
  esac
  sl_is_num "${3:-}" || { echo "$1: restart count '${3:-}' is not a number"; return 1; }
  ((${3} == 0)) || { echo "$1: Ready, but only after $3 restart(s)"; return 1; }
  echo "$1: Ready, no restart"
}

# sl_j_marks_current <head sha> <lines "mark-name sha">: marks exist and all were recorded at THIS commit.
sl_j_marks_current() {
  local head="${1:-}" name sha stale="" n=0
  [[ -n "$head" && "$head" != unknown ]] || { echo "marks: HEAD is unknown, so no mark can be tied to this commit"; return 1; }
  while read -r name sha; do
    [[ -n "$name" ]] || continue
    n=$((n + 1))
    [[ "$sha" == "$head" ]] || stale+=" $name($sha)"
  done <<<"${2:-}"
  ((n >= 1)) || { echo "marks: none recorded"; return 1; }
  [[ -z "$stale" ]] || { echo "marks from another commit than $head:$stale"; return 1; }
  echo "marks: $n, all recorded at $head"
}

# sl_j_verdict <passed stages> <red expectations "N:key">: every stage passed and every expectation of
# every control of every stage went red. There is no skip: a stage that did not run is a stage that did
# not pass, and the verdict names how to run it.
sl_j_verdict() {
  local passed=" ${1:-} " reds=" ${2:-} " s c k bad="" n=0
  for s in "${SL_STAGES[@]}"; do
    if [[ "$passed" != *" $s "* ]]; then bad+="$s did not pass (run: ${SL_STAGE_RUNNER[$s]}); "; continue; fi
    n=$((n + 1))
    for c in ${SL_STAGE_CONTROLS[$s]}; do
      [[ -n "${SL_CONTROL_EXPECT[$c]:-}" ]] || { bad+="$s: control $c has no expectations; "; continue; }
      for k in ${SL_CONTROL_EXPECT[$c]}; do
        [[ "$reds" == *" $c:$k "* ]] || bad+="$s: control $c expectation $k never went red; "
      done
    done
  done
  if [[ -n "$bad" ]]; then echo "verdict: ${bad%; }"; return 1; fi
  echo "verdict: all $n stages passed and every expectation of every control went red"
}

# ---------------------------------------------------------------------------
# Marks: a stage pass or a control expectation, tied to the commit it was recorded at
# ---------------------------------------------------------------------------

sl_state="${DC_SHARELINK_RIG_STATE:-${sl_repo_root:?sl_repo_root must be set before sourcing}/.run/sharelink-rig}"
sl_marks="$sl_state/marks"
sl_head="$(git -C "$sl_repo_root" rev-parse --short=10 HEAD 2>/dev/null || echo unknown)"

sl_mark() { mkdir -p "$sl_marks"; printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$sl_head" >"$sl_marks/$1"; }
sl_marked() { [[ -f "$sl_marks/$1" && "$sl_head" != unknown && "$(awk 'NR == 1 { print $2 }' "$sl_marks/$1")" == "$sl_head" ]]; }
# sl_clear_stage <stage>: forget the stage's pass and every expectation of its controls, before it runs again.
sl_clear_stage() {
  local c k
  rm -f "$sl_marks/stage-$1"
  for c in ${SL_STAGE_CONTROLS[$1]}; do
    for k in ${SL_CONTROL_EXPECT[$c]}; do rm -f "$sl_marks/control-$c-$k"; done
  done
}
sl_passed_from_marks() {
  local s out=""
  for s in "${SL_STAGES[@]}"; do if sl_marked "stage-$s"; then out+=" $s"; fi; done
  printf '%s\n' "$out"
}
sl_reds_from_marks() {
  local c k out=""
  for c in "${!SL_CONTROL_EXPECT[@]}"; do
    for k in ${SL_CONTROL_EXPECT[$c]}; do if sl_marked "control-$c-$k"; then out+=" $c:$k"; fi; done
  done
  printf '%s\n' "$out"
}
sl_mark_lines() {
  local f
  [[ -d "$sl_marks" ]] || return 0
  for f in "$sl_marks"/*; do [[ -f "$f" ]] && printf '%s %s\n' "${f##*/}" "$(awk 'NR == 1 { print $2 }' "$f")"; done
}

# sl_green <stage> <label> <judge> <args...>: the judge must be GREEN, or the stage fails (the caller's fail).
sl_green() {
  local stage="$1" label="$2" out
  shift 2
  out="$("$@")" || fail "$stage: $label: $(sl_scrub_str "$out")"
  printf '\033[1;32m    PASS %s\033[0m\n' "$(sl_scrub_str "$stage: $label: $out")"
}

# sl_expect_red <N> <key> <label> <judge> <args...>: the defect has been planted; the judge must go RED, and
# the expectation is marked. A judge that stays green is a rig that cannot fail, and that is the finding.
sl_expect_red() {
  local n="$1" key="$2" label="$3" out
  shift 3
  [[ " ${SL_CONTROL_EXPECT[$n]:-} " == *" $key "* ]] || fail "rig bug: control $n has no expectation '$key'"
  if out="$("$@")"; then fail "control $n/$key ($label): the judge stayed GREEN on the planted defect: $(sl_scrub_str "$out")"; fi
  [[ -n "$out" ]] || fail "control $n/$key ($label): the judge went red but said nothing about why"
  printf '\033[1;33m    RED (as designed) %s\033[0m\n' "$(sl_scrub_str "$n/$key: $label: $out")"
  sl_mark "control-$n-$key"
}

# sl_need_http <label> <reading>: the evidence under a control must be a real reading.
sl_need_http() { [[ "${2:-}" =~ ^[1-9][0-9]{2}$ ]] || fail "control reading '$1' is '${2:-}', not an HTTP status: the probe did not answer, so a red judge would prove nothing"; }

# ---------------------------------------------------------------------------
# Planted builds (cluster half)
# ---------------------------------------------------------------------------

# sl_plant_go_image <service> <relative file> <perl program> <image repo> <tag>: builds <service> from a
# DETACHED worktree of HEAD with <perl program> applied to <relative file>, as <image repo>:<tag>, and
# removes the worktree. The program must `die` unless every substitution it makes happened exactly once,
# so a source that moved fails the build instead of shipping an image with no defect in it. The working
# tree's own changes under backend/ are carried over first, so the planted image differs from the one
# under test by the planted change alone. The tree under test is never edited.
sl_plant_go_image() {
  local service="$1" file="$2" prog="$3" repo="$4" tag="$5" wt rc=0
  wt="$(mktemp -d "${TMPDIR:-/tmp}/dc-sharelink-plant.XXXXXX")"
  rmdir "$wt"
  git -C "$sl_repo_root" worktree add --detach "$wt" HEAD >/dev/null 2>&1 || fail "could not add the planted worktree"
  (
    set -e
    if ! git -C "$sl_repo_root" diff --quiet HEAD -- backend; then git -C "$sl_repo_root" diff HEAD -- backend | git -C "$wt" apply; fi
    perl -0777 -i -pe "$prog" "$wt/$file"
    cd "$wt/backend/services/$service"
    go build ./...
    KO_DOCKER_REPO="$repo" KO_CONFIG_PATH="$wt/.ko.yaml" ko build --bare --tags "$tag" --platform linux/amd64 ./ >/dev/null
  ) || rc=$?
  git -C "$sl_repo_root" worktree remove --force "$wt" >/dev/null 2>&1 || true
  git -C "$sl_repo_root" worktree prune >/dev/null 2>&1 || true
  ((rc == 0)) || fail "the planted $service ($file) did not plant or did not build; a control without its defect proves nothing"
  note "built the planted $service as $repo:$tag"
}

# The planted defects' source edits. Each dies unless it changed exactly what it names. They are read by
# name (sl_selftest_plants) and by the stages that build them, so shellcheck cannot see every use.
# shellcheck disable=SC2034
# N2: dashboard-management logs the request's headers when a public request is refused (the unknown,
# revoked or expired link's 404), so a refused credential reaches the pod log.
SL_PLANT_N2='
  $a = s{(\t\tlink, err := api\.OpenShareLink\(ctx, presented\)\n\t\tif err != nil \{\n)}{$1\t\t\tlog.Warn().Interface("headers", r.Header).Msg("public share request refused")\n};
  $b = s{(\t"github.com/google/uuid"\n)}{$1\t"github.com/rs/zerolog/log"\n};
  die "N2 planted $a and $b substitutions, wanted 1 and 1\n" unless $a == 1 && $b == 1;'
# N4: the security headers are set only once the credential has parsed, so the 400 (bad document) and the
# 405 (GET) answer without them.
# shellcheck disable=SC2034
SL_PLANT_N4='
  $a = s{(\t\th\.Set\("Cache-Control", "no-store"\)\n.*?\t\th\.Set\("X-Robots-Tag", "noindex"\)\n)}{}s; $block = $1;
  $b = s{(\t\tdigest, ok := policy\.Key\.ShareLinkDigest\(presented\)\n\t\tif !ok \{\n\t\t\twritePublicError\(w, http\.StatusNotFound, ErrShareLinkUnavailable\.Error\(\)\)\n\t\t\treturn\n\t\t\}\n)}{$1$block};
  die "N4 planted $a and $b substitutions, wanted 1 and 1\n" unless $a == 1 && $b == 1;'
# N6: OpenShareLink no longer compares the share row's created_at with the link's pinned ShareSince, so a
# re-saved audience (a v1.13 pod deletes and re-inserts every share row) does not end the link.
# shellcheck disable=SC2034
SL_PLANT_N6='
  $a = s{(\.Take\(&share\)\.Error; err != nil) \|\|\n\t\t!share\.CreatedAt\.Equal\(link\.ShareSince\) \{}{$1 \{};
  die "N6 planted $a substitutions, wanted 1\n" unless $a == 1;'

# ---------------------------------------------------------------------------
# selftest: NO cluster. Each judge is fed recorded good and bad evidence.
# ---------------------------------------------------------------------------

declare -A SL_ST_PASS=() SL_ST_FAIL=()

sl_st_pass() {
  local name="$1" fn="$2" out
  shift 2
  out="$("$fn" "$@")" || fail "selftest: $fn refused the recorded GOOD input '$name': $out"
  SL_ST_PASS[$fn]=$((${SL_ST_PASS[$fn]:-0} + 1))
}
sl_st_fail() {
  local name="$1" fn="$2" out
  shift 2
  if out="$("$fn" "$@")"; then fail "selftest: $fn accepted the recorded BAD input '$name': $out"; fi
  [[ -n "$out" ]] || fail "selftest: $fn refused '$name' but said nothing about why"
  SL_ST_FAIL[$fn]=$((${SL_ST_FAIL[$fn]:-0} + 1))
}

# Recorded evidence. The credentials are throwaway values in the credential's shape, never issued.
SL_FX_CRED="dcsl1_q7Vb-x3K_Lm9PZt2Wc8RfJ1nYs4Ga6Ue0Hd5ToQvBiU"
SL_FX_CRED2="dcsl1_A1b2C3d4E5f6G7h8I9j0KkLlMmNnOoPpQqRrSsTtUuVvU"
sl_fx_traefik_line() { # <client> <start RFC3339> <method> <path> <status> <service> <upstream addr> [<extra json>]
  printf '{"ClientHost":"%s","StartUTC":"%s","RequestMethod":"%s","RequestPath":"%s","DownstreamStatus":%s,"ServiceName":"%s","ServiceURL":"http://%s","ServiceAddr":"%s"%s}\n' \
    "$1" "$2" "$3" "$4" "$5" "$6" "$7" "$7" "${8:-}"
}
SL_FX_PAGE_GOOD=$'HTTP/1.1 200 OK\r\nCache-Control: no-store\r\nContent-Security-Policy: default-src \'none\'; script-src \'self\'; style-src \'self\'; connect-src \'self\'; img-src \'self\' data:; font-src \'self\'; base-uri \'none\'; form-action \'none\'; frame-ancestors \'none\'\r\nX-Frame-Options: DENY\r\nReferrer-Policy: no-referrer\r\nX-Content-Type-Options: nosniff\r\nContent-Type: text/html\r\n\r\n'
SL_FX_PAGE_STOCK=$'HTTP/1.1 200 OK\r\nServer: nginx\r\nContent-Type: text/html\r\nLast-Modified: Mon, 07 Dec 2026 10:00:00 GMT\r\nETag: "x"\r\n\r\n'
SL_FX_API=$'HTTP/1.1 %s X\r\nCache-Control: no-store\r\nPragma: no-cache\r\nReferrer-Policy: no-referrer\r\nX-Content-Type-Options: nosniff\r\nContent-Security-Policy: default-src \'none\'; frame-ancestors \'none\'; base-uri \'none\'\r\nX-Robots-Tag: noindex\r\n%sContent-Type: application/json\r\n\r\n'
# shellcheck disable=SC2059 # the fixture IS the format: a status and optional extra lines go into it
sl_fx_api() { printf "$SL_FX_API" "$1" "${2:-}"; } # <status> [<extra header lines, CRLF-terminated>]

sl_selftest_judges() {
  local d t0 t1 board latest history
  d="$(mktemp -d "${TMPDIR:-/tmp}/dc-sharelink-selftest.XXXXXX")"

  sl_st_pass "200 wanted" sl_j_http "read" 200 200
  sl_st_fail "200 where 404 wanted" sl_j_http "hazard" 200 404
  sl_st_fail "no answer" sl_j_http "read" "000x" 200
  sl_st_pass "share links enabled" sl_j_text_has "dm log" '{"message":"Dashboard share links enabled (Preview)."}' "Dashboard share links enabled"
  sl_st_fail "off" sl_j_text_has "dm log" '{"message":"Serving HTTP."}' "Dashboard share links enabled"
  sl_st_fail "empty log" sl_j_text_has "dm log" "" "Dashboard share links enabled"
  sl_st_pass "spent" sl_j_count_ge "link budget spent" 301 300
  sl_st_fail "under" sl_j_count_ge "link budget spent" 120 300
  sl_st_fail "nothing read" sl_j_count_ge "link budget spent" "" 300

  # sources
  mkdir -p "$d/cap"
  printf 'line\n' >"$d/cap/traefik.log"
  printf 'line\n' >"$d/cap/dashboard-management.log"
  sl_st_pass "both captured" sl_j_sources "capture" "$d/cap" traefik dashboard-management
  : >"$d/cap/empty.log"
  sl_st_fail "one source empty" sl_j_sources "capture" "$d/cap" traefik empty
  sl_st_fail "one source never written" sl_j_sources "capture" "$d/cap" traefik frontend
  sl_st_fail "no directory" sl_j_sources "capture" "$d/nope" traefik

  # correlation: one request at 2026-12-08T10:00:00Z (epoch 1796724000 s), served by 10.244.0.7
  t0=1796724000000
  t1="2026-12-08T10:00:00.412Z"
  printf 'read %s POST /api/dashboard-management/public/graphql 200 dashboard-management\npage %s GET /dash/share.html 200 frontend\n' "$t0" "$t0" >"$d/reqs"
  {
    printf 'time="2026-12-08T10:00:00Z" level=info msg="Configuration loaded"\n'
    sl_fx_traefik_line 172.18.0.1 "$t1" POST /api/dashboard-management/public/graphql 200 "dci-x-dashboard-management-8080@kubernetesgateway" 10.244.0.7:8080
    sl_fx_traefik_line 172.18.0.1 "$t1" GET /dash/share.html 200 "dci-x-frontend-8080@kubernetesgateway" 10.244.0.9:8080
  } >"$d/alog"
  sl_st_pass "every request correlated" sl_j_correlated "correlation" "$d/reqs" "$d/alog" "10.244.0.7 10.244.0.8" 3000
  sl_st_fail "served by a pod whose log was not read" sl_j_correlated "correlation" "$d/reqs" "$d/alog" "10.244.0.8" 3000
  sl_st_fail "an empty access log" sl_j_correlated "correlation" "$d/reqs" /dev/null "10.244.0.7" 3000
  printf 'read %s POST /api/dashboard-management/public/graphql 200 dashboard-management\n' "$((t0 + 60000))" >"$d/reqs-late"
  sl_st_fail "the only line is a minute away" sl_j_correlated "correlation" "$d/reqs-late" "$d/alog" "10.244.0.7" 3000
  printf 'read %s POST /api/dashboard-management/public/graphql 429 dashboard-management\n' "$t0" >"$d/reqs-429"
  sl_st_fail "the line has another status" sl_j_correlated "correlation" "$d/reqs-429" "$d/alog" "10.244.0.7" 3000
  sl_fx_traefik_line 10.0.0.99 "$t1" GET /dash/share.html 200 "frontend" 10.244.0.9:8080 >"$d/alog2"
  sl_fx_traefik_line 172.18.0.1 "$t1" POST /api/dashboard-management/public/graphql 200 "dashboard-management" 10.244.0.7:8080 >>"$d/alog2"
  sl_st_fail "two client addresses" sl_j_correlated "correlation" "$d/reqs" "$d/alog2" "10.244.0.7" 3000
  sl_st_fail "nothing recorded" sl_j_correlated "correlation" /dev/null "$d/alog" "10.244.0.7" 3000

  # the leak judge, over every form
  printf '%s\n%s\n' "$SL_FX_CRED" "$SL_FX_CRED2" >"$d/creds"
  mkdir -p "$d/clean" "$d/leak"
  {
    sl_fx_traefik_line 172.18.0.1 "$t1" POST /api/dashboard-management/public/graphql 200 dashboard-management 10.244.0.7:8080
    printf '{"level":"info","message":"Dashboard share links enabled (Preview).","keyId":"k1"}\n'
  } >"$d/clean/traefik.log"
  printf 'console: share viewer ready\nresponse 200 /api/dashboard-management/public/graphql\nfinal http://h/dash/share.html\n' >"$d/clean/browser.log"
  sl_st_pass "a clean capture" sl_j_no_credential "leak" "$d/clean" "$d/creds"
  local form needle
  while IFS=$'\t' read -r form needle; do
    rm -f "$d/leak"/*
    cp "$d/clean"/* "$d/leak/"
    printf 'x %s y\n' "$needle" >>"$d/leak/traefik.log"
    sl_st_fail "the $form leaks" sl_j_no_credential "leak" "$d/leak" "$d/creds"
  done < <(sl_needles "$SL_FX_CRED")
  # Traefik with headers kept, and a pod logging r.Header (N1, N2), each with the SECOND credential.
  rm -f "$d/leak"/*
  cp "$d/clean"/* "$d/leak/"
  sl_fx_traefik_line 172.18.0.1 "$t1" POST /api/dashboard-management/public/graphql 404 dashboard-management 10.244.0.7:8080 \
    ",\"request_Authorization\":\"Bearer $SL_FX_CRED2\"" >>"$d/leak/traefik.log"
  sl_st_fail "Traefik kept the Authorization header (N1)" sl_j_no_credential "leak" "$d/leak" "$d/creds"
  rm -f "$d/leak"/*
  cp "$d/clean"/* "$d/leak/"
  printf '{"level":"warn","headers":{"Authorization":["Bearer %s"]},"message":"public share request refused"}\n' "$SL_FX_CRED2" >"$d/leak/dashboard-management.log"
  sl_st_fail "a pod logged r.Header (N2)" sl_j_no_credential "leak" "$d/leak" "$d/creds"
  [[ "$(sl_j_no_credential leak "$d/leak" "$d/creds")" != *"$SL_FX_CRED2"* ]] || fail "selftest: the leak judge printed the credential it found"
  [[ "$(sl_j_no_credential leak "$d/leak" "$d/creds")" != *"${SL_FX_CRED2:6:20}"* ]] || fail "selftest: the leak judge printed part of the credential it found"
  mkdir -p "$d/none"
  sl_st_fail "an empty capture" sl_j_no_credential "leak" "$d/none" "$d/creds"
  sl_st_fail "nothing to look for" sl_j_no_credential "leak" "$d/clean" /dev/null
  printf 'not-a-credential\n' >"$d/badcreds"
  sl_st_fail "a credential of the wrong shape" sl_j_no_credential "leak" "$d/clean" "$d/badcreds"
  [[ "$(sl_needles "$SL_FX_CRED" | cut -f1 | xargs)" == "credential body std-base64 hex body-prefix" ]] ||
    fail "selftest: sl_needles printed the forms '$(sl_needles "$SL_FX_CRED" | cut -f1 | xargs)'"
  [[ "$(sl_needles "$SL_FX_CRED" | awk -F'\t' '$1 == "hex" { print length($2) }')" == 64 ]] ||
    fail "selftest: the hex form of a 32-byte secret is not 64 characters"

  # headers
  sl_st_pass "the viewer page" sl_j_headers "page" 200 "$SL_FX_PAGE_GOOD" "${SL_PAGE_HEADERS[@]}"
  sl_st_fail "stock nginx config (N3)" sl_j_headers "page" 200 "$SL_FX_PAGE_STOCK" "${SL_PAGE_HEADERS[@]}"
  sl_st_fail "framable" sl_j_headers "page" 200 "${SL_FX_PAGE_GOOD/frame-ancestors \'none\'/frame-ancestors \'self\'}" "${SL_PAGE_HEADERS[@]}"
  sl_st_fail "a directive that only contains the token" sl_j_headers "page" 200 "${SL_FX_PAGE_GOOD/frame-ancestors \'none\'/frame-ancestors \'none\' https:\/\/evil.invalid}" "${SL_PAGE_HEADERS[@]}"
  sl_st_pass "a 400" sl_j_headers "400" 400 "$(sl_fx_api 400)" "${SL_API_HEADERS[@]}"
  sl_st_pass "a 429 with Retry-After" sl_j_headers "429" 429 "$(sl_fx_api 429 $'Retry-After: 30\r\n')" "${SL_API_429_HEADERS[@]}"
  sl_st_fail "a 429 without Retry-After" sl_j_headers "429" 429 "$(sl_fx_api 429)" "${SL_API_429_HEADERS[@]}"
  sl_st_fail "a bare 400 (N4)" sl_j_headers "400" 400 $'HTTP/1.1 400 Bad Request\r\nContent-Type: application/json\r\n\r\n' "${SL_API_HEADERS[@]}"
  sl_st_fail "a bare 405 (N4)" sl_j_headers "405" 405 $'HTTP/1.1 405 Method Not Allowed\r\nAllow: POST\r\nContent-Type: application/json\r\n\r\n' "${SL_API_HEADERS[@]}"
  sl_st_fail "the ingress added a cache header" sl_j_headers "200" 200 "$(sl_fx_api 200 $'Cache-Control: public, max-age=60\r\n')" "${SL_API_HEADERS[@]}"
  sl_st_fail "the ingress replaced it" sl_j_headers "200" 200 "$(sl_fx_api 200 | sed 's/no-store/max-age=60/')" "${SL_API_HEADERS[@]}"
  sl_st_fail "an ingress cache answered (Age)" sl_j_headers "200" 200 "$(sl_fx_api 200 $'Age: 12\r\n')" "${SL_API_HEADERS[@]}"
  sl_st_fail "another status" sl_j_headers "503" 503 "$(sl_fx_api 200)" "${SL_API_HEADERS[@]}"
  sl_st_fail "no dump" sl_j_headers "200" 200 "" "${SL_API_HEADERS[@]}"
  sl_st_pass "a 100 Continue block before the response" sl_j_headers "200" 200 $'HTTP/1.1 100 Continue\r\n\r\n'"$(sl_fx_api 200)" "${SL_API_HEADERS[@]}"

  # values
  board='{"data":{"sharedDashboard":{"expiresAt":"2026-12-09T10:00:00Z","series":[{"id":"s1","available":true},{"id":"s2","available":true}],
    "payload":{"widgets":[{"id":"w-temp","series":["s1"]},{"id":"w-hum","series":["s2"]},{"id":"w-chart","series":["s1","s2"]}]}}}}'
  latest='{"data":{"sharedLatest":[{"seriesId":"s1","sample":{"time":"2026-12-08T10:00:00Z","value":21.5}},{"seriesId":"s2","sample":{"time":"2026-12-08T10:00:00Z","value":40}}]}}'
  history='{"data":{"sharedHistory":[{"seriesId":"s1","buckets":[{"time":"t","value":21}]},{"seriesId":"s2","buckets":[{"time":"t","value":40}]}]}}'
  sl_st_pass "real answers" sl_j_values "reads" "$board" "$latest" "$history" "w-temp=21.5,w-hum=40"
  sl_st_fail "a latest value that is not the posted one" sl_j_values "reads" "$board" "${latest/21.5/19}" "$history" "w-temp=21.5,w-hum=40"
  sl_st_fail "no sample" sl_j_values "reads" "$board" '{"data":{"sharedLatest":[{"seriesId":"s1","sample":null},{"seriesId":"s2","sample":null}]}}' "$history" "w-temp=21.5,w-hum=40"
  sl_st_fail "an unavailable series" sl_j_values "reads" "${board/\"available\":true\}\]/\"available\":false\}\]}" "$latest" "$history" "w-temp=21.5,w-hum=40"
  sl_st_fail "an empty history" sl_j_values "reads" "$board" "$latest" '{"data":{"sharedHistory":[{"seriesId":"s1","buckets":[]},{"seriesId":"s2","buckets":[]}]}}' "w-temp=21.5,w-hum=40"
  sl_st_fail "a 404 body" sl_j_values "reads" '{"errors":[{"message":"share link unavailable"}]}' "$latest" "$history" "w-temp=21.5"

  # graphql
  sl_st_pass "shareDashboard through the old pod" sl_j_gql "re-save" 200 '{"data":{"shareDashboard":{"token":"slroll-board"}}}' '.data.shareDashboard.token == "slroll-board"'
  sl_st_fail "refused" sl_j_gql "re-save" 200 '{"errors":[{"message":"NOT_FOUND"}],"data":null}' '.data.shareDashboard.token == "slroll-board"'
  sl_st_fail "a 502 from the forward" sl_j_gql "re-save" 502 '' '.data.shareDashboard.token == "slroll-board"'
  sl_st_fail "another dashboard" sl_j_gql "re-save" 200 '{"data":{"shareDashboard":{"token":"other"}}}' '.data.shareDashboard.token == "slroll-board"'

  # pods
  sl_st_pass "lived through" sl_j_pod_through "old pod" uid-1 uid-1 0 true
  sl_st_fail "replaced" sl_j_pod_through "old pod" uid-1 uid-2 0 true
  sl_st_fail "restarted" sl_j_pod_through "old pod" uid-1 uid-1 2 true
  sl_st_fail "not Ready" sl_j_pod_through "old pod" uid-1 uid-1 0 false
  sl_st_fail "not read" sl_j_pod_through "old pod" "" uid-1 0 true
  sl_st_pass "restarted Ready" sl_j_pod_ready "old pod restart" true 0
  sl_st_fail "crash-looping (N5)" sl_j_pod_ready "old pod restart" false 4
  sl_st_fail "Ready after crashes" sl_j_pod_ready "old pod restart" true 3
  sl_st_fail "not read" sl_j_pod_ready "old pod restart" "" 0

  # marks and the verdict
  sl_st_pass "all current" sl_j_marks_current abc123 $'stage-S-LOG abc123\ncontrol-N1-leak abc123'
  sl_st_fail "one stale" sl_j_marks_current abc123 $'stage-S-LOG abc123\ncontrol-N1-leak 999999'
  sl_st_fail "none" sl_j_marks_current abc123 ""
  sl_st_fail "HEAD unknown" sl_j_marks_current unknown "stage-S-LOG unknown"
  local all="N1:leak N2:leak N3:page N4:s400 N4:s405 N5:ready N6:hazard"
  sl_st_pass "everything" sl_j_verdict "S-LOG S-HDR S-ROLL" "$all"
  sl_st_fail "S-ROLL never ran" sl_j_verdict "S-LOG S-HDR" "${all/ N5:ready N6:hazard/}"
  sl_st_fail "S-ROLL ran but its controls did not" sl_j_verdict "S-LOG S-HDR S-ROLL" "${all/ N5:ready N6:hazard/}"
  sl_st_fail "N4 red on one of two" sl_j_verdict "S-LOG S-HDR S-ROLL" "${all/N4:s405 /}"
  sl_st_fail "a bare control id is not an expectation" sl_j_verdict "S-LOG S-HDR S-ROLL" "N1 N2 N3 N4 N5 N6"
  sl_st_fail "nothing" sl_j_verdict "" ""
  rm -rf "$d"
}

sl_selftest_marks() {
  local saved_marks="$sl_marks" saved_head="$sl_head" d
  d="$(mktemp -d "${TMPDIR:-/tmp}/dc-sharelink-marks.XXXXXX")"
  sl_marks="$d/marks" sl_head="abc123"
  sl_mark stage-S-LOG
  sl_marked stage-S-LOG || fail "selftest: a mark at HEAD does not count"
  [[ "$(sl_passed_from_marks | xargs)" == S-LOG ]] || fail "selftest: sl_passed_from_marks read '$(sl_passed_from_marks)'"
  (sl_expect_red N4 s400 "a red judge" sl_j_http "x" 200 400 >/dev/null) || fail "selftest: sl_expect_red refused a judge that went red"
  [[ "$(sl_reds_from_marks | xargs)" == N4:s400 ]] || fail "selftest: sl_reds_from_marks read '$(sl_reds_from_marks)'"
  if (sl_expect_red N4 s405 "a green judge" sl_j_http "x" 200 200 >/dev/null 2>&1); then fail "selftest: sl_expect_red accepted a judge that stayed GREEN"; fi
  sl_marked control-N4-s405 && fail "selftest: a green judge left a mark"
  if (sl_expect_red N4 nokey "undeclared" sl_j_http "x" 200 400 >/dev/null 2>&1); then fail "selftest: sl_expect_red accepted an undeclared expectation"; fi
  sl_st_fail "N4 with one of its two expectations" sl_j_verdict "S-LOG S-HDR S-ROLL" "$(sl_reds_from_marks)"
  sl_clear_stage S-HDR
  [[ -z "$(sl_reds_from_marks | xargs)" ]] || fail "selftest: sl_clear_stage S-HDR left N4's mark"
  sl_head="def456"
  sl_marked stage-S-LOG && fail "selftest: a mark from another commit still counts"
  sl_head="unknown"
  sl_marked stage-S-LOG && fail "selftest: a mark counts when HEAD is unknown"
  sl_marks="$saved_marks" sl_head="$saved_head"
  rm -rf "$d"
}

sl_selftest_tables() {
  local s n j seen="" want found
  for s in "${SL_STAGES[@]}"; do
    [[ -v "SL_STAGE_CONTROLS[$s]" ]] || fail "selftest: stage $s has no SL_STAGE_CONTROLS entry"
    [[ -n "${SL_STAGE_RUNNER[$s]:-}" ]] || fail "selftest: stage $s names no runner"
    [[ -n "${SL_STAGE_CONTROLS[$s]}" ]] || fail "selftest: stage $s has no planted defect: a stage whose checks were never shown red counts for nothing"
    seen+=" ${SL_STAGE_CONTROLS[$s]}"
  done
  want="${!SL_CONTROL_JUDGES[*]}"
  for n in $want; do
    [[ "$(tr ' ' '\n' <<<"$seen" | grep -cx -- "$n")" == 1 ]] || fail "selftest: planted defect $n belongs to no stage or to more than one"
    [[ -n "${SL_CONTROL_EXPECT[$n]:-}" ]] || fail "selftest: planted defect $n has no expectations to mark"
    for j in ${SL_CONTROL_JUDGES[$n]}; do
      [[ " ${SL_JUDGES[*]} " == *" $j "* ]] || fail "selftest: $n names $j, which is not a registered judge"
    done
  done
  for n in $seen; do [[ " $want " == *" $n "* ]] || fail "selftest: a stage names the unknown defect $n"; done
  for n in "${!SL_CONTROL_EXPECT[@]}"; do [[ " $want " == *" $n "* ]] || fail "selftest: SL_CONTROL_EXPECT names the unknown defect $n"; done
  for j in "${SL_JUDGES[@]}"; do
    declare -F "$j" >/dev/null || fail "selftest: registered judge $j is not defined"
    ((${SL_ST_PASS[$j]:-0} >= 1)) || fail "selftest: judge $j was never fed a recorded PASS"
    ((${SL_ST_FAIL[$j]:-0} >= 1)) || fail "selftest: judge $j was never fed a recorded FAIL"
  done
  for found in $(grep -oE '^sl_j_[a-z_]+\(\)' "${BASH_SOURCE[0]}" | tr -d '()'); do
    [[ " ${SL_JUDGES[*]} " == *" $found "* ]] || fail "selftest: $found is a judge that is not in SL_JUDGES"
  done
}

# The planted defects must still plant on THIS tree: each program is run against the file it edits, and
# must change it (and die on a file it does not match). A source that moved is a control that would build
# an image with no defect in it.
sl_selftest_plants() {
  local d f
  command -v perl >/dev/null 2>&1 || fail "selftest: perl is required to check that the planted defects still apply"
  d="$(mktemp -d "${TMPDIR:-/tmp}/dc-sharelink-plants.XXXXXX")"
  for f in N2:backend/services/dashboard-management/model/public_share.go N4:backend/services/dashboard-management/model/public_share.go \
    N6:backend/services/dashboard-management/model/share_links.go; do
    local n="${f%%:*}" file="${f#*:}" prog
    prog="SL_PLANT_$n"
    cp "$sl_repo_root/$file" "$d/src.go"
    perl -0777 -i -pe "${!prog}" "$d/src.go" 2>"$d/err" || fail "selftest: the $n plant no longer applies to $file: $(cat "$d/err")"
    cmp -s "$sl_repo_root/$file" "$d/src.go" && fail "selftest: the $n plant left $file unchanged"
    printf 'package model\n' >"$d/other.go"
    if perl -0777 -i -pe "${!prog}" "$d/other.go" 2>/dev/null; then fail "selftest: the $n plant did not refuse a file it does not match"; fi
  done
  grep -q 'log.Warn().Interface("headers", r.Header)' < <(perl -0777 -pe "$SL_PLANT_N2" "$sl_repo_root/backend/services/dashboard-management/model/public_share.go") ||
    fail "selftest: the N2 plant does not log the request headers"
  [[ "$(perl -0777 -pe "$SL_PLANT_N6" "$sl_repo_root/backend/services/dashboard-management/model/share_links.go" | grep -c 'ShareSince) {')" == 0 ]] ||
    fail "selftest: the N6 plant left the ShareSince comparison in place"
  rm -rf "$d"
}

sl_selftest() {
  sl_selftest_judges
  sl_selftest_marks
  sl_selftest_tables
  sl_selftest_plants
}
