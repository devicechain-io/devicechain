// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// edgeMetrics is the agent's observability surface (E3): a Prometheus registry plus a
// loopback HTTP server exposing /metrics and /healthz.
//
// The registry is PER-AGENT (not the process-global default registry). A platform service
// registers on a registry its Microservice owns; the edge agent has no Microservice, and
// its tests construct many agents in one process AND restart an agent within a single
// test, which the shared default registry would answer with "duplicate metrics collector
// registration". A custom registry per agent is also the honest shape for a standalone
// binary that owns its own registry and is scraped alone, not on a shared mux.
//
// Counters are CounterFuncs reading the agent's existing atomics (single source of
// truth — no dual-increment drift); gauges derived from stream state are Set on the
// 30s sample tick (sampleMetrics); uplink connectivity is a GaugeFunc read live on
// scrape. Metric names mirror core/messaging/stream_metrics.go so edge dashboards read
// like platform ones.
type edgeMetrics struct {
	reg *prometheus.Registry

	// refused counts events the platform refused for this gateway (a notice) plus those the
	// agent refused to forward itself, by reason. A CounterVec because the reason is a label;
	// the agent increments it beside its own atomic total (see Agent.refuse).
	refused *prometheus.CounterVec

	// Command downlink series; nil unless commands.enabled.
	cmdRefused     *prometheus.CounterVec
	cmdRespRefused *prometheus.CounterVec
	cmdInboxDepth  prometheus.Gauge

	// shed counts buffered events the agent deleted on purpose to keep the spool under its
	// threshold, by priority class (safety is never shed, so its series stays at 0).
	shed *prometheus.CounterVec

	// Set on the sample tick from StreamInfo().State.
	spoolUsedBytes        prometheus.Gauge
	spoolLimitBytes       prometheus.Gauge
	spoolUsedMessages     prometheus.Gauge
	spoolOldestAgeSeconds prometheus.Gauge

	// srv is the endpoint's server, nil until start succeeds. It is core's HttpServer
	// rather than a hand-built http.Server so the bind-then-serve and the release of the
	// port on stop are the platform's one implementation, not a copy of it.
	srv *core.HttpServer
	// addr is the resolved bound address (populated once the listener is up); empty
	// when metrics are disabled. Read by tests to scrape an ephemeral port.
	addr string
}

const (
	metricsNamespace = "devicechain"
	metricsSubsystem = "edge"
)

