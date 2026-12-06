// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
)

const (
	ProjectionBucketCount     = 16
	ProjectionHeaderRoom      = 1024
	EnvProjectionFeeds        = "DC_NATS_PROJECTION_FEEDS"
	projectionBucketRetention = nats.LimitsPolicy
)

// ProjectionBucketMaxBytes spreads one configured resolved stream reservation
// across the buckets and leaves room for one full-sized message and its headers.
func ProjectionBucketMaxBytes(sourceBytes int64, sourceMessageBytes int32) int64 {
	if sourceMessageBytes <= 0 {
		sourceMessageBytes = config.DefaultStreamMaxMsgSize
	}
	return max(sourceBytes/ProjectionBucketCount, int64(sourceMessageBytes)+2*ProjectionHeaderRoom)
}

// ProjectionHandoffSubject is the core (not JetStream) subject a projection bucket's current
// owner answers device-fact handoffs on: a non-owner pod forwards a fact here and settles it
// only once the owner replies that it committed it.
func ProjectionHandoffSubject(instance string, bucket int) string {
	return fmt.Sprintf("$DC.%s.state-projection-handoff.b%02d", instance, bucket)
}

// ProjectionHandoffFilter covers every bucket's handoff subject.
func ProjectionHandoffFilter(instance string) string {
	return "$DC." + instance + ".state-projection-handoff.>"
}

// ProjectionFeed names an affinity stream and its exclusive pull durable.
type ProjectionFeed struct {
	Stream  string `json:"stream"`
	Filter  string `json:"filter"`
	Durable string `json:"durable"`
}

// ProjectionFeeds is the physical topology shared by bootstrap, relay and broker permissions.
func ProjectionFeeds(instance string, shards *config.NatsShardGroupsConfiguration) (sources, buckets []ProjectionFeed) {
	count := 1
	if shards != nil && slices.Contains(shards.Suffixes, streams.ResolvedEvents) {
		count = shards.Count
	}
	for group := range count {
		suffix := GroupSuffix(streams.ResolvedEvents, group)
		sources = append(sources, projectionFeed(instance, suffix, "state-projection-relay-v1-"+suffix))
	}
	for bucket := range ProjectionBucketCount {
		suffix := projectionBucketSuffix(bucket)
		buckets = append(buckets, projectionFeed(instance, suffix, suffix))
	}
	return sources, buckets
}

func projectionBucketSuffix(bucket int) string {
	return fmt.Sprintf("state-projection-v1-b%02d", bucket)
}

func projectionFeed(instance, suffix, durable string) ProjectionFeed {
	return ProjectionFeed{Stream: StreamName(instance, suffix), Filter: WildcardSubject(instance, suffix), Durable: durable}
}

