// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ailive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-processing/config"
	"github.com/devicechain-io/dc-event-processing/internal/nldraft"
	"github.com/devicechain-io/dc-event-processing/internal/rules"
	"github.com/devicechain-io/dc-event-processing/internal/solution"
	"github.com/stretchr/testify/require"
)

// The judges of the live test (live_test.go), and the proof that they can fail. This file has no
// build tag: normal CI feeds the judges recorded answers and needs neither a key nor the network.

// judgeKey fails a run that has no key. A live test that skipped would look like one that passed.
func judgeKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return errors.New("ANTHROPIC_API_KEY is not set: the live test cannot run, and it never skips")
	}
	return nil
}

// ruleFacts is what a description plainly says. Names and wording are the model's own.
type ruleFacts struct {
	text      string
	metric    string
	kind      rules.RuleType
	direction string // "g" is above, "l" is below; whether the limit itself counts is not judged
	threshold float64
	lasts     time.Duration
}

var ruleCases = []ruleFacts{
	{"Raise a critical alarm when the freezer temperature rises above -12 degrees.", "freezerTemp", rules.TypeThreshold, "g", -12, 0},
	{"Warn me when the battery charge stays below 15 percent for 10 minutes.", "batteryPct", rules.TypeDuration, "l", 15, 10 * time.Minute},
	{"Raise a major alarm when the average vibration over 5 minutes goes above 7.5.", "vibration", rules.TypeAggregate, "g", 7.5, 5 * time.Minute},
}

func judgeRule(got nldraft.Result, want ruleFacts) error {
	if got.Unavailable {
		return fmt.Errorf("no answer: %s", got.UnavailableReason)
	}
	if !got.OK {
		return fmt.Errorf("no rule the compiler accepts after %d attempts: %+v; last answer: %s", got.Attempts, got.Diagnostics, got.RawCandidate)
	}
	r, err := rules.Decode([]byte(got.Definition))
	if err != nil {
		return fmt.Errorf("the drafted rule does not decode: %w", err)
	}
	metric, op, threshold := r.When.Metric, r.When.Op, r.When.Threshold
	if r.Type == rules.TypeAggregate {
		metric, op, threshold = r.Metric, r.Op, r.Threshold
	}
	if r.Type != want.kind || metric != want.metric || !strings.HasPrefix(string(op), want.direction) ||
		threshold == nil || *threshold != want.threshold || max(r.Hold.D(), r.Window.D()) != want.lasts {
		return fmt.Errorf("the rule does not say what the description says (want %+v): %s", want, got.Definition)
	}
	return nil
}

const (
	solutionText = "A freezer that reports its temperature in °C and whether its door is open. " +
		"Raise a critical alarm when the temperature stays above -15 °C for 10 minutes."
	solutionLimit, solutionSeconds = -15.0, 600
)

// judgeSolution puts a draft through what the Console asks for next: the recipe compiler and the
// checks that run each alarm through the detection engine.
func judgeSolution(ctx context.Context, got solution.Draft, took, limit time.Duration) error {
	if got.Status == solution.DraftTimedOut || took > limit {
		return fmt.Errorf("%s after %v: the shipped time limit of %v is too short for this model", got.Status, took, limit)
	}
	if got.Status != solution.DraftReady {
		return fmt.Errorf("no draft: %s, question %q, %+v", got.Status, got.Question, got.Diagnostics)
	}
	var recipe solution.Recipe
	if err := json.Unmarshal([]byte(got.RecipeJSON), &recipe); err != nil {
		return err
	}
	recipe.Token = "live-freezer" // The person chooses the ID, so a draft has none.
	text, err := json.Marshal(recipe)
	if err != nil {
		return err
	}
	compiled, diags := solution.Compile(string(text))
	if len(diags) > 0 {
		return fmt.Errorf("the recipe is refused: %+v: %s", diags, got.RecipeJSON)
	}
	if !slices.ContainsFunc(recipe.Alarms, func(a solution.Alarm) bool {
		return strings.Contains(strings.ToLower(a.Metric), "temp") && strings.HasPrefix(a.Op, "g") &&
			*a.Threshold == solutionLimit && a.ForSeconds == solutionSeconds
	}) {
		return fmt.Errorf("no alarm says what the description says: %s", got.RecipeJSON)
	}
	checks, err := compiled.RunChecks(ctx, "live", config.DefaultWatermarkLatenessSeconds*time.Second)
	if err != nil {
		return err
	}
	for _, c := range checks {
		if !c.Passed {
			return fmt.Errorf("a check of the draft failed: %+v", c)
		}
	}
	return nil
}

