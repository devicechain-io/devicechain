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

	"github.com/devicechain-io/dc-device-management/model"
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

// The evidence read has 250 ms, and each of its statements 100 ms. Connecting takes longer than
// that here, and is not part of it: the first read after a start, with no connection open yet,
// still answers. A loaded machine can overrun a statement's own budget, so a read that did not
// answer is tried again, each time from a new Api whose evidence pool has no connection yet:
// were connecting counted, none of them could answer.
func TestFirstCommandEvidenceReadSurvivesASlowConnect(t *testing.T) {
	const connect = 600 * time.Millisecond
	delay := slowDials(t)
	f := newControlHoldPG(t)
	delay.Store(int64(connect))
	for attempt := 1; attempt <= 5; attempt++ {
		api := model.NewApi(f.api.RDB)
		t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
		r := admissionRig{api: api, tenant: f.tenant}
		got := serve(t, r.service(), `query($i: ControlAdmissionInput!) { commandControlEvidence(input: $i) {
			claimGeneration } }`, admissionVars([]string{"acme-pump"}, "setpoint", bySchedule))
		requireServed(t, got, "commandControlEvidence")
		generation := got.data["commandControlEvidence"].(map[string]any)["claimGeneration"]
		if generation == "0" {
			return
		}
		t.Logf("attempt %d: the first read did not answer (claimGeneration %v)", attempt, generation)
	}
	require.FailNow(t, "no first read answered: connecting is counted in its budget, "+
		"or this machine is too slow to run the read within it")
}
