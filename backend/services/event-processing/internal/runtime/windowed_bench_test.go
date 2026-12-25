// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package runtime

import (
	"fmt"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	"github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
)

// BenchmarkWindowedMetrics is what one reading costs from planning to the serialized output, with
// one threshold rule on the profile and 0, 1, 4 or 8 calculated metrics that each use their own
// ten-minute window. 1,000 devices report every ten seconds, so the windows are full and the
// frontier moves with every reading. ns/op at 0 is the cost without the feature.
func BenchmarkWindowedMetrics(b *testing.B) {
	const devices = 1000
	for _, n := range []int{0, 1, 4, 8} {
		b.Run(fmt.Sprintf("metrics=%d", n), func(b *testing.B) {
			published := []dmcontract.PublishedDetectionRule{
				{Token: "hot", Definition: `{"name":"hot","type":"threshold","when":{"metric":"temp","op":"gt","threshold":1000}}`}}
			if n > 0 {
				def := dmcontract.WindowedMetrics{Inputs: []dmcontract.WindowedMetricInput{{Key: "temp", DataType: "DOUBLE"}}}
				for i := range n {
					def.Metrics = append(def.Metrics, dmcontract.WindowedMetric{Key: fmt.Sprintf("m%d", i), DataType: "DOUBLE",
						Expression: fmt.Sprintf(`temp - window.avg(temp, "%dm")`, 10+i)})
				}
				entry, err := def.PublishedRule()
				if err != nil {
					b.Fatal(err)
				}
				published = append(published, entry)
			}
			scoped, failed := CompilePublishedRules("acme", windowedVersion, published)
			if failed != 0 {
				b.Fatal("the bench rules do not compile")
			}
			reg := NewRuleRegistry(scoped)
			engine := core.NewEngine(reg.Cores(), 5*time.Second)
			stage := NewStage(reg, 5*time.Second, func(string) {})
			evs := make([]*resolvedevent.ResolvedEvent, devices)
			for i := range evs {
				evs[i] = reading(0, "temp", "21.5")
				evs[i].SourceDeviceToken = fmt.Sprintf("dev-%d", i)
			}
			var seq uint64
			outputs := 0
			step := func() {
				ev := evs[seq%devices]
				at := windowedStart.Add(time.Duration(seq) * 10 * time.Second / devices)
				ev.OccurredTime, ev.ProcessedTime = at, at
				ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].OccurredTime = at
				seq++
				receipt := core.Receipt{Received: at, Stored: at}
				taken := stage.Take("acme", ev, receipt)
				plan := reg.PlanArrival(seq, "acme", ev, at, nil, nil, taken.Held)
				for _, f := range stage.Advance(at, receipt) {
					if f.Output != nil {
						outputs++
					}
				}
				engine.ProcessReceived(seq, at, receipt, plan.Events)
				engine.Drain()
			}
			for range 70 * devices { // more than the longest window
				step()
			}
			outputs = 0
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				step()
			}
			if n > 0 && b.N > 10*devices && outputs == 0 {
				b.Fatal("no calculated value came out")
			}
		})
	}
}
