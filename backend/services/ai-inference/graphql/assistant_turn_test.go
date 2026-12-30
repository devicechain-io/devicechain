// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-ai-inference/assistantplan"
	"github.com/devicechain-io/dc-ai-inference/consoleread"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

// turnRig is an assistantRig whose reads go to a World, asked by one of its callers.
type turnRig struct {
	*assistantRig
	world *callerreadtest.World
}

func newTurnRig(t *testing.T) turnRig {
	rig := turnRig{newAssistantRig(t), callerreadtest.New(t)}
	rig.root.Reads = consoleread.NewAt(rig.world.URL)
	return rig
}

func (rig turnRig) as(t *testing.T, name string) context.Context {
	t.Helper()
	for _, c := range rig.world.Callers {
		if c.Name == name {
			return auth.WithBearer(rig.ctx(rig.claims), c.Token)
		}
	}
	t.Fatalf("no caller %q", name)
	return nil
}

func (rig turnRig) answer(ctx context.Context, reply string) (*assistantAnswer, error) {
	rig.reply = reply
	return rig.root.answerQuestion(ctx, assistantQuestion{"how is pump-1?", "en"}, assistantTurnTimeout)
}

// A plan's reads run in order, once each, as the person asking, after one provider call.
func TestATurnRunsItsPlanAsTheAsker(t *testing.T) {
	rig := newTurnRig(t)
	ctx := rig.as(t, "a-all")
	answer, err := rig.answer(ctx, `{"steps":[{"read":"DEVICE_STATUS","device":"pump-1"},{"read":"DEVICES"},{"read":"ACTIVE_ALARMS","device":"pump-2"}]}`)
	require.NoError(t, err)
	require.Equal(t, assistantAnswered, answer.outcome)
	require.Len(t, answer.parts, 3)
	require.Equal(t, "A north pump", answer.parts[0].status.Device.Name.Value)
	require.Equal(t, callerreadtest.HeldUntil, answer.parts[0].status.Alarms.Rows[0].HeldUntil)
	require.Equal(t, 2, answer.parts[1].devices.Total)
	require.Len(t, answer.parts[2].alarms.Rows, 1)
	require.Equal(t, "pump-2", answer.parts[2].alarms.Rows[0].Device)
	require.Equal(t, 1, rig.calls)
	bearer, _ := auth.BearerFromContext(ctx)
	sent := rig.world.Bearers()
	require.Len(t, sent, 5+1+2, "status, state, readings, alarms and holds; devices; alarms and holds")
	for _, b := range sent {
		require.Equal(t, bearer, b)
	}

	answer, err = rig.answer(ctx, `{"steps":[{"read":"DRAFT_RULE","rule":"hot"},{"read":"DRAFT_RULES","profile":"valve"}]}`)
	require.NoError(t, err)
	require.Equal(t, "A hot pump", answer.parts[0].rules.Rows[0].Name.Value)
	require.Equal(t, "idle", answer.parts[1].rules.Rows[0].Token)

	// Another tenant's member asks the same and gets their own.
	answer, err = rig.answer(rig.as(t, "b-all"), `{"steps":[{"read":"DEVICE_STATUS","device":"pump-1"},{"read":"DEVICE_STATUS","device":"pump-2"}]}`)
	require.NoError(t, err)
	require.Equal(t, "B pump", answer.parts[0].status.Device.Name.Value)
	require.True(t, answer.parts[1].absent)
	require.Nil(t, answer.parts[1].status)
}

