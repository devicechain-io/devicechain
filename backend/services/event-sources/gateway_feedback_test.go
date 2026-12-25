// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// A second startGatewayFeedback (a start retried after a failed one, or a test that builds the
// components again) must not orphan the first: the first goroutine ends, and neither it nor
// anything it touches is the package state the second start rewrites. GUARD: kills a start that
// overwrites GatewayAnswers, the stop func and the alive channel while the previous run still
// reads them — a leaked goroutine, a lost cancel, and a data race under -race.
func TestStartingGatewayFeedbackAgainEndsThePreviousRun(t *testing.T) {
	savedMs, savedAnswers, savedStop, savedAlive := Microservice, GatewayAnswers, gatewayAnswersStop, gatewayAnswersAlive
	t.Cleanup(func() {
		stopGatewayFeedback()
		Microservice, GatewayAnswers, gatewayAnswersStop, gatewayAnswersAlive = savedMs, savedAnswers, savedStop, savedAlive
	})
	Microservice = &core.Microservice{InstanceId: "gwfb"}
	nmgr := messaging.NewNatsManager(Microservice, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })

	startGatewayFeedback(nmgr)
	firstAnswers, firstAlive := GatewayAnswers, gatewayAnswersAlive
	startGatewayFeedback(nmgr)

	select {
	case <-firstAlive:
	case <-time.After(5 * time.Second):
		t.Fatal("the first run is still going after a second start: its stop func was lost")
	}
	require.NotSame(t, firstAnswers, GatewayAnswers, "the second start builds its own feedback")
	require.NotNil(t, gatewayAnswersStop)
	stopGatewayFeedback()
	select {
	case <-gatewayAnswersAlive:
	default:
		t.Fatal("stop returned before the second run ended")
	}
}
