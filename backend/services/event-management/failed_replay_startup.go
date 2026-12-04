// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/devicechain-io/dc-event-management/processor"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// 🔴 FAILED-EVENT REPLAY IS A FEATURE OF THIS SERVICE, NOT A CONDITION FOR RUNNING IT. Every way
// replay can fail to start -- the switch and the chart disagreeing, a capability key or broker
// login that is missing, broker grants that do not cover it, a resolver that does not answer,
// writers not shown to have drained -- turns replay off, says why in the log and in the
// failed_event_replay_unavailable gauge, and leaves persistence, queries and every other API
// serving. None of them is a reason to crash-loop the service that stores every event.

// Reasons the failed_event_replay_unavailable gauge reports. Each is 1 while it holds.
const (
	replayReasonConfigMismatch   = "config_mismatch"
	replayReasonSetupFailed      = "setup_failed"
	replayReasonLiveUsage        = "live_usage_unavailable"
	replayReasonFence            = "lifecycle_fence_unavailable"
	replayReasonDrainUnproven    = "writer_drain_unproven"
	replayReasonCapabilityKey    = "capability_key_missing"
	replayReasonBrokerLogin      = "broker_login_unavailable"
	replayReasonIdentity         = "identity_watermark_unavailable"
	replayReasonSourceCoverage   = "source_coverage_unavailable"
	envReplayWriterRollout       = "DC_REPLAY_WRITER_ROLLOUT"
	replayWriterRolloutRecreate  = "Recreate"
	replayIdentityWatermarkLimit = 10 * time.Second
)

var replayReasons = []string{replayReasonConfigMismatch, replayReasonSetupFailed, replayReasonLiveUsage,
	replayReasonFence, replayReasonDrainUnproven, replayReasonCapabilityKey, replayReasonBrokerLogin,
	replayReasonIdentity, replayReasonSourceCoverage}

// replayUnavailable is the failed_event_replay_unavailable gauge; nil until buildMetrics.
var replayUnavailable *prometheus.GaugeVec

// replayStartError is a reason replay cannot start, with the gauge label that names it.
type replayStartError struct {
	reason string
	err    error
}

func (e *replayStartError) Error() string { return e.err.Error() }
func (e *replayStartError) Unwrap() error { return e.err }

func replayStartFailed(reason string, err error) error {
	return &replayStartError{reason: reason, err: err}
}

// resetReplayUnavailable clears every reason, so a start that succeeds after one that failed (a
// reconnect) does not keep reporting the old cause.
func resetReplayUnavailable() {
	if replayUnavailable == nil {
		return
	}
	for _, reason := range replayReasons {
		replayUnavailable.WithLabelValues(reason).Set(0)
	}
}

// disableReplay turns replay off for this process with a loud log line and the gauge. The
// service itself keeps starting.
func disableReplay(replay *processor.FailedReplay, err error) {
	reason := replayReasonSetupFailed
	var start *replayStartError
	if errors.As(err, &start) {
		reason = start.reason
	}
	if replayUnavailable != nil {
		replayUnavailable.WithLabelValues(reason).Set(1)
	}
	if replay != nil {
		replay.Unavailable = err
	}
	log.Error().Err(err).Str("reason", reason).
		Msg("Failed-event replay is switched on but cannot run; it stays OFF on this pod. Event persistence and every other API keep serving")
}

// replayWriterDrain is the proof that no event writer from before replay was enabled is still
// running when this pod starts certifying sources.
//
// It is needed ONCE, at the first enablement, and only for event-management's own writers: a
// writer that started before the identity watermark existed derives event keys without the
// device incarnation, and must be gone before a writer that includes it starts, or the same
// device's events could be keyed two ways. Once the watermark is recorded every pod reads it at
// startup, switched on or off, so a later rollout -- a restart, a new release, switching replay
// off and on -- has nothing to drain and rolls normally. The chart rolls event-management out
// with Recreate only on that first transition and attests it here through the environment.
func replayWriterDrain(identityRecorded bool) func(context.Context) error {
	return func(ctx context.Context) error {
		if identityRecorded || os.Getenv(envReplayWriterRollout) == replayWriterRolloutRecreate {
			return ctx.Err()
		}
		return replayStartFailed(replayReasonDrainUnproven, errors.New(
			"failed-event replay is being switched on for the first time, and that needs every event-management "+
				"pod that started before it to have stopped, which only a Recreate rollout shows; this rollout was not "+
				"one. Upgrade once more with functionalAreas.event-management.strategy set to Recreate, or switch "+
				"failedEventReplay off and then on again in two upgrades"))
	}
}

// startFailedReplay brings replay up over a working broker connection. Any error it returns is a
// replayStartError naming why replay stays off; none of them stops the service. It reports
// whether the identity watermark is recorded once it returns, whatever it returns.
func startFailedReplay(ctx context.Context, nmgr *messaging.NatsManager, replay *processor.FailedReplay,
	identityRecorded bool) (floor uint64, recorded bool, err error) {
	lifecycleLock, err := nmgr.NewReplayDeviceFence()
	if err != nil {
		return 0, identityRecorded, replayStartFailed(replayReasonFence, err)
	}
	replay.WritersDrained = replayWriterDrain(identityRecorded)
	if err := replay.WritersDrained(ctx); err != nil {
		return 0, identityRecorded, err
	}
	key := os.Getenv(mscfg.EnvReplayCapabilityKey)
	if key == "" {
		return 0, identityRecorded, replayStartFailed(replayReasonCapabilityKey,
			errors.New("failed-event replay is missing its capability key"))
	}
	broker, err := nmgr.OpenReplayConnection(mscfg.NatsReplayRequester)
	if err != nil {
		return 0, identityRecorded, replayStartFailed(replayReasonBrokerLogin, err)
	}
	keep := false
	defer func() {
		if !keep {
			broker.Close()
		}
	}()
	floor, recorded, err = Api.ReplayIdentityWatermark(ctx)
	if err != nil {
		return 0, identityRecorded, replayStartFailed(replayReasonIdentity, err)
	}
	if !recorded {
		watermark, cancel := context.WithTimeout(ctx, replayIdentityWatermarkLimit)
		floor, err = processor.ReplayDeviceIDWatermark(watermark, broker, Microservice.InstanceId)
		cancel()
		if err == nil {
			err = Api.RecordReplayIdentityWatermark(ctx, floor)
		}
		if err == nil {
			floor, recorded, err = Api.ReplayIdentityWatermark(ctx)
		}
		if err == nil && !recorded {
			err = errors.New("failed-event replay identity watermark was not recorded")
		}
		if err != nil {
			return 0, false, replayStartFailed(replayReasonIdentity,
				fmt.Errorf("device-management's replay resolver did not supply the device identity watermark: %w", err))
		}
	}
	replay.Read = broker.ReadFailedArchive
	replay.Resolve = processor.ReplayResolver(broker, Microservice.InstanceId, key)
	replay.SourceHeads = broker.ReplaySourceHeads
	replay.DeviceLock = lifecycleLock.WithLock
	replay.IncarnationFloor = floor
	// Recorded now, so later coverage refreshes need no drain proof.
	replay.WritersDrained = replayWriterDrain(true)
	if err := replay.RecordSourceCoverage(ctx); err != nil {
		return floor, true, replayStartFailed(replayReasonSourceCoverage, err)
	}
	keep = true
	replayBroker = broker
	return floor, true, nil
}
