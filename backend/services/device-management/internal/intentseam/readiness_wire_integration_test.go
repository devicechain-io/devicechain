// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	dmgraphql "github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

// The readiness question executed through the served schema under the automation area's own
// service token, so the answer and every refusal are asserted where the automation area reads
// them: on the wire. A resolver that answered a constant, dropped the answer or lost a refusal's
// code would leave every model test green.

const readinessDoc = `query SeamReadiness { intentBulkChangeReadiness { ready } }`

type wireError struct {
	Message    string         `json:"message"`
	Path       []any          `json:"path"`
	Extensions map[string]any `json:"extensions"`
}

// readinessOnTheWire executes the readiness query for f's tenant against api, as the automation
// service, and returns the response's data and errors as they would be serialized.
func readinessOnTheWire(t *testing.T, api *model.Api, f *fleet) (string, []wireError) {
	t.Helper()
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: f.tenant, Username: "automation",
		Authorities: []string{string(auth.DeviceRead)}}
	claims.Subject = "automation"
	ctx := context.WithValue(auth.WithClaims(f.ctx, claims), gqlcore.ContextApiKey, api)
	schema := gqlcore.MustParseSchema(dmgraphql.SchemaContent, &dmgraphql.SchemaResolver{})
	resp := schema.Exec(ctx, readinessDoc, "", nil)
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatalf("serialize the response: %v", err)
	}
	var wire struct {
		Data   json.RawMessage `json:"data"`
		Errors []wireError     `json:"errors"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("read back %s: %v", raw, err)
	}
	return string(wire.Data), wire.Errors
}

// requireRefusal asserts the response is exactly one refusal of the readiness field carrying code,
// with no answer: the field is non-null, so a refused field nulls the whole data.
func requireRefusal(t *testing.T, data string, errs []wireError, code string) {
	t.Helper()
	if data != "null" {
		t.Errorf("data = %s; want null (no answer)", data)
	}
	if len(errs) != 1 {
		t.Fatalf("errors = %+v; want exactly one", errs)
	}
	if got := errs[0].Extensions["code"]; got != code {
		t.Errorf("extensions.code = %v; want %s (%+v)", got, code, errs[0])
	}
	if len(errs[0].Path) != 1 || errs[0].Path[0] != "intentBulkChangeReadiness" {
		t.Errorf("path = %v; want [intentBulkChangeReadiness]", errs[0].Path)
	}
}

// An answered true and an answered false arrive as exactly that, with no error.
func TestReadinessAnswersOnTheWire(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "ready-wire")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	f.device("lamp", "t", "dim", "LONG", "40")

	data, errs := readinessOnTheWire(t, api, f)
	if len(errs) != 0 || data != `{"intentBulkChangeReadiness":{"ready":true}}` {
		t.Fatalf("a ready tenant on the wire = %s %+v; want ready true and no error", data, errs)
	}

	f.exec(`DELETE FROM devices WHERE tenant_id = ? AND token = ?`, f.tenant, "lamp")
	data, errs = readinessOnTheWire(t, api, f)
	if len(errs) != 0 || data != `{"intentBulkChangeReadiness":{"ready":false}}` {
		t.Fatalf("a tenant holding an orphan on the wire = %s %+v; want ready false and no error", data, errs)
	}
}

// With every statement slot of the seam held, the readiness question is refused SEAM_BUSY on the
// wire, not queued and not answered: readiness shares the one limiter with the other statements.
func TestReadinessIsRefusedSeamBusyOnTheWire(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "ready-busy")
	s := intentseam.NewWithBudgets(50*time.Millisecond, nil, 0)
	hold, entered := make(chan struct{}), make(chan struct{}, intentseam.MaxConcurrentStatements)
	intentseam.SetHeldHook(s, func(string) { entered <- struct{}{}; <-hold })
	busy := model.NewApi(seamManager(t))
	busy.IntentSeam = s

	held := make(chan error, intentseam.MaxConcurrentStatements)
	for range intentseam.MaxConcurrentStatements {
		go func() { _, err := busy.IntentBulkChangeReadiness(f.ctx); held <- err }()
	}
	released := false
	release := func() {
		if !released {
			released = true
			close(hold)
		}
	}
	t.Cleanup(release)
	for range intentseam.MaxConcurrentStatements {
		select {
		case <-entered:
		case <-time.After(30 * time.Second):
			t.Fatal("the seam's slots were never all held")
		}
	}

	data, errs := readinessOnTheWire(t, busy, f)
	requireRefusal(t, data, errs, intentseam.CodeSeamBusy)

	release()
	for range intentseam.MaxConcurrentStatements {
		if err := <-held; err != nil {
			t.Errorf("a held readiness statement failed: %v", err)
		}
	}
}

// A readiness statement held past its budget is refused SEAM_TIMEOUT on the wire, never answered.
func TestReadinessIsRefusedSeamTimeoutOnTheWire(t *testing.T) {
	f := newFleet(t, newSeamApi(t), "ready-wire-timeout")
	slow := model.NewApi(seamManager(t))
	slow.IntentSeam = intentseam.NewWithBudgets(intentseam.BusyWait, map[string]time.Duration{intentseam.OpReadiness: 300 * time.Millisecond}, 0)

	pool, err := seamManager(t).Database.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx, err := conn.BeginTx(context.Background(), &sql.TxOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`LOCK TABLE "device-management".entity_attributes IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	data, errs := readinessOnTheWire(t, slow, f)
	requireRefusal(t, data, errs, intentseam.CodeSeamTimeout)
}
