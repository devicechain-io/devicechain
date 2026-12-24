// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

// The readiness question executed through the served schema under the automation area's own
// token, on a database whose facts cannot be read (SQLite has no catalog): the answer is ready
// null, with no error, which is neither ready nor not ready. A resolver that turned "no answer"
// into false, or into an error, would fail here. The true and false answers, and the SEAM_BUSY and
// SEAM_TIMEOUT refusals, are asserted on the wire against PostgreSQL in internal/intentseam.
func TestReadinessNoAnswerIsNullOnTheWire(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	controltest.Tables(t, db)
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatalf("register tenant scoping: %v", err)
	}
	api := model.NewApi(&rdb.RdbManager{Database: db})
	if api.IntentSeam == nil {
		t.Fatal("the Api has no seam; the readiness question would be refused, not answered")
	}
	ctx := core.WithTenant(context.Background(), "acme")
	ctx = auth.WithClaims(ctx, seamClaims("automation", auth.TokenTypeService, auth.DeviceRead))
	ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)

	schema := gqlcore.MustParseSchema(SchemaContent, &SchemaResolver{})
	resp := schema.Exec(ctx, `query SeamReadiness { intentBulkChangeReadiness { ready } }`, "", nil)
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %v; want none (no answer is not a refusal)", resp.Errors)
	}
	data, err := json.Marshal(resp.Data)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), `{"intentBulkChangeReadiness":{"ready":null}}`; got != want {
		t.Fatalf("data = %s; want %s", got, want)
	}
}
