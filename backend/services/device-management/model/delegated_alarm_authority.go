// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/httptransport"
)

const (
	delegatedAlarmAckAuthorityProtocol = "delegated-alarm-ack/v1"
	maxDelegatedAlarmAuthorityResponse = 64 << 10
	maxDelegatedAlarmProposerProof     = 4096 // User-management's review proof limit.
	// An RS256 signature is as long as the signing key's modulus, and user-management's
	// keys are at least 2048 bits. Anything shorter is not a proof it signed.
	minDelegatedAlarmProofSignature = 256
)

const delegatedAlarmAuthorityQuery = `query DelegatedAlarmAckProposalAuthority($customer: String!) {
  delegatedAlarmAckProposalAuthority(customer: $customer) {
    protocol customer principal session membership ttlSeconds proposalsPerHour proposerProof
    review { required authorities stepUpMaxAgeSeconds selfRule policySource policyVersion }
  }
}`

const delegatedAlarmReviewQuery = `query DelegatedAlarmAckReviewAuthority($input: DelegatedAlarmAckReviewInput!) {
  delegatedAlarmAckReviewAuthority(input: $input)
}`

type DelegatedAlarmReviewAuthority interface {
	AuthorizeDelegatedAlarmReview(ctx context.Context, row *DelegatedAlarmProposal) error
}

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

func (c *CallerDelegatedAlarmAuthority) query(ctx context.Context, query string, variables, envelope any) error {
	bearer, hasBearer := auth.BearerFromContext(ctx)
	if !hasBearer || strings.TrimSpace(bearer) == "" {
		return auth.ErrForbidden
	}
	body, err := json.Marshal(map[string]any{
		"query": query, "variables": variables,
	})
	if err != nil {
		return actiongate.ErrPolicyUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return actiongate.ErrPolicyUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := c.http.Do(req)
	if err != nil {
		return actiongate.ErrPolicyUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return actiongate.ErrPolicyUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxDelegatedAlarmAuthorityResponse+1))
	if err != nil || len(raw) > maxDelegatedAlarmAuthorityResponse {
		return actiongate.ErrPolicyUnavailable
	}
	// Refuse ambiguous answers before encoding/json can discard a repeated member.
	if rejectDuplicateMembers(raw) != nil || json.Unmarshal(raw, envelope) != nil {
		return actiongate.ErrPolicyUnavailable
	}
	return nil
}

