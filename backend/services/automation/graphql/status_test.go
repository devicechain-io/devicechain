// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

// Intent.status as a caller reads it: the served schema executed over a real store (SQLite here;
// the model's status suite runs the same read against PostgreSQL as the runtime role). Rows are
// written by the production writers (AcquireIntent, CompleteEvaluation) unless a test says it
// plants one, and a planted row's premise is asserted before the answer is.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	gogql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// statusCanary is planted in every free text a status could wrongly carry.
const statusCanary = "CANARY-free-text"

// fullStatus selects every field of IntentStatus and IntentPlan. TestTheFullStatusSelectionIsTheWholeType
// holds it equal to the SDL, so a field added later cannot escape the tests that use it.
const fullStatus = `status { shadow state code health evaluatedAt observedAt ownerQualifies ownerCheckedAt
	effectiveIntervalSeconds bulkChangeReady plan { version epoch shadow evaluatedAt targetRejectedCode ceilingExceeded
	memberCount inSyncCount driftedCount keyUndeclaredCount declaredTypeMismatchCount plannedLines
	joinedCount leftCount backlogReconciles bulkChangeReady } }`

// openSeam accepts every target with three members declaring LONG, and finds no overlap.
type openSeam struct{}

func (openSeam) Digest(_ context.Context, t model.Target, _ string) (model.DigestAnswer, error) {
	long, digest := intent.ValueTypeLong, "sha256:"+strings.Repeat("0", 64)
	return model.DigestAnswer{ResolvedVersion: t.Version, MemberCount: 3, Digest: &digest,
		Declarations: []model.Declaration{{DeclaredValueType: &long, Count: 3}}}, nil
}

func (openSeam) Intersect(context.Context, model.Target, model.Target) (model.IntersectAnswer, error) {
	no := false
	return model.IntersectAnswer{Intersects: &no}, nil
}

// store is one database, the resource over it, and the served schema over that.
type store struct {
	t   *testing.T
	db  *gorm.DB
	api *model.Api
	r   *SchemaResolver
	// runtimeReads counts the SELECTs on intent_runtime.
	runtimeReads atomic.Int64
}

func newStore(t *testing.T) *store {
	t.Helper()
	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(db))
	require.NoError(t, schema.NewIntentStatusEpochSchema().Migrate(db))
	require.NoError(t, schema.NewShadowStorageSchema().Migrate(db))
	s := &store{t: t, db: db, api: model.NewApi(&rdb.RdbManager{Database: db}, openSeam{})}
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:count_runtime_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == (model.IntentRuntime{}).TableName() {
			s.runtimeReads.Add(1)
		}
	}))
	s.r = &SchemaResolver{Lifecycle: activeLifecycle(), BoundaryHeld: held, IntentStore: s.api}
	return s
}

func statusSpecDoc(group, value string) string {
	return fmt.Sprintf(`{"target":{"groupToken":%q,"groupVersion":3},"point":{"configKey":"dim"},`+
		`"value":{"valueType":"LONG","value":%q},"class":%q,"ceiling":{"maxDevices":2000},`+
		`"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`,
		group, value, string(intent.ClassSchedule))
}

// query executes doc as a person of tenant holding every intent authority and returns the data
// and the errors.
func (s *store) query(tenant, doc string) (map[string]any, []string) {
	s.t.Helper()
	resp := gqlcore.MustParseSchema(SchemaContent, s.r).Exec(person(tenant, everything...), doc, "", nil)
	var data map[string]any
	if len(resp.Data) > 0 {
		require.NoError(s.t, json.Unmarshal(resp.Data, &data))
	}
	errs := make([]string, len(resp.Errors))
	for i, e := range resp.Errors {
		errs[i] = e.Message
	}
	return data, errs
}

// must is query for a document that must answer with no error.
func (s *store) must(tenant, doc string) map[string]any {
	s.t.Helper()
	data, errs := s.query(tenant, doc)
	require.Empty(s.t, errs)
	return data
}

// published creates and publishes an intent of tenant on its own group, and returns it.
func (s *store) published(tenant, token string) *model.Intent {
	s.t.Helper()
	ctx := person(tenant, everything...)
	in, err := s.api.Create(ctx, model.CreateRequest{Token: token, Name: token, Spec: statusSpecDoc("g-"+token, "40")}, "jane")
	require.NoError(s.t, err)
	in, err = s.api.Publish(ctx, token, in.DraftDigest.String, "jane")
	require.NoError(s.t, err)
	return in
}

