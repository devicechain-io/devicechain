// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countingSeam counts every call device-management would receive, and answers from a table:
// a group in rejects is refused with that code; any other answers decls (three declarations,
// one of them the members that do not declare the key).
type countingSeam struct {
	calls   atomic.Int64
	rejects map[string]string
}

func str(s string) *string { return &s }

func (s *countingSeam) Digest(_ context.Context, t model.Target, _ string) (model.DigestAnswer, error) {
	s.calls.Add(1)
	if code, ok := s.rejects[t.GroupToken]; ok {
		return model.DigestAnswer{Rejected: true, Code: &code, Reason: str("because"), ResolvedVersion: t.Version}, nil
	}
	return model.DigestAnswer{
		ResolvedVersion: t.Version, MemberCount: 9, PresentCount: 5, OversizeCount: 1, Digest: str("sha256:0"),
		Declarations: []model.Declaration{
			{DeclaredValueType: str(intent.ValueTypeString), Count: 2},
			{DeclaredValueType: nil, Count: 4},
			{DeclaredValueType: str(intent.ValueTypeLong), Count: 3},
		},
	}, nil
}

func (s *countingSeam) Intersect(context.Context, model.Target, model.Target) (model.IntersectAnswer, error) {
	s.calls.Add(1)
	no := false
	return model.IntersectAnswer{Intersects: &no}, nil
}

// previewPlane is the plane over a real intent store (SQLite, built by the migration chain) and
// a counting seam.
func previewPlane(t *testing.T) (*SchemaResolver, *countingSeam) {
	t.Helper()
	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	seam := &countingSeam{rejects: map[string]string{"gone": model.TargetGroupNotFound}}
	return &SchemaResolver{Lifecycle: activeLifecycle(), BoundaryHeld: held,
		IntentStore: model.NewApi(&rdb.RdbManager{Database: db}, seam)}, seam
}

func specDoc(group string) string {
	return fmt.Sprintf(`{"target":{"groupToken":%q,"groupVersion":3},"point":{"configKey":"dim"},`+
		`"value":{"valueType":"LONG","value":"40"},"class":"SCHEDULE","ceiling":{"maxDevices":2000},`+
		`"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`, group)
}

func previewDoc(group string) string {
	spec, _ := json.Marshal(specDoc(group))
	return `{ previewIntent(spec: ` + string(spec) + `) { eligibility reason targetCode otherIntentToken
		memberCount presentCount oversizeCount declarations { declaredValueType count } } }`
}

type previewAnswer struct {
	PreviewIntent struct {
		Eligibility      string  `json:"eligibility"`
		Reason           *string `json:"reason"`
		TargetCode       *string `json:"targetCode"`
		OtherIntentToken *string `json:"otherIntentToken"`
		MemberCount      *int64  `json:"memberCount"`
		PresentCount     *int64  `json:"presentCount"`
		OversizeCount    *int64  `json:"oversizeCount"`
		Declarations     *[]struct {
			DeclaredValueType *string `json:"declaredValueType"`
			Count             int64   `json:"count"`
		} `json:"declarations"`
	} `json:"previewIntent"`
}

func runPreview(t *testing.T, r *SchemaResolver, ctx context.Context, group string) (*previewAnswer, []error) {
	t.Helper()
	resp := gqlcore.MustParseSchema(SchemaContent, r).Exec(ctx, previewDoc(group), "", nil)
	if len(resp.Errors) > 0 {
		errs := make([]error, len(resp.Errors))
		for i, e := range resp.Errors {
			errs[i] = e
		}
		return nil, errs
	}
	var out previewAnswer
	require.NoError(t, json.Unmarshal(resp.Data, &out))
	return &out, nil
}

