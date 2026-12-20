#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# May the removals declared against the last release actually be removed? Only when each element
# was marked deprecated early enough for a client to have moved.
#
#   hack/check-deprecation-window.sh                 # baseline: hack/api-baseline.sh's rule
#   hack/check-deprecation-window.sh v1.4.0          # baseline: the tag given
#   hack/check-deprecation-window.sh --enforce       # fail even before 1.0.0
#   hack/check-deprecation-window.sh --self-test     # prove the check can fail, through this script
#
# THE RULE (the versioning policy's deprecation window): an element may be REMOVED only if it was
# marked deprecated in a release at least TWO MINOR versions before the baseline. A declared
# removal (hack/api-declared-breaks.sh lists them across every surface) is therefore checked by
# looking up the earliest release in which the element was deprecated continuously up to the
# baseline, or verifying reviewed evidence against the published upgrade notes in that release.
#
#   deprecated in v1.1.0, baseline v1.3.0   2 minors   ok
#   deprecated in v1.2.0, baseline v1.3.0   1 minor    FAIL: deprecate it one more release first
#   not deprecated at the baseline                     FAIL: deprecate it, wait out the window, then remove
#
# 🔴 ARMED FROM 1.0.0. Before it nothing has been deprecated for two releases (the first
# `@deprecated` of the project does not exist yet) and every pre-1.0 removal would fail a rule that
# could not have been met, so a baseline below 1.0.0 REPORTS what would have failed and exits 0.
# `--enforce` arms it early, which is how the rule is exercised before there is anything to apply it
# to. The arming is the baseline's major, not a date: the day 1.0.0 is tagged the rule applies to
# the next release without anyone remembering to switch it on.
#
# WHAT IT CHECKS. Read GraphQL directives from served schemas and npm, dcctl and C# markers from
# tagged source. Removals whose markers cannot be found there need a reviewed quotation from the
# first release's published upgrade notes in hack/deprecation-evidence.tsv.
#
# Exit 1: a removal outside the window (armed), or a tree the check could not read. Anything that
# stops the comparison from happening is a different message.
set -euo pipefail

TOOL_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=hack/api-baseline.sh
. "$TOOL_ROOT/hack/api-baseline.sh"

# The window, in minor versions of the same major. A deprecation in an earlier MAJOR satisfies it
# outright: a major is the point at which removal is allowed at all.
WINDOW_MINORS=2

# The GraphQL removal kinds whose element can carry @deprecated. Other kinds need notes evidence.
DEPRECATABLE='^(field-removed|argument-removed|input-field-removed|enum-value-removed)$'

minor_of() { local v="${1#v}"; v="${v#*.}"; echo "${v%%.*}"; }
major_of() { local v="${1#v}"; echo "${v%%.*}"; }

# window_ok <deprecated-since-tag> <baseline-tag>: 0 when the gap is at least the window.
window_ok() {
  local since="$1" base="$2"
  [ "$(major_of "$since")" -lt "$(major_of "$base")" ] && return 0
  [ $(( $(minor_of "$base") - $(minor_of "$since") )) -ge "$WINDOW_MINORS" ]
}

# stable_tags_upto <data-root> <baseline>: stable release tags up to and including the baseline,
# newest first.
stable_tags_upto() {
  git -C "$1" tag --list 'v[0-9]*.[0-9]*.[0-9]*' | grep -v -- '-' | sort -V | awk -v b="$2" 'done == 0 { print } $0 == b { done = 1 }' | sort -rV
}

# deprecated_at <data-root> <tag> <baseline> <out>: every `schema coordinate` deprecated in the tag's schemas.
deprecated_at() {
  local root="$1" tag="$2" baseline="$3" out="$4" dir has_files
  has_files="$(git -C "$root" ls-tree -r --name-only "$tag" backend/services |
    awk '/^backend\/services\/[^/]+\/graphql\/[^/]+$/ { found = 1 } END { if (found) print 1 }')" || return 1
  if [ -z "$has_files" ]; then
    [ "$tag" != "$baseline" ] || return 1
    : >"$out"
    return
  fi
  dir="$(mktemp -d)" || return 1
  # Let Git expand the pathspec. Passing every file exceeds the Windows command-line limit.
  if ! git -C "$root" archive --format=tar "$tag" -- ':(glob)backend/services/*/graphql/*' | tar -x -C "$dir" ||
     ! "$SDLCOMPAT" -list-deprecated "$dir" >"$out"; then
    rm -rf "$dir"
    return 1
  fi
  rm -rf "$dir"
}