// A plan is checked to its last step before the first read, and a refused one is not asked again.
func TestARefusedPlanReadsNothing(t *testing.T) {
	rig := newTurnRig(t)
	for i, reply := range []string{
		`{"steps":[{"read":"DEVICES"},{"read":"SEND_COMMAND","device":"pump-1"}]}`,
		`{"steps":[{"read":"DEVICES"},{"read":"DEVICES"},{"read":"DEVICES"},{"read":"DEVICES"}]}`,
		`{"steps":[{"read":"DEVICES"},{"read":"ACTIVE_ALARMS","device":"http://evil"}]}`,
		`{"steps":[{"read":"DEVICES"}]} trailing`,
		`Everything is fine.`,
	} {
		answer, err := rig.answer(rig.as(t, "a-all"), reply)
		require.NoError(t, err)
		require.Equal(t, &assistantAnswer{outcome: assistantNotUnderstood}, answer, reply)
		require.Equal(t, i+1, rig.calls, "one provider call a turn")
	}
	answer, err := rig.answer(rig.as(t, "a-all"), `{"steps":[]}`)
	require.NoError(t, err)
	require.Equal(t, &assistantAnswer{outcome: assistantCannotAnswer}, answer)
	require.Empty(t, rig.world.Bearers())
}

// What the person may not read is unknown, and the rest is answered.
func TestARefusedReadIsAnUnknownPart(t *testing.T) {
	rig := newTurnRig(t)
	answer, err := rig.answer(rig.as(t, "a-no-devices"), `{"steps":[{"read":"DEVICES"},{"read":"DEVICE_STATUS","device":"pump-1"},{"read":"ACTIVE_ALARMS"}]}`)
	require.NoError(t, err)
	require.False(t, answer.parts[0].devices.Known)
	require.Nil(t, answer.parts[1].status)
	require.False(t, answer.parts[1].absent, "a refusal is not an absent device")
	require.True(t, answer.parts[2].alarms.Known)
}

// One limit covers the provider and the reads, and running out of it is a timeout, not a partial
// answer. A person who left gets no answer either.
func TestATurnEndsAtItsLimit(t *testing.T) {
	rig := newTurnRig(t)
	stop := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	defer slow.Close()
	defer close(stop)
	rig.root.Reads = consoleread.NewAt(func(string) string { return slow.URL })
	rig.reply = `{"steps":[{"read":"DEVICES"},{"read":"DEVICES"}]}`
	asked := time.Now()
	_, err := rig.root.answerQuestion(rig.as(t, "a-all"), assistantQuestion{"q", "en"}, 300*time.Millisecond)
	require.ErrorIs(t, err, inference.ErrTimedOut)
	require.Less(t, time.Since(asked), 10*time.Second, "a read outlived the turn")

	left, cancel := context.WithCancel(rig.as(t, "a-all"))
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err = rig.root.answerQuestion(left, assistantQuestion{"q", "en"}, assistantTurnTimeout)
	require.ErrorIs(t, err, context.Canceled)
}

// The question, the reply and what was read stay out of the log, whatever the outcome.
func TestATurnLogsNoContent(t *testing.T) {
	var logged bytes.Buffer
	before := log.Logger
	log.Logger = zerolog.New(&logged)
	defer func() { log.Logger = before }()
	rig := newTurnRig(t)
	const question, stray = "is canary-question online?", "canary-reply"
	for _, reply := range []string{
		`{"steps":[{"read":"DEVICE_STATUS","device":"` + stray + `"},{"read":"DEVICES","nameContains":"` + stray + `"},{"read":"ACTIVE_ALARMS"}]}`,
		`{"steps":[{"read":"` + stray + `"}]}`, `{"` + stray + `":1}`, stray,
	} {
		for _, name := range []string{"a-all", "a-no-devices", "a-no-state", "a-no-alarms"} {
			rig.reply = reply
			_, err := rig.root.answerQuestion(rig.as(t, name), assistantQuestion{question, "en"}, assistantTurnTimeout)
			require.NoError(t, err)
		}
	}
	require.Contains(t, logged.String(), "plan was refused", "the log was not captured")
	require.Contains(t, logged.String(), "unknown", "the log was not captured")
	for _, secret := range append([]string{"canary", "pump", assistantplan.Instructions[:40]}, callerreadtest.HostileTexts...) {
		require.NotContains(t, strings.ToLower(logged.String()), strings.ToLower(secret))
	}
}
