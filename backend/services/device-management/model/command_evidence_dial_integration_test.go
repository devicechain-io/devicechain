// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// slowDials stands between the service and PostgreSQL and, once told to, holds each NEW
// connection for delay before letting it through. Established connections are untouched.
// released is when the first held connection was let through.
func slowDials(t *testing.T) (delay *atomic.Int64, released *atomic.Pointer[time.Time]) {
	t.Helper()
	server := net.JoinHostPort(itEnv("DC_IT_PGHOST", "localhost"), itEnv("DC_IT_PGPORT", "5432"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	delay, released = &atomic.Int64{}, &atomic.Pointer[time.Time]{}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer client.Close()
				if held := time.Duration(delay.Load()); held > 0 {
					time.Sleep(held) // sleep-ok: the slow connect under test
					now := time.Now()
					released.CompareAndSwap(nil, &now)
				}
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
	return delay, released
}

// The evidence read has 250 ms. Connecting takes longer than that here, and is not part of it:
// the first read after a start, with no connection open yet, reaches the database, on a deadline
// no earlier than 250 ms after its connection was let through. What the read then answers
// depends on how busy the machine is, so it is not judged.
func TestFirstCommandEvidenceReadSurvivesASlowConnect(t *testing.T) {
	delay, released := slowDials(t)
	base, ctx, _ := controlPG(t)
	api := NewApi(base.RDB)
	t.Cleanup(func() { require.NoError(t, api.CloseCommandEvidence()) })
	group := api.RDB.EvidencePlacementOf(ctx).Group
	reader, err := api.commandEvidence.store(group, api.RDB.EvidenceStores()[group])
	require.NoError(t, err)
	var first sync.Once
	var deadline time.Time
	require.NoError(t, reader.Callback().Raw().Before("gorm:raw").Register("test:read_deadline",
		func(tx *gorm.DB) {
			first.Do(func() { deadline, _ = tx.Statement.Context.Deadline() })
		}))

	delay.Store(int64(600 * time.Millisecond))
	// An error is allowed: a loaded machine can overrun a statement's own budget.
	_, readErr := api.ControlAdmissionEvidenceFor(ctx, &ControlAdmissionRequest{
		DeviceTokens: []string{"d-arid"}, PointKey: "setpoint",
		IncludeCoverageEpoch: true, OriginClass: string(control.ClassSchedule), Kind: control.KindDirect,
	})
	require.NotNil(t, released.Load(), "premise: the read did not have to connect")
	require.False(t, deadline.IsZero(), "the read never reached the database: %v", readErr)
	require.False(t, deadline.Before(released.Load().Add(250*time.Millisecond)),
		"connecting was counted in the read's budget")
}