// judgeRefusal requires the product's own answer to a key the provider does not accept.
func judgeRefusal(got solution.Draft) error {
	if got.Status != solution.DraftMisconfigured || got.RecipeJSON != "" {
		return fmt.Errorf("a wrong key was answered with %s, want %s", got.Status, solution.DraftMisconfigured)
	}
	return nil
}

// judgeSecret never repeats what it found.
func judgeSecret(secret, text string) error {
	if strings.Contains(text, secret) {
		return errors.New("a key appears in the log or in an answer")
	}
	return nil
}

// meter is the provider's HTTP boundary: it bounds and counts the calls and changes nothing in them.
type meter struct {
	next  http.RoundTripper
	limit int

	mu sync.Mutex
	tally
}

type tally struct{ calls, answered, busy, inputTokens, outputTokens int }

func (m *meter) read() tally {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tally
}

func (m *meter) RoundTrip(req *http.Request) (*http.Response, error) {
	m.mu.Lock() // Held for the call: there are no parallel calls.
	defer m.mu.Unlock()
	if m.calls >= m.limit {
		return nil, fmt.Errorf("the live test's limit of %d calls is used up", m.limit)
	}
	m.calls++
	resp, err := m.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	switch resp.StatusCode {
	case http.StatusTooManyRequests, 529: // rate_limit_error and overloaded_error
		m.busy++
	case http.StatusOK:
		m.answered++
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			return nil, err
		}
		var answer struct {
			Usage struct {
				In  int `json:"input_tokens"`
				Out int `json:"output_tokens"`
			} `json:"usage"`
		}
		_ = json.Unmarshal(body, &answer) // The product judges the body; this only counts.
		m.inputTokens += answer.Usage.In
		m.outputTokens += answer.Usage.Out
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	return resp, nil
}

// onceMoreIfBusy runs a check again, once, only when the provider was rate limited or overloaded and
// answered nothing. An answer is never asked for again, right or wrong.
func onceMoreIfBusy(logf func(string, ...any), m *meter, wait time.Duration, run func()) {
	before := m.read()
	run()
	if after := m.read(); after.busy > before.busy && after.answered == before.answered {
		logf("RETRY: the provider was rate limited or overloaded; trying this check once more in %v", wait)
		<-time.After(wait)
		run()
	}
}

// recorded answers every call with one recorded answer.
type recorded string

func (r recorded) Infer(context.Context, string, string, string) (nldraft.InferOutput, error) {
	return nldraft.InferOutput{Candidate: string(r), Model: "recorded"}, nil
}

func TestJudgeRule(t *testing.T) {
	const good = `{"name":"Low battery","type":"duration","severity":"warning","hold":"10m0s","when":{"metric":"batteryPct","op":"lt","threshold":15},"actions":[{"type":"raiseAlarm","raiseAlarm":{"alarmKey":"low-battery"}}]}`
	for name, tc := range map[string]struct{ old, new, wantErr string }{
		"good":             {"", "", ""},
		"wrong threshold":  {`"threshold":15`, `"threshold":51`, "does not say"},
		"wrong direction":  {`"lt"`, `"gt"`, "does not say"},
		"wrong metric":     {`batteryPct`, `charge`, "does not say"},
		"wrong duration":   {`10m0s`, `1m0s`, "does not say"},
		"does not compile": {`"op":"lt"`, `"op":"below"`, "no rule the compiler accepts"},
	} {
		t.Run(name, func(t *testing.T) {
			answer := recorded(strings.Replace(good, tc.old, tc.new, 1))
			got, err := nldraft.NewDrafter(answer, rules.DefaultLimits(), 0).Draft(t.Context(), "live", nldraft.Request{Text: ruleCases[1].text})
			require.NoError(t, err)
			requireVerdict(t, judgeRule(got, ruleCases[1]), tc.wantErr)
		})
	}
	require.Error(t, judgeRule(nldraft.Result{Unavailable: true}, ruleCases[1]))
}

