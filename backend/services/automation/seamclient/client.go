// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package seamclient is the automation area's client of device-management's intent observation
// seam: the model.Seam that publish and rollback ask about a target and about every overlap
// candidate, and the model.Observer an evaluation reads (observe.go). It sends the documents
// registered by Documents. The separate promotion client sends a fixed read to user-management.
// The observation client owns no identity and no mint. It sends through the area-bound
// device:read client main.go builds (svcclient.Seam), under the caller's tenant.
//
// 🔴 IT NEVER TURNS A NON-ANSWER INTO AN ANSWER. A seam refusal, an older device-management that
// does not serve the seam, a transport failure, a missing or null field: each is an error, and
// model.PhaseA refuses the publish DEPENDENCY_UNAVAILABLE. The two nullable answers (an owner's
// standing, a tenant's readiness) keep their null as "no answer could be had", apart from both
// true and false, and apart from a call that failed. Nothing here defaults a count to zero,
// a rejection to false or an intersection to "disjoint". An older seam's missing
// optional overlap size is unknown; the existence answer still decides admission.
package seamclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// Querier is the part of svcclient.Client the seam client uses.
type Querier interface {
	Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error
}

// Client is the real model.Seam, over one device-management GraphQL endpoint.
type Client struct {
	q   Querier
	url string
}

var _ model.Seam = (*Client)(nil)

// New is the seam over the client and URL wirePeers built for device-management.
func New(seam svcclient.Seam) *Client { return &Client{q: seam.Client, url: seam.URL} }

// NewWith is the seam over any Querier; for tests.
func NewWith(q Querier, url string) *Client { return &Client{q: q, url: url} }

func targetVar(t model.Target) map[string]any {
	return map[string]any{"groupToken": t.GroupToken, "version": t.Version}
}

// The answers as they arrive. Every field is a pointer so a field the answer lacks is told apart
// from a zero: a non-null field that is missing or null makes the whole answer malformed.
type declarationWire struct {
	DeclaredValueType *string `json:"declaredValueType"`
	Count             *int64  `json:"count"`
}

type digestWire struct {
	Rejected        *bool              `json:"rejected"`
	Code            *string            `json:"code"`
	Reason          *string            `json:"reason"`
	ResolvedVersion *int64             `json:"resolvedVersion"`
	MemberCount     *int64             `json:"memberCount"`
	Digest          *string            `json:"digest"`
	Declarations    *[]declarationWire `json:"declarations"`
	PresentCount    *int64             `json:"presentCount"`
	OversizeCount   *int64             `json:"oversizeCount"`
}

type intersectWire struct {
	Rejected           *bool   `json:"rejected"`
	Code               *string `json:"code"`
	Reason             *string `json:"reason"`
	Intersects         *bool   `json:"intersects"`
	OverlapCount       *int64  `json:"overlapCount"`
	OverlapCountCapped *bool   `json:"overlapCountCapped"`
}

// errMalformed is an answer that is missing a field the schema says is never null. It is
// device-management answering something this build cannot read, never an answer.
var errMalformed = errors.New("malformed answer")

func malformed(doc Document, what string) error {
	return fmt.Errorf("device-management's %s answer is unusable: %w: %s", doc.Field, errMalformed, what)
}

// Digest asks configurationKeyStateDigest about target and key.
func (c *Client) Digest(ctx context.Context, target model.Target, key string) (model.DigestAnswer, error) {
	return c.digest(ctx, digestDocument, map[string]any{"target": targetVar(target), "key": key})
}

// DigestBounded asks the compatible seam to use an explicit observation bound.
func (c *Client) DigestBounded(ctx context.Context, target model.Target, key string, bound int64) (model.DigestAnswer, error) {
	return c.digest(ctx, boundedDigestDocument, map[string]any{"target": targetVar(target), "key": key, "observationBound": bound})
}

