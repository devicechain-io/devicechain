#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The public dashboard SHARE-LINK rig: what only a real cluster can show about share links, judged by
# the platform's own logs, response headers and pods, with seven planted defects (N1-N7), each of which
# must turn its own judge red. A check that has never gone red counts for nothing.
#
# STATUS. The judges, the tables binding stages to controls, the defect patches and the verdict are
# proven by `selftest` (no cluster). The cluster stages are proven only by a run: every mark is tied to
# HEAD and to the release under test, so a stage that changes re-earns its marks on the next one.
#
# WHAT THIS GATES
#
# The share-link pieces are tested on their own in dashboard-management (the public handler, the
# grant check, the budgets), in frontend/apps/dashboard (the viewer, under the headers nginx.conf
# declares) and in the chart. What no test can show is the CLAIM, on an instance dcctl built, that:
#
#   S-LOG   the credential never appears in a log. A link is issued with a fresh credential and
#           opened through the shipped frontend and ingress (/dash/share.html#<credential>) with a
#           headless browser; then one 200 read, one 404 (its revoked twin), one 429 (the link's
#           budget spent) and one 400 (a document the endpoint does not serve) are sent. The browser
#           console, Traefik's access and error log, the frontend's nginx log and the logs of
#           dashboard-management, user-management, device-management and event-management are
#           captured for the window. PASS when every request has at least one line from the ingress
#           AND one from dashboard-management correlated with it by time (and, for the ingress, by
#           source address, method, path and status), so an empty capture fails, and when the full
#           credential, its body without the dcsl1_ prefix, and the 32 bytes it encodes (standard
#           base64 and hex) appear in none of it. The search covers both links' credentials.
#             N1  Traefik's access log keeps request headers (fields.headers.defaultmode=keep)
#             N2  a dashboard-management build that logs r.Header on every refused public request
#           Each must turn the credential judge red by FINDING the credential.
#   S-HDR   the deployed viewer and API send their headers. Through the ingress, GET
#           /dash/share.html must carry the complete nginx policy (a CSP with frame-ancestors 'none'
#           and script-src 'self', X-Frame-Options DENY, Referrer-Policy no-referrer,
#           X-Content-Type-Options nosniff, Cache-Control no-store). The public endpoint answers 200,
#           400, 404, 405, 429 (the link's budget, and the source's) and 503 (event-management scaled
#           to zero), each with Cache-Control no-store and nothing else in it (so the ingress neither
#           strips it nor adds a cache header that overrides it, and no Expires), Referrer-Policy
#           no-referrer, X-Content-Type-Options nosniff, the "default-src 'none'; frame-ancestors
#           'none'" CSP and X-Robots-Tag noindex; each 429 also carries Retry-After.
#             N3  a frontend image whose nginx loads the stock default config instead of
#                 frontend/deploy/nginx.conf: the share.html judge goes red, naming what is missing
#             N4  a dashboard-management build that sets the security headers only after the
#                 credential parses: the 400 and the 405 judges each go red, naming the missing
#                 headers and the status
#   S-ROLL  a live rollout from the previous release (v1.18 for v2.0). `up` installs it with its own
#           published dcctl and saves a dashboard shared with customer acme. The rig verifies sharing
#           starts off, enables it on the baseline using `dcctl upgrade --values`, and issues a link
#           before upgrading. A copy of the baseline dashboard-management pod stays Ready and saves
#           the unchanged audience while a new pod serves, and again after restarting under the new
#           instance document. Through the Gateway on the v1.18 path, the baseline link must serve the
#           same board before, during and after the rollout and after the old pod's save, then return
#           the public API's 404 after revocation on the target. The upgrade carries the allowlist
#           forward. A fresh link reads the board, latest values and history with real
#           device-management and event-management answers (readings a device published over MQTT).
#           With sharing on and the old pod serving, a link is issued and the unchanged audience
#           is re-saved through the old pod: the link must still open the board, since a customer kept
#           in the audience keeps the share instant the link pinned. In a v1.18 overlap, both versions
#           also try to issue a link for the same published sum chart. v1.18 issues it, and the target
#           refuses it with a message naming the chart and its bucket statistic.
#             N5  a key the old release does not know is put in the shared instance config document
#                 (dashboardShareLinks, which no release reads from there: the opt-in is an environment
#                 setting for exactly this reason): the restarted old pod must crash-loop, and the
#                 old-pod readiness judge go red
#             N7  the old pod runs its own release's source with the audience REPLACED on every save
#                 instead of changed by difference (what v1.13 did): the link must be gone (404) after
#                 the re-save, and the judge that wants it open go red. The same 404 is required of the
#                 release under test: a link whose share instant moved opens nothing
#             N6  OpenShareLink without its ShareSince comparison, after the same N7 re-save: the judge
#                 that wants the 404 goes red, because the link survives
#
# WHY THE PREVIOUS MINOR. dcctl refuses an upgrade that skips a minor, and a pod two minors old beside
# the release under test is a combination no supported upgrade makes, so a red there would say nothing
# about the release. The v2.0 release run starts from a v1.18 instance already serving through the
# Gateway. An instance using legacy Ingress needs to complete that cutover while still on v1.18.
#
# Every judge is a plain function of plain evidence strings (the j_* functions below), and the SAME
# function judges a clean run and its planted control: the comparator is never flipped to make a control.
# Planted images are built by the rig in its work directory from the source of the release under test
# (dashboard-management with a patch applied to a copy of the tree, the frontend as the image under test
# with nginx's stock config put back); no shipped code is changed.
#
#   hack/sharelink-rig.sh up        kind cluster dc-sharelinkrig (its own kubeconfig and host port),
#                                   the previous minor installed by its own published dcctl, and the seed:
#                                   a tenant, customer acme, a device it owns, a dashboard shared with it
#   hack/sharelink-rig.sh run       S-ROLL, S-LOG, S-HDR, each clean run followed by its planted controls
#   hack/sharelink-rig.sh verdict   refuses unless every stage passed and every expectation of every
#                                   control went red, all recorded at THIS commit against THIS target
#   hack/sharelink-rig.sh all       up, run, verdict
#   hack/sharelink-rig.sh down      destroy the instance, delete the cluster and dcctl's state for it
#   hack/sharelink-rig.sh selftest  NO cluster: each judge is fed recorded good and bad evidence, the
#                                   tables are checked, and each defect patch is shown to apply exactly
#                                   once to this tree's source
#
# THE RELEASE UNDER TEST. DC_SHARELINK_RIG_RELEASE=v1.17.0-rc.1 runs S-ROLL's upgrade onto the PUBLISHED
# images of that tag (ghcr.io/devicechain-io/*:<tag>), with that release's own dcctl downloaded and
# checked against the release's checksums and build provenance (`gh attestation verify`). Unset, the
# target is this tree: every image is built (deploy/local/build-images.sh) and pushed to the local
# registry under a unique tag, and this tree's dcctl drives it. The baseline is DERIVED from this clone's
# tags: the newest final release of the minor before the release under test (of all, for this tree), always
# its published images and its published dcctl. DC_SHARELINK_RIG_BASELINE names another one; `up` refuses
# one that skips a minor before it builds anything, as dcctl would after half an hour.
#
# S-ROLL CAN RUN ONCE PER INSTANCE: its first half is the upgrade from the baseline. A second `run` on an
# upgraded instance refuses S-ROLL by name; `down` + `up` starts again. DC_SHARELINK_RIG_STAGES (e.g.
# "S-LOG S-HDR") runs a subset while a stage is being worked on; `verdict` still needs every stage.
#
# DASHBOARD-MANAGEMENT WRITES NO LINE PER REQUEST, so S-LOG ties each request to its log through the
# ingress: Traefik's access-log line names, as ServiceAddr, the pod that answered, and that pod's WHOLE
# log (from its startup line) must be in the capture. A request answered by a pod whose log was not
# read end to end fails the coverage judge, so the credential search cannot pass over an unread log.
#
# ISOLATION. The cluster has its own kubeconfig under the work directory ($HOME/.sharelink-rig) and every
# kubectl, kind and dcctl call names it; nothing changes another kubeconfig's current context, the shared
# `devicechain` cluster is refused, and no host-wide docker kill, stop or prune is ever run. Credentials
# (share links, the member's password) live in the work directory at mode 0600 and are never printed.
#
# Requires: kind, kubectl, docker, jq, curl, openssl, perl, gh (to verify published releases), ko and a
# Go toolchain and npm-free docker builds (for the planted images; build mode also builds every image).
# The headless browser runs in the Playwright image (DC_SHARELINK_RIG_BROWSER_IMAGE) and installs the
# matching playwright package from npm. NOT RUN IN CI. `selftest` needs bash, awk, grep, sed, perl,
# base64, od, jq and git.

# GraphQL documents are single-quoted on purpose: their $variables are GraphQL's, not the shell's.
# shellcheck disable=SC2016
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '    %s\n' "$*"; }
pass() { printf '\033[1;32m    PASS %s\033[0m\n' "$*"; }
red() { printf '\033[1;33m    RED (as designed) %s\033[0m\n' "$*"; }
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$*" >&2; }
fail() {
  printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2
  exit 1
}
# Nothing this rig prints may carry a password.
redact() { sed -u -E 's/^([[:space:]]*password:[[:space:]]*).+$/\1[redacted]/'; }
is_num() { [[ "${1:-}" =~ ^[0-9]+$ ]]; }

# ---------------------------------------------------------------------------
# The tables that bind stages to planted defects. They are data, so `selftest` can check them.
# ---------------------------------------------------------------------------

STAGES=(S-ROLL S-LOG S-HDR)

declare -A STAGE_CONTROLS=(
  [S-ROLL]="N5 N6 N7"
  [S-LOG]="N1 N2"
  [S-HDR]="N3 N4"
)

# The judge that must go red for each planted defect.
declare -A CONTROL_JUDGES=(
  [N1]="j_no_credential"
  [N2]="j_no_credential"
  [N3]="j_headers"
  [N4]="j_headers"
  [N5]="j_pod_ready"
  [N6]="j_http"
  [N7]="j_http"
)

# The expectations of each control, one mark each (control-<N>-<key>). `verdict` needs ALL of them.
declare -A CONTROL_EXPECT=(
  [N1]="credential"
  [N2]="credential"
  [N3]="html"
  [N4]="status400 status405"
  [N5]="ready"
  [N6]="survives"
  [N7]="ended"
)

# Every judge. `selftest` requires each to have at least one recorded pass and one recorded fail.
JUDGES=(j_rc j_http j_same j_count_eq j_count_ge j_text_has j_headers j_no_credential j_log_coverage
  j_pod_ready j_marks_current j_verdict j_chart_link)

# The header policies. A requirement is <Name><op><value>: '=' every instance of the header is exactly
# the value (and there is one), '~' some instance contains it, '?' present and non-empty, '!' absent.
HTML_POLICY=(
  "Content-Security-Policy~frame-ancestors 'none'"
  "Content-Security-Policy~script-src 'self'"
  "X-Frame-Options=DENY"
  "Referrer-Policy=no-referrer"
  "X-Content-Type-Options=nosniff"
  "Cache-Control=no-store"
)
API_POLICY=(
  "Cache-Control=no-store"
  "Expires!"
  "Referrer-Policy=no-referrer"
  "X-Content-Type-Options=nosniff"
  "Content-Security-Policy~default-src 'none'; frame-ancestors 'none'"
  "X-Robots-Tag=noindex"
)
API_429_POLICY=("${API_POLICY[@]}" "Retry-After?")

# ---------------------------------------------------------------------------
# THE JUDGES. Plain functions of plain evidence strings: no cluster, no kubectl. Each prints one line of
# evidence and returns 0 (green) or 1 (red). EMPTY evidence is never green: a judge that read nothing has
# measured nothing.
# ---------------------------------------------------------------------------

# j_rc <label> <got> <want>: an exit status was exactly the wanted one.
j_rc() {
  { is_num "${2:-}" && is_num "${3:-}"; } || { echo "$1: exit status '${2:-}' or wanted '${3:-}' is not a number"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: exit status $2, wanted $3"; return 1; }
  echo "$1: exit status $2"
}

# j_http <label> <got> <want>: an HTTP status was exactly the wanted one.
j_http() {
  [[ "${2:-}" =~ ^[1-9][0-9]{2}$ && "${3:-}" =~ ^[1-9][0-9]{2}$ ]] || { echo "$1: HTTP status '${2:-}' (wanted '${3:-}') is not a status; the probe did not answer"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: HTTP $2, wanted $3"; return 1; }
  echo "$1: HTTP $2"
}

# j_same <label> <got> <want>: a reading is present and is exactly the wanted one.
j_same() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a reading is empty; nothing was measured"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: '$2', wanted '$3'"; return 1; }
  echo "$1: '$2'"
}

# Judge only the result. A successful response contains a credential that must stay out of logs.
j_chart_link() {
  local expected="$1" response="$2"
  if ! jq -e --arg expected "$expected" '
    if $expected == "issued" then
      ((.errors // []) | length == 0) and
      (.data.createDashboardShareLink.link.id | strings | length > 0) and
      (.data.createDashboardShareLink.credential | strings | test("^dcsl1_[A-Za-z0-9_-]{43}$"))
    else
      (.data.createDashboardShareLink == null) and
      (.errors | length == 1) and
      (.errors[0].message == "this version cannot be published as a public link: widget \"w-chart\" (\"Readings\") uses a bucket statistic that a public link cannot show")
    end
  ' >/dev/null 2>&1 <<<"$response"; then
    echo "sum chart: expected $expected"
    return 1
  fi
  echo "sum chart: $expected"
}

j_count_eq() {
  { is_num "${2:-}" && is_num "${3:-}"; } || { echo "$1: count '${2:-}' or wanted '${3:-}' is not a number"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: $2, wanted $3"; return 1; }
  echo "$1: $2"
}

j_count_ge() {
  { is_num "${2:-}" && is_num "${3:-}"; } || { echo "$1: count '${2:-}' or minimum '${3:-}' is not a number"; return 1; }
  ((${2} >= ${3})) || { echo "$1: $2, wanted at least $3"; return 1; }
  echo "$1: $2 (at least $3)"
}

# j_text_has <label> <text> <needle>: the text is non-empty and contains the needle.
j_text_has() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: no output to read (or no needle)"; return 1; }
  grep -qF -- "$3" <<<"$2" || { echo "$1: the output does not contain '$3'"; return 1; }
  echo "$1: contains '$3'"
}

# header_values <header block> <name>: every value of the named header (case-insensitive name), trimmed,
# one per line. The block is what curl -D wrote; only the LAST response in it is read (a 100 Continue
# or a redirect before it is not the answer being judged).
header_values() {
  printf '%s\n' "$1" | tr -d '\r' | awk -v want="$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')" '
    /^HTTP\// { n = 0; next }
    {
      i = index($0, ":"); if (i == 0) next
      name = tolower(substr($0, 1, i - 1)); value = substr($0, i + 1)
      sub(/^[ \t]+/, "", value); sub(/[ \t]+$/, "", value)
      if (name == want) v[++n] = value
    }
    END { for (k = 1; k <= n; k++) print v[k] }'
}

# j_headers <label> <status> <header block> <requirement>...: every requirement holds on the response.
# A red names each header that is missing or wrong, and the status it was missing from.
j_headers() {
  local label="$1" status="${2:-}" block="${3:-}" req name op want vals v miss=""
  shift 3 || true
  [[ "$status" =~ ^[1-9][0-9]{2}$ ]] || { echo "$label: HTTP status '$status' is not a status; nothing answered"; return 1; }
  [[ -n "$(printf '%s\n' "$block" | tr -d '\r' | grep -v '^HTTP/' | grep ':' || true)" ]] ||
    { echo "$label: HTTP $status: no response header was read"; return 1; }
  (($# >= 1)) || { echo "$label: rig bug: no header requirement given"; return 1; }
  for req in "$@"; do
    [[ "$req" =~ ^([A-Za-z0-9-]+)([=~?!])(.*)$ ]] || { echo "$label: rig bug: requirement '$req' cannot be read"; return 1; }
    name="${BASH_REMATCH[1]}" op="${BASH_REMATCH[2]}" want="${BASH_REMATCH[3]}"
    vals="$(header_values "$block" "$name")"
    case "$op" in
    '=')
      if [[ -z "$vals" ]]; then
        miss+="; $name missing (wanted '$want')"
      else
        while IFS= read -r v; do [[ "$v" == "$want" ]] || miss+="; $name is '$v' (wanted exactly '$want')"; done <<<"$vals"
      fi
      ;;
    '~') { [[ -n "$vals" ]] && grep -qF -- "$want" <<<"$vals"; } || miss+="; $name missing \"$want\"" ;;
    '?') [[ -n "$vals" ]] || miss+="; $name missing" ;;
    '!') [[ -z "$vals" ]] || miss+="; $name present ('${vals//$'\n'/, }') where none may be" ;;
    esac
  done
  [[ -z "$miss" ]] || { echo "$label: HTTP $status:${miss#;}"; return 1; }
  echo "$label: HTTP $status carries all $# required headers"
}

