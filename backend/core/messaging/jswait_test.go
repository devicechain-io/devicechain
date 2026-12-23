// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// jetStreamTestWait is the request limit the JetStream contexts of this package's single-server
// tests use. The client's default is 5 s, which a loaded CI runner can exceed on a call that is
// only slow, not failed (TestADeployedServiceAcceptsANewerAdvisorySubjectList did). One value,
// one place.
//
// It is NOT used by tests that kill brokers or move leaders (cluster, outage and fail-closed
// tests): their polling loops are tuned to the default, because a call into a leaderless stream
// blocks for the whole limit and a longer one makes require.Eventually miss its own deadline
// (TestOneReplicaMovesTheLeaderToTheMajority did, with 30 s). A test that needs another limit
// passes its own nats.MaxWait, which wins over this one.
const jetStreamTestWait = 30 * time.Second

// testJetStream is nc.JetStream for single-server tests: the shared limit first, then the
// caller's options.
func testJetStream(nc *nats.Conn, opts ...nats.JSOpt) (nats.JetStreamContext, error) {
	return nc.JetStream(append([]nats.JSOpt{nats.MaxWait(jetStreamTestWait)}, opts...)...)
}

// withTestJetStreamWait gives a connected manager's own context the shared limit, for tests that
// call nmgr.js directly. Production code is untouched: only the test's manager changes.
func withTestJetStreamWait(t testing.TB, nmgr *NatsManager) *NatsManager {
	t.Helper()
	js, err := testJetStream(nmgr.nc)
	require.NoError(t, err)
	nmgr.js = js
	return nmgr
}
