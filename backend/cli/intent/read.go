// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"errors"
	"fmt"
	"strings"

	coreintent "github.com/devicechain-io/dc-microservice/intent"
)

// A page must fit the session's response cap, which truncates a larger body
// before decoding it: one page too large would fail the listing on every run.
// The page size is therefore derived from the largest record the platform can
// hold, not chosen for round trips. JSON string encoding grows a byte to at
// most six (a \u00XX escape), so a spec is at most 6*MaxSpecBytes and a
// description, 1024 characters of at most four bytes each, at most 6*1024;
// recordSlack covers every other field of the record, and envelopeSlack the
// response envelope and pagination.
const (
	responseCap      = 1 << 20 // userclient's cap on one GraphQL response
	recordSlack      = 16 << 10
	envelopeSlack    = 4 << 10
	maxEncodedRecord = 6*coreintent.MaxSpecBytes + 6*1024 + recordSlack
	pageSize         = (responseCap - envelopeSlack) / maxEncodedRecord
)

type Intent struct {
	Token            string  `json:"token"`
	Name             string  `json:"name"`
	Description      *string `json:"description"`
	Owner            string  `json:"owner"`
	Lifecycle        string  `json:"lifecycle"`
	Epoch            int     `json:"epoch"`
	DraftSpec        *string `json:"draftSpec"`
	DraftDigest      *string `json:"draftDigest"`
	PublishedVersion *int    `json:"publishedVersion"`
	ShadowSince      *string `json:"shadowSince"`
	SuspendCode      *string `json:"suspendCode"`
	CreatedAt        string  `json:"createdAt"`
	UpdatedAt        string  `json:"updatedAt"`
	StateChangedBy   *string `json:"stateChangedBy"`
	StateChangedAt   *string `json:"stateChangedAt"`
}

type Version struct {
	Version       int    `json:"version"`
	Spec          string `json:"spec"`
	SpecDigest    string `json:"specDigest"`
	CompilerBuild string `json:"compilerBuild"`
	PublishedBy   string `json:"publishedBy"`
	CreatedAt     string `json:"createdAt"`
}

type pagination struct {
	PageStart    *int `json:"pageStart"`
	PageEnd      *int `json:"pageEnd"`
	TotalRecords *int `json:"totalRecords"`
}

type page[T any] struct {
	Results    []T        `json:"results"`
	Pagination pagination `json:"pagination"`
}

// walk refuses missing or non-progressing metadata rather than presenting a
// truncated listing as complete. Buffer all pages before rendering anything.
func walk[T any](ctx context.Context, a *API, document, token, lifecycle string) ([]T, error) {
	results := []T{}
	for number := 1; ; number++ {
		criteria := map[string]any{"pageNumber": number, "pageSize": pageSize}
		if lifecycle != "" {
			criteria["lifecycle"] = lifecycle
		}
		vars := map[string]any{"criteria": criteria}
		if token != "" {
			vars["token"] = token
		}
		var out struct {
			Intents  *page[T] `json:"intents"`
			Versions *page[T] `json:"intentVersions"`
		}
		if err := a.query(ctx, document, vars, &out); err != nil {
			return nil, err
		}
		p := out.Intents
		if token != "" {
			p = out.Versions
		}
		if p == nil || p.Results == nil || p.Pagination.PageEnd == nil || p.Pagination.PageStart == nil || p.Pagination.TotalRecords == nil {
			return nil, errors.New("intent response is missing results or pagination")
		}
		meta := p.Pagination
		end, start, total := *meta.PageEnd, *meta.PageStart, *meta.TotalRecords
		if total < 0 || end < 0 || end > total || (total == 0 && (len(p.Results) != 0 || end != 0)) || (total > 0 && (len(p.Results) == 0 || start != len(results)+1 || end != len(results)+len(p.Results))) {
			return nil, errors.New("intent pagination made no progress or is inconsistent")
		}
		results = append(results, p.Results...)
		if end >= total {
			return results, nil
		}
	}
}

func (a *API) List(ctx context.Context, lifecycle string) ([]Intent, error) {
	switch lifecycle {
	case "", "DRAFT", "SHADOW", "ACTIVE", "SUSPENDED", "RETIRED":
	default:
		return nil, fmt.Errorf("invalid intent lifecycle %q", lifecycle)
	}
	return walk[Intent](ctx, a, listQuery, "", lifecycle)
}

func (a *API) Get(ctx context.Context, token string) (*Intent, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("intent token is required")
	}
	var out struct {
		Intent *Intent `json:"intent"`
	}
	if err := a.query(ctx, getQuery, map[string]any{"token": token}, &out); err != nil {
		return nil, err
	}
	if out.Intent == nil {
		return nil, errors.New("intent response is missing")
	}
	return out.Intent, nil
}

func (a *API) Versions(ctx context.Context, token string) ([]Version, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("intent token is required")
	}
	return walk[Version](ctx, a, versionsQuery, token, "")
}