// rows reads the store as tenant, for a test's own assertions.
func (s *store) rows(tenant string) *gorm.DB { return s.db.WithContext(person(tenant, everything...)) }

func yes() *sql.NullBool { return &sql.NullBool{Bool: true, Valid: true} }

// converging is a completed evaluation that read five devices: three hold the value, two do not.
func converging() model.Completion {
	digest := "sha256:" + strings.Repeat("1", 64)
	return model.Completion{
		Outcome: intent.OutcomeRecorded, MinIntervalSeconds: 60, Wall: time.Second, InputsDigest: digest,
		Status: string(intent.StateConverging), OwnerQualifies: yes(), Readiness: yes(),
		Plan: &model.IntentPlan{
			ObservationDigest: digest, TargetCount: 5, DriftCount: 2, PlannedLines: 2,
			Counts:            `{"KEY_UNDECLARED":0,"DECLARED_TYPE_MISMATCH":0,"IN_SYNC":3,"DRIFTED":2}`,
			BacklogReconciles: sql.NullInt32{Int32: 1, Valid: true},
			JoinedCount:       sql.NullInt32{Int32: 4, Valid: true}, LeftCount: sql.NullInt32{Int32: 0, Valid: true},
			BulkChangeReady: sql.NullBool{Bool: true, Valid: true},
			// A plan's sample is device tokens: evidence for the plan list, never part of a status.
			Sample: sql.NullString{String: `["` + statusCanary + `"]`, Valid: true},
		},
	}
}

// evaluated records done as the intent's next evaluation, through the production writers.
func (s *store) evaluated(tenant string, in *model.Intent, done model.Completion) {
	s.t.Helper()
	ctx := person(tenant, everything...)
	require.NoError(s.t, s.db.Exec(`UPDATE intent_runtime SET next_due_at = ?, claim_until = NULL WHERE intent_id = ?`,
		time.Now().UTC().Add(-time.Minute), in.ID).Error)
	claim, out, err := s.api.AcquireIntent(ctx, tenant, int64(in.ID), "pass-1")
	require.NoError(s.t, err)
	require.Equal(s.t, model.AcquireClaimed, out)
	res, err := s.api.CompleteEvaluation(ctx, claim, done)
	require.NoError(s.t, err)
	require.False(s.t, res.Parked || res.EpochMoved)
}

func intentOf(data map[string]any, field string) map[string]any {
	return data[field].(map[string]any)
}

