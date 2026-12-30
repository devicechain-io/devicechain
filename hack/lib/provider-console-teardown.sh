# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
#
# Creation and teardown of the rig's private work directory. The directory is
# created by the rig (mkdir fails if it exists) and carries a marker; teardown
# removes ONLY entries whose names the rig itself creates, never follows a
# symbolic link, and leaves (and names) anything else instead of deleting it.

provider_marker=.provider-console-rig

# Top-level names the rig and the tools it runs with HOME=$rig_tmp create.
provider_owned_name() {
  case "$1" in
    "$provider_marker"|cluster|node|dcctl|kind.yaml|gateway.yaml|up|kubeconfig|kubeconfig.??????) ;;
    mutant.go|overlay.json|check|mutant|clean.json|control.json|clean.plan|control.plan) ;;
    clean.realm|control.realm|verdict.json|companion.json|private.log|started|instance-passphrase) ;;
    provider-pki|db-clean|db-control|ordinary.crt|body|target|adoption|passphrase|temporary) ;;
    password|pins|seed|abort-seed|ca.crt|ca.key|ca.srl|san.ext|tls.crt|tls.csr|tls.key|provider.escrow|recovery|abort-recovery) ;;
    .cache|.config|.docker|.kube|.local|.npm|.pki|.devicechain|.terraform|.terraform.d) ;;
    *) return 1 ;;
  esac
}

provider_claim_tmp() {
  local dir="$1"
  mkdir -m 700 -- "$dir" || return 1
  ( set -o noclobber; printf '%s\n' "$(openssl rand -hex 16)" >"$dir/$provider_marker" )
}

provider_tmp_is_ours() {
  local dir="$1"
  [[ -d $dir && ! -L $dir && -O $dir && "$(stat -c %a "$dir")" == 700 ]] &&
    [[ -f "$dir/$provider_marker" && ! -L "$dir/$provider_marker" ]]
}

# provider_remove_tmp <dir>: delete what the rig created, report what it did not.
provider_remove_tmp() {
  local dir="$1" entry name left=()
  provider_tmp_is_ours "$dir" || { echo "provider-console: $dir is not the rig's work directory; leaving it" >&2; return 1; }
  for entry in "$dir"/* "$dir"/.[!.]* "$dir"/..?*; do
    [[ -e $entry || -L $entry ]] || continue
    name=${entry##*/}
    if [[ $name != "$provider_marker" ]] && provider_owned_name "$name"; then
      # rm never follows a link: a link is unlinked, not its target.
      rm -rf --one-file-system -- "$entry"
    elif [[ $name != "$provider_marker" ]]; then
      left+=("$name")
    fi
  done
  if ((${#left[@]})); then
    echo "provider-console: left in place (not created by the rig): ${left[*]}" >&2
    return 1
  fi
  rm -f -- "$dir/$provider_marker"
  rmdir -- "$dir"
}

# provider_write_kubeconfig <path> <cluster>: write through a new file and rename
# it over the target, so a link planted at the target is replaced, never followed.
provider_write_kubeconfig() {
  local target="$1" tmp
  tmp=$(mktemp "$target.XXXXXX")
  if ! kind get kubeconfig --name "$2" >"$tmp"; then rm -f -- "$tmp"; return 1; fi
  mv -fT -- "$tmp" "$target"
}
