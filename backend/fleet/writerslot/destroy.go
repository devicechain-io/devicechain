// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package writerslot

import (
	"testing"
	"time"
)

// WithFakeDestroy authorizes one operator request in the integration harness.
// Pin the reviewed tofurun/testdata/roots/fakecloud tree and its fake credential
// independently of the incoming run. A change to the fixture requires review.
func (c Config) WithFakeDestroy(clusterUID, requestID string, observed ObservedCluster, operator Actor, expiresAt time.Time) Config {
	if testing.Testing() {
		c.destroy = &fakeDestroy{
			clusterUID: clusterUID, requestID: requestID, observed: observed, operator: operator, expiresAt: expiresAt,
			moduleDigest: "e42e814fc5d321e1035123bfa047e8ba267aa5a5c66ed289cefe8fdfcca1a243",
			principal:    "fleet-destroy@example",
		}
	}
	return c
}
