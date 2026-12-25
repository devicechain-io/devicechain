// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/maintwindow"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// CodeInvalidTimezone skips a target whose own time zone attribute names no zone. Falling back to
// the rollout's zone would install at an hour nobody chose for that device.
const CodeInvalidTimezone = "INVALID_TIMEZONE"

const (
	// offersPerTenant bounds the offers one pass makes for one tenant, and offerWorkers how many
	// tenants it works on at once, so a tenant with many waiting devices does not use up another's window.
	offersPerTenant = 50
	offerWorkers    = 4
	// windowLease is how long a replica that claimed an offer has before another may try.
	windowLease = time.Minute
)

// RolloutWindow is the weekly schedule a rollout's devices may be told to update in and may begin
// to install in. On an assignment, Timezone is the zone settled for that device.
type RolloutWindow struct {
	Timezone string `json:"timezone"`
	// UseDeviceTimezone reads each device's own zone; Timezone is then for devices without one.
	UseDeviceTimezone bool               `json:"useDeviceTimezone,omitempty"`
	Slots             []maintwindow.Slot `json:"slots"`
	Holidays          []string           `json:"holidays,omitempty"`
}

// TimezoneLookup finds the time zones recorded for devices: a device's own, else that of an area it is
// anchored to. A device without one is absent. An error means the answer could not be obtained.
type TimezoneLookup interface {
	DeviceTimezones(ctx context.Context, tenant string, deviceTokens []string) (map[string]string, error)
}

func (w RolloutWindow) schedule(zone string) (*maintwindow.Schedule, error) {
	s, err := maintwindow.New(zone, w.Slots)
	if err != nil {
		return nil, err
	}
	return s.WithHolidays(w.Holidays)
}

func decodeWindow(v sql.NullString) (*RolloutWindow, error) {
	if !v.Valid {
		return nil, nil
	}
	var w RolloutWindow
	if err := json.Unmarshal([]byte(v.String), &w); err != nil {
		return nil, fmt.Errorf("unreadable maintenance window: %w", err)
	}
	return &w, nil
}

// Window decodes the rollout's maintenance window, nil when it has none.
func (r UpdateRollout) Window() (*RolloutWindow, error) { return decodeWindow(r.WindowPlan) }

// WaitingUntil is when a RUNNING rollout next tells a device to update, or nil when it may do so
// now, or when that differs per device because each is judged in its own time zone.
func (r UpdateRollout) WaitingUntil(now time.Time) (*time.Time, error) {
	if r.State != RolloutRunning {
		return nil, nil
	}
	w, err := r.Window()
	if err != nil {
		return nil, err
	}
	at := now
	if r.StartAt.Valid && r.StartAt.Time.After(now) {
		at = r.StartAt.Time
	}
	if w != nil && !w.UseDeviceTimezone {
		s, err := w.schedule(w.Timezone)
		if err != nil {
			return nil, err
		}
		at = s.DispatchAfter(at)
	}
	if !at.After(now) {
		return nil, nil
	}
	return &at, nil
}

// installSchedule is the window an assignment may be installed in, nil when it has none.
func (a UpdateAssignment) installSchedule() (*maintwindow.Schedule, *RolloutWindow, error) {
	w, err := decodeWindow(a.InstallWindow)
	if err != nil || w == nil {
		return nil, nil, err
	}
	s, err := w.schedule(w.Timezone)
	return s, w, err
}

// InstallOpening is the window a device is in or waits for, before it begins to install.
type InstallOpening struct {
	Timezone string
	maintwindow.Interval
}

// InstallOpening returns the assignment's current or next window, nil when it has none or when it
// no longer matters because the device began to install or the update ended.
func (v UpdateAssignmentView) InstallOpening(now time.Time) (*InstallOpening, error) {
	s, w, err := v.Assignment.installSchedule()
	if err != nil || s == nil || v.Assignment.SupersededAt.Valid || !beforeInstall(v.Attempt.State) {
		return nil, err
	}
	return &InstallOpening{Timezone: w.Timezone, Interval: s.Next(now)}, nil
}

// InstallOpeningNow is InstallOpening by this service's clock.
func (api *Api) InstallOpeningNow(v UpdateAssignmentView) (*InstallOpening, error) {
	return v.InstallOpening(api.now())
}

