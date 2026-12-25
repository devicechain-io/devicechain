// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/stretchr/testify/require"
)

var inferenceLogs *dctest.LogSink

func TestMain(m *testing.M) {
	inferenceLogs = dctest.InstallLogSink()
	os.Exit(m.Run())
}

// A provider's error can quote the prompt, which is a person's own words. The log says what kind of
// failure it was and nothing the person wrote.
func TestAProviderErrorIsLoggedWithoutItsBody(t *testing.T) {
	const said = "the vault at 12 Harbor Street"
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"type and code": {`{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"` + said + `"}}`, []string{"invalid_request_error", "context_length_exceeded"}},
		"numeric code":  {`{"error":{"code":429,"message":"` + said + `"}}`, []string{`"errorCode":"other"`}},
		"echoed code":   {`{"error":{"type":"Harbor-17","code":"Harbor-17"}}`, []string{`"errorType":"other"`, `"errorCode":"other"`}},
		"prose as type": {`{"error":{"type":"` + said + `"}}`, []string{`"errorType":"other"`}},
		"string error":  {`{"error":"` + said + `"}`, nil},
		"not json":      {`<html>` + said, nil},
		"key reflected": {`{"error":{"type":"kkkkkkkk"}}`, []string{`"errorType":"other"`}},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			claude, err := newClaudeProvider(srv.Client(), srv.URL, "m", "kkkkkkkk", 16)
			require.NoError(t, err)
			openAI, err := newOpenAICompatibleProvider(srv.Client(), srv.URL, "m", "kkkkkkkk", 16)
			require.NoError(t, err)
			for adapter, p := range map[string]Provider{"claude": claude, "openai": openAI} {
				t.Run(adapter, func(t *testing.T) {
					out := inferenceLogs.Capture(t)
					_, err := p.Infer(context.Background(), Input{Prompt: said})
					require.ErrorContains(t, err, "400")
					require.Contains(t, out.String(), `"status":400`)
					require.NotContains(t, out.String()+err.Error(), "Harbor")
					require.NotContains(t, out.String(), "kkkkkkkk")
					for _, w := range tc.want {
						require.Contains(t, out.String(), w)
					}
				})
			}
		})
	}
}