# j_no_credential <label> <capture> <needles>: none of the needles ("<name>=<value>" lines) occurs in
# the capture ("<source>\t<timestamp>\t<line>" lines). A red names each needle and the sources and line
# counts it was found in, never the line or the needle's value. An empty capture, or no needle, is red.
j_no_credential() {
  local label="$1" capture="${2:-}" needles="${3:-}" line nname nval hits found="" n=0
  [[ -n "$capture" ]] || { echo "$label: the capture is empty; nothing was searched"; return 1; }
  [[ -n "$needles" ]] || { echo "$label: no needle to search for"; return 1; }
  while IFS= read -r line; do
    [[ -n "$line" ]] || continue
    nname="${line%%=*}" nval="${line#*=}"
    ((${#nval} >= 16)) || { echo "$label: needle '$nname' is too short to search for"; return 1; }
    n=$((n + 1))
    hits="$(grep -F -- "$nval" <<<"$capture" | awk -F'\t' '{ c[$1]++ } END { for (s in c) printf "%s%s:%d", (k++ ? "," : ""), s, c[s] }')" || true
    [[ -z "$hits" ]] || found+="; $nname in $hits"
  done <<<"$needles"
  ((n >= 1)) || { echo "$label: no needle to search for"; return 1; }
  [[ -z "$found" ]] || { echo "$label: the credential was FOUND:${found#;}"; return 1; }
  echo "$label: none of $n needles in $(grep -c '' <<<"$capture") captured lines"
}

# j_log_coverage <label> <capture> <requests>: every request ("<id>|<start>|<end>|<status>|<method>|
# <path suffix>|<client address>", timestamps normalised by norm_ts) has an ingress line in its window
# with its method, path, status and client address (Traefik's JSON access log), and that line names, as
# ServiceAddr, the pod that answered it. That pod's WHOLE log must be in the capture as source
# "dm-pod@<pod IP>", from its start: it holds the startup line "Dashboard share links enabled". So
# each request is tied to a log that was read end to end, not to a window of whichever pods were up.
j_log_coverage() {
  local label="$1" capture="${2:-}" reqs="${3:-}" out rc=0
  [[ -n "$capture" ]] || { echo "$label: the capture is empty"; return 1; }
  [[ -n "$reqs" ]] || { echo "$label: no request was recorded"; return 1; }
  out="$(REQS="$reqs" awk -F'\t' '
    function field(t, k) { if (match(t, "\"" k "\":\"[^\"]*\"")) return substr(t, RSTART + length(k) + 4, RLENGTH - length(k) - 5); return "" }
    function num(t, k) { if (match(t, "\"" k "\":[0-9]+")) return substr(t, RSTART + length(k) + 3, RLENGTH - length(k) - 3); return "" }
    function endswith(s, x) { return x != "" && length(s) >= length(x) && substr(s, length(s) - length(x) + 1) == x }
    BEGIN {
      n = split(ENVIRON["REQS"], R, "\n"); m = 0
      for (i = 1; i <= n; i++) {
        if (R[i] == "") continue
        if (split(R[i], f, "|") != 7 || f[7] == "") { bad_spec = 1; continue }
        m++; id[m] = f[1]; st[m] = f[2]; en[m] = f[3]; code[m] = f[4]; meth[m] = f[5]; path[m] = f[6]; cl[m] = f[7]; ing[m] = 0; pod[m] = ""
      }
    }
    {
      src = $1; ts = $2; text = substr($0, length($1) + length($2) + 3)
      if (index(src, "dm-pod@") == 1) {
        ip = substr(src, 8); logged[ip] = 1
        if (index(text, "Dashboard share links enabled") > 0) started[ip] = 1
        next
      }
      if (src != "ingress") next
      for (j = 1; j <= m; j++) {
        if (ts < st[j] || ts > en[j]) continue
        if (field(text, "RequestMethod") == meth[j] && endswith(field(text, "RequestPath"), path[j]) &&
            num(text, "DownstreamStatus") == code[j] && field(text, "ClientHost") == cl[j]) {
          ing[j]++; a = field(text, "ServiceAddr"); sub(/:[0-9]+$/, "", a)
          if (pod[j] == "" || pod[j] == "-") pod[j] = (a == "" ? "-" : a)
        }
      }
    }
    END {
      bad = (m == 0 || bad_spec)
      if (bad_spec) printf "a request spec is incomplete; "
      for (j = 1; j <= m; j++) {
        p = pod[j]; v = "ok"
        if (ing[j] < 1) v = "no-ingress-line"
        else if (p == "" || p == "-") v = "no-ServiceAddr"
        else if (!(p in logged)) v = "pod-log-missing"
        else if (!(p in started)) v = "pod-log-not-from-start"
        printf "%s=%s@%s ", id[j], v, (p == "" ? "-" : p)
        if (v != "ok") bad = 1
      }
      exit bad
    }' <<<"$capture")" || rc=$?
  if ((rc == 0)); then echo "$label: every request has its ingress line and the answering pod's whole log: $out"; return 0; fi
  echo "$label: a request is not tied to a whole log that was read: ${out:-nothing read}"
  return 1
}

# j_pod_ready <label> <"ready=<bool> restarts=<n> ..."> : the pod is Ready and never restarted.
j_pod_ready() {
  local ev="${2:-}"
  [[ "$ev" =~ ready=(true|false)\ restarts=([0-9]+) ]] || { echo "$1: the pod's state '${ev:-}' was not read"; return 1; }
  [[ "${BASH_REMATCH[1]}" == true && "${BASH_REMATCH[2]}" == 0 ]] || { echo "$1: not Ready without a restart ($ev)"; return 1; }
  echo "$1: Ready, never restarted ($ev)"
}

# j_marks_current <head> <target> <lines "mark-name sha target [note]">: marks exist and every one was
# recorded at THIS commit against THIS target. A mark from another commit or release says nothing here.
j_marks_current() {
  local head="${1:-}" target="${2:-}" name sha tgt rest stale="" n=0
  [[ -n "$head" && "$head" != unknown ]] || { echo "marks: HEAD is unknown, so no mark can be tied to this commit"; return 1; }
  [[ -n "$target" ]] || { echo "marks: no target named"; return 1; }
  while read -r name sha tgt rest; do
    [[ -n "$name" ]] || continue
    n=$((n + 1))
    [[ "$sha" == "$head" && "$tgt" == "$target" ]] || stale+=" $name($sha,$tgt)"
  done <<<"${3:-}"
  ((n >= 1)) || { echo "marks: none recorded (run 'run' first)"; return 1; }
  [[ -z "$stale" ]] || { echo "marks from another commit or target than $head/$target:$stale"; return 1; }
  echo "marks: $n, all recorded at $head against $target"
}

# j_verdict <passed stages> <red expectations "N:key">: every stage passed and every expectation of every
# one of its controls went red. Space-separated lists. A stage that did not run did not pass.
j_verdict() {
  local passed=" ${1:-} " reds=" ${2:-} " s c k bad="" npass=0
  for s in "${STAGES[@]}"; do
    if [[ "$passed" != *" $s "* ]]; then bad+="$s did not pass; "; continue; fi
    npass=$((npass + 1))
    for c in ${STAGE_CONTROLS[$s]}; do
      [[ -n "${CONTROL_EXPECT[$c]:-}" ]] || { bad+="$s: control $c has no expectations; "; continue; }
      for k in ${CONTROL_EXPECT[$c]}; do
        [[ "$reds" == *" $c:$k "* ]] || bad+="$s: control $c expectation $k never went red; "
      done
    done
  done
  if [[ -n "$bad" ]]; then echo "verdict: ${bad%; }"; return 1; fi
  echo "verdict: all $npass stages passed and every expectation of every control went red"
}

# ---------------------------------------------------------------------------
# Plain helpers (no cluster), exercised by `selftest`.
# ---------------------------------------------------------------------------

# norm_ts (a filter): the first tab field of every line, an RFC 3339 UTC time with any fraction, is
# rewritten with exactly nine fraction digits, so times compare as strings. Kubernetes trims trailing
# zeros from its nanoseconds, and a browser writes milliseconds.
norm_ts() {
  awk -F'\t' 'BEGIN { OFS = "\t" }
    {
      ts = $2; sub(/Z$/, "", ts)
      if (index(ts, ".")) { base = substr(ts, 1, index(ts, ".") - 1); frac = substr(ts, index(ts, ".") + 1) } else { base = ts; frac = "" }
      $2 = base "." substr(frac "000000000", 1, 9) "Z"; print
    }'
}

# learn_client <capture> <calibration path>: the client address the ingress logged for the unique
# calibration request, i.e. the source address every later request of the same client carries.
learn_client() {
  awk -F'\t' -v p="\"RequestPath\":\"$2\"" '
    $1 == "ingress" && index($0, p) && match($0, /"ClientHost":"[^"]*"/) { print substr($0, RSTART + 14, RLENGTH - 15); exit }' <<<"$1"
}

# needles_for <name> <credential>: the forms of one credential that must appear in no log, as
# "<name>.<form>=<value>" lines: the credential, its body without the dcsl1_ prefix, and the 32 bytes the
# body encodes as standard base64 and as hex. The bytes never pass through a shell variable.
needles_for() {
  local name="$1" cred="$2" body pad
  [[ "$cred" =~ ^dcsl1_[A-Za-z0-9_-]{43}$ ]] || return 1
  body="${cred#dcsl1_}"
  pad="$(printf '%s' "$body" | tr '_-' '/+')="
  printf '%s.credential=%s\n' "$name" "$cred"
  printf '%s.body=%s\n' "$name" "$body"
  printf '%s.base64=%s\n' "$name" "$(printf '%s' "$pad" | base64 -d | base64 | tr -d '\n')"
  printf '%s.hex=%s\n' "$name" "$(printf '%s' "$pad" | base64 -d | od -An -v -tx1 | tr -d ' \n')"
}

# nginx_base_from <Dockerfile text>: the nginx image frontend/Dockerfile serves from (its last FROM).
nginx_base_from() { awk '$1 == "FROM" && $2 ~ /nginx/ { img = $2 } END { print img }' <<<"$1"; }

# PORT-FORWARDS. A forward is started as `kubectl ... &` itself, never through a shell function such as
# k: a backgrounded function runs in a subshell, so $! names the subshell, and killing it leaves kubectl
# running and holding the local port, still forwarding to the pod it started with. When that pod is
# deleted, everything later sent to the port reaches the orphan and is dropped (curl answers 000), and a
# new forward cannot bind the port. pf_release kills a forward and REFUSES unless the port is free
# afterwards; `selftest` shows it refusing an orphan and accepting a forward started directly.

# port_held <port>: something accepts connections on 127.0.0.1:<port>.
port_held() { (exec 3<>"/dev/tcp/127.0.0.1/$1") 2>/dev/null; }

# pf_release <pid> <port>: kill the forward, reap it, and wait up to 10 s for its port to be free. Prints
# what it saw; status 1 when the port is still held. Call it in the shell that started the forward.
pf_release() {
  local pid="$1" port="$2"
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  for _ in $(seq 1 40); do
    if ! port_held "$port"; then
      echo "port $port is free after the forward (pid $pid) ended"
      return 0
    fi
    sleep 0.25
  done
  echo "port $port is still held after the forward (pid $pid) was killed: an orphaned process holds it (a forward started through a shell function leaves one), and whatever is sent to the port reaches it, not the pod the rig means"
  return 1
}

# THE PLANTED DEFECTS IN dashboard-management, each a perl edit of a copy of the source that must match
# exactly once: a defect that did not plant is a control that cannot fail, so a moved source FAILS here.
# Each takes the module directory of the copy.
#
# N2: every refused public request is logged with its headers (Authorization included).
plant_n2() {
  perl -0777 -i -pe '
    $n = s/writePublicError\(w, http\.Status/writePublicErrorLogged(w, r, http.Status/g;
    $m = s/(\n\t"github\.com\/google\/uuid"\n)/\n\t"github.com\/google\/uuid"\n\t"github.com\/rs\/zerolog\/log"\n/;
    $_ .= "\n// PLANTED by hack/sharelink-rig.sh (N2): logs the request headers of a refused public request.\n" .
      "func writePublicErrorLogged(w http.ResponseWriter, r *http.Request, status int, message string) {\n" .
      "\tlog.Warn().Interface(\"header\", r.Header).Int(\"status\", status).Msg(\"refused a public share request\")\n" .
      "\twritePublicError(w, status, message)\n}\n";
    die "N2 did not plant: $n refusals and $m imports rewritten (wanted at least 6 and 1)\n" unless $n >= 6 && $m == 1;' \
    "$1/model/public_share.go"
}
# N4: the security headers are set only once the credential has parsed, so 400 and 405 go bare.
plant_n4() {
  perl -0777 -i -pe '
    $n = s/(\t\th := w\.Header\(\)\n)((?:\t\th\.Set\("[A-Za-z-]+", [^\n]*\)\n){6})/$1/; $hdr = $2;
    $m = s/(\t\tdigest, ok := policy\.Key\.ShareLinkDigest\(presented\)\n\t\tif !ok \{\n\t\t\twritePublicError\(w, http\.StatusNotFound, ErrShareLinkUnavailable\.Error\(\)\)\n\t\t\treturn\n\t\t\}\n)/$1$hdr/;
    die "N4 did not plant: $n header blocks moved out and $m moved in (wanted 1 and 1)\n" unless $n == 1 && $m == 1;' \
    "$1/model/public_share.go"
}
# N6: OpenShareLink no longer compares the share instant the link pinned (ShareSince).
plant_n6() {
  perl -0777 -i -pe '
    $n = s/err != nil \|\|\n\t\t!share\.CreatedAt\.Equal\(link\.ShareSince\) \{/err != nil {/g;
    die "N6 did not plant: $n comparisons removed (wanted 1)\n" unless $n == 1;' \
    "$1/model/share_links.go"
}

# N7: ShareDashboard replaces a kept customer's share row instead of keeping it, as v1.13 did, so the
# share instant moves and the link is not revoked. Planted in the OLD pod's release, not the new one's.
plant_n7() {
  perl -0777 -i -pe '
    $n = s/(\t\t\tif wanted\[a\] \{\n)\t\t\t\tkept\[a\] = true\n(\t\t\t\tcontinue\n\t\t\t\}\n)/$1\t\t\t\tif err := tx.Where("dashboard_id = ? AND anchor_kind = ? AND anchor_token = ?",\n\t\t\t\t\tlocked.ID, row.AnchorKind, row.AnchorToken).Delete(&DashboardShare{}).Error; err != nil {\n\t\t\t\t\treturn err\n\t\t\t\t}\n$2/g;
    die "N7 did not plant: $n kept-share branches changed (wanted 1)\n" unless $n == 1;' \
    "$1/model/api_shares.go"
}

# ---------------------------------------------------------------------------
# The baseline: one minor below the release under test
# ---------------------------------------------------------------------------

# previous_minor <target or empty>: from the tags on stdin, the newest final release of a minor below the
# target's; with no target, the newest final release of all.
previous_minor() {
  local M="" m=""
  if [[ "${1:-}" =~ ^v([0-9]+)\.([0-9]+)\. ]]; then M="${BASH_REMATCH[1]}" m="${BASH_REMATCH[2]}"; fi
  tr -d '\r' | awk -F'[v.]' -v M="$M" -v m="$m" '
    /^v[0-9]+[.][0-9]+[.][0-9]+$/ && (M == "" || $2 + 0 < M + 0 || ($2 + 0 == M + 0 && $3 + 0 < m + 0))' | sort -V | tail -1
}
# skips_minor <from> <to>: whether the move skips a minor, by the rule dcctl refuses on. A <to> that is not
# a release tag (this tree) is outside the release order, so nothing is skipped.
skips_minor() {
  local fM fm tM tm
  [[ "${1:-}" =~ ^v([0-9]+)\.([0-9]+)\. ]] || return 1
  fM="${BASH_REMATCH[1]}" fm="${BASH_REMATCH[2]}"
  [[ "${2:-}" =~ ^v([0-9]+)\.([0-9]+)\. ]] || return 1
  tM="${BASH_REMATCH[1]}" tm="${BASH_REMATCH[2]}"
  if ((tM < fM || (tM == fM && tm <= fm + 1) || (tM == fM + 1 && tm == 0))); then return 1; fi
}

# v1.18.0 exposes the Gateway flag on upgrade only, so a baseline bootstrap gets it only when its own
# help lists it. An upgrade passes no routing flag, as before.
baseline_local_dcctl() {
  local cli="$1" version="$2" command="$3" help
  shift 3
  local routing=()
  if [[ "$version" == v1.18.* && "$command" == bootstrap ]]; then
    help="$("$cli" bootstrap local --help)" || return
    if grep -Eq '^[[:space:]]+--ingress-controller([[:space:]]|$)' <<<"$help"; then
      routing=(--ingress-controller gateway)
    fi
  fi
  "$cli" "$command" local "$@" --version "$version" "${routing[@]}"
}

# pods_enforce_oauth: judge the pod list on stdin. A completed rollout can still list the old
# ReplicaSet's pods as Terminating, so this rig drops them first. The shared judge counts them on
# purpose (the claims bridge refuses a rollout whose old pod is still on observe), so it is not changed.
pods_enforce_oauth() {
  jq 'del(.items[] | select(.metadata.deletionTimestamp != null))' |
    jq -ef "$repo_root/hack/lib/bridge-oauth-enforced.jq" >/dev/null
}

# image_tag <image>: its tag. From v1.16 dcctl pins each image as <name>:<tag>@sha256:<digest>, so the
# reference does not end in the tag.
image_tag() {
  local i="${1%%@*}"
  i="${i##*/}"
  [[ "$i" != *:* ]] || printf '%s' "${i##*:}"
}

# ---------------------------------------------------------------------------
# Marks, verdict plumbing and the control guards
# ---------------------------------------------------------------------------

state_dir="${DC_SHARELINK_RIG_STATE:-${HOME:?}/.sharelink-rig}"
marks="$state_dir/marks"
head_sha="$(git -C "$repo_root" rev-parse --short=10 HEAD 2>/dev/null || echo unknown)"
release="${DC_SHARELINK_RIG_RELEASE:-}"
[[ -z "$release" || "$release" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || { echo "DC_SHARELINK_RIG_RELEASE must be a release tag like v1.14.0-rc.1, got '$release'" >&2; exit 2; }
# What the marks are recorded against: the published release, or this tree.
target_id="${release:-tree}"

mark() { mkdir -p "$marks"; printf '%s %s %s\n' "$head_sha" "$target_id" "${2:-}" >"$marks/$1"; }
marked() {
  [[ -f "$marks/$1" && "$head_sha" != unknown ]] || return 1
  local sha tgt
  read -r sha tgt _ <"$marks/$1"
  [[ "$sha" == "$head_sha" && "$tgt" == "$target_id" ]]
}

green() {
  local label="$1" out
  shift
  out="$("$@")" || fail "$label: $out"
  pass "$label: $out"
}

# expect_red <Nid> <key> <label> <judge> <args...>: the defect is planted; the judge must go RED, and the
# expectation is marked. A judge that stays green is a rig that cannot fail: that is the finding.
expect_red() {
  local n="$1" key="$2" label="$3" out
  shift 3
  [[ " ${CONTROL_EXPECT[$n]:-} " == *" $key "* ]] || fail "rig bug: control $n has no expectation '$key'"
  if out="$("$@")"; then fail "control $n/$key ($label): the judge stayed GREEN on the planted defect: $out"; fi
  [[ -n "$out" ]] || fail "control $n/$key ($label): the judge went red but said nothing about why"
  red "$n/$key: $label: $out"
  mark "control-$n-$key"
}

# need_http / need_eq: the evidence under a control's red must be a REAL reading of the defect's premise.
need_http() { [[ "${2:-}" =~ ^[1-9][0-9]{2}$ && ( -z "${3:-}" || "$2" == "${3:-}" ) ]] || fail "control premise '$1': HTTP '${2:-}'${3:+, wanted $3}: the probe did not answer as the defect needs, so a red judge would prove nothing"; }
need_eq() { [[ -n "${3:-}" && "${2:-}" == "${3:-}" ]] || fail "control premise '$1' is '${2:-}', wanted '${3:-}'"; }

# N5's premises. j_pod_ready goes red for ANY unready pod: missing, pulling, pending, or crash-looping
# for an unrelated reason. N5 plants an instance-document key the old release does not know, so its red
# counts only when the pod exists, has restarted at least once, and its log carries the baseline
# config loader's own refusal of THAT key (backend/core/core/config_load.go:
# `config: decode failed: json: unknown field "dashboardShareLinks"`). The service logs through zerolog's
# JSON writer, so in the container log the quotes arrive escaped (\"dashboardShareLinks\"): both spellings
# are the refusal; any other key is not.
N5_REFUSAL='unknown field "dashboardShareLinks"'
N5_REFUSAL_RE='unknown field \\?"dashboardShareLinks\\?"'
n5_crash_ok() { [[ "${1:-}" =~ ^ready=false\ restarts=([0-9]+)\ phase=Running ]] && ((BASH_REMATCH[1] >= 1)); }
n5_refusal_ok() { grep -qE -- "$N5_REFUSAL_RE" <<<"${1:-}"; }
need_n5_crash() { n5_crash_ok "${1:-}" || fail "control premise 'N5: the old pod started and exited' is '${1:-}': a missing, pending or never-started pod is unready for some other reason, so the red above proves nothing"; }
need_n5_refusal() { n5_refusal_ok "${1:-}" || fail "control premise 'N5: the old pod refused the planted key' not met: its log does not carry '$N5_REFUSAL', so it failed for some other reason"; }

# N7's premise: the re-save must END the link with the endpoint's own 404. Any other non-200 (000, a 500, a
# 429) also turns the judge that wants 200 red and says nothing about the share instant.
need_n7_ended() { need_http "N7: the link is refused as unavailable after the replacing re-save" "${1:-}" 404; }

# N6's premise: with ShareSince unchecked the link must SURVIVE, i.e. answer 200 with the board. Any other
# non-404 (a timeout read as 000, a 500, a 401) also turns j_http red and says nothing about N6.
need_n6_survived() {
  need_http "N6: the planted link still opens after the re-save" "${1:-}" 200
  need_eq "N6: the planted link still serves the board" "${2:-}" "${3:-}"
}

reds_from_marks() {
  local c k out=""
  for c in "${!CONTROL_EXPECT[@]}"; do
    for k in ${CONTROL_EXPECT[$c]}; do
      if marked "control-$c-$k"; then out+=" $c:$k"; fi
    done
  done
  printf '%s\n' "$out"
}

cmd_verdict() {
  local s passed="" lines="" f out waived=""
  for s in "${STAGES[@]}"; do
    if marked "stage-$s"; then
      passed+=" $s"
      if grep -q 'WAIVED' "$marks/stage-$s"; then waived+=" $s($(cut -d' ' -f3- "$marks/stage-$s"))"; fi
    fi
  done
  if [[ -d "$marks" ]]; then
    for f in "$marks"/*; do
      [[ -f "$f" ]] || continue
      lines+="$(basename "$f") $(cat "$f")"$'\n'
    done
  fi
  out="$(j_marks_current "$head_sha" "$target_id" "$lines")" || fail "$out"
  note "$out"
  out="$(j_verdict "$passed" "$(reds_from_marks)")" || fail "$out"
  pass "$out (target $target_id, commit $head_sha)"
  [[ -z "$waived" ]] || warn "PASSED WITH A WAIVER:$waived. A waived judge did not run as specified; say so wherever this verdict is quoted."
}

# watch_upgrade <pid> <seconds> <sample>: run <sample> every <seconds> while the upgrade runs, and once more when
# it is over: a new pod that became Ready during the last sleep stands beside the old pod, which no rollout removes.
watch_upgrade() {
  while kill -0 "$1" 2>/dev/null; do
    "$3"
    sleep "$2"
  done
  "$3"
}

# ---------------------------------------------------------------------------
# selftest: NO cluster. Each judge is fed recorded passes and recorded fails.
# ---------------------------------------------------------------------------

declare -A SELFTEST_PASS=() SELFTEST_FAIL=()

st_pass() {
  local name="$1" fn="$2" out
  shift 2
  out="$("$fn" "$@")" || fail "selftest: $fn refused the recorded GOOD input '$name': $out"
  SELFTEST_PASS[$fn]=$((${SELFTEST_PASS[$fn]:-0} + 1))
}
st_fail() {
  local name="$1" fn="$2" out
  shift 2
  if out="$("$fn" "$@")"; then fail "selftest: $fn accepted the recorded BAD input '$name': $out"; fi
  [[ -n "$out" ]] || fail "selftest: $fn refused '$name' but said nothing about why"
  SELFTEST_FAIL[$fn]=$((${SELFTEST_FAIL[$fn]:-0} + 1))
}
# st_fail_says <name> <needle> <judge> <args...>: red, AND the reason names the needle (a red for the wrong
# reason is not the red the control claims).
st_fail_says() {
  local name="$1" needle="$2" fn="$3" out
  shift 3
  if out="$("$fn" "$@")"; then fail "selftest: $fn accepted the recorded BAD input '$name': $out"; fi
  grep -qF -- "$needle" <<<"$out" || fail "selftest: $fn refused '$name' without naming '$needle': $out"
  SELFTEST_FAIL[$fn]=$((${SELFTEST_FAIL[$fn]:-0} + 1))
}

# Recorded evidence. The share.html block is what nginx.conf's location sends through Traefik (HTTP/2,
# lowercase names); the API block is what PublicShareHandler sets.
ST_HTML_GOOD=$'HTTP/2 200 \r\ncontent-type: text/html\r\ncache-control: no-store\r\ncontent-security-policy: default-src \'none\'; script-src \'self\'; style-src \'self\'; connect-src \'self\'; img-src \'self\' data:; font-src \'self\'; base-uri \'none\'; form-action \'none\'; frame-ancestors \'none\'\r\nx-frame-options: DENY\r\nreferrer-policy: no-referrer\r\nx-content-type-options: nosniff\r\n\r\n'
ST_HTML_STOCK=$'HTTP/2 200 \r\ncontent-type: text/html\r\netag: "abc"\r\naccept-ranges: bytes\r\n\r\n'
ST_API_429=$'HTTP/2 429 \r\nallow: POST\r\ncache-control: no-store\r\ncontent-security-policy: default-src \'none\'; frame-ancestors \'none\'; base-uri \'none\'\r\ncontent-type: application/json\r\npragma: no-cache\r\nreferrer-policy: no-referrer\r\nretry-after: 30\r\nx-content-type-options: nosniff\r\nx-robots-tag: noindex\r\n\r\n'
ST_API_BARE=$'HTTP/2 405 \r\nallow: POST\r\ncontent-type: application/json\r\n\r\n'

# A pod that is Ready only once the upgrade has ended must be seen, and one that never is must not.
selftest_overlap() {
  local seen=0 looks=0 pid
  sleep 1 &
  pid=$!
  # shellcheck disable=SC2329 # watch_upgrade calls it
  late_pod() { looks=$((looks + 1)); kill -0 "$pid" 2>/dev/null || seen=1; }
  watch_upgrade "$pid" 2 late_pod
  ((seen == 1)) || fail "selftest: a pod Ready after the last sample was not seen"
  sleep 1 &
  pid=$! seen=0 looks=0
  # shellcheck disable=SC2329 # watch_upgrade calls it
  no_pod() { looks=$((looks + 1)); }
  watch_upgrade "$pid" 2 no_pod
  ((seen == 0 && looks >= 2)) || fail "selftest: an overlap was reported without a pod, or nothing looked (looks $looks)"
}

selftest_judges() {
  st_pass "exit 0" j_rc "upgrade" 0 0
  st_fail "exit 1" j_rc "upgrade" 1 0
  st_fail "no status" j_rc "upgrade" "" 0

  st_pass "404 wanted" j_http "link after the old pod's re-save" 404 404
  st_fail "N6: the link survived" j_http "link after the old pod's re-save" 200 404
  st_pass "a kept share keeps the link" j_http "link after the old pod's re-save" 200 200
  st_fail "N7: the link ended" j_http "link after the old pod's re-save" 404 200
  st_fail "nothing answered" j_http "board" 000 200
  st_fail "empty" j_http "board" "" 200

  local phase
  for phase in before-upgrade during-overlap after-upgrade after-resave; do
    st_pass "baseline link $phase" j_http "$phase" 200 200
    st_fail "baseline link lost $phase" j_http "$phase" 404 200
    st_pass "baseline board $phase" j_same "$phase title" "Share rig board" "Share rig board"
    st_fail "wrong baseline board $phase" j_same "$phase title" "Other board" "Share rig board"
  done
  st_pass "baseline link revoked" j_http "after revocation" 404 404
  st_fail "baseline link survived revocation" j_http "after revocation" 200 404
  st_pass "dashboard-management refused the revoked credential" j_same "public error" "this link is not available" "this link is not available"
  st_fail "Gateway route missing" j_same "public error" "404 page not found" "this link is not available"

  local issued refused
  issued='{"data":{"createDashboardShareLink":{"link":{"id":"1"},"credential":"dcsl1_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}}}'
  refused='{"data":null,"errors":[{"message":"this version cannot be published as a public link: widget \"w-chart\" (\"Readings\") uses a bucket statistic that a public link cannot show"}]}'
  st_pass "old pod issued the sum chart link" j_chart_link issued "$issued"
  st_pass "new pod refused the sum chart" j_chart_link refused "$refused"
  st_fail "new pod ignored the bucket statistic" j_chart_link refused "$issued"
  st_fail "old pod refused to issue a link" j_chart_link issued "$refused"
  st_fail "unrelated GraphQL refusal" j_chart_link refused '{"errors":[{"message":"forbidden"}]}'

  st_pass "same" j_same "old pod saves" "200 sl-board" "200 sl-board"
  st_fail "graphql error" j_same "old pod saves" "200 graphql-error" "200 sl-board"
  st_fail "empty" j_same "old pod saves" "" "200 sl-board"

  st_pass "zero not-ready" j_count_eq "not-ready samples" 0 0
  st_fail "one not-ready" j_count_eq "not-ready samples" 1 0
  st_fail "unread" j_count_eq "not-ready samples" "" 0
  st_pass "enough samples" j_count_ge "samples" 12 3
  st_fail "too few samples" j_count_ge "samples" 2 3
  st_fail "unread" j_count_ge "samples" "x" 3

  st_pass "enabled" j_text_has "share links on" $'{"level":"info","tenants":["slrig"],"message":"Dashboard share links enabled (Preview)."}' "Dashboard share links enabled"
  st_fail "off" j_text_has "share links on" '{"message":"Serving HTTP."}' "Dashboard share links enabled"
  st_fail "nothing" j_text_has "share links on" "" "Dashboard share links enabled"

  # Headers: the shipped share.html policy passes, the stock nginx config (N3) is red NAMING what is missing.
  st_pass "share.html as shipped" j_headers "share.html" 200 "$ST_HTML_GOOD" "${HTML_POLICY[@]}"
  st_fail_says "N3 stock nginx" "X-Frame-Options missing" j_headers "share.html" 200 "$ST_HTML_STOCK" "${HTML_POLICY[@]}"
  st_fail_says "N3 names the status" "HTTP 200" j_headers "share.html" 200 "$ST_HTML_STOCK" "${HTML_POLICY[@]}"
  st_pass "API 429" j_headers "429" 429 "$ST_API_429" "${API_429_POLICY[@]}"
  local crlf=$'\r\n' ra=$'retry-after: 30\r\n'
  st_fail_says "429 with no Retry-After" "Retry-After missing" j_headers "429" 429 "${ST_API_429//"$ra"/}" "${API_429_POLICY[@]}"
  st_fail_says "N4: a bare 405" "HTTP 405: Cache-Control missing" j_headers "405" 405 "$ST_API_BARE" "${API_POLICY[@]}"
  st_fail_says "an ingress that adds a cache header" "Cache-Control is 'public, max-age=60'" j_headers "200" 200 \
    "${ST_API_429/cache-control: no-store/cache-control: no-store${crlf}cache-control: public, max-age=60}" "${API_POLICY[@]}"
  st_fail_says "a merged cache header" "Cache-Control is 'no-store, max-age=0'" j_headers "200" 200 \
    "${ST_API_429/cache-control: no-store/cache-control: no-store, max-age=0}" "${API_POLICY[@]}"
  st_fail_says "an Expires header" "Expires present" j_headers "200" 200 "${ST_API_429/pragma: no-cache/expires: Thu, 01 Jan 2099 00:00:00 GMT}" "${API_POLICY[@]}"
  st_pass "the last response is judged" j_headers "200" 429 $'HTTP/1.1 100 Continue\r\n\r\n'"$ST_API_429" "${API_429_POLICY[@]}"
  st_fail "no headers read" j_headers "200" 200 "" "${API_POLICY[@]}"
  st_fail "no status" j_headers "200" "" "$ST_API_429" "${API_POLICY[@]}"
  st_fail "unreadable requirement" j_headers "200" 200 "$ST_API_429" "no operator here"

  # The credential search.
  local cred cap needles
  cred="dcsl1_$(printf '\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\xfe\xff' | base64 | tr -d '\n=' | tr '/+' '_-')"
  needles="$(needles_for A "$cred")" || fail "selftest: needles_for refused a well-formed credential"
  [[ "$(grep -c '' <<<"$needles")" == 4 ]] || fail "selftest: needles_for made $(grep -c '' <<<"$needles") needles, wanted 4"
  [[ "$(grep '^A.hex=' <<<"$needles")" == "A.hex=000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1dfeff" ]] ||
    fail "selftest: needles_for decoded the wrong bytes: $(grep '^A.hex=' <<<"$needles")"
  [[ "$(grep '^A.base64=' <<<"$needles")" == "A.base64=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwd/v8=" ]] ||
    fail "selftest: needles_for wrote the wrong standard base64: $(grep '^A.base64=' <<<"$needles")"
  if needles_for A "dcsl1_short" >/dev/null; then fail "selftest: needles_for accepted a malformed credential"; fi
  cap=$'ingress\t2026-12-08T10:00:01.000000000Z\t{"ClientHost":"10.244.0.1","RequestMethod":"POST","RequestPath":"/api/dashboard-management/public/graphql","DownstreamStatus":200}\ndashboard-management\t2026-12-08T10:00:01.100000000Z\t{"level":"info","message":"x"}'
  st_pass "clean capture" j_no_credential "S-LOG" "$cap" "$needles"
  st_fail_says "N1: Traefik keeps headers" "A.credential in ingress:1" j_no_credential "S-LOG" \
    "$cap"$'\ningress\t2026-12-08T10:00:02.000000000Z\t{"request_Authorization":"Bearer '"$cred"'"}' "$needles"
  st_fail_says "N2: refused request logged" "A.body in dashboard-management:1" j_no_credential "S-LOG" \
    "$cap"$'\ndashboard-management\t2026-12-08T10:00:02.000000000Z\t{"header":{"Authorization":["Bearer x'"${cred#dcsl1_}"'"]}}' "$needles"
  st_fail_says "the bytes re-encoded" "A.hex in browser:1" j_no_credential "S-LOG" \
    "$cap"$'\nbrowser\t2026-12-08T10:00:02.000Z\tconsole.log 000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1dfeff' "$needles"
  st_fail "an empty capture" j_no_credential "S-LOG" "" "$needles"
  st_fail "no needles" j_no_credential "S-LOG" "$cap" ""
  st_fail "a needle too short to mean anything" j_no_credential "S-LOG" "$cap" "A.body=abc"

  # Coverage: each request's ingress line names the answering pod, whose whole log was captured.
  local reqs="r200|2026-12-08T10:00:00.000000000Z|2026-12-08T10:00:03.999999999Z|200|POST|/public/graphql|10.244.0.1"
  local ccap="${cap/'"DownstreamStatus":200'/'"DownstreamStatus":200,"ServiceAddr":"10.244.1.7:8080"'}"
  local podlog=$'dm-pod@10.244.1.7\t2026-12-08T09:50:00.000000000Z\t{"message":"Dashboard share links enabled (Preview)."}\ndm-pod@10.244.1.7\t2026-12-08T10:00:01.100000000Z\t{"message":"x"}'
  st_pass "covered" j_log_coverage "S-LOG" "$ccap"$'\n'"$podlog" "$reqs"
  st_fail_says "the answering pod's log is missing" "r200=pod-log-missing@10.244.1.7" j_log_coverage "S-LOG" "$ccap" "$reqs"
  st_fail_says "another pod's log" "pod-log-missing" j_log_coverage "S-LOG" "$ccap"$'\n'"${podlog//10.244.1.7/10.244.1.8}" "$reqs"
  st_fail_says "the pod's log cut short" "r200=pod-log-not-from-start" j_log_coverage "S-LOG" "$ccap"$'\n'"$(sed -n 2p <<<"$podlog")" "$reqs"
  st_fail_says "no ServiceAddr" "r200=no-ServiceAddr" j_log_coverage "S-LOG" "$cap"$'\n'"$podlog" "$reqs"
  st_fail_says "another client" "r200=no-ingress-line" j_log_coverage "S-LOG" "${ccap/10.244.0.1/10.244.0.9}"$'\n'"$podlog" "$reqs"
  # shellcheck disable=SC2001 # a JSON key with quotes reads more plainly in sed than in ${var//}
  st_fail_says "another status" "r200=no-ingress-line" j_log_coverage "S-LOG" "$(sed 's/"DownstreamStatus":200/"DownstreamStatus":404/' <<<"$ccap")"$'\n'"$podlog" "$reqs"
  st_fail_says "outside the window" "r200=no-ingress-line" j_log_coverage "S-LOG" "${ccap//T10:00:0/T10:01:0}"$'\n'"$podlog" "$reqs"
  st_fail_says "an incomplete request spec" "incomplete" j_log_coverage "S-LOG" "$ccap"$'\n'"$podlog" "${reqs%|*}|"
  st_fail "an empty capture" j_log_coverage "S-LOG" "" "$reqs"
  st_fail "no requests" j_log_coverage "S-LOG" "$ccap"$'\n'"$podlog" ""

  st_pass "ready" j_pod_ready "old pod" "ready=true restarts=0 phase=Running"
  st_fail_says "N5: crash-looping" "not Ready" j_pod_ready "old pod" "ready=false restarts=3 phase=Running"
  st_fail "restarted once" j_pod_ready "old pod" "ready=true restarts=1 phase=Running"
  st_fail "missing" j_pod_ready "old pod" "missing"
  st_fail "unread" j_pod_ready "old pod" ""

  st_pass "current marks" j_marks_current abc v1.14.0-rc.1 $'stage-S-LOG abc v1.14.0-rc.1\ncontrol-N1-credential abc v1.14.0-rc.1'
  st_fail "a mark from another commit" j_marks_current abc v1.14.0-rc.1 $'stage-S-LOG abc v1.14.0-rc.1\ncontrol-N1-credential old v1.14.0-rc.1'
  st_fail "a mark from another release" j_marks_current abc v1.14.0-rc.1 'stage-S-LOG abc v1.14.0-rc.2'
  st_fail "no marks" j_marks_current abc v1.14.0-rc.1 ""
  st_fail "unknown HEAD" j_marks_current unknown v1.14.0-rc.1 'stage-S-LOG unknown v1.14.0-rc.1'

  local allreds="N1:credential N2:credential N3:html N4:status400 N4:status405 N5:ready N6:survives N7:ended"
  st_pass "everything" j_verdict "S-ROLL S-LOG S-HDR" "$allreds"
  st_fail_says "a stage that did not run" "S-HDR did not pass" j_verdict "S-ROLL S-LOG" "$allreds"
  st_fail_says "half of N4" "control N4 expectation status405 never went red" j_verdict "S-ROLL S-LOG S-HDR" "${allreds/ N4:status405/}"
  st_fail_says "N6 stayed green" "control N6 expectation survives never went red" j_verdict "S-ROLL S-LOG S-HDR" "${allreds/ N6:survives/}"
  st_fail_says "N7 stayed green" "control N7 expectation ended never went red" j_verdict "S-ROLL S-LOG S-HDR" "${allreds/ N7:ended/}"
  st_fail "nothing" j_verdict "" ""
}

selftest_helpers() {
  local got
  got="$(printf 'ingress\t2026-12-08T10:00:01.5Z\tx\nbrowser\t2026-12-08T10:00:01.123Z\ty\nfrontend\t2026-12-08T10:00:01Z\tz\n' | norm_ts | cut -f2 | tr '\n' ' ')"
  [[ "$got" == "2026-12-08T10:00:01.500000000Z 2026-12-08T10:00:01.123000000Z 2026-12-08T10:00:01.000000000Z " ]] ||
    fail "selftest: norm_ts wrote '$got'"
  local later="2026-12-08T10:00:01.500000000Z" earlier="2026-12-08T10:00:01.123000000Z"
  [[ "$later" > "$earlier" ]] || fail "selftest: normalised times do not compare as strings"
  got="$(learn_client $'frontend\tT\t"RequestPath":"/dash/sl-calib-1"\ningress\tT\t{"ClientHost":"172.18.0.1","RequestPath":"/dash/sl-calib-1"}\ningress\tT\t{"ClientHost":"10.0.0.9","RequestPath":"/dash/sl-calib-2"}' /dash/sl-calib-1)"
  [[ "$got" == 172.18.0.1 ]] || fail "selftest: learn_client read '$got'"
  got="$(learn_client $'ingress\tT\t{"ClientHost":"10.0.0.9","RequestPath":"/dash/other"}' /dash/sl-calib-1)"
  [[ -z "$got" ]] || fail "selftest: learn_client invented '$got'"
  got="$(nginx_base_from "$(cat "$repo_root/frontend/Dockerfile")")"
  [[ "$got" == nginxinc/nginx-unprivileged:*@sha256:* ]] || fail "selftest: the nginx base read from frontend/Dockerfile is '$got'"
  [[ "$(header_values $'HTTP/2 200\r\nX-A: 1\r\nx-a:  2 \r\n' X-A | tr '\n' ',')" == "1,2," ]] || fail "selftest: header_values"
  selftest_pf
}

# A stand-in for kubectl port-forward: listens on a free 127.0.0.1 port, writes "<its pid> <port>" to the
# file it is given, and exits by itself after 60 s (an interrupted accept does not end it: only a signal
# that kills it, or the alarm, frees the port).
ST_LISTENER='my $f = shift;
  my $s = IO::Socket::INET->new(LocalAddr => "127.0.0.1", LocalPort => 0, Listen => 5) or die "listen: $!\n";
  open(my $o, ">", "$f.tmp") or die "$f.tmp: $!\n"; print $o "$$ ", $s->sockport, "\n"; close $o;
  rename("$f.tmp", $f) or die "$f: $!\n";
  $SIG{HUP} = "IGNORE"; $SIG{PIPE} = "IGNORE"; alarm 60;
  while (1) { if (accept(my $c, $s)) { close $c } else { select(undef, undef, undef, 0.05) } }'
st_listener_wrapped() { perl -MIO::Socket::INET -e "$ST_LISTENER" "$1"; }
# st_listening <pid file>: wait for the listener, print "<its pid> <port>", and require the port held.
st_listening() {
  local lpid lport
  for _ in $(seq 1 40); do [[ -s "$1" ]] && break; sleep 0.25; done
  [[ -s "$1" ]] || fail "selftest: the stand-in listener did not start"
  read -r lpid lport <"$1"
  port_held "$lport" || fail "selftest: the stand-in listener's port $lport is not held, so pf_release would prove nothing"
  echo "$lpid $lport"
}
# pf_release, on a forward started directly (released: the port is free) and on the rc.1 defect, one started
# through a function (refused: the orphan still holds the port; the orphan is then killed by its own pid).
selftest_pf() {
  local d pid lpid lport out
  d="$(mktemp -d)"
  perl -MIO::Socket::INET -e "$ST_LISTENER" "$d/direct" &
  pid=$!
  read -r lpid lport <<<"$(st_listening "$d/direct")"
  out="$(pf_release "$pid" "$lport")" || { kill "$lpid" 2>/dev/null; rm -rf "$d"; fail "selftest: pf_release refused a forward started directly: $out"; }

  st_listener_wrapped "$d/wrapped" &
  pid=$!
  read -r lpid lport <<<"$(st_listening "$d/wrapped")"
  [[ "$lpid" != "$pid" ]] || { kill "$lpid" 2>/dev/null; rm -rf "$d"; fail "selftest: this shell ran the wrapped listener as \$! itself, so the orphan premise does not hold"; }
  if out="$(pf_release "$pid" "$lport")"; then kill "$lpid" 2>/dev/null; rm -rf "$d"; fail "selftest: pf_release accepted a release that left an orphan holding port $lport: $out"; fi
  grep -qF "port $lport is still held" <<<"$out" || { kill "$lpid" 2>/dev/null; rm -rf "$d"; fail "selftest: pf_release refused the orphan without naming its port: $out"; }
  kill "$lpid" 2>/dev/null || true
  for _ in $(seq 1 40); do port_held "$lport" || break; sleep 0.25; done
  rm -rf "$d"
  ! port_held "$lport" || fail "selftest: the orphan listener on $lport outlived its own kill"
}

# Each planted defect is applied to a copy of THIS tree's source: it must apply exactly once, change the
# file, and refuse a second application (the patch reads the shipped code, not code it already changed).
selftest_plants() {
  local t n dm="$repo_root/backend/services/dashboard-management"
  t="$(mktemp -d "${TMPDIR:-/tmp}/sharelink-rig-plants.XXXXXX")"
  for n in n2 n4 n6 n7; do
    rm -rf "${t:?}/model"
    mkdir -p "$t/model"
    cp "$dm/model/public_share.go" "$dm/model/share_links.go" "$dm/model/api_shares.go" "$t/model/"
    "plant_$n" "$t" 2>/dev/null || { rm -rf "$t"; fail "selftest: the ${n^^} defect does not apply to this tree's dashboard-management; the source moved"; }
    if cmp -s "$dm/model/public_share.go" "$t/model/public_share.go" && cmp -s "$dm/model/share_links.go" "$t/model/share_links.go" &&
      cmp -s "$dm/model/api_shares.go" "$t/model/api_shares.go"; then
      rm -rf "$t"
      fail "selftest: ${n^^} planted without changing anything"
    fi
    if "plant_$n" "$t" 2>/dev/null; then rm -rf "$t"; fail "selftest: ${n^^} applied twice; its pattern does not read the shipped code"; fi
  done
  # What each plant must leave behind.
  cp "$dm/model/public_share.go" "$t/model/"
  plant_n4 "$t"
  awk '/digest, ok := policy.Key.ShareLinkDigest/ { d = NR } /h.Set\("Cache-Control", "no-store"\)/ { c = NR } /r.Method != http.MethodPost/ { m = NR }
    END { exit !(d && c && m && m < d && d < c) }' "$t/model/public_share.go" || { rm -rf "$t"; fail "selftest: N4 did not move the headers after the credential check"; }
  cp "$dm/model/public_share.go" "$t/model/"
  plant_n2 "$t"
  grep -q 'log.Warn().Interface("header", r.Header)' "$t/model/public_share.go" || { rm -rf "$t"; fail "selftest: N2 does not log r.Header"; }
  cp "$dm/model/share_links.go" "$t/model/"
  plant_n6 "$t"
  ! grep -q 'ShareSince) {' "$t/model/share_links.go" || { rm -rf "$t"; fail "selftest: N6 left the ShareSince comparison in OpenShareLink"; }
  cp "$dm/model/api_shares.go" "$t/model/"
  plant_n7 "$t"
  ! grep -q 'kept\[a\] = true' "$t/model/api_shares.go" || { rm -rf "$t"; fail "selftest: N7 still keeps a kept customer's share row"; }
  rm -rf "$t"
}

selftest_tables() {
  local s c j
  for s in "${STAGES[@]}"; do
    for c in ${STAGE_CONTROLS[$s]}; do
      [[ -n "${CONTROL_EXPECT[$c]:-}" ]] || fail "selftest: control $c ($s) has no expectations"
      [[ -n "${CONTROL_JUDGES[$c]:-}" ]] || fail "selftest: control $c ($s) has no judge"
      for j in ${CONTROL_JUDGES[$c]}; do
        [[ " ${JUDGES[*]} " == *" $j "* ]] || fail "selftest: control $c names unregistered judge $j"
      done
    done
  done
  for c in "${!CONTROL_JUDGES[@]}"; do
    [[ " ${STAGE_CONTROLS[*]} " == *" $c "* ]] || fail "selftest: control $c is bound to no stage"
  done
  [[ "${#CONTROL_JUDGES[@]}" == 7 && "${#CONTROL_EXPECT[@]}" == 7 ]] || fail "selftest: the tables do not hold exactly N1-N7"
  for j in "${JUDGES[@]}"; do
    [[ "$(type -t "$j")" == function ]] || fail "selftest: judge $j is not defined"
    ((${SELFTEST_PASS[$j]:-0} >= 1)) || fail "selftest: judge $j has no recorded pass"
    ((${SELFTEST_FAIL[$j]:-0} >= 1)) || fail "selftest: judge $j has no recorded fail"
  done
}

selftest_file() {
  local self="${BASH_SOURCE[0]}"
  [[ "$(tr -cd '\r' <"$self" | wc -c | tr -d ' ')" == 0 ]] || fail "selftest: $self has CR characters; it must be LF-only"
  [[ "$(head -c 19 "$self")" == '#!/usr/bin/env bash' ]] || fail "selftest: $self has no working shebang"
}

# selftest_baseline: the derived baseline is the newest final release of the minor below, and a baseline that
# skips a minor is named as one (v1.13.0 under v1.17.0-rc.1 is what dcctl refused). Tags are read from image
# references with and without a digest.
selftest_baseline() {
  local tags=$'v1.9.0\nv1.13.0\nv1.15.0\nv1.16.0-rc.2\nv1.16.0\nv1.16.2\nv1.16.10\nv1.17.0-rc.1\nv1.17.0\nsdk-v9.0.0' got c
  for c in v1.17.0-rc.1=v1.16.10 v1.17.1=v1.16.10 v1.16.0=v1.15.0 v2.0.0-rc.1=v1.17.0 =v1.17.0 v1.9.0=; do
    got="$(previous_minor "${c%%=*}" <<<"$tags")"
    [[ "$got" == "${c#*=}" ]] || fail "selftest: the baseline derived for '${c%%=*}' is '$got', wanted '${c#*=}'"
  done
  for c in "ghcr.io/x/dm:v1.15.0=v1.15.0" "ghcr.io/x/dm:v1.16.0@sha256:ab12=v1.16.0" "localhost:5000/dm:sl-1=sl-1" "localhost:5000/dm=" "ghcr.io/x/dm@sha256:ab12="; do
    got="$(image_tag "${c%=*}")"
    [[ "$got" == "${c##*=}" ]] || fail "selftest: the tag read from '${c%=*}' is '$got', wanted '${c##*=}'"
  done
  for c in "v1.13.0 v1.17.0-rc.1" "v1.15.0 v1.17.0" "v1.17.0 v2.1.0"; do
    # shellcheck disable=SC2086 # two words on purpose
    skips_minor $c || fail "selftest: $c was not read as skipping a minor"
  done
  for c in "v1.16.0 v1.17.0-rc.1" "v1.16.0 v1.16.1" "v1.18.0 v2.0.0" "v1.13.0 tree"; do
    # shellcheck disable=SC2086 # two words on purpose
    ! skips_minor $c || fail "selftest: $c was read as skipping a minor"
  done
}

selftest_baseline_routing() (
  # Excerpt of v1.18.0 bootstrap local --help, plus its recorded refusal of the old argv.
  local bootstrap_flag=""
  # shellcheck disable=SC2329 # called by name through baseline_local_dcctl
  recorded_dcctl() {
    case "$*" in
      'bootstrap local --help')
        printf '%s\n' 'Flags:' '      --host string                                 ingress host to expose the instance on'
        if [[ -n "$bootstrap_flag" ]]; then printf '%s\n' "$bootstrap_flag"; fi
        ;;
      'bootstrap local rig --version v1.18.0') [[ -z "$bootstrap_flag" ]] ;;
      'bootstrap local rig --version v1.18.0 --ingress-controller gateway')
        if [[ -z "$bootstrap_flag" ]]; then
          echo 'Error: unknown flag: --ingress-controller' >&2
          return 1
        fi
        ;;
      'upgrade local rig --version v1.18.0') ;;
      *) echo "unexpected dcctl arguments: $*" >&2; return 1 ;;
    esac
  }
  baseline_local_dcctl recorded_dcctl v1.18.0 bootstrap rig || fail "selftest: v1.18.0 bootstrap rejected the routing arguments"
  baseline_local_dcctl recorded_dcctl v1.18.0 upgrade rig || fail "selftest: v1.18.0 upgrade was given routing arguments"
  bootstrap_flag='      --ingress-controller string                 which front end serves the instance'
  baseline_local_dcctl recorded_dcctl v1.18.0 bootstrap rig || fail "selftest: bootstrap help advertises the flag but bootstrap did not get it"
  pass "baseline routing: v1.18.0 bootstrap succeeds, upgrade gets no routing flag, and bootstrap gets the Gateway flag when supported"
)

selftest_oauth_rollout() {
  local pods active_observe
  # Reduced pod-list evidence for the rollout race: the old observe pod still appears after rollout status.
  pods='{"items":[
    {"metadata":{"deletionTimestamp":"2026-12-20T20:00:00Z"},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"False"}]},
     "spec":{"containers":[{"name":"user-management","env":[{"name":"DC_UNSCOPED_CLIENT_CREDENTIALS","value":"observe"}]}]}},
    {"metadata":{},"status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]},
     "spec":{"containers":[{"name":"user-management","env":[{"name":"DC_UNSCOPED_CLIENT_CREDENTIALS","value":"enforce"}]}]}}
  ]}'
  pods_enforce_oauth <<<"$pods" || fail "selftest: OAuth rollout counted the terminating observe pod"
  # The shared judge itself still refuses that terminating pod: the claims bridge relies on it.
  if jq -ef "$repo_root/hack/lib/bridge-oauth-enforced.jq" >/dev/null <<<"$pods"; then
    fail "selftest: the shared OAuth judge stopped counting a terminating observe pod"
  fi
  active_observe="$(jq 'del(.items[0].metadata.deletionTimestamp)' <<<"$pods")"
  if pods_enforce_oauth <<<"$active_observe"; then
    fail "selftest: OAuth rollout accepted a non-terminating observe pod"
  fi
  pass "OAuth rollout: terminating observe pod ignored, non-terminating observe pod refused, shared judge unchanged"
}

# selftest_premises: N5, N6 and N7 count only on their own evidence. Each premise accepts the planted state
# and refuses every unrelated way the same judge goes red.
selftest_premises() {
  n5_crash_ok "ready=false restarts=2 phase=Running" || fail "selftest: N5 refused a pod that started and exited twice"
  ! n5_crash_ok "" || fail "selftest: N5 accepted a pod whose state was never read (missing)"
  ! n5_crash_ok "missing" || fail "selftest: N5 accepted a missing pod"
  ! n5_crash_ok "ready=false restarts=0 phase=Pending (no container yet)" || fail "selftest: N5 accepted a pod that never started"
  ! n5_crash_ok "ready=false restarts=0 phase=Running" || fail "selftest: N5 accepted a pod that never restarted"
  ! n5_crash_ok "ready=true restarts=1 phase=Running" || fail "selftest: N5 accepted a Ready pod"
  n5_refusal_ok 'config: decode failed: json: unknown field "dashboardShareLinks"' || fail "selftest: N5 refused the baseline loader's own refusal"
  n5_refusal_ok '{"level":"fatal","error":"config: decode failed: json: unknown field \"dashboardShareLinks\"","message":"startup"}' ||
    fail "selftest: N5 refused the refusal as zerolog writes it (JSON, escaped quotes)"
  ! n5_refusal_ok '{"level":"fatal","error":"config: decode failed: json: unknown field \"somethingElse\""}' ||
    fail "selftest: N5 accepted the JSON refusal of another key"
  ! n5_refusal_ok 'dial tcp 10.0.0.1:5432: connect: connection refused' || fail "selftest: N5 accepted an unrelated startup failure"
  ! n5_refusal_ok 'config: decode failed: json: unknown field "somethingElse"' || fail "selftest: N5 accepted the refusal of another key"
  ! n5_refusal_ok "" || fail "selftest: N5 accepted an empty log"
  (need_n6_survived 200 "Board" "Board") >/dev/null 2>&1 || fail "selftest: N6 refused a link that survived with its board"
  (need_n7_ended 404) >/dev/null 2>&1 || fail "selftest: N7 refused the endpoint's own 404"
  local code
  for code in "" 000 500 429 200; do
    if (need_n7_ended "$code") >/dev/null 2>&1; then fail "selftest: N7 accepted HTTP '$code' as an ended link"; fi
  done
  for code in 000 500 401 404; do
    if (need_n6_survived "$code" "Board" "Board") >/dev/null 2>&1; then fail "selftest: N6 accepted HTTP $code as a surviving link"; fi
  done
  if (need_n6_survived 200 "" "Board") >/dev/null 2>&1; then fail "selftest: N6 accepted a 200 that served no board"; fi
  if (need_n6_survived 200 "Other" "Board") >/dev/null 2>&1; then fail "selftest: N6 accepted a 200 that served another board"; fi
}

cmd_selftest() {
  say "selftest: every judge is fed recorded good and bad evidence; no cluster is touched"
  selftest_judges
  selftest_overlap
  selftest_helpers
  selftest_plants
  selftest_tables
  selftest_file
  selftest_premises
  selftest_baseline
  selftest_baseline_routing
  selftest_oauth_rollout
  local j total_p=0 total_f=0
  for j in "${JUDGES[@]}"; do
    total_p=$((total_p + ${SELFTEST_PASS[$j]:-0}))
    total_f=$((total_f + ${SELFTEST_FAIL[$j]:-0}))
    note "$j: ${SELFTEST_PASS[$j]:-0} recorded pass, ${SELFTEST_FAIL[$j]:-0} recorded fail"
  done
  pass "selftest: ${#JUDGES[@]} judges, $total_p recorded passes accepted, $total_f recorded fails refused; N2, N4, N6 and N7 apply exactly once to this tree; a port-forward orphan is refused and a direct one released; ${#CONTROL_JUDGES[@]} planted defects, each bound to a stage, an expectation set and a registered judge"
}

case "${1:-}" in
selftest)
  cmd_selftest
  exit 0
  ;;
verdict)
  cmd_verdict
  exit 0
  ;;
up | run | all | down) ;;
*)
  echo "usage: $0 up|run|verdict|all|down|selftest" >&2
  exit 2
  ;;
esac

# ===========================================================================
# Everything below needs a cluster. Nothing above this line does.
# ===========================================================================

cluster="${DC_SHARELINK_RIG_CLUSTER:-dc-sharelinkrig}"
kube_context="kind-$cluster"
instance="${DC_SHARELINK_RIG_INSTANCE:-slrig}"
namespace="dci-$instance"
host="${DC_SHARELINK_RIG_HOST:-$instance.devicechain.test}"
https_port="${DC_SHARELINK_RIG_HTTPS_PORT:-18743}"
pf_port="${DC_SHARELINK_RIG_PF_PORT:-18790}"
min_free_gb="${DC_SHARELINK_RIG_MIN_FREE_GB:-80}"
baseline="${DC_SHARELINK_RIG_BASELINE:-$(git -C "$repo_root" tag -l 'v*' | previous_minor "$release")}"
tenant="${DC_SHARELINK_RIG_TENANT:-slrig}"
customer="acme"
member_email="sharelink-rig@$tenant.test"
board="sl-board"
board_title="Share rig board"
device="sl-dev-1"
dprofile="sl-rig-profile"
dtype="sl-rig-type"
mqtt_node_port="${DC_SHARELINK_RIG_MQTT_NODE_PORT:-31883}"
# device-management's maxEventFutureSkewSeconds: a link reads a device only from its ownership edge plus
# this, so readings are published only after it has passed.
skew_seconds="${DC_SHARELINK_RIG_SKEW_SECONDS:-300}"
only_stages="${DC_SHARELINK_RIG_STAGES:-}"
traefik_ns="${DC_SHARELINK_RIG_TRAEFIK_NAMESPACE:-traefik}"
traefik_deploy="${DC_SHARELINK_RIG_TRAEFIK_DEPLOYMENT:-traefik}"
# shellcheck source=hack/lib/rig-browser.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib/rig-browser.sh"
browser_image="${DC_SHARELINK_RIG_BROWSER_IMAGE:-$browser_image}"
playwright_version="${DC_SHARELINK_RIG_PLAYWRIGHT_VERSION:-$playwright_version}"
mqtt_image="${DC_SHARELINK_RIG_MQTT_IMAGE:-eclipse-mosquitto:2@sha256:860aeb5d63ce509508f6dcfb2bc8a1c1dd2bc60555b562b45ce90e52d8dabb0f}"
registry="localhost:5000"
registry_container="kind-registry"
registry_image="registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2"
published_registry="ghcr.io/devicechain-io"
old_pod="sl-dm-old"

[[ "$cluster" != devicechain ]] || { echo "refusing: DC_SHARELINK_RIG_CLUSTER=devicechain is the shared developer cluster" >&2; exit 2; }
[[ "$instance" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || fail "DC_SHARELINK_RIG_INSTANCE must be a DNS label, got '$instance'"
[[ "$baseline" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail "no baseline: this clone has no final release tag below $target_id (git fetch --tags), and DC_SHARELINK_RIG_BASELINE is '${DC_SHARELINK_RIG_BASELINE:-}'"

winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
umask 077
mkdir -p "$state_dir"
kubeconfig="$(winpath "$state_dir/kubeconfig")"
export KUBECONFIG="$kubeconfig"
creds="$state_dir/creds"
mkdir -p "$creds"

rig_cmd="${1:-?}"
run_log="$state_dir/run-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(redact | tee -a "$run_log") 2>&1

rig_tmp="$(mktemp -d "$state_dir/tmp.XXXXXX")"
# Restores the cleanup trap performs however a stage ends. Each is set while its change is in place.
traefik_restore=0
dm_restore_to=""
fe_restore_to=""
em_restore_to=""
secret_restore=0
pf_pid=""
cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  [[ -z "$pf_pid" ]] || kill "$pf_pid" 2>/dev/null
  # Each restore in a subshell of its own: one that fails must not skip the others.
  if [[ "$secret_restore" == 1 ]]; then (restore_instance_secret) >/dev/null 2>&1 || echo "cleanup: could not put the instance document back" >&2; fi
  if [[ -n "$em_restore_to" ]]; then k -n "$namespace" scale deploy/event-management --replicas="$em_restore_to" >/dev/null 2>&1; fi
  if [[ -n "$dm_restore_to" ]]; then (set_image dashboard-management "$dm_restore_to") >/dev/null 2>&1 || echo "cleanup: could not restore dashboard-management" >&2; fi
  if [[ -n "$fe_restore_to" ]]; then (set_image frontend "$fe_restore_to") >/dev/null 2>&1 || echo "cleanup: could not restore the frontend" >&2; fi
  if [[ "$traefik_restore" == 1 ]]; then (traefik_accesslog restore) >/dev/null 2>&1 || echo "cleanup: could not restore Traefik's arguments" >&2; fi
  k -n "$namespace" delete pod "$old_pod" --ignore-not-found --wait=false >/dev/null 2>&1
  rm -rf "${rig_tmp:?}"
  printf 'sharelink-rig: %s exited with status %d\n' "$rig_cmd" "$rc" >>"$run_log"
  exit "$rc"
}
trap cleanup EXIT

need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }
# jq on Windows writes CRLF unless told not to.
if command jq -b -n 1 >/dev/null 2>&1; then jq() { command jq -b "$@"; }; fi
k() { kubectl --kubeconfig "$kubeconfig" --context "$kube_context" "$@"; }
# shellcheck source=lib/instance-storage-receipt.sh
. "$repo_root/hack/lib/instance-storage-receipt.sh"
dk() { MSYS_NO_PATHCONV=1 docker "$@"; }
# A container of this rig's own: labelled, so nothing here ever touches another one.
rig_label="devicechain.io/sharelink-rig=$cluster"
container_user=()
if ! command -v cygpath >/dev/null 2>&1; then container_user=(--user "$(id -u):$(id -g)"); fi

# ---------------------------------------------------------------------------
# Releases: the baseline's dcctl, and the target's when it is a published release
# ---------------------------------------------------------------------------

host_os="$(go env GOHOSTOS 2>/dev/null || echo linux)"
host_arch="$(go env GOHOSTARCH 2>/dev/null || echo amd64)"
exe=""
[[ "$host_os" != windows ]] || exe=".exe"
curl_revoke=()
[[ "$(curl -V 2>/dev/null)" != *[Ss]channel* ]] || curl_revoke=(--ssl-no-revoke)

# fetch_dcctl <tag>: the release's dcctl for this host in $state_dir/release-<tag>/, its archive checked
# against the release's checksums AND its build provenance from release.yml at that tag, unpacked afresh
# every time. Prints the path.
fetch_dcctl() {
  local tag="$1" v dir base archive want sum unpack
  v="${tag#v}" dir="$state_dir/release-$tag"
  base="https://github.com/devicechain-io/devicechain/releases/download/$tag"
  need gh
  mkdir -p "$dir"
  curl -fsSL --max-time 120 "${curl_revoke[@]}" -o "$dir/checksums.txt" "$base/checksums.txt" >&2 || fail "could not download $base/checksums.txt"
  if [[ "$host_os" == windows ]]; then archive="dcctl_${v}_windows_${host_arch}.zip"; else archive="dcctl_${v}_${host_os}_${host_arch}.tar.gz"; fi
  want="$(awk -v f="$archive" '($2 == f || $2 == "*" f) && w == "" { w = $1 } END { print w }' "$dir/checksums.txt")"
  [[ -n "$want" ]] || fail "$archive: the release's checksums do not name it"
  sum=""
  [[ ! -f "$dir/$archive" ]] || sum="$(sha256sum "$dir/$archive" | awk '{ print $1 }')"
  if [[ "$sum" != "$want" ]]; then
    curl -fsSL --max-time 600 "${curl_revoke[@]}" -o "$dir/$archive" "$base/$archive" >&2 || fail "could not download $base/$archive"
    sum="$(sha256sum "$dir/$archive" | awk '{ print $1 }')"
  fi
  [[ "$sum" == "$want" ]] || fail "$archive: sha256 $sum, the release's checksums say '$want'"
  gh attestation verify "$(winpath "$dir/$archive")" --repo devicechain-io/devicechain \
    --signer-workflow devicechain-io/devicechain/.github/workflows/release.yml --source-ref "refs/tags/$tag" >/dev/null ||
    fail "$archive: its hash matches, but gh attestation verify finds no provenance from release.yml at refs/tags/$tag"
  unpack="$(mktemp -d "$dir/unpack.XXXXXX")"
  if [[ "$host_os" == windows ]]; then
    (cd "$unpack" && unzip -o -q "../$archive" "dcctl$exe") || fail "could not unpack dcctl from $archive"
  else
    (cd "$unpack" && tar xzf "../$archive" dcctl) || fail "could not unpack dcctl from $archive"
  fi
  mv -f "$unpack/dcctl$exe" "$dir/dcctl$exe"
  rmdir "$unpack"
  chmod +x "$dir/dcctl$exe"
  printf '%s' "$dir/dcctl$exe"
}

base_dcctl=""
target_dcctl=""
target_registry=""
target_tag=""
ensure_base_dcctl() { [[ -n "$base_dcctl" ]] || base_dcctl="${DC_BASELINE_CLI:-$(fetch_dcctl "$baseline")}"; }

# ensure_target: the dcctl, registry and tag the upgrade moves to. A published release is downloaded and
# verified; this tree is built (dcctl, and every image under a unique tag, pushed to the local registry).
ensure_target() {
  [[ -z "$target_dcctl" ]] || return 0
  if [[ -n "$release" ]]; then
    target_dcctl="${DC_RIG_STAMPED_CLI:-$(fetch_dcctl "$release")}"
    target_registry="$published_registry"
    target_tag="$release"
    return
  fi
  say "building dcctl and every image from this tree"
  make -C "$repo_root/backend/cli" build >/dev/null
  target_dcctl="$repo_root/backend/cli/build/dcctl$exe"
  [[ -x "$target_dcctl" ]] || fail "dcctl was not built at $target_dcctl"
  target_registry="$registry"
  if [[ -s "$state_dir/target-tag" ]]; then
    target_tag="$(cat "$state_dir/target-tag")"
    note "reusing the images built under $target_tag"
  else
    target_tag="sl-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)"
    ensure_registry
    REGISTRY="$registry" TAG="$target_tag" "$repo_root/deploy/local/build-images.sh"
    printf '%s\n' "$target_tag" >"$state_dir/target-tag"
  fi
  "$repo_root/hack/ensure-operand-image.sh" "$cluster" || fail "could not make the event-store operand image available to the cluster"
}

# ---------------------------------------------------------------------------
# up / down
# ---------------------------------------------------------------------------

cluster_exists() { grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; }

disk_guard() {
  local free
  free="$(df -Pk "$HOME" | awk 'NR==2 {printf "%d", $4/1024/1024}')"
  [[ "$free" -ge "$min_free_gb" ]] || fail "only ${free} GB free on the disk holding $HOME; this rig needs at least $min_free_gb (DC_SHARELINK_RIG_MIN_FREE_GB)"
  note "disk: ${free} GB free (floor $min_free_gb)"
}

# The local registry the planted images (and, building this tree, every image) are pushed to. The kind
# cluster mirrors localhost:5000 to it.
ensure_registry() {
  if [[ "$(docker inspect -f '{{.State.Running}}' "$registry_container" 2>/dev/null || true)" != true ]]; then
    say "starting the local registry $registry_container"
    local img
    img="$("$repo_root/hack/docker-pull.sh" "$registry_image")" || fail "could not pull $registry_image"
    dk run -d --restart=always -p "127.0.0.1:5000:5000" --name "$registry_container" "$img" >/dev/null
  fi
  dk network connect kind "$registry_container" >/dev/null 2>&1 || true
}

create_cluster() {
  if cluster_exists; then
    k get ns kube-system >/dev/null 2>&1 || fail "kind cluster $cluster exists but is not in $kubeconfig; it was not made by this rig (pick DC_SHARELINK_RIG_CLUSTER)"
    note "kind cluster $cluster already exists; reusing it"
    return
  fi
  say "creating kind cluster $cluster (kubeconfig $kubeconfig, https on 127.0.0.1:$https_port)"
  cat >"$rig_tmp/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://kind-registry:5000"]
nodes:
  - role: control-plane
    kubeadmConfigPatches:
      - |
        kind: InitConfiguration
        nodeRegistration:
          kubeletExtraArgs:
            node-labels: "ingress-ready=true"
    extraPortMappings:
      - containerPort: 443
        hostPort: $https_port
        listenAddress: "127.0.0.1"
        protocol: TCP
EOF
  kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config "$(winpath "$rig_tmp/kind.yaml")" --wait 120s
}

cmd_up() {
  need kind; need kubectl; need docker; need jq; need curl; need openssl; need gh
  ! skips_minor "$baseline" "$target_id" || fail "$baseline -> $target_id skips a minor release, which dcctl refuses: unset DC_SHARELINK_RIG_BASELINE or name a release of the minor before"
  disk_guard
  create_cluster
  ensure_registry
  if k get ns "$namespace" >/dev/null 2>&1; then
    note "instance $instance already exists on $cluster; reusing it"
  else
    [[ ! -e "${HOME:?}/.devicechain/instances/$instance" ]] ||
      fail "$HOME/.devicechain/instances/$instance exists but the instance is not on $cluster: it belongs to something else; pick DC_SHARELINK_RIG_INSTANCE"
    ensure_base_dcctl
    rm -f "$state_dir/seeded" "$state_dir/target-tag"
    say "installing the cluster at the PUBLISHED $baseline with its own dcctl"
    "$base_dcctl" install local --yes --cluster "$cluster" --no-monitoring --version "$baseline" 2>&1 | redact
    say "bootstrapping $instance at $baseline (default profile)"
    baseline_local_dcctl "$base_dcctl" "$baseline" bootstrap "$instance" --yes --no-escrow --values "$(winpath "$repo_root/hack/lib/rig-small-node-values.yaml")" --cluster "$cluster" --host "$host" 2>&1 | redact
  fi
  seed
  say "UP COMPLETE: run '${release:+DC_SHARELINK_RIG_RELEASE=$release }hack/sharelink-rig.sh run'"
}

remove_cluster_state() {
  local uid="${1:-}" dir clusters="${HOME:?}/.devicechain/clusters"
  if [[ -n "$uid" ]]; then
    case "$uid" in . | .. | */* | *\\*) fail "refusing to remove state for cluster UID '$uid'" ;; esac
    rm -rf "${clusters:?}/$uid"
  fi
  [[ -d "$clusters" ]] || return 0
  for dir in "$clusters"/*/; do
    [[ -f "$dir/cluster.json" ]] || continue
    if [[ "$(jq -r '.kubeContext // empty' "$dir/cluster.json" 2>/dev/null || true)" == "$kube_context" ]]; then rm -rf "${dir:?}"; fi
  done
}

cmd_down() {
  need kind; need kubectl; need jq
  local uid="" rec="${HOME:?}/.devicechain/instances/$instance/instance.json" recctx d=""
  if cluster_exists; then
    uid="$(k get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null)" ||
      fail "kind cluster $cluster exists but $kubeconfig does not reach it: it is not this rig's; refusing to delete it"
    [[ -n "$uid" ]] || fail "cannot read the kube-system UID of $cluster through $kubeconfig; refusing to delete it"
    if [[ -f "$rec" ]]; then
      recctx="$(jq -r '.kubeContext // empty' "$rec")"
      [[ "$recctx" == "$kube_context" ]] || fail "$rec names context '$recctx', not $kube_context: instance $instance is not this rig's; refusing to destroy it"
      for d in "$state_dir"/release-*/dcctl"$exe" "$repo_root/backend/cli/build/dcctl$exe"; do
        if [[ -x "$d" ]]; then break; fi
      done
      if [[ -x "$d" ]]; then
        say "destroying instance $instance"
        "$d" destroy local "$instance" --yes 2>&1 | redact || warn "dcctl destroy exited non-zero; deleting the cluster anyway"
      fi
    fi
    say "deleting kind cluster $cluster"
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
  fi
  remove_cluster_state "$uid"
  rm -rf "${HOME:?}/.devicechain/instances/${instance:?}" "${state_dir:?}/marks" "${state_dir:?}/creds" "${state_dir:?}/src" "${state_dir:?}/ev"
  rm -f "${state_dir:?}/kubeconfig" "${state_dir:?}"/{seeded,target-tag,member,edge-at,old-dm-pod.json,old-pod-share.log,traefik-args.json,instance-secret.json}
}

# ---------------------------------------------------------------------------
# The platform's APIs, through the ingress, verified against the instance's own CA
# ---------------------------------------------------------------------------

api="https://$host:$https_port"
um="$api/api/user-management"
dm="$api/api/dashboard-management"
dmg="$api/api/device-management"
em="$api/api/event-management"
public_path="/api/dashboard-management/public/graphql"
ingress_ca=""
broker_ca=""
node_ip=""
admin_token=""
tenant_token=""
tenant_token_at=0

curl_api() { curl -sS "${curl_revoke[@]}" --resolve "$host:$https_port:127.0.0.1" --cacert "$(winpath "$ingress_ca")" "$@"; }

# gql <url> <token|-> <query> [variables-json] prints .data; a GraphQL error prints to stderr, returns 1.
gql() {
  local url="$1" token="$2" query="$3" vars="${4:-}" body resp auth=()
  [[ -n "$vars" ]] || vars='{}'
  [[ "$token" == "-" ]] || auth=(-H "Authorization: Bearer $token")
  body="$(jq -n --arg q "$query" --argjson v "$vars" '{query: $q, variables: $v}')"
  resp="$(curl_api -X POST "$url" -H 'Content-Type: application/json' "${auth[@]}" --data-binary @- <<<"$body")" || true
  if [[ -z "$resp" ]] || ! jq -e . >/dev/null 2>&1 <<<"$resp"; then
    echo "transport: no GraphQL response from $url" >&2
    return 1
  fi
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then
    jq -c '[.errors[] | {message, code: .extensions.code}]' <<<"$resp" >&2
    return 1
  fi
  jq -c '.data' <<<"$resp"
}
adm() { gql "$um/admin/graphql" "$admin_token" "$@"; }
dmq() { gql "$dm/graphql" "$tenant_token" "$@"; }
devq() { gql "$dmg/graphql" "$tenant_token" "$@"; }
emq() { gql "$em/graphql" "$tenant_token" "$@"; }
login() {
  gql "$um/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$1" --arg p "$2" '{e:$e,p:$p}')" | jq -r '.login.identityToken'
}

# discover: the ingress CA, the broker CA and the node's address on the kind network.
discover() {
  local secret d
  secret="$(k -n "$namespace" get gateway -o json 2>/dev/null |
    jq -r --arg h "$host" '[.items[].spec.listeners[] | select(.hostname == $h and .tls) | .tls.certificateRefs[]?.name] | .[0] // empty')"
  [[ -n "$secret" ]] || secret="$(k -n "$namespace" get ingress -o json | jq -r '[.items[].spec.tls[]?.secretName] | unique | .[0] // empty')"
  [[ -n "$secret" ]] || fail "nothing in $namespace serves TLS for $host"
  ingress_ca="$state_dir/ingress-ca.pem"
  k -n "$namespace" get secret "$secret" -o json | jq -r '.data["ca.crt"] // empty' | base64 -d >"$ingress_ca"
  [[ -s "$ingress_ca" ]] || fail "ingress TLS secret $secret has no ca.crt"
  broker_ca="$state_dir/broker-ca.pem"
  d="$(k -n "$namespace" get secret -o json | jq -r '[.items[] | select(.metadata.name | endswith("nats-tls")) | .data["ca.crt"] // empty][0] // empty')"
  [[ -n "$d" ]] || fail "no *nats-tls secret with a ca.crt in $namespace: the broker's CA cannot be read"
  base64 -d <<<"$d" >"$broker_ca"
  node_ip="$(docker inspect "$cluster-control-plane" -f '{{with index .NetworkSettings.Networks "kind"}}{{.IPAddress}}{{end}}')"
  [[ -n "$node_ip" ]] || fail "cannot read the kind node's address on the kind network"
}

admin_login() {
  local pw
  pw="$(k -n "$namespace" get secret "dci-$instance-superuser" -o jsonpath='{.data.password}' | base64 -d)"
  [[ -n "$pw" ]] || fail "Secret $namespace/dci-$instance-superuser holds no superuser password"
  admin_token="$(login "superuser@devicechain.local" "$pw")"
  [[ -n "$admin_token" && "$admin_token" != null ]] || fail "could not sign in as the superuser"
}

# refresh_token: the member's tenant token, signed in afresh when the last one is eight minutes old.
# Called in the main shell before each step (never inside $(...), where the refresh would be lost).
refresh_token() {
  ((SECONDS - tenant_token_at >= 480)) || [[ -z "$tenant_token" ]] || return 0
  local pw ident
  pw="$(cat "$creds/member")"
  ident="$(login "$member_email" "$pw")"
  [[ -n "$ident" && "$ident" != null ]] || fail "could not sign in as $member_email"
  tenant_token="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$tenant" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tenant_token" && "$tenant_token" != null ]] || fail "could not enter tenant $tenant"
  tenant_token_at=$SECONDS
}

# The dashboard every stage shares: a label, a latest card on temp and a chart of temp and hum, all on
# one device the customer owns. Two series, so a history read costs 12 of the link's 300 a minute.
board_definition() {
  jq -cn --arg t "$board_title" --arg d "$device" '{
    schemaVersion: 3, title: $t,
    canvas: {grid: {columns: 12, gutter: 8}, breakpoints: {base: 0}},
    widgets: [
      {id: "w-label", type: "label", layout: {base: {mode: "grid", col: 0, row: 0, cols: 12, rows: 1}}, options: {text: "Share link rig"}},
      {id: "w-temp", type: "latest-card", layout: {base: {mode: "grid", col: 0, row: 1, cols: 3, rows: 2}},
       datasource: {kind: "device", deviceToken: $d, measurements: ["temp"]}, options: {measurement: "temp", unit: "C"}},
      {id: "w-chart", type: "timeseries-chart", layout: {base: {mode: "grid", col: 3, row: 1, cols: 9, rows: 4}},
       datasource: {kind: "device", deviceToken: $d, measurements: ["temp", "hum"]}, options: {title: "Readings"}}
    ]}'
}

publish_shared_board() {
  local token="$1" definition="$2"
  dmq 'mutation($r:DashboardCreateRequest!){createDashboard(request:$r){token}}' \
    "$(jq -n --arg t "$token" --arg n "$board_title" --arg d "$definition" '{r:{token:$t,name:$n,definition:$d}}')" >/dev/null || fail "createDashboard $token"
  dmq 'mutation($t:String!){publishDashboard(token:$t){version{version}}}' \
    "$(jq -n --arg t "$token" '{t:$t}')" >/dev/null || fail "publishDashboard $token"
  dmq 'mutation($t:String!,$a:[ScopeAnchorInput!]!){shareDashboard(token:$t,anchors:$a){token}}' \
    "$(jq -n --arg t "$token" --arg c "$customer" '{t:$t,a:[{kind:"CUSTOMER",token:$c}]}')" >/dev/null || fail "shareDashboard $token"
}

# seed (on the baseline): the tenant, a member who administers it, customer acme, a TRACKED relationship
# type, a device the customer owns (with an MQTT credential), and the dashboard, published and shared
# with acme. Once per instance.
seed() {
  [[ ! -f "$state_dir/seeded" ]] || { note "the seed is already in place"; return 0; }
  discover
  admin_login
  say "SEED at $baseline: tenant $tenant, customer $customer, device $device, dashboard $board shared with $customer"
  local tier pw
  tier="$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')"
  [[ -n "$tier" && "$tier" != null ]] || fail "the instance has no tenant tier"
  adm 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$tenant" --arg tier "$tier" '{r:{token:$t,name:"Share link rig",tierToken:$tier}}')" >/dev/null || fail "createTenant"
  pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  printf '%s' "$pw" >"$creds/member"
  adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$member_email" --arg p "$pw" '{e:$e,p:$p}')" >/dev/null || fail "createIdentity"
  adm 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$member_email" --arg t "$tenant" '{e:$e,t:$t}')" >/dev/null || fail "addMembership"
  tenant_token=""
  refresh_token

  devq 'mutation($r:DeviceProfileCreateRequest){createDeviceProfile(request:$r){token}}' "$(jq -n --arg t "$dprofile" '{r:{token:$t,name:"Share rig device"}}')" >/dev/null || fail "createDeviceProfile"
  devq 'mutation($t:String!){publishDeviceProfile(token:$t){version}}' "$(jq -n --arg t "$dprofile" '{t:$t}')" >/dev/null || fail "publishDeviceProfile"
  devq 'mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}' \
    "$(jq -n --arg t "$dtype" --arg p "$dprofile" '{r:{token:$t,name:"Share rig device",profileToken:$p}}')" >/dev/null || fail "createDeviceType"
  devq 'mutation($r:CustomerTypeCreateRequest){createCustomerType(request:$r){token}}' '{"r":{"token":"sl-ctype","name":"Share rig customers"}}' >/dev/null || fail "createCustomerType"
  devq 'mutation($r:CustomerCreateRequest){createCustomer(request:$r){token}}' \
    "$(jq -n --arg t "$customer" '{r:{token:$t,name:"Acme",customerTypeToken:"sl-ctype"}}')" >/dev/null || fail "createCustomer $customer"
  devq 'mutation($r:EntityRelationshipTypeCreateRequest!){createEntityRelationshipType(request:$r){token}}' \
    '{"r":{"token":"sl-owns","name":"Owned by","tracked":true}}' >/dev/null || fail "createEntityRelationshipType (tracked)"
  openssl rand -hex 24 | tr -d '\n' >"$creds/device-secret"
  devq 'mutation($r:DeviceCreateRequest){createDevice(request:$r){token}}' \
    "$(jq -n --arg t "$device" --arg ty "$dtype" '{r:{token:$t,name:$t,deviceTypeToken:$ty}}')" >/dev/null || fail "createDevice"
  devq 'mutation($r:DeviceCredentialCreateRequest){createDeviceCredential(request:$r){token}}' \
    "$(jq -n --arg t "$device-mqtt" --arg d "$device" --rawfile s "$creds/device-secret" \
      '{r:{token:$t,deviceToken:$d,credentialType:"MQTT_BASIC",credentialId:$d,credentialValue:$s,enabled:true}}')" >/dev/null || fail "createDeviceCredential"
  devq 'mutation($r:[EntityRelationshipCreateRequest!]!){createEntityRelationships(requests:$r){token}}' \
    "$(jq -n --arg d "$device" --arg c "$customer" '{r:[{token:"sl-dev-1-owner",sourceType:"device",source:$d,targetType:"customer",target:$c,relationshipType:"sl-owns"}]}')" >/dev/null ||
    fail "createEntityRelationships ($device owned by $customer)"
  date -u +%s >"$state_dir/edge-at"

  publish_shared_board "$board" "$(board_definition)"
  # -s, not -f, is what run and S-ROLL test: the marker holds the time the seed finished.
  date -u +%FT%TZ >"$state_dir/seeded"
  pass "seeded at $baseline"
}

# ---------------------------------------------------------------------------
# Workloads
# ---------------------------------------------------------------------------

selector_of() { # <namespace> <deployment>: its pods' selector as k=v,k=v
  k -n "$1" get deploy "$2" -o json | jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")'
}
image_of() { k -n "$namespace" get deploy "$1" -o jsonpath='{.spec.template.spec.containers[0].image}'; }
# set_image <deployment> <image>: roll to the image and wait until no pod of another template is left.
set_image() {
  local d="$1" c
  c="$(k -n "$namespace" get deploy "$d" -o jsonpath='{.spec.template.spec.containers[0].name}')"
  k -n "$namespace" set image "deploy/$d" "$c=$2" >/dev/null
  k -n "$namespace" rollout status "deploy/$d" --timeout=600s >/dev/null || fail "$d did not roll to $2"
  wait_single_template "$d"
}
wait_single_template() {
  local d="$1" sel i
  sel="$(selector_of "$namespace" "$d")"
  for i in $(seq 1 90); do
    [[ "$(k -n "$namespace" get pods -l "$sel" -o json | jq '[.items[].metadata.labels["pod-template-hash"]] | unique | length')" -le 1 ]] && return 0
    sleep 2
  done
  fail "$d still runs pods of more than one template"
}

# The old pod: a copy of the baseline's dashboard-management pod, kept out of every ReplicaSet and
# Service (its selector labels are removed), so it serves only what the rig sends it.
save_old_pod_spec() {
  local sel pod
  sel="$(selector_of "$namespace" dashboard-management)"
  pod="$(k -n "$namespace" get pods -l "$sel" -o json | jq -r '[.items[] | select(.status.phase == "Running")][0].metadata.name // empty')"
  [[ -n "$pod" ]] || fail "no running dashboard-management pod to copy"
  k -n "$namespace" get pod "$pod" -o json | jq --arg n "$old_pod" --argjson sel "$(k -n "$namespace" get deploy dashboard-management -o json | jq '.spec.selector.matchLabels | keys')" '
    {apiVersion: "v1", kind: "Pod",
     metadata: {name: $n, namespace: .metadata.namespace,
       labels: ((.metadata.labels | with_entries(select(.key as $k | ($sel | index($k)) == null and $k != "pod-template-hash"))) + {"devicechain.io/sharelink-rig": "old-pod"})},
     spec: (.spec | del(.nodeName)
       | .volumes |= map(select(.name | startswith("kube-api-access-") | not))
       | .containers |= map(.volumeMounts |= ((. // []) | map(select(.name | startswith("kube-api-access-") | not))))
       | .restartPolicy = "Always")}' >"$state_dir/old-dm-pod.json"
  [[ "$(image_tag "$(jq -r '.spec.containers[0].image' "$state_dir/old-dm-pod.json")")" == "$baseline" ]] ||
    fail "the dashboard-management pod copied is not on $baseline: $(jq -r '.spec.containers[0].image' "$state_dir/old-dm-pod.json")"
}
# old_pod_start [image]: the old pod started afresh, on the baseline's published image or (N7) on another.
old_pod_start() {
  k -n "$namespace" delete pod "$old_pod" --ignore-not-found --wait=true >/dev/null
  jq --arg i "${1:-}" 'if $i == "" then . else .spec.containers[0].image = $i end' "$state_dir/old-dm-pod.json" |
    k -n "$namespace" create -f - >/dev/null
}
old_pod_state() {
  k -n "$namespace" get pod "$old_pod" -o json 2>/dev/null |
    jq -r '(.status.containerStatuses // [])[0] as $c | if $c == null then "ready=false restarts=0 phase=\(.status.phase) (no container yet)" else "ready=\($c.ready) restarts=\($c.restartCount) phase=\(.status.phase)" end' ||
    echo missing
}
# old_pod_settle <seconds>: wait until the old pod is Ready (or the time is up) and print its state.
old_pod_settle() {
  local deadline=$((SECONDS + $1)) s
  while ((SECONDS < deadline)); do
    s="$(old_pod_state)"
    [[ "$s" != ready=true* ]] || break
    sleep 3
  done
  old_pod_state
}

# pf_open <target> <remote port>: forward a FRESH local port (DC_SHARELINK_RIG_PF_PORT, then the next one
# for each forward) to <target>, with kubectl as the background job itself (see PORT-FORWARDS above), and
# wait until it forwards. A port that is held before the forward starts, and a forward that never
# forwards, end the rig with kubectl's own words. Run it in the main shell, so the cleanup trap sees
# pf_pid.
pf_seq=0
pf_port_now=""
pf_open() {
  pf_port_now=$((pf_port + pf_seq))
  pf_seq=$((pf_seq + 1))
  ! port_held "$pf_port_now" || fail "port $pf_port_now is held before the rig forwarded it: another process (an orphaned port-forward?) would answer in the pod's place; free it, or set DC_SHARELINK_RIG_PF_PORT"
  : >"$rig_tmp/pf.log"
  kubectl --kubeconfig "$kubeconfig" --context "$kube_context" -n "$namespace" port-forward "$1" "$pf_port_now:$2" >"$rig_tmp/pf.log" 2>&1 &
  pf_pid=$!
  for _ in $(seq 1 60); do
    if grep -q "Forwarding from 127.0.0.1:$pf_port_now" "$rig_tmp/pf.log"; then return 0; fi
    kill -0 "$pf_pid" 2>/dev/null || break
    sleep 0.25
  done
  local said
  said="$(tr '\n' ' ' <"$rig_tmp/pf.log" | cut -c1-400)"
  pf_close
  fail "the port-forward to $1 on 127.0.0.1:$pf_port_now never forwarded: ${said:-kubectl said nothing}"
}
# pf_close: end the forward pf_open started; the rig ends if its port is still held afterwards.
pf_close() {
  local pid="$pf_pid"
  [[ -n "$pid" ]] || return 0
  pf_pid=""
  pf_release "$pid" "$pf_port_now" >"$rig_tmp/pf.release" || fail "$(cat "$rig_tmp/pf.release")"
}

# old_pod_share sets OPS to "<HTTP status> <token or graphql-error>" for shareDashboard(acme) sent to the
# old pod's own GraphQL listener through a port-forward (no Service reaches it). When nothing answered,
# the status is 000 and curl's own error follows it, never a body left by an earlier call. Each call's
# forward log and curl error are kept in $state_dir/old-pod-share.log. Run it in the main shell (not in
# $(...)): a forward that fails must end the rig, with the trap able to stop it.
OPS=""
old_pod_share() {
  local body code tok
  OPS=""
  rm -f "$rig_tmp/pf.body" "$rig_tmp/pf.curl"
  pf_open "pod/$old_pod" 8080
  body="$(jq -n --arg t "$board" --arg c "$customer" \
    '{query: "mutation($t:String!,$a:[ScopeAnchorInput!]!){shareDashboard(token:$t,anchors:$a){token}}", variables: {t: $t, a: [{kind: "CUSTOMER", token: $c}]}}')"
  code="$(curl -sS -o "$rig_tmp/pf.body" -w '%{http_code}' --max-time 20 -X POST "http://127.0.0.1:$pf_port_now/graphql" \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $tenant_token" --data-binary @- <<<"$body" 2>"$rig_tmp/pf.curl")" || code=000
  pf_close
  if [[ "$code" == 000 || ! -s "$rig_tmp/pf.body" ]]; then
    tok="no-answer: $(tr '\n' ' ' <"$rig_tmp/pf.curl" | cut -c1-300)"
  else
    tok="$(jq -r '.data.shareDashboard.token // "graphql-error"' "$rig_tmp/pf.body" 2>/dev/null || echo unreadable)"
  fi
  {
    printf '=== %s old_pod_share via 127.0.0.1:%s: %s %s\n' "$(date -u +%FT%TZ)" "$pf_port_now" "$code" "$tok"
    sed 's/^/  pf | /' "$rig_tmp/pf.log"
    sed 's/^/  curl | /' "$rig_tmp/pf.curl"
    cat "$rig_tmp/pf.release"
  } >>"$state_dir/old-pod-share.log"
  OPS="$code $tok"
}

# ---------------------------------------------------------------------------
# Readings, links and the public endpoint
# ---------------------------------------------------------------------------

# publish <temp> <hum>: one MQTT event of the device, from a one-shot container on the kind network.
publish() {
  local out
  out="$(dk run --rm --network kind --label "$rig_label" "${container_user[@]}" -v "$(winpath "$state_dir"):/work:ro" "$mqtt_image" \
    mosquitto_pub -h "$node_ip" -p "$mqtt_node_port" -V mqttv311 --cafile /work/broker-ca.pem --insecure \
    -i "$instance:$tenant:$device" -u "$tenant:$device" -P "$(cat "$creds/device-secret")" -q 1 \
    -t "$instance/$tenant/devices/$device/events" \
    -m "{\"device\":\"$device\",\"eventType\":\"Measurement\",\"payload\":{\"entries\":[{\"measurements\":{\"temp\":\"$1\",\"hum\":\"$2\"}}]}}" 2>&1)" ||
    fail "the device's publish was refused: ${out//$'\n'/ }"
}
# persisted <value>: 1 when event-management holds a temp reading of exactly that value.
persisted() {
  emq 'query($c:EventSearchCriteria!){measurementEvents(criteria:$c){results{name value}}}' \
    "$(jq -n --arg d "$device" '{c:{pageNumber:1,pageSize:200,deviceToken:$d}}')" 2>/dev/null |
    jq -r --argjson v "$1" '[.measurementEvents.results[]? | select(.name == "temp" and .value == $v)] | length | if . > 0 then 1 else 0 end' || echo 0
}

# issue_link <name>: a link for acme on the published version; its credential and the header that
# presents it are written to $creds (0600), never printed.
issue_link() {
  local resp
  resp="$(dmq 'mutation($i:DashboardShareLinkInput!){createDashboardShareLink(input:$i){link{id} credential}}' \
    "$(jq -n --arg b "$board" --arg c "$customer" '{i:{dashboardToken:$b,customerToken:$c,version:1,expiresInSeconds:3600}}')")" ||
    fail "createDashboardShareLink ($1)"
  jq -r '.createDashboardShareLink.credential' <<<"$resp" >"$creds/$1"
  jq -r '.createDashboardShareLink.link.id' <<<"$resp" >"$creds/$1.id"
  printf 'Authorization: Bearer %s\n' "$(cat "$creds/$1")" >"$creds/$1.hdr"
  [[ "$(cat "$creds/$1")" =~ ^dcsl1_ ]] || fail "createDashboardShareLink ($1) returned no credential"
}
revoke_link() {
  dmq 'mutation($id:ID!){revokeDashboardShareLink(id:$id){revokedAt}}' "$(jq -n --arg id "$(cat "$creds/$1.id")" '{id:$id}')" >/dev/null ||
    fail "revokeDashboardShareLink ($1)"
}

# Send the same issuance request directly to each version. Run in the main shell so the rig
# can close the port-forward on failure and keep the credentials out of its evidence.
check_chart_link() {
  local workload="$1" expected="$2" body="$3" response failed=0
  pf_open "$workload" 8080
  response="$(curl -fsS --max-time 20 -X POST "http://127.0.0.1:$pf_port_now/graphql" \
    -H 'Content-Type: application/json' -H "Authorization: Bearer $tenant_token" --data-binary @- <<<"$body")" || failed=1
  pf_close
  ((failed == 0)) || fail "$workload did not answer the sum chart link request"
  green "$workload public link" j_chart_link "$expected" "$response"
}

# The bodies the public endpoint is sent. Series ids are the link's own (each link has its manifest).
body_for() { # <op> [series ids json]
  case "$1" in
  dashboard) printf '{"id":"sharedDashboard"}' ;;
  latest) jq -cn --argjson s "$2" '{id: "sharedLatest", variables: {seriesIds: $s}}' ;;
  history) jq -cn --argjson s "$2" '{id: "sharedHistory", variables: {seriesIds: $s, preset: "HOUR"}}' ;;
  bad) printf '{"query":"{ __typename }"}' ;;
  esac
}

ev=""
ts_from() { date -u -d "@$1" +%Y-%m-%dT%H:%M:%S; }
# pub <name> <method> <link name|-> <body|-> [path]: one request to the public endpoint (or another path)
# through the ingress. Writes $ev/<name>.h (headers) and .b (body), records its window
# "<start>|<end>" (two seconds either side) in $ev/<name>.win, and prints the status.
pub() {
  local name="$1" method="$2" link="$3" body="$4" path="${5:-$public_path}" t0 t1 code args=()
  [[ "$link" == - ]] || args+=(-H "@$(winpath "$creds/$link.hdr")")
  [[ "$body" == - ]] || { printf '%s' "$body" >"$ev/$name.req"; args+=(-H 'Content-Type: application/json' --data-binary "@$(winpath "$ev/$name.req")"); }
  t0="$(date -u +%s)"
  code="$(curl_api -s -o "$ev/$name.b" -D "$ev/$name.h" -w '%{http_code}' --max-time 30 -X "$method" "${args[@]}" "$api$path")" || code=000
  t1="$(date -u +%s)"
  printf '%s.000000000Z|%s.999999999Z\n' "$(ts_from $((t0 - 2)))" "$(ts_from $((t1 + 2)))" >"$ev/$name.win"
  printf '%s' "$code"
}
series_of() { jq -c '[.data.sharedDashboard.series[].id]' "$ev/$1.b"; }

# spend <name> <link> <series json>: history reads until the link's budget answers 429 (at most 40), the
# last one's evidence kept under <name>. Starts early in a minute so the window cannot roll over.
spend() {
  local i code
  while (($(date -u +%-S) > 25)); do sleep 1; done
  for i in $(seq 1 40); do
    code="$(pub "$1" POST "$2" "$(body_for history "$3")")"
    [[ "$code" == 200 ]] || break
  done
  printf '%s' "$code"
}

# flood <name>: bodies the endpoint refuses (400), sent from one source in ONE curl process (so the
# requests come faster than the source's 5 a second refill), until one is answered 429; that one's
# evidence is kept under <name>. Prints its status, or the last status seen.
flood() {
  local i cfg="$ev/$1.flood" n="${DC_SHARELINK_RIG_FLOOD:-250}" hit
  : >"$cfg"
  for i in $(seq -w 1 "$n"); do
    {
      printf 'url = "%s%s"\nrequest = "POST"\nheader = "Content-Type: application/json"\ndata = "{}"\n' "$api" "$public_path"
      printf 'resolve = "%s:%s:127.0.0.1"\ncacert = "%s"\n' "$host" "$https_port" "$(winpath "$ingress_ca")"
      printf 'dump-header = "%s"\noutput = "%s"\nwrite-out = "%%{http_code}\\n"\n' "$(winpath "$ev/$1.fh-$i")" "$(winpath "$ev/$1.fb-$i")"
      [[ ${#curl_revoke[@]} == 0 ]] || printf 'ssl-no-revoke\n'
      printf 'next\n'
    } >>"$cfg"
  done
  local t0 t1
  t0="$(date -u +%s)"
  curl -s -K "$(winpath "$cfg")" >"$ev/$1.codes" || true
  t1="$(date -u +%s)"
  hit="$(grep -n -m1 '^429$' "$ev/$1.codes" | cut -d: -f1)"
  if [[ -z "$hit" ]]; then tail -1 "$ev/$1.codes"; return 0; fi
  i="$(printf "%0${#n}d" "$hit")"
  cp "$ev/$1.fh-$i" "$ev/$1.h"
  cp "$ev/$1.fb-$i" "$ev/$1.b"
  printf '%s.000000000Z|%s.999999999Z\n' "$(ts_from $((t0 - 2)))" "$(ts_from $((t1 + 2)))" >"$ev/$1.win"
  printf '429'
}

# ---------------------------------------------------------------------------
# Images for the planted defects, built in the work directory
# ---------------------------------------------------------------------------

# source_tree [tag]: the source of that release, or of the release under test, extracted fresh under
# $state_dir/src (the published tag, or HEAD with this tree's uncommitted backend changes: the images under test were built
# from the working tree). Every directory go.work names comes with it, so the workspace resolves.
source_tree() {
  local tag="${1:-$release}" src="$state_dir/src" dirs ref
  ref="${tag:-HEAD}"
  rm -rf "$src"
  mkdir -p "$src"
  if [[ -n "$tag" ]]; then
    git -C "$repo_root" rev-parse -q --verify "refs/tags/$tag" >/dev/null ||
      git -C "$repo_root" fetch -q origin "refs/tags/$tag:refs/tags/$tag" || fail "cannot fetch tag $tag to build its planted images"
  fi
  mapfile -t dirs < <(git -C "$repo_root" show "$ref:go.work" | awk '/^use[[:space:]]*\(/ { u = 1; next } u && /^\)/ { u = 0 } u { print } /^use[[:space:]]+[^(]/ { print $2 }' |
    sed -E 's#^[[:space:]]*\./##; s#/.*##; s#[[:space:]]*$##' | sort -u)
  ((${#dirs[@]} > 0)) || fail "go.work at $ref names no module"
  git -C "$repo_root" archive "$ref" -- "${dirs[@]}" go.work go.work.sum .ko.yaml | tar -x -C "$src"
  if [[ -z "$tag" ]] && ! git -C "$repo_root" diff --quiet HEAD -- backend; then
    git -C "$repo_root" diff HEAD -- backend | (cd "$src" && git apply) || fail "could not carry the working tree's changes into the planted source"
  fi
  printf '%s' "$src"
}

# build_planted_dm <N> [tag]: that release's dashboard-management (default: the one under test) with defect
# N planted, pushed to the local registry; prints the image.
build_planted_dm() {
  local n="$1" of="${2:-$target_id}" src mod tag
  src="$(source_tree "${2:-}")"
  mod="$src/backend/services/dashboard-management"
  "plant_${n,,}" "$mod" || fail "$n could not be planted into $of's dashboard-management (the source moved)"
  tag="sl-${n,,}-$(date -u +%Y%m%dT%H%M%SZ)"
  ensure_registry
  say "building dashboard-management of $of with $n planted, as $registry/sharelink-rig-dm:$tag" >&2
  (cd "$mod" && go build ./... && KO_DOCKER_REPO="$registry/sharelink-rig-dm" \
    "$repo_root/hack/ko-build.sh" --bare --tags "$tag" --platform linux/amd64 ./ >/dev/null) >&2 || fail "the planted dashboard-management ($n) did not build"
  rm -rf "${src:?}"
  printf '%s' "$registry/sharelink-rig-dm:$tag"
}

# build_n3_frontend: the frontend image under test with nginx's STOCK config put back over
# frontend/deploy/nginx.conf, which is the only thing it changes. Prints the image.
build_n3_frontend() {
  local cur base ctx tag img
  cur="$(image_of frontend)"
  base="$(nginx_base_from "$(git -C "$repo_root" show "${release:-HEAD}:frontend/Dockerfile")")"
  [[ -n "$base" ]] || fail "cannot read the nginx base image from frontend/Dockerfile"
  ctx="$rig_tmp/n3"
  mkdir -p "$ctx"
  printf 'FROM %s AS stock\nFROM %s\nCOPY --from=stock /etc/nginx/conf.d/default.conf /etc/nginx/conf.d/default.conf\n' "$base" "$cur" >"$ctx/Dockerfile"
  tag="sl-n3-$(date -u +%Y%m%dT%H%M%SZ)"
  img="$registry/sharelink-rig-frontend:$tag"
  ensure_registry
  say "building the frontend of $target_id with nginx's stock config (N3), as $img" >&2
  dk build -q -t "$img" "$(winpath "$ctx")" >&2 || fail "the N3 frontend did not build"
  dk push -q "$img" >&2 || fail "could not push $img"
  printf '%s' "$img"
}

# ---------------------------------------------------------------------------
# Traefik's access log
# ---------------------------------------------------------------------------

# traefik_accesslog json|keep|restore: on, as JSON with Traefik's default field rules (headers dropped);
# the same with request headers KEPT (N1); or the controller's arguments as they were. JSON because the
# common log format writes no header at all, so N1 could not be seen in it.
traefik_accesslog() {
  local args
  if [[ ! -s "$state_dir/traefik-args.json" ]]; then
    k -n "$traefik_ns" get deploy "$traefik_deploy" -o json | jq -c '.spec.template.spec.containers[0].args // []' >"$state_dir/traefik-args.json"
  fi
  case "$1" in
  restore) args="$(cat "$state_dir/traefik-args.json")" ;;
  json | keep)
    args="$(jq -c --arg m "$1" '[.[] | select(test("^--accesslog(=|\\.format=|\\.fields\\.headers\\.)") | not)]
      + ["--accesslog=true", "--accesslog.format=json"] + (if $m == "keep" then ["--accesslog.fields.headers.defaultmode=keep"] else [] end)' \
      "$state_dir/traefik-args.json")"
    ;;
  esac
  k -n "$traefik_ns" patch deploy "$traefik_deploy" --type json \
    -p "$(jq -cn --argjson a "$args" '[{op: "replace", path: "/spec/template/spec/containers/0/args", value: $a}]')" >/dev/null
  if [[ "$1" == restore ]]; then traefik_restore=0; else traefik_restore=1; fi
  k -n "$traefik_ns" rollout status "deploy/$traefik_deploy" --timeout=300s >/dev/null || fail "Traefik did not roll out with its access log $1"
  wait_front_door
}
wait_front_door() {
  local i
  for i in $(seq 1 60); do
    [[ "$(curl_api -s -o /dev/null -w '%{http_code}' --max-time 5 "$api/dash/share.html" || true)" == 200 ]] && return 0
    sleep 2
  done
  fail "the ingress does not serve /dash/share.html"
}

# ---------------------------------------------------------------------------
# The capture: every log of the window, as "<source>\t<time>\t<line>"
# ---------------------------------------------------------------------------

capture_src() { # <source> <out> <since RFC 3339> <kubectl logs selector args...>
  local src="$1" out="$2" since="$3"
  shift 3
  k logs "$@" --all-containers --timestamps --tail=-1 --since-time="$since" --max-log-requests=30 >"$rig_tmp/cap.raw" ||
    fail "the logs of $src could not be read; an unread source would make the search prove nothing"
  awk -v s="$src" '{ i = index($0, " "); if (i == 0) next; print s "\t" substr($0, 1, i - 1) "\t" substr($0, i + 1) }' "$rig_tmp/cap.raw" | norm_ts >>"$out"
}
capture_logs() { # <since epoch> <out>
  local since a
  since="$(ts_from "$1")Z"
  : >"$2"
  capture_src ingress "$2" "$since" -n "$traefik_ns" -l "$(selector_of "$traefik_ns" "$traefik_deploy")"
  capture_src frontend "$2" "$since" -n "$namespace" -l "$(selector_of "$namespace" frontend)"
  for a in dashboard-management user-management device-management event-management; do
    capture_src "$a" "$2" "$since" -n "$namespace" -l "$(selector_of "$namespace" "$a")"
  done
  capture_dm_pods "$2"
}
# capture_dm_pods <out>: the WHOLE log of every dashboard-management pod, from its start, as source
# "dm-pod@<pod IP>", so the coverage judge can tie the ingress line's ServiceAddr to a log read end to end.
capture_dm_pods() {
  local pods name ip
  pods="$(k -n "$namespace" get pods -l "$(selector_of "$namespace" dashboard-management)" \
    -o jsonpath='{range .items[*]}{.metadata.name}{" "}{.status.podIP}{"\n"}{end}')" ||
    fail "the dashboard-management pods could not be listed"
  [[ -n "$pods" ]] || fail "no dashboard-management pod to read"
  while read -r name ip; do
    [[ -n "$name" && -n "$ip" ]] || continue
    k -n "$namespace" logs "$name" -c dashboard-management --timestamps --tail=-1 >"$rig_tmp/cap.raw" ||
      fail "the whole log of $name could not be read"
    awk -v s="dm-pod@$ip" '{ i = index($0, " "); if (i == 0) next; print s "\t" substr($0, 1, i - 1) "\t" substr($0, i + 1) }' "$rig_tmp/cap.raw" | norm_ts >>"$1"
  done <<<"$pods"
}

# run_browser <link> <calibration path> <out dir>: the shipped viewer, opened at /dash/share.html#<cred>
# through the ingress by headless Chromium on the kind network. The credential reaches the container in
# a file, never on a command line. Writes console.log ("<time>\t<line>") and result.json.
run_browser() {
  local link="$1" calib="$2" out="$3"
  mkdir -p "$out"
  printf 'https://%s/dash/share.html#%s\n' "$host" "$(cat "$creds/$link")" >"$out/url"
  printf 'https://%s%s\n' "$host" "$calib" >"$out/calib"
  chmod 0644 "$out/url" "$out/calib"
  cat >"$out/browse.mjs" <<'EOF'
// Written by hack/sharelink-rig.sh. Opens the share viewer, records the console, and says whether the
// board rendered. Only the rig's OWN error text has the credential masked: the page's console output
// is recorded as it was, because that is what is being searched.
import { chromium } from 'playwright';
import { readFileSync, writeFileSync } from 'node:fs';
const url = readFileSync('/out/url', 'utf8').trim();
const calib = readFileSync('/out/calib', 'utf8').trim();
const secret = url.slice(url.indexOf('#') + 1);
const lines = [];
const stamp = () => new Date().toISOString();
let rendered = false;
const statuses = [];
const browser = await chromium.launch({ args: [`--host-resolver-rules=MAP ${process.env.SL_HOST} ${process.env.SL_NODE}`] });
try {
  const page = await (await browser.newContext({ ignoreHTTPSErrors: true })).newPage();
  page.on('console', (m) => lines.push(`${stamp()}\tconsole.${m.type()} ${m.text()}`));
  page.on('pageerror', (e) => lines.push(`${stamp()}\tpageerror ${e.message}`));
  page.on('requestfailed', (r) => lines.push(`${stamp()}\trequestfailed ${r.method()} ${r.url()} ${r.failure()?.errorText ?? ''}`));
  page.on('response', (r) => { if (r.url().endsWith('/public/graphql')) statuses.push(r.status()); });
  await page.goto(calib);
  await page.goto(url);
  await page.getByRole('heading', { name: process.env.SL_TITLE }).waitFor({ timeout: 45000 });
  rendered = true;
  await page.waitForTimeout(3000);
} catch (e) {
  lines.push(`${stamp()}\trig-error ${String(e && e.message).split(secret).join('<credential>')}`);
} finally {
  await browser.close();
}
writeFileSync('/out/console.log', lines.join('\n') + (lines.length ? '\n' : ''));
writeFileSync('/out/result.json', JSON.stringify({ rendered, statuses }));
EOF
  dk run --rm --network kind --label "$rig_label" "${container_user[@]}" -e HOME=/tmp -e PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1 \
    -e SL_HOST="$host" -e SL_NODE="$node_ip" -e SL_TITLE="$board_title" -v "$(winpath "$out"):/out" "$browser_image" \
    sh -c "cd /tmp && npm install --silent --no-audit --no-fund playwright@$playwright_version >/dev/null 2>&1 && cp /out/browse.mjs . && node browse.mjs" ||
    fail "the headless browser did not run (image $browser_image, playwright $playwright_version)"
  rm -f "$out/url"
}

# ---------------------------------------------------------------------------
# Stages
# ---------------------------------------------------------------------------

stage_begin() {
  local c k
  say "STAGE $1: $2"
  rm -f "${marks:?}/stage-$1"
  for c in ${STAGE_CONTROLS[$1]}; do
    for k in ${CONTROL_EXPECT[$c]}; do rm -f "${marks:?}/control-$c-$k"; done
  done
  ev="$state_dir/ev/$1"
  rm -rf "$ev"
  mkdir -p "$ev"
  refresh_token
}

sharing_enabled() {
  k -n "$namespace" get deploy dashboard-management -o json |
    jq -r --arg t "$tenant" '[.spec.template.spec.containers[0].env[]? | select(.name == "DC_DASHBOARD_SHARE_LINK_TENANTS") | .value | split(",") | index($t)] | map(select(. != null)) | length'
}
need_sharing() { [[ "$(sharing_enabled)" == 1 ]] || fail "$1 needs share links enabled for $tenant: run S-ROLL first (it enables them), or a fresh 'up' + 'run'"; }

# The instance configuration Secret (N5 plants the opt-in into it, and puts it back).
instance_secret_name() { k -n "$namespace" get secret -o json | jq -r '[.items[] | select(.data["instance"] != null or .data["instance-runtime"] != null) | .metadata.name][0] // empty'; }
restore_instance_secret() {
  k -n "$namespace" replace -f "$(winpath "$state_dir/instance-secret.json")" >/dev/null && secret_restore=0
}

# resave <label>: a link is issued and opens (200), the OLD pod re-saves the same audience, and HZ is the
# link's status afterwards. Run in the main shell: a premise that fails must end the rig, never read as a
# red judge.
HZ=""
resave() {
  local l="$1" code
  issue_link "resave-$l"
  code="$(pub "hz-$l-before" POST "resave-$l" "$(body_for dashboard)")"
  need_http "$l: the link opens before the re-save" "$code" 200
  refresh_token
  old_pod_share
  need_eq "$l: the old pod re-saves the audience" "$OPS" "200 $board"
  HZ="$(pub "hz-$l-after" POST "resave-$l" "$(body_for dashboard)")"
}

s_roll() {
  stage_begin S-ROLL "a live $baseline -> $target_id rollout carrying an existing public link"
  local tag sel rc out samples=0 notready=0 overlap=0 during="" upid s code overlap_code="" rolling=1 accept_pause=()
  tag="$(image_of dashboard-management)"
  [[ "$(image_tag "$tag")" == "$baseline" ]] || fail "S-ROLL needs the instance on $baseline, and its dashboard-management runs $tag: run 'down' then 'up' (S-ROLL's first half is the upgrade itself)"
  [[ -s "$state_dir/seeded" ]] || fail "the seed is missing: run 'up'"
  ensure_target

  if [[ "$baseline" == v1.18.* ]]; then
    out="$(k -n "$namespace" get ingress -o json | jq '.items | length')" || fail "could not list baseline Ingress objects"
    green "the baseline is on the Gateway path" j_count_eq "legacy Ingress objects" "$out" 0
    k -n "$namespace" wait --for=condition=Programmed gateway --all --timeout=120s >/dev/null ||
      fail "the baseline Gateway is not Programmed"
  fi
  green "sharing starts disabled for the test tenant" j_count_eq "tenant allowlist matches" "$(sharing_enabled)" 0
  ensure_base_dcctl
  say "enable sharing for $tenant on $baseline, then issue a link on that release"
  printf 'functionalAreas:\n  dashboard-management:\n    shareLinks:\n      tenants: [%s]\n' "$tenant" >"$state_dir/sharing.yaml"
  if [[ "$baseline" == v1.18.* ]]; then
    printf '  user-management:\n    unscopedClientCredentials: enforce\n' >>"$state_dir/sharing.yaml"
  fi
  baseline_local_dcctl "$base_dcctl" "$baseline" upgrade "$instance" --yes --values "$(winpath "$repo_root/hack/lib/rig-small-node-values.yaml")" --values "$(winpath "$state_dir/sharing.yaml")" 2>&1 | redact
  if [[ "$baseline" == v1.18.* ]]; then
    k -n "$namespace" rollout status deployment/user-management --timeout=240s
    k -n "$namespace" get pods -l devicechain.io/functional-area=user-management -o json |
      pods_enforce_oauth ||
      fail "v1.18 user-management replicas have not all rolled to OAuth scope enforcement"
  fi
  wait_single_template dashboard-management
  refresh_token
  green "the issuing release is still running" j_same "dashboard-management tag" "$(image_tag "$(image_of dashboard-management)")" "$baseline"
  issue_link carried
  code="$(pub carried-before-upgrade POST carried "$(body_for dashboard)")"
  green "the baseline link opens before upgrade" j_http "before-upgrade" "$code" 200
  green "the baseline link serves the board" j_same "before-upgrade title" "$(jq -r '.data.sharedDashboard.payload.title // empty' "$ev/carried-before-upgrade.b")" "$board_title"

  say "the old pod: a copy of the $baseline dashboard-management pod, outside every ReplicaSet and Service"
  save_old_pod_spec
  old_pod_start
  green "old pod before the upgrade" j_pod_ready "old pod ($baseline)" "$(old_pod_settle 240)"
  old_pod_share
  green "old pod saves the audience before the upgrade" j_same "shareDashboard($customer) through the old pod" "$OPS" "200 $board"

  # From v1.18 dcctl stops the instance, asks first and refuses a pod it does not know, so the old pod goes
  # before the upgrade and there is no overlap to read through.
  if [[ "$baseline" == v1.18.* ]]; then
    rolling=0 accept_pause=(--accept-major-pause)
    k -n "$namespace" delete pod "$old_pod" --wait --timeout=180s >/dev/null || fail "could not remove the old pod before the upgrade"
  fi
  say "dcctl install + dcctl upgrade to $target_id, keeping the allowlist"
  sel="$(selector_of "$namespace" dashboard-management)"
  (
    # A baseline CRD that stores v1beta1 makes this install a storage flip, which needs a
    # verified control-plane snapshot receipt first (hack/lib/instance-storage-receipt.sh).
    ensure_instance_storage_receipt "$repo_root" "$state_dir/instance-storage" &&
    "$target_dcctl" install local --yes --cluster "$cluster" --no-monitoring --registry "$target_registry" --version "$target_tag" &&
      "$target_dcctl" upgrade local "$instance" --yes ${accept_pause[@]+"${accept_pause[@]}"} --registry "$target_registry" --version "$target_tag"
  ) >"$state_dir/upgrade.log" 2>&1 &
  upid=$!
  overlap_sample() {
    s="$(old_pod_state)"
    samples=$((samples + 1))
    [[ "$s" == "ready=true restarts=0"* ]] || notready=$((notready + 1))
    if ((overlap == 0)) && [[ -n "$(k -n "$namespace" get pods -l "$sel" -o json 2>/dev/null | jq -r --arg t ":$target_tag" \
      '.items[] | select(.spec.containers[0].image | sub("@.*$"; "") | endswith($t)) | select(any(.status.conditions[]?; .type == "Ready" and .status == "True")) | .metadata.name')" ]]; then
      overlap=1
      refresh_token
      old_pod_share
      during="$OPS"
      overlap_code="$(pub carried-during-overlap POST carried "$(body_for dashboard)")"
      note "a $target_id dashboard-management pod is Ready (it ran the migration); the old pod answered shareDashboard with: $during"
    fi
  }
  if ((rolling)); then watch_upgrade "$upid" 3 overlap_sample; fi
  rc=0
  wait "$upid" || rc=$?
  redact <"$state_dir/upgrade.log" | tail -25 | sed 's/^/    | /'
  green "the upgrade" j_rc "dcctl install + upgrade to $target_id" "$rc" 0
  green "the release under test is running" j_same "dashboard-management tag" "$(image_tag "$(image_of dashboard-management)")" "$target_tag"
  note "dashboard-management: $(image_of dashboard-management)"
  note "frontend: $(image_of frontend)"
  if ((rolling)); then
    green "the overlap happened" j_same "a $target_id pod Ready while the old pod served" "overlap=$overlap" "overlap=1"
    green "the old pod was watched" j_count_ge "old-pod readiness samples during the rollout" "$samples" 3
    green "the old pod stayed Ready" j_count_eq "old-pod samples not Ready during the rollout" "$notready" 0
    green "the old pod saved an existing audience during the overlap" j_same "shareDashboard($customer) through the old pod" "$during" "200 $board"
    green "the baseline link opens during overlap" j_http "during-overlap" "$overlap_code" 200
    green "the baseline link still serves the board" j_same "during-overlap title" "$(jq -r '.data.sharedDashboard.payload.title // empty' "$ev/carried-during-overlap.b")" "$board_title"
    green "the old pod is still Ready" j_pod_ready "old pod after the rollout" "$(old_pod_state)"
  fi

  wait_single_template dashboard-management
  discover
  green "the allowlist carried forward" j_count_eq "tenant allowlist matches" "$(sharing_enabled)" 1
  code="$(pub carried-after-upgrade POST carried "$(body_for dashboard)")"
  green "the baseline link opens after upgrade" j_http "after-upgrade" "$code" 200
  green "the upgraded service returns the same board" j_same "after-upgrade title" "$(jq -r '.data.sharedDashboard.payload.title // empty' "$ev/carried-after-upgrade.b")" "$board_title"

  say "the old pod restarted under the $target_id instance document"
  refresh_token
  old_pod_start
  green "old pod restarted under $target_id's document" j_pod_ready "old pod (restarted)" "$(old_pod_settle 240)"
  old_pod_share
  green "the restarted old pod saves the audience" j_same "shareDashboard($customer) through the old pod" "$OPS" "200 $board"
  code="$(pub carried-after-resave POST carried "$(body_for dashboard)")"
  green "the baseline link survives the unchanged audience save" j_http "after-resave" "$code" 200
  green "the link still serves the same board after the save" j_same "after-resave title" "$(jq -r '.data.sharedDashboard.payload.title // empty' "$ev/carried-after-resave.b")" "$board_title"
  if [[ "$baseline" == v1.18.* ]]; then
    local sum_board="${board}-sum" sum_definition sum_request
    sum_definition="$(board_definition | jq -c '(.widgets[] | select(.id == "w-chart").options.bucketStatistic) = "sum"')"
    publish_shared_board "$sum_board" "$sum_definition"
    sum_request="$(jq -n --arg b "$sum_board" --arg c "$customer" \
      '{query: "mutation($i:DashboardShareLinkInput!){createDashboardShareLink(input:$i){link{id} credential}}",
        variables: {i:{dashboardToken:$b,customerToken:$c,version:1,expiresInSeconds:3600}}}')"
    check_chart_link "pod/$old_pod" issued "$sum_request"
    check_chart_link deployment/dashboard-management refused "$sum_request"
  fi
  revoke_link carried
  code="$(pub carried-revoked POST carried "$(body_for dashboard)")"
  green "revoking the baseline link closes it" j_http "after revocation" "$code" 404
  green "the public API refused the revoked credential" j_same "public error" "$(jq -r '.errors[0].message // empty' "$ev/carried-revoked.b")" "this link is not available"

  say "N5: the opt-in planted in the SHARED instance document, a key $baseline does not know"
  local secret planted
  secret="$(instance_secret_name)"
  [[ -n "$secret" ]] || fail "no Secret in $namespace holds the instance document"
  k -n "$namespace" get secret "$secret" -o json | jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.managedFields)' >"$state_dir/instance-secret.json"
  planted="$(jq --arg t "$tenant" '.data |= with_entries(if (.key == "instance" or .key == "instance-runtime")
      then .value |= (@base64d | fromjson | .dashboardShareLinks = {tenants: [$t]} | tojson | @base64) else . end)' "$state_dir/instance-secret.json")"
  need_eq "N5: the planted document holds the key" "$(jq -r '[.data | to_entries[] | select(.key == "instance" or .key == "instance-runtime") | .value | @base64d | fromjson | has("dashboardShareLinks")] | length > 0 and all' <<<"$planted")" true
  secret_restore=1
  k -n "$namespace" replace -f - <<<"$planted" >/dev/null || fail "N5: could not plant the instance document"
  # A mounted Secret reaches the pod's files within the kubelet's sync period; a new pod reads it at start.
  sleep 5
  old_pod_start
  local n5_state n5_logs
  n5_state="$(old_pod_settle 90)"
  expect_red N5 ready "the old pod restarted with the opt-in in the shared document" j_pod_ready "old pod (N5)" "$n5_state"
  # The red above is only N5's if the pod EXISTS, really STARTED and EXITED, and said why: a pod that is
  # missing, still pulling its image or unready for any other reason turns j_pod_ready red too.
  need_n5_crash "$n5_state"
  n5_logs="$( { k -n "$namespace" logs "$old_pod" --previous --tail=50 2>/dev/null || true; k -n "$namespace" logs "$old_pod" --tail=50 2>/dev/null || true; } )"
  note "old pod's last words: $(tail -n 3 <<<"$n5_logs" | tr '\n' ' ' | cut -c1-300)"
  need_n5_refusal "$n5_logs"
  restore_instance_secret || fail "N5: could not put the instance document back"
  k -n "$namespace" delete pod "$old_pod" --ignore-not-found --wait=false >/dev/null

  out="$(k -n "$namespace" get secret "$(instance_secret_name)" -o json | jq -r '[.data | to_entries[] | select(.key == "instance" or .key == "instance-runtime") | .value | @base64d | fromjson | (.infrastructure.http.trustedProxies // []) | length] | min')"
  green "the ingress is a trusted proxy" j_count_ge "infrastructure.http.trustedProxies entries" "$out" 1

  say "readings from the device, then a link reads them through the ingress"
  discover
  refresh_token
  local edge wait_s t1 t2 h1 h2
  edge="$(cat "$state_dir/edge-at")"
  wait_s=$((edge + skew_seconds + 30 - $(date -u +%s)))
  if ((wait_s > 0)); then note "waiting ${wait_s}s: a link reads $device only from its ownership edge + ${skew_seconds}s"; sleep "$wait_s"; fi
  t1=$((2000 + RANDOM % 1000)) h1=$((40 + RANDOM % 20))
  publish "$t1" "$h1"
  sleep 2
  t2=$((t1 + 1)) h2=$((h1 + 1))
  publish "$t2" "$h2"
  local i
  for i in $(seq 1 30); do [[ "$(persisted "$t2")" == 1 ]] && break; sleep 2; done
  green "the device's reading was stored" j_same "temp=$t2 stored by event-management" "$(persisted "$t2")" 1
  issue_link roll
  green "board" j_http "sharedDashboard" "$(pub board POST roll "$(body_for dashboard)")" 200
  green "the board is the dashboard" j_same "payload title" "$(jq -r '.data.sharedDashboard.payload.title' "$ev/board.b")" "$board_title"
  green "every series readable" j_same "series available" "$(jq -r '[.data.sharedDashboard.series[] | select(.available)] | length' "$ev/board.b")/2" "2/2"
  green "latest" j_http "sharedLatest" "$(pub latest POST roll "$(body_for latest "$(series_of board)")")" 200
  green "latest values are the device's" j_same "latest temp,hum" \
    "$(jq -r '[.data.sharedLatest[].sample.value] | sort | map(tostring) | join(",")' "$ev/latest.b")" "$(printf '%s\n%s\n' "$h2" "$t2" | sort -n | paste -sd,)"
  green "history" j_http "sharedHistory(HOUR)" "$(pub history POST roll "$(body_for history "$(series_of board)")")" 200
  green "history holds buckets for both series" j_count_eq "series with at least one bucket" \
    "$(jq '[.data.sharedHistory[] | select((.buckets | length) >= 1)] | length' "$ev/history.b")" 2

  say "the $baseline pod re-saves an unchanged audience while sharing is on"
  old_pod_start
  green "old pod with sharing on" j_pod_ready "old pod (sharing on)" "$(old_pod_settle 240)"
  resave clean
  green "the link outlives the old pod's re-save" j_http "the link after the old pod re-saved the audience" "$HZ" 200
  green "and still serves the board" j_same "payload title" "$(jq -r '.data.sharedDashboard.payload.title // empty' "$ev/hz-clean-after.b" 2>/dev/null)" "$board_title"

  say "N7: the old pod replaces the audience instead of keeping it (what v1.13 did)"
  local planted_img
  planted_img="$(build_planted_dm N7 "$baseline")"
  old_pod_start "$planted_img"
  green "old pod with N7 planted" j_pod_ready "old pod (N7)" "$(old_pod_settle 240)"
  resave n7
  expect_red N7 ended "the link after an old pod replaced the audience" j_http "the link after the old pod re-saved the audience" "$HZ" 200
  need_n7_ended "$HZ"
  green "A MOVED SHARE INSTANT ENDS THE LINK" j_http "the link after its share instant moved" "$HZ" 404

  say "N6: OpenShareLink without its ShareSince comparison, under the same N7 re-save"
  planted_img="$(build_planted_dm N6)"
  dm_restore_to="$(image_of dashboard-management)"
  set_image dashboard-management "$planted_img"
  refresh_token
  resave n6
  expect_red N6 survives "the link after its share instant moved, ShareSince unchecked" j_http "the link after its share instant moved" "$HZ" 404
  need_n6_survived "$HZ" "$(jq -r '.data.sharedDashboard.payload.title // empty' "$ev/hz-n6-after.b" 2>/dev/null)" "$board_title"
  set_image dashboard-management "$dm_restore_to"
  dm_restore_to=""
  k -n "$namespace" delete pod "$old_pod" --ignore-not-found --wait=false >/dev/null
  dmq 'mutation($t:String!){revokeDashboardShareLinks(token:$t)}' "$(jq -n --arg t "$board" '{t:$t}')" >/dev/null || true
  mark stage-S-ROLL
  pass "S-ROLL"
}

# slog_walk <mode>: one S-LOG walk. Sets SLOG_CAP (the capture), SLOG_REQS (the correlated requests)
# and SLOG_NEEDLES (both credentials' forms).
SLOG_CAP="" SLOG_REQS="" SLOG_NEEDLES=""
slog_walk() {
  local mode="$1" since id calib bcalib client bclient series code bwin out="$ev/browser-$1"
  refresh_token
  issue_link "log-$mode"
  issue_link "log-$mode-twin"
  revoke_link "log-$mode-twin"
  local na nb
  na="$(needles_for A "$(cat "$creds/log-$mode")")" || fail "the credential of log-$mode is not well formed"
  nb="$(needles_for B "$(cat "$creds/log-$mode-twin")")" || fail "the credential of log-$mode-twin is not well formed"
  SLOG_NEEDLES="$na"$'\n'"$nb"
  since=$(($(date -u +%s) - 3))
  id="$(openssl rand -hex 6)"
  calib="/dash/sl-calib-$mode-$id"
  bcalib="/dash/sl-calib-browser-$mode-$id"
  need_http "calibration request" "$(pub "calib-$mode" GET - - "$calib")" 200

  local bt0 bt1
  bt0="$(date -u +%s)"
  run_browser "log-$mode" "$bcalib" "$out"
  bt1="$(date -u +%s)"
  green "the viewer rendered the board ($mode)" j_same "browser rendered" "$(jq -r '.rendered' "$out/result.json")" true
  green "the viewer read through the endpoint ($mode)" j_text_has "browser public reads" "$(jq -r '.statuses | map(tostring) | join(",")' "$out/result.json")" 200
  bwin="$(ts_from $((bt0 - 2))).000000000Z|$(ts_from $((bt1 + 2))).999999999Z"

  sleep 3
  green "200 ($mode)" j_http "sharedDashboard" "$(pub "r200-$mode" POST "log-$mode" "$(body_for dashboard)")" 200
  series="$(series_of "r200-$mode")"
  sleep 3
  green "404 ($mode)" j_http "sharedDashboard with the revoked twin" "$(pub "r404-$mode" POST "log-$mode-twin" "$(body_for dashboard)")" 404
  sleep 3
  green "400 ($mode)" j_http "a document the endpoint does not serve" "$(pub "r400-$mode" POST "log-$mode" "$(body_for bad)")" 400
  sleep 3
  code="$(spend "r429-$mode" "log-$mode" "$series")"
  green "429 ($mode)" j_http "the link's budget spent" "$code" 429
  sleep 5

  capture_logs "$since" "$ev/capture-$mode"
  awk -F'\t' '{ print "browser\t" $1 "\t" substr($0, length($1) + 2) }' "$out/console.log" | norm_ts >>"$ev/capture-$mode"
  SLOG_CAP="$(cat "$ev/capture-$mode")"
  client="$(learn_client "$SLOG_CAP" "$calib")"
  bclient="$(learn_client "$SLOG_CAP" "$bcalib")"
  [[ -n "$client" && -n "$bclient" ]] || fail "the ingress logged no calibration request (client '$client', browser '$bclient'): its access log is not what this rig reads"
  note "source addresses as the ingress logged them: rig $client, browser $bclient"
  SLOG_REQS="browser|$bwin|200|POST|/public/graphql|$bclient"
  for code in 200 404 400 429; do
    SLOG_REQS+=$'\n'"r$code|$(cat "$ev/r$code-$mode.win")|$code|POST|/public/graphql|$client"
  done
  revoke_link "log-$mode"
}

s_log() {
  stage_begin S-LOG "the credential never appears in a log"
  need_sharing S-LOG
  discover
  say "Traefik's access log on, JSON, its default field rules (request headers dropped)"
  traefik_accesslog json
  slog_walk clean
  green "every request has its ingress line and the answering pod's whole log" j_log_coverage "S-LOG coverage" "$SLOG_CAP" "$SLOG_REQS"
  green "the credential is in no log" j_no_credential "S-LOG" "$SLOG_CAP" "$SLOG_NEEDLES"

  say "N1: Traefik's access log keeps request headers"
  traefik_accesslog keep
  slog_walk N1
  green "N1 premise: every request is covered" j_log_coverage "S-LOG coverage (N1)" "$SLOG_CAP" "$SLOG_REQS"
  expect_red N1 credential "Traefik keeps request headers" j_no_credential "S-LOG" "$SLOG_CAP" "$SLOG_NEEDLES"
  traefik_accesslog json

  say "N2: dashboard-management logs r.Header on a refused public request"
  local planted_img
  planted_img="$(build_planted_dm N2)"
  dm_restore_to="$(image_of dashboard-management)"
  set_image dashboard-management "$planted_img"
  slog_walk N2
  green "N2 premise: every request is covered" j_log_coverage "S-LOG coverage (N2)" "$SLOG_CAP" "$SLOG_REQS"
  expect_red N2 credential "refused requests logged with their headers" j_no_credential "S-LOG" "$SLOG_CAP" "$SLOG_NEEDLES"
  set_image dashboard-management "$dm_restore_to"
  dm_restore_to=""
  traefik_accesslog restore
  mark stage-S-LOG
  pass S-LOG
}

# hdr <label> <name> <want status> <policy array name>: the status and the header policy of one recorded
# response, each its own judge.
hdr() {
  local label="$1" name="$2" want="$3" code
  local -n policy="$4"
  code="$(awk 'toupper($1) ~ /^HTTP\// { c = $2 } END { print c }' "$ev/$name.h" 2>/dev/null)"
  green "$label: status" j_http "$label" "$code" "$want"
  green "$label: headers" j_headers "$label" "$code" "$(cat "$ev/$name.h")" "${policy[@]}"
}

s_hdr() {
  stage_begin S-HDR "the deployed viewer and API send their headers"
  need_sharing S-HDR
  discover
  local series code

  pub html GET - - /dash/share.html >/dev/null
  hdr "GET /dash/share.html" html 200 HTML_POLICY

  issue_link hdr
  issue_link hdr-twin
  revoke_link hdr-twin
  pub a200 POST hdr "$(body_for dashboard)" >/dev/null
  hdr "200 sharedDashboard" a200 200 API_POLICY
  series="$(series_of a200)"
  pub a400 POST hdr "$(body_for bad)" >/dev/null
  hdr "400 not a share link request" a400 400 API_POLICY
  pub a404 POST hdr-twin "$(body_for dashboard)" >/dev/null
  hdr "404 a revoked link" a404 404 API_POLICY
  pub a405 GET hdr - >/dev/null
  hdr "405 GET" a405 405 API_POLICY

  say "503: event-management scaled to zero"
  em_restore_to="$(k -n "$namespace" get deploy event-management -o jsonpath='{.spec.replicas}')"
  k -n "$namespace" scale deploy/event-management --replicas=0 >/dev/null
  k -n "$namespace" wait --for=delete pod -l "$(selector_of "$namespace" event-management)" --timeout=180s >/dev/null 2>&1 || true
  pub a503 POST hdr "$(body_for latest "$series")" >/dev/null
  k -n "$namespace" scale deploy/event-management --replicas="$em_restore_to" >/dev/null
  k -n "$namespace" rollout status deploy/event-management --timeout=300s >/dev/null || fail "event-management did not come back"
  em_restore_to=""
  hdr "503 event-management down" a503 503 API_POLICY

  say "429: the link's budget, then the source's"
  code="$(spend a429-link hdr "$series")"
  need_http "the link's budget answered" "$code" 429
  hdr "429 the link's budget" a429-link 429 API_429_POLICY
  code="$(flood a429-source)"
  need_http "the source's budget answered" "$code" 429
  hdr "429 the source's budget" a429-source 429 API_429_POLICY
  sleep 15

  say "N3: a frontend whose nginx loads the stock config"
  local img
  img="$(build_n3_frontend)"
  fe_restore_to="$(image_of frontend)"
  set_image frontend "$img"
  wait_front_door
  code="$(pub n3-html GET - - /dash/share.html)"
  need_http "N3: share.html is still served" "$code" 200
  expect_red N3 html "share.html under nginx's stock config" j_headers "GET /dash/share.html" "$code" "$(cat "$ev/n3-html.h")" "${HTML_POLICY[@]}"
  set_image frontend "$fe_restore_to"
  fe_restore_to=""

  say "N4: the security headers set only after the credential parses"
  img="$(build_planted_dm N4)"
  dm_restore_to="$(image_of dashboard-management)"
  set_image dashboard-management "$img"
  code="$(pub n4-400 POST hdr "$(body_for bad)")"
  need_http "N4: a bad document is still 400" "$code" 400
  expect_red N4 status400 "a 400 under the planted build" j_headers "400 not a share link request" "$code" "$(cat "$ev/n4-400.h")" "${API_POLICY[@]}"
  code="$(pub n4-405 GET hdr -)"
  need_http "N4: a GET is still 405" "$code" 405
  expect_red N4 status405 "a 405 under the planted build" j_headers "405 GET" "$code" "$(cat "$ev/n4-405.h")" "${API_POLICY[@]}"
  set_image dashboard-management "$dm_restore_to"
  dm_restore_to=""
  revoke_link hdr
  mark stage-S-HDR
  pass "S-HDR"
}

want_stage() { [[ -z "$only_stages" || " $only_stages " == *" $1 "* ]]; }

cmd_run() {
  need kubectl; need docker; need jq; need curl; need openssl; need perl; need go; need ko
  [[ -s "$state_dir/seeded" ]] || fail "nothing is seeded: run 'up' first"
  discover
  refresh_token
  note "commit $head_sha, target $target_id, baseline $baseline, instance $instance on $cluster, work dir $state_dir"
  if want_stage S-ROLL; then s_roll; fi
  if want_stage S-LOG; then s_log; fi
  if want_stage S-HDR; then s_hdr; fi
  if [[ -z "$only_stages" ]]; then cmd_verdict; else note "DC_SHARELINK_RIG_STAGES='$only_stages': run 'verdict' once every stage has passed at this commit"; fi
}

case "$rig_cmd" in
up) cmd_up ;;
run) cmd_run ;;
all)
  cmd_up
  cmd_run
  ;;
down) cmd_down ;;
*)
  echo "usage: $0 up|run|verdict|all|down|selftest" >&2
  exit 2
  ;;
esac
