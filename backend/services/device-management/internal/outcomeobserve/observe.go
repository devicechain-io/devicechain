// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"context"
	"errors"
	"fmt"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
)

func Observe(ctx context.Context, api *model.Api, broker *messaging.NatsManager, b outcome.Batch) outcome.Answer {
	fail := outcome.Answer{Position: b.After, Reason: outcome.Unavailable}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || !b.ValidSize() {
		return fail
	}
	rules := make([]outcome.Spec, len(b.Targets))
	for i, t := range b.Targets {
		s, err := outcome.ParseCandidate([]byte(t.Spec))
		if err != nil || intent.ValidateToken("token", t.Token) != nil || t.Version < 1 {
			return fail
		}
		rules[i] = s
	}
	ctx, cancel := context.WithTimeout(ctx, intentseam.PreviewTimeout)
	defer cancel()
	snapshot := func() ([]outcome.Facts, error) {
		rows := make([]outcome.Facts, len(rules))
		err := api.IntentSeam.Run(ctx, api.RDB.DB(ctx), intentseam.OpCounts, func(tx *gorm.DB) (bool, error) {
			c, inc := rdb.ObserveFreshTenantIncarnation(tx.Statement.Context)
			if err := rdb.CheckTenantFence(c, tx, tenant); err != nil {
				return false, err
			}
			if !inc.Known || !inc.Epoch.Equal(b.Epoch) {
				return true, gorm.ErrRecordNotFound
			}
			for i, s := range rules {
				f, err := model.OutcomeFacts(tx, s)
				if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, unitswap.ErrBlocked) {
					continue
				}
				if err != nil && !errors.Is(err, model.ErrOutcomeBaseline) {
					return true, err
				}
				t := b.Targets[i]
				if f.Incarnation == t.Incarnation && f.Generation == t.Generation {
					rows[i] = f
				}
			}
			return false, nil
		})
		return rows, err
	}
	before, err := snapshot()
	if err != nil {
		return fail
	}
	bind := func(i int, f outcome.Facts, w outcome.Window, pos Position) (string, error) {
		t := b.Targets[i]
		w.Binding = ""
		return ledger.Digest([]any{tenant, pos, rules[i].Digest(), outcome.Result{Token: t.Token, Version: t.Version, Facts: f, Window: w}})
	}
	targets := map[string]Target{}
	changed := make([]bool, len(before))
	for i, f := range before {
		t := b.Targets[i]
		pos := b.After
		pos.Sequence = max(pos.Sequence, t.Start)
		want, err := bind(i, f, t.Window, pos)
		if err != nil {
			return fail
		}
		changed[i] = t.Response == nil && t.Window.Binding != "" && (t.Window.High == nil || want != t.Window.Binding || b.After == (Position{}))
		if f.KeyGeneration == 0 || changed[i] {
			continue
		}
		p := rules[i].Parameters()
		metrics := append(targets[f.Device].Metrics, Metric{p.Measurement, f.Measurement}, Metric{p.SettingMeasurement.Name, f.Setting})
		targets[f.Device] = Target{f.Incarnation, f.Generation, f.Profile, metrics}
	}
	events, head, err := Read(ctx, broker, rdb.TenantIncarnation{Epoch: b.Epoch, Known: true}, targets, b.After)
	if err != nil {
		fail.Reason = outcome.Unavailable
		if errors.Is(err, ErrOversized) || errors.Is(err, ErrEvicted) || errors.Is(err, ErrRecreated) || errors.Is(err, ErrRouting) {
			fail.Reason = outcome.ResetRequired
		}
		return fail
	}
	after, err := snapshot()
	if err != nil {
		return fail
	}
	a := outcome.Answer{Complete: true, Position: head}
	for i, f := range before {
		t, s := b.Targets[i], rules[i]
		row := outcome.Result{Token: t.Token, Version: t.Version, Facts: f, Window: t.Window}
		if f.Device == "" || after[i].Device == "" {
			a.Rows = append(a.Rows, outcome.Result{Token: t.Token, Version: t.Version, Reason: outcome.TargetChanged})
			continue
		}
		if t.Start > head.Sequence {
			fail.Reason = outcome.ResetRequired
			return fail
		}
		if after[i].KeyGeneration == 0 {
			a.Rows = append(a.Rows, outcome.Result{Token: t.Token, Version: t.Version, Reason: outcome.Unavailable})
			continue
		}
		if changed[i] || f != after[i] {
			a.Rows = append(a.Rows, outcome.Result{Token: t.Token, Version: t.Version, Reason: outcome.BaselineChanged, Facts: after[i]})
			continue
		}
		if t.Window.Binding == "" || t.Window.High == nil {
			row.Window = outcome.Window{Frame: outcome.Frame{High: new(outcome.Watermarks)}}
		}
		for _, e := range events {
			if e.Device == f.Device && e.Sequence > t.Start {
				reduce(s, &row, e, t.Response)
			}
		}
		row.Window.Binding, err = bind(i, f, row.Window, head)
		if err != nil {
			return fail
		}
		a.Rows = append(a.Rows, row)
	}
	return a
}

func reduce(s outcome.Spec, r *outcome.Result, e Observation, response *outcome.Response) {
	p, w := s.Parameters(), &r.Window
	setting := e.Name == p.SettingMeasurement.Name && *e.Classifier == r.Setting
	scale := p.Scale
	if setting {
		scale = p.SettingMeasurement.Scale
	} else if e.Name != p.Measurement || *e.Classifier != r.Measurement {
		return
	}
	m := outcome.Sample{Raw: e.Value, Source: e.Source, Sequence: e.Sequence, Member: e.Member}
	m.ID = fmt.Sprintf("%x/%d/%s", e.EventID, e.Entry, e.Name)
	m.At, m.Received = e.At, e.Received
	if e.Unit != nil {
		m.Unit = *e.Unit
	}
	v := outcome.FeedbackValue(m.Raw, scale)
	if v != nil {
		m.Value, m.Exact = *v, true
	}
	late := false
	if setting {
		w.Actual = m
	} else {
		// Maxima are independent. Even an out-of-order reading can advance
		// one clock. Inspect it for conflicts but never count it in a streak.
		h := *w.High
		late = !m.At.After(h.At) || !m.Received.After(h.Received)
		if m.At.After(h.At) {
			h.At = m.At
		}
		if m.Received.After(h.Received) {
			h.Received = m.Received
		}
		w.High = &h
		if late {
			w.Readings = nil
		}
		w.Readings = append(w.Readings, m)
		w.Readings = w.Readings[max(0, len(w.Readings)-2):]
	}
	inputs := w.Evidence(r.AppliedAt())
	if late {
		w.Readings = nil
	}
	var d outcome.Decision
	if response != nil {
		progress := response.Progress
		d = response.Observe(s, inputs, e.Received)
		if late {
			response.Progress = progress
		}
	} else {
		d = outcome.Evaluate(s, r.Value, inputs, nil, e.Received)
	}
	if d.Action == outcome.Refuse && d.Reason != "BASELINE" && w.Conflict == nil {
		w.Conflict = new(w.Frame)
	}
}
