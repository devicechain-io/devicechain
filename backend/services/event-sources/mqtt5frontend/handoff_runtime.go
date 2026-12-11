// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

const handoffInterval = messaging.MQTT5WorkerHeartbeatTTL / 3

const (
	handoffBase = "qos1/serve/base"
	handoffRaw  = "qos1/serve/raw"
)

// EnableQoS1 binds the Preview connection before session control or Serve starts.
func (s *Server) EnableQoS1(preview *nats.Conn, generation string) error {
	if preview == nil || preview == s.nc || s.cfg.Instance == "" || messaging.CheckMQTT5Generation(generation) != nil {
		return errors.New("MQTT 5 QoS 1 requires a separate Preview connection and activation generation")
	}
	js, err := preview.JetStream()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.member != "" || s.ln != nil || s.qos1 != nil {
		return errors.New("MQTT 5 QoS 1 must be configured before starting the listener")
	}
	var coverage atomic.Pointer[time.Time]
	s.qos1 = &qos1Queue{
		js: js, generation: generation,
		handoffReady: func() bool {
			until := coverage.Load()
			return preview.IsConnected() && until != nil && time.Now().Before(*until)
		},
		probeHandoff: func(ctx context.Context) error {
			until, err := handoffCoverage(ctx, js, s.cfg.Instance, generation, s.cfg.RawUplinks)
			if err != nil {
				coverage.Store(nil)
				return err
			}
			coverage.Store(&until)
			return nil
		},
	}
	return nil
}

func handoffCoverage(ctx context.Context, js queueJetStream, instance, generation string, raw bool) (time.Time, error) {
	bucket := messaging.KvStreamName(messaging.MQTT5WorkerBucket(instance, generation))
	subject := messaging.MQTT5WorkerHeartbeatGrant(instance, generation)
	info, err := js.StreamInfo(bucket, nats.Context(ctx), &nats.StreamInfoRequest{SubjectsFilter: subject})
	if err != nil {
		return time.Time{}, err
	}
	if info.Config.MaxAge != messaging.MQTT5WorkerHeartbeatTTL {
		return time.Time{}, errors.New("MQTT 5 handoff heartbeat expiry is misconfigured")
	}
	prefix := strings.TrimSuffix(subject, "*")
	for key := range info.State.Subjects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		beat, err := js.GetLastMsg(bucket, key, nats.Context(ctx), nats.DirectGet())
		if err != nil || beat == nil || beat.Subject != key {
			continue
		}
		mode := string(beat.Data)
		now := time.Now()
		age := now.Sub(beat.Time)
		if (mode == handoffRaw || (!raw && mode == handoffBase)) &&
			age >= -messaging.MQTT5DoorClockSkew && age < messaging.MQTT5WorkerHeartbeatTTL-messaging.MQTT5DoorClockSkew {
			return now.Add(messaging.MQTT5WorkerHeartbeatTTL - messaging.MQTT5DoorClockSkew - age), nil
		}
	}
	return time.Time{}, errors.New("no current MQTT 5 handoff worker covers the enabled lanes")
}

// RunHandoff binds the provisioned durables and renews coverage while the
// readers and their downstream streams remain available. It retries binding
// after an outage until the caller cancels ctx.
func RunHandoff(ctx context.Context, src, dst nats.JetStreamContext, instance, generation string,
	raw bool, current func(context.Context, string, time.Time) error) {
	var lastError string
	for ctx.Err() == nil {
		if err := runHandoff(ctx, src, dst, instance, generation, raw, current); err != nil &&
			ctx.Err() == nil && err.Error() != lastError {
			lastError = err.Error()
			log.Warn().Err(err).Msg("MQTT 5 Preview handoff is waiting for its broker routes.")
		}
		select {
		case <-time.After(handoffInterval):
		case <-ctx.Done():
		}
	}
}

func runHandoff(parent context.Context, src, dst nats.JetStreamContext, instance, generation string,
	raw bool, current func(context.Context, string, time.Time) error) error {
	ctx, cancel := context.WithCancel(parent)
	var readers sync.WaitGroup
	defer func() {
		cancel()
		readers.Wait()
	}()
	mode := handoffBase
	if raw {
		mode = handoffRaw
	}
	lanes := messaging.MQTT5Lanes()
	if !raw {
		lanes = lanes[:messaging.MQTT5LaneRawUplinks]
	}
	var subs []*nats.Subscription
	for _, lane := range lanes {
		stream := messaging.MQTT5QueueStream(instance, generation, lane)
		durable := messaging.MQTT5QueueDurable(instance, generation, lane)
		// PullSubscribe ties its context to the subscription's lifetime. Use the
		// client's bounded bind request and close the subscription with the worker.
		sub, err := src.PullSubscribe("", durable, nats.Bind(stream, durable))
		if err != nil {
			return fmt.Errorf("binding the %s handoff durable: %w", lane, err)
		}
		subs = append(subs, sub)
		readers.Go(func() {
			defer sub.Unsubscribe()
			for ctx.Err() == nil {
				fetch, done := context.WithTimeout(ctx, handoffInterval)
				records, err := sub.Fetch(1, nats.Context(fetch))
				done()
				if errors.Is(err, nats.ErrTimeout) || errors.Is(err, context.DeadlineExceeded) {
					continue
				}
				if err != nil {
					cancel()
					return
				}
				if len(records) == 0 {
					continue
				}
				write, done := context.WithTimeout(ctx, RouteCheckTimeout)
				_ = handoffQoS1(write, dst, instance, generation, lane, records[0], current)
				done()
			}
		})
	}
	subject := messaging.MQTT5WorkerHeartbeatSubject(instance, generation, rand.Text())
	bucket := messaging.KvStreamName(messaging.MQTT5WorkerBucket(instance, generation))
	tick := time.NewTicker(handoffInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		check, done := context.WithTimeout(ctx, handoffInterval)
		err := publishHandoffHeartbeat(check, src, dst, instance, generation, lanes, subs, subject, bucket, mode)
		done()
		if err != nil {
			return fmt.Errorf("renewing handoff coverage: %w", err)
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}

func publishHandoffHeartbeat(ctx context.Context, src, dst nats.JetStreamContext, instance, generation string,
	lanes []messaging.MQTT5Lane, subs []*nats.Subscription, subject, bucket, mode string) error {
	for i, lane := range lanes {
		stream := messaging.MQTT5QueueStream(instance, generation, lane)
		durable := messaging.MQTT5QueueDurable(instance, generation, lane)
		if !subs[i].IsValid() {
			return errors.New("MQTT 5 handoff reader is closed")
		}
		if _, err := src.ConsumerInfo(stream, durable, nats.Context(ctx)); err != nil {
			return err
		}
		if _, err := dst.StreamInfo(handoffDestination(instance, lane), nats.Context(ctx)); err != nil {
			return err
		}
	}
	_, err := src.Publish(subject, []byte(mode), nats.Context(ctx), nats.ExpectStream(bucket), nats.RetryAttempts(0))
	return err
}
