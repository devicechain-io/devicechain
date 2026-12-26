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
// ten-minute window. 1,000 devices report every ten seconds, so the windows are full. ns/op at 0 is the cost without the feature.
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
			windows := NewWindowStore(reg, WindowBytesPerPartition, func(string) {}, func() {})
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
				payload := ev.Payload
				payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].OccurredTime = at
				seq++
				receipt := core.Receipt{Received: at, Stored: at}
				if windows.Apply("acme", ev, at) != nil {
					outputs++
				}
				plan := reg.Plan(seq, "acme", ev, at, nil, nil)
				ev.Payload = payload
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

// BenchmarkWindowSnapshot is what the windows add to a checkpoint when a partition's limit is
// reached: the time to build the section, and its size.
func BenchmarkWindowSnapshot(b *testing.B) {
	for _, full := range []bool{false, true} {
		b.Run(fmt.Sprintf("allFunctions=%t", full), func(b *testing.B) {
			windows := fullWindows(b, full)
			var snap []byte
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				var err error
				if snap, err = windows.AppendSnapshot([]byte(`{}`)); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(len(snap))/(1<<20), "MiB")
			b.ReportMetric(float64(windows.order.Len()), "devices")
			b.ReportMetric(float64(windows.size)/(1<<20), "reservedMiB")
		})
	}
}

// fullWindows is a store at the partition's limit, each device with one full ten-minute window:
// of an average, or of all five functions.
func fullWindows(t testing.TB, all bool) *WindowStore {
	t.Helper()
	expr := `temp - window.avg(temp, "10m")`
	if all {
		expr = `window.max(temp, "10m") - window.min(temp, "10m") + window.change(temp, "10m") + window.last(temp, "10m")`
	}
	entry, err := dmcontract.WindowedMetrics{Inputs: []dmcontract.WindowedMetricInput{{Key: "temp", DataType: "DOUBLE"}},
		Metrics: []dmcontract.WindowedMetric{{Key: "m", DataType: "DOUBLE", Expression: expr}, {Key: "a", DataType: "DOUBLE", Expression: `temp - window.avg(temp, "10m")`}}}.PublishedRule()
	if err != nil {
		t.Fatal(err)
	}
	scoped, failed := CompilePublishedRules("acme", windowedVersion, []dmcontract.PublishedDetectionRule{entry})
	if failed != 0 {
		t.Fatal("the bench metrics do not compile")
	}
	windows := NewWindowStore(NewRuleRegistry(scoped), WindowBytesPerPartition, func(string) {}, func() {})
	one := deviceWindows{Rule: scoped[0].id(), Device: "device-000000", Incarnation: 42, Formulas: scoped[0].Windowed.digest}
	one.reserve(scoped[0].Windowed)
	devices := WindowBytesPerPartition / one.Size
	for i := range 21 {
		for d := range devices {
			ev := reading(time.Duration(i)*30*time.Second, "temp", fmt.Sprint(20+float64((i*d)%97)/7))
			ev.SourceDeviceToken = fmt.Sprintf("device-%06d", d)
			windows.Apply("acme", ev, ev.ProcessedTime)
		}
	}
	if windows.order.Len() != devices {
		t.Fatalf("%d devices held, want %d", windows.order.Len(), devices)
	}
	return windows
}
