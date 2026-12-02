// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// How large does a service's connection pool have to be? A measurement against a REAL
// PostgreSQL, through pools opened the way a service opens one (ExecuteInitialize, so the
// size under test is the one applyPoolSizing set), at a FIXED offered load, with every
// cell's stored rows reconciled against what it accepted. It changes no default: it exists
// so the default is argued from numbers.
//
// It is a benchmark so that hack/integration-tests.sh lists it as a measurement rig rather
// than running it, and it also needs DC_POOL_SIZING=1, so a stray -bench . does not start
// a half-hour run. One measurement per invocation, so -benchtime=1x
// (hack/pool-sizing-measure.sh starts the server and does this for you):
//
//	DC_POOL_SIZING=1 DC_IT_PGPORT=$PORT DC_PS_SET_DB_CPUS='docker update --cpus %s NAME' \
//	  go test -tags integration -run '^$' -bench BenchmarkPoolSizingMatrix -benchtime=1x \
//	  -count=1 -timeout 0 -v -p 1 ./rdb/
//
// WHY HERE AND NOT ON A WHOLE INSTANCE. The release load gate drives an instance from
// outside, as a device, and a service exports no pool statistics: how long a caller queued
// for a connection can only be read inside the process that owns the pool. So the pool is
// driven here, in process, by a load with the shape a service puts on it, and the gate's
// correctness rule comes along: what was accepted is what is stored, checked per device.
//
// THE LOAD on each pod (a pod is one pool; two pods are a rollout's overlap, each with a
// pool of the full size against the one server, sharing the same total load):
//
//   - writers: a fixed number of workers, each holding one connection for the whole of a
//     transaction that inserts a batch of events and upserts their devices' latest state,
//     the shape of the event store's and the state projection's writers;
//   - readers: API-style reads arriving on a clock with no concurrency limit of their own,
//     each taking a connection per statement (a state lookup, then a device's newest
//     events), so they compete with the writers for whatever the pool has left.
//
// Both are scheduled by the clock, not by completions: work that cannot get a connection
// queues, which shows as pool waits, as latency (measured from the schedule, so the queue
// is inside it) and as a backlog, where a closed loop would have quietly offered less.
//
// THE MATRIX: pool size x load profile (nominal, heavy) x pods (1, 2) with the server at
// its full CPU limit, then pool size x pods at the nominal profile with the server
// CPU-constrained. A fresh database per cell.
//
// THE CONTROLS. A check is worth nothing until it has been shown to fail, so the run
// judges itself and FAILS when a control does not hold:
//
//  1. a deliberately undersized pool must show waits and visible queueing against the
//     reference cell (default pool, nominal load, one pod, full CPU);
//  2. the reference cell on the CPU-constrained server must be throttled and must lose its
//     tail or its load;
//  3. the reference cell runs again last and must agree with the first;
//  4. the correctness check must fail when one stored row is deleted beneath it.
//
// The server's CPU limit is changed by the command in DC_PS_SET_DB_CPUS (%s is the limit)
// and READ BACK from the server's own control group, as is its CPU use, so a limit that
// did not take is a failed run rather than a mislabelled row. That needs the server in a
// cgroup-v2 container and a superuser login.
//
// CALIBRATE BEFORE TRUSTING A RUN. The defaults are a load shape, not an operating point.
// The nominal load must sit well inside what the full-size server carries and near what
// the constrained one carries, because a pool size only matters to a server that has
// little to spare; if control 2 fails, lower DC_PS_DB_CPUS_CONSTRAINED or raise
// DC_PS_RATE. The heavy load must stay inside what the full-size server carries. Run a
// few cells with DC_PS_CELLS first. The defaults were calibrated on a 16-core host whose
// server used about 1.3 cores for the nominal load and saturated 8 near 78,000 events/s.
//
// Knobs (defaults in brackets): DC_PS_SECONDS per cell [60], DC_PS_WARM seconds before the
// window [5], DC_PS_DEVICES [6400], DC_PS_BATCH [64], DC_PS_POOLS [5,10,20,40],
// DC_PS_UNDERSIZED [2], DC_PS_WRITERS [10], DC_PS_RATE events/s [20000], DC_PS_READS
// reads/s [500], DC_PS_HEAVY_WRITERS [16], DC_PS_HEAVY_RATE [50000], DC_PS_HEAVY_READS
// [3000], DC_PS_DB_CPUS [8], DC_PS_DB_CPUS_CONSTRAINED [1.5], DC_PS_CELLS (a regular
// expression over cell names; a control is judged only when every cell it reads has run),
// DC_PS_OUT (a file that receives the markdown report as well).
package rdb

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	_ "github.com/jackc/pgx/v5/stdlib"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
)