# deprecated_since <data-root> <baseline> <schema> <coord> <cache-dir>: the earliest tag from which
# the element is deprecated continuously up to the baseline; empty when it is not deprecated at it.
deprecated_since() {
  local root="$1" baseline="$2" schema="$3" coord="$4" cache="$5" tag tags since=""
  if ! tags="$(stable_tags_upto "$root" "$baseline")" || [ "${tags%%$'\n'*}" != "$baseline" ]; then
    echo "ERROR cannot list the stable release tags starting at $baseline"
    return 1
  fi
  while read -r tag; do
    if [ ! -f "$cache/$tag.txt" ]; then
      deprecated_at "$root" "$tag" "$baseline" "$cache/$tag.txt" || { echo "ERROR cannot read the schemas of $tag"; return 1; }
    fi
    if grep -qxF -- "$schema $coord" "$cache/$tag.txt"; then
      since="$tag"
    else
      break
    fi
  done <<<"$tags"
  echo "$since"
}

# check <baseline> <data-root> <enforce 0|1>
check() {
  local baseline="$1" root="$2" enforce="$3" armed=0 declared cache failed=0 checked=0
  if [ "$enforce" = 1 ] || [ "$(major_of "$baseline")" -ge 1 ]; then armed=1; fi

  declared="$("$TOOL_ROOT/hack/api-declared-breaks.sh" "$baseline" "$root")" || {
    echo "::error::could not list the declared breaks against $baseline; nothing was checked." >&2
    return 1
  }
  cache="$(mktemp -d)"
  local surface rest schema coord kind since line other="" results python problem
  while IFS=$'\t' read -r surface rest; do
    [ -n "$surface" ] || continue
    # rest: <baseline> <schema|surface> <coordinate> <kind> <reason…>   (csharp: <baseline> csharp <symbol> <kind>)
    read -r _ schema coord kind _ <<<"$rest"
    if [ "$surface" != graphql ] || ! [[ "$kind" =~ $DEPRECATABLE ]]; then
      if [[ "$kind" == *removed* || "$surface" == csharp ]]; then
        other+="$surface"$'\t'"$rest"$'\n'
      fi
      continue
    fi
    checked=$((checked + 1))
    since="$(deprecated_since "$root" "$baseline" "$schema" "$coord" "$cache")" || { echo "::error::$since" >&2; rm -rf "$cache"; return 1; }
    if [ -z "$since" ]; then
      line="$schema $coord $kind: it was not deprecated at $baseline; mark it @deprecated(reason: \"Use <replacement>.\"), let $WINDOW_MINORS minor releases ship, then remove it"
    elif ! window_ok "$since" "$baseline"; then
      line="$schema $coord $kind: deprecated since $since, only $(( $(minor_of "$baseline") - $(minor_of "$since") )) minor(s) before $baseline; the window is $WINDOW_MINORS"
    else
      echo "ok window $schema $coord: deprecated since $since"
      continue
    fi
    if [ "$armed" = 1 ]; then
      echo "FAIL window $line"
      failed=$((failed + 1))
    else
      echo "REPORT window $line (not enforced before 1.0.0)"
    fi
  done <<<"$declared"
  rm -rf "$cache"

  if [ -n "$other" ]; then
    python="$(command -v python3 || command -v python)" || {
      echo "::error::Python is required to check the remaining deprecation windows." >&2
      return 1
    }
    results="$(printf '%s' "$other" | "$python" -I "$TOOL_ROOT/hack/deprecation-window.py" "$baseline")" || return 1
    while IFS=$'\t' read -r surface schema coord kind since problem; do
      checked=$((checked + 1))
      if [ -z "$problem" ]; then
        if window_ok "$since" "$baseline"; then
          echo "ok window $surface $schema $coord: deprecated since $since"
          continue
        fi
        problem="deprecated since $since, only $(( $(minor_of "$baseline") - $(minor_of "$since") )) minor(s) before $baseline; the window is $WINDOW_MINORS"
      fi
      if [ "$armed" = 1 ]; then
        echo "FAIL window $surface $schema $coord $kind: $problem"
        failed=$((failed + 1))
      else
        echo "REPORT window $surface $schema $coord $kind: $problem (not enforced before 1.0.0)"
      fi
    done <<<"$results"
  fi

  echo "deprecation-window: baseline $baseline, $checked removal(s) checked, $failed failed; $([ "$armed" = 1 ] && echo enforced || echo "report-only (baseline is before 1.0.0)")"
  [ "$failed" -eq 0 ]
}

