// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"net"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
)

const poolMetricPrefix = "devicechain_poolarea_db_pool_"

// poolMetricsService is a microservice with a registry attached, so what its managers
// register can be gathered.
func poolMetricsService(t *testing.T) (*core.Microservice, *prometheus.Registry) {
	t.Helper()
	reg := prometheus.NewRegistry()
	ms := &core.Microservice{FunctionalArea: "pool-area"}
	ms.UseMetricsRegistry(reg)
	return ms, reg
}

// poolSample is one gathered sample: its type and its value.
type poolSample struct {
	typ   dto.MetricType
	value float64
}

// gatherPools gathers reg and indexes every pool sample by metric suffix and pool label. A
// sample with no pool label is indexed under "" so a test can see it rather than miss it.
func gatherPools(t *testing.T, reg prometheus.Gatherer) map[string]map[string]poolSample {
	t.Helper()
	mfs, err := reg.Gather()
	require.NoError(t, err)
	out := map[string]map[string]poolSample{}
	for _, mf := range mfs {
		name := mf.GetName()
		if len(name) <= len(poolMetricPrefix) || name[:len(poolMetricPrefix)] != poolMetricPrefix {
			continue
		}
		suffix := name[len(poolMetricPrefix):]
		for _, m := range mf.GetMetric() {
			pool := ""
			for _, l := range m.GetLabel() {
				if l.GetName() == "pool" {
					pool = l.GetValue()
				}
			}
			v := m.GetGauge().GetValue()
			if mf.GetType() == dto.MetricType_COUNTER {
				v = m.GetCounter().GetValue()
			}
			if out[suffix] == nil {
				out[suffix] = map[string]poolSample{}
			}
			out[suffix][pool] = poolSample{typ: mf.GetType(), value: v}
		}
	}
	return out
}

var poolGauges = []string{"max_open_connections", "open_connections", "in_use_connections", "idle_connections"}
var poolCounters = []string{"wait_count_total", "wait_duration_seconds_total", "closed_max_idle_total", "closed_max_lifetime_total"}

// sqliteManager is a manager whose primary database is an in-memory sqlite pool limited to
// maxOpen connections.
func sqliteManager(t *testing.T, ms *core.Microservice, maxOpen int) (*RdbManager, *sql.DB) {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	sqldb, err := db.DB()
	require.NoError(t, err)
	sqldb.SetMaxOpenConns(maxOpen)
	return &RdbManager{Microservice: ms, Database: db}, sqldb
}

// Every metric is present for the pool, labelled with it, of the right type.
func TestPoolMetricsAreLabelledAndTyped(t *testing.T) {
	ms, reg := poolMetricsService(t)
	m, _ := sqliteManager(t, ms, 4)
	m.registerPoolMetrics()

	got := gatherPools(t, reg)
	for _, name := range poolGauges {
		s, ok := got[name][poolLabelPrimary]
		require.True(t, ok, "%s{pool=%q} missing; got %v", name, poolLabelPrimary, got[name])
		assert.Equal(t, dto.MetricType_GAUGE, s.typ, name)
	}
	for _, name := range poolCounters {
		s, ok := got[name][poolLabelPrimary]
		require.True(t, ok, "%s{pool=%q} missing; got %v", name, poolLabelPrimary, got[name])
		assert.Equal(t, dto.MetricType_COUNTER, s.typ, name)
	}
	for name, byPool := range got {
		_, unlabelled := byPool[""]
		assert.False(t, unlabelled, "%s carries a sample with no pool label", name)
	}
	assert.Equal(t, 4.0, got["max_open_connections"][poolLabelPrimary].value)
}

