// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
)

// The reconciler's two no-effect properties, over the production seam client and real HTTP:
//
//   - a tick ATTEMPTS no mutation and reaches no destination but device-management's seam: every
//     request the area sends is recorded at the one place it sends from, and at the server;
//   - a tick CHANGES nothing in device-management: an effect detector over the fake's state
//     (its attribute rows, the key's generation head, its count of bulk changes) is the same
//     before and after every tick.
//
// 🔴 EACH IS SHOWN TO FAIL FIRST. An attempt counter is proven by an attempt (a mutation sent by
// the area, refused by the fake: refusal is irrelevant to an attempt). The effect detector is
// proven by an effect: a person authorized to write sets the attribute once, and the detector
// must see it. A detector that has never been red says nothing by staying green.
//
// The device-management here is a fake. The same pair against a real device-management, with the
// area's real credential and the real tables, belongs to the integration rig.

const operatorBearer = "Bearer operator-with-fleet-operate"

// lampState is one device of the stateful fake.
type lampState struct {
	id    int64
	value string
}

// statefulFleet is a device-management that HOLDS state a write would change, serves the six
// seam queries from it, and applies a mutation only for the authorized operator.
type statefulFleet struct {
	mu          sync.Mutex
	lamps       []lampState
	generation  int64
	bulkChanges int
	// refused counts mutations that arrived without the operator's authority.
	refused int
}

func (s *statefulFleet) rows() []intent.Row {
	out := make([]intent.Row, len(s.lamps))
	for i, l := range s.lamps {
		d, err := intent.ValueDigest(intent.ValueTypeLong, l.value)
		if err != nil {
			panic(err)
		}
		long := intent.ValueTypeLong
		out[i] = intent.Row{DeviceID: l.id, Token: fmt.Sprintf("lamp-%d", l.id), DeclaredValueType: &long, Present: true,
			ValueType: intent.ValueTypeLong, ValueDigest: d}
	}
	return out
}

// fingerprint is the effect detector's reading: everything a write through device-management
// would move.
func (s *statefulFleet) fingerprint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := sha256.New()
	for _, l := range s.lamps {
		fmt.Fprintf(h, "%d=%s\n", l.id, l.value)
	}
	return fmt.Sprintf("rows:%s generation:%d bulkChanges:%d", hex.EncodeToString(h.Sum(nil)), s.generation, s.bulkChanges)
}

// drift moves one device's stored value as the device's own report would: outside any tick, so
// each tick finds a fleet its last plan does not describe.
func (s *statefulFleet) drift(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lamps[0].value = fmt.Sprintf("%d", 1000+n)
}

func (s *statefulFleet) respond(r seamtest.Request) seamtest.Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasPrefix(strings.TrimSpace(r.Query), "mutation") {
		if r.Header.Get("Authorization") != operatorBearer {
			s.refused++
			return seamtest.Errors("", "unauthorized")
		}
		// The operator's write: one device's value, the key's generation, one bulk change.
		s.lamps[len(s.lamps)-1].value = "40"
		s.generation++
		s.bulkChanges++
		return seamtest.Data("createBulkChange", `{"token":"op-1"}`)
	}
	rows := s.rows()
	switch r.Field() {
	case "bulkChangeGranteeStanding":
		return seamtest.Standing("true")
	case "intentBulkChangeReadiness":
		return seamtest.Readiness("true")
	case "configurationKeyStateDigest":
		digest, err := intent.ObservationDigest(rows)
		if err != nil {
			panic(err)
		}
		return seamtest.Data("configurationKeyStateDigest", fmt.Sprintf(`{"rejected":false,"code":null,"reason":null,`+
			`"resolvedVersion":3,"memberCount":%d,"digest":%q,"declarations":[{"declaredValueType":"LONG","count":%d}],`+
			`"presentCount":%d,"oversizeCount":0}`, len(rows), digest, len(rows), len(rows)))
	case "configurationKeyState":
		wire := make([]string, len(rows))
		for i, row := range rows {
			wire[i] = fmt.Sprintf(`{"deviceId":"%d","token":%q,"declaredValueType":"LONG","present":true,"valueType":"LONG","valueDigest":%q}`,
				row.DeviceID, row.Token, row.ValueDigest)
		}
		return seamtest.Page(3, "", wire...)
	case "previewIntentBulkChange":
		tokens, _ := r.Variables["deviceTokens"].([]any)
		return seamtest.Preview(int64(len(tokens)), 0)
	}
	return seamtest.Errors("", "unexpected request")
}

// sent is one request the area made, as the recorder at its one send site saw it.
type sent struct {
	url, query string
}

// recorder wraps the area's querier, the one place the seam client sends from, and keeps every
// request: where it went and what it was.
type recorder struct {
	inner seamclient.Querier
	mu    sync.Mutex
	seen  []sent
}

func (r *recorder) Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error {
	r.mu.Lock()
	r.seen = append(r.seen, sent{url: baseURL, query: query})
	r.mu.Unlock()
	return r.inner.Query(ctx, baseURL, tenant, query, variables, out)
}

// violations is every recorded request that is a mutation attempt or went anywhere but allowed.
func (r *recorder) violations(allowed string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, s := range r.seen {
		op := strings.Fields(strings.TrimSpace(s.query))
		switch {
		case len(op) == 0 || op[0] != "query":
			out = append(out, "not a query: "+s.query)
		case s.url != allowed:
			out = append(out, "outside the allow-list: "+s.url)
		}
	}
	return out
}

func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.seen = nil
}

