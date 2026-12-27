#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Build the whole body of the GitHub Release for a tag, or refuse.
#
#   hack/build-release-notes.sh <tag> > release-notes.md
#   hack/build-release-notes.sh --self-test
#
# The text is .github/release-page.md, written by hand and replaced for every release (see
# "The release page" in CONTRIBUTING.md). This script checks it, puts the address of the
# release's upgrade notes in place of {{upgrade-notes}}, and adds one last line: how many
# commits the release holds, with a link to them. The commits themselves are never listed.
#
# The release workflow's first job runs this and throws the output away, so a forgotten or
# unfinished page stops a release before anything is pushed. A release candidate uses its
# release's text, as it does the highlights.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_URL="https://github.com/devicechain-io/devicechain"
DOCS_URL="https://docs.devicechain.io"
GUIDE="deployment/releases-and-upgrades"

# check_page <tag> <breaking: true|false> <page>: one line per problem; empty output passes.
check_page() {
  local base="${1%%-*}" breaking="$2" page="$3" name refs
  [ -s "$page" ] || { echo "the release page is missing or empty"; return 0; }

  # The heading names the release as people say it: v2.1.0 is "2.1", v2.1.3 is "2.1.3".
  name="${base#v}"; name="${name%.0}"
  case "$(sed -n 1p "$page")" in
    "## DeviceChain $name: "?*) ;;
    *) echo "the first line must be '## DeviceChain $name: <what it is for>'; this page is for another release" ;;
  esac

  # Every section, in order and with text under it. "Upgrading" may be left out of a release
  # that breaks nothing.
  awk -v breaking="$breaking" '
    function begin(n) { if (n < at) print "the sections are out of order at: " $0; at = n }
    BEGIN {
      at = 0
      what[0] = "an introduction under the heading"
      what[1] = "a \"### ... to try first\" section"
      what[2] = "an \"### Upgrading ...\" section, required because the highlights say breaking"
      what[3] = "a \"### Also in this release\" section"
    }
    NR == 1 { next }
    /^### .*to try first$/          { begin(1) }
    /^### Upgrading/                { begin(2) }
    /^### Also in this release$/    { begin(3) }
    /^## /                          { print "a second \"## \" heading: " $0 }
    at == 0 { top = top $0 }
    /[^[:space:]]/ && !/^#/         { text[at] = 1 }
    at == 2 && /\{\{upgrade-notes\}\}/ { linked = 1 }
    END {
      for (i = 0; i <= 3; i++)
        if (!text[i] && (i != 2 || breaking == "true")) print "missing: " what[i]
      if (top !~ /\[See what is new/)       print "the introduction has no [See what is new](...) link"
      if (top !~ /\[Install\]\(/)           print "the introduction has no [Install](...) link"
      if (top !~ /\]\(\{\{upgrade-notes\}\}\)/) print "the introduction has no link to {{upgrade-notes}}"
      if (text[2] && !linked)               print "the upgrading section has no link to {{upgrade-notes}}"
    }' "$page"

  refs="$(sed 's/{{upgrade-notes}}//g' "$page" | grep -noE '\{\{[^}]*(\}\})?|\b(TODO|TBD|FIXME|XXX)\b|\bv?X\.Y(\.Z)?\b' | paste -sd' ' -)" || true
  [ -z "$refs" ] || echo "the page still has placeholders: $refs"
  refs="$(grep -noiE '\bADR[- ]?[0-9]+|\bADR-' "$page" | paste -sd' ' -)" || true
  [ -z "$refs" ] || echo "the page cites internal decision records, which its readers cannot open: $refs"
}

# notes_url <root> <tag>: where the release's section of the upgrade guide is served. The site
# root serves the newest frozen snapshot and /next/ the living docs. A release is tagged before
# its snapshot is cut, so its section is normally only in the living docs. A section in neither
# is refused: the link would silently land at the top of a long page.
notes_url() {
  local root="$1" base="${2%%-*}" anchor latest path=""
  anchor="${base//./}-upgrade" # v2.1.0 -> v210-upgrade
  latest="$(jq -r '.[0] // empty' "$root/docs/versions.json")"
  if ! grep -qs "{#${anchor}}" "$root/docs/versioned_docs/version-${latest}/$GUIDE.md"; then
    path="next/"
    if ! grep -qs "{#${anchor}}" "$root/docs/docs/$GUIDE.md"; then
      echo "::error::the upgrade guide has no {#${anchor}} section. Add it to docs/docs/$GUIDE.md and its translations before tagging." >&2
      return 1
    fi
  fi
  echo "$DOCS_URL/${path}$GUIDE#$anchor"
}

