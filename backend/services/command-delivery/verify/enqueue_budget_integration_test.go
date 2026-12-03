// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

// What control-admission evidence costs a command enqueue, measured.
//
// For a tenant with a live hold, command delivery normally makes one evidence request to
// device-management per single command and one per chunk of up to 500 distinct devices in a
// batch. Each round trip costs a few milliseconds in this harness. The Preview records evidence
// only.
//
// Only tenants that have never held a claim have an enqueue budget (+1 ms at single p99 and +5%
// at batch p50). The benchmark reports batch p99 and reports held-tenant latency separately.
// The short-circuit stamps validated devices from memory between refreshes
// (model/control_evidence_never_held.go). The benchmark also measures the never-held tenant with
// the short-circuit off as the reference for the controls.
//
// It is a Benchmark so that the tagged test run leaves it alone (hack/integration-tests.sh lists
// tagged benchmarks and does not run them), and it runs only when DC_IT_ENQUEUE_BUDGET_DM names
// the base URL of the device-management half, which another process serves
// (device-management/graphql/control_admission_budget_serve_integration_test.go: the real schema
// behind the real data-plane handler, over its own real PostgreSQL). hack/enqueue-budget-measure.sh
// starts both and does this for you:
//
//	DC_IT_ENQUEUE_BUDGET_DM=http://127.0.0.1:18080 DC_IT_PGPORT=$PORT go test -tags integration \
//	  -run '^$' -bench BenchmarkCommandEnqueueControlEvidenceBudget -benchtime=1x \
//	  -count=1 -timeout 0 -v ./verify/
//
// WHAT IS MEASURED. model.Api.CreateCommand and CreateCommandBatch on a real PostgreSQL through
// the real migration chain, with the production evidence reader (this package's
// ControlEvidenceReader over a real svcclient.Client: token mint, bearer, HTTP) wired or not
// wired, and nothing else that costs anything: no window gate, and an enqueue validator that
// answers in-process that every device exists (the short-circuit serves only devices the
// validator confirmed, and with none wired it would never engage). The validator is wired in
// every arm alike. So the difference between the arms is the evidence read and only that, and
// the baseline is LOWER than a production enqueue's, which pays the validator's round trip.
//
// The two processes share a host and talk over loopback. A cluster adds the pod-to-pod round
// trip on top of every number here.
//
// THE ARMS are interleaved, never run one after the other: each round runs a block with evidence
// off, a block with it on and a second block with it off, in an order that rotates by round, so
// drift in the server (table growth, checkpoints, autovacuum) lands on all three alike. After
// every block the tenant's commands are counted by what evidence they carry, then deleted.
//
// THE CONTROLS. A check is worth nothing until it has been shown to fail, so the run judges
// itself and FAILS when one does not hold:
//
//  1. the two evidence-off arms must agree (the difference between them is the noise floor every
//     other number is read against);
//  2. a 5 ms delay planted in device-management must show up as about 5 ms;
//  3. a slow device-management may cost a caller with a deadline at most a quarter of what the
//     caller had left, and a caller with less than the floor left is not asked at all;
//  4. a device-management that does not answer costs one call timeout, and one that refuses the
//     connection costs next to nothing; in both the command is still created;
//  5. every command of an evidence-on block carries evidence and none of an evidence-off block
//     does, and device-management answered exactly as many questions as were asked. Without this
//     an "on" arm that silently asked nobody would measure as free;
//  6. the short-circuit skips only what it may: for a tenant with a live hold, every single
//     command and every chunk of a batch still triggers a request. The never-held tenant is
//     asked at least once per comparison and at most one burst of callers per window.
//
// Knobs (defaults in brackets): DC_EB_ROUNDS [10], DC_EB_BLOCK single commands per arm per
// round [2000], DC_EB_WORKERS for the concurrent runs [8], DC_EB_BATCH_SMALL batches of 100
// per arm [400], DC_EB_BATCH_LARGE batches of 1000 per arm [120], DC_EB_OUT (a file that
// receives the markdown report as well).
package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/rs/zerolog"
)

type ebFixture struct {
	Never        string `json:"never"`
	OneGroupHold string `json:"oneGroupHold"`
	HundredHolds string `json:"hundredHolds"`
	Devices      int    `json:"devices"`
	PointKey     string `json:"pointKey"`
	Secret       string `json:"secret"`
}

// ebConfirms is an enqueue validator that confirms every device, in-process.
type ebConfirms struct{}

func (ebConfirms) ValidateEnqueue(context.Context, string, string, []byte) ([]string, uint64, error) {
	return nil, 0, nil
}

func (ebConfirms) ValidateEnqueueBatch(context.Context, []string, string, []byte) ([]model.BatchDeviceRefusal, map[string]uint64, error) {
	return nil, nil, nil
}

