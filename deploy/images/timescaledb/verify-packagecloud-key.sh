#!/bin/sh
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -eu

# E7391C94080429FF is the packagecloud signing subkey. Pin its primary,
# as upstream docker-ha does, so the primary can authorize subkey rotation.
primary_fingerprint=1005FB68604CE9B8F6879CF759F18EDF47F24417

list_keys() {
    gpg --no-options --batch --with-colons --with-fingerprint --with-subkey-fingerprint --show-keys -- "$1"
}

verify_keyring() {
    # Check gpg's status before parsing. A partial listing from a failed
    # inspection is not evidence of a valid keyring.
    if ! listing="$(list_keys "$1")"; then
        echo "Could not inspect the TimescaleDB packagecloud keyring" >&2
        return 1
    fi

    # APT will trust this whole keyring. Require exactly one primary, and
    # compare only the fingerprint that follows its pub record.
    if ! printf '%s\n' "$listing" | awk -F: -v expected="$2" '
        $1 == "pub" || $1 == "sec" { primaries++ }
        $1 == "fpr" && previous == "pub" && $10 == expected { matches++ }
        { previous = $1 }
        END { exit !(primaries == 1 && matches == 1) }
    '; then
        echo "TimescaleDB packagecloud keyring must contain only the pinned primary fingerprint $2" >&2
        return 1
    fi
}

self_test() (
    GNUPGHOME="$(mktemp -d "${TMPDIR:-/tmp}/dc-timescale-key.XXXXXXXX")"
    export GNUPGHOME
    trap 'gpgconf --kill gpg-agent || :; rm -rf "$GNUPGHOME"' EXIT

    first='Timescale key fixture <timescale-fixture@example.invalid>'
    second='Other key fixture <other-fixture@example.invalid>'
    gpg --no-options --batch --pinentry-mode loopback --passphrase '' --quick-generate-key "$first" ed25519 cert 0
    gpg --no-options --batch --pinentry-mode loopback --passphrase '' --quick-generate-key "$second" ed25519 cert 0
    gpg --no-options --batch --export "$first" > "$GNUPGHOME/first.gpg"
    primary="$(list_keys "$GNUPGHOME/first.gpg" | awk -F: '$1 == "fpr" { print $10 }')"
    test -n "$primary"
    gpg --no-options --batch --pinentry-mode loopback --passphrase '' --quick-add-key "$primary" ed25519 sign 0
    gpg --no-options --batch --export "$first" > "$GNUPGHOME/first.gpg"
    gpg --no-options --batch --export "$second" > "$GNUPGHOME/second.gpg"
    gpg --no-options --batch --export "$first" "$second" > "$GNUPGHOME/both.gpg"
    test -s "$GNUPGHOME/second.gpg"
    printf 'invalid keyring\n' > "$GNUPGHOME/invalid.gpg"
    subkey="$(list_keys "$GNUPGHOME/first.gpg" | awk -F: '$1 == "fpr" && previous == "sub" { print $10 } { previous = $1 }')"
    test -n "$subkey"
    test "$primary" != "$subkey"

    verify_keyring "$GNUPGHOME/first.gpg" "$primary"
    echo 'ok: accepted the pinned primary with a signing subkey'
    expect_rejection() {
        if verify_keyring "$1" "$2" 2>/dev/null; then
            echo "FAIL: accepted $3" >&2
            return 1
        fi
        echo "ok: rejected $3"
    }
    expect_rejection "$GNUPGHOME/second.gpg" "$primary" 'a different primary'
    expect_rejection "$GNUPGHOME/first.gpg" "$subkey" 'a match on only the signing subkey'
    expect_rejection "$GNUPGHOME/both.gpg" "$primary" 'an extra primary alongside the pinned primary'
    expect_rejection "$GNUPGHOME/invalid.gpg" "$primary" 'an unreadable keyring'
    echo 'packagecloud signing key self-test: ok'
)

if [ "$#" -ne 1 ]; then
    echo "usage: $0 <keyring> | --self-test" >&2
    exit 2
fi
case "$1" in
    --self-test) self_test ;;
    *) verify_keyring "$1" "$primary_fingerprint" ;;
esac