const (
	psArea = "poolsizing"
	// psMaxReadsInFlight bounds the harness, not the service: past it a read is shed and
	// the cell is marked as not having carried its load.
	psMaxReadsInFlight = 8192
	psDrainTimeout     = 60 * time.Second

	psInsertEvents = `INSERT INTO ps_events (device_id, seq, occurred_at, value, payload) ` +
		`SELECT unnest($1::int8[]), unnest($2::int8[]), now(), unnest($3::float8[]), $4 ON CONFLICT DO NOTHING`
	psUpsertStates = `INSERT INTO ps_states AS s (device_id, last_seq, value, updated_at) ` +
		`SELECT unnest($1::int8[]), unnest($2::int8[]), unnest($3::float8[]), now() ` +
		`ON CONFLICT (device_id) DO UPDATE SET last_seq = excluded.last_seq, value = excluded.value, updated_at = excluded.updated_at ` +
		`WHERE s.last_seq < excluded.last_seq`
	psReadState  = `SELECT last_seq, value FROM ps_states WHERE device_id = $1`
	psReadEvents = `SELECT seq, value FROM ps_events WHERE device_id = $1 ORDER BY seq DESC LIMIT 20`
)

type psKnobs struct {
	seconds, warm, devices, batch int
	pools                         []int
	undersized                    int
	writers, rate, reads          int
	heavyWriters, heavyRate       int
	heavyReads                    int
	cpus, constrained             float64
}

func psEnvInt(tb testing.TB, name string, def int) int {
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		tb.Fatalf("%s must be a positive integer, got %q", name, raw)
	}
	return n
}

