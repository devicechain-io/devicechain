// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What control-admission evidence costs command enqueue and dispatch, measured.
//
// For a tenant with a live hold, command delivery normally makes one evidence request to
// device-management per single command and one per chunk of up to 500 distinct devices in a
// batch. Each round trip costs a few milliseconds in this harness. The Preview records evidence
// only.
//
// Tenants that have never held a claim have a +0.2 ms budget at single and dispatch p99
// and at batch p50. The verdict uses the median added latency across three rounds of
// at least 1,000 samples per arm. Held-tenant latency is reported separately.
// The short-circuit stamps validated devices from memory, including while a background refresh
// runs within the two-second evidence ceiling (model/control_evidence_never_held.go). The
// benchmark also measures the never-held tenant with the short-circuit off for the controls.
//
// Test runs compile the benchmark. It runs only when DC_IT_ENQUEUE_BUDGET_DM names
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
// MarkSent and ConfirmDispatch are measured independently on pre-seeded rows, with the
// real dispatch journal in the evidence-on arm.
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
//  3. a caller with time beyond the write reserve reads evidence, and a tighter caller skips it;
//  4. a device-management that does not answer costs one call timeout, and one that refuses the
//     connection costs next to nothing; in both the command is still created;
//  5. every command of a healthy evidence-on block carries evidence and none of an evidence-off
//     block does. Without this an "on" arm that silently asked nobody would measure as free;
//  6. the short-circuit skips only what it may: for a tenant with a live hold, every single
//     command and every chunk of a batch still triggers a request. The never-held tenant is
//     asked at least once per comparison, with cold reads and background refreshes counted.
//
// Knobs (defaults in brackets): DC_EB_BLOCK single commands per arm per round [2000],
// DC_EB_WORKERS for concurrent runs [2], DC_EB_BATCH_SMALL batches of 100 per arm [400],
// DC_EB_BATCH_LARGE batches of 1000 per arm [120], and DC_EB_OUT for the markdown report.
// The budget's minimum sample size applies to all judged scenarios.
package verify

