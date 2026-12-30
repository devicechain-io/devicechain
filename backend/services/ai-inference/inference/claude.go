// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/devicechain-io/dc-microservice/httpsink"
	"github.com/rs/zerolog/log"
)

const (
	// anthropicDefaultBase is the public Anthropic API base URL, used when a provider
	// row carries no Endpoint override.
	anthropicDefaultBase = "https://api.anthropic.com"
	// anthropicMessagesPath is the Messages API path appended to the base URL.
	anthropicMessagesPath = "/v1/messages"
	// anthropicVersion is the required Anthropic API version header.
	anthropicVersion = "2023-06-01"
	// maxInferenceResponseBytes caps the response read so a misbehaving endpoint cannot
	// exhaust memory. A rule candidate is small; 1 MiB is generous headroom.
	maxInferenceResponseBytes = 1 << 20
)

// noFollowRedirect returns a 3xx as the response rather than following it, so an
// endpoint cannot 302 the request onto a different (internal) target — the same SSRF
// posture core/httpsink enforces for tenant webhooks. The resulting non-2xx is
// reported as a provider error.
func noFollowRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// defaultInferenceClient is the shared outbound client for inference calls. Each call
// is bounded by a context deadline (from the configured inference timeout), so no
// client-level Timeout is set; only the no-redirect policy is pinned.
var defaultInferenceClient = &http.Client{CheckRedirect: noFollowRedirect}

// claudeProvider calls the Anthropic Messages API. It is constructed by the resolver
// from a provider row (endpoint + model), the resolved API key, and the configured
// output-token cap. The key lives only in this struct and the request header — it is
// never placed in the URL, the request/response body I format, or any error text.
type claudeProvider struct {
	client    *http.Client
	url       string
	apiKey    string
	model     string
	maxTokens int
}

// newClaudeProvider builds a Claude provider. endpoint overrides the API base URL
// (empty ⇒ the public Anthropic API); the Messages path is appended and the resulting
// URL is validated http/https with a host and no embedded credentials (httpsink's
// SSRF-lite check — the operator sets the endpoint under ai:admin, so a typo is caught
// here). A nil client uses the package default.
func newClaudeProvider(client *http.Client, endpoint, model, apiKey string, maxTokens int) (*claudeProvider, error) {
	base := strings.TrimSpace(endpoint)
	if base == "" {
		base = anthropicDefaultBase
	}
	full := strings.TrimRight(base, "/") + anthropicMessagesPath
	if _, err := httpsink.ValidateURL(full); err != nil {
		return nil, fmt.Errorf("%w: %w: %v", ErrUnavailable, ErrMisconfigured, err)
	}
	if client == nil {
		client = defaultInferenceClient
	} else {
		// Force the no-redirect SSRF policy onto a caller-supplied client too, so the
		// guarantee never depends on the caller having set CheckRedirect (mirrors
		// httpsink.Send). Clone (shallow) to override only the redirect policy; the
		// Transport/Jar are shared, which is safe.
		clone := *client
		clone.CheckRedirect = noFollowRedirect
		client = &clone
	}
	return &claudeProvider{client: client, url: full, apiKey: apiKey, model: model, maxTokens: maxTokens}, nil
}

// claudeRequest is the Messages API request body.
type claudeRequest struct {
	Model     string          `json:"model"`
	MaxTokens int             `json:"max_tokens"`
	System    string          `json:"system,omitempty"`
	Messages  []claudeMessage `json:"messages"`
}

type claudeMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// claudeResponse is the subset of the Messages API response we read.
type claudeResponse struct {
	Model   string `json:"model"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	// StopReason says why the model stopped; see claudeStop.
	StopReason string `json:"stop_reason"`
	// Usage is what the call actually cost. The Messages API reports it on every
	// response; reading it is what makes inference spend observable at all (nothing
	// else in the platform counts tokens). Absent from a provider that does not report
	// usage, in which case it reads as zero — reported as unknown, never as free.
	Usage struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// claudeStop is the error for an answer that is not one, however much text it carries.
func claudeStop(reason string) error {
	switch reason {
	case "max_tokens", "model_context_window_exceeded":
		return ErrCutOff
	case "refusal":
		return ErrRefused
	}
	return nil
}

// Infer runs one prompt through the Messages API and returns the concatenated text
// content. The call is bounded by ctx. A transport error, a non-2xx, or an empty
// completion is an error; none of them can carry the API key (it is only ever set as a
// request header, never formatted into a URL/body/error).
func (p *claudeProvider) Infer(ctx context.Context, in Input) (Output, error) {
	body, err := json.Marshal(claudeRequest{
		Model:     p.model,
		MaxTokens: in.outputCap(p.maxTokens),
		System:    in.System,
		Messages:  []claudeMessage{{Role: "user", Content: in.Prompt}},
	})
	if err != nil {
		return Output{}, fmt.Errorf("marshal inference request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(body))
	if err != nil {
		return Output{}, fmt.Errorf("build inference request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", anthropicVersion)
	req.Header.Set("x-api-key", p.apiKey)

	resp, err := p.client.Do(req)
	if err != nil {
		// The URL carries no credential (validated userinfo-free at build), so it is safe
		// to include; the key is a header, never echoed here.
		return Output{}, fmt.Errorf("call inference provider %s: %w", p.url, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxInferenceResponseBytes))
	if err != nil {
		return Output{}, fmt.Errorf("read inference response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// A key is on the wire (the x-api-key header), so NEVER surface the response body
		// in the returned error: the body is the ENDPOINT's, not ours, and a reflecting
		// proxy/gateway/WAF error page could echo the request header and leak the key into
		// the tenant-facing error and the logs. This mirrors core/httpsink's suppression
		// of a secret-bearing call's body. The log gets the provider's error type and code
		// (logProviderError); the caller learns only the status code.
		logProviderError(resp.StatusCode, raw)
		return Output{}, statusError(resp.StatusCode)
	}

	var parsed claudeResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Output{}, fmt.Errorf("decode inference response: %w", err)
	}
	usage := Output{Model: parsed.Model, InputTokens: parsed.Usage.InputTokens, OutputTokens: parsed.Usage.OutputTokens}
	if err := claudeStop(parsed.StopReason); err != nil {
		return usage, err
	}
	var text strings.Builder
	for _, block := range parsed.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	// Scrub any occurrence of the key from the candidate (belt-and-suspenders vs a
	// purpose-built reflecting endpoint) before it is returned verbatim to the caller.
	candidate := redact(text.String(), p.apiKey)
	if strings.TrimSpace(candidate) == "" {
		return Output{}, fmt.Errorf("inference provider returned no text content")
	}
	usage.Candidate = candidate
	return usage, nil
}

// statusError is a provider's non-success answer. What the provider will refuse every time is a
// setup fault; a limit, an overload and an outage pass.
func statusError(status int) error {
	switch {
	case status >= 500, status == http.StatusTooManyRequests, status == http.StatusRequestTimeout, status == http.StatusConflict:
		return fmt.Errorf("inference provider returned %d", status)
	}
	return fmt.Errorf("%w: inference provider returned %d", ErrMisconfigured, status)
}

// knownProviderErrors are the error types and codes the providers document. A log line carries one
// of these or "other": an answer can put the person's own words in either field.
var knownProviderErrors = map[string]bool{
	"account_deactivated": true, "api_error": true, "authentication_error": true, "billing_error": true,
	"billing_hard_limit_reached": true, "conflict_error": true, "content_filter": true,
	"content_policy_violation": true, "context_length_exceeded": true, "insufficient_quota": true,
	"invalid_api_key": true, "invalid_request_error": true, "invalid_type": true, "invalid_value": true,
	"missing_required_parameter": true, "model_not_found": true, "not_found_error": true,
	"overloaded_error": true, "permission_error": true, "rate_limit_error": true,
	"rate_limit_exceeded": true, "request_too_large": true, "server_error": true,
	"string_above_max_length": true, "timeout_error": true, "unsupported_parameter": true,
	"unsupported_value": true,
}

// logProviderError records a non-success answer for the operator: the status and the provider's error
// type and code, when known. Never the body: providers quote the prompt in their messages, and the prompt
// holds a person's words.
func logProviderError(status int, raw []byte) {
	var parsed struct {
		Error struct {
			Type any `json:"type"`
			Code any `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed) // Another shape leaves both empty.
	event := log.Warn().Int("status", status)
	for field, value := range map[string]any{"errorType": parsed.Error.Type, "errorCode": parsed.Error.Code} {
		if value == nil {
			continue
		}
		name, _ := value.(string)
		if !knownProviderErrors[name] {
			name = "other"
		}
		event = event.Str(field, name)
	}
	event.Msg("Inference provider returned a non-success status")
}

// redact replaces any occurrence of secret in s with a placeholder, so a provider
// response that reflected the API key cannot carry it into a candidate or a log.
func redact(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[redacted]")
}
