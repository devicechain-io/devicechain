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
	"time"

	"github.com/devicechain-io/dc-microservice/maintwindow"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// A pod of a release that does not know schedules can run beside this one during an upgrade. So that it
// leaves a rollout with a schedule alone, max_in_flight and current_cohort are stored negative: it
// finds no free slot, and no device in the current cohort to judge. The hooks below are the only
// place that converts, so the fields always read as they were given.

func (r UpdateRollout) scheduled() bool { return r.StartAt.Valid || r.WindowPlan.Valid }

// storedCohort is what the current_cohort column holds for cohort n.
func (r UpdateRollout) storedCohort(n int) int {
	if r.scheduled() {
		return -n - 1
	}
	return n
}

func (r *UpdateRollout) BeforeCreate(*gorm.DB) error {
	if r.scheduled() {
		r.MaxInFlight = -r.MaxInFlight
	}
	r.CurrentCohort = r.storedCohort(r.CurrentCohort)
	return nil
}

func (r *UpdateRollout) AfterCreate(tx *gorm.DB) error { return r.AfterFind(tx) }

func (r *UpdateRollout) AfterFind(*gorm.DB) error {
	if r.MaxInFlight < 0 {
		r.MaxInFlight = -r.MaxInFlight
	}
	if r.CurrentCohort < 0 {
		r.CurrentCohort = -r.CurrentCohort - 1
	}
	return nil
}

// CodeInvalidTimezone skips a target whose own time zone attribute names no zone. Falling back to
// the rollout's zone would install at an hour nobody chose for that device.
const CodeInvalidTimezone = "INVALID_TIMEZONE"

// RolloutWindow is the weekly schedule a rollout's devices may be told to update in.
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

// RolloutWaitingUntil is WaitingUntil by this service's clock.
func (api *Api) RolloutWaitingUntil(r UpdateRollout) (*time.Time, error) {
	return r.WaitingUntil(api.now())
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

// A column that only paces the platform's own work is written through this: it is not an operator's
// change, so it leaves no audit entry.
type targetNotBefore struct {
	ID uint
	rdb.TenantScoped
	NotBefore sql.NullTime
}

func (targetNotBefore) TableName() string { return "update_rollout_targets" }
func (targetNotBefore) AuditExempt() bool { return true }

// holdTargets leaves targets PENDING until their own window opens.
func holdTargets(db *gorm.DB, ids []uint, until time.Time) error {
	return db.Model(&targetNotBefore{}).Where("id IN ? AND status = ?", ids, TargetPending).
		Update("not_before", until.UTC()).Error
}