func (c *Client) digest(ctx context.Context, doc Document, vars map[string]any) (model.DigestAnswer, error) {
	var w digestWire
	if err := c.query(ctx, doc, vars, &w,
		func(present bool) (bool, error) {
			if !present {
				return false, malformed(doc, "the field is null or absent")
			}
			switch {
			case w.Rejected == nil:
				return false, malformed(doc, "rejected is missing")
			case w.ResolvedVersion == nil, w.MemberCount == nil, w.PresentCount == nil, w.OversizeCount == nil:
				return false, malformed(doc, "a count is missing")
			case w.Declarations == nil:
				return false, malformed(doc, "declarations is missing")
			}
			for _, d := range *w.Declarations {
				if d.Count == nil {
					return false, malformed(doc, "a declaration's count is missing")
				}
			}
			return *w.Rejected, nil
		}); err != nil {
		return model.DigestAnswer{}, err
	}
	a := model.DigestAnswer{
		Rejected: *w.Rejected, Code: w.Code, Reason: w.Reason, ResolvedVersion: *w.ResolvedVersion,
		MemberCount: *w.MemberCount, Digest: w.Digest, PresentCount: *w.PresentCount, OversizeCount: *w.OversizeCount,
	}
	for _, d := range *w.Declarations {
		a.Declarations = append(a.Declarations, model.Declaration{DeclaredValueType: d.DeclaredValueType, Count: *d.Count})
	}
	return a, nil
}

// OversizeDigest asks for the digest of the values the target digest reports by length alone, ""
// when no member holds one any more.
func (c *Client) OversizeDigest(ctx context.Context, target model.Target, key string) (string, error) {
	var w struct {
		Rejected       *bool   `json:"rejected"`
		OversizeCount  *int64  `json:"oversizeCount"`
		OversizeDigest *string `json:"oversizeDigest"`
	}
	doc := oversizeDigestDocument
	err := c.query(ctx, doc, map[string]any{"target": targetVar(target), "key": key, "observationBound": intent.MaxCompatibleDevicesPerIntent}, &w,
		func(present bool) (bool, error) {
			switch {
			case !present, w.Rejected == nil, w.OversizeCount == nil:
				return false, malformed(doc, "a field is null or absent")
			case *w.OversizeCount > 0 && w.OversizeDigest == nil:
				return false, malformed(doc, "oversizeDigest is missing")
			}
			return *w.Rejected, nil
		})
	if err != nil || w.OversizeDigest == nil {
		return "", err
	}
	return *w.OversizeDigest, nil
}

// Intersect asks groupTargetsIntersect about a and b. Intersects stays nil when the served field
// is null; model.PhaseA never reads a nil as "disjoint".
func (c *Client) Intersect(ctx context.Context, a, b model.Target) (model.IntersectAnswer, error) {
	var w intersectWire
	read := func(doc Document) error {
		w = intersectWire{}
		return c.query(ctx, doc, map[string]any{"a": targetVar(a), "b": targetVar(b)}, &w,
			func(present bool) (bool, error) {
				if !present {
					return false, malformed(doc, "the field is null or absent")
				}
				if w.Rejected == nil {
					return false, malformed(doc, "rejected is missing")
				}
				return *w.Rejected, nil
			})
	}
	err := read(intersectDocument)
	// A rolling upgrade can route this request to a schema without the optional
	// size fields. Retry only that validation refusal, with the shipped document.
	// No capability is cached: the next request can reach a different pod.
	if missingOverlapFields(err) && ctx.Err() == nil {
		err = read(legacyIntersectDocument)
	}
	if err != nil {
		return model.IntersectAnswer{}, err
	}
	return model.IntersectAnswer{Rejected: *w.Rejected, Code: w.Code, Reason: w.Reason, Intersects: w.Intersects,
		OverlapCount: w.OverlapCount, OverlapCountCapped: w.OverlapCountCapped}, nil
}

func missingOverlapFields(err error) bool {
	var gql *svcclient.GraphQLError
	if !errors.As(err, &gql) || len(gql.Messages) == 0 {
		return false
	}
	for _, m := range gql.Messages {
		if !strings.HasPrefix(m, `Cannot query field "overlapCount" on type "GroupTargetsIntersection"`) &&
			!strings.HasPrefix(m, `Cannot query field "overlapCountCapped" on type "GroupTargetsIntersection"`) {
			return false
		}
	}
	return true
}