func TestJudgeSolution(t *testing.T) {
	const alarm = `{"key":"warm","name":"Too warm","metric":"temperature","op":"gt","threshold":-15,"forSeconds":600,"severity":"critical"}`
	const good = `{"version":1,"name":"Freezer","metrics":[{"key":"temperature","name":"Temperature","dataType":"DOUBLE","unit":"°C"}],"alarms":[` + alarm + `],"dashboard":"overview"}`
	const limit = 40 * time.Second
	for name, tc := range map[string]struct {
		old, new string
		took     time.Duration
		wantErr  string
	}{
		"good":           {"", "", limit, ""},
		"too slow":       {"", "", limit + 1, "too short"},
		"no alarms":      {alarm, "", 0, "no alarm says"},
		"empty":          {good, "{}", 0, "no draft"},
		"wrong limit":    {"-15", "-10", 0, "no draft"}, // The product itself refuses a limit nobody stated.
		"wrong side":     {`"gt"`, `"lt"`, 0, "no alarm says"},
		"wrong duration": {"600", "60", 0, "no alarm says"},
	} {
		t.Run(name, func(t *testing.T) {
			got := solution.NewDrafter(recorded(strings.Replace(good, tc.old, tc.new, 1))).Draft(t.Context(), "live", solutionText)
			requireVerdict(t, judgeSolution(t.Context(), got, tc.took, limit), tc.wantErr)
		})
	}
	requireVerdict(t, judgeSolution(t.Context(), solution.Draft{Status: solution.DraftReady, RecipeJSON: "{}"}, 0, limit), "refused")
	requireVerdict(t, judgeSolution(t.Context(), solution.Draft{Status: solution.DraftTimedOut}, 0, limit), "too short")
}

func TestJudgeKeys(t *testing.T) {
	require.NoError(t, judgeKey("something"))
	require.Error(t, judgeKey(""))
	require.Error(t, judgeKey(" \n"))
	require.NoError(t, judgeRefusal(solution.Draft{Status: solution.DraftMisconfigured}))
	require.Error(t, judgeRefusal(solution.Draft{Status: solution.DraftBusy}))
	require.Error(t, judgeRefusal(solution.Draft{Status: solution.DraftReady}))
	require.NoError(t, judgeSecret("made-up", "a clean line"))
	leak := judgeSecret("made-up", "x-api-key: made-up")
	require.Error(t, leak)
	require.NotContains(t, leak.Error(), "made-up")
}

func TestOnlyABusyProviderIsAskedAgain(t *testing.T) {
	for _, tc := range []struct {
		name     string
		statuses []int
		runs     int
	}{
		{"answered", []int{200}, 1},
		{"refused", []int{401}, 1},
		{"failed", []int{500}, 1},
		{"rate limited", []int{429, 200}, 2},
		{"overloaded twice", []int{529, 529, 200}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &meter{limit: 2}
			m.next = roundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.statuses[m.calls-1], Body: io.NopCloser(strings.NewReader(`{"usage":{"input_tokens":3,"output_tokens":4}}`))}, nil
			})
			runs, logs := 0, 0
			call := func() error {
				req, _ := http.NewRequest(http.MethodPost, "http://provider.invalid", nil)
				_, err := m.RoundTrip(req)
				return err
			}
			onceMoreIfBusy(func(string, ...any) { logs++ }, m, 0, func() { runs++; require.NoError(t, call()) })
			require.Equal(t, tc.runs, runs)
			require.Equal(t, tc.runs-1, logs, "a retry is always reported")
			require.Equal(t, 4*m.read().answered, m.read().outputTokens)
			m.calls = m.limit
			require.Error(t, call(), "the call limit does not hold")
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func requireVerdict(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		require.NoError(t, err)
		return
	}
	require.ErrorContains(t, err, want)
}