func psEnvFloat(tb testing.TB, name string, def float64) float64 {
	raw := os.Getenv(name)
	if raw == "" {
		return def
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f <= 0 {
		tb.Fatalf("%s must be a positive number, got %q", name, raw)
	}
	return f
}

func psReadKnobs(tb testing.TB) psKnobs {
	k := psKnobs{
		seconds: psEnvInt(tb, "DC_PS_SECONDS", 60), warm: psEnvInt(tb, "DC_PS_WARM", 5),
		devices: psEnvInt(tb, "DC_PS_DEVICES", 6400), batch: psEnvInt(tb, "DC_PS_BATCH", 64),
		undersized: psEnvInt(tb, "DC_PS_UNDERSIZED", 2),
		writers:    psEnvInt(tb, "DC_PS_WRITERS", 10), rate: psEnvInt(tb, "DC_PS_RATE", 20000),
		reads:        psEnvInt(tb, "DC_PS_READS", 500),
		heavyWriters: psEnvInt(tb, "DC_PS_HEAVY_WRITERS", 16), heavyRate: psEnvInt(tb, "DC_PS_HEAVY_RATE", 50000),
		heavyReads: psEnvInt(tb, "DC_PS_HEAVY_READS", 3000),
		cpus:       psEnvFloat(tb, "DC_PS_DB_CPUS", 8), constrained: psEnvFloat(tb, "DC_PS_DB_CPUS_CONSTRAINED", 1.5),
	}
	pools := os.Getenv("DC_PS_POOLS")
	if pools == "" {
		pools = "5,10,20,40"
	}
	for _, p := range strings.Split(pools, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n <= 0 {
			tb.Fatalf("DC_PS_POOLS must be a comma-separated list of positive integers, got %q", pools)
		}
		k.pools = append(k.pools, n)
	}
	// Every batch is one aligned block of devices in ascending order, so two transactions
	// never take the same rows in opposite orders.
	if k.devices%k.batch != 0 || k.devices < k.batch {
		tb.Fatalf("DC_PS_DEVICES (%d) must be a positive multiple of DC_PS_BATCH (%d)", k.devices, k.batch)
	}
	if k.constrained >= k.cpus {
		tb.Fatalf("DC_PS_DB_CPUS_CONSTRAINED (%v) must be below DC_PS_DB_CPUS (%v)", k.constrained, k.cpus)
	}
	return k
}

// psCells is the matrix and its controls, in running order: every full-CPU cell, then
// the constrained ones, then the repeat, so the server's limit moves twice.
func psCells(k psKnobs) ([]psCell, psPlan) {
	name := func(profile string, pool, pods int, cpus float64) string {
		return fmt.Sprintf("%s/pool%d/pods%d/cpu%s", profile, pool, pods, strconv.FormatFloat(cpus, 'f', -1, 64))
	}
	profile := func(p string) (writers, rate, reads int) {
		if p == psProfileHeavy {
			return k.heavyWriters, k.heavyRate, k.heavyReads
		}
		return k.writers, k.rate, k.reads
	}
	cell := func(role, p string, pool, pods int, cpus float64) psCell {
		w, rate, reads := profile(p)
		return psCell{Name: name(p, pool, pods, cpus), Role: role, Profile: p, Pool: pool, Pods: pods,
			Writers: w, Rate: rate, ReadRate: reads, DBCPUs: cpus}
	}
	var cells []psCell
	for _, pods := range []int{1, 2} {
		for _, p := range []string{psProfileNominal, psProfileHeavy} {
			for _, pool := range k.pools {
				cells = append(cells, cell(psRoleMatrix, p, pool, pods, k.cpus))
			}
		}
	}
	under := cell(psRoleUndersized, psProfileNominal, k.undersized, 1, k.cpus)
	under.Name = "undersized/" + under.Name
	cells = append(cells, under)
	for _, pods := range []int{1, 2} {
		for _, pool := range k.pools {
			cells = append(cells, cell(psRoleMatrix, psProfileNominal, pool, pods, k.constrained))
		}
	}
	rep := cell(psRoleRepeat, psProfileNominal, defaultMaxOpenConnections, 1, k.cpus)
	rep.Name = "repeat/" + rep.Name
	cells = append(cells, rep)
	return cells, psPlan{
		Reference:   name(psProfileNominal, defaultMaxOpenConnections, 1, k.cpus),
		Undersized:  under.Name,
		Constrained: name(psProfileNominal, defaultMaxOpenConnections, 1, k.constrained),
		Repeat:      rep.Name,
	}
}

// psServer is the harness's own connection to the server, apart from every measured pool.
type psServer struct {
	host string
	port int
	db   *sql.DB
}

func psOpenServer(tb testing.TB) *psServer {
	host, port := itServer(tb)
	dsn := fmt.Sprintf("postgres://postgres:postgres@%s:%d/postgres?sslmode=disable&connect_timeout=5", host, port)
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		tb.Fatalf("opening the monitor connection: %v", err)
	}
	db.SetMaxOpenConns(2)
	tb.Cleanup(func() { _ = db.Close() })
	return &psServer{host: host, port: port, db: db}
}

func (s *psServer) setting(tb testing.TB, name string) string {
	var v string
	if err := s.db.QueryRow("SELECT current_setting($1)", name).Scan(&v); err != nil {
		tb.Fatalf("reading the server's %s: %v", name, err)
	}
	return v
}

// psCPU is the server's control group at one instant.
type psCPU struct {
	limit         float64 // CPUs; 0 is no limit
	usageUsec     int64
	throttledUsec int64
}

// cpu reads the server's own control group through the server. A harness-side reading
// (the container runtime's) would describe whatever container the harness was pointed at;
// this one describes the processes that answered the queries.
func (s *psServer) cpu(tb testing.TB) psCPU {
	c, err := s.readCPU()
	if err != nil {
		tb.Fatal(err)
	}
	return c
}

