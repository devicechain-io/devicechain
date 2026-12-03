// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package intentseam_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	dmgraphql "github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/internal/intentseam"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/intent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestExplicitIntentObservationBoundOnPostgres(t *testing.T) {
	const cap = 25_000
	api := newSeamApi(t)
	f := newFleet(t, api, "intent-compat-digest")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	seedMany(f, "big", cap+1, "40")
	version := f.group("big", `attr["zone"] == "big"`)
	target := model.IntentSeamTarget{GroupToken: "big", Version: version}
	_, err := api.IntentSeam.DigestBounded(f.ctx, api.RDB.DB(f.ctx), target, "dim", 100_001)
	require.ErrorContains(t, err, "observationBound")

	assertTooLarge := func(d *intentseam.DigestAnswer) {
		t.Helper()
		require.True(t, d.Rejected)
		require.Equal(t, intentseam.CodeTargetTooLarge, d.Code)
		require.Zero(t, d.MemberCount)
		require.Empty(t, d.Digest)
	}
	legacy, err := api.ConfigurationKeyStateDigest(f.ctx, target, "dim")
	require.NoError(t, err)
	assertTooLarge(legacy)
	tooLarge, err := api.IntentSeam.DigestBounded(f.ctx, api.RDB.DB(f.ctx), target, "dim", cap)
	require.NoError(t, err)
	assertTooLarge(tooLarge)

	f.exec(`UPDATE devices SET deleted_at = now() WHERE tenant_id = ? AND token = 'big-1'`, f.tenant)
	atCap, err := api.IntentSeam.DigestBounded(f.ctx, api.RDB.DB(f.ctx), target, "dim", cap)
	require.NoError(t, err)
	require.False(t, atCap.Rejected)
	require.EqualValues(t, cap, atCap.MemberCount)
	rows, _ := f.walk("big", version, "dim", intentseam.MaxPageRows)
	require.Len(t, rows, cap)
	require.Equal(t, rehash(t, rows), atCap.Digest)
}

func TestOnlySharedIntentMemberBeyondBothLegacyPrefixesOnPostgres(t *testing.T) {
	api := newSeamApi(t)
	f := newFleet(t, api, "intent-compat-overlap")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	seedMany(f, "left", 10_000, "40")
	seedMany(f, "right", 10_000, "40")
	f.device("shared", "t")
	f.attr("shared", "zone", "STRING", "shared")
	analyze(f)
	left := f.group("left", `attr["zone"] == "left" || attr["zone"] == "shared"`)
	right := f.group("right", `attr["zone"] == "right" || attr["zone"] == "shared"`)
	a := model.IntentSeamTarget{GroupToken: "left", Version: left}
	b := model.IntentSeamTarget{GroupToken: "right", Version: right}
	for _, target := range []model.IntentSeamTarget{a, b} {
		rows, _ := f.walk(target.GroupToken, target.Version, "dim", intentseam.MaxPageRows)
		require.Len(t, rows, 10_001)
		require.Equal(t, "shared", rows[10_000].Token)
	}
	got, err := api.GroupTargetsIntersect(f.ctx, a, b)
	require.NoError(t, err)
	require.False(t, got.Rejected)
	require.True(t, got.Intersects)
}