// 🔴 A PREVIEW ASKS DEVICE-MANAGEMENT UNDER THE AREA'S OWN CREDENTIAL, so the caller must hold
// device:read as well as intent:write, and every refusal comes before the first seam call. Each
// refused caller here leaves the counting seam at zero. The control: a person holding exactly the
// two authorities is answered, and the seam was asked.
func TestPreviewRefusesBeforeAnySeamCall(t *testing.T) {
	r, seam := previewPlane(t)
	all := []string{string(auth.AuthorityAll)}
	as := func(c *auth.Claims) context.Context {
		c.Tenant = "acme"
		return auth.WithClaims(core.WithTenant(context.Background(), "acme"), c)
	}

	forbidden := map[string]context.Context{
		"intent:write without device:read": person("acme", auth.IntentWrite),
		"device:read without intent:write": person("acme", auth.DeviceRead),
		"intent:read and device:read":      person("acme", auth.IntentRead, auth.DeviceRead),
		"alarm:write and device:read":      person("acme", auth.AlarmWrite, auth.DeviceRead),
		"intent:write and intent:read":     person("acme", auth.IntentWrite, auth.IntentRead, auth.AlarmWrite),
		"no authority":                     person("acme"),
	}
	for who, ctx := range forbidden {
		_, errs := runPreview(t, r, ctx, "quay")
		require.Len(t, errs, 1, who)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, who)
		require.Zero(t, seam.calls.Load(), "%s reached device-management", who)
	}

	agents := map[string]context.Context{
		"oauth client":  as(&auth.Claims{TokenType: auth.TokenTypeAccess, ClientId: "agent", Authorities: all}),
		"oauth scope":   as(&auth.Claims{TokenType: auth.TokenTypeAccess, Scope: "mcp:read", Authorities: all}),
		"service token": as(&auth.Claims{TokenType: auth.TokenTypeService, Authorities: all}),
	}
	for who, ctx := range agents {
		_, errs := runPreview(t, r, ctx, "quay")
		require.Equal(t, CodeAgentNotPermitted, code(t, errs), who)
		require.Zero(t, seam.calls.Load(), "%s reached device-management", who)
	}

	_, errs := runPreview(t, r, as(&auth.Claims{TokenType: auth.TokenTypeAccess, Authorities: all,
		ScopeAnchors: []string{"customer:acme"}}), "quay")
	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], auth.ErrScopeUnsupported)
	_, errs = runPreview(t, r, core.WithTenant(context.Background(), "acme"), "quay")
	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], auth.ErrUnauthenticated)
	require.Zero(t, seam.calls.Load())

	// A tenant whose standing cannot be confirmed is refused before the seam as well.
	unconfirmed := *r
	unconfirmed.Lifecycle = nil
	_, errs = runPreview(t, &unconfirmed, person("acme", auth.IntentWrite, auth.DeviceRead), "quay")
	require.Equal(t, CodeDependencyUnavailable, code(t, errs))
	require.Zero(t, seam.calls.Load())

	// Control.
	got, errs := runPreview(t, r, person("acme", auth.IntentWrite, auth.DeviceRead), "quay")
	require.Empty(t, errs)
	require.Equal(t, model.Eligible, got.PreviewIntent.Eligibility)
	require.Equal(t, int64(1), seam.calls.Load(), "control: an admitted preview asks device-management once")
}