// readCPU is cpu for a goroutine that may not fail the benchmark itself.
func (s *psServer) readCPU() (psCPU, error) {
	var limit, stat string
	err := s.db.QueryRow(`SELECT pg_read_file('/sys/fs/cgroup/cpu.max', 0, 256), pg_read_file('/sys/fs/cgroup/cpu.stat', 0, 8192)`).Scan(&limit, &stat)
	if err != nil {
		return psCPU{}, fmt.Errorf("reading the server's control group (needs a cgroup-v2 container and a superuser login): %w", err)
	}
	var c psCPU
	f := strings.Fields(limit)
	if len(f) != 2 {
		return psCPU{}, fmt.Errorf("unreadable cpu.max %q", limit)
	}
	if f[0] != "max" {
		quota, err1 := strconv.ParseFloat(f[0], 64)
		period, err2 := strconv.ParseFloat(f[1], 64)
		if err1 != nil || err2 != nil || period <= 0 {
			return psCPU{}, fmt.Errorf("unreadable cpu.max %q", limit)
		}
		c.limit = quota / period
	}
	seen := 0
	for _, line := range strings.Split(stat, "\n") {
		kv := strings.Fields(line)
		if len(kv) != 2 {
			continue
		}
		n, _ := strconv.ParseInt(kv[1], 10, 64)
		switch kv[0] {
		case "usage_usec":
			c.usageUsec = n
			seen++
		case "throttled_usec":
			c.throttledUsec = n
			seen++
		}
	}
	if seen != 2 {
		return psCPU{}, fmt.Errorf("cpu.stat carries no usage_usec and throttled_usec: %q", stat)
	}
	return c, nil
}

// ensureCPUs puts the server at the requested limit and proves it took.
func (s *psServer) ensureCPUs(tb testing.TB, want float64) {
	near := func(got float64) bool { d := got - want; return d < 0.01 && d > -0.01 }
	if near(s.cpu(tb).limit) {
		return
	}
	tmpl := os.Getenv("DC_PS_SET_DB_CPUS")
	if tmpl == "" {
		tb.Fatalf("the server runs at %.2f CPUs and the cell needs %.2f: set DC_PS_SET_DB_CPUS to the command that changes it (%%s is the limit)",
			s.cpu(tb).limit, want)
	}
	cmd := fmt.Sprintf(tmpl, strconv.FormatFloat(want, 'f', -1, 64))
	if out, err := exec.Command("sh", "-c", cmd).CombinedOutput(); err != nil {
		tb.Fatalf("%s: %v: %s", cmd, err, out)
	}
	if got := s.cpu(tb).limit; !near(got) {
		tb.Fatalf("after %q the server reports a limit of %.2f CPUs, not %.2f", cmd, got, want)
	}
}

func (s *psServer) dropDatabase(name string) error {
	_, err := s.db.Exec(fmt.Sprintf(`DROP DATABASE IF EXISTS "%s" WITH (FORCE)`, name))
	return err
}

// psOpenPod opens one pool the way a service does, sized by cfg through applyPoolSizing.
func psOpenPod(tb testing.TB, s *psServer, database string, pool int) *sql.DB {
	mgr := &RdbManager{
		Microservice:       &core.Microservice{InstanceId: database, FunctionalArea: psArea},
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{MaxOpenConnections: pool},
		Migrations: []*gormigrate.Migration{{
			ID: "20261201000000",
			Migrate: func(tx *gorm.DB) error {
				for _, ddl := range []string{
					`CREATE TABLE IF NOT EXISTS ps_events (device_id bigint NOT NULL, seq bigint NOT NULL, occurred_at timestamptz NOT NULL, value double precision NOT NULL, payload text NOT NULL, PRIMARY KEY (device_id, seq))`,
					`CREATE TABLE IF NOT EXISTS ps_states (device_id bigint PRIMARY KEY, last_seq bigint NOT NULL, value double precision NOT NULL, updated_at timestamptz NOT NULL)`,
				} {
					if err := tx.Exec(ddl).Error; err != nil {
						return err
					}
				}
				return nil
			},
		}},
		InstanceConfig: config.DatastoreConfiguration{
			Type: "postgres",
			Configuration: map[string]interface{}{
				"hostname": s.host, "port": s.port, "username": "postgres", "password": "postgres",
				"sslMode": "disable",
			},
		},
	}
	if err := mgr.ExecuteInitialize(context.Background()); err != nil {
		tb.Fatalf("initializing a pod on %s: %v", database, err)
	}
	sqldb, err := mgr.Database.DB()
	if err != nil {
		tb.Fatalf("reaching the pod's pool: %v", err)
	}
	return sqldb
}

type psBatch struct {
	block, seq int64
	due        time.Time
}

// psAccepted is what the harness was told is stored: per block of devices, the sequence
// numbers whose transaction committed.
type psAccepted struct {
	mu     sync.Mutex
	blocks []psBlock
}

type psBlock struct {
	count, sum, max int64
}

func (a *psAccepted) commit(block, seq int64) {
	a.mu.Lock()
	b := &a.blocks[block]
	b.count++
	b.sum += seq
	if seq > b.max {
		b.max = seq
	}
	a.mu.Unlock()
}

