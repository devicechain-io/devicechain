// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	// windowsPerPass bounds how many assignments one pass tells about their next window.
	windowsPerPass = 500
	// windowLease is how long a replica that claimed one has before another may try.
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

// TimezoneLookup finds the time zone recorded for a device: its own, else that of an area it is
// anchored to, else "". An error means the answer could not be obtained.
type TimezoneLookup interface {
	DeviceTimezone(ctx context.Context, tenant, deviceToken string, anchors []string) (string, error)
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

// settleWindow fixes the zone a candidate's window is judged in.
func (api *Api) settleWindow(ctx context.Context, tenant string, w *RolloutWindow, c *candidate) error {
	if w == nil {
		return nil
	}
	own := RolloutWindow{Timezone: w.Timezone, Slots: w.Slots, Holidays: w.Holidays}
	if w.UseDeviceTimezone && c.found {
		if api.Timezones == nil {
			return errors.New("device time zones cannot be read: the lookup is not configured")
		}
		zone, err := api.Timezones.DeviceTimezone(ctx, tenant, c.target.DeviceToken, c.facts.Anchors)
		if err != nil {
			return err
		}
		if zone != "" {
			own.Timezone = zone
		}
	}
	s, err := own.schedule(own.Timezone)
	if err != nil {
		// The slots and holidays were validated at creation, so what is left is the zone.
		c.badTimezone = own.Timezone
		return nil
	}
	c.window, c.schedule = &own, s
	return nil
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

// holdTarget leaves a target PENDING until its own window opens.
func holdTarget(tx *gorm.DB, id uint, until time.Time) error {
	return tx.Model(&targetNotBefore{}).Where("id = ? AND status = ?", id, TargetPending).
		Update("not_before", until.UTC()).Error
}

// AdvanceWindows tells devices about their next maintenance window when the last one they were told
// about has passed, and offers a waiting update when its window opens. Every replica runs it: each
// assignment is claimed by moving its due time, so one replica sends, and an assignment whose
// message could not be sent is due again after windowLease.
func (api *Api) AdvanceWindows(ctx context.Context) (AdvanceResult, error) {
	var out AdvanceResult
	now := api.now()
	// 🔴 A TENANT-ISOLATION BYPASS, and it is one SELECT of ids and tenants, as in AdvanceRollouts.
	// Which windows are due is a question across every tenant; advanceWindow claims and sends each one
	// under core.WithTenant(that assignment's own tenant).
	var due []assignmentWindowDue
	if err := api.RDB.DB(core.WithSystemContext(ctx)).Select("id", "tenant_id").Where("window_due_at <= ?", now).
		Order("window_due_at ASC, id ASC").Limit(windowsPerPass).Find(&due).Error; err != nil {
		return out, err
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.Stepped++
		if err := api.advanceWindow(core.WithTenant(ctx, d.TenantId), d.TenantId, d.ID, now); err != nil {
			out.Failed++
			log.Warn().Err(err).Uint("assignment", d.ID).Msg("A device could not be told about its maintenance window; it is retried.")
		}
	}
	return out, nil
}

func (api *Api) advanceWindow(ctx context.Context, tenant string, id uint, now time.Time) error {
	claim := api.RDB.DB(ctx).Model(&assignmentWindowDue{}).Where("id = ? AND window_due_at <= ?", id, now).
		Update("window_due_at", now.Add(windowLease))
	if claim.Error != nil || claim.RowsAffected == 0 || api.TenantDeleted != nil && api.TenantDeleted(tenant) {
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
	case opening == nil || v.Attempt.CancelRequested: // nothing more to say
	case opening.Start.After(now) && v.Attempt.State == string(ota.StateQueued):
		next = sql.NullTime{Time: opening.Start.UTC(), Valid: true}
	default:
		if err := api.publishCurrentAssignment(ctx, &v, scope); err != nil {
			return err
		}
		next = sql.NullTime{Time: opening.End.UTC(), Valid: true}
	}
	return api.RDB.DB(ctx).Model(&assignmentWindowDue{}).Where("id = ?", id).Update("window_due_at", next).Error
}

// windowMessage frames the update.window that goes ahead of an assignment. offer is false for an
// update the device has not been told about while its window is closed: it is offered at the opening.
func (api *Api) windowMessage(v *UpdateAssignmentView) (body []byte, offer bool, err error) {
	now := api.now()
	opening, err := v.InstallOpening(now)
	if err != nil || opening == nil {
		return nil, err == nil, err
	}
	if opening.Start.After(now) && v.Attempt.State == string(ota.StateQueued) {
		return nil, false, nil
	}
	body, err = ota.EncodeUpdateWindow(v.Attempt.Token, v.Assignment.Token, opening.Start, opening.End)
	return body, err == nil, err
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
