#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail

operand_inputs_digest() {
  local checksum
  # Each staged entry carries its mode, blob ID and path. NUL terminators keep
  # paths unambiguous. A missing operand directory must fail the cache key step.
  checksum=$(git ls-files --error-unmatch --stage -z -- deploy/images/timescaledb/ | sha256sum) || return
  printf '%s\n' "${checksum%% *}"
}

if [[ ${1:-} != --self-test ]]; then
  operand_inputs_digest
  exit
fi

tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
cd "$tmp"
git init --quiet
operand=deploy/images/timescaledb
mkdir -p "$operand"

fail() { echo "PG17 operand cache key self-test failed: $*" >&2; exit 1; }

if operand_inputs_digest >/dev/null 2>&1; then
  fail 'missing inputs produced a digest'
fi

printf '#!/usr/bin/env bash\n' > "$operand/build.sh"
git add --chmod=+x -- "$operand/build.sh"
original=$(operand_inputs_digest)
[[ $original =~ ^[0-9a-f]{64}$ ]] || fail 'expected a SHA-256 digest'

printf 'unrelated\n' > unrelated.txt
git add -- unrelated.txt
unrelated=$(operand_inputs_digest)
[[ $unrelated == "$original" ]] || fail 'an unrelated tracked file changed the digest'

git update-index --chmod=-x -- "$operand/build.sh"
mode=$(operand_inputs_digest)
[[ $mode != "$original" ]] || fail 'an executable-bit change preserved the digest'

touch "$operand/empty"
git add -- "$operand/empty"
added=$(operand_inputs_digest)
[[ $added != "$mode" ]] || fail 'adding an empty tracked file preserved the digest'

git mv -- "$operand/empty" "$operand/renamed"
renamed=$(operand_inputs_digest)
[[ $renamed != "$added" ]] || fail 'renaming an empty tracked file preserved the digest'

printf 'content\n' > "$operand/renamed"
git add -- "$operand/renamed"
content=$(operand_inputs_digest)
[[ $content != "$renamed" ]] || fail 'a content change preserved the digest'

echo 'PG17 operand cache key self-test passed'
