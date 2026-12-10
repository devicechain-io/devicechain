// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"crypto/sha256"
	"encoding/base64"
)

// IdentityIncarnation names one incarnation of an identity: the identity as it stands between
// two rotations of its session epoch. A delete and re-create of the same sign-in name, a
// password set or reset, a second factor enrolled, reset or removed, a disable and an
// administrator's "sign out everywhere" each start a new incarnation; a person signing out does
// not. It is derived from the epoch rather than being the epoch, so the value a caller stores is
// not one a token carries ("sep"). An empty epoch names no incarnation.
//
// user-management answers it from the stored epoch (principal standing); a service that admits
// an identity token of its own issuer derives it from the token's signed "sep" claim. Both must
// produce the same value, which is why there is exactly one derivation and it lives here.
func IdentityIncarnation(epoch SessionEpoch) string {
	if epoch == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("devicechain identity incarnation v1|" + string(epoch)))
	return "inc1." + base64.RawURLEncoding.EncodeToString(sum[:])
}
