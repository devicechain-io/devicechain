// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/httptransport"
)

const (
	delegatedAlarmAckAuthorityProtocol = "delegated-alarm-ack/v1"
	maxDelegatedAlarmAuthorityResponse = 64 << 10
	maxDelegatedAlarmProposerProof     = 4096 // User-management's review proof limit.
)

const delegatedAlarmAuthorityQuery = `query DelegatedAlarmAckProposalAuthority($customer: String!) {
  delegatedAlarmAckProposalAuthority(customer: $customer) {
    protocol customer principal session membership ttlSeconds proposalsPerHour proposerProof
    review { required authorities stepUpMaxAgeSeconds selfRule policySource policyVersion }
  }
}`

// CallerDelegatedAlarmAuthority asks user-management under the original access token
// on every invocation so the rollout switch and live standing are always consulted.
type CallerDelegatedAlarmAuthority struct {
	url  string
	http *http.Client
}

func NewCallerDelegatedAlarmAuthority(url string) *CallerDelegatedAlarmAuthority {
	return &CallerDelegatedAlarmAuthority{url: url, http: &http.Client{
		Timeout:   10 * time.Second,
		Transport: httptransport.New(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

type delegatedAlarmAuthorityResponse struct {
	Protocol         string `json:"protocol"`
	Customer         string `json:"customer"`
	Principal        string `json:"principal"`
	Session          string `json:"session"`
	Membership       string `json:"membership"`
	TTLSeconds       int32  `json:"ttlSeconds"`
	ProposalsPerHour int32  `json:"proposalsPerHour"`
	ProposerProof    string `json:"proposerProof"`
	Review           struct {
		Required            int32             `json:"required"`
		Authorities         []string          `json:"authorities"`
		StepUpMaxAgeSeconds int32             `json:"stepUpMaxAgeSeconds"`
		SelfRule            approval.SelfRule `json:"selfRule"`
		PolicySource        string            `json:"policySource"`
		PolicyVersion       string            `json:"policyVersion"`
	} `json:"review"`
}

func (c *CallerDelegatedAlarmAuthority) AuthorizeDelegatedAlarm(ctx context.Context, customer string) (DelegatedAlarmGrant, error) {
	claims, hasClaims := auth.ClaimsFromContext(ctx)
	bearer, hasBearer := auth.BearerFromContext(ctx)
	if !hasClaims || !hasBearer {
		return DelegatedAlarmGrant{}, auth.ErrForbidden
	}
	body, err := json.Marshal(map[string]any{
		"query": delegatedAlarmAuthorityQuery, "variables": map[string]string{"customer": customer},
	})
	if err != nil {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := c.http.Do(req)
	if err != nil {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDelegatedAlarmAuthorityResponse+1))
	if err != nil || len(raw) > maxDelegatedAlarmAuthorityResponse {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	var envelope struct {
		Data struct {
			Authority *delegatedAlarmAuthorityResponse `json:"delegatedAlarmAckProposalAuthority"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	if len(envelope.Errors) != 0 {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	answer := envelope.Data.Authority
	if answer == nil {
		return DelegatedAlarmGrant{}, auth.ErrForbidden
	}
	if answer.Protocol != delegatedAlarmAckAuthorityProtocol ||
		answer.Customer != customer || answer.Principal != claims.Username || answer.Session != string(claims.SessionID) {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	review := answer.Review
	if strings.TrimSpace(answer.ProposerProof) == "" || len(answer.ProposerProof) > maxDelegatedAlarmProposerProof ||
		!slices.Contains(review.Authorities, string(auth.AlarmDelegatedAckReview)) {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	return DelegatedAlarmGrant{
		Membership:       answer.Membership,
		ProposerProof:    answer.ProposerProof,
		TTLSeconds:       int64(answer.TTLSeconds),
		ProposalsPerHour: int(answer.ProposalsPerHour),
		Review: approval.Approvers{
			Required: int(review.Required), Authorities: review.Authorities,
			StepUpMaxAgeSeconds: int64(review.StepUpMaxAgeSeconds), SelfRule: review.SelfRule,
			Policy: approval.Policy{Source: review.PolicySource, Version: review.PolicyVersion},
		},
	}, nil
}