func typeFields(t *testing.T, name string) []string {
	t.Helper()
	sch, err := gogql.ParseSchema(SchemaContent, nil)
	require.NoError(t, err)
	obj, ok := sch.ASTSchema().Types[name].(*ast.ObjectTypeDefinition)
	require.True(t, ok, "the schema serves type %s", name)
	var names []string
	for _, f := range obj.Fields {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	return names
}

// 🔴 THE STATUS TYPES ARE A CLOSED LIST OF CODES, COUNTS, FLAGS AND TIMES. A field added to either
// fails here until it is added to this list and to fullStatus, which is the moment to ask whether
// it could carry text that came from another service or from a person.
func TestTheFullStatusSelectionIsTheWholeType(t *testing.T) {
	status := []string{"bulkChangeReady", "code", "effectiveIntervalSeconds", "evaluatedAt", "health", "observedAt",
		"ownerCheckedAt", "ownerQualifies", "plan", "shadow", "state"}
	plan := []string{"backlogReconciles", "bulkChangeReady", "ceilingExceeded", "declaredTypeMismatchCount", "driftedCount",
		"epoch", "evaluatedAt", "inSyncCount", "joinedCount", "keyUndeclaredCount", "leftCount", "memberCount", "plannedLines",
		"shadow", "targetRejectedCode", "version"}
	require.Equal(t, status, typeFields(t, "IntentStatus"))
	require.Equal(t, plan, typeFields(t, "IntentPlan"))
	for _, f := range append(status, plan...) {
		require.Contains(t, fullStatus, f, "fullStatus selects %s", f)
		for _, word := range []string{"reason", "message", "note", "sample", "detail", "text"} {
			require.NotContains(t, strings.ToLower(f), word, "a status field named like free text")
		}
	}
}

// A published intent nobody has evaluated has NO status: the field is present and null, on every
// operation that returns an intent, and it is never a default state.
func TestStatusIsNullUntilAnEvaluationRecordsAPlan(t *testing.T) {
	s := newStore(t)
	s.published("acme", "quiet")
	_, err := s.api.Create(person("acme", everything...), model.CreateRequest{Token: "draft", Name: "d", Spec: statusSpecDoc("g-draft", "40")}, "jane")
	require.NoError(t, err)

	for _, token := range []string{"quiet", "draft"} {
		in := intentOf(s.must("acme", `{ intent(token: "`+token+`") { token `+fullStatus+` } }`), "intent")
		status, selected := in["status"]
		require.True(t, selected, "the field is answered")
		require.Nil(t, status, "%s has no status", token)
	}
	list := intentOf(s.must("acme", `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token `+fullStatus+` } } }`), "intents")
	require.Len(t, list["results"], 2)
	for _, in := range list["results"].([]any) {
		require.Nil(t, in.(map[string]any)["status"])
	}

	// Claimed and not yet completed: a runtime row exists and holds no status.
	in := s.published("acme", "running")
	_, out, err := s.api.AcquireIntent(person("acme", everything...), "acme", int64(in.ID), "pass-1")
	require.NoError(t, err)
	require.Equal(t, model.AcquireClaimed, out)
	require.Nil(t, intentOf(s.must("acme", `{ intent(token: "running") { `+fullStatus+` } }`), "intent")["status"])
}

// What an evaluation recorded is what is served, field for field.
func TestStatusServesWhatAnEvaluationRecorded(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, converging())

	var rt model.IntentRuntime
	var plan model.IntentPlan
	require.NoError(t, s.rows("acme").Where("intent_id = ?", in.ID).Take(&rt).Error)
	require.NoError(t, s.rows("acme").Where("intent_id = ?", in.ID).Take(&plan).Error)

	got := intentOf(s.must("acme", `{ intent(token: "lamps") { `+fullStatus+` } }`), "intent")["status"]
	require.Equal(t, map[string]any{
		"shadow": true, "state": "CONVERGING", "code": nil, "health": "OK",
		"evaluatedAt": rfc3339(rt.StatusAt.Time), "observedAt": rfc3339(rt.ObservedAt.Time),
		"ownerQualifies": true, "ownerCheckedAt": rfc3339(rt.OwnerCheckedAt.Time),
		"effectiveIntervalSeconds": nil, "bulkChangeReady": true,
		"plan": map[string]any{
			"version": float64(1), "epoch": float64(plan.Epoch), "shadow": true, "evaluatedAt": rfc3339(plan.EvaluatedAt), "targetRejectedCode": nil,
			"ceilingExceeded": false, "memberCount": float64(5), "inSyncCount": float64(3), "driftedCount": float64(2),
			"keyUndeclaredCount": float64(0), "declaredTypeMismatchCount": float64(0), "plannedLines": float64(2),
			"joinedCount": float64(4), "leftCount": float64(0), "backlogReconciles": float64(1), "bulkChangeReady": true,
		},
	}, got)

	// The same answer in a list, and on a mutation's answer.
	list := intentOf(s.must("acme", `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { `+fullStatus+` } } }`), "intents")
	require.Equal(t, got, list["results"].([]any)[0].(map[string]any)["status"])
	edited := intentOf(s.must("acme", `mutation { replaceIntentDraft(token: "lamps", spec: `+fmt.Sprintf("%q", statusSpecDoc("g-lamps", "41"))+
		`, expectedDraftDigest: "`+in.DraftDigest.String+`") { `+fullStatus+` } }`), "replaceIntentDraft")
	require.Equal(t, got, edited["status"], "a draft edit moves no epoch, so the status stands")

	// A blocked status carries its code, and a stored health its name.
	blocked := model.Completion{Outcome: intent.OutcomeDependencyFailure, MinIntervalSeconds: 60, Wall: time.Second,
		Status: string(intent.StateBlocked), StatusCode: intent.StatusDependencyUnavailable}
	s.evaluated("acme", in, blocked)
	st := intentOf(s.must("acme", `{ intent(token: "lamps") { status { state code health plan { driftedCount } } } }`), "intent")["status"]
	require.Equal(t, map[string]any{"state": "BLOCKED", "code": "DEPENDENCY_UNAVAILABLE", "health": "DEPENDENCY_UNAVAILABLE",
		"plan": map[string]any{"driftedCount": float64(2)}}, st)
}

