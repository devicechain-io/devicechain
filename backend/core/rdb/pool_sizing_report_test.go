// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

// The judging and reporting half of the pool-sizing measurement
// (pool_sizing_matrix_integration_test.go drives the load). It is in an untagged file so
// that its own tests run in the ordinary suite: a report that drops the pool waits,
// believes a pool setting the pool did not take, or reads a cell that never reached its
// offered load as a result would produce a confident recommendation from nothing, and
// none of those failures needs a database to demonstrate.

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	psRoleMatrix     = "matrix"
	psRoleUndersized = "control-undersized"
	psRoleRepeat     = "control-repeat"

	psProfileNominal = "nominal"
	psProfileHeavy   = "heavy"

	// psLoadFloor is the share of the offered load a cell must complete inside its window
	// to count as having carried it.
	psLoadFloor = 0.98

	// psWaitShareVisible is the mean number of callers queued for a connection above
	// which a control counts the pool as visibly contended, and psWaitShareQuiet the one
	// below which a pool counts as not standing in the way.
	psWaitShareVisible = 0.25
	psWaitShareQuiet   = 0.05

	// psInflation is how far a latency must rise over its reference for a control to
	// count it as exposed, and the most a repeat may move either way.
	//
	// The latencies judged are the READ p99 and the WRITE p50, never the write p99. The
	// tail of the writes is the server's commit stalls: every cell of the first full run
	// saw a worst write of 300 ms or more whatever its pool, and whether a cell's p99
	// landed at 8 ms or 130 ms was whether it met one such stall or two. Two pools that
	// never held a caller up swapped those two figures when their running order was
	// reversed. A read does not wait for a commit, so its tail moves when the pool holds
	// it up and not otherwise. The write p99 is still reported.
	psInflation = 2.0
)

// psCell is one requested operating point.
type psCell struct {
	Name    string
	Role    string
	Profile string
	// Pool is the requested maxOpenConnections of EACH pod's pool.
	Pool int
	// Pods is how many independent pools share the server: 2 is a rollout's overlap.
	Pods int
	// Writers is the number of write transactions each pod runs at once.
	Writers int
	// Rate and ReadRate are the offered events and reads per second, summed over pods.
	Rate, ReadRate int
	// DBCPUs is the requested CPU limit of the database server.
	DBCPUs float64
}

// psResult is what one cell measured.
type psResult struct {
	Cell psCell
	// EffectivePools is each pod's open limit as its pool reports it.
	EffectivePools []int
	// EffectiveDBCPUs is the server's CPU limit as its own control group reports it.
	EffectiveDBCPUs float64
	Seconds         float64

	OfferedEvents, AchievedEvents, BacklogEvents int64
	OfferedReads, AchievedReads, ShedReads       int64
	Errors                                       int64

	// Latencies run from the moment the load schedule called for the work, so time spent
	// queued behind a busy pool is inside them.
	WriteP50, WriteP99, WriteMax time.Duration
	ReadP50, ReadP99, ReadMax    time.Duration

	// WaitCount and WaitDuration are the pools' own statistics, summed over pods.
	WaitCount    int64
	WaitDuration time.Duration
	// InUseMean and InUseMax are connections in use summed over pods; SaturatedShare is
	// the share of samples in which a pod had every connection in use.
	InUseMean      float64
	InUseMax       int
	SaturatedShare float64
	// ServerBackendsMax and ServerActiveMean are the server's own view of the same.
	ServerBackendsMax int
	ServerActiveMean  float64

	// DBCPUCores is the server's mean CPU use in cores; ThrottledSeconds is how long its
	// control group held it back, summed over the CPUs it was held back on (so it can
	// exceed the window).
	DBCPUCores       float64
	ThrottledSeconds float64

	Correct       bool
	CorrectDetail string
}