# commits_line <root> <tag>: the one generated line, from the tag's own history.
commits_line() {
  local root="$1" tag="$2" prev head count
  prev="$(cd "$root" && "$HERE/changelog-base.sh" "$tag")" || return 1
  if [ -z "$prev" ]; then
    echo "<sub>This is the first release: [full list of commits]($REPO_URL/commits/$tag).</sub>"
    return 0
  fi
  head="refs/tags/$tag"
  if ! git -C "$root" rev-parse -q --verify "$head" > /dev/null; then
    echo "note: $tag does not exist yet; counting the commits up to HEAD" >&2
    head=HEAD
  fi
  count="$(git -C "$root" rev-list --count "$prev..$head")" || return 1
  echo "<sub>$count changes since $prev: [full list of commits]($REPO_URL/compare/$prev...$tag).</sub>"
}

build() { # <root> <tag>
  local root="$1" tag="$2" page="$1/.github/release-page.md" breaking problems url line
  breaking="$(jq -r '.breaking' "$root/.github/release-highlights.json")"
  problems="$(check_page "$tag" "$breaking" "$page")"
  if [ -n "$problems" ]; then
    sed 's/^/::error file=.github\/release-page.md::/' <<< "$problems" >&2
    return 1
  fi
  url="$(notes_url "$root" "$tag")" || return 1
  line="$(commits_line "$root" "$tag")" || return 1
  sed "s|{{upgrade-notes}}|$url|g" "$page"
  printf '\n%s\n' "$line"
}

