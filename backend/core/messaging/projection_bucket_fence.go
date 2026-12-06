// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"errors"
	"strings"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// ProjectionBucketFenceFilter is a control subject on the same stream as the
// bucket data. The bucket's writer durable only delivers its data filter.
func ProjectionBucketFenceFilter(feed ProjectionFeed) string {
	instance, _, _ := strings.Cut(feed.Filter, ".")
	return "$DC." + instance + ".projection-bucket-erasure." + feed.Stream + ".*"
}

func projectionBucketFenceSubject(feed ProjectionFeed, tenant string) string {
	return strings.TrimSuffix(ProjectionBucketFenceFilter(feed), "*") + tenant
}

// ProjectionBucketPublishFence reads the precondition a relay must carry on
// its publish. Read it before checking whether the source record still exists.
func ProjectionBucketPublishFence(ctx context.Context, js nats.JetStreamContext, feed ProjectionFeed, tenant string) (string, uint64, error) {
	subject := projectionBucketFenceSubject(feed, tenant)
	fence, err := js.GetLastMsg(feed.Stream, subject, nats.Context(ctx))
	if errors.Is(err, nats.ErrMsgNotFound) {
		return subject, 0, nil
	}
	if err != nil {
		return "", 0, err
	}
	return subject, fence.Sequence, nil
}

// WithProjectionBucketFence sets a same-stream precondition on the control
// subject so the broker refuses a data publish overtaken by erasure.
func WithProjectionBucketFence(msg *nats.Msg, subject string, sequence uint64) nats.PubOpt {
	msg.Header.Set(jetstream.ExpectedLastSubjSeqSubjHeader, subject)
	return nats.ExpectLastSequencePerSubject(sequence)
}

func purgeProjectionBucket(ctx context.Context, nc *nats.Conn, js nats.JetStreamContext, feed ProjectionFeed, tenant, filter string) (int64, error) {
	// An append admitted before this marker is removed by the filtered purge.
	// An in-flight append with the old fence sequence cannot land after it.
	if _, err := js.Publish(projectionBucketFenceSubject(feed, tenant), nil,
		nats.Context(ctx), nats.ExpectStream(feed.Stream)); err != nil {
		return 0, err
	}
	return purgeProjectionFeed(ctx, nc, js, feed, filter, true)
}