// settingsHonoured says whether the cell ran at the settings it was asked for, and what
// differed when it did not.
func (r psResult) settingsHonoured() (bool, string) {
	if len(r.EffectivePools) != r.Cell.Pods {
		return false, fmt.Sprintf("%d pools ran, %d requested", len(r.EffectivePools), r.Cell.Pods)
	}
	for i, p := range r.EffectivePools {
		if p != r.Cell.Pool {
			return false, fmt.Sprintf("pod %d ran a pool of %d, %d requested", i, p, r.Cell.Pool)
		}
	}
	if d := r.EffectiveDBCPUs - r.Cell.DBCPUs; d > 0.01 || d < -0.01 {
		return false, fmt.Sprintf("the database ran at %.2f CPUs, %.2f requested", r.EffectiveDBCPUs, r.Cell.DBCPUs)
	}
	return true, ""
}

// loadMet says whether the cell carried the load it was offered. A cell that offered
// nothing carried nothing.
func (r psResult) loadMet() bool {
	if r.OfferedEvents <= 0 || r.OfferedReads <= 0 {
		return false
	}
	return r.Errors == 0 && r.ShedReads == 0 &&
		float64(r.AchievedEvents) >= psLoadFloor*float64(r.OfferedEvents) &&
		float64(r.AchievedReads) >= psLoadFloor*float64(r.OfferedReads)
}

// waitShare is the mean number of callers waiting for a connection over the window.
func (r psResult) waitShare() float64 {
	if r.Seconds <= 0 {
		return 0
	}
	return r.WaitDuration.Seconds() / r.Seconds
}

// trusted says whether the cell's numbers describe the cell's name: it ran at the
// requested settings and stored exactly what it accepted.
func (r psResult) trusted() bool {
	ok, _ := r.settingsHonoured()
	return ok && r.Correct
}

// startable says whether a service would start with this many writers on this pool
// (CheckWriterCount's rule: the writers are below the pool).
func (c psCell) startable() bool { return c.Writers < c.Pool }

func psInflated(got, ref time.Duration) bool {
	return ref > 0 && float64(got) >= psInflation*float64(ref)
}

// psControl is one self-check of the run. Judged is false when a cell it reads did not
// run, which is neither a pass nor a failure.
type psControl struct {
	Name   string
	Judged bool
	Holds  bool
	Detail string
}

// psPlan names the cells the controls read.
type psPlan struct {
	Reference, Undersized, Constrained, Repeat string
}

func psFind(results []psResult, name string) (psResult, bool) {
	for _, r := range results {
		if r.Cell.Name == name {
			return r, true
		}
	}
	return psResult{}, false
}

