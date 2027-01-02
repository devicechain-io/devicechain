// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package alarmowners reads live membership under the alarm reader's own token.
package alarmowners

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
)

// A complete refusal is auth.ErrForbidden. A target that no longer qualifies
// returns ErrIneligible. Never treat ErrUnknown as an empty directory.
var (
	ErrUnknown    = errors.New("alarm owner directory unavailable")
	ErrIneligible = errors.New("alarm owner unavailable")
)

type Client struct {
	url  string
	http *http.Client
}

const budget = 3 * time.Second

func New(url string) *Client {
	return &Client{url, &http.Client{
		Timeout:       budget,
		Transport:     httptransport.New(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

type Session struct {
	Reference      string
	CanWrite       bool
	CanReadMembers bool
	LocationRead   bool
}

type Member struct {
	Reference    string
	Available    bool
	DisplayName  string
	LocationRead bool
}

type Page struct {
	Members []Member
	HasMore bool
}

func local(ctx context.Context, ref string) bool {
	_, err := MembershipID(ctx, ref)
	return err == nil
}

// MembershipID accepts only canonical references bound to this tenant.
func MembershipID(ctx context.Context, ref string) (int64, error) {
	tenant, ok := core.TenantFromContext(ctx)
	raw, bound := strings.CutPrefix(ref, tenant+":")
	id, err := deviceidentity.ParseID(raw)
	if !ok || !bound || err != nil || raw[0] == '0' {
		return 0, ErrUnknown
	}
	return int64(id), nil
}

// CallerToken checks local eligibility before any assignment or directory read.
func CallerToken(ctx context.Context) (string, error) {
	caller, ok := auth.ClaimsFromContext(ctx)
	token, present := auth.BearerFromContext(ctx)
	tenant, hasTenant := core.TenantFromContext(ctx)
	if !ok || !present || strings.TrimSpace(token) == "" || !auth.IsAlarmOwnerSession(caller) ||
		!hasTenant || caller.Tenant != tenant || core.IsSystemContext(ctx) {
		return "", auth.ErrForbidden
	}
	if err := auth.Authorize(ctx, auth.AlarmRead); err != nil {
		return "", err
	}
	return token, nil
}

// Only an explicit, data-free authorization refusal is definitive. Every other
// upstream failure (including an old schema) leaves membership unknown.
func (c *Client) query(ctx context.Context, doc string, vars, out any) error {
	token, err := CallerToken(ctx)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"query": doc, "variables": vars})
	if err != nil {
		return ErrUnknown
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return ErrUnknown
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(req)
	if err != nil {
		return ErrUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrUnknown
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, svcclient.MaxResponseBytes+1))
	if err != nil || len(raw) > svcclient.MaxResponseBytes {
		return ErrUnknown
	}
	var reply struct {
		Data   json.RawMessage
		Errors []struct{ Extensions struct{ Code string } }
	}
	if json.Unmarshal(raw, &reply) != nil {
		return ErrUnknown
	}
	if len(reply.Errors) == 1 && reply.Errors[0].Extensions.Code == gqlcore.CodeForbidden &&
		(len(reply.Data) == 0 || string(reply.Data) == "null") {
		return auth.ErrForbidden
	}
	if len(reply.Errors) != 0 || json.Unmarshal(reply.Data, out) != nil {
		return ErrUnknown
	}
	return nil
}

const sessionFields = "alarmOwnerSession{reference canWrite canReadMembers locationRead}"

type sessionRow struct {
	Reference                              string
	CanWrite, CanReadMembers, LocationRead *bool
}

func (c *Client) Session(ctx context.Context) (Session, error) {
	var data struct{ AlarmOwnerSession sessionRow }
	if err := c.query(ctx, "{"+sessionFields+"}", map[string]any{}, &data); err != nil {
		return Session{}, err
	}
	return data.AlarmOwnerSession.session(ctx)
}

func (s sessionRow) session(ctx context.Context) (Session, error) {
	if !local(ctx, s.Reference) || s.CanWrite == nil || s.CanReadMembers == nil || s.LocationRead == nil {
		return Session{}, ErrUnknown
	}
	return Session{s.Reference, *s.CanWrite, *s.CanReadMembers, *s.LocationRead}, nil
}

const fields = `{reference available displayName locationRead}`

type row struct {
	Reference    string
	Available    *bool
	DisplayName  json.RawMessage
	LocationRead *bool
}

func (r row) member(ctx context.Context) (Member, error) {
	var name *string
	if !local(ctx, r.Reference) || r.Available == nil || r.LocationRead == nil ||
		json.Unmarshal(r.DisplayName, &name) != nil || *r.Available != (name != nil) || !*r.Available && *r.LocationRead {
		return Member{}, ErrUnknown
	}
	m := Member{Reference: r.Reference, Available: *r.Available, LocationRead: *r.LocationRead}
	if name != nil {
		m.DisplayName = *name
	}
	return m, nil
}

func (c *Client) Target(ctx context.Context, ref string) (Member, error) {
	if !local(ctx, ref) {
		return Member{}, ErrUnknown
	}
	const doc = `query($reference:String!){alarmOwnerTarget(reference:$reference)` + fields + `}`
	var data struct{ AlarmOwnerTarget row }
	if err := c.query(ctx, doc, map[string]string{"reference": ref}, &data); err != nil {
		return Member{}, err
	}
	m, err := data.AlarmOwnerTarget.member(ctx)
	if err != nil || m.Reference != ref {
		return Member{}, ErrUnknown
	}
	if !m.Available {
		return Member{}, ErrIneligible
	}
	return m, nil
}

func (c *Client) Candidates(ctx context.Context, number, size int32) (Page, error) {
	const doc = `query($pageNumber:Int!,$pageSize:Int!){
		alarmOwnerCandidates(pageNumber:$pageNumber,pageSize:$pageSize){hasMore members` + fields + `}}`
	var data struct {
		AlarmOwnerCandidates struct {
			HasMore *bool
			Members []row
		}
	}
	if number < 1 || size < 1 || size > rdb.MaxPageSize {
		return Page{}, ErrUnknown
	}
	if err := c.query(ctx, doc, map[string]int32{"pageNumber": number, "pageSize": size}, &data); err != nil {
		return Page{}, err
	}
	p := data.AlarmOwnerCandidates
	if p.HasMore == nil || p.Members == nil || len(p.Members) > int(size) {
		return Page{}, ErrUnknown
	}
	page := Page{HasMore: *p.HasMore, Members: make([]Member, len(p.Members))}
	seen := make(map[string]bool)
	for i, r := range p.Members {
		m, err := r.member(ctx)
		if err != nil || !m.Available || seen[m.Reference] {
			return Page{}, ErrUnknown
		}
		seen[m.Reference] = true
		page.Members[i] = m
	}
	return page, nil
}

// Members preserves input order, including repeated and unavailable references.
// All batches share one deadline. No labels escape if any batch fails.
func (c *Client) Members(ctx context.Context, refs []string) ([]Member, error) {
	return c.members(ctx, refs, nil)
}

// Directory asks for caller and labels in one operation on the first batch.
// A token without member:read can still learn its own reference.
func (c *Client) Directory(ctx context.Context, refs []string) (Session, []Member, error) {
	if len(refs) == 0 || auth.Authorize(ctx, auth.MemberRead) != nil {
		s, err := c.Session(ctx)
		return s, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var s Session
	rows, err := c.members(ctx, refs, &s)
	if errors.Is(err, auth.ErrForbidden) {
		// Live member:read may have been revoked. Recheck alarm access alone.
		s, err = c.Session(ctx)
		s.CanReadMembers = false
		return s, nil, err
	}
	if err != nil {
		return Session{}, nil, err
	}
	return s, rows, nil
}

func (c *Client) members(ctx context.Context, refs []string, session *Session) ([]Member, error) {
	// Directory receives the owners of an already bounded bulk result.
	if session == nil && len(refs) > rdb.MaxLookupKeys {
		return nil, limit.Exceeded("references", len(refs), rdb.MaxLookupKeys)
	}
	for _, ref := range refs {
		if !local(ctx, ref) {
			return nil, ErrUnknown
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	const lookup = "alarmOwnerMembers(references:$references)" + fields
	const batchQuery = "query($references:[String!]!){" + lookup + "}"
	out := make([]Member, 0, len(refs))
	for batch := range slices.Chunk(refs, rdb.DefaultPageSize) {
		var data struct {
			AlarmOwnerSession sessionRow
			AlarmOwnerMembers []row
		}
		doc := batchQuery
		if session != nil {
			doc = "query($references:[String!]!){" + sessionFields + lookup + "}"
		}
		if err := c.query(ctx, doc, map[string][]string{"references": batch}, &data); err != nil {
			return nil, err
		}
		if session != nil {
			s, err := data.AlarmOwnerSession.session(ctx)
			if err != nil {
				return nil, err
			}
			*session = s
			session = nil
		}
		if len(data.AlarmOwnerMembers) != len(batch) {
			return nil, ErrUnknown
		}
		for i, r := range data.AlarmOwnerMembers {
			m, err := r.member(ctx)
			if err != nil || m.Reference != batch[i] {
				return nil, ErrUnknown
			}
			out = append(out, m)
		}
	}
	return out, nil
}