type ebHarness struct {
	journal *controljournal.Journal
	tb      testing.TB
	base    string
	fixture ebFixture
	api     *model.Api
	reader  model.ControlEvidenceReader
	down    model.ControlEvidenceReader
	seq     atomic.Int64
	report  strings.Builder
	failed  []string
}

func ebEnv(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func ebEnvInt(tb testing.TB, name string, fallback int) int {
	n, err := strconv.Atoi(ebEnv(name, strconv.Itoa(fallback)))
	if err != nil || n <= 0 {
		tb.Fatalf("%s must be a positive integer", name)
	}
	return n
}

func (h *ebHarness) get(path string, out any) {
	h.tb.Helper()
	resp, err := http.Get(h.base + path)
	if err != nil {
		h.tb.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		h.tb.Fatalf("GET %s: status %d", path, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			h.tb.Fatalf("GET %s: %v", path, err)
		}
	}
}

// plantDelay makes device-management wait before every answer.
func (h *ebHarness) plantDelay(d time.Duration) {
	h.get("/control?delayMs="+strconv.FormatFloat(float64(d)/float64(time.Millisecond), 'f', 3, 64), nil)
}

func (h *ebHarness) answered() int64 {
	var stats struct {
		Answered int64 `json:"answered"`
	}
	h.get("/stats", &stats)
	return stats.Answered
}

func (h *ebHarness) fail(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	h.failed = append(h.failed, msg)
	h.tb.Errorf("%s", msg)
}

func (h *ebHarness) printf(format string, args ...any) {
	fmt.Fprintf(&h.report, format, args...)
}

func newEbCommandApi(tb testing.TB) *model.Api {
	tb.Helper()
	port, err := strconv.Atoi(ebEnv("DC_IT_PGPORT", "5432"))
	if err != nil {
		tb.Fatalf("DC_IT_PGPORT must be numeric")
	}
	host, user, pass := ebEnv("DC_IT_PGHOST", "localhost"), ebEnv("DC_IT_PGUSER", "postgres"), ebEnv("DC_IT_PGPASSWORD", "postgres")
	if err := rdbtest.EnsureDatabase(context.Background(), host, port, user, pass, "dcenqbudgetcd", ""); err != nil {
		tb.Fatalf("create the command-delivery database: %v", err)
	}
	mgr := &rdb.RdbManager{
		Microservice: &core.Microservice{InstanceId: "dcenqbudgetcd", FunctionalArea: "command-delivery"},
		Migrations:   model.Migrations,
		InstanceConfig: config.DatastoreConfiguration{
			Type:          "postgres95",
			Configuration: map[string]interface{}{"hostname": host, "port": port, "username": user, "password": pass},
		},
		MicroserviceConfig: config.MicroserviceDatastoreConfiguration{},
	}
	if err := mgr.ExecuteInitialize(context.Background()); err != nil {
		tb.Fatalf("run the command-delivery migrations: %v", err)
	}
	tb.Cleanup(func() {
		if db, err := mgr.Database.DB(); err == nil {
			_ = db.Close()
		}
	})
	sys := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	for _, table := range []string{"commands", "command_batches"} {
		if err := sys.Exec(fmt.Sprintf(`TRUNCATE TABLE "command-delivery".%q CASCADE`, table)).Error; err != nil {
			tb.Fatalf("truncate %s: %v", table, err)
		}
	}
	api := model.NewApi(mgr)
	// Far above anything a block leaves queued: the ceiling is counted on every enqueue and must
	// never be what an arm measures.
	api.DefaultHeldCommandCeiling = 10_000_000
	api.EnqueueValidator, api.BatchValidator = ebConfirms{}, ebConfirms{}
	return api
}

// drain counts a tenant's commands by the evidence they carry ("" for none), then
// deletes them and the tenant's batches.
func (h *ebHarness) drain(tenant string) map[string]int {
	sys := h.api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	var rows []struct {
		Evidence *string
		N        int
	}
	if err := sys.Raw(`SELECT control_would_refuse AS evidence, count(*) AS n FROM "command-delivery".commands
		WHERE tenant_id = ? GROUP BY 1`, tenant).Scan(&rows).Error; err != nil {
		h.tb.Fatalf("count evidence: %v", err)
	}
	out := map[string]int{}
	for _, r := range rows {
		if r.Evidence == nil {
			out[""] += r.N
		} else {
			out[*r.Evidence] += r.N
		}
	}
	for _, table := range []string{"commands", "command_batches"} {
		if err := sys.Exec(fmt.Sprintf(`DELETE FROM "command-delivery".%q WHERE tenant_id = ?`, table), tenant).Error; err != nil {
			h.tb.Fatalf("clear %s: %v", table, err)
		}
	}
	return out
}

func ebTotal(counts map[string]int) int {
	n := 0
	for _, c := range counts {
		n += c
	}
	return n
}

func ebCountsText(counts map[string]int) string {
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		name := k
		if name == "" {
			name = "none"
		}
		parts = append(parts, fmt.Sprintf("%s=%d", name, counts[k]))
	}
	return strings.Join(parts, " ")
}