func TestWriteOnlyMutationCannotReadStatus(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, converging())
	doc := fmt.Sprintf(`mutation { replaceIntentDraft(token: "lamps", spec: %q, expectedDraftDigest: %q) {
		token status { ownerQualifies plan { memberCount driftedCount } }
	} }`, statusSpecDoc("g-lamps", "40"), in.DraftDigest.String)
	sch := gqlcore.MustParseSchema(SchemaContent, s.r)
	allowed := sch.Exec(person("acme", auth.IntentWrite, auth.IntentRead), doc, "", nil)
	require.Empty(t, allowed.Errors)
	require.JSONEq(t, `{"replaceIntentDraft":{"token":"lamps","status":{"ownerQualifies":true,"plan":{"memberCount":5,"driftedCount":2}}}}`, string(allowed.Data))
	reads := s.runtimeReads.Load()
	denied := sch.Exec(person("acme", auth.IntentWrite), doc, "", nil)
	require.Len(t, denied.Errors, 1)
	require.Equal(t, []any{"replaceIntentDraft", "status"}, denied.Errors[0].Path)
	require.JSONEq(t, `{"replaceIntentDraft":{"token":"lamps","status":null}}`, string(denied.Data))
	require.Equal(t, reads, s.runtimeReads.Load())
}

// 🔴 NO FREE TEXT REACHES A CALLER. Text is planted wherever the area stores some beside an intent
// (a plan's sample, a suspend note, the journal) and in the columns a status is read from; the
// whole status, selected in full, carries none of it. Text in a code column leaves no status at
// all rather than being passed on.
func TestStatusServesNoFreeText(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, converging())
	doc := `{ intent(token: "lamps") { ` + fullStatus + ` } }`
	answer := func() (any, string) {
		data, errs := s.query("acme", doc)
		raw, err := json.Marshal(map[string]any{"data": data, "errors": errs})
		require.NoError(t, err)
		return intentOf(data, "intent")["status"], string(raw)
	}
	var sample int64
	require.NoError(t, s.rows("acme").Raw(`SELECT count(*) FROM intent_plans WHERE sample LIKE ?`, "%"+statusCanary+"%").Scan(&sample).Error)
	require.Equal(t, int64(1), sample, "premise: the plan row holds the planted sample")
	status, raw := answer()
	require.NotNil(t, status)
	require.NotContains(t, raw, statusCanary)

	for column, restore := range map[string]string{"status_code": "", "status": string(intent.StateConverging), "health": ""} {
		planted := statusCanary[:16]
		require.NoError(t, s.db.Exec(`UPDATE intent_runtime SET `+column+` = ? WHERE intent_id = ?`, planted, in.ID).Error)
		status, raw := answer()
		require.Nil(t, status, "text in %s leaves no status", column)
		require.NotContains(t, raw, planted, "text in %s is not served, as a value or in an error", column)
		require.NoError(t, s.db.Exec(`UPDATE intent_runtime SET `+column+` = ? WHERE intent_id = ?`, restore, in.ID).Error)
		status, _ = answer()
		require.NotNil(t, status, "control: %s restored", column)
	}

	// A rejection is its code. The plan row of a rejected target is served with no reason beside it.
	rejected := model.Completion{Outcome: intent.OutcomeRecorded, MinIntervalSeconds: 60, Wall: time.Second,
		InputsDigest: "sha256:" + strings.Repeat("2", 64), Status: string(intent.StateBlocked),
		StatusCode: intent.StatusTargetRejectedPrefix + model.TargetGroupNotFound,
		Plan: &model.IntentPlan{ObservationDigest: "sha256:" + strings.Repeat("2", 64), Counts: `{}`,
			TargetRejectedCode: model.TargetGroupNotFound}}
	s.evaluated("acme", in, rejected)
	status, raw = answer()
	require.Equal(t, "TARGET_REJECTED:GROUP_NOT_FOUND", status.(map[string]any)["code"])
	plan := status.(map[string]any)["plan"].(map[string]any)
	require.Equal(t, "GROUP_NOT_FOUND", plan["targetRejectedCode"])
	for _, count := range []string{"memberCount", "inSyncCount", "driftedCount", "keyUndeclaredCount", "declaredTypeMismatchCount", "plannedLines"} {
		require.Nil(t, plan[count], "%s of a target nobody could read is null, not 0", count)
	}
	require.NotContains(t, raw, statusCanary)
}