// RolloutWaitingUntil is WaitingUntil by this service's clock.
func (api *Api) RolloutWaitingUntil(r UpdateRollout) (*time.Time, error) {
	return r.WaitingUntil(api.now())
}

func beforeInstall(state string) bool {
	switch ota.State(state) {
	case ota.StateQueued, ota.StateInitiated, ota.StateDownloading, ota.StateDownloaded, ota.StateVerified:
		return true
	}
	return false
}

func (api *Api) validateSchedule(req RolloutCreateRequest) error {
	if req.Window == nil {
		return nil
	}
	if req.Window.UseDeviceTimezone && api.Timezones == nil {
		return refuse(CodeInvalidRollout, "window: device time zones cannot be read: device-management is not configured")
	}
	if _, err := req.Window.schedule(req.Window.Timezone); err != nil {
		return refuse(CodeInvalidRollout, "window: %v", err)
	}
	return nil
}

// openTargets judges targets in their own time zones and splits them: those whose window is open, or
// whose zone does not exist (dispatch skips them), and for the rest when each one's window opens.
func (api *Api) openTargets(ctx context.Context, tenant string, w *RolloutWindow, targets []UpdateRolloutTarget) (open []candidate, held map[time.Time][]uint, err error) {
	if api.Timezones == nil {
		return nil, nil, errors.New("device time zones cannot be read: the lookup is not configured")
	}
	tokens := make([]string, len(targets))
	for i, t := range targets {
		tokens[i] = t.DeviceToken
	}
	zones, err := api.Timezones.DeviceTimezones(ctx, tenant, tokens)
	if err != nil {
		return nil, nil, err
	}
	now := api.now()
	held = map[time.Time][]uint{}
	for _, t := range targets {
		c := candidate{target: t}
		c.settleWindow(w, zones[t.DeviceToken])
		if c.schedule != nil && !c.schedule.OpenAt(now) {
			at := c.schedule.Next(now).Start.UTC()
			held[at] = append(held[at], t.ID)
			continue
		}
		open = append(open, c)
	}
	return open, held, nil
}

// settleWindow fixes the zone a candidate's window is judged in: its own, or the rollout's for "".
func (c *candidate) settleWindow(w *RolloutWindow, zone string) {
	own := RolloutWindow{Timezone: cmp.Or(zone, w.Timezone), Slots: w.Slots, Holidays: w.Holidays}
	s, err := own.schedule(own.Timezone)
	if err != nil {
		// The slots and holidays were validated at creation, so what is left is the zone.
		c.badTimezone = own.Timezone
		return
	}
	c.window, c.schedule = &own, s
}

// The window columns that only pace the platform's own work are written through these: they are not
// an operator's change, so they leave no audit entry.
type targetNotBefore struct {
	ID uint
	rdb.TenantScoped
	NotBefore sql.NullTime
}

func (targetNotBefore) TableName() string { return "update_rollout_targets" }
func (targetNotBefore) AuditExempt() bool { return true }

type assignmentWindowDue struct {
	ID uint
	rdb.TenantScoped
	WindowDueAt sql.NullTime
}

func (assignmentWindowDue) TableName() string { return "update_assignments" }
func (assignmentWindowDue) AuditExempt() bool { return true }

type attemptWindowHold struct {
	ID uint
	rdb.TenantScoped
	Version         int64
	WindowHoldUntil sql.NullTime
}

func (attemptWindowHold) TableName() string { return "update_attempts" }
func (attemptWindowHold) AuditExempt() bool { return true }

// holdTargets leaves targets PENDING until their own window opens.
func holdTargets(db *gorm.DB, ids []uint, until time.Time) error {
	return db.Model(&targetNotBefore{}).Where("id IN ? AND status = ?", ids, TargetPending).
		Update("not_before", until.UTC()).Error
}

// offerAllowed holds for an assignment that a RUNNING rollout still wants installed. A paused or
// aborted rollout makes no first offer.
const offerAllowed = "EXISTS (SELECT 1 FROM update_rollout_targets t JOIN update_rollouts r ON r.id = t.rollout_id AND r.tenant_id = t.tenant_id " +
	"WHERE t.assignment_id = update_assignments.id AND t.tenant_id = update_assignments.tenant_id AND r.state = '" + RolloutRunning + "')"

