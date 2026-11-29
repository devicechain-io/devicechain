// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// rejectedObservationDomain opens the preimage of every RejectedObservationDigest. An observation
// digest hashes lines that each begin with a positive decimal device id, or hashes the empty
// string for an empty target, so no observation preimage begins with a letter. The two digest
// spaces are therefore disjoint by construction: a rejected target can never present the digest
// of any real observation, and no two codes share a preimage because the code runs to the end.
const rejectedObservationDomain = "rejected-observation/1\n"

// RejectedObservationDigest stands in for the observation digest of a target device-management
// refused (a rejected: true answer, TARGET_TOO_LARGE included), which has no members and so no
// observation of its own. It is
//
//	"sha256:" + lowercase hex SHA-256 of "rejected-observation/1" LF <code>
//
// It is a well-formed digest, so InputsDigest accepts it, and it is a function of the refusal code
// alone: the same refusal skips the walk on the next evaluation, while a different refusal, or the
// target being accepted again, moves InputsDigest and records a plan. A target that exceeds the
// ceiling is not rejected; it uses the digest the seam returned for its members.
//
// code must be a code device-management could have sent: 1 to 48 bytes of A-Z, 0-9 and
// underscore. Anything else is an error, never a digest, because a malformed code stored as
// evidence could not be told apart from a real refusal. testdata/vectors_evaluation.json pins the
// format.
func RejectedObservationDigest(code string) (string, error) {
	if !validStatusCode(code) {
		return "", fmt.Errorf("rejected observation digest: rejection code %q is malformed", code)
	}
	sum := sha256.Sum256([]byte(rejectedObservationDomain + code))
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}
