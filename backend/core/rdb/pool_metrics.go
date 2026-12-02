// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"database/sql"
	"fmt"
	"sort"
	"sync"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// Pool label values. A service's own database is "primary"; each shard database opened from
// configuration is "shard-<group>"; a connection to a database another service owns is
// "guest-<name>". The label is always present, even on a service with one pool, so a query
// written against one service reads every other one unchanged.
const (
	poolLabelPrimary = "primary"
	poolLabelShard   = "shard-%d"
	poolLabelGuest   = "guest-%s"
)

// Source keys: what a pool source is registered under. A source registered again under the
// same key replaces the one before it, so a second manager on one microservice (a test, or a
// re-initialization) reports its own pools in place of the first's rather than beside them,
// which would collide on the pool label.
const (
	poolSourceManager = "manager"
	poolSourceGuest   = "guest:%s"
)

// namedPool is one database/sql pool and the label it is reported under.
type namedPool struct {
	label string
	db    *sql.DB
}

// poolSource lists the pools to report. It is called on every scrape, so it returns the pools
// as they are NOW: a guest that has not connected yet, or has closed, returns nothing.
type poolSource func() []namedPool

// poolStatsCollector reports database/sql's own pool statistics for every pool a microservice
// holds, read at scrape time from sql.DB.Stats.
//
// 🔴 IT READS THE STATISTICS ON EVERY SCRAPE AND HOLDS NONE. There is no polling goroutine
// and no cached snapshot: a snapshot taken when the pool was registered would report an idle
// pool forever, which is exactly the blindness this exists to remove. sql.DB.Stats takes the
// pool's own mutex for the length of a field copy, and a caller WAITING for a connection does
// not hold that mutex while it waits, so a scrape of a pool that every caller is queued on
// still answers at once.
//
// There is ONE collector per registry, not one per pool. Two collectors describing the same
// metric names cannot both be registered, so the first manager or guest to register installs
// it and every later one adds a source to it (see addPoolSource).
//
// The cumulative fields of sql.DBStats (WaitCount, WaitDuration, MaxIdleClosed,
// MaxLifetimeClosed) are exported as counters: they only rise for the life of a pool. A pool
// replaced by a new one (a new manager) restarts them from zero, which rate() already reads
// as a counter reset.
type poolStatsCollector struct {
	mu      sync.Mutex
	sources map[string]poolSource

	maxOpen, open, inUse, idle       *prometheus.Desc
	waitCount, waitSeconds           *prometheus.Desc
	closedMaxIdle, closedMaxLifetime *prometheus.Desc
}

func newPoolStatsCollector(namespace, subsystem string) *poolStatsCollector {
	desc := func(name, help string) *prometheus.Desc {
		return prometheus.NewDesc(prometheus.BuildFQName(namespace, subsystem, name), help,
			[]string{"pool"}, nil)
	}
	return &poolStatsCollector{
		sources: map[string]poolSource{},
		maxOpen: desc("db_pool_max_open_connections",
			"The most connections this pool may hold open at once."),
		open: desc("db_pool_open_connections",
			"Connections this pool holds open, in use and idle together."),
		inUse: desc("db_pool_in_use_connections",
			"Connections this pool has handed out and not yet had back. Equal to "+
				"db_pool_max_open_connections means the next caller waits."),
		idle: desc("db_pool_idle_connections",
			"Open connections this pool is holding with no caller."),
		waitCount: desc("db_pool_wait_count_total",
			"Times a caller had to wait for a connection because the pool was at its limit."),
		waitSeconds: desc("db_pool_wait_duration_seconds_total",
			"Total time callers spent waiting for a connection from this pool. Its rate is the "+
				"average number of callers waiting at once."),
		closedMaxIdle: desc("db_pool_closed_max_idle_total",
			"Connections closed because the pool already held as many idle connections as it may."),
		closedMaxLifetime: desc("db_pool_closed_max_lifetime_total",
			"Connections closed because they reached the pool's maximum connection lifetime."),
	}
}

// Describe implements prometheus.Collector.
func (c *poolStatsCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{c.maxOpen, c.open, c.inUse, c.idle,
		c.waitCount, c.waitSeconds, c.closedMaxIdle, c.closedMaxLifetime} {
		ch <- d
	}
}