build_sdlcompat() {
  BIN_DIR="$(mktemp -d)"
  SDLCOMPAT="$BIN_DIR/sdlcompat"
  (cd "$TOOL_ROOT/backend/tools/docsgql" && go build -o "$SDLCOMPAT" ./cmd/sdlcompat)
}

self_test() {
  local tmp out rc f i blob
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"; trap - RETURN' RETURN
  (
    cd "$tmp"
    git init -q .
    git config user.email t@example.com
    git config user.name t
    git config gc.auto 0
    mkdir -p backend/services/foo/graphql sdks/csharp/src/DeviceChain.Sdk frontend/api \
      backend/tools/docsgql/sdlcompat backend/tools/docsgql/apicompat/clitree \
      backend/tools/docsgql/apicompat/jsonschema backend/tools/docsgql/apicompat/topics \
      backend/cli/cmd frontend/packages/example/src docs/docs/deployment hack
    : >backend/tools/docsgql/sdlcompat/breaks.txt
    for f in clitree jsonschema topics; do : >"backend/tools/docsgql/apicompat/$f/breaks.txt"; done
    : >frontend/api/breaks.txt
    printf '#nullable enable\n' >sdks/csharp/src/DeviceChain.Sdk/PublicAPI.Unshipped.txt
    printf '%s\n' 'DeviceChain.Sdk.Client.Old() -> void' 'DeviceChain.Sdk.Client.Current() -> void' \
      >sdks/csharp/src/DeviceChain.Sdk/PublicAPI.Shipped.txt
    printf '%s\n' '{"name":"@devicechain/example","exports":{".":{"types":"./dist/index.d.ts"}}}' \
      >frontend/packages/example/package.json
    plain='type Query { a: Int b: Int }'
    dep='type Query { a: Int @deprecated(reason: "Use b.") b: Int }'
    cut() { # <tag> <schema>
      printf '%s\n' "$2" >backend/services/foo/graphql/schema.graphql
      git add -A && git commit -q --allow-empty -m "$1" && git tag "$1"
    }
    # 1.x: a deprecated in 1.1.0 and kept; b never deprecated.
    cut v1.0.0 "$plain"
    cat >backend/cli/cmd/install.go <<'GO'
var installCmd = &cobra.Command{
    Use: "install",
    Deprecated: "Use deploy.",
}
var otherCmd = &cobra.Command{
    Use: "other",
}
func init() {
    rootCmd.AddCommand(installCmd, otherCmd)
    installCmd.Flags().Bool("dev", false, "Use the dev profile.")
    otherCmd.Flags().Bool("dev", false, "Use the dev environment.")
    installCmd.Flags().MarkDeprecated("dev", "Use profile.")
}
GO
    cat >sdks/csharp/src/DeviceChain.Sdk/Client.cs <<'CS'
namespace DeviceChain.Sdk;
public class Client
{
    [Obsolete("Use Current instead.")]
    public void Old() {}
    public void Current() {}
}
CS
    printf '%s\n' '/** @deprecated Use fresh. */' 'export const old = 1;' >frontend/packages/example/src/index.ts
    printf '%s\n' '### v1.1.0' '- The `legacy` wire property is deprecated.' \
      '- The `publish:old` topic is deprecated.' >docs/docs/deployment/releases-and-upgrades.md
    cut v1.1.0 "$dep"
    printf '%s\n' '/** @deprecated Use fresh. */' 'export const late = 1;' >>frontend/packages/example/src/index.ts
    cut v1.2.0 "$dep"; cut v1.3.0 "$dep"
    # A v1.10 deprecation has its own window, independent of the v1.6 widget cohort.
    policy='type Query { policy: NotificationPolicy } type NotificationPolicy { deviceTypeToken: String }'
    policy_dep='type Query { policy: NotificationPolicy } type NotificationPolicy { deviceTypeToken: String @deprecated(reason: "Tenant-wide policies.") }'
    cut v1.9.0 "$policy"; cut v1.10.0 "$policy_dep"; cut v1.11.0 "$policy_dep"
    # 0.x: the same shape, before the rule is armed.
    cut v0.1.0 "$plain"; cut v0.2.0 "$dep"; cut v0.3.0 "$dep"

    git checkout -q v1.3.0
    # The old archive command would pass over 40 KiB of paths in one invocation.
    for ((i = 0; i < 450; i++)); do
      printf -v f 'backend/services/foo/graphql/windows-command-line-limit-fixture-with-a-long-filename-%04d_test.go' "$i"
      : >"$f"
    done
    cut v1.3.1 "$dep"
    cut v1.3.2 "$dep # unique schema blob"
    # Leave the baseline commit and tree readable, but remove the schema blob.
    blob="$(git rev-parse v1.3.2:backend/services/foo/graphql/schema.graphql)"
    rm ".git/objects/${blob:0:2}/${blob:2}"
    printf '// unique npm blob\n' >>frontend/packages/example/src/index.ts
    cut v1.3.3 "$dep"
    blob="$(git rev-parse v1.3.3:frontend/packages/example/src/index.ts)"
    rm ".git/objects/${blob:0:2}/${blob:2}"
  )
  declare_break() { # <baseline> <coord>
    printf '%s foo %s field-removed self-test\n' "$1" "$2" >>"$tmp/backend/tools/docsgql/sdlcompat/breaks.txt"
  }
  run() { # <args…> ; sets out and rc
    rc=0; out="$("$0" "$@" 2>&1)" || rc=$?
  }
  # 1. Deprecated two minors before the baseline: removal allowed.
  declare_break v1.3.0 Query.a
  run v1.3.0 --root "$tmp"
  check_rc "a removal two minors after its deprecation" 0 "$rc" "$out" || return 1
  check_has "a removal two minors after its deprecation" "ok window foo Query.a: deprecated since v1.1.0" "$out" || return 1
  # 2. Never deprecated: refused, with what to do.
  declare_break v1.3.0 Query.b
  run v1.3.0 --root "$tmp"
  check_rc "a removal of an element that was never deprecated" 1 "$rc" "$out" || return 1
  check_has "an element never deprecated" "FAIL window foo Query.b field-removed: it was not deprecated at v1.3.0" "$out" || return 1
  # 3. Deprecated one minor before the baseline: refused.
  declare_break v1.2.0 Query.a
  run v1.2.0 --root "$tmp"
  check_rc "a removal one minor after its deprecation" 1 "$rc" "$out" || return 1
  check_has "a removal one minor after its deprecation" "deprecated since v1.1.0, only 1 minor(s) before v1.2.0" "$out" || return 1
  # 4. Before 1.0.0 the same removal is reported and passes; --enforce arms it.
  declare_break v0.3.0 Query.a
  run v0.3.0 --root "$tmp"
  check_rc "a pre-1.0 removal inside the window" 0 "$rc" "$out" || return 1
  declare_break v0.2.0 Query.a
  run v0.2.0 --root "$tmp"
  check_rc "a pre-1.0 removal outside the window" 0 "$rc" "$out" || return 1
  check_has "a pre-1.0 removal outside the window" "REPORT window foo Query.a" "$out" || return 1
  run v0.2.0 --root "$tmp" --enforce
  check_rc "--enforce" 1 "$rc" "$out" || return 1
  # 5. The window arithmetic on its own, including the major boundary.
  window_ok v1.1.0 v1.3.0 || { echo "self-test: 2 minors is inside the window" >&2; return 1; }
  ! window_ok v1.2.0 v1.3.0 || { echo "self-test: 1 minor is outside the window" >&2; return 1; }
  window_ok v1.9.0 v2.0.0 || { echo "self-test: an earlier major satisfies the window" >&2; return 1; }
  # 6. A v1.10 deprecation removed against v1.11 is refused on its own history.
  declare_break v1.11.0 NotificationPolicy.deviceTypeToken
  run v1.11.0 --root "$tmp"
  check_rc "a v1.10 deprecation after one minor" 1 "$rc" "$out" || return 1
  check_has "a v1.10 deprecation after one minor" "NotificationPolicy.deviceTypeToken field-removed: deprecated since v1.10.0, only 1 minor(s) before v1.11.0" "$out" || return 1

  # 7. A wide tree is readable on Windows. Pin the pathspec on platforms with a higher limit.
  declare_break v1.3.1 Query.a
  GIT_TRACE=1 run v1.3.1 --root "$tmp"
  check_rc "a baseline with many GraphQL directory entries" 0 "$rc" "$out" || return 1
  check_has "the archive uses a single Git pathspec" ':(glob)backend/services/*/graphql/*' "$out" || return 1
  check_has "the wide baseline checked Query.a" "ok window foo Query.a: deprecated since v1.1.0" "$out" || return 1
  # 8. A baseline with a missing schema blob cannot pass the check.
  declare_break v1.3.2 Query.a
  run v1.3.2 --root "$tmp"
  check_rc "a baseline with an unreadable schema" 1 "$rc" "$out" || return 1
  check_has "a baseline with an unreadable schema" "ERROR cannot read the schemas of v1.3.2" "$out" || return 1

  # 9. Each additional surface rejects an unsupported removal and accepts an evidenced one.
  local cli="$tmp/backend/tools/docsgql/apicompat/clitree/breaks.txt" npm="$tmp/frontend/api/breaks.txt"
  local contract="$tmp/backend/tools/docsgql/apicompat/jsonschema/breaks.txt" topics="$tmp/backend/tools/docsgql/apicompat/topics/breaks.txt"
  local csharp="$tmp/sdks/csharp/src/DeviceChain.Sdk/PublicAPI.Unshipped.txt" evidence="$tmp/hack/deprecation-evidence.tsv"
  : >"$tmp/backend/tools/docsgql/sdlcompat/breaks.txt"
  printf '%s\n' 'v1.3.0 dcctl install:--dev flag-removed test' 'v1.3.0 dcctl install command-removed test' >"$cli"
  printf '%s\n' 'v1.3.0 @devicechain/example .:old export-removed test' 'v1.3.3 @devicechain/example .:old export-removed test' >"$npm"
  printf '%s\n' '*REMOVED*DeviceChain.Sdk.Client.Old() -> void' >"$csharp"
  printf '%s\n' 'v1.3.0 wire $.legacy property-removed test' >"$contract"
  printf '%s\n' 'v1.3.0 topics publish:old topic-removed test' >"$topics"
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' topics topics publish:old topic-removed v1.1.0 \
    '- The `publish:old` topic is deprecated.' >"$evidence"
  run v1.3.0 --root "$tmp"
  check_rc "missing wire evidence" 1 "$rc" "$out" || return 1
  check_has "missing wire evidence" 'FAIL window contract wire $.legacy property-removed:' "$out" || return 1
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' contract wire '$.legacy' property-removed v1.1.0 \
    '- The `legacy` wire property is deprecated.' >>"$evidence"
  run v1.3.0 --root "$tmp"
  check_rc "all surfaces inside the window" 0 "$rc" "$out" || return 1
  local expected
  for expected in 'dcctl dcctl install' 'dcctl dcctl install:--dev' 'contract wire $.legacy' \
    'topics topics publish:old' 'npm @devicechain/example .:old' 'csharp csharp DeviceChain.Sdk.Client.Old() -> void'; do
    check_has "$expected" "ok window $expected: deprecated since v1.1.0" "$out" || return 1
  done

  printf '%s\n' 'v1.3.0 dcctl other:--dev flag-removed test' >>"$cli"
  printf '%s\n' 'v1.3.0 @devicechain/example .:late export-removed test' >>"$npm"
  printf '%s\n' '*REMOVED*DeviceChain.Sdk.Client.Current() -> void' >>"$csharp"
  sed -i 's/publish:old` topic is deprecated/publish:old` topic was deprecated/' "$evidence"
  run v1.3.0 --root "$tmp"
  check_rc "unchecked removals are refused" 1 "$rc" "$out" || return 1
  for expected in 'dcctl dcctl other:--dev flag-removed: no source deprecation' \
    'npm @devicechain/example .:late export-removed: deprecated since v1.2.0, only 1 minor(s)' \
    'csharp csharp DeviceChain.Sdk.Client.Current() -> void member-removed-or-changed: no source deprecation' \
    'topics topics publish:old topic-removed: evidence text is absent from the v1.1.0 upgrade notes'; do
    check_has "$expected" "FAIL window $expected" "$out" || return 1
  done

  : >"$csharp"
  run v1.3.3 --root "$tmp"
  check_rc "an unreadable source tag" 1 "$rc" "$out" || return 1
  check_has "an unreadable source tag" 'ERROR cannot read deprecation history: cannot read deprecation files of v1.3.3' "$out" || return 1

  # 10. Pin the v2.0 widget inventory to the v1.6 release. This is a fixture, independent
  # of live breaks declarations. The four retained npm exports (client resolveAuthToken,
  # widgets BuiltinOptionIssue and DefinitionOptionIssue, dashboards OptionIssue), the
  # Instance v1beta1 API, spec.grafanaSSO, spec.compact and InstanceConfiguration are outside
  # this set. So are later deprecations, including the v1.10 notification-policy fields.
  local widget_src=frontend/packages/widgets/src shipped
  {
    git -C "$TOOL_ROOT" show "v1.6.0:$widget_src/index.ts" |
      sed -nE '/@deprecated/{n;s/^[[:blank:]]+(type )?([[:alnum:]_]+),[[:space:]]*$/\2/p;}' &&
    git -C "$TOOL_ROOT" show "v1.6.0:$widget_src/registry.ts" "v1.6.0:$widget_src/widgets/command-status.ts" |
      sed -nE '/@deprecated/{n;s/^export (const|function) ([[:alnum:]_]+).*/\2/p;}'
  } >"$tmp/widgets-v1.6.txt" || { echo "self-test: could not read the v1.6 widget exports" >&2; return 1; }
  shipped="$(LC_ALL=C sort "$tmp/widgets-v1.6.txt")"
  diff -u - <(printf '%s\n' "$shipped") <<'WIDGETS_V2' || {
AlarmStreamState
CandidatesState
ChartTheme
CommandStreamState
DatasourceAvailability
EChart
EChartOption
FlashDirection
FlashValue
GaugeChartOptions
HubConnectionBadge
HubConnectionBadgeProps
LineChartOptions
LocationStreamState
MeasurementStreamState
OptionIssue
ThemeVar
WIDGET_BINDS_DATASOURCE
WIDGET_CHANNEL
WidgetCandidates
WidgetCandidatesProvider
WidgetComponent
WidgetFrame
WidgetFrameProps
WidgetProps
WidgetSelect
WidgetSelectProvider
WidgetSubjectProvider
WidgetThemeRootProvider
WidgetTimeZoneProvider
buildGaugeOption
buildLineOption
css
fitValueFont
flashBackgroundStyle
flashTextStyle
isTerminalStatus
optBoolean
pickSample
resolveChartTheme
useAlarmStream
useCandidates
useChartTheme
useCommandStream
useDashboardHub
useDatasourceAvailability
useFlashOnChange
useHubConnectionState
useLocationStream
useMeasurementStream
useResolvedBindings
useSlotCandidates
useViewerBindings
useWidgetCandidates
useWidgetSelect
useWidgetThemeRoot
useWidgetTimeZone
WIDGETS_V2
    echo "self-test: v2.0 widget inventory differs from the 57 v1.6 deprecations" >&2
    return 1
  }
  echo "deprecation-window self-test: two minors pass; one minor and never-deprecated fail naming the element; pre-1.0 reports; --enforce arms it"
  echo "deprecation-window self-test: all surfaces enforced; missing or false evidence and unreadable tags fail; wide baseline read with one pathspec"
  echo "deprecation-window self-test: v1.10 deprecation refused after one minor; v2.0 widget inventory matches v1.6"
}

