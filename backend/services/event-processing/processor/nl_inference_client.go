// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"

	"github.com/devicechain-io/dc-event-processing/internal/nldraft"
	"github.com/devicechain-io/dc-microservice/aiwire"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// inferRuleCandidateMutation carries one NL-authoring prompt to ai-inference (ADR-056), which
// picks the model itself: the one the tenant assigned to the rule-drafting FUNCTION, or its
// tier's default model, in either case only if the tenant is entitled to it (ADR-065). The request
// deliberately carries no model or function: which job this is follows from the mutation being
// called, and a caller able to name either would be choosing its own entitlement.
// The candidate is the raw, untrusted model output — it is validated downstream by
// this service's own rules.Compile firewall, never trusted here. The mutation is authorized by
// the ai:infer authority the service-token client carries, and ai-inference resolves the tenant
// from the token's tenant header to gate external-routing consent.
const inferRuleCandidateMutation = `mutation($request: InferenceRequest!) {
  inferRuleCandidate(request: $request) { candidate model provider }
}`

// inferSolutionCandidateMutation is the same call for the solution-drafting function.
const inferSolutionCandidateMutation = `mutation($request: InferenceRequest!) {
  inferSolutionCandidate(request: $request) { candidate model provider }
}`

// inferenceClient is the drafter's seam to ai-inference: it calls inferRuleCandidate over the
// ADR-044 service-token client (least-privilege ai:infer). It is dependency-inverted behind
// nldraft.Inferer so the drafter never depends on the transport.
type inferenceClient struct {
	client   *svcclient.Client
	url      string
	mutation string
	field    string // the mutation's one root field
}

// NewInferenceSeam builds an isolated ai:infer service-token client aimed at url.
// Its query timeout outwaits the callee's ceiling so ai-inference's own timeout answer arrives.
func NewInferenceSeam(peers *svcclient.Peers, url string) svcclient.Seam {
	return svcclient.Seam{
		Client: peers.With(svcclient.WithQueryTimeout(config.AiInferenceCallerTimeout)).Client(auth.AIInfer),
		URL:    url,
	}
}

// NewInferenceClient wraps the drafter's inference seam built by NewInferenceSeam.
// It returns the drafter's interface so the concrete adapter stays package-private.
func NewInferenceClient(seam svcclient.Seam) nldraft.Inferer {
	return &inferenceClient{client: seam.Client, url: seam.URL, mutation: inferRuleCandidateMutation, field: "inferRuleCandidate"}
}

// NewSolutionInferenceClient is NewInferenceClient for the solution-drafting function.
func NewSolutionInferenceClient(seam svcclient.Seam) nldraft.Inferer {
	return &inferenceClient{client: seam.Client, url: seam.URL, mutation: inferSolutionCandidateMutation, field: "inferSolutionCandidate"}
}

// Infer carries one prompt to the active provider under the given tenant and returns the raw
// candidate. Any error (not configured, no active provider, consent denied, rate limited, or a
// transport failure) propagates to the drafter, which reports it as an unavailable result — the
// caller never sees a partial success. Two transient outcomes are classified so the drafter can
// report them without knowing the transport, and so are the lasting ones in inferenceCauses:
//
//   - rate limited → nldraft.ErrRateLimited, on ai-inference's extensions.code
//   - timed out → nldraft.ErrTimedOut, on ai-inference's extensions.code, or this call's own
//     bound (or ctx's deadline) firing while ai-inference was being asked
//
// Classification reads the GraphQL error's CODE (svcclient.GraphQLError.Codes), never its
// message text, which ai-inference is free to reword. A failure to obtain the service token is
// checked FIRST and stays opaque: user-management being slow is not the model being slow, and
// ai-inference was never asked.
func (c *inferenceClient) Infer(ctx context.Context, tenant, prompt, system string) (nldraft.InferOutput, error) {
	request := map[string]any{"prompt": prompt}
	if system != "" {
		request["system"] = system
	}
	vars := map[string]any{"request": request}

	var out map[string]struct {
		Candidate string `json:"candidate"`
		Model     string `json:"model"`
		Provider  string `json:"provider"`
	}
	if err := c.client.Query(ctx, c.url, tenant, c.mutation, vars, &out); err != nil {
		// Wrapped, not replaced, in every arm: the drafter matches the sentinel while the
		// underlying detail still reaches the server-side log.
		switch {
		case errors.Is(err, svcclient.ErrServiceToken):
			return nldraft.InferOutput{}, fmt.Errorf("ai-inference: %w", err)
		case hasCode(err, aiwire.CodeRateLimited):
			return nldraft.InferOutput{}, fmt.Errorf("ai-inference: %w: %v", nldraft.ErrRateLimited, err)
		case hasCode(err, aiwire.CodeTimedOut) || isTimeout(err):
			return nldraft.InferOutput{}, fmt.Errorf("ai-inference: %w: %v", nldraft.ErrTimedOut, err)
		}
		for code, cause := range inferenceCauses {
			if hasCode(err, code) {
				return nldraft.InferOutput{}, fmt.Errorf("ai-inference: %w: %v", cause, err)
			}
		}
		return nldraft.InferOutput{}, fmt.Errorf("ai-inference: %w", err)
	}
	answer := out[c.field]
	return nldraft.InferOutput{Candidate: answer.Candidate, Model: answer.Model, Provider: answer.Provider}, nil
}

// inferenceCauses are the refusals that trying again does not change. One without a code, an older
// ai-inference's included, is a fault that may pass.
var inferenceCauses = map[string]error{
	aiwire.CodeNotAllowed:    nldraft.ErrNotAllowed,
	aiwire.CodeMisconfigured: nldraft.ErrMisconfigured,
	aiwire.CodeCutOff:        nldraft.ErrCutOff,
	aiwire.CodeRefused:       nldraft.ErrRefused,
}

// hasCode reports whether ai-inference answered with a GraphQL error carrying code.
func hasCode(err error, code string) bool {
	var gqlErr *svcclient.GraphQLError
	return errors.As(err, &gqlErr) && slices.Contains(gqlErr.Codes, code)
}

// isTimeout reports a transport-level timeout: the client's own bound, or a deadline on ctx.
// A cancelled context (the author went away) is deliberately NOT a timeout.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// compile-time assertion that the client satisfies the drafter's Inferer contract.
var _ nldraft.Inferer = (*inferenceClient)(nil)