// ebArm is one way of running a block.
type ebArm struct {
	name string
	// reader is wired as the Api's evidence reader for the block; nil is evidence off.
	reader model.ControlEvidenceReader
	// delay is a planted regression on the measured enqueue path, including cache hits.
	delay time.Duration
	// deadline, when positive, is the deadline each caller brings.
	deadline time.Duration
	// wantEvidence: every command of the block must carry evidence (true) or none may (false).
	wantEvidence bool
	// wantAsked: device-management must have answered exactly this many questions per
	// operation; negative skips the check (a peer that is down counts nothing).
	wantAsked int
	// alwaysAsk turns the never-held short-circuit off for the block, so every enqueue asks.
	alwaysAsk bool
	// neverHeld: the block is a never-held tenant's with the short-circuit on, so
	// device-management answers at most one burst of callers per window rather than wantAsked
	// per operation.
	neverHeld bool
}

func (h *ebHarness) caller(tenant string) context.Context {
	return auth.WithClaims(core.WithTenant(context.Background(), tenant),
		&auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: tenant, Username: "alice"})
}

// block runs n operations on workers goroutines with arm's wiring and returns each one's
// latency and the wall-clock time of the block. op creates the command or batch numbered i.
func (h *ebHarness) block(tenant string, arm ebArm, n, workers, perOp int,
	op func(ctx context.Context, i int) error) ([]time.Duration, time.Duration) {
	lat, elapsed, _ := h.blockAsked(tenant, arm, n, workers, perOp, op)
	return lat, elapsed
}

// blockAsked is block, also returning how many questions device-management answered during it
// (zero when the arm does not count them).
func (h *ebHarness) blockAsked(tenant string, arm ebArm, n, workers, perOp int,
	op func(ctx context.Context, i int) error) ([]time.Duration, time.Duration, int64) {
	h.api.ControlEvidence = arm.reader
	h.api.ControlJournal = nil
	if arm.reader != nil {
		h.api.ControlJournal = h.journal
	}
	h.api.ControlEvidenceNeverHeldTTL = 0
	if arm.alwaysAsk {
		h.api.ControlEvidenceNeverHeldTTL = -1
	}
	before := int64(0)
	if arm.wantAsked >= 0 {
		before = h.answered()
	}
	lat := make([]time.Duration, n)
	var next atomic.Int64
	var failures atomic.Int64
	var first atomic.Value
	var wg sync.WaitGroup
	started := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				ctx, cancel := h.caller(tenant), context.CancelFunc(func() {})
				t0 := time.Now()
				if arm.deadline > 0 {
					ctx, cancel = context.WithTimeout(ctx, arm.deadline)
				}
				err := op(ctx, i)
				if arm.delay > 0 {
					time.Sleep(arm.delay)
				}
				lat[i] = time.Since(t0)
				cancel()
				if err != nil {
					failures.Add(1)
					first.CompareAndSwap(nil, err.Error())
				}
			}
		}()
	}
	wg.Wait()
	elapsed := time.Since(started)
	h.api.ControlEvidence = nil

	if f := failures.Load(); f > 0 {
		h.fail("%s/%s: %d of %d enqueues FAILED (first: %v); evidence must never cost an enqueue", tenant, arm.name, f, n, first.Load())
	}
	counts := h.drain(tenant)
	if got := ebTotal(counts); got != n*perOp {
		h.fail("%s/%s: %d commands stored for %d asked", tenant, arm.name, got, n*perOp)
	}
	if arm.wantEvidence && counts[""] != 0 {
		h.fail("%s/%s: %d commands carry no evidence in an evidence-on block (%s)", tenant, arm.name, counts[""], ebCountsText(counts))
	}
	if !arm.wantEvidence && counts[""] != ebTotal(counts) {
		h.fail("%s/%s: commands carry evidence in a block that should have none (%s)", tenant, arm.name, ebCountsText(counts))
	}
	var asked int64
	if arm.wantAsked >= 0 {
		asked = h.answered() - before
		switch {
		case arm.neverHeld:
			// Each window that ends inside the block lets every caller in flight ask once
			// before one of their answers is remembered again.
			most := int64(workers*arm.wantAsked) * (int64(elapsed/model.DefaultControlEvidenceNeverHeldTTL) + 1)
			if asked > most {
				h.fail("%s/%s: device-management answered %d questions in %s, more than the %d the short-circuit allows",
					tenant, arm.name, asked, elapsed.Round(time.Millisecond), most)
			}
		case asked != int64(n*arm.wantAsked):
			h.fail("%s/%s: device-management answered %d questions, want %d", tenant, arm.name, asked, n*arm.wantAsked)
		}
	}
	return lat, elapsed, asked
}