// newEdgeMetrics builds the agent's registry and registers every collector. Counter and
// gauge-func collectors close over the agent's live state, so this must be called after
// the atomics exist (they are zero-valued fields on Agent, so any time after New).
func newEdgeMetrics(a *Agent) *edgeMetrics {
	reg := prometheus.NewRegistry()
	// Go runtime + process collectors so an edge-box dashboard sees goroutines / RSS /
	// fds alongside the agent's own metrics (a custom registry has none by default).
	reg.MustRegister(collectors.NewGoCollector())
	reg.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	auto := promauto.With(reg)
	gauge := func(name, help string) prometheus.Gauge {
		return auto.NewGauge(prometheus.GaugeOpts{
			Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: name, Help: help,
		})
	}
	counterFunc := func(name, help string, fn func() float64) {
		auto.NewCounterFunc(prometheus.CounterOpts{
			Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: name, Help: help,
		}, fn)
	}

	m := &edgeMetrics{
		reg:                   reg,
		spoolUsedBytes:        gauge("spool_used_bytes", "Bytes currently held in the durable capture spool."),
		spoolLimitBytes:       gauge("spool_limit_bytes", "Configured maximum size of the durable capture spool (spoolMaxBytes)."),
		spoolUsedMessages:     gauge("spool_used_messages", "Events currently buffered in the capture spool (captured but not yet forwarded)."),
		spoolOldestAgeSeconds: gauge("spool_oldest_age_seconds", "Age in seconds of the oldest buffered event; the primary backlog signal."),
	}

	if a.uplink != nil && a.uplink.bridge != nil {
		counterFunc("child_configuration_refused_total", "Child configuration reports refused at admission.", func() float64 {
			b := a.uplink.bridge
			return float64(b.refused.Load() + b.dropped.Load())
		})
	}
	if a.cmd != nil {
		m.registerCommandMetrics(auto, a.cmd)
	}
	if a.reads != nil {
		registerIndustrialMetrics(auto, a.reads)
	}

	m.refused = auto.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "refused_total",
		Help: "Events refused for this gateway, by reason: the platform told the gateway it would not accept an event (not_gateway_child: the device is not assigned to this gateway, or does not exist), or the agent would not forward it (gateway_self, invalid_device_token). Refused events are kept in the local dead-letter file while the agent still holds them.",
	}, []string{"reason"})
	m.shed = auto.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "shed_total",
		Help: "Buffered events deleted on purpose to keep the spool under its shed threshold, by priority class. The safety class is never shed.",
	}, []string{"class"})
	for _, c := range classNames {
		m.shed.WithLabelValues(c)
	}
	counterFunc("accepted_total", "Events the platform said it durably accepted (retireOn accept).", func() float64 { return float64(a.accepted.Load()) })
	counterFunc("over_ceiling_total", "Events the platform shed at the tenant's ingest ceiling; each was kept in the spool and offered again (retireOn accept).", func() float64 { return float64(a.overCeiling.Load()) })
	counterFunc("unaccepted_total", "Events not accepted within the accept timeout and offered again (retireOn accept).", func() float64 { return float64(a.unaccepted.Load()) })
	counterFunc("keyless_retired_total", "Events with no idempotency key (payload not a JSON object) retired on PUBACK in accept mode, because the platform cannot acknowledge them.", func() float64 { return float64(a.keylessRetired.Load()) })
	auto.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "awaiting_accept",
		Help: "Events published and awaiting the platform's acceptance (retireOn accept).",
	}, func() float64 { return float64(a.pending.len()) })
	// Create every series now so a scrape shows 0 rather than nothing: an absent series cannot
	// be alerted on with rate().
	for _, reason := range knownRefusalReasons {
		m.refused.WithLabelValues(reason)
	}

	counterFunc("capture_failed_total", "Events not saved during capture write failures.", func() float64 {
		return float64(a.captureFailed.Load())
	})
	auto.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "store_unwritable",
		Help: "1 while recovering from a write failure in the local store.",
	}, func() float64 {
		if a.writeFault.Load() != nil {
			return 1
		}
		return 0
	})

	// Counters over the existing atomics.
	counterFunc("received_total", "Events read from the capture spool for forwarding.", func() float64 { return float64(a.received.Load()) })
	counterFunc("forwarded_total", "Events acknowledged by the cloud uplink.", func() float64 { return float64(a.forwarded.Load()) })
	counterFunc("forward_errors_total", "Forward attempts that failed (event left buffered for redelivery).", func() float64 { return float64(a.forwardErrors.Load()) })
	counterFunc("malformed_total", "Events dropped for a malformed subject (unforwardable garbage).", func() float64 { return float64(a.malformed.Load()) })
	counterFunc("tenant_mismatched_total", "Device publishes seen for a different tenant than uplink.tenant (not spooled, not forwarded).", func() float64 { return float64(a.tenantMismatched.Load()) })
	counterFunc("body_credentials_stripped_total", "Credential members (credentialType, credentialId, credentialSecret) removed from event bodies before forwarding.", func() float64 { return float64(a.bodyStripped.Load()) })
	counterFunc("refused_kept_total", "Refused events whose payload was written to the local dead-letter file (refused-events.jsonl in the store directory).", func() float64 { return float64(a.refusedKept.Load()) })
	counterFunc("refused_unmatched_total", "Refusal notices whose event was no longer held on this box (the platform's failed-events record has its payload).", func() float64 { return float64(a.refusedUnmatched.Load()) })
	counterFunc("instance_mismatched_total", "Device publishes seen on a different instanceId than configured (not forwarded).", func() float64 { return float64(a.mismatched.Load()) })
	// dropped_total: overflow evictions (oldest buffered events dropped to stay within
	// spoolMaxBytes). Set on the sample tick from (FirstSeq-1)-ackedCount; monotonic and
	// restart-safe because both operands are durable (stream FirstSeq + our acked-count
	// token), so unlike the other counters it does NOT reset to 0 across a restart.
	counterFunc("dropped_total", "Oldest buffered events dropped by the ring buffer to stay within spoolMaxBytes.", func() float64 {
		d := a.droppedTotal.Load()
		if d < 0 {
			d = 0
		}
		return float64(d)
	})
	// local_auth_enabled makes the local-listener security posture CONTINUOUSLY auditable,
	// not just visible for one startup log line: a fleet where a few agents are
	// unintentionally open (missing local.username) is otherwise invisible after boot.
	// Alert on 0 where you expect 1. Constant for the life of the process (config is
	// immutable at runtime), but exported as a gauge so it scrapes like any other posture.
	//
	// NOTE: this reflects CONFIG posture (username set), not the server's live MQTT opts.
	// That is sound only because New makes config⇒enforcement unbreakable (it fails closed
	// on an empty resolved password) and TestLocalAuthGatesLocalMqtt pins the enforcement
	// end-to-end. Do not treat this gauge as proof the gate is wired — keep that e2e test.
	localAuthEnabled := 0.0
	if a.cfg.Local.Username != "" {
		localAuthEnabled = 1.0
	}
	auto.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "local_auth_enabled",
		Help: "1 when the local MQTT listener requires a shared-secret credential, 0 when it is open (trusted-LAN).",
	}, func() float64 { return localAuthEnabled })

	auto.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "uplink_inflight",
		Help: "Publishes started on the uplink and not yet acknowledged (bounded by the in-flight window of 64).",
	}, func() float64 { return float64(a.inflight.Load()) })

	// uplink_connected as a GaugeFunc so a scrape sees live connectivity, not a 30s-stale
	// sample.
	auto.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "uplink_connected",
		Help: "1 when the cloud uplink is connected, 0 otherwise.",
	}, func() float64 {
		if a.uplink.Connected() {
			return 1
		}
		return 0
	})

	return m
}