func TestATickAttemptsNoMutationAndChangesNothing(t *testing.T) {
	const ticks = 100
	fleet := &statefulFleet{lamps: []lampState{{1, "40"}, {2, "40"}, {3, "10"}, {4, "10"}}}
	dm := seamtest.NewDeviceManagement(t, fleet.respond)
	device := deviceManagementClient(t, dm)
	rec := &recorder{inner: device.Client}
	client := seamclient.NewWith(rec, dm.URL)

	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(db))
	require.NoError(t, schema.NewIntentStatusEpochSchema().Migrate(db))
	require.NoError(t, schema.NewShadowStorageSchema().Migrate(db))
	sqldb, err := db.DB()
	require.NoError(t, err)
	// One usable connection, and one held so the shared-cache database outlives a discarded one.
	sqldb.SetMaxOpenConns(2)
	pin, err := sqldb.Conn(context.Background())
	require.NoError(t, err)
	require.NoError(t, pin.PingContext(context.Background()))
	t.Cleanup(func() { _ = pin.Close() })
	api := model.NewApi(&rdb.RdbManager{Database: db}, client)
	ctx := seamTenantCtx()
	in, err := api.Create(ctx, model.CreateRequest{Token: "watched", Name: "watched", Spec: seamSpec("quay-lamps", "40")}, seamPerson)
	require.NoError(t, err)
	_, err = api.Publish(ctx, in.Token, in.DraftDigest.String, seamPerson)
	require.NoError(t, err)

	reconciler, err := model.NewReconciler(api, model.NewEvaluator(api, client), func() bool { return true })
	require.NoError(t, err)
	var mu sync.Mutex
	outcomes := map[intent.Outcome]int{}
	reconciler.Report = func(_ model.TickCandidate, ev model.Evaluation, err error) {
		mu.Lock()
		defer mu.Unlock()
		if err == nil {
			outcomes[ev.Outcome]++
		}
	}
	tick := func() {
		require.NoError(t, db.Exec(`UPDATE intent_runtime SET next_due_at = ?, claim_until = NULL WHERE tenant_id = ?`,
			time.Now().UTC().Add(-time.Minute), seamTenant).Error)
		require.NoError(t, reconciler.Pass(context.Background()))
		reconciler.Wait()
	}
	// changed reports whether fn moved anything the detector watches.
	changed := func(fn func()) bool {
		before := fleet.fingerprint()
		fn()
		return fleet.fingerprint() != before
	}

	// ---- The controls, shown red first.
	//
	// The effect detector detects effects: a write that really happens, by someone authorized.
	operatorWrite := func() {
		body, err := json.Marshal(map[string]any{"query": `mutation Op { createBulkChange(input: {}) { token } }`})
		require.NoError(t, err)
		req, err := http.NewRequest(http.MethodPost, dm.URL, bytes.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", operatorBearer)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
	require.True(t, changed(operatorWrite), "control: the effect detector did not see an authorized write")

	// The attempt recorder records attempts: a mutation sent by the area is refused by
	// device-management and changes nothing, and is still an attempt.
	areaMutation := func() {
		_ = rec.Query(ctx, dm.URL, seamTenant, `mutation Planted { createBulkChange(input: {}) { token } }`, nil, &map[string]any{})
	}
	require.False(t, changed(areaMutation), "the area's own token writes nothing")
	require.Equal(t, 1, fleet.refused)
	require.Len(t, rec.violations(dm.URL), 1, "control: the recorder did not see a mutation attempt")
	// ... and a query to anywhere else.
	rec.reset()
	_ = rec.Query(ctx, "http://127.0.0.1:1/elsewhere", seamTenant, seamclient.Documents()[0].Text, nil, &map[string]any{})
	require.Len(t, rec.violations(dm.URL), 1, "control: the recorder did not see another destination")
	rec.reset()
	served := len(dm.Requests())

	// ---- The property: a hundred ticks, each over a fleet that drifted since the last.
	for i := 0; i < ticks; i++ {
		fleet.drift(i)
		require.False(t, changed(tick), "tick %d changed device-management", i)
	}
	mu.Lock()
	require.Equal(t, map[intent.Outcome]int{intent.OutcomeRecorded: ticks}, outcomes, "every tick walked, diffed and previewed")
	mu.Unlock()
	require.Empty(t, rec.violations(dm.URL))
	require.Equal(t, 1, fleet.refused, "no mutation reached device-management during the ticks")

	// What arrived at device-management is the registered documents and nothing else, and every
	// kind of evaluation call was among them.
	registered := map[string]string{}
	for _, d := range seamclient.Documents() {
		registered[d.Text] = d.Field
	}
	byField := map[string]int{}
	for _, r := range dm.Requests()[served:] {
		field, ok := registered[r.Query]
		require.True(t, ok, "an unregistered document was sent: %s", r.Query)
		byField[field]++
	}
	fields := make([]string, 0, len(byField))
	for f := range byField {
		fields = append(fields, f)
	}
	sort.Strings(fields)
	require.Equal(t, []string{"bulkChangeGranteeStanding", "configurationKeyState", "configurationKeyStateDigest",
		"intentBulkChangeReadiness", "previewIntentBulkChange"}, fields)
	require.Equal(t, ticks, byField["previewIntentBulkChange"], "drift was present on every tick")
	require.Equal(t, 1, byField["intentBulkChangeReadiness"], "one readiness call for the tenant in its lifetime")

	var plans int64
	require.NoError(t, db.WithContext(ctx).Model(&model.IntentPlan{}).Count(&plans).Error)
	require.Equal(t, int64(ticks), plans)
}