// ProvisionProjectionFeeds creates only missing resources. JetStream cannot
// convert a WorkQueue stream to Limits in place. Existing conflicts are refused
// to preserve their data and consumer positions.
func ProvisionProjectionFeeds(ctx context.Context, js nats.JetStreamContext, sources, buckets []ProjectionFeed, maxBytes int64, replicas int) error {
	if maxBytes <= 0 || replicas <= 0 {
		return fmt.Errorf("projection feed requires positive capacity and replication")
	}
	limits, err := projectionSourceLimits(ctx, js, sources)
	if err != nil {
		return err
	}
	if len(sources) > 0 {
		if err := provisionProjectionPurgeLedger(ctx, js, sources[0], limits.maxAge, replicas); err != nil {
			return err
		}
	}
	for _, feed := range buckets {
		_, err := js.StreamInfo(feed.Stream, nats.Context(ctx))
		if errors.Is(err, nats.ErrStreamNotFound) {
			_, err = js.AddStream(&nats.StreamConfig{
				Name: feed.Stream, Subjects: []string{feed.Filter, ProjectionBucketFenceFilter(feed)}, Retention: projectionBucketRetention,
				Storage: nats.FileStorage, Discard: nats.DiscardNew, MaxBytes: maxBytes, Replicas: replicas,
				MaxMsgs: -1, MaxMsgsPerSubject: -1, MaxMsgSize: limits.maxMsgSize, MaxAge: limits.maxAge,
			}, nats.Context(ctx))
		}
		if err != nil {
			return fmt.Errorf("provision projection stream %s: %w", feed.Stream, err)
		}
		if err := verifyProjectionBucket(ctx, js, feed, limits); err != nil {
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
	if bucket && cfg.Retention == nats.WorkQueuePolicy && projectionBucketRetention == nats.LimitsPolicy {
		return nil, fmt.Errorf("projection stream %s uses WorkQueue retention, which JetStream cannot convert in place to Limits", feed.Stream)
	}
	subjects := []string{feed.Filter}
	if bucket {
		subjects = append(subjects, ProjectionBucketFenceFilter(feed))
	}
	if !slices.Equal(cfg.Subjects, subjects) || cfg.Mirror != nil || len(cfg.Sources) != 0 ||
		(bucket && (cfg.Retention != projectionBucketRetention || cfg.MaxAge <= 0 || !projectionStorageBoundsMatch(cfg, -1))) ||
		(!bucket && cfg.Retention != nats.LimitsPolicy) {
		return nil, fmt.Errorf("projection stream %s has incompatible subjects or retention", feed.Stream)
	}
	return info, nil
}

func projectionStorageBoundsMatch(cfg nats.StreamConfig, messagesPerSubject int64) bool {
	return cfg.Discard == nats.DiscardNew && cfg.MaxBytes > 0 && cfg.MaxMsgs == -1 && cfg.MaxMsgsPerSubject == messagesPerSubject &&
		!cfg.NoAck && !cfg.DiscardNewPerSubject && cfg.SubjectTransform == nil && cfg.RePublish == nil &&
		cfg.Storage == nats.FileStorage && !cfg.Sealed
}

type projectionLimits struct {
	maxMsgSize int32
	maxAge     time.Duration
	replicas   int
}

func projectionSourceLimits(ctx context.Context, js nats.JetStreamContext, sources []ProjectionFeed) (projectionLimits, error) {
	limits := projectionLimits{maxMsgSize: -1, replicas: 1}
	var maxSource int32
	unlimited := len(sources) == 0
	for _, feed := range sources {
		info, err := verifyProjectionStream(ctx, js, feed, false)
		if err != nil {
			return limits, err
		}
		if info.Config.MaxAge <= 0 {
			return limits, fmt.Errorf("projection source %s requires a finite max age to bound relay replay", feed.Stream)
		}
		unlimited = unlimited || info.Config.MaxMsgSize <= 0
		maxSource = max(maxSource, info.Config.MaxMsgSize)
		limits.replicas = max(limits.replicas, info.Config.Replicas)
		limits.maxAge = max(limits.maxAge, info.Config.MaxAge)
	}
	if limits.maxAge <= 0 {
		limits.maxAge = streams.StreamMaxAge
	}
	if !unlimited {
		if maxSource > math.MaxInt32-ProjectionHeaderRoom {
			return limits, fmt.Errorf("projection source max message size %d leaves no room for relay headers", maxSource)
		}
		limits.maxMsgSize = maxSource + ProjectionHeaderRoom
	}
	return limits, nil
}

func verifyProjectionBucket(ctx context.Context, js nats.JetStreamContext, feed ProjectionFeed, limits projectionLimits) error {
	info, err := verifyProjectionStream(ctx, js, feed, true)
	if err != nil {
		return err
	}
	if info.Config.MaxAge < limits.maxAge {
		return fmt.Errorf("projection stream %s has max age %s, needs at least %s to retain replay positions",
			feed.Stream, info.Config.MaxAge, limits.maxAge)
	}
	if limit, minimum := info.Config.MaxMsgSize, limits.maxMsgSize; limit != -1 && (minimum == -1 || limit < minimum) {
		return fmt.Errorf("projection stream %s has max message size %d, needs %d for source payloads and relay headers",
			feed.Stream, limit, minimum)
	}
	return nil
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
	limits, err := projectionSourceLimits(ctx, js, sources)
	if err != nil {
		return err
	}
	if len(sources) > 0 {
		if err := verifyProjectionPurgeLedger(ctx, js, sources[0], limits.maxAge); err != nil {
			return err
		}
	}
	for _, feed := range buckets {
		if err := verifyProjectionBucket(ctx, js, feed, limits); err != nil {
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

// ProvisionProjectionFeeds uses the admin connection and the resolved-event
// sizing already configured for this instance.
func (nmgr *NatsManager) ProvisionProjectionFeeds(ctx context.Context, sources, buckets []ProjectionFeed) error {
	if !nmgr.admin || nmgr.js == nil {
		return errors.New("projection feed provisioning requires a connected broker administrator")
	}
	limits, err := projectionSourceLimits(ctx, nmgr.js, sources)
	if err != nil {
		return err
	}
	if err := nmgr.verifyProjectionBrokerLimit(limits.maxMsgSize); err != nil {
		return err
	}
	bounds := nmgr.streamBounds(streams.ResolvedEvents)
	bucketBytes := ProjectionBucketMaxBytes(bounds.maxBytes, limits.maxMsgSize-ProjectionHeaderRoom)
	return ProvisionProjectionFeeds(ctx, nmgr.js, sources, buckets, bucketBytes, limits.replicas)
}

// VerifyProjectionFeeds checks an opted-in device-state instance's feeds on
// its current connection, before the service binds processing components.
func (nmgr *NatsManager) VerifyProjectionFeeds(ctx context.Context, sources, buckets []ProjectionFeed) error {
	if nmgr.js == nil {
		return errors.New("projection feed verification requires JetStream")
	}
	limits, err := projectionSourceLimits(ctx, nmgr.js, sources)
	if err != nil {
		return err
	}
	if err := nmgr.verifyProjectionBrokerLimit(limits.maxMsgSize); err != nil {
		return err
	}
	return VerifyProjectionFeeds(ctx, nmgr.js, sources, buckets)
}

func (nmgr *NatsManager) verifyProjectionBrokerLimit(maxMsgSize int32) error {
	if maxMsgSize <= 0 {
		return errors.New("projection relay requires a finite source message limit below broker max_payload")
	}
	if nmgr.nc.MaxPayload() < int64(maxMsgSize) {
		return fmt.Errorf("broker max_payload %d is below the projection relay limit %d", nmgr.nc.MaxPayload(), maxMsgSize)
	}
	return nil
}
