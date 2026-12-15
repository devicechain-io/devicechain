// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/userclient"
)

// The F6-L fixture: what hack/bulk-change-f6l.sh needs before it can measure, made
// through the served API and nothing else. A fresh tenant at a tier of its own whose
// five fleet ceilings sit at the platform maxima, a profile declaring one STRING key,
// --count devices of a type on that profile, and a published dynamic group whose
// selector matches exactly those devices. It writes the apiprobe receipt and an env
// fragment naming F6L_RECEIPT, F6L_GROUP and F6L_KEY.
//
// A fixture is single-use: the tier, the tenant and every token are new, and a
// conflict on any of them fails the run instead of adopting what is there. Name a new
// --tenant for every round.
const (
	f6lFacetValue = "on"
	f6lWorkers    = 4

	f6lCreateTierDoc  = `mutation($req:AdminTenantTierCreateRequest!){createTenantTier(request:$req){token}}`
	f6lSetFacetDoc    = `mutation($req:FacetKeySetRequest){setFacetKey(request:$req){key}}`
	f6lImportFacetDoc = `mutation($rows:[FacetValueImportRow!]!){rows:importFacetValues(rows:$rows,dryRun:false){row token outcome code}}`
	f6lCreateGroupDoc = `mutation($req:EntityGroupCreateRequest!){createEntityGroup(request:$req){token memberType membershipMode selector}}`
	f6lPublishDoc     = `mutation($token:String!){publishEntityGroup(token:$token,label:"f6l"){version}}`
	f6lCountDoc       = `query($tokens:[String!]!){groups:entityGroupsByToken(tokens:$tokens){token activeVersion members(pagination:{pageNumber:1,pageSize:1}){pagination{totalRecords}}}}`
)

// f6lFixture names everything one fixture creates, all derived from the tenant token.
type f6lFixture struct {
	Tenant     string
	Tier       string
	Profile    string
	DeviceType string
	Key        string
	Facet      string
	Group      string
	Count      int
}

func newF6LFixture(tenant string, count int) f6lFixture {
	return f6lFixture{
		Tenant: tenant, Tier: tenant + "-tier", Profile: tenant + "-profile", DeviceType: tenant + "-type",
		Key: tenant + "-mode", Facet: tenant + "-cohort", Group: tenant + "-group", Count: count,
	}
}

func (f f6lFixture) device(n int) string { return fmt.Sprintf("%s-%06d", f.Tenant, n) }

// f6lTierConfig is the tier's settings: every fleet ceiling at the platform maximum,
// read from the same table the tier writer and the enforcing reader share.
func f6lTierConfig() (string, error) {
	body, err := json.Marshal(governance.FleetCeilingMaxima())
	return string(body), err
}

func runF6LFixture(ctx context.Context, argv []string, stdout io.Writer) error {
	fs := flagSetFor("bulkchange f6l-fixture")
	var c connection
	c.bind(fs)
	var instance, receipt, env string
	var count int
	fs.StringVar(&instance, "instance", "", "instance id, recorded on the receipt (required)")
	fs.StringVar(&receipt, "receipt", "", "where to write the tenant receipt (required, must not exist)")
	fs.StringVar(&env, "env", "", "where to write the F6L_RECEIPT/F6L_GROUP/F6L_KEY fragment (required, must not exist)")
	fs.IntVar(&count, "count", f6lTargets, "devices in the group")
	if err := fs.Parse(argv); err != nil {
		return failWith(exitSetup, "%w", err)
	}
	if instance == "" || receipt == "" || env == "" || count < 1 || count > f6lTargets || !validToken(c.tenant) || c.tenant == "apiprobe" {
		return failWith(exitSetup, "--instance, --receipt, --env, a fresh token-shaped --tenant and 1 <= --count <= %d are required", f6lTargets)
	}
	for _, p := range []string{receipt, env} {
		if _, err := os.Stat(p); err == nil {
			return failWith(exitSetup, "%s already exists: a fixture is single-use", p)
		}
	}
	f := newF6LFixture(c.tenant, count)
	adminPass, err := c.adminPassword()
	if err != nil {
		return failWith(exitSetup, "%w", err)
	}
	admin := userclient.NewAdminSession(c.httpClient(), c.userURL(), c.adminEmail, adminPass)
	if super, err := admin.Superuser(ctx); err != nil || !super {
		return failWith(exitSetup, "%s must sign in as a superuser at %s: %v", c.adminEmail, c.userURL(), err)
	}
	config, err := f6lTierConfig()
	if err != nil {
		return err
	}
	if err := admin.Query(ctx, c.adminURL(), f6lCreateTierDoc, map[string]any{"req": map[string]any{
		"token": f.Tier, "name": "F6-L fixture " + f.Tenant, "config": config}}, nil); err != nil {
		return failWith(exitRefused, "create tier %q: %w", f.Tier, err)
	}
	c.tier = f.Tier
	session, cred, err := c.provision(ctx)
	if err != nil {
		return err
	}
	start := time.Now()
	recorded, err := f6lPopulate(ctx, session, c.areaURL("device-management"), f, stdout)
	if err != nil {
		return err
	}
	rec := Receipt{Instance: instance, Tenant: f.Tenant, Identity: cred, Written: time.Now().UTC(), Entities: recorded}
	body, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(receipt, body, 0o600); err != nil {
		return failWith(exitSetup, "write %s: %w", receipt, err)
	}
	if err := os.WriteFile(env, []byte(f6lEnv(receipt, f)), 0o600); err != nil {
		return failWith(exitSetup, "write %s: %w", env, err)
	}
	fmt.Fprintf(stdout, "bulkchange f6l-fixture: tenant %s, %d devices in %s (key %s) in %s\n",
		f.Tenant, f.Count, f.Group, f.Key, time.Since(start).Round(time.Second))
	return nil
}

