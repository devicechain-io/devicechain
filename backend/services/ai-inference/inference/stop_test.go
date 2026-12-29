// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// An answer that stopped early is not a draft, however good the text it carries looks, and what a
// provider refuses is told apart from what passes. What was spent is reported either way.
func TestAnAnswerIsReadForWhyItStopped(t *testing.T) {
	claude := func(stop string) string {
		return `{"model":"m","stop_reason":"` + stop + `","content":[{"type":"text","text":"{}"}],"usage":{"output_tokens":7}}`
	}
	openAI := func(stop, refusal string) string {
		return `{"model":"m","choices":[{"finish_reason":"` + stop + `","message":{"content":"{}","refusal":` + refusal + `}}],"usage":{"completion_tokens":7}}`
	}
	for name, tc := range map[string]struct {
		openAI bool
		status int
		body   string
		want   error
		passes bool
	}{
		"claude finished":        {body: claude("end_turn")},
		"claude cut off":         {body: claude("max_tokens"), want: ErrCutOff},
		"claude context full":    {body: claude("model_context_window_exceeded"), want: ErrCutOff},
		"claude declined":        {body: claude("refusal"), want: ErrRefused},
		"claude thought only":    {body: `{"stop_reason":"max_tokens","content":[{"type":"thinking","thinking":""}],"usage":{"output_tokens":7}}`, want: ErrCutOff},
		"claude key refused":     {status: 401, want: ErrMisconfigured},
		"claude unknown model":   {status: 404, want: ErrMisconfigured},
		"claude rate limited":    {status: 429, passes: true},
		"claude overloaded":      {status: 529, passes: true},
		"openai finished":        {openAI: true, body: openAI("stop", "null")},
		"openai cut off":         {openAI: true, body: openAI("length", "null"), want: ErrCutOff},
		"openai filtered":        {openAI: true, body: openAI("content_filter", "null"), want: ErrRefused},
		"openai declined":        {openAI: true, body: openAI("stop", `"no"`), want: ErrRefused},
		"openai key refused":     {openAI: true, status: 401, want: ErrMisconfigured},
		"openai service failing": {openAI: true, status: 503, passes: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			var p Provider
			var err error
			if tc.openAI {
				p, err = newOpenAICompatibleProvider(srv.Client(), srv.URL, "m", "k", 16)
			} else {
				p, err = newClaudeProvider(srv.Client(), srv.URL, "m", "k", 16)
			}
			require.NoError(t, err)
			out, err := p.Infer(context.Background(), Input{Prompt: "hi"})
			if tc.status == 0 {
				require.Equal(t, 7, out.OutputTokens)
			}
			switch {
			case tc.want != nil:
				require.ErrorIs(t, err, tc.want)
				require.Empty(t, out.Candidate)
			case tc.passes:
				require.Error(t, err)
				for _, lasting := range []error{ErrMisconfigured, ErrCutOff, ErrRefused, ErrUnavailable} {
					require.NotErrorIs(t, err, lasting)
				}
			default:
				require.NoError(t, err)
				require.Equal(t, "{}", out.Candidate)
			}
		})
	}
}