type psSamples struct {
	mu   sync.Mutex
	lats []time.Duration
	done int64 // completed before the window closed
}

func (s *psSamples) add(lat time.Duration, inWindow bool) {
	s.mu.Lock()
	s.lats = append(s.lats, lat)
	if inWindow {
		s.done++
	}
	s.mu.Unlock()
}

func (s *psSamples) summary() (p50, p99, top time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sort.Slice(s.lats, func(i, j int) bool { return s.lats[i] < s.lats[j] })
	return psPercentile(s.lats, 0.50), psPercentile(s.lats, 0.99), psPercentile(s.lats, 1)
}

// psReconcile is the load gate's rule on this schema: every device holds exactly the
// events whose transaction committed, and its state is at the newest of them. It returns
// how many devices disagree.
func psReconcile(ctx context.Context, db *sql.DB, k psKnobs, acc *psAccepted) (int, string, error) {
	type got struct{ count, sum, max, state int64 }
	stored := make(map[int64]*got, k.devices)
	rows, err := db.QueryContext(ctx, `SELECT device_id, count(*), sum(seq)::int8, max(seq) FROM ps_events GROUP BY device_id`)
	if err != nil {
		return 0, "", err
	}
	for rows.Next() {
		var d int64
		g := &got{}
		if err := rows.Scan(&d, &g.count, &g.sum, &g.max); err != nil {
			rows.Close()
			return 0, "", err
		}
		stored[d] = g
	}
	if err := rows.Close(); err != nil {
		return 0, "", err
	}
	rows, err = db.QueryContext(ctx, `SELECT device_id, last_seq FROM ps_states`)
	if err != nil {
		return 0, "", err
	}
	for rows.Next() {
		var d, last int64
		if err := rows.Scan(&d, &last); err != nil {
			rows.Close()
			return 0, "", err
		}
		g := stored[d]
		if g == nil {
			g = &got{}
			stored[d] = g
		}
		g.state = last
	}
	if err := rows.Close(); err != nil {
		return 0, "", err
	}
	bad, first := 0, ""
	for d := int64(0); d < int64(k.devices); d++ {
		want := acc.blocks[d/int64(k.batch)]
		g := stored[d]
		if g == nil {
			g = &got{}
		}
		if g.count != want.count || g.sum != want.sum || g.max != want.max || g.state != want.max {
			bad++
			if first == "" {
				first = fmt.Sprintf("device %d stores %d events (newest %d, state at %d), accepted %d (newest %d)",
					d, g.count, g.max, g.state, want.count, want.max)
			}
		}
		delete(stored, d)
	}
	if len(stored) > 0 {
		bad += len(stored)
		if first == "" {
			first = fmt.Sprintf("%d devices are stored that were never driven", len(stored))
		}
	}
	return bad, first, nil
}

