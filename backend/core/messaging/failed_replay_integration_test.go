// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package messaging

import (
	"testing"
	"time"

	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestIntegrationReplayFenceRequiresAFullBrokerLifetime(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	bucket := LockBucketName(manager.Microservice.InstanceId)
	_, err := manager.js.CreateKeyValue(&nats.KeyValueConfig{Bucket: bucket, TTL: 5 * time.Second})
	require.NoError(t, err)
	_, err = manager.NewReplayDeviceFence()
	require.ErrorContains(t, err, "replay lifecycle lock")
}