// Collect implements prometheus.Collector.
func (c *poolStatsCollector) Collect(ch chan<- prometheus.Metric) {
	for _, p := range c.pools() {
		s := p.db.Stats()
		gauge := func(d *prometheus.Desc, v float64) {
			ch <- prometheus.MustNewConstMetric(d, prometheus.GaugeValue, v, p.label)
		}
		counter := func(d *prometheus.Desc, v float64) {
			ch <- prometheus.MustNewConstMetric(d, prometheus.CounterValue, v, p.label)
		}
		gauge(c.maxOpen, float64(s.MaxOpenConnections))
		gauge(c.open, float64(s.OpenConnections))
		gauge(c.inUse, float64(s.InUse))
		gauge(c.idle, float64(s.Idle))
		counter(c.waitCount, float64(s.WaitCount))
		counter(c.waitSeconds, s.WaitDuration.Seconds())
		counter(c.closedMaxIdle, float64(s.MaxIdleClosed))
		counter(c.closedMaxLifetime, float64(s.MaxLifetimeClosed))
	}
}

// pools resolves every source, in source-key order so the output is stable. A label that two
// sources both claim is reported once (the first), since a second sample with the same name
// and labels would fail the whole scrape rather than just this metric.
func (c *poolStatsCollector) pools() []namedPool {
	c.mu.Lock()
	keys := make([]string, 0, len(c.sources))
	for k := range c.sources {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	sources := make([]poolSource, len(keys))
	for i, k := range keys {
		sources[i] = c.sources[k]
	}
	c.mu.Unlock()

	var out []namedPool
	seen := map[string]bool{}
	for _, src := range sources {
		for _, p := range src() {
			if p.db == nil || seen[p.label] {
				continue
			}
			seen[p.label] = true
			out = append(out, p)
		}
	}
	return out
}

func (c *poolStatsCollector) setSource(key string, src poolSource) {
	c.mu.Lock()
	c.sources[key] = src
	c.mu.Unlock()
}

// addPoolSource puts src on the pool collector of ms's registry, installing the collector if
// this is the first source. A microservice with no registry (one built as a struct literal,
// as tests build them) gets nothing, and a registry that refuses the collector for any reason
// other than already holding one is logged: an instrument is never worth failing a start for.
func addPoolSource(ms *core.Microservice, key string, src poolSource) {
	if ms == nil {
		return
	}
	reg := ms.MetricsRegisterer()
	if reg == nil {
		return
	}
	c := newPoolStatsCollector(core.METRICS_NAMESPACE, ms.MetricsSubsystem())
	if err := reg.Register(c); err != nil {
		are, ok := err.(prometheus.AlreadyRegisteredError)
		if !ok {
			log.Warn().Err(err).Msg("Unable to register database pool metrics.")
			return
		}
		existing, ok := are.ExistingCollector.(*poolStatsCollector)
		if !ok {
			log.Warn().Err(err).Msg("Database pool metrics collide with another collector.")
			return
		}
		c = existing
	}
	c.setSource(key, src)
}

// sqlDBOf is the database/sql pool under a gorm handle, or nil when it has none.
func sqlDBOf(db *gorm.DB) *sql.DB {
	if db == nil {
		return nil
	}
	sqldb, err := db.DB()
	if err != nil {
		return nil
	}
	return sqldb
}

// registerPoolMetrics reports this manager's pools: its own database and every shard database
// it opened. It is called once the pools exist, at the end of initializePostgres, which every
// mode (owner, verify-only and the migration job) passes through.
func (rdb *RdbManager) registerPoolMetrics() {
	addPoolSource(rdb.Microservice, poolSourceManager, rdb.poolsNow)
}

// poolsNow lists the manager's pools. Database and shardHandles are written once, during
// initialization and before this is registered, so reading them here needs no lock.
func (rdb *RdbManager) poolsNow() []namedPool {
	out := []namedPool{{label: poolLabelPrimary, db: sqlDBOf(rdb.Database)}}
	for _, g := range rdb.ConfiguredShardGroups() {
		out = append(out, namedPool{label: fmt.Sprintf(poolLabelShard, g), db: sqlDBOf(rdb.shardHandles[g])})
	}
	return out
}

// registerPoolMetrics reports the guest's pool while it is connected. It is called from
// Initialize, which opens nothing, so until the first Connect (and after Close) the guest
// reports no series at all rather than a pool of zeroes.
func (g *Guest) registerPoolMetrics() {
	addPoolSource(g.microservice, fmt.Sprintf(poolSourceGuest, g.name), g.poolsNow)
}

// poolsNow reads the published handle under mu alone. It must never take connectMu: a
// connection attempt holds that through dial and ping, and a scrape that waited on it would
// withhold every other pool's series with it.
func (g *Guest) poolsNow() []namedPool {
	g.mu.Lock()
	db := g.database
	g.mu.Unlock()
	if db == nil {
		return nil
	}
	return []namedPool{{label: fmt.Sprintf(poolLabelGuest, g.name), db: sqlDBOf(db)}}
}
