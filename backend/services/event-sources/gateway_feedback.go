// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"

	nats "github.com/nats-io/nats.go"

	"github.com/devicechain-io/dc-microservice/messaging"
)

// GatewayAnswers tells a gateway which of its events the platform durably accepted, or shed at
// the tenant's ceiling (see processor.GatewayFeedback). Built in createNatsComponents, ahead of
// every reader, and stopped first in beforeMicroserviceStopped so its last batch goes out on a
// connection that is still open.
var (
	GatewayAnswers      *messaging.GatewayFeedback
	gatewayAnswersStop  context.CancelFunc
	gatewayAnswersAlive chan struct{}
)

// startGatewayFeedback builds the feedback and runs it until stopGatewayFeedback.
//
// 🔑 THE RUN OWNS ITS VALUES. The goroutine is handed the feedback, its context and its own
// done channel, and never reads the package variables, which the next start rewrites. A start
// that finds a previous run (a start retried after a failed one) ends it first, so a run is
// never orphaned with its stop func lost.
func startGatewayFeedback(nmgr *messaging.NatsManager) {
	stopGatewayFeedback()
	feedback := messaging.NewGatewayFeedback(messaging.NewGatewayNoticePublisher(
		func() *nats.Conn { return nmgr.Conn() }, Microservice.InstanceId))
	ctx, cancel := context.WithCancel(context.Background())
	alive := make(chan struct{})
	GatewayAnswers, gatewayAnswersStop, gatewayAnswersAlive = feedback, cancel, alive
	go func() {
		defer close(alive)
		feedback.Run(ctx)
	}()
}

func stopGatewayFeedback() {
	if gatewayAnswersStop == nil {
		return
	}
	gatewayAnswersStop()
	<-gatewayAnswersAlive
	gatewayAnswersStop = nil
}