func (h *ebHarness) single(pointKey string) func(ctx context.Context, i int) error {
	return func(ctx context.Context, i int) error {
		seq := h.seq.Add(1)
		_, err := h.api.CreateCommand(ctx, &model.CommandCreateRequest{
			Token:       "eb-" + strconv.FormatInt(seq, 36),
			DeviceToken: fmt.Sprintf("pump-%04d", int(seq)%h.fixture.Devices),
			Name:        pointKey,
		})
		return err
	}
}

func (h *ebHarness) batch(pointKey string, size int) func(ctx context.Context, i int) error {
	return func(ctx context.Context, i int) error {
		seq := h.seq.Add(1)
		tokens := make([]string, 0, size)
		for d := 0; d < size; d++ {
			tokens = append(tokens, fmt.Sprintf("pump-%04d", (int(seq)*7+d)%h.fixture.Devices))
		}
		created, err := h.api.CreateCommandBatch(ctx, &model.CommandBatchCreateRequest{
			Token: "ebb-" + strconv.FormatInt(seq, 36), Name: pointKey, DeviceTokens: &tokens})
		if err == nil && created.Accepted != size {
			return fmt.Errorf("batch accepted %d of %d", created.Accepted, size)
		}
		return err
	}
}

// compare runs rounds of the three arms, rotating which goes first.
func (h *ebHarness) compare(tenant string, on ebArm, rounds, n, workers, perOp int,
	op func(ctx context.Context, i int) error) *compared {
	off := ebArm{name: "off", wantAsked: 0}
	c := &compared{}
	arms := []struct {
		arm   ebArm
		stats *ebStats
	}{{off, &c.offA}, {on, &c.on}, {off, &c.offB}}
	for r := 0; r < rounds; r++ {
		for k := 0; k < len(arms); k++ {
			a := arms[(r+k)%len(arms)]
			lat, elapsed, asked := h.blockAsked(tenant, a.arm, n, workers, perOp, op)
			a.stats.workers = workers
			a.stats.add(lat, elapsed)
			a.stats.asked += asked
		}
	}
	return c
}

const ebHeader = "| scenario | arm | n | p50 ms | p99 ms | p99.9 ms | mean ms | max ms | rate /s |\n|---|---|---|---|---|---|---|---|---|\n"

func (h *ebHarness) row(scenario, arm string, s *ebStats) {
	sorted := ebSorted(s.samples)
	h.printf("| %s | %s | %d | %s | %s | %s | %s | %s | %.0f |\n", scenario, arm, len(sorted),
		ebMs(ebQuantile(sorted, 0.50)), ebMs(ebQuantile(sorted, 0.99)), ebMs(ebQuantile(sorted, 0.999)),
		ebMs(s.mean()), ebMs(sorted[len(sorted)-1]), s.rate())
}

func (h *ebHarness) rows(scenario string, c *compared) {
	h.row(scenario, "evidence off (A)", &c.offA)
	h.row(scenario, "evidence ON", &c.on)
	h.row(scenario, "evidence off (B)", &c.offB)
}

type verdictRow struct {
	scenario string
	c        *compared
	batch    bool
	// neverHeld: the scenario's evidence-on arm ran with the short-circuit engaged.
	neverHeld bool
	// perOp is how many questions one operation asks when it asks.
	perOp int
}

const ebVerdictHeader = "| scenario | added p50 ms | added p99 ms | added p99.9 ms | noise p50 / p99 ms | per-round added p99 ms | added p50 % | added p99 % | asked | budget | verdict |\n|---|---|---|---|---|---|---|---|---|---|---|\n"

func (h *ebHarness) budgetRow(v verdictRow) string {
	c := v.c
	perRound := "n/a"
	if !v.batch {
		by := c.addedByRound(0.99)
		perRound = fmt.Sprintf("%s / %s / %s", ebMs(by[0]), ebMs(by[len(by)/2]), ebMs(by[len(by)-1]))
	}
	budget, verdict := c.budgetVerdict(v.neverHeld, v.batch)
	h.printf("| %s | %s | %s | %s | %s / %s | %s | %+.1f%% | %+.1f%% | %d / %d | %s | %s |\n",
		v.scenario, ebMs(c.added(0.5)), ebMs(c.added(0.99)), ebMs(c.added(0.999)), ebMs(c.noise(0.5)), ebMs(c.noise(0.99)),
		perRound, c.addedPercent(0.5), c.addedPercent(0.99), c.on.asked, len(c.on.samples), budget, verdict)
	return verdict
}

