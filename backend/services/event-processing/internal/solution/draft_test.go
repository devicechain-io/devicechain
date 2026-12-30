// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package solution

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-event-processing/internal/nldraft"
	"github.com/devicechain-io/dc-microservice/aiwire"
	"github.com/stretchr/testify/require"
)

// scripted answers each call with the next line of a script. No model is ever called.
type scripted struct {
	answers []string
	errs    []error
	prompts []string
	called  func()
}

func (s *scripted) Infer(_ context.Context, _, prompt, system string) (nldraft.InferOutput, error) {
	i := len(s.prompts)
	s.prompts = append(s.prompts, system+prompt)
	if s.called != nil {
		s.called()
	}
	if i < len(s.errs) && s.errs[i] != nil {
		return nldraft.InferOutput{}, s.errs[i]
	}
	return nldraft.InferOutput{Candidate: s.answers[min(i, len(s.answers)-1)], Model: "m", Provider: "p"}, nil
}

func answer(limit float64, op string) string {
	return fmt.Sprintf(`{"version":1,"name":"Cold room","metrics":[%s],"alarms":[%s],"dashboard":"overview"}`,
		metricJSON("temperature", "DOUBLE", "°C"), alarmJSON("warm", "temperature", op, limit, 600))
}

func TestDraft(t *testing.T) {
	const text = "Cold room, warn above 8 °C for 10 minutes"
	good, bad, worse := answer(8, "gt"), answer(8, "above"), answer(8, "over")
	for _, tc := range []struct {
		name, text string
		model      scripted
		status     DraftStatus
		calls      int
		question   string
		code       string
	}{
		{name: "first answer", text: text, model: scripted{answers: []string{good}}, status: DraftReady, calls: 1},
		{name: "fenced answer", text: text, model: scripted{answers: []string{"```json\n" + good + "\n```"}}, status: DraftReady, calls: 1},
		{name: "repaired", text: text, model: scripted{answers: []string{bad, good}}, status: DraftReady, calls: 2},
		{name: "never right", text: text, model: scripted{answers: []string{bad, worse, bad}}, status: DraftRejected, calls: 3, code: CodeWrongComparison},
		{name: "repeats itself", text: text, model: scripted{answers: []string{bad}}, status: DraftRejected, calls: 2, code: CodeWrongComparison},
		{name: "asks for a command", text: text, model: scripted{answers: []string{`{"version":1,"commands":["unlock"]}`}}, status: DraftRejected, calls: 2, code: CodeInvalidDocument},
		{name: "asks a question", text: text, model: scripted{answers: []string{`{"question":" How warm? "}`}}, status: DraftNeedsDetail, calls: 1, question: "How warm?"},
		{name: "question with a link", text: text, model: scripted{answers: []string{`{"question":"See https://x.example"}`}}, status: DraftNeedsDetail, calls: 1},
		{name: "invents a limit", text: "Warn me when the cold room is warm", model: scripted{answers: []string{good}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "limit differs from the text", text: "Cold room 3, warn when warm", model: scripted{answers: []string{good}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "negative limit", text: "Freezer, warn above -18 degrees", model: scripted{answers: []string{answer(-18, "gt")}}, status: DraftReady, calls: 1},
		{name: "loses the sign", text: "Freezer, alarm above −18 °C", model: scripted{answers: []string{answer(18, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "keeps the sign", text: "Freezer, alarm above −18 °C", model: scripted{answers: []string{answer(-18, "gt")}}, status: DraftReady, calls: 1},
		{name: "sign in words", text: "Congelador, más de menos 18 °C", model: scripted{answers: []string{answer(18, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "invents a sign", text: "Freezer, alarm above 18 °C", model: scripted{answers: []string{answer(-18, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "a range is not a sign", text: "Fridge 2-8 °C", model: scripted{answers: []string{answer(8, "gt")}}, status: DraftReady, calls: 1},
		{name: "a duration is not a limit", text: "Warn when warm for 10 minutes", model: scripted{answers: []string{answer(10, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "a German duration", text: "Alarm, wenn es 10 Minuten lang warm ist", model: scripted{answers: []string{answer(10, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "a Chinese duration", text: "过热持续10分钟时告警", model: scripted{answers: []string{answer(10, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "limit and duration alike", text: "Above 10 °C for 10 min", model: scripted{answers: []string{answer(10, "gt")}}, status: DraftReady, calls: 1},
		{name: "a reading that is a duration", text: "Warn when the response takes over 5 s", model: scripted{answers: []string{strings.Replace(answer(5, "gt"), "°C", "s", 1)}}, status: DraftReady, calls: 1},
		{name: "decimal comma", text: "Más de 7,5 °C", model: scripted{answers: []string{answer(7.5, "gt")}}, status: DraftReady, calls: 1},
		{name: "thousands", text: "over 1,200 rpm", model: scripted{answers: []string{answer(1200, "gt")}}, status: DraftReady, calls: 1},
		{name: "a decimal is not its digits", text: "Freezer, alarm above −0.5 °C", model: scripted{answers: []string{answer(-5, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "a small decimal", text: "Freezer, alarm above −0.5 °C", model: scripted{answers: []string{answer(-0.5, "gt")}}, status: DraftReady, calls: 1},
		{name: "a decimal comma is not its digits", text: "Más de 7,5 °C", model: scripted{answers: []string{answer(75, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "no leading zero", text: "Alarm above .5 bar", model: scripted{answers: []string{answer(5, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "no leading zero, as written", text: "Alarm above .5 bar", model: scripted{answers: []string{answer(0.5, "gt")}}, status: DraftReady, calls: 1},
		{name: "thousands and a decimal", text: "over 1,000.5 rpm", model: scripted{answers: []string{answer(1000.5, "gt")}}, status: DraftReady, calls: 1},
		{name: "German thousands", text: "über 1.000,5 U/min", model: scripted{answers: []string{answer(1000.5, "gt")}}, status: DraftReady, calls: 1},
		{name: "millions", text: "over 1.000.000", model: scripted{answers: []string{answer(1000000, "gt")}}, status: DraftReady, calls: 1},
		{name: "not one number", text: "version 1.2.3", model: scripted{answers: []string{answer(123, "gt")}}, status: DraftNeedsDetail, calls: 1, code: CodeUnstatedLimit},
		{name: "rate limited", text: text, model: scripted{errs: []error{fmt.Errorf("x: %w", nldraft.ErrRateLimited)}}, status: DraftRateLimited, calls: 1},
		{name: "timed out", text: text, model: scripted{errs: []error{nldraft.ErrTimedOut}}, status: DraftTimedOut, calls: 1},
		{name: "not opted in", text: text, model: scripted{errs: []error{fmt.Errorf("x: %w", nldraft.ErrNotAllowed)}}, status: DraftUnavailable, calls: 1},
		{name: "overloaded", text: text, model: scripted{errs: []error{errors.New("http://ai.internal says no")}}, status: DraftBusy, calls: 1},
		{name: "key refused", text: text, model: scripted{errs: []error{fmt.Errorf("x: %w", nldraft.ErrMisconfigured)}}, status: DraftMisconfigured, calls: 1},
		{name: "cut off", text: text, model: scripted{errs: []error{fmt.Errorf("x: %w", nldraft.ErrCutOff)}}, status: DraftCutOff, calls: 1},
		{name: "declined", text: text, model: scripted{errs: []error{fmt.Errorf("x: %w", nldraft.ErrRefused)}}, status: DraftRefused, calls: 1},
		{name: "limited during a repair", text: text, model: scripted{answers: []string{bad}, errs: []error{nil, nldraft.ErrRateLimited}}, status: DraftRateLimited, calls: 2, code: CodeWrongComparison},
		{name: "nothing said", text: "  ", status: DraftRejected, code: CodeRequired},
		{name: "too long", text: strings.Repeat("x", MaxDescriptionBytes+1), status: DraftRejected, code: CodeTooLong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := NewDrafter(&tc.model).Draft(context.Background(), "acme", tc.text)
			require.Equal(t, tc.status, got.Status, "%+v", got)
			require.Len(t, tc.model.prompts, tc.calls)
			require.Equal(t, tc.calls, got.Attempts)
			require.Equal(t, tc.question, got.Question)
			require.Equal(t, tc.status == DraftReady, got.RecipeJSON != "")
			if tc.code == "" {
				require.Empty(t, got.Diagnostics)
			} else {
				require.Equal(t, tc.code, got.Diagnostics[0].Code)
			}
			if tc.status == DraftReady {
				require.Contains(t, got.RecipeJSON, `"token":""`, "the person chooses the ID")
			}
		})
	}
}

// The form reads the list: a model that leaves it out must not turn it into null.
func TestDraftWithoutAlarmsHasAnEmptyList(t *testing.T) {
	for _, alarms := range []string{"", `"alarms":null,`} {
		m := scripted{answers: []string{`{"version":1,"name":"Meter",` + alarms + `"metrics":[` + metricJSON("power", "DOUBLE", "W") + `],"dashboard":"overview"}`}}
		got := NewDrafter(&m).Draft(context.Background(), "acme", "Power meters")
		require.Equal(t, DraftReady, got.Status, "%+v", got)
		require.Contains(t, got.RecipeJSON, `"alarms":[]`)
	}
}

// The limit ai-inference enforces holds for the longest description and the longest repair.
func TestDraftPromptFitsTheCall(t *testing.T) {
	diags := make([]Diagnostic, 40)
	for i := range diags {
		diags[i] = Diagnostic{Path: "alarms[7].forSeconds", Code: CodeWrongComparison}
	}
	size := len(draftInstructions) + len(draftPrompt(strings.Repeat("x", MaxDescriptionBytes), diags))
	require.LessOrEqual(t, size, aiwire.SolutionPromptBytes)
}

// A repair says where the answer was refused and never quotes the answer.
func TestDraftRepairDoesNotQuoteTheModel(t *testing.T) {
	m := scripted{answers: []string{strings.Replace(answer(8, "above"), "Cold room", "UNLOCK THE DOOR", 1), answer(8, "gt")}}
	NewDrafter(&m).Draft(context.Background(), "acme", "Cold room above 8")
	require.Contains(t, m.prompts[1], "alarms[0].op "+CodeWrongComparison)
	require.NotContains(t, m.prompts[1], "UNLOCK")
}

func TestDraftStopsWhenTheTimeIsSpent(t *testing.T) {
	m := scripted{answers: []string{answer(8, "above"), answer(8, "gt")}}
	d := NewDrafter(&m)
	m.called = func() { d.minAttempt = 2 * d.budget } // The first call left too little for another.
	got := d.Draft(context.Background(), "acme", "Cold room above 8")
	require.Equal(t, DraftTimedOut, got.Status)
	require.Len(t, m.prompts, 1)
}