// The answer serves every declaration row, the members that do not declare the key among them
// under a null type, last; and it serves no count at all for a target that was not observed.
func TestPreviewServesTheDeclarationsWithTheNullRow(t *testing.T) {
	r, _ := previewPlane(t)
	ctx := person("acme", auth.IntentWrite, auth.DeviceRead)

	got, errs := runPreview(t, r, ctx, "quay")
	require.Empty(t, errs)
	p := got.PreviewIntent
	require.Equal(t, model.Eligible, p.Eligibility)
	require.Nil(t, p.Reason)
	require.Nil(t, p.TargetCode)
	require.Nil(t, p.OtherIntentToken)
	require.Equal(t, int64(9), *p.MemberCount)
	require.Equal(t, int64(5), *p.PresentCount)
	require.Equal(t, int64(1), *p.OversizeCount)
	require.NotNil(t, p.Declarations)
	rows := *p.Declarations
	require.Len(t, rows, 3)
	require.Equal(t, intent.ValueTypeLong, *rows[0].DeclaredValueType)
	require.Equal(t, int64(3), rows[0].Count)
	require.Equal(t, intent.ValueTypeString, *rows[1].DeclaredValueType)
	require.Equal(t, int64(2), rows[1].Count)
	require.Nil(t, rows[2].DeclaredValueType, "the members that do not declare the key are the null row")
	require.Equal(t, int64(4), rows[2].Count)
	var sum int64
	for _, row := range rows {
		sum += row.Count
	}
	require.Equal(t, *p.MemberCount, sum, "the rows account for every member")

	got, errs = runPreview(t, r, ctx, "gone")
	require.Empty(t, errs)
	p = got.PreviewIntent
	require.Equal(t, model.CodeTargetRejected, p.Eligibility)
	require.Equal(t, model.TargetGroupNotFound, *p.TargetCode)
	require.NotNil(t, p.Reason)
	require.Nil(t, p.MemberCount, "a rejected target has no member count, not a zero")
	require.Nil(t, p.PresentCount)
	require.Nil(t, p.OversizeCount)
	require.Nil(t, p.Declarations)
}

// A preview is a read: it is served while the broker boundary is not held, where every mutation
// that could lead an intent to act is refused.
func TestPreviewIsServedWhateverTheBoundary(t *testing.T) {
	for label, boundary := range map[string]func() bool{"not held": notHeld, "no watcher": nil} {
		r, _ := previewPlane(t)
		r.BoundaryHeld = boundary
		got, errs := runPreview(t, r, person("acme", auth.IntentWrite, auth.DeviceRead), "quay")
		require.Empty(t, errs, label)
		require.Equal(t, model.Eligible, got.PreviewIntent.Eligibility, label)
	}
}

// The store refusals reach the caller with their codes.
func TestPreviewRefusalsCarryTheirCodes(t *testing.T) {
	r, seam := previewPlane(t)
	ctx := person("acme", auth.IntentWrite, auth.DeviceRead)
	errs := exec(t, r, ctx, `{ previewIntent(spec: "{}") { eligibility } }`)
	require.Equal(t, model.CodeInvalidSpec, code(t, errs))
	require.Zero(t, seam.calls.Load())
	spec, _ := json.Marshal(specDoc("quay"))
	errs = exec(t, r, ctx, `{ previewIntent(spec: `+string(spec)+`, token: "no-such") { eligibility } }`)
	require.Len(t, errs, 1)
	require.Contains(t, errs[0].Error(), "no intent")
	require.Zero(t, seam.calls.Load())
}

// description returns a served description with its whitespace folded, read through the
// production parser as a client's introspection would see it.
func description(t *testing.T, typeName, field string) string {
	t.Helper()
	all := &struct{ IncludeDeprecated bool }{IncludeDeprecated: true}
	for _, typ := range gqlcore.MustParseSchema(SchemaContent, nil).Inspect().Types() {
		if typ.Name() == nil || *typ.Name() != typeName || typ.Fields(all) == nil {
			continue
		}
		for _, f := range *typ.Fields(all) {
			if f.Name() == field {
				require.NotNil(t, f.Description(), "%s.%s has a description", typeName, field)
				return strings.Join(strings.Fields(*f.Description()), " ")
			}
		}
	}
	t.Fatalf("%s.%s is not served", typeName, field)
	return ""
}

