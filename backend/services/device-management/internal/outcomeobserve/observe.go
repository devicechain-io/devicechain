// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package outcomeobserve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

func Observe(ctx context.Context, api *model.Api, broker *messaging.NatsManager, b outcome.Batch) outcome.Answer {
	fail := outcome.Answer{Position: b.After, Reason: outcome.TargetChanged}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || !b.ValidSize() {
		return fail
	}
	rules := make([]outcome.Spec, len(b.Targets))
	for i, t := range b.Targets {
		// Publication approval belongs to automation. Validate the declared
		// shape here, then match it against the published profile in SQL.
		var p outcome.Profile
		if intent.ValidateToken("token", t.Token) != nil || t.Version < 1 || json.Unmarshal([]byte(t.Spec), &p) != nil {
			return fail
		}
		s, err := outcome.Parse([]byte(t.Spec), p)
		if err != nil {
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
				if err != nil {
					return true, err
				}
				t := b.Targets[i]
				if f.Incarnation != t.Incarnation || f.Generation != t.Generation {
					return true, gorm.ErrRecordNotFound
				}
				rows[i] = f
			}
			return false, nil
		})
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			fail.Reason = outcome.Unavailable
		}
		return rows, err
	}
	before, err := snapshot()
	if err != nil {
		return fail
	}
	targets := map[string]Target{}
	for i, f := range before {
		p := rules[i].Parameters()
		metrics := append(targets[f.Device].Metrics, Metric{p.Measurement, f.Measurement}, Metric{p.SettingMeasurement.Name, f.Setting})
		targets[f.Device] = Target{f.Incarnation, f.Generation, f.Profile, metrics}
	}
	events, head, err := Read(ctx, broker, rdb.TenantIncarnation{Epoch: b.Epoch, Known: true}, targets, b.After)
	if err != nil {
		fail.Reason = outcome.Unavailable
		if errors.Is(err, ErrEvicted) || errors.Is(err, ErrRecreated) || errors.Is(err, ErrRouting) {
			fail.Reason = outcome.ResetRequired
		}
		return fail
	}
	after, err := snapshot()
	if err != nil || !slices.Equal(before, after) {
		return fail
	}
	a := outcome.Answer{Complete: true, Position: head}
	for i, f := range before {
		t, s := b.Targets[i], rules[i]
		row := outcome.Result{Token: t.Token, Version: t.Version, Facts: f, Window: t.Window}
		bind := func(pos Position) (string, error) {
			row.Window.Binding = ""
			return ledger.Digest([]any{tenant, pos, s.Digest(), row})
		}
		if t.Window.Binding != "" {
			if want, err := bind(b.After); err != nil || want != t.Window.Binding || b.After == (Position{}) {
				return fail
			}
		} else {
			row.Window = outcome.Window{}
		}
		for _, e := range events {
			if e.Device == f.Device {
				reduce(s, &row, e)
			}
		}
		row.Window.Binding, err = bind(head)
		if err != nil {
			return fail
		}
		a.Rows = append(a.Rows, row)
	}
	return a
}

func reduce(s outcome.Spec, r *outcome.Result, e Observation) {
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
	if setting {
		w.Actual = m
	} else {
		w.Readings = append(w.Readings, m)
		w.Readings = w.Readings[max(0, len(w.Readings)-2):]
	}
	var applied time.Time
	if r.ReportStatus == string(model.ConfigurationApplied) && r.ReportRevision == r.Revision && r.ReportDigest == r.Digest {
		applied = r.ReportedAt
	}
	if d := outcome.Evaluate(s, r.Value, w.Evidence(applied), nil, e.Received); d.Action == outcome.Refuse && d.Reason != "BASELINE" && w.Conflict == nil {
		w.Conflict = new(w.Frame)
	}
}