// psJudgeControls decides whether the run could see what it claims to measure. Every
// control reads the reference cell, which must itself have carried its load: contention
// is only visible against an operating point that is not already contended.
func psJudgeControls(results []psResult, plan psPlan) []psControl {
	ref, haveRef := psFind(results, plan.Reference)
	refOK := haveRef && ref.trusted() && ref.loadMet()
	refDetail := func() string {
		if !ref.trusted() {
			return "the reference cell is not trusted (settings or correctness)"
		}
		return fmt.Sprintf("the reference cell did not carry its load (%d of %d events, %d of %d reads)",
			ref.AchievedEvents, ref.OfferedEvents, ref.AchievedReads, ref.OfferedReads)
	}

	under := psControl{Name: "an undersized pool exposes contention"}
	if u, ok := psFind(results, plan.Undersized); ok && haveRef {
		under.Judged = true
		switch {
		case !refOK:
			under.Detail = refDetail()
		case !u.trusted():
			under.Detail = "the undersized cell is not trusted (settings or correctness)"
		case u.WaitCount == 0:
			under.Detail = "the undersized pool recorded no waits"
		case !u.loadMet():
			under.Holds = true
			under.Detail = fmt.Sprintf("%d waits and the load was not carried (%d of %d events)", u.WaitCount, u.AchievedEvents, u.OfferedEvents)
		case u.waitShare() >= psWaitShareVisible:
			under.Holds = true
			under.Detail = fmt.Sprintf("%d waits, %.2f callers queued on average (reference %.2f)", u.WaitCount, u.waitShare(), ref.waitShare())
		case psInflated(u.WriteP50, ref.WriteP50) || psInflated(u.ReadP99, ref.ReadP99):
			under.Holds = true
			under.Detail = fmt.Sprintf("%d waits, write p50 %s against %s, read p99 %s against %s",
				u.WaitCount, psDur(u.WriteP50), psDur(ref.WriteP50), psDur(u.ReadP99), psDur(ref.ReadP99))
		default:
			under.Detail = fmt.Sprintf("%d waits but only %.2f callers queued on average and no tail moved", u.WaitCount, u.waitShare())
		}
	}

	cpu := psControl{Name: "a CPU-constrained database exposes contention"}
	if c, ok := psFind(results, plan.Constrained); ok && haveRef {
		cpu.Judged = true
		switch {
		case !refOK:
			cpu.Detail = refDetail()
		case !c.trusted():
			cpu.Detail = "the constrained cell is not trusted (settings or correctness)"
		case c.EffectiveDBCPUs >= ref.EffectiveDBCPUs:
			cpu.Detail = fmt.Sprintf("the constrained cell ran at %.2f CPUs, the reference at %.2f", c.EffectiveDBCPUs, ref.EffectiveDBCPUs)
		case c.ThrottledSeconds <= 0:
			cpu.Detail = "the server was never throttled"
		case !c.loadMet():
			cpu.Holds = true
			cpu.Detail = fmt.Sprintf("throttled %.1f s and the load was not carried (%d of %d events)", c.ThrottledSeconds, c.AchievedEvents, c.OfferedEvents)
		case psInflated(c.WriteP50, ref.WriteP50) || psInflated(c.ReadP99, ref.ReadP99):
			cpu.Holds = true
			cpu.Detail = fmt.Sprintf("throttled %.1f s, write p50 %s against %s, read p99 %s against %s",
				c.ThrottledSeconds, psDur(c.WriteP50), psDur(ref.WriteP50), psDur(c.ReadP99), psDur(ref.ReadP99))
		default:
			cpu.Detail = fmt.Sprintf("throttled %.1f s but no tail moved and the load was carried", c.ThrottledSeconds)
		}
	}

	rep := psControl{Name: "the reference cell repeats"}
	if p, ok := psFind(results, plan.Repeat); ok && haveRef {
		rep.Judged = true
		switch {
		case !refOK:
			rep.Detail = refDetail()
		case !p.trusted() || !p.loadMet():
			rep.Detail = "the repeat is not trusted or did not carry its load"
		case psInflated(p.WriteP50, ref.WriteP50) || psInflated(ref.WriteP50, p.WriteP50) ||
			psInflated(p.ReadP99, ref.ReadP99) || psInflated(ref.ReadP99, p.ReadP99):
			rep.Detail = fmt.Sprintf("write p50 %s first and %s last, read p99 %s first and %s last",
				psDur(ref.WriteP50), psDur(p.WriteP50), psDur(ref.ReadP99), psDur(p.ReadP99))
		default:
			rep.Holds = true
			rep.Detail = fmt.Sprintf("write p50 %s first and %s last, read p99 %s first and %s last",
				psDur(ref.WriteP50), psDur(p.WriteP50), psDur(ref.ReadP99), psDur(p.ReadP99))
		}
	}
	return []psControl{under, cpu, rep}
}

// psVerdict is the smallest pool that did not stand in the way of one group of cells
// (a load profile, a pod count and a database size).
type psVerdict struct {
	Profile string
	Pods    int
	DBCPUs  float64
	// Smallest is 0 when no pool in the group qualified.
	Smallest int
	// Considered and Carried are the pools that ran trusted, and those that also carried
	// the load.
	Considered, Carried []int
	Detail              string
}

