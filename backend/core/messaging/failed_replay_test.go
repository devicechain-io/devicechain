// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/stretchr/testify/require"
)

func TestRecoverySourceSurvivesAnEnvelopeSplitAndNamesItsGeneration(t *testing.T) {
	gen := time.Unix(100, 0)
	original := Message{StreamSeq: 5, member: &memberInfo{index: 7}}
	copy := Message{StreamSeq: 15, Headers: map[string]string{HeaderRetry: RetryHeader(5, 7, 2)}}
	ApplyRetryHeader(&copy)
	source := ReplaySource(original, streams.InboundEvents, gen)
	require.Equal(t, source, ReplaySource(copy, streams.InboundEvents, gen))
	require.NotEqual(t, source, ReplaySource(copy, streams.InboundEvents, gen.Add(time.Second)))
	require.NotEqual(t, source, ReplaySource(copy, streams.IntegrationUplinks, gen))
	require.Empty(t, ReplaySource(copy, streams.InboundEvents, time.Time{}))
}