// The served text says what the verdict covers and what it does not: the quota publish checks
// under its lock, that publish may still refuse, and that the answer is a snapshot. It never
// words the verdict as a publication.
func TestThePreviewDescriptionsNameTheQuotaCaveat(t *testing.T) {
	verdict := description(t, "IntentPreview", "eligibility")
	for _, want := range []string{"ELIGIBLE does not promise publication", "observed-devices quota",
		"QUOTA_EXCEEDED", "may still refuse", "the target, the declarations and the overlap only"} {
		require.Contains(t, verdict, want)
	}
	query := description(t, "Query", "previewIntent")
	for _, want := range []string{"snapshot", "not a promise that publishIntent will succeed",
		"intent:write and device:read", "AGENT_NOT_PERMITTED", "without storing anything"} {
		require.Contains(t, query, want)
	}
	for _, text := range []string{verdict, query} {
		require.NotContains(t, strings.ToLower(text), "would publish")
		require.NotContains(t, strings.ToLower(text), "will publish")
	}
	// Every verdict the store can serve is named where a caller reads it.
	for _, c := range []string{model.Eligible, model.CodeTargetRejected, model.CodeCeilingExceeded, model.CodeKeyUndeclared,
		model.CodeDeclaredTypeMismatch, model.CodeOverlappingIntent, model.CodeCandidateTargetRejected, model.CodeStoredSpecInvalid} {
		require.Contains(t, verdict, c)
	}
}

func TestThePreviewDescriptionScopesAdmissionToEachPod(t *testing.T) {
	query := description(t, "Query", "previewIntent")
	require.Contains(t, query, "per tenant in each automation pod")
	require.Contains(t, query, "a second in the same pod is refused CONFLICT")
	require.NotContains(t, query, "per tenant at a time")
}

const checkOutcome = `{ checkOutcomeIntent(token: "t", spec: "{}") { canonicalSpec specDigest nextVersion targetDigest profileVersion trialAllowed actingAvailable reasons } }`

func TestOutcomeScopeBeforeLookup(t *testing.T) {
	r, _ := previewPlane(t)
	r.IntentStore.OutcomePreview = true
	r.Lifecycle.Strict = func(string) bool { t.Error("looked up tenant"); return false }
	ctx := person("acme", auth.IntentWrite, auth.DeviceRead)
	c, _ := auth.ClaimsFromContext(ctx)
	c.ScopeAnchors = []string{"customer:one"}
	for _, doc := range []string{checkOutcome, mutationDocs["publishOutcomeIntent"], mutationDocs["retireOutcomeIntent"]} {
		errs := exec(t, r, auth.WithClaims(ctx, c), doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrScopeUnsupported)
	}
}

func TestOutcomeSuperuserCanRetire(t *testing.T) {
	r, _ := previewPlane(t)
	require.NoError(t, schema.NewOutcomesSchema().Migrate(r.IntentStore.RDB.Database))
	r.BoundaryHeld = notHeld
	ctx := person("acme", auth.IntentWrite)
	c, _ := auth.ClaimsFromContext(ctx)
	c.ActingAsSuperuser = true
	// With no publication the caller must reach retirement's version check.
	errs := exec(t, r, ctx, mutationDocs["retireOutcomeIntent"])
	require.Equal(t, model.CodeVersionMismatch, code(t, errs))
}

func TestOutcomeSuperuserCannotPublish(t *testing.T) {
	r, _ := previewPlane(t)
	ctx := person("acme", auth.IntentWrite, auth.DeviceRead)
	c, _ := auth.ClaimsFromContext(ctx)
	c.ActingAsSuperuser = true
	for _, doc := range []string{checkOutcome, mutationDocs["publishOutcomeIntent"]} {
		require.Equal(t, CodeAgentNotPermitted, code(t, exec(t, r, ctx, doc)))
	}
}

func TestOutcomeCallerBeforeBoundaryAndLifecycle(t *testing.T) {
	r := &SchemaResolver{
		BoundaryHeld: func() bool { t.Error("checked broker"); return false },
		Lifecycle: &Lifecycle{
			Strict:  func(string) bool { t.Error("checked tenant"); return true },
			Deleted: func(string) bool { return true },
		},
	}
	for _, doc := range []string{checkOutcome, mutationDocs["publishOutcomeIntent"], mutationDocs["retireOutcomeIntent"]} {
		ctx := person("acme", auth.IntentWrite, auth.DeviceRead)
		c, _ := auth.ClaimsFromContext(ctx)
		c.SessionID = ""
		assert.Equal(t, CodeAgentNotPermitted, code(t, exec(t, r, ctx, doc)))
		c.SessionID, c.Tenant = "session", "other"
		assert.Equal(t, CodeAgentNotPermitted, code(t, exec(t, r, ctx, doc)))
		if doc != mutationDocs["retireOutcomeIntent"] {
			c.Tenant, c.ActingAsSuperuser = "acme", true
			assert.Equal(t, CodeAgentNotPermitted, code(t, exec(t, r, ctx, doc)))
		}
	}
}