// A publish, a rollback, a suspend and a resume each move the epoch. The runtime row is not touched
// by any of them, so it still holds the status of the epoch before; that status is not served.
func TestStatusOfAnotherEpochIsNotServed(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, converging())
	stored := func() string {
		var rt model.IntentRuntime
		require.NoError(t, s.rows("acme").Where("intent_id = ?", in.ID).Take(&rt).Error)
		return rt.Status
	}
	status := func(doc, field string) any {
		t.Helper()
		got := intentOf(s.must("acme", doc), field)["status"]
		require.Equal(t, "CONVERGING", stored(), "premise: the runtime row still holds the old epoch's status")
		return got
	}
	read := `{ intent(token: "lamps") { status { state } } }`
	require.NotNil(t, status(read, "intent"))

	require.Nil(t, status(`mutation { suspendIntent(token: "lamps") { status { state } } }`, "suspendIntent"), "suspended")
	require.Nil(t, status(read, "intent"))
	require.Nil(t, status(`mutation { resumeIntent(token: "lamps") { status { state } } }`, "resumeIntent"), "resumed, not yet evaluated")
	require.Nil(t, status(read, "intent"))

	// The new epoch's first plan: served again.
	in, err := s.api.IntentByToken(person("acme", everything...), "lamps")
	require.NoError(t, err)
	s.evaluated("acme", in, converging())
	require.Equal(t, map[string]any{"state": "CONVERGING"}, status(read, "intent"))

	// A new version is published: what was true of the version before says nothing of this one.
	in, err = s.api.ReplaceDraft(person("acme", everything...), "lamps", statusSpecDoc("g-lamps", "41"), in.DraftDigest.String, "jane")
	require.NoError(t, err)
	require.NotNil(t, status(read, "intent"), "a draft edit moves no epoch")
	require.Nil(t, status(`mutation { publishIntent(token: "lamps", draftDigest: "`+in.DraftDigest.String+`") { status { state } } }`,
		"publishIntent"), "published again")
	require.Nil(t, status(read, "intent"))
	in, err = s.api.IntentByToken(person("acme", everything...), "lamps")
	require.NoError(t, err)
	s.evaluated("acme", in, converging())
	require.NotNil(t, status(read, "intent"))

	// A rollback republishes an earlier version as the next one: a new epoch again.
	require.Nil(t, status(`mutation { rollbackIntent(token: "lamps", version: 1) { status { state } } }`, "rollbackIntent"), "rolled back")
	require.Nil(t, status(read, "intent"))
}

// Tenants are apart: another tenant cannot name the intent, does not list it, and its own intent
// of the same token has its own (absent) status.
func TestStatusIsTheCallersTenants(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, converging())
	s.published("globex", "lamps")

	read := `{ intent(token: "lamps") { status { state plan { memberCount } } } }`
	require.Equal(t, map[string]any{"state": "CONVERGING", "plan": map[string]any{"memberCount": float64(5)}},
		intentOf(s.must("acme", read), "intent")["status"])
	require.Nil(t, intentOf(s.must("globex", read), "intent")["status"], "the other tenant's intent of the same token has no status")
	list := intentOf(s.must("globex", `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token status { state } } } }`), "intents")
	require.Equal(t, []any{map[string]any{"token": "lamps", "status": nil}}, list["results"])
	_, errs := s.query("initech", `{ intent(token: "lamps") { status { state } } }`)
	require.Len(t, errs, 1, "a tenant with no such intent is told there is none")

	// Rows filed under another tenant are not the caller's, whatever intent id they carry.
	require.NoError(t, s.db.Exec(`UPDATE intent_runtime SET tenant_id = 'globex' WHERE intent_id = ?`, in.ID).Error)
	require.Nil(t, intentOf(s.must("acme", read), "intent")["status"])
	require.NoError(t, s.db.Exec(`UPDATE intent_runtime SET tenant_id = 'acme' WHERE intent_id = ?`, in.ID).Error)
	require.NotNil(t, intentOf(s.must("acme", read), "intent")["status"], "control: restored")
}