func (c *CallerDelegatedAlarmAuthority) AuthorizeDelegatedAlarm(ctx context.Context, customer string) (DelegatedAlarmGrant, error) {
	claims, ok := auth.ClaimsFromContext(ctx)
	if !ok {
		return DelegatedAlarmGrant{}, auth.ErrForbidden
	}
	var envelope struct {
		Data struct {
			Authority *delegatedAlarmAuthorityResponse `json:"delegatedAlarmAckProposalAuthority"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := c.query(ctx, delegatedAlarmAuthorityQuery, map[string]string{"customer": customer}, &envelope); err != nil {
		return DelegatedAlarmGrant{}, err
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
	proofExpiresAt, ok := proposerProofExpiry(answer.ProposerProof)
	if !ok || !slices.Contains(review.Authorities, string(auth.AlarmDelegatedAckReview)) {
		return DelegatedAlarmGrant{}, actiongate.ErrPolicyUnavailable
	}
	return DelegatedAlarmGrant{
		Membership:       answer.Membership,
		ProposerProof:    answer.ProposerProof,
		ProofExpiresAt:   proofExpiresAt,
		TTLSeconds:       int64(answer.TTLSeconds),
		ProposalsPerHour: int(answer.ProposalsPerHour),
		Review: approval.Approvers{
			Required: int(review.Required), Authorities: review.Authorities,
			StepUpMaxAgeSeconds: int64(review.StepUpMaxAgeSeconds), SelfRule: review.SelfRule,
			Policy: approval.Policy{Source: review.PolicySource, Version: review.PolicyVersion},
		},
	}, nil
}

// AuthorizeDelegatedAlarmReview uses the original stored binding, never a new
// proposer grant. A legacy receipt can still be read but cannot be reviewed.
func (c *CallerDelegatedAlarmAuthority) AuthorizeDelegatedAlarmReview(ctx context.Context, row *DelegatedAlarmProposal) error {
	claims, ok := auth.ClaimsFromContext(ctx)
	tenant, scoped := core.TenantFromContext(ctx)
	if !ok || !scoped || core.IsSystemContext(ctx) || claims.Tenant != tenant || row == nil || row.TenantId != tenant {
		return auth.ErrForbidden
	}
	var terms delegatedAlarmStoredTerms
	if rejectDuplicateMembers(row.Terms) != nil || json.Unmarshal(row.Terms, &terms) != nil ||
		terms.Protocol != delegatedAlarmAckV1 || terms.Tenant != tenant ||
		terms.Customer == "" || terms.Customer != row.Customer || terms.Principal == "" || terms.Principal != row.Principal ||
		terms.Session == "" || terms.Session != row.SessionId || terms.Membership == "" || terms.Membership != row.Membership ||
		terms.Review.Policy.Version == "" {
		return actiongate.ErrPolicyUnavailable
	}
	if expiry, valid := proposerProofExpiry(terms.ProposerProof); !valid || !expiry.After(time.Now()) {
		return auth.ErrForbidden
	}
	variables := map[string]any{"input": map[string]string{
		"customer": terms.Customer, "principal": terms.Principal, "session": terms.Session,
		"membership": terms.Membership, "policyVersion": terms.Review.Policy.Version, "proposerProof": terms.ProposerProof,
	}}
	// Match field names exactly. Even partial data accompanied by GraphQL errors
	// is unavailable, and only an explicit null denotes a live refusal.
	var envelope map[string]json.RawMessage
	if err := c.query(ctx, delegatedAlarmReviewQuery, variables, &envelope); err != nil {
		return err
	}
	var data map[string]*string
	if len(envelope) != 1 || json.Unmarshal(envelope["data"], &data) != nil || len(data) != 1 {
		return actiongate.ErrPolicyUnavailable
	}
	answer, ok := data["delegatedAlarmAckReviewAuthority"]
	if !ok {
		return actiongate.ErrPolicyUnavailable
	}
	if answer == nil {
		return auth.ErrForbidden
	}
	if *answer != delegatedAlarmAckAuthorityProtocol {
		return actiongate.ErrPolicyUnavailable
	}
	return nil
}

// proposerProofExpiry checks the proof's SHAPE only: a compact JWS whose header names RS256
// and a key, with a signature as long as one from user-management's keys, and a payload that
// names its expiry. The signature itself is verified by user-management, which holds the keys,
// when the proposal is reviewed; this refuses the receipt now for a proof that could never pass
// then (unsigned, "none", truncated, no expiry). The expiry it returns bounds the receipt's own,
// so a receipt never stays open after the proof its review needs has lapsed.
func proposerProofExpiry(proof string) (time.Time, bool) {
	if len(proof) == 0 || len(proof) > maxDelegatedAlarmProposerProof {
		return time.Time{}, false
	}
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	rawHeader, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return time.Time{}, false
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if json.Unmarshal(rawHeader, &header) != nil || header.Alg != "RS256" || header.Kid == "" {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(payload) == 0 {
		return time.Time{}, false
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.Exp < 1 || claims.Exp > float64(1<<40) {
		return time.Time{}, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) < minDelegatedAlarmProofSignature {
		return time.Time{}, false
	}
	return time.Unix(int64(claims.Exp), 0).UTC(), true
}

var errDuplicateMember = errors.New("a JSON object repeats a member")

// rejectDuplicateMembers walks a JSON document and refuses any object that names a member twice.
// Names are compared as encoding/json matches them to struct fields, case-insensitively: a
// "session" followed by a "Session" lands in the same field, and is the same ambiguity.
func rejectDuplicateMembers(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := walkJSONValue(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data after the JSON document")
	}
	return nil
}

func walkJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]struct{}{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return err
			}
			name, ok := key.(string)
			if !ok {
				return errors.New("a JSON object member has no name")
			}
			folded := foldMemberName(name)
			if _, dup := seen[folded]; dup {
				return errDuplicateMember
			}
			seen[folded] = struct{}{}
			if err := walkJSONValue(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token() // the closing brace
		return err
	case json.Delim('['):
		for dec.More() {
			if err := walkJSONValue(dec); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return nil
}

// foldMemberName maps every rune to the smallest member of its case-folding orbit, so two
// names that strings.EqualFold (and encoding/json's field matching) treat as one fold to one
// key, the Kelvin sign and the long s included.
func foldMemberName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		b.WriteRune(least)
	}
	return b.String()
}