// f6lEnv is the fragment the harness's runner env sources. It names paths and tokens,
// never a credential: the receipt holding the identity stays a 0600 file of its own.
func f6lEnv(receipt string, f f6lFixture) string {
	return fmt.Sprintf("F6L_RECEIPT=%s\nF6L_GROUP=%s\nF6L_KEY=%s\n", receipt, f.Group, f.Key)
}

// f6lPopulate creates the profile, type, devices, facet values and group through the
// tenant's own session, and refuses to return until the published group resolves to
// exactly f.Count members.
func f6lPopulate(ctx context.Context, q querier, url string, f f6lFixture, stdout io.Writer) ([]Recorded, error) {
	var recorded []Recorded
	do := func(what, doc string, vars map[string]any, record string) error {
		var out map[string]json.RawMessage
		if err := q.Query(ctx, url, doc, vars, &out); err != nil {
			return failWith(exitRefused, "%s: %w", what, err)
		}
		for _, v := range out {
			if record != "" {
				recorded = append(recorded, Recorded{Name: record, Area: "device-management", Token: tokenOf(vars), Object: v})
			}
		}
		return nil
	}
	steps := []struct {
		what, doc, record string
		vars              map[string]any
	}{
		{"create the fixture profile", bcCreateProfileDoc, "f6l-profile", map[string]any{"req": map[string]any{
			"token": f.Profile, "name": "F6-L fixture profile", "description": "Written by apiprobe bulkchange f6l-fixture."}}},
		{"declare the fixture key", bcDeclareDoc, "", map[string]any{"token": f.Profile, "keys": []any{
			map[string]any{"key": f.Key, "valueType": bcValueType, "description": "The key the F6-L change sets."}}}},
		{"publish the fixture profile", bcPublishDoc, "", map[string]any{"token": f.Profile, "label": "f6l"}},
		{"create the fixture type", bcCreateTypeDoc, "f6l-type", map[string]any{"req": map[string]any{
			"token": f.DeviceType, "name": "F6-L fixture type", "profileToken": f.Profile}}},
		{"declare the cohort facet", f6lSetFacetDoc, "", map[string]any{"req": map[string]any{
			"memberType": "device", "key": f.Facet, "valueType": "STRING", "label": "F6-L cohort"}}},
	}
	for _, st := range steps {
		if err := do(st.what, st.doc, st.vars, st.record); err != nil {
			return nil, err
		}
	}
	if err := f6lBatches(ctx, f.Count, func(first, n int) error { return f6lCreateBatch(ctx, q, url, f, first, n) }); err != nil {
		return nil, err
	}
	fmt.Fprintf(stdout, "  %d devices created\n", f.Count)
	if err := f6lBatches(ctx, f.Count, func(first, n int) error {
		return f6lRetry(ctx, func() error { return f6lFacetBatch(ctx, q, url, f, first, n) })
	}); err != nil {
		return nil, err
	}
	fmt.Fprintf(stdout, "  %d cohort facets set\n", f.Count)
	selector := `attr["` + f.Facet + `"] == "` + f6lFacetValue + `"`
	if err := do("create the fixture group", f6lCreateGroupDoc, map[string]any{"req": map[string]any{
		"token": f.Group, "memberType": "device", "membershipMode": "dynamic", "selector": selector,
		"name": "F6-L fixture group"}}, "f6l-group"); err != nil {
		return nil, err
	}
	if err := do("publish the fixture group", f6lPublishDoc, map[string]any{"token": f.Group}, ""); err != nil {
		return nil, err
	}
	var got struct {
		Groups []struct {
			Token         string
			ActiveVersion *int
			Members       struct{ Pagination struct{ TotalRecords int } }
		}
	}
	if err := q.Query(ctx, url, f6lCountDoc, map[string]any{"tokens": []string{f.Group}}, &got); err != nil {
		return nil, failWith(exitRefused, "count the fixture group: %w", err)
	}
	if len(got.Groups) != 1 || got.Groups[0].Token != f.Group || got.Groups[0].ActiveVersion == nil ||
		got.Groups[0].Members.Pagination.TotalRecords != f.Count {
		return nil, failWith(exitMismatch, "group %s does not resolve to %d published members: %+v", f.Group, f.Count, got.Groups)
	}
	return recorded, nil
}

