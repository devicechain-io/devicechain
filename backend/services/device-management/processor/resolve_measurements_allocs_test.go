// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	esmodel "github.com/devicechain-io/dc-event-sources/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"gorm.io/gorm"
)

// Resolving a sample costs the same number of allocations whatever its number of declared
// readings, and each reading still carries its own definition's classifier, unit and data type.
func TestResolvingAReadingAllocatesPerSampleNotPerReading(t *testing.T) {
	resolve := func(readings int) (float64, *resolvedevent.ResolvedMeasurementsPayload) {
		values := map[string]string{}
		var defs []*model.MetricDefinition
		for i := range readings {
			key := fmt.Sprintf("m%02d", i)
			values[key] = "1.5"
			def := &model.MetricDefinition{Model: gorm.Model{ID: uint(i + 1)}, MetricKey: key, DataType: string(model.MetricDouble)}
			if i%2 == 0 {
				def.Unit = sql.NullString{String: "u" + key, Valid: true}
			}
			defs = append(defs, def)
		}
		profile := model.NewProfileResolution(model.ProfileScope{ProfileVersionToken: "p@1"}, defs)
		event := calcBenchEvent()
		event.Payload = &esmodel.UnresolvedMeasurementsPayload{
			Entries: []esmodel.UnresolvedMeasurementsEntry{{Measurements: values}}}
		rez := NewEventResolver(1, nil, "", EventTimePolicy{}, nil, nil, nil, nil, nil, nil)
		device := &model.Device{Model: gorm.Model{ID: 1}, TokenReference: rdb.TokenReference{Token: "dev"}}
		var out any
		allocs := testing.AllocsPerRun(100, func() {
			var err error
			if out, err = rez.ResolveMeasurementsEventPayload(context.Background(), device, profile, event); err != nil {
				t.Fatal(err)
			}
		})
		return allocs, out.(*resolvedevent.ResolvedMeasurementsPayload)
	}
	few, _ := resolve(2)
	many, payload := resolve(40)
	if many != few {
		t.Errorf("a sample of 40 readings costs %v allocations and one of 2 costs %v; want the same", many, few)
	}
	entries := payload.Entries[0].Entries
	if len(entries) != 40 {
		t.Fatalf("resolved %d readings, want 40", len(entries))
	}
	for i, e := range entries { // sorted by name
		key := fmt.Sprintf("m%02d", i)
		if e.Name != key || *e.Classifier != uint64(i+1) || *e.DataType != string(model.MetricDouble) {
			t.Errorf("reading %d is %q with classifier %d and data type %q", i, e.Name, *e.Classifier, *e.DataType)
		}
		if declared := i%2 == 0; (e.Unit != nil) != declared || declared && *e.Unit != "u"+key {
			t.Errorf("reading %q carries unit %v", key, e.Unit)
		}
	}
}