// A page of intents reads the runtime table once, and an operation that does not ask for status
// does not read it at all.
func TestAPageOfIntentsReadsStatusesOnce(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 5; i++ {
		in := s.published("acme", fmt.Sprintf("lamps-%d", i))
		s.evaluated("acme", in, converging())
	}
	s.runtimeReads.Store(0)
	list := intentOf(s.must("acme", `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token } } }`), "intents")
	require.Len(t, list["results"], 5)
	require.Zero(t, s.runtimeReads.Load(), "status was not selected")

	list = intentOf(s.must("acme", `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token status { state } } } }`), "intents")
	for _, in := range list["results"].([]any) {
		require.Equal(t, map[string]any{"state": "CONVERGING"}, in.(map[string]any)["status"])
	}
	require.Equal(t, int64(1), s.runtimeReads.Load(), "one read for the page, not one per intent")
}

// A stored plan that does not add up is an error on that intent's status, never a number; the
// rest of the page is still answered, and the error quotes nothing from the row.
func TestAStatusThatCannotBeReadIsAnErrorOnThatIntentAlone(t *testing.T) {
	s := newStore(t)
	good := s.published("acme", "good")
	s.evaluated("acme", good, converging())
	bad := s.published("acme", "bad")
	s.evaluated("acme", bad, converging())
	require.NoError(t, s.db.Exec(`UPDATE intent_plans SET counts = ? WHERE intent_id = ?`, `{"IN_SYNC":1,"note":"`+statusCanary+`"}`, bad.ID).Error)

	data, errs := s.query("acme", `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token status { state } } } }`)
	require.Equal(t, []string{errStatusUnread.Error()}, errs)
	byToken := map[string]any{}
	for _, in := range intentOf(data, "intents")["results"].([]any) {
		byToken[in.(map[string]any)["token"].(string)] = in.(map[string]any)["status"]
	}
	require.Equal(t, map[string]any{"good": map[string]any{"state": "CONVERGING"}, "bad": nil}, byToken)

	// An intent the batch was never asked about is an error too, not "no status".
	_, err := (&statusBatch{api: s.api}).of(person("acme", auth.IntentRead), good)
	require.ErrorIs(t, err, errStatusUnread)
	_, err = (*statusBatch)(nil).of(person("acme", auth.IntentRead), good)
	require.ErrorIs(t, err, errStatusUnread)
}

// An intent whose first evaluation since it was published could not reach device-management has a
// status, and it says so: BLOCKED on the dependency, with a null plan, because nothing has been
// recorded for it to rest on. Null is the plan's own absence, never an empty plan.
func TestAStatusThatRestsOnNoPlanServesANullPlan(t *testing.T) {
	s := newStore(t)
	in := s.published("acme", "lamps")
	s.evaluated("acme", in, model.Completion{Outcome: intent.OutcomeDependencyFailure, MinIntervalSeconds: 60, Wall: time.Second,
		Status: string(intent.StateBlocked), StatusCode: intent.StatusDependencyUnavailable})

	var rt model.IntentRuntime
	require.NoError(t, s.rows("acme").Where("intent_id = ?", in.ID).Take(&rt).Error)
	require.False(t, rt.LastPlanId.Valid, "premise: no plan was recorded")
	require.Equal(t, in.Epoch, rt.StatusEpoch.Int64, "premise: the status is stamped with the intent's epoch")

	got := intentOf(s.must("acme", `{ intent(token: "lamps") { `+fullStatus+` } }`), "intent")["status"]
	require.Equal(t, map[string]any{
		"shadow": true, "state": "BLOCKED", "code": "DEPENDENCY_UNAVAILABLE", "health": "DEPENDENCY_UNAVAILABLE",
		"evaluatedAt": rfc3339(rt.StatusAt.Time), "observedAt": nil,
		"ownerQualifies": nil, "ownerCheckedAt": rfc3339(rt.OwnerCheckedAt.Time),
		"effectiveIntervalSeconds": nil, "bulkChangeReady": nil,
		"plan": nil,
	}, got)

	// A row whose status carries no epoch (a pod of the earlier build wrote it) has no status.
	require.NoError(t, s.db.Exec(`UPDATE intent_runtime SET status_epoch = NULL WHERE intent_id = ?`, in.ID).Error)
	require.Nil(t, intentOf(s.must("acme", `{ intent(token: "lamps") { status { state } } }`), "intent")["status"])
}
