// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ticket

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// ExternalKey pins the first alarm cycle, even after restore. A known zero
// epoch is the first incarnation. UnixMicro matches the stored cycle precision.
func ExternalKey(instance, tenant string, incarnation rdb.TenantIncarnation, alarm string, raised time.Time) (string, error) {
	if instance == "" || tenant == "" || !incarnation.Known || alarm == "" || raised.IsZero() {
		return "", errors.New("ticket: incomplete cycle identity")
	}
	// The ordered JSON array frames even names containing delimiters.
	raw, err := json.Marshal([]any{instance, tenant, incarnation.Epoch.UnixMicro(), alarm, raised.UnixMicro()})
	if err != nil {
		return "", errors.New("ticket: invalid cycle identity")
	}
	sum := sha256.Sum256(raw)
	return "dc1-" + hex.EncodeToString(sum[:20]), nil
}