// psTolerance is the read tail a pool may show beside the best in its group and still
// count as not standing in the way: the factor the repeat control allows the same cell
// to move between two runs, and never less than 10 ms over.
func psTolerance(best time.Duration) time.Duration {
	limit := time.Duration(psInflation * float64(best))
	if floor := best + 10*time.Millisecond; limit < floor {
		limit = floor
	}
	return limit
}

// psRecommend reads the matrix cells only, and of those only the trusted ones. In each
// group the smallest sufficient pool is the smallest startable one (its writers below
// the pool, which a service checks before it starts) that carried the load, kept callers
// from queueing for a connection, and held the read tail within psTolerance of the best
// any pool in the group reached. The queueing is the direct evidence, since it is the
// pool's own count of callers it held up; the read tail is the cross-check (psInflation
// says why the write tail is not one).
func psRecommend(results []psResult) []psVerdict {
	type key struct {
		profile string
		pods    int
		cpus    float64
	}
	groups := map[key][]psResult{}
	var order []key
	for _, r := range results {
		if r.Cell.Role != psRoleMatrix || !r.trusted() {
			continue
		}
		k := key{r.Cell.Profile, r.Cell.Pods, r.Cell.DBCPUs}
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	var out []psVerdict
	for _, k := range order {
		cells := groups[k]
		sort.Slice(cells, func(i, j int) bool { return cells[i].Cell.Pool < cells[j].Cell.Pool })
		v := psVerdict{Profile: k.profile, Pods: k.pods, DBCPUs: k.cpus}
		var bestR time.Duration
		for _, r := range cells {
			v.Considered = append(v.Considered, r.Cell.Pool)
			if !r.loadMet() {
				continue
			}
			v.Carried = append(v.Carried, r.Cell.Pool)
			if bestR == 0 || r.ReadP99 < bestR {
				bestR = r.ReadP99
			}
		}
		if len(v.Carried) == 0 {
			v.Detail = "no pool size carried the load: the group is bound by something other than the pool"
			out = append(out, v)
			continue
		}
		for _, r := range cells {
			// A cell whose writers reach its pool is measured, and its tail still sets
			// the best above, but it is never the answer: a service with that pool and
			// those writers refuses to start (CheckWriterCount).
			if !r.Cell.startable() {
				continue
			}
			if r.loadMet() && r.waitShare() < psWaitShareQuiet && r.ReadP99 <= psTolerance(bestR) {
				v.Smallest = r.Cell.Pool
				break
			}
		}
		if v.Smallest == 0 {
			v.Detail = "pools carried the load, but none that a service would start with (writers below the pool) without callers queueing for a connection or a read tail well over the best"
		}
		out = append(out, v)
	}
	return out
}

// psPercentile is the nearest-rank percentile of sorted, or 0 for none.
func psPercentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(p*float64(len(sorted))+0.999999) - 1
	if rank < 0 {
		rank = 0
	}
	if rank >= len(sorted) {
		rank = len(sorted) - 1
	}
	return sorted[rank]
}

func psDur(d time.Duration) string {
	return fmt.Sprintf("%.1f ms", float64(d)/float64(time.Millisecond))
}

func psInts(v []int) string {
	if len(v) == 0 {
		return "none"
	}
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}

func psFlags(r psResult) string {
	var f []string
	if ok, why := r.settingsHonoured(); !ok {
		f = append(f, "SETTINGS NOT HONOURED ("+why+")")
	}
	if !r.Correct {
		f = append(f, "INCORRECT ("+r.CorrectDetail+")")
	}
	if !r.loadMet() {
		f = append(f, "LOAD UNMET")
	}
	if !r.Cell.startable() {
		f = append(f, "writers >= pool")
	}
	if len(f) == 0 {
		return "ok"
	}
	return strings.Join(f, "; ")
}