// psRunCell drives one cell and measures it. oracle, when set, receives the outcome of
// deleting one stored row beneath the correctness check.
func psRunCell(b *testing.B, s *psServer, k psKnobs, c psCell, index int, oracle *psControl) psResult {
	ctx := context.Background()
	res := psResult{Cell: c}
	s.ensureCPUs(b, c.DBCPUs)

	database := fmt.Sprintf("rdbpoolsizing%02d", index)
	if err := s.dropDatabase(database); err != nil {
		b.Fatalf("dropping %s: %v", database, err)
	}
	if err := rdbtest.EnsureDatabase(ctx, s.host, s.port, "postgres", "postgres", database, ""); err != nil {
		b.Fatalf("creating %s: %v", database, err)
	}
	pods := make([]*sql.DB, c.Pods)
	for i := range pods {
		pods[i] = psOpenPod(b, s, database, c.Pool)
	}
	defer func() {
		for _, p := range pods {
			_ = p.Close()
		}
		if err := s.dropDatabase(database); err != nil {
			b.Errorf("dropping %s: %v", database, err)
		}
	}()
	for _, p := range pods {
		res.EffectivePools = append(res.EffectivePools, p.Stats().MaxOpenConnections)
	}

	blocks := int64(k.devices / k.batch)
	acc := &psAccepted{blocks: make([]psBlock, blocks)}
	batchRate := float64(c.Rate) / float64(k.batch)
	total := time.Duration(k.warm+k.seconds) * time.Second
	queues := make([]chan psBatch, c.Pods)
	for i := range queues {
		queues[i] = make(chan psBatch, int(batchRate*total.Seconds())+k.batch)
	}
	payload := strings.Repeat("x", 96)

	start := time.Now()
	windowStart := start.Add(time.Duration(k.warm) * time.Second)
	windowEnd := start.Add(total)
	inWindow := func(t time.Time) bool { return !t.Before(windowStart) && t.Before(windowEnd) }

	var errs, shed, readsInFlight atomic.Int64
	writes, reads := &psSamples{}, &psSamples{}
	var offeredBatches, offeredReads int64

	var writers sync.WaitGroup
	for pod := range pods {
		for w := 0; w < c.Writers; w++ {
			writers.Add(1)
			go func(db *sql.DB, queue chan psBatch) {
				defer writers.Done()
				devs := make([]int64, k.batch)
				seqs := make([]int64, k.batch)
				vals := make([]float64, k.batch)
				for bt := range queue {
					for i := range devs {
						devs[i] = bt.block*int64(k.batch) + int64(i)
						seqs[i] = bt.seq
						vals[i] = float64(bt.seq)
					}
					var err error
					for attempt := 0; attempt < 5; attempt++ {
						if err = psWrite(ctx, db, devs, seqs, vals, payload); err == nil {
							break
						}
						errs.Add(1)
					}
					if err != nil {
						continue // not accepted, so the reconciliation does not expect it
					}
					done := time.Now()
					acc.commit(bt.block, bt.seq)
					if inWindow(bt.due) {
						writes.add(done.Sub(bt.due), done.Before(windowEnd))
					}
				}
			}(pods[pod], queues[pod])
		}
	}

	// The window's statistics: deltas between two snapshots taken on the clock.
	var statsBefore, statsAfter []sql.DBStats
	var cpuBefore, cpuAfter psCPU
	var cpuErr error
	var inUseSum, inUseMax, podSamples, saturated, samples int64
	var srvMax, srvActiveSum, srvSamples int64
	var sampler sync.WaitGroup
	sampler.Add(2)
	go func() {
		defer sampler.Done()
		time.Sleep(time.Until(windowStart))
		for _, p := range pods {
			statsBefore = append(statsBefore, p.Stats())
		}
		if cpuBefore, cpuErr = s.readCPU(); cpuErr != nil {
			return
		}
		// Not a divisor or a multiple of the scheduler's 100 ms throttling period: a
		// sampler in step with it reads the same phase of every period and reports a
		// throttled server's pool as never full.
		tick := time.NewTicker(37 * time.Millisecond)
		defer tick.Stop()
		for now := range tick.C {
			if !now.Before(windowEnd) {
				break
			}
			inUse := 0
			for _, p := range pods {
				st := p.Stats()
				inUse += st.InUse
				podSamples++
				if st.InUse >= st.MaxOpenConnections {
					saturated++
				}
			}
			samples++
			inUseSum += int64(inUse)
			if int64(inUse) > inUseMax {
				inUseMax = int64(inUse)
			}
		}
		for _, p := range pods {
			statsAfter = append(statsAfter, p.Stats())
		}
		cpuAfter, cpuErr = s.readCPU()
	}()
	go func() {
		defer sampler.Done()
		time.Sleep(time.Until(windowStart))
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for now := range tick.C {
			if !now.Before(windowEnd) {
				return
			}
			var backends, active int64
			if err := s.db.QueryRow(`SELECT count(*), count(*) FILTER (WHERE state = 'active') FROM pg_stat_activity WHERE datname = $1`, database).Scan(&backends, &active); err != nil {
				continue
			}
			srvSamples++
			srvActiveSum += active
			if backends > srvMax {
				srvMax = backends
			}
		}
	}()

	// The open loop. Item i of a stream is due at start + i/rate, whatever has completed.
	var readers sync.WaitGroup
	var nextBatch, nextRead int64
	for {
		now := time.Now()
		if !now.Before(windowEnd) {
			break
		}
		elapsed := now.Sub(start).Seconds()
		for ; float64(nextBatch) < elapsed*batchRate; nextBatch++ {
			due := start.Add(time.Duration(float64(nextBatch) / batchRate * float64(time.Second)))
			if inWindow(due) {
				offeredBatches++
			}
			queues[nextBatch%int64(c.Pods)] <- psBatch{block: nextBatch % blocks, seq: nextBatch/blocks + 1, due: due}
		}
		for ; float64(nextRead) < elapsed*float64(c.ReadRate); nextRead++ {
			due := start.Add(time.Duration(float64(nextRead) / float64(c.ReadRate) * float64(time.Second)))
			counted := inWindow(due)
			if counted {
				offeredReads++
			}
			if readsInFlight.Load() >= psMaxReadsInFlight {
				if counted {
					shed.Add(1)
				}
				continue
			}
			readsInFlight.Add(1)
			readers.Add(1)
			go func(db *sql.DB, device int64) {
				defer readers.Done()
				defer readsInFlight.Add(-1)
				if err := psRead(ctx, db, device); err != nil {
					errs.Add(1)
					return
				}
				if counted {
					done := time.Now()
					reads.add(done.Sub(due), done.Before(windowEnd))
				}
			}(pods[nextRead%int64(c.Pods)], (nextRead*2654435761)%int64(k.devices))
		}
		time.Sleep(500 * time.Microsecond)
	}
	sampler.Wait()
	if cpuErr != nil {
		b.Fatalf("%s: %v", c.Name, cpuErr)
	}

	// Drain, so the latency of work still queued when the window closed is its real one
	// and the reconciliation sees a settled store.
	for _, q := range queues {
		close(q)
	}
	drained := make(chan struct{})
	go func() { writers.Wait(); readers.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-time.After(psDrainTimeout):
		b.Fatalf("%s: the load did not drain within %s of the window closing", c.Name, psDrainTimeout)
	}

	res.EffectiveDBCPUs = cpuBefore.limit
	res.Seconds = float64(k.seconds)
	res.OfferedEvents = offeredBatches * int64(k.batch)
	res.AchievedEvents = writes.done * int64(k.batch)
	res.BacklogEvents = res.OfferedEvents - res.AchievedEvents
	res.OfferedReads = offeredReads
	res.AchievedReads = reads.done
	res.ShedReads = shed.Load()
	res.Errors = errs.Load()
	res.WriteP50, res.WriteP99, res.WriteMax = writes.summary()
	res.ReadP50, res.ReadP99, res.ReadMax = reads.summary()
	for i := range statsBefore {
		res.WaitCount += statsAfter[i].WaitCount - statsBefore[i].WaitCount
		res.WaitDuration += statsAfter[i].WaitDuration - statsBefore[i].WaitDuration
	}
	if samples > 0 {
		res.InUseMean = float64(inUseSum) / float64(samples)
		res.SaturatedShare = float64(saturated) / float64(podSamples)
	}
	res.InUseMax = int(inUseMax)
	res.ServerBackendsMax = int(srvMax)
	if srvSamples > 0 {
		res.ServerActiveMean = float64(srvActiveSum) / float64(srvSamples)
	}
	res.DBCPUCores = float64(cpuAfter.usageUsec-cpuBefore.usageUsec) / 1e6 / res.Seconds
	res.ThrottledSeconds = float64(cpuAfter.throttledUsec-cpuBefore.throttledUsec) / 1e6

	bad, first, err := psReconcile(ctx, pods[0], k, acc)
	if err != nil {
		b.Fatalf("%s: reconciling: %v", c.Name, err)
	}
	res.Correct = bad == 0
	if bad > 0 {
		res.CorrectDetail = fmt.Sprintf("%d devices disagree, first: %s", bad, first)
	}

	if oracle != nil {
		oracle.Judged = true
		switch {
		case bad != 0:
			oracle.Detail = "the store did not reconcile before the row was deleted"
		default:
			if _, err := pods[0].ExecContext(ctx, `DELETE FROM ps_events WHERE (device_id, seq) IN (SELECT device_id, seq FROM ps_events ORDER BY device_id, seq LIMIT 1)`); err != nil {
				b.Fatalf("deleting a row for the correctness control: %v", err)
			}
			after, why, err := psReconcile(ctx, pods[0], k, acc)
			if err != nil {
				b.Fatalf("%s: reconciling after the delete: %v", c.Name, err)
			}
			oracle.Holds = after == 1
			oracle.Detail = fmt.Sprintf("one stored row deleted, devices reported: %d (%s)", after, why)
		}
	}
	return res
}

