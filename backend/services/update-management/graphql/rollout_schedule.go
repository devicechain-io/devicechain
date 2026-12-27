// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"time"

	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/maintwindow"
	"github.com/devicechain-io/dc-update-management/model"
)

type rolloutWindowInput struct {
	Timezone          string
	UseDeviceTimezone *bool
	Slots             []struct {
		Day             string
		Start           string
		DurationMinutes int32
	}
	Holidays *[]string
}

func (in *rolloutWindowInput) window() *model.RolloutWindow {
	if in == nil {
		return nil
	}
	w := &model.RolloutWindow{Timezone: in.Timezone, UseDeviceTimezone: in.UseDeviceTimezone != nil && *in.UseDeviceTimezone}
	if in.Holidays != nil {
		w.Holidays = *in.Holidays
	}
	for _, s := range in.Slots {
		w.Slots = append(w.Slots, maintwindow.Slot{Day: s.Day, Start: s.Start, DurationMinutes: int(s.DurationMinutes)})
	}
	return w
}

func (r *UpdateRolloutResolver) StartAt() *string {
	if !r.M.Rollout.StartAt.Valid {
		return nil
	}
	return gqlcore.FormatTime(r.M.Rollout.StartAt.Time)
}

func (r *UpdateRolloutResolver) Window() (*rolloutWindowResolver, error) {
	w, err := r.M.Rollout.Window()
	if err != nil || w == nil {
		return nil, err
	}
	return &rolloutWindowResolver{*w}, nil
}

func (r *UpdateRolloutResolver) WaitingUntil() (*string, error) {
	at, err := r.api.RolloutWaitingUntil(r.M.Rollout)
	if err != nil || at == nil {
		return nil, err
	}
	return gqlcore.FormatTime(*at), nil
}

type rolloutWindowResolver struct{ w model.RolloutWindow }

func (r *rolloutWindowResolver) Timezone() string        { return r.w.Timezone }
func (r *rolloutWindowResolver) UseDeviceTimezone() bool { return r.w.UseDeviceTimezone }
func (r *rolloutWindowResolver) Holidays() []string      { return append([]string{}, r.w.Holidays...) }
func (r *rolloutWindowResolver) Slots() []windowSlotResolver {
	out := make([]windowSlotResolver, 0, len(r.w.Slots))
	for _, s := range r.w.Slots {
		out = append(out, windowSlotResolver{s})
	}
	return out
}

type windowSlotResolver struct{ s maintwindow.Slot }

func (r windowSlotResolver) Day() string            { return r.s.Day }
func (r windowSlotResolver) Start() string          { return r.s.Start }
func (r windowSlotResolver) DurationMinutes() int32 { return int32(r.s.DurationMinutes) }

func (r *updateRolloutTargetResolver) NotBefore() *string {
	if r.m.Target.Status != model.TargetPending || !r.m.Target.NotBefore.Valid {
		return nil
	}
	return gqlcore.FormatTime(r.m.Target.NotBefore.Time)
}

func (r *UpdateAssignmentResolver) InstallWindow() (*installWindowResolver, error) {
	o, err := r.api.InstallOpeningNow(r.M)
	if err != nil || o == nil {
		return nil, err
	}
	return &installWindowResolver{*o}, nil
}

type installWindowResolver struct{ o model.InstallOpening }

func (r *installWindowResolver) Timezone() string { return r.o.Timezone }
func (r *installWindowResolver) OpensAt() string  { return r.o.Start.UTC().Format(time.RFC3339) }
func (r *installWindowResolver) ClosesAt() string { return r.o.End.UTC().Format(time.RFC3339) }
