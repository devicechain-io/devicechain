// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/devicechain-io/dc-edge-agent/industrial"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// newIndustrial builds the one owner of the workers that read equipment.
func (a *Agent) newIndustrial() *industrial.Supervisor {
	return industrial.New(a.uplink.gateway, industrial.Site{
		StopFile:  filepath.Join(a.cfg.Local.StoreDir, industrialStopFile),
		Endpoints: a.cfg.IndustrialReads.Endpoints,
	}, a.industrialDrivers, a.captureReadings, a.spoolCrowded, a.log)
}

// Equipment is read again and again, while a local device's event exists once. So reading pauses
// while the spool is this full, and an outage fills the rest with events of local devices only.
const (
	crowdedAt   = 0.8
	uncrowdedAt = 0.7
)

// spoolCrowded reports whether reading must pause. Where priority classes delete events earlier than
// usual, it pauses before they would. A spool that does not answer counts as full.
func (a *Agent) spoolCrowded() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	info, err := a.js.StreamInfo(captureStream, nats.Context(ctx))
	if err != nil {
		return true
	}
	level := crowdedAt
	if a.reads.Paused() {
		level = uncrowdedAt
	}
	if p := a.cfg.Local.Priority; len(p.Rules) > 0 {
		level *= min(1, p.ShedToFraction/crowdedAt)
	}
	return float64(info.State.Bytes) >= level*float64(a.cfg.Local.SpoolMaxBytes)
}

// readingEvent is the platform's ordinary measurement event, as a local device publishes it.
type readingEvent struct {
	Device       string    `json:"device"`
	EventType    string    `json:"eventType"`
	OccurredTime time.Time `json:"occurredTime"`
	Payload      struct {
		Entries []readingEntry `json:"entries"`
	} `json:"payload"`
}

type readingEntry struct {
	Measurements map[string]string `json:"measurements"`
	OccurredTime time.Time         `json:"occurredTime"`
}

// readingEvents makes one event per child, in the order the children first appear, with one entry
// per moment a read completed. The key that makes a repeat recognisable is left to the forwarder,
// which derives it from the stored message for these events as for any other.
func readingEvents(readings []industrial.Reading) []*readingEvent {
	var events []*readingEvent
	for _, r := range readings {
		at := r.At.UTC()
		i := slices.IndexFunc(events, func(e *readingEvent) bool { return e.Device == r.Child })
		if i < 0 {
			i = len(events)
			events = append(events, &readingEvent{Device: r.Child, EventType: "Measurement"})
		}
		e := events[i]
		j := slices.IndexFunc(e.Payload.Entries, func(n readingEntry) bool { return n.OccurredTime.Equal(at) })
		if j < 0 {
			j = len(e.Payload.Entries)
			e.Payload.Entries = append(e.Payload.Entries, readingEntry{Measurements: map[string]string{}, OccurredTime: at})
		}
		e.Payload.Entries[j].Measurements[r.Metric] = strconv.FormatFloat(r.Value, 'f', -1, 64)
		if at.After(e.OccurredTime) {
			e.OccurredTime = at
		}
	}
	return events
}

// captureReadings puts readings in the spool that local devices publish to, under the child's own
// subject. From there on nothing tells them apart: the size limit, the shed order, the forwarder
// and its refusals are the same. It returns once they are on disk, or gives up after SinkWait, and
// says how many readings are stored.
func (a *Agent) captureReadings(ctx context.Context, readings []industrial.Reading) (kept int, err error) {
	ctx, cancel := context.WithTimeout(ctx, industrial.SinkWait)
	defer cancel()
	for _, e := range readingEvents(readings) {
		body, err := json.Marshal(e)
		if err != nil {
			return kept, err
		}
		subject := messaging.DeviceEventsSubject(a.cfg.InstanceId, a.cfg.Uplink.Tenant, e.Device)
		if _, err := a.js.Publish(subject, body, nats.Context(ctx), nats.ExpectStream(captureStream)); err != nil {
			return kept, err
		}
		for _, entry := range e.Payload.Entries {
			kept += len(entry.Measurements)
		}
	}
	return kept, nil
}

// registerIndustrialMetrics adds series that exist only where equipment may be read.
func registerIndustrialMetrics(auto promauto.Factory, s *industrial.Supervisor) {
	opts := func(name, help string) prometheus.Opts {
		return prometheus.Opts{Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: name, Help: help}
	}
	auto.NewCounterFunc(prometheus.CounterOpts(opts("industrial_readings_total", "Readings taken from equipment and written to the capture spool.")),
		func() float64 { kept, _ := s.Counts(); return float64(kept) })
	auto.NewCounterFunc(prometheus.CounterOpts(opts("industrial_faults_total", "Reads, connections and writes to the spool that failed while reading equipment. No value was stored for them.")),
		func() float64 { _, faults := s.Counts(); return float64(faults) })
	gauge := func(name, help string, is func() bool) {
		auto.NewGaugeFunc(prometheus.GaugeOpts(opts(name, help)), func() float64 {
			if is() {
				return 1
			}
			return 0
		})
	}
	gauge("industrial_active", "1 while a reading plan is being read, 0 when there is none or it is stopped.", s.Active)
	gauge("industrial_spool_paused", "1 while the spool is too full for readings of equipment, so none are taken.", s.Paused)
}
