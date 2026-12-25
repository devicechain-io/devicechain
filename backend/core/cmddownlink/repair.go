// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmddownlink

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// SparkplugRepair names one automatic NCMD. Challenge is fresh even if
// two probes encode identical payloads within one millisecond.
type SparkplugRepair struct {
	Tenant      string `json:"tenant"`
	Source      string `json:"source"`
	Session     string `json:"session"`
	Topic       string `json:"topic"`
	PayloadHash string `json:"payloadHash"`
	Challenge   string `json:"challenge"`
}

func (r SparkplugRepair) Binding() string {
	b, _ := json.Marshal(r)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

const RepairMutation = `mutation($repair: SparkplugRepairInput!) {
 authorizeSparkplugRepair(repair: $repair)
}`
