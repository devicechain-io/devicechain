// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// This file is the READ side of an intent's evaluation history: its recorded plans, newest first,
// and the shadow report, which sums what the plans and the intent's journal say about a window.
// It writes nothing, and like the status reader it serves codes, counts, flags and times only.
//
// 🔴 THE REPORT IS RECOMPUTED FROM THE EVIDENCE, NEVER KEPT. Every number in it is a count or a sum
// over intent_plans and intent_events rows in the window, so it can be checked against those rows,
// and a report asked twice of the same window answers the same (until the window reaches now).
//
// 🔴 THE JOURNAL IS THE STATUS TIMELINE. An evaluation journals a STATUS entry whenever its
// would-be status changes and for the first status of every epoch, and every lifecycle change
// that moves the epoch journals an entry carrying the new epoch. So the status at any moment is
// the last STATUS entry of the epoch the intent was in, and an epoch with no STATUS entry yet has
// no status. Entries are ordered by id, which is their commit order (an evaluation's completion
// and a lifecycle change both lock the intent's row before they append), and an entry's time
// only measures how long a status lasted; a time earlier than its predecessor's (two clocks) is
// taken as the predecessor's, so no duration is ever negative.

// Refusal codes the history reads answer.
const (
	// CodeInvalidWindow: the report's window does not parse, or does not end after it begins.
	CodeInvalidWindow = "INVALID_WINDOW"
	// CodeWindowTooLarge: the window holds more journal entries than one report reads
	// (MaxReportEntries). Ask for a shorter window.
	CodeWindowTooLarge = "WINDOW_TOO_LARGE"
)

// MaxReportEntries is the most journal entries one shadow report reads. An intent's journal grows
// by one entry per status change, so an intent whose status flaps every evaluation can fill it in
// a few days; the report refuses rather than summing part of a window.
const MaxReportEntries = 20_000

// reportEntryCap is MaxReportEntries; a test lowers it to reach the refusal without 20,000 rows.
var reportEntryCap = MaxReportEntries

// parseStatusEventCode splits a STATUS entry's code into its state and status code. ok is false
// for a code this build does not know, which the report does not serve.
func parseStatusEventCode(s string) (state intent.State, code string, ok bool) {
	st, rest, _ := strings.Cut(s, ":")
	state = intent.State(st)
	if !servedStates[state] || !servedCode(rest) {
		return "", "", false
	}
	return state, rest, true
}

// ---- plans ----

// IntentPlanSearchResults is one page of an intent's recorded plans.
type IntentPlanSearchResults struct {
	Results    []ServedPlan
	Pagination rdb.SearchResultsPagination
}

// IntentPlans lists one intent's recorded plans, newest first, of every epoch. A plan pruned for
// age or number is not listed. A stored plan this build cannot serve (a target code it does not
// know, counts that do not total) fails the read rather than being skipped or defaulted.
func (api *Api) IntentPlans(ctx context.Context, token string, pag rdb.Pagination) (*IntentPlanSearchResults, error) {
	in, err := api.IntentByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	if pag.PageNumber < 1 {
		pag.PageNumber = 1
	}
	var total int64
	if err := api.RDB.DB(ctx).Model(&IntentPlan{}).
		Where("tenant_id = ? AND intent_id = ?", in.TenantId, int64(in.ID)).Count(&total).Error; err != nil {
		return nil, err
	}
	size := pag.EffectivePageSize()
	rows := make([]IntentPlan, 0)
	if err := api.RDB.DB(ctx).Where("tenant_id = ? AND intent_id = ?", in.TenantId, int64(in.ID)).
		Order("id DESC").Scopes(rdb.Paginate(pag)).Find(&rows).Error; err != nil {
		return nil, err
	}
	results := make([]ServedPlan, 0, len(rows))
	for i := range rows {
		sp, err := servePlan(&rows[i])
		if err != nil {
			return nil, err
		}
		results = append(results, *sp)
	}
	start := int64(pag.PageNumber-1)*int64(size) + 1
	end := start + int64(len(results)) - 1
	return &IntentPlanSearchResults{Results: results, Pagination: rdb.SearchResultsPagination{
		PageStart: clamp32(start), PageEnd: clamp32(end), TotalRecords: clamp32(total)}}, nil
}