func psWrite(ctx context.Context, db *sql.DB, devs, seqs []int64, vals []float64, payload string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, psInsertEvents, devs, seqs, vals, payload); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.ExecContext(ctx, psUpsertStates, devs, seqs, vals); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func psRead(ctx context.Context, db *sql.DB, device int64) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var last int64
	var value float64
	if err := db.QueryRowContext(ctx, psReadState, device).Scan(&last, &value); err != nil && err != sql.ErrNoRows {
		return err
	}
	rows, err := db.QueryContext(ctx, psReadEvents, device)
	if err != nil {
		return err
	}
	for rows.Next() {
		if err := rows.Scan(&last, &value); err != nil {
			rows.Close()
			return err
		}
	}
	return rows.Close()
}

func BenchmarkPoolSizingMatrix(b *testing.B) {
	if os.Getenv("DC_POOL_SIZING") != "1" {
		b.Skip("set DC_POOL_SIZING=1 to run the pool-sizing measurement")
	}
	k := psReadKnobs(b)
	cells, plan := psCells(k)
	if raw := os.Getenv("DC_PS_CELLS"); raw != "" {
		re, err := regexp.Compile(raw)
		if err != nil {
			b.Fatalf("DC_PS_CELLS: %v", err)
		}
		var kept []psCell
		for _, c := range cells {
			if re.MatchString(c.Name) {
				kept = append(kept, c)
			}
		}
		cells = kept
	}
	if len(cells) == 0 {
		b.Fatal("DC_PS_CELLS matches no cell")
	}
	s := psOpenServer(b)
	settings := []string{
		"server: " + s.setting(b, "server_version") + ", max_connections " + s.setting(b, "max_connections") +
			", shared_buffers " + s.setting(b, "shared_buffers") + ", synchronous_commit " + s.setting(b, "synchronous_commit"),
		fmt.Sprintf("load generator: %d CPUs, GOMAXPROCS %d", runtime.NumCPU(), runtime.GOMAXPROCS(0)),
		fmt.Sprintf("window: %d s per cell after %d s of warm-up; %d devices, batches of %d events", k.seconds, k.warm, k.devices, k.batch),
		fmt.Sprintf("nominal: %d writers per pod, %d events/s and %d reads/s offered", k.writers, k.rate, k.reads),
		fmt.Sprintf("heavy: %d writers per pod, %d events/s and %d reads/s offered", k.heavyWriters, k.heavyRate, k.heavyReads),
		fmt.Sprintf("database CPU limit: %v, constrained %v (requested; the effective limit of every cell is in the table)", k.cpus, k.constrained),
		fmt.Sprintf("a cell carries its load at %.0f%% of both offered rates inside the window, with no error and no shed read", 100*psLoadFloor),
	}

	b.ResetTimer()
	var results []psResult
	oracle := psControl{Name: "the correctness check fails when a stored row is deleted"}
	for i, c := range cells {
		var o *psControl
		if c.Name == plan.Reference {
			o = &oracle
		}
		r := psRunCell(b, s, k, c, i, o)
		results = append(results, r)
		b.Logf("%-40s events %d/%d reads %d/%d waits %d (%.0f ms) write p99 %s read p99 %s cpu %.2f throttled %.1fs %s",
			c.Name, r.AchievedEvents, r.OfferedEvents, r.AchievedReads, r.OfferedReads, r.WaitCount,
			psMs(r.WaitDuration), psDur(r.WriteP99), psDur(r.ReadP99), r.DBCPUCores, r.ThrottledSeconds, psFlags(r))
	}
	b.StopTimer()
	// Leave the server as the next run expects to find it.
	s.ensureCPUs(b, k.cpus)

	controls := append(psJudgeControls(results, plan), oracle)
	report := psRender(settings, results, controls, psRecommend(results))
	b.Log("\n" + report)
	if out := os.Getenv("DC_PS_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(report), 0o644); err != nil {
			b.Errorf("writing %s: %v", out, err)
		}
	}
	for _, r := range results {
		if ok, why := r.settingsHonoured(); !ok {
			b.Errorf("%s did not run at its requested settings: %s", r.Cell.Name, why)
		}
		if !r.Correct {
			b.Errorf("%s stored something other than what it accepted: %s", r.Cell.Name, r.CorrectDetail)
		}
	}
	for _, c := range controls {
		if c.Judged && !c.Holds {
			b.Errorf("control %q does not hold: %s", c.Name, c.Detail)
		}
	}
}