// query sends doc once and decodes data[doc.Field] into out, then lets check judge it: present
// is false when the field is null or absent (including when the response carried no data at
// all), and check returns whether the answer is a rejection. Every query sent is one attempt
// on the metric, counted by its actual outcome; a failed token mint sends no query.
func (c *Client) query(ctx context.Context, doc Document, vars map[string]any, out any,
	check func(present bool) (rejected bool, err error)) error {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return errors.New("a seam call needs a tenant")
	}
	// data is decoded field by field: a json.RawMessage left nil means the field never arrived.
	var data map[string]json.RawMessage
	err := c.q.Query(ctx, c.url, tenant, doc.Text, vars, &data)
	if err != nil {
		if errors.Is(err, svcclient.ErrServiceToken) {
			return fmt.Errorf("user-management service-token mint failed for %s: %w", doc.Field, err)
		}
		result, err := classify(ctx, doc, err)
		observe(doc.Op, result)
		return err
	}
	raw := data[doc.Field]
	present := len(raw) > 0 && string(raw) != "null"
	if present {
		if err := json.Unmarshal(raw, out); err != nil {
			observe(doc.Op, ResultMalformed)
			return malformed(doc, err.Error())
		}
	}
	rejected, err := check(present)
	switch {
	case err != nil:
		observe(doc.Op, ResultMalformed)
		return err
	case rejected:
		observe(doc.Op, ResultRejected)
	default:
		observe(doc.Op, ResultOK)
	}
	return nil
}

// classify names a failed call's outcome and returns the error the caller sees: a
// *model.SeamError for the seam's own SEAM_BUSY and SEAM_TIMEOUT, model.ErrSeamUnserved for a
// device-management that does not serve the query, and svcclient.ErrResponseTooLarge kept
// readable for the page walk.
//
// 🔴 THE SEAM'S OWN CODES ARE READ FIRST. svcclient.IsUnavailable is false for every GraphQL
// error, so SEAM_BUSY and SEAM_TIMEOUT must be taken from the error's codes before any transport
// reading, or a busy seam would never be retried and a timeout never named. Neither is an answer.
func classify(ctx context.Context, doc Document, err error) (string, error) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ResultDeadline, err
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return ResultError, err
	}
	var gql *svcclient.GraphQLError
	if errors.As(err, &gql) {
		switch {
		case hasCode(gql, model.SeamTimeout):
			return ResultTimeout, &model.SeamError{Code: model.SeamTimeout, Message: strings.Join(gql.Messages, "; ")}
		case hasCode(gql, model.SeamBusy):
			return ResultBusy, &model.SeamError{Code: model.SeamBusy, Message: strings.Join(gql.Messages, "; ")}
		case unserved(gql):
			// A device-management pod of an earlier release, during a rolling upgrade: it validates
			// the document against a schema without the seam. Not an outage svcclient knows, and
			// never an answer.
			return ResultUnserved, fmt.Errorf("device-management does not serve %s (a pod of an earlier release?): %w: %w", doc.Field, model.ErrSeamUnserved, err)
		}
		return ResultRefused, fmt.Errorf("device-management refused %s: %w", doc.Field, err)
	}
	if errors.Is(err, svcclient.ErrResponseTooLarge) {
		// What was asked for is more than the transport carries: the caller must ask for less
		// (Page halves). Not an outage, and not device-management answering badly.
		return ResultOversize, fmt.Errorf("device-management's %s answer is too large: %w", doc.Field, err)
	}
	if svcclient.IsUnavailable(err) {
		return ResultUnavailable, fmt.Errorf("device-management is unavailable for %s: %w", doc.Field, err)
	}
	return ResultError, fmt.Errorf("%s: %w", doc.Field, err)
}

func hasCode(e *svcclient.GraphQLError, code string) bool {
	for _, c := range e.Codes {
		if c == code {
			return true
		}
	}
	return false
}

// unserved recognises graphql-go's validation refusal of a document naming what the served schema
// lacks: an earlier device-management answers the seam documents with "Unknown type
// \"IntentSeamTargetInput\"" and "Cannot query field ...". It decides only the metric label and
// the message; every GraphQL error is a refusal either way.
func unserved(e *svcclient.GraphQLError) bool {
	for _, m := range e.Messages {
		if strings.HasPrefix(m, "Cannot query field") || strings.HasPrefix(m, "Unknown type") {
			return true
		}
	}
	return false
}
