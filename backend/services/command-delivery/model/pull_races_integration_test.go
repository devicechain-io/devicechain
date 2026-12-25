// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import "testing"

// TestPullAckRaceOnPostgres runs the acknowledgement race. An enforcing build takes the
// acknowledgement in a transaction, which the in-memory store cannot interleave with
// another writer, so there it is on hack/claims-enforced-tests.txt with this function.
func TestPullAckRaceOnPostgres(t *testing.T) {
	newPullStore = func(t *testing.T) *Api { return newPostgresApiOn(t, "dcpullackrace") }
	t.Cleanup(func() { newPullStore = newTestApi })
	t.Run("TestAcknowledgementLosingConditionalUpdate", TestAcknowledgementLosingConditionalUpdate)
}