// The values are read at scrape time, from a pool that every caller is queued on, and the
// scrape does not queue behind them.
func TestPoolMetricsReadABusyPoolAtScrapeTime(t *testing.T) {
	ms, reg := poolMetricsService(t)
	m, sqldb := sqliteManager(t, ms, 1)
	// Registered BEFORE the pool is busy: a collector that read the statistics once, here,
	// would go on reporting an idle pool below.
	m.registerPoolMetrics()

	ctx := context.Background()
	held, err := sqldb.Conn(ctx)
	require.NoError(t, err)

	waiterCtx, cancelWaiter := context.WithCancel(ctx)
	defer cancelWaiter()
	waited := make(chan error, 1)
	go func() {
		c, err := sqldb.Conn(waiterCtx)
		if err == nil {
			err = c.Close()
		}
		waited <- err
	}()
	require.Eventually(t, func() bool { return sqldb.Stats().WaitCount == 1 }, 5*time.Second, 5*time.Millisecond,
		"the second caller never queued on the pool")

	scraped := make(chan map[string]map[string]poolSample, 1)
	go func() { scraped <- gatherPools(t, reg) }()
	var busy map[string]map[string]poolSample
	select {
	case busy = <-scraped:
	case <-time.After(5 * time.Second):
		t.Fatal("a scrape blocked behind a caller waiting on an exhausted pool")
	}
	assert.Equal(t, 1.0, busy["in_use_connections"][poolLabelPrimary].value)
	assert.Equal(t, 1.0, busy["open_connections"][poolLabelPrimary].value)
	assert.Equal(t, 0.0, busy["idle_connections"][poolLabelPrimary].value)
	assert.Equal(t, 1.0, busy["wait_count_total"][poolLabelPrimary].value)

	// Hold the connection long enough that the wait is measurable, then let the waiter in.
	time.Sleep(20 * time.Millisecond)
	require.NoError(t, held.Close())
	require.NoError(t, <-waited)

	after := gatherPools(t, reg)
	for _, name := range poolCounters {
		assert.GreaterOrEqual(t, after[name][poolLabelPrimary].value, busy[name][poolLabelPrimary].value,
			"%s went down between two scrapes", name)
	}
	assert.Equal(t, 1.0, after["wait_count_total"][poolLabelPrimary].value)
	assert.GreaterOrEqual(t, after["wait_duration_seconds_total"][poolLabelPrimary].value, 0.015,
		"the queued caller waited about 20ms, which the duration counter must show")
	assert.Equal(t, 0.0, after["in_use_connections"][poolLabelPrimary].value)
	assert.Equal(t, 1.0, after["idle_connections"][poolLabelPrimary].value)
}

// Every pool the manager holds is reported: its own and each configured shard.
func TestPoolMetricsReportEveryShard(t *testing.T) {
	ms, reg := poolMetricsService(t)
	m, _ := sqliteManager(t, ms, 3)
	shard := sqlitetest.OpenMemory(t, nil)
	shardDB, err := shard.DB()
	require.NoError(t, err)
	shardDB.SetMaxOpenConns(7)
	m.shardHandles = map[int]*gorm.DB{1: shard}
	m.registerPoolMetrics()

	got := gatherPools(t, reg)["max_open_connections"]
	assert.Equal(t, map[string]poolSample{
		poolLabelPrimary: {typ: dto.MetricType_GAUGE, value: 3},
		"shard-1":        {typ: dto.MetricType_GAUGE, value: 7},
	}, got)
}

// A second manager on one microservice neither panics nor collides with the first: it
// replaces the first's pools, so each pool label appears once and reads the newer pool.
func TestPoolMetricsTwoManagersOnOneService(t *testing.T) {
	ms, reg := poolMetricsService(t)
	first, _ := sqliteManager(t, ms, 3)
	second, _ := sqliteManager(t, ms, 9)
	require.NotPanics(t, func() {
		first.registerPoolMetrics()
		second.registerPoolMetrics()
	})
	got := gatherPools(t, reg)["max_open_connections"]
	assert.Equal(t, map[string]poolSample{poolLabelPrimary: {typ: dto.MetricType_GAUGE, value: 9}}, got)
}

