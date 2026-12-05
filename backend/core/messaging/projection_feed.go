// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/nats-io/nats.go"
)

// ProjectionFeed names an affinity stream and its exclusive pull durable.
// These feeds are provisioned explicitly on affinity test instances.
type ProjectionFeed struct {
	Stream  string `json:"stream"`
	Filter  string `json:"filter"`
	Durable string `json:"durable"`
}

// ProvisionProjectionFeeds creates only missing resources. A conflicting stream
// or durable is refused rather than reconciled in place.
func ProvisionProjectionFeeds(ctx context.Context, js nats.JetStreamContext, sources, buckets []ProjectionFeed, maxBytes int64, replicas int) error {
	if maxBytes <= 0 || replicas <= 0 {
		return fmt.Errorf("projection feed requires positive capacity and replication")
	}
	for _, feed := range sources {
		if _, err := verifyProjectionStream(ctx, js, feed, false); err != nil {
			return err
		}
	}
	for _, feed := range buckets {
		_, err := js.StreamInfo(feed.Stream, nats.Context(ctx))
		if errors.Is(err, nats.ErrStreamNotFound) {
			_, err = js.AddStream(&nats.StreamConfig{
				Name: feed.Stream, Subjects: []string{feed.Filter}, Retention: nats.WorkQueuePolicy,
				Storage: nats.FileStorage, Discard: nats.DiscardNew, MaxBytes: maxBytes, Replicas: replicas,
			}, nats.Context(ctx))
		}
		if err != nil {
			return fmt.Errorf("provision projection stream %s: %w", feed.Stream, err)
		}
		if _, err := verifyProjectionStream(ctx, js, feed, true); err != nil {
			return err
		}
	}
	for _, feed := range slices.Concat(sources, buckets) {
		_, err := js.ConsumerInfo(feed.Stream, feed.Durable, nats.Context(ctx))
		if errors.Is(err, nats.ErrConsumerNotFound) {
			_, err = js.AddConsumer(feed.Stream, &nats.ConsumerConfig{
				Durable: feed.Durable, FilterSubject: feed.Filter, AckPolicy: nats.AckExplicitPolicy,
				DeliverPolicy: nats.DeliverAllPolicy, MaxAckPending: 1, MaxDeliver: -1,
			}, nats.Context(ctx))
		}
		if err != nil {
			return fmt.Errorf("provision projection durable %s: %w", feed.Durable, err)
		}
		if err := verifyProjectionDurable(ctx, js, feed); err != nil {
			return err
		}
	}
	return nil
}

func verifyProjectionStream(ctx context.Context, js nats.JetStreamContext, feed ProjectionFeed, bucket bool) (*nats.StreamInfo, error) {
	info, err := js.StreamInfo(feed.Stream, nats.Context(ctx))
	if err != nil {
		return nil, fmt.Errorf("verify projection stream %s: %w", feed.Stream, err)
	}
	cfg := info.Config
	if !slices.Equal(cfg.Subjects, []string{feed.Filter}) || cfg.Mirror != nil || len(cfg.Sources) != 0 ||
		(bucket && (cfg.Retention != nats.WorkQueuePolicy || cfg.Discard != nats.DiscardNew ||
			cfg.MaxAge != 0 || cfg.MaxBytes <= 0 || cfg.NoAck || cfg.DiscardNewPerSubject ||
			cfg.Storage != nats.FileStorage || cfg.Sealed)) ||
		(!bucket && cfg.Retention != nats.LimitsPolicy) {
		return nil, fmt.Errorf("projection stream %s has incompatible subjects or retention", feed.Stream)
	}
	return info, nil
}

func verifyProjectionDurable(ctx context.Context, js nats.JetStreamContext, feed ProjectionFeed) error {
	info, err := js.ConsumerInfo(feed.Stream, feed.Durable, nats.Context(ctx))
	if err != nil {
		return fmt.Errorf("verify projection durable %s: %w", feed.Durable, err)
	}
	cfg := info.Config
	if cfg.FilterSubject != feed.Filter || len(cfg.FilterSubjects) != 0 || cfg.DeliverSubject != "" ||
		cfg.AckPolicy != nats.AckExplicitPolicy || cfg.DeliverPolicy != nats.DeliverAllPolicy ||
		cfg.MaxAckPending != 1 || cfg.MaxDeliver != -1 || cfg.HeadersOnly {
		return fmt.Errorf("projection durable %s on %s has incompatible delivery settings", feed.Durable, feed.Stream)
	}
	return nil
}

// VerifyProjectionFeeds checks the feed topology without creating any resource.
func VerifyProjectionFeeds(ctx context.Context, js nats.JetStreamContext, sources, buckets []ProjectionFeed) error {
	for _, feed := range sources {
		if _, err := verifyProjectionStream(ctx, js, feed, false); err != nil {
			return err
		}
	}
	for _, feed := range buckets {
		if _, err := verifyProjectionStream(ctx, js, feed, true); err != nil {
			return err
		}
	}
	for _, feed := range slices.Concat(sources, buckets) {
		if err := verifyProjectionDurable(ctx, js, feed); err != nil {
			return err
		}
	}
	return nil
}

// VerifyProjectionFeeds checks an opted-in device-state instance's feeds on
// its current connection, before the service binds processing components.
func (nmgr *NatsManager) VerifyProjectionFeeds(ctx context.Context, sources, buckets []ProjectionFeed) error {
	if nmgr.js == nil {
		return errors.New("projection feed verification requires JetStream")
	}
	return VerifyProjectionFeeds(ctx, nmgr.js, sources, buckets)
}