func dueOffers(q *gorm.DB, now time.Time) *gorm.DB {
	return q.Where("window_due_at <= ? AND "+offerAllowed, now)
}

// AdvanceWindows offers updates to devices that have not been heard from: at the next opening, and a
// minute after an offer that was not sent. Every replica runs it: an offer is claimed by moving its
// due time, so one replica sends it, and one that could not be sent is due again after windowLease.
// Each pass starts with another tenant.
func (api *Api) AdvanceWindows(ctx context.Context) (AdvanceResult, error) {
	var out AdvanceResult
	tenants, err := api.RDB.TenantsWithMatching(ctx, &assignmentWindowDue{}, func(q *gorm.DB) *gorm.DB { return dueOffers(q, api.now()) })
	if err != nil || len(tenants) == 0 {
		return out, err
	}
	first := int(api.offerTurn.Add(1) % uint64(len(tenants)))
	var mu sync.Mutex
	_, err = core.ForEachTenantN(ctx, slices.Concat(tenants[first:], tenants[:first]), offerWorkers, func(ctx context.Context, tenant string) error {
		if api.TenantDeleted != nil && api.TenantDeleted(tenant) {
			return nil
		}
		var due []assignmentWindowDue
		if err := dueOffers(api.RDB.DB(ctx).Select("id"), api.now()).Order("window_due_at ASC, id ASC").Limit(offersPerTenant).Find(&due).Error; err != nil {
			return err
		}
		for _, d := range due {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			err := api.advanceWindow(ctx, d.ID)
			mu.Lock()
			out.Stepped++
			if err != nil {
				out.Failed++
				log.Warn().Err(err).Uint("assignment", d.ID).Msg("An update could not be offered in its maintenance window; it is retried.")
			}
			mu.Unlock()
		}
		return nil
	})
	return out, err
}

func (api *Api) advanceWindow(ctx context.Context, id uint) error {
	now := api.now()
	lease := dueAfterLease(now)
	claim := dueOffers(api.RDB.DB(ctx).Model(&assignmentWindowDue{}).Where("id = ?", id), now).Update("window_due_at", lease)
	if claim.Error != nil || claim.RowsAffected == 0 {
		return claim.Error
	}
	scope, err := api.issuers().capture(ctx)
	if err != nil {
		return err
	}
	var asg []UpdateAssignment
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &asg, "id", []uint{id}); err != nil || len(asg) == 0 {
		return err
	}
	views, err := api.viewsOf(ctx, asg)
	if err != nil {
		return err
	}
	v := views[0]
	opening, err := v.InstallOpening(now)
	if err != nil {
		return err
	}
	var next sql.NullTime
	switch {
	case opening == nil || v.Attempt.State != string(ota.StateQueued): // the device answered, and asks for itself from here on
	case opening.Start.After(now):
		next = sql.NullTime{Time: opening.Start.UTC(), Valid: true}
	default:
		if err := api.publishCurrentAssignment(ctx, &v, scope); err != nil {
			return err
		}
		next = sql.NullTime{Time: opening.End.UTC(), Valid: true}
	}
	return api.moveDue(ctx, id, lease, next)
}

// dueAfterLease is stored and compared for equality, so it has the database's precision.
func dueAfterLease(now time.Time) time.Time {
	return now.Add(windowLease).UTC().Truncate(time.Microsecond)
}

// moveDue sets when an assignment is offered next, unless someone else moved it since `from`.
func (api *Api) moveDue(ctx context.Context, id uint, from time.Time, next sql.NullTime) error {
	return api.RDB.DB(ctx).Model(&assignmentWindowDue{}).Where("id = ? AND window_due_at = ?", id, from).
		Update("window_due_at", next).Error
}

// offerFirst sends a new assignment and, once it is sent, moves its next offer from "soon", which
// covers a crash before this point, to the end of the opening.
func (api *Api) offerFirst(ctx context.Context, v *UpdateAssignmentView, scope issuerScope) {
	err := api.publishCurrentAssignment(ctx, v, scope)
	due := v.Assignment.WindowDueAt
	if err != nil || !due.Valid {
		return
	}
	if opening, err := v.InstallOpening(api.now()); err == nil && opening != nil {
		if err := api.moveDue(ctx, v.Assignment.ID, due.Time, sql.NullTime{Time: opening.End.UTC(), Valid: true}); err != nil {
			log.Warn().Err(err).Str("assignment", v.Assignment.Token).Msg("The next offer of an update could not be moved; it is offered again in a minute.")
		}
	}
}

