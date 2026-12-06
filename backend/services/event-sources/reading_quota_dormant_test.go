// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestQuotaMountsAreIgnoredWithoutReplayActivation(t *testing.T) {
	previous := Microservice
	t.Cleanup(func() { Microservice = previous })
	Microservice = &core.Microservice{InstanceId: "test"}
	Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
	t.Setenv("DC_READING_QUOTA_ENDPOINT", "https://localhost")
	t.Setenv("DC_READING_QUOTA_CAPABILITIES_DIR", t.TempDir())

	require.NoError(t, loadReadingPublisher())
	require.Nil(t, readingPublisher)
}