// psRender is the markdown report. settings are the server's and the harness's effective
// settings, already rendered as lines.
func psRender(settings []string, results []psResult, controls []psControl, verdicts []psVerdict) string {
	var b strings.Builder
	b.WriteString("## Effective settings\n\n")
	for _, s := range settings {
		b.WriteString("- " + s + "\n")
	}

	b.WriteString("\n## Load and latency\n\n")
	b.WriteString("| cell | pool req / eff | pods | writers | DB CPUs req / eff | events/s offered / achieved | backlog | reads/s offered / achieved | errors | write p50 / p99 / max ms | read p50 / p99 / max ms | verdict |\n")
	b.WriteString("| --- | --- | ---: | ---: | --- | --- | ---: | --- | ---: | --- | --- | --- |\n")
	for _, r := range results {
		sec := r.Seconds
		if sec <= 0 {
			sec = 1
		}
		fmt.Fprintf(&b, "| %s | %d / %s | %d | %d | %.2f / %.2f | %.0f / %.0f | %d | %.0f / %.0f | %d | %.1f / %.1f / %.0f | %.1f / %.1f / %.0f | %s |\n",
			r.Cell.Name, r.Cell.Pool, psInts(r.EffectivePools), r.Cell.Pods, r.Cell.Writers,
			r.Cell.DBCPUs, r.EffectiveDBCPUs,
			float64(r.OfferedEvents)/sec, float64(r.AchievedEvents)/sec, r.BacklogEvents,
			float64(r.OfferedReads)/sec, float64(r.AchievedReads)/sec, r.Errors,
			psMs(r.WriteP50), psMs(r.WriteP99), psMs(r.WriteMax),
			psMs(r.ReadP50), psMs(r.ReadP99), psMs(r.ReadMax), psFlags(r))
	}

	b.WriteString("\n## Pool and database\n\n")
	b.WriteString("| cell | pool waits | wait total ms | callers queued (mean) | in use mean / max | pod-samples saturated | server backends max | server active mean | DB CPU cores | DB throttled s (summed over CPUs) |\n")
	b.WriteString("| --- | ---: | ---: | ---: | --- | ---: | ---: | ---: | ---: | ---: |\n")
	for _, r := range results {
		fmt.Fprintf(&b, "| %s | %d | %.0f | %.2f | %.1f / %d | %.0f%% | %d | %.1f | %.2f | %.1f |\n",
			r.Cell.Name, r.WaitCount, psMs(r.WaitDuration), r.waitShare(), r.InUseMean, r.InUseMax,
			100*r.SaturatedShare, r.ServerBackendsMax, r.ServerActiveMean, r.DBCPUCores, r.ThrottledSeconds)
	}

	b.WriteString("\n## Controls\n\n")
	trusted := true
	for _, c := range controls {
		state := "NOT JUDGED"
		switch {
		case c.Judged && c.Holds:
			state = "HOLDS"
		case c.Judged:
			state = "FAILS"
		}
		if state != "HOLDS" {
			trusted = false
		}
		fmt.Fprintf(&b, "- %s: **%s**", c.Name, state)
		if c.Detail != "" {
			b.WriteString(" (" + c.Detail + ")")
		}
		b.WriteString("\n")
	}
	if !trusted {
		b.WriteString("\n**A control did not hold or was not judged: no number in this report is to be trusted.**\n")
	}

	b.WriteString("\n## Smallest pool that did not stand in the way\n\n")
	b.WriteString("| profile | pods | DB CPUs | pools run | pools that carried the load | smallest sufficient pool |\n")
	b.WriteString("| --- | ---: | ---: | --- | --- | --- |\n")
	for _, v := range verdicts {
		smallest := fmt.Sprint(v.Smallest)
		if v.Smallest == 0 {
			smallest = "none: " + v.Detail
		}
		fmt.Fprintf(&b, "| %s | %d | %.2f | %s | %s | %s |\n", v.Profile, v.Pods, v.DBCPUs, psInts(v.Considered), psInts(v.Carried), smallest)
	}
	return b.String()
}

func psMs(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
