// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const wireImportDevices = `mutation ($rows: [DeviceImportRow!]!, $mode: DeviceImportMode!, $dryRun: Boolean!) {
  importDevices(rows: $rows, mode: $mode, dryRun: $dryRun) {
    dryRun created exists conflict invalid refused
    rows { row token outcome code message }
  } }`

func importWireCtx(t *testing.T) context.Context {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	controltest.Tables(t, db)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.EntityGroupFacetRef{}, &model.Device{}, &model.DeviceESIM{}, &model.DeviceAlias{}, &model.DeviceType{}, &model.DeviceProfile{},
		&model.DeviceProfileVersion{}, &model.AutomationReviewPolicy{}, &model.AutomationReviewPolicyChange{}, &model.AutomationReviewBreakGlass{}, &model.DeviceProfileActivation{}, &model.DeviceCredential{}, &model.DeviceReplacement{}, &model.ProvisioningProfile{}); err != nil {
		t.Fatal(err)
	}
	api := keyedApi(db)
	ctx := core.WithTenant(context.Background(), "acme")
	if _, err := api.CreateDeviceType(ctx, &model.DeviceTypeCreateRequest{Token: "sensor"}); err != nil {
		t.Fatal(err)
	}
	return context.WithValue(ctx, gqlcore.ContextApiKey, api)
}

func execImport(t *testing.T, ctx context.Context, vars map[string]any) (json.RawMessage, string) {
	t.Helper()
	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	res := schema.Exec(ctx, wireImportDevices, "", vars)
	if len(res.Errors) > 0 {
		return nil, res.Errors[0].Message
	}
	return res.Data, ""
}

func TestImportDevicesOverTheWire(t *testing.T) {
	const secret = "wire-secret-0123456789"
	ctx := withAuthorities(importWireCtx(t), auth.DeviceWrite)
	vars := map[string]any{"mode": "FACTORY_CREDENTIALS", "dryRun": false, "rows": []any{
		map[string]any{"token": "d1", "deviceTypeToken": "sensor", "credentialType": "MQTT_BASIC",
			"credentialId": "u1", "credentialValue": secret},
		map[string]any{"token": "d2", "deviceTypeToken": "missing", "credentialType": "ACCESS_TOKEN", "credentialId": "t2-0123456789abcdefghij"},
	}}
	data, msg := execImport(t, ctx, vars)
	if msg != "" {
		t.Fatalf("importDevices: %s", msg)
	}
	var out struct {
		ImportDevices struct {
			Created, Invalid int
			Rows             []struct {
				Row            int
				Token, Outcome string
				Code           *string
			}
		}
	}
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	got := out.ImportDevices
	if got.Created != 1 || got.Invalid != 1 || got.Rows[0].Outcome != "CREATED" || got.Rows[1].Outcome != "INVALID" ||
		got.Rows[1].Code == nil || *got.Rows[1].Code != "NOT_FOUND" {
		t.Fatalf("unexpected result: %s", data)
	}
	if strings.Contains(string(data), secret) {
		t.Fatalf("the response carries the secret: %s", data)
	}

	// A re-run over the wire is all EXISTS for the row that landed.
	data, msg = execImport(t, ctx, vars)
	if msg != "" || !strings.Contains(string(data), `"exists":1`) {
		t.Fatalf("re-run: %q %s", msg, data)
	}
}

// A misnamed row field is a request error, not a row quietly missing a column.
func TestImportDevicesRejectsAnUnknownRowField(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceWrite)
	_, msg := execImport(t, ctx, map[string]any{"mode": "NONE", "dryRun": true, "rows": []any{
		map[string]any{"token": "d1", "deviceTypeToken": "sensor", "deviceType": "sensor"}}})
	if msg == "" {
		t.Fatal("an unknown input field was accepted")
	}
}

func TestImportDevicesNeedsDeviceWrite(t *testing.T) {
	vars := map[string]any{"mode": "NONE", "dryRun": true, "rows": []any{
		map[string]any{"token": "d1", "deviceTypeToken": "sensor"}}}

	_, msg := execImport(t, withAuthorities(importWireCtx(t), viewerBaseline...), vars)
	if msg == "" || strings.Contains(msg, "created") {
		t.Fatalf("a viewer was admitted: %q", msg)
	}
	if _, msg = execImport(t, importWireCtx(t), vars); msg == "" {
		t.Fatal("an anonymous caller was admitted")
	}
}

func TestImportDevicesRefusesMoreThanTheCapOnTheWire(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceWrite)
	rows := make([]any, 1001)
	for i := range rows {
		rows[i] = map[string]any{"token": "d", "deviceTypeToken": "sensor"}
	}
	_, msg := execImport(t, ctx, map[string]any{"mode": "NONE", "dryRun": true, "rows": rows})
	if !strings.Contains(msg, "1000") {
		t.Fatalf("1001 rows: %q", msg)
	}
}

// A later row that loses a deadlock does not hide the rows already created: the answer says how
// many there are, and is not the STALE_WRITE of a write that stored nothing.
func TestImportAbortedPartWaySaysWhatItCreated(t *testing.T) {
	ctx := withAuthorities(importWireCtx(t), auth.DeviceWrite)
	db := ctx.Value(gqlcore.ContextApiKey).(*model.Api).RDB.Database
	devices := 0
	if err := db.Callback().Create().Before("gorm:create").Register("test:abort", func(tx *gorm.DB) {
		if tx.Statement.Table == "devices" {
			if devices++; devices == 2 {
				_ = tx.AddError(&pgconn.PgError{Severity: "ERROR", Code: "40P01", Message: "deadlock detected"})
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	res := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{}).Exec(ctx, wireImportDevices, "", map[string]any{
		"mode": "NONE", "dryRun": false, "rows": []any{
			map[string]any{"token": "d1", "deviceTypeToken": "sensor"},
			map[string]any{"token": "d2", "deviceTypeToken": "sensor"},
		}})
	if len(res.Errors) != 1 {
		t.Fatalf("errors: %v", res.Errors)
	}
	if msg := res.Errors[0].Message; !strings.Contains(msg, "stopped at row 2 after creating 1 devices") {
		t.Errorf("message: %q", msg)
	}
	if code := res.Errors[0].Extensions["code"]; code != nil {
		t.Errorf("code: %v", code)
	}
}
