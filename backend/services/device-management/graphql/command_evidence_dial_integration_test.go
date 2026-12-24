// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package graphql

import (
	"io"
	"net"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// slowDials stands between the service and PostgreSQL and, once told to, holds each NEW
// connection for delay before letting it through. Established connections are untouched.
func slowDials(t *testing.T) *atomic.Int64 {
	t.Helper()
	get := func(name, fallback string) string {
		if value := os.Getenv(name); value != "" {
			return value
		}
		return fallback
	}
	server := net.JoinHostPort(get("DC_IT_PGHOST", "localhost"), get("DC_IT_PGPORT", "5432"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	delay := &atomic.Int64{}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				time.Sleep(time.Duration(delay.Load())) // sleep-ok: the slow connect under test
				backend, err := net.Dial("tcp", server)
				if err != nil {
					return
				}
				defer backend.Close()
				go func() { _, _ = io.Copy(backend, client); _ = backend.Close() }()
				_, _ = io.Copy(client, backend)
			}()
		}
	}()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	t.Setenv("DC_IT_PGHOST", "127.0.0.1")
	t.Setenv("DC_IT_PGPORT", port)
	return delay
}

// The evidence read has 250 ms. Connecting takes longer than that here, and is not part of it:
// the first read after a start, with no connection open yet, still answers.
func TestFirstCommandEvidenceReadSurvivesASlowConnect(t *testing.T) {
	delay := slowDials(t)
	f := newControlHoldPG(t)
	t.Cleanup(func() { require.NoError(t, f.api.CloseCommandEvidence()) })
	r := admissionRig{api: f.api, tenant: f.tenant}
	delay.Store(int64(600 * time.Millisecond))
	got := serve(t, r.service(), `query($i: ControlAdmissionInput!) { commandControlEvidence(input: $i) {
		claimGeneration } }`, admissionVars([]string{"acme-pump"}, "setpoint", bySchedule))
	requireServed(t, got, "commandControlEvidence")
	require.Equal(t, "0", got.data["commandControlEvidence"].(map[string]any)["claimGeneration"])
}
