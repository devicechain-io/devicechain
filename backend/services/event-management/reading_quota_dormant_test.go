// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestQuotaMountsAreIgnoredWithoutReplayActivation(t *testing.T) {
	previous := Microservice
	t.Cleanup(func() { Microservice = previous })
	Microservice = &core.Microservice{InstanceId: "test"}
	Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
	t.Setenv("DC_REPLAY_WRITER_ROLLOUT", "Recreate")
	t.Setenv("DC_READING_QUOTA_LISTEN", "127.0.0.1:0")
	t.Setenv("DC_READING_QUOTA_AUTHORITY_DIR", t.TempDir())

	require.NoError(t, configureReadingQuota(nil))
	require.NoError(t, startReadingQuota())
	require.Nil(t, readingQuotaServer)
}

type quotaShutdownListener struct {
	net.Listener
	accepting chan struct{}
}

func (l quotaShutdownListener) Accept() (net.Conn, error) {
	close(l.accepting)
	return l.Listener.Accept()
}

func (l quotaShutdownListener) Close() error {
	_ = l.Listener.Close()
	return errors.New("quota listener close failed")
}

func TestQuotaShutdownFailureDoesNotSkipReplayShutdown(t *testing.T) {
	previousServer, previousStop, previousDone := readingQuotaServer, stopFailedReplay, failedReplayDone
	t.Cleanup(func() {
		readingQuotaServer, stopFailedReplay, failedReplayDone = previousServer, previousStop, previousDone
	})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	accepting := make(chan struct{})
	server := &http.Server{}
	readingQuotaServer = server
	go func() { _ = server.Serve(quotaShutdownListener{Listener: listener, accepting: accepting}) }()
	<-accepting
	stopped := false
	stopFailedReplay = func() { stopped = true }
	failedReplayDone = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_ = beforeMicroserviceStopped(ctx)
	require.True(t, stopped)
}
