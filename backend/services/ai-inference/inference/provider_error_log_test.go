// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
)

// A provider's error can quote the prompt, which is a person's own words. The log says what kind of
// failure it was and nothing the person wrote.
func TestAProviderErrorIsLoggedWithoutItsBody(t *testing.T) {
	const said = "the vault at 12 Harbor Street"
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"type and code": {`{"error":{"type":"invalid_request_error","code":"context_length_exceeded","message":"` + said + `"}}`, []string{"invalid_request_error", "context_length_exceeded"}},
		"numeric code":  {`{"error":{"code":429,"message":"` + said + `"}}`, []string{"429"}},
		"prose as type": {`{"error":{"type":"` + said + `"}}`, nil},
		"string error":  {`{"error":"` + said + `"}`, nil},
		"not json":      {`<html>` + said, nil},
		"key reflected": {`{"error":{"type":"kkkkkkkk"}}`, nil},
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
			for _, p := range []Provider{claude, openAI} {
				var out bytes.Buffer
				previous := log.Logger
				log.Logger = zerolog.New(&out)
				_, err := p.Infer(context.Background(), Input{Prompt: said})
				log.Logger = previous
				require.ErrorContains(t, err, "400")
				require.Contains(t, out.String(), `"status":400`)
				require.NotContains(t, out.String()+err.Error(), "Harbor")
				require.NotContains(t, out.String(), "kkkkkkkk")
				for _, w := range tc.want {
					require.Contains(t, out.String(), w)
				}
			}
		})
	}
}