func tokenOf(vars map[string]any) string {
	if req, ok := vars["req"].(map[string]any); ok {
		s, _ := req["token"].(string)
		return s
	}
	s, _ := vars["token"].(string)
	return s
}

// f6lBatches runs fn over [1, count] in bcMaxPerBatch slices on f6lWorkers workers.
// The first error stops new batches and is returned.
func f6lBatches(ctx context.Context, count int, fn func(first, n int) error) error {
	var next atomic.Int64
	next.Store(1)
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	var failed atomic.Bool
	for range f6lWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !failed.Load() && ctx.Err() == nil {
				start := int(next.Add(bcMaxPerBatch)) - bcMaxPerBatch
				if start > count {
					return
				}
				if err := fn(start, min(bcMaxPerBatch, count-start+1)); err != nil {
					once.Do(func() { first = err })
					failed.Store(true)
					return
				}
			}
		}()
	}
	wg.Wait()
	if first == nil {
		first = ctx.Err()
	}
	return first
}

// f6lFacetAttempts bounds the retries of one facet batch. Setting a facet value is
// idempotent (a repeat reports EXISTS, which the batch accepts), so a batch whose
// response was lost to a timeout on a loaded instance is simply sent again. Device
// creation is not retried: a repeat would collide with the devices it made.
const f6lFacetAttempts = 3

func f6lRetry(ctx context.Context, fn func() error) error {
	var err error
	for range f6lFacetAttempts {
		if err = fn(); err == nil || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func f6lCreateBatch(ctx context.Context, q querier, url string, f f6lFixture, first, n int) error {
	var got struct {
		CreateDevices []struct{ Token string } `json:"createDevices"`
	}
	err := q.Query(ctx, url, bcCreateDevicesDoc, map[string]any{"req": map[string]any{
		"deviceTypeToken": f.DeviceType, "count": n, "startIndex": first,
		"tokenTemplate": f.Tenant + "-{n:06d}", "nameTemplate": "F6-L fixture device {n}"}}, &got)
	if err != nil {
		return failWith(exitRefused, "create devices %d..%d: %w", first, first+n-1, err)
	}
	if len(got.CreateDevices) != n {
		return failWith(exitShape, "create devices %d..%d returned %d devices", first, first+n-1, len(got.CreateDevices))
	}
	for i, d := range got.CreateDevices {
		if want := f.device(first + i); d.Token != want {
			return failWith(exitShape, "device %d came back as %q, want %q", first+i, d.Token, want)
		}
	}
	return nil
}

func f6lFacetBatch(ctx context.Context, q querier, url string, f f6lFixture, first, n int) error {
	rows := make([]map[string]any, n)
	for i := range rows {
		rows[i] = map[string]any{"memberType": "device", "token": f.device(first + i), "key": f.Facet, "value": f6lFacetValue}
	}
	var got struct {
		Rows []struct {
			Row     int
			Token   string
			Outcome string
			Code    *string
		}
	}
	if err := q.Query(ctx, url, f6lImportFacetDoc, map[string]any{"rows": rows}, &got); err != nil {
		return failWith(exitRefused, "set cohort facets %d..%d: %w", first, first+n-1, err)
	}
	if len(got.Rows) != n {
		return failWith(exitShape, "set cohort facets %d..%d returned %d rows", first, first+n-1, len(got.Rows))
	}
	for i, r := range got.Rows {
		// A real import reports SET for a write and EXISTS for an unchanged value.
		// Anything else, or a row out of place, leaves the cohort short.
		if r.Row != i+1 || r.Token != f.device(first+i) || (r.Outcome != "SET" && r.Outcome != "EXISTS") {
			return failWith(exitRefused, "cohort facet for %s: %s %s", f.device(first+i), r.Outcome, strings.TrimSpace(strOr(r.Code)))
		}
	}
	return nil
}
