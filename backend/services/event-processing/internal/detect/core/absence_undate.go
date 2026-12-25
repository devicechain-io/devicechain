// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	"encoding/json"
	"sort"
	"time"
)

// UndateAbsences marks, in a checkpoint's bytes, every armed absence that a reading may have armed
// and that the checkpoint holds nothing about, as one written before heartbeats were held does:
// its detection is then Armed with no date, rather than dated by when it fires. Only a deadline
// the roster set has no reading behind it. A checkpoint of this build holds every reading, so
// this changes none of them; only the absUnits section is ever rewritten.
func UndateAbsences(rules []Rule, data []byte) ([]byte, error) {
	var s struct {
		Timers   []snapTimer    `json:"timers"`
		Gens     []snapGen      `json:"gens"`
		Expected []snapExpected `json:"expected"`
		AbsUnits []snapAbsUnit  `json:"absUnits"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	timeouts := map[string]time.Duration{}
	for _, r := range rules {
		if r.Kind == Absence {
			timeouts[r.ID] = r.Timeout
		}
	}
	gens := map[SeriesKey]uint64{}
	for _, x := range s.Gens {
		gens[SeriesKey{Rule: x.Rule, Series: x.Series}] = x.Gen
	}
	roster := map[SeriesKey]time.Time{}
	for _, x := range s.Expected {
		roster[SeriesKey{Rule: x.Rule, Series: x.Series}] = x.Since
	}
	held := map[SeriesKey]bool{}
	for _, x := range s.AbsUnits {
		held[SeriesKey{Rule: x.Rule, Series: x.Series}] = true
	}
	added := false
	for _, t := range s.Timers {
		key := SeriesKey{Rule: t.Rule, Series: t.Series}
		timeout, absence := timeouts[t.Rule]
		if !absence || t.Gen != gens[key] || held[key] {
			continue
		}
		if since, ok := roster[key]; ok && t.Deadline.Equal(since.Add(timeout)) {
			continue
		}
		s.AbsUnits = append(s.AbsUnits, snapAbsUnit{Rule: t.Rule, Series: t.Series})
		added = true
	}
	if !added {
		return data, nil
	}
	sort.Slice(s.AbsUnits, func(i, j int) bool {
		return ruleSeriesLess(s.AbsUnits[i].Rule, s.AbsUnits[i].Series, s.AbsUnits[j].Rule, s.AbsUnits[j].Series)
	})
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(s.AbsUnits)
	if err != nil {
		return nil, err
	}
	sections["absUnits"] = raw
	return json.Marshal(sections)
}
