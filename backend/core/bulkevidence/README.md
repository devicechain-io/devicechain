<!--
Copyright The DeviceChain Authors
SPDX-License-Identifier: Apache-2.0
-->

# Bulk-change evidence v1

The v1 verifier is a pure Go library for the v1.13 Preview. It accepts a complete
file, an independently provisioned trust document, and the expected issuer and
tenant IDs. An expected change token is optional. The library authenticates
the issuer's point-in-time journal view, including any pending outcomes or human
resolutions.

## Evidence file

Start with the bytes `DC-BULK-EVIDENCE/1\n`. Write one canonical JSON object per
line, including exactly one LF after the trailer, then EOF. The records in
[schema.go](schema.go) define the wire field names and JSON types.

| Sequence | Record |
| --- | --- |
| 1 | One `header` for a `config.set` change over its frozen `DEVICE_LIST`, with `driverProtocol: 1` and dispatch state `DISPATCHED` or `ABORTED`. |
| 2 | `contract` records in strictly increasing version order, including the active version. |
| 3 | `target` records in consecutive ordinal order starting at 1, including refused, cancelled, and erased slots. |
| 4 | `event` records in stored journal ID order. Assign consecutive file-local `ref` values starting at 1. Use these values and target ordinals for references. |
| 5 | One `trailer` with `manifest` and `signature`. |

Use `ledger.Canonical` JSON. Object keys sort by UTF-8 bytes. Strings preserve
their Unicode code points and escape the JSON control characters as lowercase
`\u00xx`. Arrays retain order. Numbers are signed 64-bit decimal integers.
Timestamps are UTC with exactly nine fractional digits. Nullable keys are
always present with `null` when absent. A retained contract body's normalized
intent retains its original journal omissions so its digest can be reproduced.
Header intent flags are explicit. Set `unsettled` exactly when `evidenceState` is
`OPEN`. A redacted target carries a null token. A refused unresolved target
keeps its ordinal and reason with a null token. The schema includes normalized
configuration values and recorded actor names. Line images, per-line value
copies, raw reports, device IDs, free-text notes, and authentication material
have no fields.

The manifest covers counts for each body record type, byte count, and `sha256:`
followed by lowercase SHA-256 hex of the exact bytes from the magic through
the last body LF. Sign the ASCII bytes `DeviceChain bulk-change evidence v1`,
one NUL byte, and the canonical manifest with ordinary Ed25519. Encode the
64-byte signature in unpadded base64url. The verifier recomputes each retained
contract digest using the journal's contract digest normalization and checks
that the contract binds the recorded plan digest. The request and plan digests
are signed journal facts.

The verifier uses ceilings of 10,000 targets, 50,000 events, 1 MiB per record
excluding its LF, 128 MiB for the entire file, 16 JSON nesting levels, and
20 bytes per JSON number token. The proposed operational ceilings still await
the full-size export qualification.

## Trust document

Supply canonical JSON with an optional final LF, up to 1 MiB excluding that LF.
The top-level keys are `issuerId`, `keys`, and `version` with version `1`. Each key
record has `keyId`, `publicKey`, `activatedAt`, `retiredAt`, `revokedAt`, and
`compromised`. The public key is the 32 raw Ed25519 bytes in unpadded base64url.
Its ID is `sha256:` followed by lowercase SHA-256 hex of those bytes. Key IDs
are unique. A key with null activation is pending. The signing interval
includes activation and excludes retirement. A null retirement leaves the
interval open. Compromised and revoked keys fail regardless of signing time.
The verified result reports the SHA-256 of the canonical trust document so
auditors can identify the supplied trust history.