// errOfferHeld: a device that has not been heard from is not offered the update now.
var errOfferHeld = errors.New("the update is not offered now: its maintenance window is closed or its rollout is not running")

// sendableOpening returns the bounds an assignment goes out with now, nil when it has none. It refuses
// a first offer outside the window or for a rollout that is not running.
func (api *Api) sendableOpening(ctx context.Context, v *UpdateAssignmentView) (*InstallOpening, error) {
	now := api.now()
	opening, err := v.InstallOpening(now)
	if err != nil || opening == nil || v.Attempt.State != string(ota.StateQueued) {
		return opening, err
	}
	var allowed int64
	if !opening.Start.After(now) {
		if err := api.RDB.DB(ctx).Model(&assignmentWindowDue{}).Where("id = ? AND "+offerAllowed, v.Assignment.ID).Count(&allowed).Error; err != nil {
			return nil, err
		}
	}
	if allowed == 0 {
		return nil, errOfferHeld
	}
	return opening, nil
}

// cancelUnanswered ends the updates of an aborted rollout that wait for a window and that no device
// has answered for, unless another live rollout wants the same one. A device that did receive the
// offer is told to drop it when it asks for the download.
func (api *Api) cancelUnanswered(tx *gorm.DB, rolloutID uint) error {
	var rows []UpdateAttempt
	if err := tx.Where("state = ?", string(ota.StateQueued)).Where("assignment_id IN (SELECT a.id FROM update_assignments a "+
		"JOIN update_rollout_targets t ON t.assignment_id = a.id AND t.tenant_id = a.tenant_id WHERE t.rollout_id = ? AND a.install_window IS NOT NULL "+
		"AND NOT EXISTS (SELECT 1 FROM update_rollout_targets o JOIN update_rollouts r ON r.id = o.rollout_id AND r.tenant_id = o.tenant_id "+
		"WHERE o.assignment_id = a.id AND o.tenant_id = a.tenant_id AND r.id <> ? AND r.state IN ?))",
		rolloutID, rolloutID, []string{RolloutRunning, RolloutPaused}).Order("id ASC").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		next, err := ota.Cancel(row.ToOTA(""), api.now())
		if err != nil {
			return err
		}
		// A lost write means the device answered at this moment: it is left to finish, like the others.
		if _, err := api.saveAttempt(tx, row, next); err != nil {
			return err
		}
	}
	return nil
}

// windowExpiry is when an attempt last heard from at `last` runs out of time under a window. Time
// while the window is closed does not count, because the device was asked to wait: a stage that ran
// out inside the opening it was last heard in is over as it would be without a window, and any other
// gets the deadline again from the next opening, or that whole opening when the deadline is longer.
func windowExpiry(s *maintwindow.Schedule, last time.Time, deadline time.Duration) time.Time {
	opening := s.Next(last)
	if !opening.Start.After(last) {
		if end := last.Add(deadline); !end.After(opening.End) {
			return end
		}
		opening = s.Next(opening.End)
	}
	if end := opening.Start.Add(deadline); end.Before(opening.End) {
		return end
	}
	return opening.End
}

// holdForWindow reports whether an attempt whose stage deadline passed is only waiting for its
// window, and records until when so the sweep does not read it again on every pass.
func (api *Api) holdForWindow(ctx context.Context, asg UpdateAssignment, row UpdateAttempt, now time.Time) (bool, error) {
	if !beforeInstall(row.State) {
		return false, nil
	}
	s, _, err := asg.installSchedule()
	if err != nil || s == nil {
		return false, err
	}
	var deadline time.Duration
	for _, g := range deadlineGroups(api.Policy) {
		for _, state := range g.states {
			if state == row.State {
				deadline = g.after
			}
		}
	}
	until := windowExpiry(s, row.LastReportAt, deadline)
	if !now.Before(until) {
		return false, nil
	}
	return true, api.RDB.DB(ctx).Model(&attemptWindowHold{}).Where("id = ? AND version = ?", row.ID, row.Version).
		Update("window_hold_until", until.UTC()).Error
}
