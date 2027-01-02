// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package importer

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/httptransport"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/sim"
)

const identity = `query { tenant { token } me { email scope { token } } }`
const types = `query($tokens:[String!]!) { deviceTypesByToken(tokens:$tokens) { token id createdAt updatedAt } }`
const preview = `mutation($rows:[DeviceImportRow!]!) {
	importDevices(rows:$rows, mode:NONE, dryRun:true) { dryRun rows { row token outcome } }
}`

// Keep type lookups and device previews within the same reviewed batch size.
const checkBatch = 250

var refusedCheck = errors.New("destination check refused")

type Destination struct {
	Server, Tenant, Email string
	transport             *http.Transport
}

func (d Destination) Check(ctx context.Context, dir string, input io.Reader, password string, otp userclient.OTPFunc) (Report, error) {
	u, err := url.Parse("https://" + d.Server)
	if err != nil || u.Hostname() == "" || u.Host != d.Server || u.User != nil ||
		core.ValidateToken(d.Tenant) != nil || d.Email == "" || password == "" {
		return Report{}, refusedCheck
	}
	m, err := readManifest(input)
	if err != nil {
		return Report{}, err
	}
	items, err := Read(dir)
	if err != nil {
		return Report{}, err
	}
	slices.SortFunc(items, func(a, b Item) int { return strings.Compare(a.String(), b.String()) })
	report, err := m.inventory(items)
	if err != nil {
		return Report{}, err
	}
	for i := range report.Findings {
		report.Findings[i].Name = ""
		report.Findings[i].Fields = nil
	}
	if report.Blocked {
		return report, nil
	}
	if d.transport == nil {
		d.transport = httptransport.New()
	}
	defer d.transport.CloseIdleConnections()
	client := &http.Client{Transport: d.transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	ep := sim.ResolveEndpoints(d.Server, "", "", true)
	session := apiclient.NewTenantSession(client, ep.UserGraphQL, d.Email, password, d.Tenant).WithOTP(otp)
	var who struct {
		Tenant struct{ Token string }
		Me     struct {
			Email string
			Scope []object
		}
	}
	access, err := session.AccessToken(ctx)
	if err != nil || session.Query(ctx, ep.UserGraphQL, identity, nil, &who) != nil || who.Tenant.Token != d.Tenant ||
		!strings.EqualFold(who.Me.Email, d.Email) || who.Me.Scope == nil || len(who.Me.Scope) != 0 {
		return Report{}, refusedCheck
	}
	// Inspect the session issued over verified TLS for review only. The destination
	// authenticates the bearer and enforces permissions on each operation.
	parts := strings.Split(access, ".")
	if len(parts) != 3 {
		return Report{}, refusedCheck
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims auth.Claims
	if err != nil || json.Unmarshal(payload, &claims) != nil || claims.TokenType != auth.TokenTypeAccess ||
		claims.Tenant != who.Tenant.Token || claims.Email != who.Me.Email || claims.Subject == "" ||
		auth.Authorize(auth.WithClaims(ctx, &claims), auth.DeviceRead) != nil ||
		auth.Authorize(auth.WithClaims(ctx, &claims), auth.DeviceWrite) != nil {
		return Report{}, refusedCheck
	}

	// Tenant tokens can be reused. A destination that withholds the creation
	// time from tenant sessions can still preview rows, but cannot be approved.
	var binding struct {
		TenantGovernance struct{ Incarnation string }
	}
	err = session.Query(ctx, ep.UserGraphQL, "query { tenantGovernance { incarnation } }", nil, &binding)
	incarnation := binding.TenantGovernance.Incarnation
	if err != nil || strings.TrimSpace(incarnation) == "" {
		report.add(Finding{Kind: "TENANT"}, "tenant ID only", 1)
	}

	// Bind the exact checkout, plan, grants and destination incarnations in one digest.
	h := sha256.New()
	enc := json.NewEncoder(h)
	slices.Sort(claims.Authorities)
	if enc.Encode([]any{"check-v2", m, ep.UserGraphQL, ep.DeviceMgmtGraphQL, who.Tenant.Token, incarnation,
		who.Me.Email, claims.Subject, claims.Authorities, claims.ActingAsSuperuser}) != nil {
		return Report{}, refusedCheck
	}
	want := map[string]bool{}
	for _, item := range items {
		h.Write(item.snapshot[:])
		if item.Kind == "DEVICE_PROFILE" {
			target := m.Mapping[item.ID]
			if want[target] {
				return Report{}, errors.New("multiple profiles map to the same device type")
			}
			want[target] = true
		}
	}
	existing := map[string]object{}
	for tokens := range slices.Chunk(slices.Sorted(maps.Keys(want)), checkBatch) {
		var data struct{ DeviceTypesByToken []object }
		if session.Query(ctx, ep.DeviceMgmtGraphQL, types, object{"tokens": tokens}, &data) != nil || data.DeviceTypesByToken == nil {
			return Report{}, refusedCheck
		}
		for _, typ := range data.DeviceTypesByToken {
			token, _ := typ["token"].(string)
			id, _ := typ["id"].(string)
			if !slices.Contains(tokens, token) || id == "" || existing[token] != nil {
				return Report{}, refusedCheck
			}
			existing[token] = typ
		}
	}
	if enc.Encode(existing) != nil || m.checkRows(ctx, session, ep.DeviceMgmtGraphQL, items, existing, &report) != nil {
		return Report{}, refusedCheck
	}
	if last, err := session.AccessToken(ctx); err != nil || last != access {
		return Report{}, refusedCheck
	}
	report.sortFindings()
	if !report.Blocked {
		if enc.Encode(report) != nil {
			return Report{}, refusedCheck
		}
		report.Approval = fmt.Sprintf("%x", h.Sum(nil))
	}
	return report, nil
}

func (m manifest) checkRows(ctx context.Context, session *userclient.TenantSession, endpoint string, items []Item, existing map[string]object, report *Report) error {
	var rows []object
	reasons := map[string]string{}
	for _, item := range items {
		entity := obj(item.Doc["entity"])
		id := m.token(item)
		switch item.Kind {
		case "DEVICE_PROFILE":
			if existing[m.Mapping[item.ID]] == nil {
				reasons[id] = "pending type"
			}
		case "DEVICE":
			profile, _ := obj(entity["deviceProfileId"])["id"].(string)
			target := m.Mapping[profile]
			name, _ := entity["name"].(string)
			switch {
			case core.ValidateToken(id) != nil || strings.TrimSpace(name) == "":
				reasons[id] = "invalid row"
			case existing[target] == nil:
				reasons[id] = "pending row"
			default:
				rows = append(rows, object{"token": id, "deviceTypeToken": target, "name": name})
			}
		}
	}
	for batch := range slices.Chunk(rows, checkBatch) {
		var result struct {
			ImportDevices struct {
				DryRun bool
				Rows   []struct {
					Row            int
					Token, Outcome string
				}
			}
		}
		err := session.Query(ctx, endpoint, preview, object{"rows": batch}, &result)
		got := result.ImportDevices
		if err != nil || !got.DryRun || len(got.Rows) != len(batch) {
			return refusedCheck
		}
		for i, row := range got.Rows {
			if row.Row != i+1 || row.Token != batch[i]["token"] {
				return refusedCheck
			}
			switch row.Outcome {
			case "CREATED":
				reasons[row.Token] = "dry run"
			case "EXISTS", "CONFLICT": // No creation receipt proves ownership yet.
				reasons[row.Token] = "collision"
			case "INVALID":
				reasons[row.Token] = "invalid row"
			case "REFUSED":
				reasons[row.Token] = "refused row"
			default:
				return refusedCheck
			}
		}
	}
	for i, f := range report.Findings {
		if reason := reasons[f.ID]; f.Reason == "registry" && reason != "" {
			report.Totals[f.Reason]--
			report.classify(&report.Findings[i], reason)
		}
	}
	return nil
}