// start binds the loopback endpoint and serves /metrics + /healthz until stop. A
// bind failure is fail-closed (returned as an error): a monitoring endpoint that
// silently failed to start is invisible blindness, and the config posture is fail-loud.
// listenAddr is 127.0.0.1:<port>; a test seam may pass 127.0.0.1:0 for an ephemeral
// port, read back via addr after start returns.
func (m *edgeMetrics) start(listenAddr string, healthz http.HandlerFunc) error {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(m.reg, promhttp.HandlerOpts{}))
	mux.HandleFunc("/healthz", healthz)
	srv := core.NewHttpServerAt(listenAddr, mux, core.HttpServerOptions{})
	if err := srv.Start(); err != nil {
		return fmt.Errorf("bind metrics endpoint %q: %w", listenAddr, err)
	}
	m.srv = srv
	m.addr = srv.Addr()
	return nil
}

// stop gracefully shuts the endpoint down, letting a scrape in flight finish for up to
// two seconds, and releases the port before it returns, so a restart on the same fixed
// port does not hit "address already in use". That holds even when stop follows start
// so closely that the serve loop has not begun, which is what Run's deferred stopMetrics
// meets when Run returns straight after startMetrics; core's HttpServer.Shutdown says how.
func (m *edgeMetrics) stop() {
	if m.srv == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = m.srv.Shutdown(ctx)
}

// registerCommandMetrics adds the downlink's series. They exist only when the downlink is
// enabled, so an agent that never opted in exports nothing new.
func (m *edgeMetrics) registerCommandMetrics(auto promauto.Factory, cp *commandPlane) {
	cf := func(name, help string, v *atomic.Int64) {
		auto.NewCounterFunc(prometheus.CounterOpts{
			Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: name, Help: help,
		}, func() float64 { return float64(v.Load()) })
	}
	cf("commands_received_total", "Commands received from the platform for this gateway's devices.", &cp.received)
	cf("commands_delivered_total", "Commands handed to a device's local adapter.", &cp.delivered)
	cf("commands_expired_total", "Commands that expired at the agent before local delivery (the cloud was told UNSENT).", &cp.expired)
	cf("commands_duplicate_total", "Repeats of a command or answer the agent recognised and did not act on twice.", &cp.duplicates)
	cf("command_responses_forwarded_total", "Command answers acknowledged by the cloud uplink.", &cp.respForwarded)
	cf("command_responses_dropped_total", "Command answers evicted from the bounded responses stream before they were forwarded.", &cp.respDropped)
	m.cmdRefused = auto.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "commands_refused_total",
		Help: "Commands the agent refused, by reason (inbox_full, bad_envelope, device_mismatch, token_reused, gateway_self, too_large, forged).",
	}, []string{"reason"})
	m.cmdRespRefused = auto.NewCounterVec(prometheus.CounterOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "command_responses_refused_total",
		Help: "Command answers the agent would not forward, by reason (not_owner, unknown_command, not_dispatched, duplicate, undecodable, bad_subject, nonce_mismatch, forged).",
	}, []string{"reason"})
	for _, r := range []string{"inbox_full", "bad_envelope", "device_mismatch", "token_reused", "gateway_self", "too_large", "forged"} {
		m.cmdRefused.WithLabelValues(r)
	}
	for _, r := range []string{"not_owner", "unknown_command", "not_dispatched", "duplicate", "undecodable", "bad_subject", "nonce_mismatch", "forged"} {
		m.cmdRespRefused.WithLabelValues(r)
	}
	m.cmdInboxDepth = auto.NewGauge(prometheus.GaugeOpts{
		Namespace: metricsNamespace, Subsystem: metricsSubsystem, Name: "command_inbox_depth",
		Help: "Commands durable on this box and not yet delivered or expired.",
	})
}