// ---- shadow report ----

// CodeCount is how many times one code was journalled in a window.
type CodeCount struct {
	Code  string
	Count int64
}

// StatusTime is how long an intent held one would-be status within a window. State is "" for the
// time it had none: not published, suspended, or not yet evaluated in full since its last
// publish, rollback or resume.
type StatusTime struct {
	State   intent.State
	Code    string
	Seconds float64
}

// ShadowReport is what an intent's evaluations recorded over a window. Every count is of the
// desired record, never of what a device reported.
type ShadowReport struct {
	// From and To are the window as measured: From is the asked start, or the intent's creation
	// when that is later; To is the asked end, or now when that is earlier. From == To when the
	// window holds no time the intent existed in.
	From, To time.Time
	// PlansRecorded is the number of plans recorded in the window (an evaluation records one only
	// when what it observed differs from the last).
	PlansRecorded int64
	// WouldBeBulkChanges is the number of those plans whose next bulk change would have carried at
	// least one device, and WouldBeLines the devices those bulk changes would have carried.
	WouldBeBulkChanges int64
	WouldBeLines       int64
	// Refusals is each BLOCKED status the intent entered in the window, by status code: each is a
	// stretch of time the intent would have created no bulk change. Most first.
	Refusals []CodeCount
	// StatusTimes is the time in each status, longest first. They sum to To - From.
	StatusTimes []StatusTime
	// OwnerStandingChanges is each change of the owner's standing journalled in the window, by
	// the standing it changed to. Most first.
	OwnerStandingChanges []CodeCount
	// ShadowDwellSeconds is how long the intent has been in SHADOW without a break, as of the
	// answer; nil when it is not in SHADOW.
	ShadowDwellSeconds *float64
}

