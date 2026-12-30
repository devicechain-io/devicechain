// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	gql "github.com/graph-gophers/graphql-go"
)

func deviceConfigurationCtx(t *testing.T) context.Context {
	t.Helper()
	db := sqlitetest.OpenMemory(t, nil)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatalf("register tenant scoping: %v", err)
	}
	if err := db.AutoMigrate(&model.Device{}, &model.DeviceESIM{}, &model.DeviceType{}, &model.DeviceCredential{},
		&model.DeviceReplacement{}, &model.DeviceAlias{}, &model.EntityAttribute{}, &model.AttributeGeneration{}, &model.OutcomePost{}, &model.EntityGroup{}, &model.IssuedGroupToken{},
		&model.EntityGroupVersion{}, &model.EntityGroupMembership{}, &model.EntityGroupFacetRef{},
		&model.EntityRelationship{}, &model.PendingOwnershipFact{}, &model.PendingEntityDeletion{}, &model.PendingAlarmEvent{}, &model.Alarm{}, &model.DeviceProfile{}, &model.DeviceProfileVersion{}, &model.AutomationReviewPolicy{}, &model.AutomationReviewPolicyChange{}, &model.AutomationReviewBreakGlass{}, &model.DeviceProfileActivation{},
		&model.MetricDefinition{}, &model.CommandDefinition{}, &model.DetectionRule{},
		&model.DetectionRuleScopeRef{}, &model.DeviceConfigurationRevision{},
		&model.DeviceConfigurationReport{}, &model.DeviceConfigurationState{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := rdb.CreatePartialUniqueIndex(db, &model.EntityAttribute{}, "uix_entity_attributes_key", "tenant_id", "entity_type", "entity_id", "scope", "attr_key"); err != nil {
		t.Fatal(err)
	}

	ctx := core.WithTenant(context.Background(), "acme")
	ctx = withAuthorities(ctx, auth.DeviceWrite, auth.DeviceRead)
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, model.NewApi(&rdb.RdbManager{Database: db}))

	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	if _, err := api.CreateDeviceProfile(ctx, &model.DeviceProfileCreateRequest{Token: "prof"}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.SetDeviceProfileConfigurationDeclaration(ctx, "prof", []model.ConfigurationKey{
		{Key: "interval", ValueType: "LONG"}, {Key: "label", ValueType: "STRING"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.PublishDeviceProfile(ctx, "prof", nil, nil, "tester"); err != nil {
		t.Fatal(err)
	}
	prof := "prof"
	if _, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor", ProfileToken: &prof}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "dev", DeviceTypeToken: "sensor"}); err != nil {
		t.Fatal(err)
	}
	return ctx
}

const setSharedAttrMutation = `
mutation ($key: String!, $type: String!, $value: String) {
  setEntityAttribute(request: {entityType: "device", entity: "dev", scope: "SHARED", attrKey: $key, valueType: $type, value: $value}) { attrKey }
}`

const deviceConfigurationQuery = `
query ($token: String!) {
  deviceConfiguration(deviceToken: $token) {
    desired { revision digest document actor }
    reported { revision }
    pending stale undeclared invalid
  }
}`

// The configuration is read over the wire: the document is the canonical text, the
// digest is over exactly it, an undeclared SHARED key is listed and not sent, and nothing
// reported means pending.
func TestGraphQLReadsDeviceConfiguration(t *testing.T) {
	ctx := deviceConfigurationCtx(t)
	execProfileGql(t, ctx, setSharedAttrMutation, map[string]any{"key": "interval", "type": "LONG", "value": "30.0"})
	execProfileGql(t, ctx, setSharedAttrMutation, map[string]any{"key": "zone", "type": "STRING", "value": "north"})

	data := execProfileGql(t, ctx, deviceConfigurationQuery, map[string]any{"token": "dev"})
	want := `{"deviceConfiguration":{"desired":{"revision":1,"digest":"` +
		model.ConfigurationDigest([]byte(`{"interval":30}`)) +
		`","document":"{\"interval\":30}","actor":"tester"},"reported":null,"pending":true,"stale":false,"undeclared":["zone"],"invalid":[]}}`
	if string(data) != want {
		t.Fatalf("read\n%s\nwant\n%s", data, want)
	}

	data = execProfileGql(t, ctx, deviceConfigurationQuery, map[string]any{"token": "nope"})
	if string(data) != `{"deviceConfiguration":null}` {
		t.Fatalf("unknown device read %s", data)
	}
	data = execProfileGql(t, ctx, `query { deviceConfigurationRevisions(deviceToken: "dev", pagination: {pageNumber: 1, pageSize: 5}) { results { revision document } } }`, nil)
	if string(data) != `{"deviceConfigurationRevisions":{"results":[{"revision":1,"document":"{\"interval\":30}"}]}}` {
		t.Fatalf("revisions read %s", data)
	}
}

// The over-cap refusal reaches the client with its code.
func TestGraphQLOversizeConfigurationCarriesItsCode(t *testing.T) {
	ctx := deviceConfigurationCtx(t)
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	resp := schema.Exec(ctx, setSharedAttrMutation, "", map[string]any{
		"key": "label", "type": "STRING", "value": strings.Repeat("x", model.MaxConfigurationDocumentBytes),
	})
	if len(resp.Errors) != 1 || resp.Errors[0].Extensions["code"] != model.CodeConfigurationTooLarge {
		t.Fatalf("errors = %v, want one carrying %s", resp.Errors, model.CodeConfigurationTooLarge)
	}
}

// Restore and copy over the wire: restoring revision 1 answers with the new revision 3
// carrying revision 1's document; an unknown revision is NOT_FOUND; a copy whose source
// carries a key the target cannot hold is refused with its code.
func TestGraphQLRestoresAndCopiesDeviceConfiguration(t *testing.T) {
	ctx := deviceConfigurationCtx(t)
	execProfileGql(t, ctx, setSharedAttrMutation, map[string]any{"key": "interval", "type": "LONG", "value": "30"})
	execProfileGql(t, ctx, setSharedAttrMutation, map[string]any{"key": "interval", "type": "LONG", "value": "60"})

	data := execProfileGql(t, ctx, `mutation { restoreDeviceConfiguration(deviceToken: "dev", revision: 1) {
	  desired { revision document } stale } }`, nil)
	if want := `{"restoreDeviceConfiguration":{"desired":{"revision":3,"document":"{\"interval\":30}"},"stale":false}}`; string(data) != want {
		t.Fatalf("restore answered %s, want %s", data, want)
	}

	qe := onlyError(t, execServed(t, ctx, `mutation { restoreDeviceConfiguration(deviceToken: "dev", revision: 9) { stale } }`, nil))
	if qe.Extensions["code"] != "NOT_FOUND" {
		t.Fatalf("an unknown revision answered %v, want NOT_FOUND", qe)
	}

	api := ctx.Value(gqlcore.ContextApiKey).(*model.Api)
	if _, err := api.CreateDeviceProfile(ctx, &model.DeviceProfileCreateRequest{Token: "bare"}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.PublishDeviceProfile(ctx, "bare", nil, nil, "tester"); err != nil {
		t.Fatal(err)
	}
	bare := "bare"
	if _, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "plain", ProfileToken: &bare}); err != nil {
		t.Fatal(err)
	}
	if _, err := api.CreateDevice(ctx, &model.DeviceCreateRequest{Token: "other", DeviceTypeToken: "plain"}); err != nil {
		t.Fatal(err)
	}
	qe = onlyError(t, execServed(t, ctx, `mutation { copyDeviceConfiguration(fromDeviceToken: "dev", toDeviceToken: "other") { stale } }`, nil))
	if qe.Extensions["code"] != model.CodeConfigurationKeyUndeclared {
		t.Fatalf("a copy to a device declaring nothing answered %v, want %s", qe, model.CodeConfigurationKeyUndeclared)
	}
}

// No mutation writes a device's reported configuration state: it is the device's own
// report, written only by the device-report path. Pinned by listing every mutation.
func TestNoMutationWritesReportedConfigurationState(t *testing.T) {
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{})
	resp := schema.Exec(context.Background(),
		`{ __type(name: "Mutation") { fields { name type { name ofType { name } } } } }`, "", nil)
	if len(resp.Errors) > 0 {
		t.Fatal(resp.Errors)
	}
	var parsed struct {
		Type struct {
			Fields []struct {
				Name string `json:"name"`
				Type struct {
					Name   *string `json:"name"`
					OfType *struct {
						Name *string `json:"name"`
					} `json:"ofType"`
				} `json:"type"`
			} `json:"fields"`
		} `json:"__type"`
	}
	if err := json.Unmarshal(resp.Data, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Type.Fields) < 50 {
		t.Fatalf("listed only %d mutations; the introspection read is broken", len(parsed.Type.Fields))
	}
	// The two mutations that change a device's DESIRED configuration. They write the device's
	// SHARED attributes and mint a revision exactly as an attribute write does, and return the
	// device's configuration so the caller sees the revision they minted. They are named here,
	// one by one, so a new mutation returning a configuration type still fails this test until
	// someone decides it belongs on this list; the reported state stays unwritable either way,
	// because no mutation name may mention it.
	desiredWriters := map[string]bool{"restoreDeviceConfiguration": false, "copyDeviceConfiguration": false}
	for _, f := range parsed.Type.Fields {
		lower := strings.ToLower(f.Name)
		returns := ""
		if f.Type.Name != nil {
			returns = *f.Type.Name
		} else if f.Type.OfType != nil && f.Type.OfType.Name != nil {
			returns = *f.Type.OfType.Name
		}
		if strings.Contains(lower, "reported") || strings.Contains(lower, "configurationstate") ||
			strings.Contains(lower, "configurationreport") || strings.Contains(lower, "configurationrevision") {
			t.Errorf("mutation %s (returns %s) writes device configuration state", f.Name, returns)
			continue
		}
		if strings.HasPrefix(returns, "DeviceConfiguration") {
			if _, ok := desiredWriters[f.Name]; ok && returns == "DeviceConfiguration" {
				desiredWriters[f.Name] = true
				continue
			}
			t.Errorf("mutation %s (returns %s) writes device configuration state", f.Name, returns)
		}
	}
	for name, seen := range desiredWriters {
		if !seen {
			t.Errorf("mutation %s is not served, or no longer returns DeviceConfiguration; "+
				"the exemption above names something that is not there", name)
		}
	}
}

// Every new type, field and argument carries a """ description. The schema is parsed with
// string descriptions on, which is how the server serves it; a # comment does not count.
func TestDeviceConfigurationTypesAreDescribed(t *testing.T) {
	schema := gql.MustParseSchema(SchemaContent, &SchemaResolver{}, gql.UseStringDescriptions())
	type field struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Args        []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		} `json:"args"`
	}
	read := func(typ string) (string, []field) {
		resp := schema.Exec(context.Background(),
			`query ($n: String!) { __type(name: $n) { description fields { name description args { name description } } } }`, "",
			map[string]any{"n": typ})
		if len(resp.Errors) > 0 {
			t.Fatal(resp.Errors)
		}
		var parsed struct {
			Type *struct {
				Description string  `json:"description"`
				Fields      []field `json:"fields"`
			} `json:"__type"`
		}
		if err := json.Unmarshal(resp.Data, &parsed); err != nil || parsed.Type == nil {
			t.Fatalf("%s: not in the schema (%v)", typ, err)
		}
		return parsed.Type.Description, parsed.Type.Fields
	}
	check := func(where string, f field) {
		if strings.TrimSpace(f.Description) == "" {
			t.Errorf("%s.%s has no description", where, f.Name)
		}
		for _, a := range f.Args {
			if strings.TrimSpace(a.Description) == "" {
				t.Errorf("%s.%s(%s) has no description", where, f.Name, a.Name)
			}
		}
	}
	for _, typ := range []string{"DeviceConfiguration", "DeviceConfigurationRevision", "DeviceConfigurationReport",
		"DeviceConfigurationRevisionSearchResults"} {
		desc, fields := read(typ)
		if strings.TrimSpace(desc) == "" {
			t.Errorf("%s has no description", typ)
		}
		for _, f := range fields {
			check(typ, f)
		}
	}
	_, queries := read("Query")
	found := 0
	for _, f := range queries {
		if f.Name == "deviceConfiguration" || f.Name == "deviceConfigurationRevisions" {
			found++
			check("Query", f)
		}
	}
	if found != 2 {
		t.Fatalf("found %d of the 2 configuration queries", found)
	}
}
