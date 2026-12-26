// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package processor is update-management's side of the device channels: the writer that puts an
// assignment, a download grant or a cancel on a device's desired-state subject, the durable
// consumer of what devices report, and the deadline sweep that moves attempts nobody reported on.
package processor

import (
	"context"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/prometheus/client_golang/prometheus"
)

// DesiredWriter is the NATS-backed model.DesiredPublisher. The tenant comes from the caller's
// context and the device token is spliced into the subject by the underlying writer, which
// validates it.
//
// No broker dedup ID: a device that syncs again must be able to receive its current assignment
// again, and a dedup window would swallow that resend.
type DesiredWriter struct {
	writer messaging.MessageWriter
	// failures counts messages this writer could not put on the wire. Nil-safe.
	failures prometheus.Counter
}

// NewDesiredWriter builds the publisher over a writer for the device-desired stream.
func NewDesiredWriter(writer messaging.MessageWriter, failures prometheus.Counter) *DesiredWriter {
	return &DesiredWriter{writer: writer, failures: failures}
}

// PublishDesired implements model.DesiredPublisher. A failure says which connection carried it.
func (w *DesiredWriter) PublishDesired(ctx context.Context, deviceToken string, body []byte, check func() error) error {
	barrier, notSent, err := messaging.WriteTracked(ctx, w.writer, deviceToken, messaging.Message{Value: body}.WithSendCheck(check))
	if err != nil {
		if w.failures != nil {
			w.failures.Inc()
		}
		return model.PublishFailure(barrier, notSent, err)
	}
	return nil
}
