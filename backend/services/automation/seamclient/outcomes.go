// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"context"
	"encoding/json"
	"reflect"

	"github.com/devicechain-io/dc-microservice/outcome"
)

const inspectQuery = `query InspectOutcomeTarget($spec: String!) {
  inspectOutcomeTarget(spec: $spec)
}`

var inspectDocument = Document{Op: OpOutcomes, Field: "inspectOutcomeTarget", Text: inspectQuery}

func (c *Client) InspectOutcomeTarget(ctx context.Context, spec string) (x outcome.Inspection, err error) {
	var wire string
	err = c.query(ctx, inspectDocument, map[string]any{"spec": spec}, &wire, func(present bool) (bool, error) {
		if !present || !outcome.Decode(wire, &x) || x.ActingAvailable != (len(x.Reasons) == 0) || x.ActingAvailable && !x.TrialAllowed {
			return false, malformed(inspectDocument, "invalid outcome inspection")
		}
		return !x.TrialAllowed, nil
	})
	return x, err
}

const outcomesQuery = `query IntentSeamOutcomes($request: String!) {
  observeOutcomes(request: $request)
}`

var outcomesDocument = Document{Op: OpOutcomes, Field: "observeOutcomes", Text: outcomesQuery}

// ObserveOutcomes preserves model.ErrSeamUnserved from query during rolling upgrades.
func (c *Client) ObserveOutcomes(ctx context.Context, b outcome.Batch) (outcome.Answer, error) {
	request, err := json.Marshal(b)
	if err != nil {
		return outcome.Answer{}, err
	}
	var wire string
	var a outcome.Answer
	err = c.query(ctx, outcomesDocument, map[string]any{"request": string(request)}, &wire, func(present bool) (bool, error) {
		bad := malformed(outcomesDocument, "missing or inconsistent outcome batch")
		if !present || !outcome.Decode(wire, &a) || !b.ValidSize() {
			return false, bad
		}
		if !a.Complete {
			switch a.Reason {
			case outcome.Unavailable, outcome.ResetRequired:
				if len(a.Rows) == 0 && a.Position == b.After {
					return true, nil
				}
			}
			return false, bad
		}
		p := a.Position
		if a.Reason != "" || len(a.Rows) != len(b.Targets) || p.Subject == "" || p.Generation.IsZero() || !p.Epoch.Equal(b.Epoch) ||
			b.After.Subject != "" && (p.Subject != b.After.Subject || !p.Generation.Equal(b.After.Generation) || p.Sequence < b.After.Sequence) {
			return false, bad
		}
		for i, r := range a.Rows {
			t := b.Targets[i]
			if r.Token != t.Token || r.Version != t.Version {
				return false, bad
			}
			if (r.Reason == outcome.TargetChanged || r.Reason == outcome.Unavailable) &&
				reflect.DeepEqual(r, outcome.Result{Token: t.Token, Version: t.Version, Reason: r.Reason}) {
				continue
			}
			if r.Incarnation != t.Incarnation || r.Generation != t.Generation {
				return false, bad
			}
			if r.Reason == outcome.BaselineChanged && r.Device != "" && r.Revision > 0 && r.KeyGeneration > 0 && reflect.DeepEqual(r.Window, outcome.Window{}) {
				continue
			}
			if r.Reason != "" || r.Window.Binding == "" || !r.Window.ValidSize() {
				return false, bad
			}
		}
		return false, nil
	})
	if err != nil {
		return outcome.Answer{}, err
	}
	return a, nil
}