import (
	"context"
	"database/sql"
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
	// neverHeld marks an arm whose evidence requests are limited by the cache and its refreshes.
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
	if arm.neverHeld {
		h.api.StartControlEvidenceRefreshes(context.Background())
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
	if arm.neverHeld {
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := h.api.StopControlEvidenceRefreshes(stop)
		cancel()
		if err != nil {
			h.tb.Fatalf("stopping evidence refreshes: %v", err)
		}
	}
	h.api.ControlEvidence = nil

	if f := failures.Load(); f > 0 {
		h.fail("%s/%s: %d of %d operations FAILED (first: %v)", tenant, arm.name, f, n, first.Load())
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
			// Background refresh can start after three quarters of the proof lifetime.
			// Allow for cache windows overlapping the block and bursts on cold or expired proofs.
			refreshInterval := model.DefaultControlEvidenceNeverHeldTTL * 3 / 4
			most := int64(workers*arm.wantAsked) * (int64(elapsed/refreshInterval) + 2)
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
	return compareEbBlocks(on, rounds, workers, func(arm ebArm) ([]time.Duration, time.Duration, int64) {
		return h.blockAsked(tenant, arm, n, workers, perOp, op)
	})
}

func compareEbBlocks(on ebArm, rounds, workers int, block func(ebArm) ([]time.Duration, time.Duration, int64)) *compared {
	off := ebArm{name: "off", wantAsked: 0}
	c := &compared{}
	arms := []struct {
		arm   ebArm
		stats *ebStats
	}{{off, &c.offA}, {on, &c.on}, {off, &c.offB}}
	for r := 0; r < rounds; r++ {
		for k := 0; k < len(arms); k++ {
			a := arms[(r+k)%len(arms)]
			lat, elapsed, asked := block(a.arm)
			a.stats.workers = workers
			a.stats.add(lat, elapsed)
			a.stats.asked += asked
		}
	}
	return c
}

type ebDispatchOperation struct {
	name string
	sent bool
	run  func(*model.Api, context.Context, *model.Command) (string, bool, error)
}

var ebDispatchOperations = []ebDispatchOperation{
	{name: "MarkSent", run: func(api *model.Api, ctx context.Context, cmd *model.Command) (string, bool, error) {
		return api.MarkSent(ctx, cmd.ID)
	}},
	{name: "ConfirmDispatch (nonce rotation)", sent: true, run: func(api *model.Api, ctx context.Context, cmd *model.Command) (string, bool, error) {
		return api.ConfirmDispatch(ctx, cmd.Token, cmd.DispatchNonce.String)
	}},
}

func (h *ebHarness) compareDispatch(tenant, point string, op ebDispatchOperation, n int) *compared {
	on := ebArm{name: "on", reader: h.reader, wantAsked: 0}
	return compareEbBlocks(on, ebBudgetRounds, 1, func(arm ebArm) ([]time.Duration, time.Duration, int64) {
		commands := h.seedDispatchCommands(h.caller(tenant), point, op, n)
		return h.blockAsked(tenant, arm, n, 1, 1, func(ctx context.Context, i int) error {
			cmd := &commands[i]
			nonce, won, err := op.run(h.api, ctx, cmd)
			if err == nil && (!won || nonce == "" || nonce == cmd.DispatchNonce.String) {
				err = fmt.Errorf("%s did not issue a new nonce for %s", op.name, cmd.Token)
			}
			return err
		})
	})
}

func (h *ebHarness) seedDispatchCommands(ctx context.Context, point string, op ebDispatchOperation, n int) []model.Command {
	h.tb.Helper()
	commands := make([]model.Command, n)
	now := time.Now()
	for i := range commands {
		cmd := &commands[i]
		cmd.Token = "ebd-" + strconv.FormatInt(h.seq.Add(1), 36)
		cmd.Name, cmd.DeviceToken = point, "pump-0000"
		cmd.Status, cmd.QueuedTime = model.CommandQueued.String(), now
		cmd.OriginClass = sql.NullString{String: string(control.ClassManual), Valid: true}
		if op.sent {
			cmd.Status = model.CommandSent.String()
			cmd.SentTime = sql.NullTime{Time: now, Valid: true}
			cmd.DispatchNonce = sql.NullString{String: "seeded-nonce", Valid: true}
		}
	}
	if err := h.api.RDB.DB(ctx).CreateInBatches(&commands, 250).Error; err != nil {
		h.tb.Fatalf("seed %s: %v", op.name, err)
	}
	return commands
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

const ebVerdictHeader = "| scenario | added p50 ms | added p99 ms | added p99.9 ms | noise p50 / p99 ms | per-round added ms at budget quantile | added p50 % | added p99 % | asked | budget | verdict |\n|---|---|---|---|---|---|---|---|---|---|---|\n"

func (h *ebHarness) budgetRow(v verdictRow) string {
	c := v.c
	perRound := "n/a"
	if !v.batch || v.neverHeld {
		by := c.addedByRound(ebBudgetQuantile(v.batch))
		perRound = fmt.Sprintf("%s / %s / %s", ebMs(by[0]), ebMs(by[len(by)/2]), ebMs(by[len(by)-1]))
	}
	budget, verdict := c.budgetVerdict(v.neverHeld, v.batch)
	h.printf("| %s | %s | %s | %s | %s / %s | %s | %+.1f%% | %+.1f%% | %d / %d | %s | %s |\n",
		v.scenario, ebMs(c.added(0.5)), ebMs(c.added(0.99)), ebMs(c.added(0.999)), ebMs(c.noise(0.5)), ebMs(c.noise(0.99)),
		perRound, c.addedPercent(0.5), c.addedPercent(0.99), c.on.asked, len(c.on.samples), budget, verdict)
	return verdict
}

func (h *ebHarness) finishBudget(verdicts []verdictRow) {
	h.printf("\n## What evidence added, and the verdict\n\n")
	h.printf("Added = evidence ON minus the mean of the two evidence-off arms, at the same quantile. Noise = the distance between the two evidence-off arms. Per-round = the same subtraction inside each round (min / median / max over rounds).\n\n")
	h.printf("Asked = the questions device-management answered during the evidence-ON arm, over the number of operations.\n\n")
	h.printf("### Tenants that have never held a claim\n\n%s", ebVerdictHeader)
	var judged []string
	for _, v := range verdicts {
		if v.neverHeld {
			judged = append(judged, h.budgetRow(v))
		}
	}
	h.printf("\n### Tenants with live holds\n\n%s", ebVerdictHeader)
	for _, v := range verdicts {
		if !v.neverHeld {
			h.budgetRow(v)
		}
	}
	judgeEnqueueBudget(h.tb, h.printf, judged, len(h.failed))
	h.finishReport()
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
	rounds, blockN := ebBudgetRounds, max(ebBudgetSamples, ebEnvInt(b, "DC_EB_BLOCK", 2000))
	workers := ebEnvInt(b, "DC_EB_WORKERS", 2)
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
	source := controljournal.PolicySourceFromSeam(svcclient.NewPeers(infra, "command-delivery").UserManagement(auth.TenantRead))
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
		c := h.compare(h.fixture.Never, planted, ebBudgetRounds, ebBudgetSamples, 1, 1, h.single(key))
		h.finishBudget([]verdictRow{{scenario: "planted enqueue latency", c: c, neverHeld: true, perOp: 1}})
		return
	}

	h.printf("# Command enqueue and dispatch evidence latency\n\n")
	h.printf("%s, GOMAXPROCS %d, %s/%s. PostgreSQL: %s (synchronous_commit=%s). %d devices per tenant; %d rounds of %d single commands per arm.\n\n",
		runtime.Version(), runtime.GOMAXPROCS(0), runtime.GOOS, runtime.GOARCH, pgVersion, syncCommit, h.fixture.Devices, rounds, blockN)
	h.printf("\"evidence ON\" is the service as it ships: a tenant a real answer showed to have no claim head is rechecked in the background. Its validated devices record ADMITTED at generation 0 while the proof is less than %s old. A tenant that holds a claim is asked about for every command.\n\n",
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

	h.printf("\n## Dispatch, one caller at a time\n\n%s", ebHeader)
	for _, op := range ebDispatchOperations {
		c := h.compareDispatch(h.fixture.Never, key, op, blockN)
		h.rows(op.name, c)
		verdicts = append(verdicts, verdictRow{scenario: op.name, c: c, neverHeld: true})
	}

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
			// The report-only arms alternate batch by batch. The judged arms
			// collect three full rounds while retaining that interleaving.
			on := onFor(t.tenant, shape.asks)
			batch := h.batch(key, shape.size)
			var c *compared
			if on.neverHeld {
				c = &compared{}
				for range ebBudgetRounds {
					round := h.compare(t.tenant, on, max(shape.n, ebBudgetSamples), 1, 1, shape.size, batch)
					c.offA.add(round.offA.samples, round.offA.elapsed)
					c.on.add(round.on.samples, round.on.elapsed)
					c.offB.add(round.offB.samples, round.offB.elapsed)
					c.on.asked += round.on.asked
				}
			} else {
				c = h.compare(t.tenant, on, shape.n, 1, 1, shape.size, batch)
			}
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
	withSlack := ebArm{name: "on, caller deadline 2 s", reader: h.reader, deadline: 2 * time.Second, wantEvidence: true, wantAsked: 1, alwaysAsk: true}
	var bounded ebStats
	lat, elapsed := h.block(never, withSlack, 10, 1, 1, h.single(key))
	bounded.add(lat, elapsed)
	h.row("device-management +300 ms", withSlack.name, &bounded)
	reserved := ebArm{name: "on, caller deadline 400 ms", reader: h.reader, deadline: 400 * time.Millisecond, wantAsked: 0, alwaysAsk: true}
	var capped ebStats
	lat, elapsed = h.block(never, reserved, 30, 1, 1, h.single(key))
	capped.add(lat, elapsed)
	h.row("device-management +300 ms", reserved.name, &capped)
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
	h.printf("Batch of 100 with device-management down is report-only (%d samples per arm).\n", len(downBatch.on.samples))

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
		if v.perOp == 0 {
			control(v.c.on.asked == 0, "%s: dispatch never asked device-management", v.scenario)
		} else if v.neverHeld {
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
	control(capped.q(0.5) <= 2*neverSerial.offA.q(0.5),
		"a caller with 400 ms left reserves its deadline and creates the command without evidence: p50 %s ms, max %s ms",
		ebMs(capped.q(0.5)), ebMs(capped.q(1)))
	control(bounded.q(0.5) >= 300*time.Millisecond,
		"a caller with 2 s left reads evidence and creates the command: p50 %s ms", ebMs(bounded.q(0.5)))
	control(unasked.q(0.5) <= 2*neverSerial.offA.q(0.5),
		"a caller with 150 ms left reserves its deadline: p50 %s ms against %s ms with evidence off, and device-management answered nothing",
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

	h.finishBudget(verdicts)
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