func BenchmarkCommandEnqueueControlEvidenceBudget(b *testing.B) {
	base := os.Getenv("DC_IT_ENQUEUE_BUDGET_DM")
	if base == "" {
		b.Skip("DC_IT_ENQUEUE_BUDGET_DM is not set: run hack/enqueue-budget-measure.sh")
	}
	// The evidence read logs every question it could not ask at Debug, and the controls ask
	// thousands of a peer that is down.
	previous := zerolog.GlobalLevel()
	zerolog.SetGlobalLevel(zerolog.InfoLevel)
	defer zerolog.SetGlobalLevel(previous)
	h := &ebHarness{tb: b, base: strings.TrimRight(base, "/")}
	h.get("/fixture", &h.fixture)
	rounds, blockN := ebEnvInt(b, "DC_EB_ROUNDS", 10), ebEnvInt(b, "DC_EB_BLOCK", 2000)
	workers := ebEnvInt(b, "DC_EB_WORKERS", 8)
	smallN, largeN := ebEnvInt(b, "DC_EB_BATCH_SMALL", 400), ebEnvInt(b, "DC_EB_BATCH_LARGE", 120)

	peer, err := url.Parse(h.base)
	if err != nil {
		b.Fatalf("DC_IT_ENQUEUE_BUDGET_DM: %v", err)
	}
	port, err := strconv.Atoi(peer.Port())
	if err != nil {
		b.Fatalf("DC_IT_ENQUEUE_BUDGET_DM needs a port: %v", err)
	}
	// The client command-delivery builds for this read: its own subject, device:read and
	// nothing newer, minting where user-management's internal listener would be.
	client := svcclient.New(config.UserManagementConfiguration{Hostname: peer.Hostname(), InternalPort: uint32(port)},
		h.fixture.Secret, "command-delivery", []string{string(auth.DeviceRead)})
	h.reader = NewControlEvidenceReader(client, h.base+"/graphql")
	// A device-management that refuses the connection: a port that was just closed.
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatalf("reserve a closed port: %v", err)
	}
	h.down = NewControlEvidenceReader(client, "http://"+closed.Addr().String()+"/graphql")
	_ = closed.Close()
	h.api = newEbCommandApi(b)
	infra := config.InfrastructureConfiguration{
		UserManagement: config.UserManagementConfiguration{Hostname: peer.Hostname(), Port: uint32(port), InternalPort: uint32(port)},
		ServiceAuth:    config.ServiceAuthConfiguration{Secret: h.fixture.Secret},
	}
	source := controljournal.PolicySourceFromPeers(svcclient.NewPeers(infra, "command-delivery"))
	h.journal = controljournal.New(nil, h.api.RDB, controljournal.StageCommandEnqueue, source)
	b.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.journal.Close(ctx)
	})

	sys := h.api.RDB.Database.WithContext(core.WithSystemContext(context.Background()))
	blockedJournal := os.Getenv("DC_EB_BLOCK_JOURNAL") == "1"
	if blockedJournal {
		lock := sys.Begin()
		if err := lock.Exec(`LOCK TABLE "command-delivery".control_admission_journal IN ACCESS EXCLUSIVE MODE`).Error; err != nil {
			lock.Rollback()
			b.Fatalf("block the command journal: %v", err)
		}
		b.Cleanup(func() { lock.Rollback() })
	}

	var pgVersion, syncCommit string
	_ = sys.Raw(`SELECT version()`).Scan(&pgVersion).Error
	_ = sys.Raw(`SHOW synchronous_commit`).Scan(&syncCommit).Error

	key := h.fixture.PointKey
	on := ebArm{name: "on", reader: h.reader, wantEvidence: true, wantAsked: 1}
	// The service as it ships: for the never-held tenant the short-circuit engages.
	onFor := func(tenant string, asks int) ebArm {
		arm := on
		arm.wantAsked = asks
		arm.neverHeld = tenant == h.fixture.Never
		return arm
	}
	// Every enqueue asks: the reference for the never-held tenant, and what every control runs.
	asking := on
	asking.name, asking.alwaysAsk = "on, always asking", true
	tenants := []struct{ name, tenant string }{
		{"never held a claim", h.fixture.Never},
		{"1 group hold", h.fixture.OneGroupHold},
		{"100 device holds", h.fixture.HundredHolds},
	}
	h.plantDelay(0)

	// Warm both arms: the token mint, the HTTP connection, both connection pools, the plans.
	for _, t := range tenants {
		h.block(t.tenant, asking, 300, workers, 1, h.single(key))
		h.block(t.tenant, ebArm{name: "off", wantAsked: 0}, 300, workers, 1, h.single(key))
	}

	var policyStats struct {
		Answered int64 `json:"policyAnswered"`
	}
	for deadline := time.Now().Add(5 * time.Second); !blockedJournal && policyStats.Answered == 0 && time.Now().Before(deadline); {
		h.get("/stats", &policyStats)
		if policyStats.Answered == 0 {
			time.Sleep(25 * time.Millisecond)
		}
	}
	if !blockedJournal && policyStats.Answered == 0 {
		b.Fatal("the evidence arm did not complete a production policy refresh")
	}
	if os.Getenv("DC_EB_PLANT_LATENCY") == "1" {
		planted := onFor(h.fixture.Never, 1)
		planted.delay = 5 * time.Millisecond
		c := h.compare(h.fixture.Never, planted, 3, 100, 1, 1, h.single(key))
		h.printf("%s", ebVerdictHeader)
		verdict := h.budgetRow(verdictRow{scenario: "planted enqueue latency", c: c, neverHeld: true, perOp: 1})
		h.finishReport()
		enforceEnqueueBudget(b, verdict == "MET")
		return
	}

	h.printf("# Command enqueue: what control-admission evidence costs\n\n")
	h.printf("%s, GOMAXPROCS %d, %s/%s. PostgreSQL: %s (synchronous_commit=%s). %d devices per tenant; %d rounds of %d single commands per arm.\n\n",
		runtime.Version(), runtime.GOMAXPROCS(0), runtime.GOOS, runtime.GOARCH, pgVersion, syncCommit, h.fixture.Devices, rounds, blockN)
	h.printf("\"evidence ON\" is the service as it ships: a tenant a real answer showed to hold no claim is asked about again only after %s, and its validated devices record ADMITTED at generation 0 in between. A tenant that holds a claim is asked about for every command.\n\n",
		model.DefaultControlEvidenceNeverHeldTTL)

	// The read alone, with nothing around it.
	h.printf("## The evidence read alone (one question, no enqueue)\n\n| tenant | devices asked | n | p50 ms | p99 ms | p99.9 ms |\n|---|---|---|---|---|---|\n")
	for _, t := range tenants {
		for _, asked := range []int{1, 100, 500} {
			n := 4000
			if asked > 1 {
				n = 400
			}
			devices := make([]string, 0, asked)
			for d := 0; d < asked; d++ {
				devices = append(devices, fmt.Sprintf("pump-%04d", d))
			}
			lat := make([]time.Duration, 0, n)
			ctx := core.WithTenant(context.Background(), t.tenant)
			for i := 0; i < n; i++ {
				if asked == 1 {
					devices[0] = fmt.Sprintf("pump-%04d", i%h.fixture.Devices)
				}
				t0 := time.Now()
				answer, err := h.reader.ReadControlEvidence(ctx, devices, key,
					model.ControlEffect{Class: control.ClassManual, Kind: control.KindBulk, Writer: "principal:alice"})
				lat = append(lat, time.Since(t0))
				if err != nil || len(answer.Evidence) != asked {
					b.Fatalf("%s: read of %d devices: %d judged, %v", t.name, asked, len(answer.Evidence), err)
				}
			}
			s := ebSorted(lat)
			h.printf("| %s | %d | %d | %s | %s | %s |\n", t.name, asked, n, ebMs(ebQuantile(s, 0.5)), ebMs(ebQuantile(s, 0.99)), ebMs(ebQuantile(s, 0.999)))
		}
	}

	var verdicts []verdictRow
	var neverSerial *compared

	h.printf("\n## Single command (CreateCommand), one caller at a time\n\n%s", ebHeader)
	for _, t := range tenants {
		c := h.compare(t.tenant, onFor(t.tenant, 1), rounds, blockN, 1, 1, h.single(key))
		h.rows(t.name, c)
		verdicts = append(verdicts, verdictRow{scenario: "single, serial, " + t.name, c: c,
			neverHeld: t.tenant == h.fixture.Never, perOp: 1})
	}
	// The never-held tenant with the short-circuit off: what its enqueue cost before, and the
	// reference the planted delay below is read against. Reported, not judged.
	neverSerial = h.compare(h.fixture.Never, asking, rounds, blockN, 1, 1, h.single(key))
	h.rows("never held a claim, short-circuit off (reference)", neverSerial)
	h.printf("\n## Single command, %d concurrent callers\n\n%s", workers, ebHeader)
	for _, t := range tenants {
		c := h.compare(t.tenant, onFor(t.tenant, 1), rounds, blockN, workers, 1, h.single(key))
		h.rows(t.name, c)
		verdicts = append(verdicts, verdictRow{scenario: fmt.Sprintf("single, %d callers, %s", workers, t.name), c: c,
			neverHeld: t.tenant == h.fixture.Never, perOp: 1})
	}

	h.printf("\n## Batch (CreateCommandBatch), one caller at a time\n\n%s", ebHeader)
	for _, t := range tenants {
		for _, shape := range []struct{ size, n, asks int }{{100, smallN, 1}, {1000, largeN, 2}} {
			// One batch per block, so the arms alternate batch by batch.
			c := h.compare(t.tenant, onFor(t.tenant, shape.asks), shape.n, 1, 1, shape.size, h.batch(key, shape.size))
			// Per-round quantiles of one sample each mean nothing for a batch; keep the pooled ones.
			name := fmt.Sprintf("batch of %d, %s", shape.size, t.name)
			h.rows(name, c)
			verdicts = append(verdicts, verdictRow{scenario: name, c: c, batch: true,
				neverHeld: t.tenant == h.fixture.Never, perOp: shape.asks})
		}
	}

	// THE CONTROLS, all on the tenant that never held a claim, and all with the short-circuit
	// off: each is about what a question costs, so each must ask one.
	never := h.fixture.Never
	h.printf("\n## Controls\n\n%s", ebHeader)

	h.plantDelay(5 * time.Millisecond)
	planted := h.compare(never, asking, 3, 1000, 1, 1, h.single(key))
	h.rows("device-management +5 ms", planted)

	h.plantDelay(300 * time.Millisecond)
	quarter := ebArm{name: "on, caller deadline 400 ms", reader: h.reader, deadline: 400 * time.Millisecond, wantAsked: -1, alwaysAsk: true}
	var capped ebStats
	lat, elapsed := h.block(never, quarter, 30, 1, 1, h.single(key))
	capped.add(lat, elapsed)
	h.row("device-management +300 ms", quarter.name, &capped)
	// The last abandoned request is still inside its planted delay; let it end before the
	// next arm counts what device-management answers.
	time.Sleep(time.Second)
	floor := ebArm{name: "on, caller deadline 150 ms", reader: h.reader, deadline: 150 * time.Millisecond, wantAsked: 0, alwaysAsk: true}
	var unasked ebStats
	lat, elapsed = h.block(never, floor, 1000, 1, 1, h.single(key))
	unasked.add(lat, elapsed)
	h.row("device-management +300 ms", floor.name, &unasked)

	h.plantDelay(1500 * time.Millisecond)
	silent := ebArm{name: "on, no caller deadline", reader: h.reader, wantAsked: -1, alwaysAsk: true}
	var timedOut, batchTimedOut ebStats
	lat, elapsed = h.block(never, silent, 10, 1, 1, h.single(key))
	timedOut.add(lat, elapsed)
	h.row("device-management does not answer in time (+1500 ms)", silent.name, &timedOut)
	lat, elapsed = h.block(never, silent, 3, 1, 1000, h.batch(key, 1000))
	batchTimedOut.add(lat, elapsed)
	h.row("batch of 1000, device-management does not answer in time", silent.name, &batchTimedOut)
	// Let the server finish the requests it is still sleeping on before the next arm counts.
	time.Sleep(2 * time.Second)
	h.plantDelay(0)

	refused := ebArm{name: "on (connection refused)", reader: h.down, wantAsked: 0, alwaysAsk: true}
	down := h.compare(never, refused, 3, 1000, 1, 1, h.single(key))
	h.row("device-management down", "evidence off (A)", &down.offA)
	h.row("device-management down", refused.name, &down.on)
	h.row("device-management down", "evidence off (B)", &down.offB)
	downBatch := h.compare(never, refused, 6, 1, 1, 100, h.batch(key, 100))
	h.row("batch of 100, device-management down", "evidence off (A)", &downBatch.offA)
	h.row("batch of 100, device-management down", refused.name, &downBatch.on)
	h.row("batch of 100, device-management down", "evidence off (B)", &downBatch.offB)

	// JUDGEMENT.
	h.printf("\n## What evidence added, and the verdict\n\n")
	h.printf("Added = evidence ON minus the mean of the two evidence-off arms, at the same quantile. Noise = the distance between the two evidence-off arms: a figure smaller than its noise is not a measurement. Per-round = the same subtraction inside each round (min / median / max over rounds).\n\n")
	h.printf("Asked = the questions device-management answered during the evidence-ON arm, over the commands or batches it enqueued.\n\n")
	h.printf("### Tenants that have never held a claim\n\n%s", ebVerdictHeader)
	met := true
	for _, v := range verdicts {
		if v.neverHeld && h.budgetRow(v) == "MISSED" {
			met = false
		}
	}
	h.printf("\n### Tenants with live holds\n\n%s", ebVerdictHeader)
	for _, v := range verdicts {
		if !v.neverHeld {
			h.budgetRow(v)
		}
	}
	h.printf("\n### Short-circuit off reference\n\n%s", ebVerdictHeader)
	h.budgetRow(verdictRow{scenario: "single, serial, never held a claim, short-circuit off", c: neverSerial})

	h.printf("\n## Controls judged\n\n")
	control := func(ok bool, format string, args ...any) {
		mark := "held"
		if !ok {
			mark = "FAILED"
			h.fail("control: "+format, args...)
		}
		h.printf("- %s: %s\n", mark, fmt.Sprintf(format, args...))
	}
	for _, v := range verdicts {
		if v.batch {
			continue
		}
		ref := (v.c.offA.q(0.5) + v.c.offB.q(0.5)) / 2
		control(v.c.noise(0.5) <= ref/10, "%s: the two evidence-off arms agree at p50 (%s ms apart on %s ms)", v.scenario, ebMs(v.c.noise(0.5)), ebMs(ref))
	}
	for _, v := range verdicts {
		ops := int64(len(v.c.on.samples))
		if v.neverHeld {
			control(v.c.on.asked >= 1 && v.c.on.asked < ops,
				"%s: the short-circuit asked device-management %d questions for %d operations (at least one real answer, and fewer than one each)",
				v.scenario, v.c.on.asked, ops)
		} else {
			control(v.c.on.asked == ops*int64(v.perOp),
				"%s: a tenant that holds a claim was asked about every time (%d questions for %d operations of %d each)",
				v.scenario, v.c.on.asked, ops, v.perOp)
		}
	}
	extra := planted.added(0.5) - neverSerial.added(0.5)
	control(extra >= 4500*time.Microsecond && extra <= 6500*time.Microsecond,
		"a planted 5 ms device-management delay shows as %s ms more at p50 with the short-circuit off (%s ms added with it, %s ms without)",
		ebMs(extra), ebMs(planted.added(0.5)), ebMs(neverSerial.added(0.5)))
	control(capped.q(0.5) >= 90*time.Millisecond && capped.q(1) <= 140*time.Millisecond,
		"a caller with 400 ms left waits a quarter of it for a device-management 300 ms slow, not the 300 ms: p50 %s ms, max %s ms, command created without evidence",
		ebMs(capped.q(0.5)), ebMs(capped.q(1)))
	control(unasked.q(0.5) <= 2*neverSerial.offA.q(0.5),
		"a caller with 150 ms left (under the 200 ms floor) is not asked at all: p50 %s ms against %s ms with evidence off, and device-management answered nothing",
		ebMs(unasked.q(0.5)), ebMs(neverSerial.offA.q(0.5)))
	control(timedOut.q(0.5) >= time.Second && timedOut.q(1) <= 1200*time.Millisecond,
		"a device-management that does not answer costs one 1 s call timeout: p50 %s ms, max %s ms, command created without evidence",
		ebMs(timedOut.q(0.5)), ebMs(timedOut.q(1)))
	control(batchTimedOut.q(0.5) >= 2*time.Second && batchTimedOut.q(1) <= 2600*time.Millisecond,
		"a batch of 1000 against it costs one call timeout per question (2): p50 %s ms, max %s ms, inside the 5 s budget",
		ebMs(batchTimedOut.q(0.5)), ebMs(batchTimedOut.q(1)))
	control(down.added(0.99) <= time.Millisecond,
		"a device-management that refuses the connection adds %s ms at p50 and %s ms at p99, command created without evidence",
		ebMs(down.added(0.5)), ebMs(down.added(0.99)))
	control(len(h.failed) == 0, "every evidence-on command carries evidence, no evidence-off command does, and device-management answered exactly the questions asked (%d violations)", len(h.failed))

	h.printf("\n## Result\n\n")
	switch {
	case len(h.failed) > 0:
		h.printf("NOT JUDGED: %d control or harness checks failed, so the numbers above are not evidence.\n", len(h.failed))
	case met:
		h.printf("BUDGET MET in every never-held scenario.\n")
	default:
		h.printf("BUDGET MISSED in at least one never-held scenario (see the verdict column).\n")
		enforceEnqueueBudget(b, met)
	}
	h.finishReport()
}

func (h *ebHarness) finishReport() {
	report := h.report.String()
	h.tb.Log("\n" + report)
	if out := os.Getenv("DC_EB_OUT"); out != "" {
		if err := os.WriteFile(out, []byte(report), 0o644); err != nil {
			h.tb.Fatalf("write %s: %v", out, err)
		}
	}
}