// ShadowReport answers what intent token's evaluations recorded in [from, to): from inclusive,
// to exclusive, to defaulting to now. It reads the plans and the journal of that window and the
// two journal entries that say where the intent stood when the window opened.
func (api *Api) ShadowReport(ctx context.Context, token string, from time.Time, to *time.Time) (*ShadowReport, error) {
	in, err := api.IntentByToken(ctx, token)
	if err != nil {
		return nil, err
	}
	db := api.RDB.DB(ctx)
	now, err := api.dbNow(db)
	if err != nil {
		return nil, err
	}
	end := now
	if to != nil {
		if !to.After(from) {
			return nil, refuse(CodeInvalidWindow, "the window must end after it begins")
		}
		if to.Before(now) {
			end = *to
		}
	} else if !now.After(from) {
		return nil, refuse(CodeInvalidWindow, "the window must begin before now")
	}
	start := from
	if in.CreatedAt.After(start) {
		start = in.CreatedAt
	}
	if start.After(end) {
		start = end
	}
	rep := &ShadowReport{From: start.UTC(), To: end.UTC(), Refusals: []CodeCount{},
		StatusTimes: []StatusTime{}, OwnerStandingChanges: []CodeCount{}}
	if in.Lifecycle == string(intent.LifecycleShadow) && in.ShadowSince.Valid {
		d := max(now.Sub(in.ShadowSince.Time).Seconds(), 0)
		rep.ShadowDwellSeconds = &d
	}
	scope := func() *gorm.DB {
		return api.RDB.DB(ctx).Where("tenant_id = ? AND intent_id = ?", in.TenantId, int64(in.ID))
	}

	// The plans of the window.
	var sums struct {
		Plans, Bulk, Lines int64
	}
	if err := scope().Model(&IntentPlan{}).
		Select("COUNT(*) AS plans, "+
			"COALESCE(SUM(CASE WHEN planned_lines > 0 THEN 1 ELSE 0 END), 0) AS bulk, "+
			"COALESCE(SUM(CASE WHEN planned_lines > 0 THEN planned_lines ELSE 0 END), 0) AS lines").
		Where("evaluated_at >= ? AND evaluated_at < ?", start, end).
		Scan(&sums).Error; err != nil {
		return nil, err
	}
	rep.PlansRecorded, rep.WouldBeBulkChanges, rep.WouldBeLines = sums.Plans, sums.Bulk, sums.Lines

	// Where the intent stood when the window opened: the epoch of the last entry before it, and the
	// last STATUS entry of that epoch.
	var opening []IntentEvent
	if err := scope().Where("at < ? AND epoch IS NOT NULL", start).Order("id DESC").Limit(1).
		Find(&opening).Error; err != nil {
		return nil, err
	}
	var tl timeline
	tl.at = start
	if len(opening) == 1 {
		tl.epoch = opening[0].Epoch
		var last []IntentEvent
		if err := scope().Where("at < ? AND kind = ? AND epoch = ?", start, EventStatus, opening[0].Epoch.Int64).
			Order("id DESC").Limit(1).Find(&last).Error; err != nil {
			return nil, err
		}
		if len(last) == 1 {
			var ok bool
			if tl.state, tl.code, ok = parseStatusEventCode(last[0].Code); !ok {
				return nil, fmt.Errorf("automation: journal entry %d holds a status this build does not know", last[0].ID)
			}
		}
	}

	var entries []IntentEvent
	if err := scope().Where("at >= ? AND at < ?", start, end).Order("id ASC").Limit(reportEntryCap + 1).
		Find(&entries).Error; err != nil {
		return nil, err
	}
	if len(entries) > reportEntryCap {
		return nil, refuse(CodeWindowTooLarge,
			"the window holds more than %d journal entries of this intent; ask for a shorter one", reportEntryCap)
	}
	refusals, standing := map[string]int64{}, map[string]int64{}
	for i := range entries {
		e := &entries[i]
		switch e.Kind {
		case EventStatus:
			state, code, ok := parseStatusEventCode(e.Code)
			if !ok || !e.Epoch.Valid {
				return nil, fmt.Errorf("automation: journal entry %d holds a status this build does not know", e.ID)
			}
			if state == intent.StateBlocked {
				refusals[code]++
			}
			if !tl.epoch.Valid {
				tl.epoch = e.Epoch
			}
			// A status of an epoch the timeline has already left (its entry stamped by a clock
			// behind the one that stamped the lifecycle change) is no status of the current one.
			if e.Epoch.Int64 == tl.epoch.Int64 {
				tl.move(e.At, state, code)
			}
		case EventOwnerStanding:
			standing[e.Code]++
		default:
			if e.Epoch.Valid && (!tl.epoch.Valid || e.Epoch.Int64 != tl.epoch.Int64) {
				// The lifecycle moved the epoch: the new epoch has no status until it journals one.
				tl.move(e.At, "", "")
				tl.epoch = e.Epoch
			}
		}
	}
	tl.move(end, "", "")
	rep.StatusTimes = tl.times()
	rep.Refusals, rep.OwnerStandingChanges = byCount(refusals), byCount(standing)
	return rep, nil
}

// timeline accumulates the time spent in each status.
type timeline struct {
	at    time.Time
	epoch sql.NullInt64
	state intent.State
	code  string
	spent map[[2]string]time.Duration
}

// move closes the current status at t and opens state/code there. A t earlier than the current
// one (an entry stamped by another clock) closes nothing.
func (tl *timeline) move(t time.Time, state intent.State, code string) {
	if tl.spent == nil {
		tl.spent = map[[2]string]time.Duration{}
	}
	if t.After(tl.at) {
		tl.spent[[2]string{string(tl.state), tl.code}] += t.Sub(tl.at)
		tl.at = t
	}
	tl.state, tl.code = state, code
}

func (tl *timeline) times() []StatusTime {
	out := make([]StatusTime, 0, len(tl.spent))
	for k, d := range tl.spent {
		if d > 0 {
			out = append(out, StatusTime{State: intent.State(k[0]), Code: k[1], Seconds: d.Seconds()})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Seconds != out[j].Seconds {
			return out[i].Seconds > out[j].Seconds
		}
		if out[i].State != out[j].State {
			return out[i].State < out[j].State
		}
		return out[i].Code < out[j].Code
	})
	return out
}

func byCount(m map[string]int64) []CodeCount {
	out := make([]CodeCount, 0, len(m))
	for c, n := range m {
		out = append(out, CodeCount{Code: c, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Code < out[j].Code
	})
	return out
}