// A guest reports its pool beside the manager's, under its own label, only while connected.
func TestPoolMetricsGuestReportsOnlyWhileConnected(t *testing.T) {
	ms, reg := poolMetricsService(t)
	m, _ := sqliteManager(t, ms, 3)
	m.registerPoolMetrics()

	g := NewGuest(ms, "tsdb", config.DatastoreConfiguration{Configuration: map[string]interface{}{
		"hostname": "localhost", "port": 5432, "username": "u", "password": "p", "sslMode": "disable",
	}}, config.MicroserviceDatastoreConfiguration{})
	require.NoError(t, g.Initialize(context.Background()))

	got := gatherPools(t, reg)["max_open_connections"]
	assert.Equal(t, []string{poolLabelPrimary}, keysOf(got), "a guest that never connected reports nothing")

	// Stand in for Connect: the label and the lifetime are what is under test, not the dial.
	guestDB := sqlitetest.OpenMemory(t, nil)
	sqldb, err := guestDB.DB()
	require.NoError(t, err)
	sqldb.SetMaxOpenConns(5)
	g.mu.Lock()
	g.database = guestDB
	g.mu.Unlock()

	got = gatherPools(t, reg)["max_open_connections"]
	assert.Equal(t, map[string]poolSample{
		poolLabelPrimary: {typ: dto.MetricType_GAUGE, value: 3},
		"guest-tsdb":     {typ: dto.MetricType_GAUGE, value: 5},
	}, got)

	g.mu.Lock()
	g.database = nil
	g.mu.Unlock()
	got = gatherPools(t, reg)["max_open_connections"]
	assert.Equal(t, []string{poolLabelPrimary}, keysOf(got), "a closed guest stops reporting")
}

// A guest whose connection attempt has stalled does not hold up the scrape: the primary pool
// is still reported, promptly, and the guest that has not connected reports nothing. The
// attempt is a real Connect against a listener that accepts and never answers, which is how a
// blackholed cluster looks from here.
func TestPoolMetricsDoNotWaitForAStalledGuestConnect(t *testing.T) {
	ms, reg := poolMetricsService(t)
	m, _ := sqliteManager(t, ms, 3)
	m.registerPoolMetrics()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			accepted <- c
		}
	}()

	g := NewGuest(ms, "tsdb", config.DatastoreConfiguration{Configuration: map[string]interface{}{
		"hostname": "127.0.0.1", "port": ln.Addr().(*net.TCPAddr).Port,
		"username": "u", "password": "p", "sslMode": "disable",
	}}, config.MicroserviceDatastoreConfiguration{})
	require.NoError(t, g.Initialize(context.Background()))

	ctx, cancel := context.WithCancel(context.Background())
	connected := make(chan error, 1)
	go func() { connected <- g.Connect(ctx) }()
	var conn net.Conn
	select {
	case conn = <-accepted:
	case err := <-connected:
		t.Fatalf("the connect attempt returned before it reached the listener: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the connect attempt never reached the listener")
	}
	// Release the attempt, and wait for it, however the test ends.
	t.Cleanup(func() {
		cancel()
		_ = conn.Close()
		_ = ln.Close()
		<-connected
	})

	type scrape struct {
		mfs []*dto.MetricFamily
		err error
	}
	gathered := make(chan scrape, 1)
	go func() {
		mfs, err := reg.Gather()
		gathered <- scrape{mfs, err}
	}()
	select {
	case sc := <-gathered:
		require.NoError(t, sc.err)
		got := gatherPools(t, prometheus.GathererFunc(func() ([]*dto.MetricFamily, error) { return sc.mfs, nil }))
		assert.Equal(t, map[string]poolSample{poolLabelPrimary: {typ: dto.MetricType_GAUGE, value: 3}},
			got["max_open_connections"], "the primary pool is reported and the unconnected guest is not")
	case <-time.After(2 * time.Second):
		t.Fatal("the scrape waited on a guest connection attempt")
	}
}

// A microservice with no registry, or no microservice at all, registers nothing and does
// not panic.
func TestPoolMetricsWithoutARegistry(t *testing.T) {
	m, _ := sqliteManager(t, &core.Microservice{FunctionalArea: "pool-area"}, 2)
	require.NotPanics(t, m.registerPoolMetrics)
	m.Microservice = nil
	require.NotPanics(t, m.registerPoolMetrics)
}

func keysOf(m map[string]poolSample) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