MODE=check ENFORCE=0 ROOT_ARG="" BASE=""
while [ $# -gt 0 ]; do
  case "$1" in
    --self-test) MODE=self-test ;;
    --enforce) ENFORCE=1 ;;
    --root) shift; ROOT_ARG="${1:-}" ;;
    -*) echo "usage: $0 [baseline-tag] [--enforce] | --self-test" >&2; exit 2 ;;
    *) BASE="$1" ;;
  esac
  shift
done

command -v go >/dev/null 2>&1 || { echo "::error::go is not available; the deprecation-window check cannot run." >&2; exit 1; }
build_sdlcompat
trap 'rm -rf "$BIN_DIR"' EXIT

if [ "$MODE" = self-test ]; then
  self_test
  exit
fi

DATA_ROOT="${ROOT_ARG:-$TOOL_ROOT}"
cd "$DATA_ROOT"
baseline="$(resolve_baseline "$BASE")" || exit 1
echo "deprecation-window baseline: $baseline"
log="$(mktemp)"
rc=0
check "$baseline" "$DATA_ROOT" "$ENFORCE" 2>&1 | tee "$log" || rc=${PIPESTATUS[0]}
summarize "Deprecation window (${baseline})" "$log"
if [ "$rc" -ne 0 ]; then
  echo "::error::the deprecation-window check failed. See the diagnostics above." >&2
  exit 1
fi
