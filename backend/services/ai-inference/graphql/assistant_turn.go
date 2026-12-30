// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-ai-inference/assistantplan"
	"github.com/devicechain-io/dc-ai-inference/consoleread"
	"github.com/devicechain-io/dc-ai-inference/inference"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/rs/zerolog/log"
)

// assistantTurnTimeout bounds one turn: the provider call and every read together.
const assistantTurnTimeout = 30 * time.Second

// assistantOutcome says what came of a question.
type assistantOutcome string

const (
	assistantAnswered assistantOutcome = "ANSWERED"
	// assistantCannotAnswer: the assistant has no read that answers the question.
	assistantCannotAnswer assistantOutcome = "CANNOT_ANSWER"
	// assistantNotUnderstood: the model's reply was not a plan, so nothing was read.
	assistantNotUnderstood assistantOutcome = "NOT_UNDERSTOOD"

	// The caller gets these as an error; only the record of the turn holds them.
	assistantFailed    assistantOutcome = "FAILED"
	assistantTimedOut  assistantOutcome = "TIMED_OUT"
	assistantCancelled assistantOutcome = "CANCELLED"
)

// assistantPart is the answer of one read. The section of its kind is set; it is unknown when the
// person may not read it or the read failed.
type assistantPart struct {
	step assistantplan.Step
	// absent: the person sees no such device, whether or not one exists.
	absent  bool
	status  *consoleread.DeviceStatus
	devices consoleread.Section[consoleread.DeviceCard]
	alarms  consoleread.Section[consoleread.AlarmCard]
	rules   consoleread.Section[consoleread.DraftRuleCard]
}

type assistantAnswer struct {
	outcome assistantOutcome
	parts   []assistantPart
}

// answerQuestion is one turn: one provider call, then the reads its plan picked, as the person
// asking. There is no second call to repair a bad plan or to word the answer, so nothing read here
// can reach a provider. Neither the question, the reply nor what was read is logged.
func (r *SchemaResolver) answerQuestion(ctx context.Context, question assistantQuestion, limit time.Duration) (answer *assistantAnswer, err error) {
	turn, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	reply, taken, err := r.askAssistantModel(turn, question)
	if taken {
		defer func() { r.recordTurn(ctx, answer, err) }()
	}
	if err != nil {
		return nil, turnError(ctx, turn, err)
	}
	steps, err := assistantplan.Parse(reply.candidate)
	if err != nil {
		log.Info().Err(err).Msg("The assistant answered nothing")
		return &assistantAnswer{outcome: assistantNotUnderstood}, nil
	}
	if len(steps) == 0 {
		return &assistantAnswer{outcome: assistantCannotAnswer}, nil
	}
	answer = &assistantAnswer{outcome: assistantAnswered}
	for _, step := range steps {
		part, err := r.runStep(turn, step)
		if turn.Err() != nil {
			return nil, turnError(ctx, turn, turn.Err())
		}
		if err != nil {
			log.Info().Err(err).Str("read", string(step.Kind)).Msg("Part of an assistant answer is unknown")
		}
		answer.parts = append(answer.parts, part)
	}
	return answer, nil
}

// recordTurn keeps who took a turn and what came of it, never what was asked or read. The turn
// counts and the answer is served even when this cannot be written.
func (r *SchemaResolver) recordTurn(ctx context.Context, answer *assistantAnswer, err error) {
	outcome := assistantFailed
	switch {
	case answer != nil:
		outcome = answer.outcome
	case errors.Is(err, inference.ErrTimedOut):
		outcome = assistantTimedOut
	case ctx.Err() != nil:
		outcome = assistantCancelled
	}
	claims, _ := auth.ClaimsFromContext(ctx) // askAssistantModel refuses a turn without them
	if err := apiFrom(ctx).RecordAssistantTurn(ctx, claims.Username, string(outcome)); err != nil {
		log.Warn().Err(err).Msg("The record of an assistant question could not be written")
		r.Metrics.recordAssistantRecordLost()
	}
}

// turnError names the turn's own deadline; every other error stays what it is.
func turnError(caller, turn context.Context, err error) error {
	if errors.Is(turn.Err(), context.DeadlineExceeded) && caller.Err() == nil {
		return inference.ErrTimedOut
	}
	return err
}

func (r *SchemaResolver) runStep(ctx context.Context, step assistantplan.Step) (assistantPart, error) {
	part := assistantPart{step: step}
	var err error
	switch step.Kind {
	case assistantplan.DeviceStatus:
		var status consoleread.DeviceStatus
		status, err = r.Reads.DeviceStatus(ctx, step.Device)
		if errors.Is(err, consoleread.ErrNotFound) {
			part.absent, err = true, nil
		} else if err == nil {
			part.status = &status
		}
	case assistantplan.Devices:
		part.devices, err = r.Reads.DeviceSection(ctx, consoleread.DeviceFilter{NameContains: step.NameContains, DeviceType: step.DeviceType})
	case assistantplan.ActiveAlarms:
		part.alarms, err = r.Reads.AlarmSection(ctx, step.Device)
	case assistantplan.DraftRule:
		part.rules, err = r.Reads.DraftRules(ctx, []string{step.Rule})
	case assistantplan.DraftRules:
		part.rules, err = r.Reads.DraftRulesOfProfile(ctx, step.Profile, 1)
	default:
		err = errors.New("the plan holds a read this service does not make")
	}
	return part, err
}