self_test() {
  local tmp repo page out
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064 # the path is fixed now; `tmp` is gone when the trap runs.
  trap "rm -rf '$tmp'" EXIT
  repo="$tmp/repo"; page="$repo/.github/release-page.md"
  fail() { echo "  FAIL: $*" >&2; exit 1; }
  has() { grep -qF -- "$2" <<< "$out" || fail "$1: the body has no '$2':
$out"; }
  highlights() { echo "{\"breaking\":$1}" > "$repo/.github/release-highlights.json"; }
  good() {
    cat > "$page" <<'EOF'
## DeviceChain 0.9: a named release

What it is for.

**[See what is new](https://example.com)** · **[Install](https://example.com)** · **[Upgrade]({{upgrade-notes}})**

### Two things to try first

1. This.

### Upgrading from v0.8

Back up. Follow the [notes]({{upgrade-notes}}).

### Also in this release

- **Still in Preview:** that.
EOF
  }
  # refused <label> <tag> <part of the message> <sed program that spoils the good page>
  refused() {
    good; sed -i "$4" "$page"
    if out="$(build "$repo" "$2" 2>&1)"; then fail "$1 was accepted"; fi
    has "$1" "$3"
    echo "  ok: refused: $1"
  }

  mkdir -p "$repo/.github" "$repo/docs/docs/deployment" "$repo/docs/versioned_docs/version-0.8/deployment"
  echo '["0.8"]' > "$repo/docs/versions.json"
  echo '### v0.9.0 {#v090-upgrade}' > "$repo/docs/docs/$GUIDE.md"
  git init -q "$repo"
  commit() { git -C "$repo" -c user.name=t -c user.email=t@example.com commit -q --allow-empty -m "$1"; }
  commit a; good; highlights true

  out="$(build "$repo" v0.9.0)"
  has "a first release" "<sub>This is the first release: [full list of commits]($REPO_URL/commits/v0.9.0).</sub>"
  echo "  ok: a first release, with no tag before it"

  git -C "$repo" tag v0.8.0; commit b; commit c; git -C "$repo" tag v0.9.0-rc.1; commit d; git -C "$repo" tag v0.9.0
  commit e
  out="$(build "$repo" v0.9.0)"
  [ "$(sed -n 1p <<< "$out")" = "## DeviceChain 0.9: a named release" ] || fail "the body does not open with the heading"
  [ "$(tail -n 1 <<< "$out")" = "<sub>3 changes since v0.8.0: [full list of commits]($REPO_URL/compare/v0.8.0...v0.9.0).</sub>" ] \
    || fail "the last line is wrong: $(tail -n 1 <<< "$out")"
  has "a release" "[Upgrade]($DOCS_URL/next/$GUIDE#v090-upgrade)"
  has "a release" "[notes]($DOCS_URL/next/$GUIDE#v090-upgrade)"
  ! grep -qF '{{' <<< "$out" || fail "a placeholder reached the body"
  echo "  ok: a release: heading first, both links under /next/, commits counted to its tag"

  out="$(build "$repo" v0.9.0-rc.1)"
  has "a candidate" "2 changes since v0.8.0: [full list of commits]($REPO_URL/compare/v0.8.0...v0.9.0-rc.1)"
  has "a candidate" "#v090-upgrade"
  echo "  ok: a candidate uses its release's text and upgrade notes"

  cp "$repo/docs/docs/$GUIDE.md" "$repo/docs/versioned_docs/version-0.8/$GUIDE.md"
  out="$(build "$repo" v0.9.0)"
  has "a frozen section" "[Upgrade]($DOCS_URL/$GUIDE#v090-upgrade)"
  echo "  ok: a section in the newest snapshot is linked at the site root"

  # A release that breaks nothing may leave the upgrading section out.
  highlights false; good; sed -i '/^### Upgrading/,/^Back up/d' "$page"
  build "$repo" v0.9.0 > /dev/null || fail "a release that breaks nothing was made to have an upgrading section"
  highlights true
  echo "  ok: no upgrading section when nothing breaks"

  refused "a page for another release"       v0.10.0 "must be '## DeviceChain 0.10: "      ''
  refused "a patch with its minor's page"    v0.9.1  "must be '## DeviceChain 0.9.1: "     ''
  refused "an empty page"                    v0.9.0  "missing or empty"                    'd'
  refused "no introduction"                  v0.9.0  "missing: an introduction"                '2,/^\*\*/d'
  refused "no what-is-new link"              v0.9.0  "no [See what is new]"                's/See what is new/News/'
  refused "no install link"                  v0.9.0  "no [Install]"                        's/\[Install\]/[Get it]/'
  refused "no upgrade-notes link"            v0.9.0  "introduction has no link to {{up"    '/^\*\*/s/{{upgrade-notes}}/x/'
  refused "nothing to try first"             v0.9.0  "missing: a \"### ... to try first\"" '/^### Two/,/^1/d'
  refused "breaking, no upgrading section"   v0.9.0  "because the highlights say breaking" '/^### Upgrading/,/^Back up/d'
  refused "breaking, empty upgrading section" v0.9.0 "because the highlights say breaking" '/^Back up/d'
  refused "upgrading without the notes"      v0.9.0  "upgrading section has no link"       '/^Back up/s/{{upgrade-notes}}/x/'
  refused "no also-in-this-release section"  v0.9.0  "missing: a \"### Also in this"       '/^### Also/,$d'
  refused "sections out of order"            v0.9.0  "out of order"                        's/^### Two .*/### Upgrading/;s/^### Upgrading from.*/### Two to try first/'
  refused "a pasted changelog"               v0.9.0  'a second "## " heading'              '$a ## Changelog'
  refused "an unknown placeholder"           v0.9.0  "placeholders: 3:{{version}}"         's/^What it/{{version}}/'
  refused "a leftover TODO"                  v0.9.0  "placeholders: 3:TODO"                's/^What it/TODO/'
  refused "an ADR reference"                 v0.9.0  "3:adr-025"                           's/^What it/See adr-025/'
  good; rm "$page"
  if out="$(build "$repo" v0.9.0 2>&1)"; then fail "a missing page was accepted"; fi
  has "a missing page" "missing or empty"
  echo "  ok: refused: a missing page"
  good; echo 'no sections' | tee "$repo/docs/docs/$GUIDE.md" > "$repo/docs/versioned_docs/version-0.8/$GUIDE.md"
  if out="$(build "$repo" v0.9.0 2>&1)"; then fail "a missing upgrade-guide section was accepted"; fi
  has "a missing upgrade-guide section" "no {#v090-upgrade} section"
  echo "  ok: refused: no such section in the upgrade guide"

  # The page in this tree belongs to the release its highlights name: they change together.
  local root="$HERE/.." hl="$HERE/../.github/release-highlights.json"
  out="$(check_page "$(jq -r .version "$hl")" "$(jq -r .breaking "$hl")" "$root/.github/release-page.md")"
  [ -z "$out" ] || fail ".github/release-page.md does not fit .github/release-highlights.json: $out"
  echo "  ok: this tree's page fits its highlights"
  echo "==> build-release-notes self-test passed"
}

if [ "${1:-}" = "--self-test" ]; then self_test; exit 0; fi
TAG="${1:?usage: build-release-notes.sh <tag>}"
# One guard, two callers: the highlights' own rules live in that script.
"$HERE/check-release-highlights.sh" "$TAG" > /dev/null
build "$HERE/.." "$TAG"
