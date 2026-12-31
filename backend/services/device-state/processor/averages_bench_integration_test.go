// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/writerbatch"
	"github.com/stretchr/testify/require"
)

// BenchmarkAverageMerges merges one average per message for 500 devices, alone and while an ordinary
// writer keeps merging batches of readings for the same devices.
func BenchmarkAverageMerges(b *testing.B) {
	mgr, _ := newFenceBenchManager(b, "dsavgbench", true)
	sp := newBenchProcessor(mgr)
	const devices, tenant = 500, "tenant1"
	for _, busyRows := range []bool{false, true} {
		for _, size := range []int{1, writerbatch.MaxSize} {
			b.Run(fmt.Sprintf("ordinary=%v/batch=%d", busyRows, size), func(b *testing.B) {
				run, t0 := time.Now().UnixNano(), time.Now().UTC().Truncate(time.Second)
				device := func(i int) string { return fmt.Sprintf("d%d-%d", run, i%devices) }
				ordinary := func(round int) {
					batch := make([]pendingMerge, 0, devices)
					for i := range devices {
						p, ok := sp.admit(context.Background(), benchMeasurement(b, tenant, device(i), t0.Add(time.Duration(round)*time.Second), &recordingAck{}))
						require.True(b, ok)
						batch = append(batch, p)
					}
					sp.mergeBatch(context.Background(), batch)
				}
				ordinary(0)
				ack := &recordingAck{}
				var work []messaging.Message
				for i := range b.N {
					at := t0.Add(time.Duration(i) * time.Millisecond)
					data, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
						Source: mqttTestSource, SourceDeviceToken: device(i), EventType: eventtype.Measurement,
						OccurredTime: at, ProcessedTime: at,
						AverageOf: &resolvedevent.PAverageOf{EventId: make([]byte, 16), StreamSeq: uint64(i + 1)},
						Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
							OccurredTime: at,
							Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "mean", Value: "22.5", Derived: true}},
						}}},
					})
					require.NoError(b, err)
					work = append(work, messaging.NewConsumedMessage(messaging.ScopedSubject("instance1", tenant, streams.CalculatedAverages), data, 1, nil, ack))
				}
				stop, stopped, rounds := make(chan struct{}), make(chan struct{}), 0
				b.ResetTimer()
				go func() {
					defer close(stopped)
					for busyRows {
						select {
						case <-stop:
							return
						default:
							rounds++
							ordinary(rounds)
						}
					}
				}()
				for batch := range slices.Chunk(work, size) {
					sp.mergeAverages(context.Background(), batch)
				}
				b.StopTimer()
				close(stop)
				<-stopped
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "rows/s")
				b.ReportMetric(float64(rounds*devices)/b.Elapsed().Seconds(), "ordinary/s")
				b.ReportMetric(float64(b.N)-float64(ack.n.Load()), "unacked")
			})
		}
	}
}