func TestOutcomePreviewOff(t *testing.T) {
	r, _ := previewPlane(t)
	ctx := person("acme", auth.IntentWrite, auth.DeviceRead)
	for _, doc := range []string{checkOutcome, mutationDocs["publishOutcomeIntent"]} {
		errs := exec(t, r, ctx, doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], model.ErrSeamUnserved)
	}
}

const listOutcomes = `{ outcomeIntents(token:"room") { rows { token version retired trial { counts } approval { digest } reviewedEvidence { counts } evidenceDigest } nextCursor } }`

func TestOutcomeListScopeBeforeLookup(t *testing.T) {
	r, _ := previewPlane(t)
	r.Lifecycle.Strict = func(string) bool { t.Fatal("looked up tenant"); return false }
	ctx := person("acme", auth.IntentRead, auth.DeviceRead)
	c, _ := auth.ClaimsFromContext(ctx)
	c.ScopeAnchors = []string{"customer:one"}
	errs := exec(t, r, auth.WithClaims(ctx, c), listOutcomes)
	require.Len(t, errs, 1)
	require.ErrorIs(t, errs[0], auth.ErrScopeUnsupported)
}

func TestOutcomeListPreviewOff(t *testing.T) {
	r, _ := previewPlane(t)
	ctx := person("acme", auth.IntentRead, auth.DeviceRead)
	db := r.IntentStore.RDB.DB(ctx)
	require.NoError(t, schema.NewOutcomesSchema().Migrate(db))
	require.NoError(t, db.Create(&model.OutcomeVersion{Token: "room", Version: 1}).Error)
	s := gqlcore.MustParseSchema(SchemaContent, r)
	resp := s.Exec(ctx, listOutcomes, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, `{"outcomeIntents":{"rows":[{"token":"room","version":1,"retired":true,"trial":null,"approval":null,"reviewedEvidence":null,"evidenceDigest":null}],"nextCursor":null}}`, string(resp.Data))
	for _, grant := range []auth.Authority{auth.IntentRead, auth.DeviceRead} {
		require.NotEmpty(t, exec(t, r, person("acme", grant), listOutcomes))
	}
	c, _ := auth.ClaimsFromContext(ctx)
	c.SessionID = ""
	require.NotEmpty(t, exec(t, r, auth.WithClaims(ctx, c), listOutcomes))
}

// A superuser acting in the tenant may stop an outcome, so it may also find it.
func TestOutcomeSuperuserFindsButNeverPublishes(t *testing.T) {
	r, _ := previewPlane(t)
	r.IntentStore.OutcomePreview = true
	ctx := person("acme", auth.IntentRead, auth.IntentWrite, auth.DeviceRead)
	require.NoError(t, schema.NewOutcomesSchema().Migrate(r.IntentStore.RDB.DB(ctx)))
	c, _ := auth.ClaimsFromContext(ctx)
	c.ActingAsSuperuser = true
	ctx = auth.WithClaims(ctx, c)
	require.Empty(t, exec(t, r, ctx, listOutcomes))
	for _, doc := range []string{checkOutcome, mutationDocs["publishOutcomeIntent"]} {
		errs := exec(t, r, ctx, doc)
		require.Len(t, errs, 1)
		var refusal *RefusalError
		require.ErrorAs(t, errs[0], &refusal)
		require.Equal(t, CodeAgentNotPermitted, refusal.Code)
	}
	for _, err := range exec(t, r, ctx, mutationDocs["retireOutcomeIntent"]) {
		require.NotContains(t, err.Error(), "personal session")
	}
}