// TestChangedCompatibilityEvaluationOnPostgres drives the real Automation evaluator
// against Device Management's served GraphQL resolvers. Build the other module's
// integration test binary first and pass its absolute path in DC_IT_INTENT_AUTOMATION_TEST.
func TestChangedCompatibilityEvaluationOnPostgres(t *testing.T) {
	binary := os.Getenv("DC_IT_INTENT_AUTOMATION_TEST")
	if binary == "" {
		t.Skip("set DC_IT_INTENT_AUTOMATION_TEST to the automation integration test binary")
	}
	require.True(t, filepath.IsAbs(binary), "DC_IT_INTENT_AUTOMATION_TEST must be an absolute path")
	_, err := os.Stat(binary)
	require.NoError(t, err)
	api := newSeamApi(t)
	f := newFleet(t, api, "intent-compat-e2e")
	f.profile("p", true, dimLong)
	f.deviceType("t", "p")
	seedMany(f, "large", intent.MaxCompatibleDevicesPerIntent, "40")
	seedMany(f, "spare", 1, "41")
	seedMany(f, "load", intent.MaxDevicesPerIntent, "40")
	large := f.group("large", `attr["zone"] == "large"`)
	load := f.group("load", `attr["zone"] == "load"`)

	var prefix, tail []int64
	db := api.RDB.DB(f.ctx)
	require.NoError(t, db.Model(&model.Device{}).Where("token LIKE 'large-%'").Order("id ASC").Pluck("id", &prefix).Error)
	require.NoError(t, db.Model(&model.Device{}).Where("token = 'spare-1'").Pluck("id", &tail).Error)
	require.Len(t, prefix, intent.MaxCompatibleDevicesPerIntent)
	require.Len(t, tail, 1)
	require.Greater(t, tail[0], prefix[len(prefix)-1])
	oldTail, newTail := prefix[len(prefix)-1], tail[0]

	schema := gqlcore.MustParseSchema(dmgraphql.SchemaContent, &dmgraphql.SchemaResolver{})
	claims := &auth.Claims{TokenType: auth.TokenTypeService, Tenant: f.tenant, Username: "automation",
		Authorities: []string{string(auth.DeviceRead)}}
	claims.Subject = "automation"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The test mint issues this token. The resolvers still run their service
		// and tenant checks, and every observation executes against Postgres.
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer seamtest-automation-wiring-test" ||
			r.Header.Get(auth.ServiceTenantHeader) != f.tenant {
			http.Error(w, "wrong fixture caller", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/swap" {
			err := api.RDB.Database.WithContext(r.Context()).Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SELECT set_config('devicechain.attr_protocol', '1', true)").Error; err != nil {
					return err
				}
				return tx.Exec(`UPDATE entity_attributes SET value = CASE
					WHEN entity_id = ? THEN 'spare' WHEN entity_id = ? THEN 'large' ELSE '41' END
					WHERE tenant_id = ? AND entity_type = 'device' AND scope = 'SHARED'
					AND ((attr_key = 'zone' AND entity_id IN (?, ?))
					OR (attr_key = 'dim' AND entity_id = (SELECT id FROM devices WHERE tenant_id = ? AND token = 'load-1')))`,
					oldTail, newTail, f.tenant, oldTail, newTail, f.tenant).Error
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{"data":{"swapped":true}}`))
			return
		}
		var request struct {
			Query         string
			OperationName string
			Variables     map[string]any
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ctx := auth.WithClaims(core.WithTenant(r.Context(), f.tenant), claims)
		ctx = context.WithValue(ctx, gqlcore.ContextApiKey, api)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(schema.Exec(ctx, request.Query, request.OperationName, request.Variables))
	}))
	defer server.Close()

	// Run ordinary device reads beside both evaluating workers through their
	// initial and changed walks. This uses the same read path as the cost gate.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	readDone := make(chan error, 1)
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				readDone <- nil
				return
			case <-tick.C:
				found, err := api.DevicesByToken(f.ctx, []string{"large-1"})
				if err != nil || len(found) != 1 {
					readDone <- fmt.Errorf("ordinary device read found %d devices: %v", len(found), err)
					return
				}
			}
		}
	}()
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestCompatibilityEvaluationWorker$", "-test.v", "-test.timeout=9m")
	cmd.Env = append(os.Environ(), "DC_IT_INTENT_DM_URL="+server.URL, "DC_IT_INTENT_TENANT="+f.tenant,
		fmt.Sprintf("DC_IT_INTENT_FIXTURE=%d,%d,%d,%d,%d", large, load, prefix[0], oldTail, newTail))
	out, err := cmd.CombinedOutput()
	cancel()
	require.NoError(t, <-readDone)
	t.Logf("Automation evaluator:\n%s", out)
	require.NoError(t, err)
	require.Contains(t, string(out), "--- PASS: TestCompatibilityEvaluationWorker")
}
