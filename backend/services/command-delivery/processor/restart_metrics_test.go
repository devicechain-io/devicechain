// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// A second entry into the start phase must not re-register these components' metrics.
//
// 🔴 THE SECOND ENTRY IS A RETRY, NOT A RESTART. The lifecycle refuses a start from
// Stopped, so what reaches the callback twice is a start retried after a failed one:
// a failure restores the component to Initialized with whatever the attempt already
// built still built. Nothing in the tree retries a start today, which is exactly why
// this is worth a test — the defect it guards is one caller away and invisible.
//
// The NATS manager invokes its oncreate callback on EVERY start (see
// messaging.NewNatsManager), and this service builds both the delivery processor and
// the dead-letter write-back inside that callback — it has to, because each holds a
// reader bound to the connection. So a collector constructed by either constructor is
// constructed a second time whenever that callback is entered again, and promauto's
// MustRegister panics on the duplicate, taking the process down. Building the
// instruments in the initialize phase and handing them in is what makes the second
// construction free.
//
// This drives the two constructions rather than asserting on the shape of the code,
// so it fails the same way production did: with the panic.
func TestSecondStartDoesNotReRegisterMetrics(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "command-delivery"}
	// 🔴 LOAD-BEARING, NOT SCAFFOLDING. A Microservice built as a bare struct literal
	// has NO registry, and core builds its metrics unregistered in that case — so
	// duplicate registration is impossible and this test would pass against the very
	// defect it exists to catch. Deleting this line disarms the test silently.
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)

	// The initialize phase. It runs once (lifecycle.go's initializeFrom is
	// Uninitialized alone), which is what makes it the safe place to register.
	delivery := NewDeliveryMetrics(ms)
	writeback := NewWritebackMetrics(ms)
	// The dead-letter producer, built in the same phase by main.go's buildMetrics: its
	// counter belongs to the process, and a sink from it is what each start hands in.
	producer := deadletter.NewProducer(ms)

	// Two starts. Reaching past the second is the assertion: a duplicate registration
	// panics, and that takes down the test binary rather than failing this test.
	for start := 1; start <= 2; start++ {
		if p := NewCommandDeliveryProcessor(ms, nil, nil, core.NewNoOpLifecycleCallbacks(),
			nil, nil, nil, producer.NewSink(&deadRecorder{}), delivery); p == nil {
			t.Fatalf("start %d built no delivery processor", start)
		}
		w, err := NewDeadLetterWriteback(ms, idleReader{}, &dispositionRecorder{},
			core.NewNoOpLifecycleCallbacks(), writeback)
		if err != nil || w == nil {
			t.Fatalf("start %d built no dead-letter write-back: %v", start, err)
		}
	}

	// The counterweight. Without it, a constructor that had simply stopped building
	// metrics at all would satisfy everything above — the other way to make a
	// collision impossible, and one that leaves the service exporting nothing.
	//
	// One probe per builder, so neither can go missing behind the other. Each is a
	// Gauge or a plain Counter, which export a sample as soon as they are built; the
	// labelled CounterVecs export nothing until a message is handled and so could not
	// tell "registered" from "not registered".
	want := []string{
		"devicechain_commanddelivery_response_inflight",
		"devicechain_commanddelivery_command_delivery_holds_placed_total",
		"devicechain_commanddelivery_command_delivery_nudges_requested_total",
		"devicechain_commanddelivery_command_response_lost_settled_total",
		// The three maintenance tickers' pass signals. Their last-success gauges
		// qualify as probes for the same reason the others do: a Gauge exports a
		// sample the moment it is built — NaN here, which is exactly "no pass has
		// succeeded yet" — so its absence means the collector was never created.
		"devicechain_commanddelivery_command_sweep_last_success_timestamp_seconds",
		"devicechain_commanddelivery_hold_reconcile_last_success_timestamp_seconds",
		"devicechain_commanddelivery_stranded_reconcile_last_success_timestamp_seconds",
		// The dead-letter producer's loss counter, which the DeadLetterWriteLost alert
		// selects by name.
		"devicechain_commanddelivery_dead_letter_lost_total",
	}
	families, err := reg.Gather()
	if err != nil {
		t.Fatalf("gathering the registry: %v", err)
	}
	have := map[string]bool{}
	for _, f := range families {
		have[f.GetName()] = true
	}
	for _, w := range want {
		if !have[w] {
			t.Errorf("the registry does not hold %q; those instruments went somewhere else, or nowhere", w)
		}
	}
}

func TestDispatchHelpDistinguishesAttemptsFromDelivery(t *testing.T) {
	ms := &core.Microservice{InstanceId: "test", FunctionalArea: "command-delivery"}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	delivery := NewDeliveryMetrics(ms)
	delivery.StrandedRecovered.WithLabelValues("PARKED")

	families, err := reg.Gather()
	require.NoError(t, err)
	help := map[string]string{}
	for _, family := range families {
		help[family.GetName()] = family.GetHelp()
	}
	const prefix = "devicechain_commanddelivery_command_delivery_"
	require.Contains(t, help[prefix+"claims_stranded_total"], "defer")
	require.Contains(t, help[prefix+"stranded_recovered_total"], "retry")
	require.Contains(t, help[prefix+"stranded_recovered_total"], "already have acted")
	require.Contains(t, help[prefix+"presence_read_errors_total"], "skip unresolved devices")
	require.Contains(t, help[prefix+"presence_gate_off_dispatches_total"], "before the claim")
}
