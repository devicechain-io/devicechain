// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestProductionEvidenceRefusesActiveTenantWithPurgeFence(t *testing.T) {
	const (
		area   = "device-management"
		tenant = "tenant-a"
		token  = "change-1"
		code   = "EVIDENCE_UNAVAILABLE"
	)
	t.Setenv(evidenceexport.SpoolDirEnv, t.TempDir())
	t.Setenv(evidenceexport.SpoolBytesEnv, strconv.Itoa(evidenceexport.MinSpoolBytes))

	um := http.NewServeMux()
	um.HandleFunc(auth.ServiceTokenPath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "fixture-service-token", ExpiresAt: time.Now().Add(time.Hour).Unix()})
	})
	um.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":{"tenantGovernance":{"purgeState":"active"}}}`))
	})
	peer := httptest.NewServer(um)
	t.Cleanup(peer.Close)
	addr := peer.Listener.Addr().(*net.TCPAddr)
	var infra config.InfrastructureConfiguration
	infra.UserManagement = config.UserManagementConfiguration{
		Hostname: addr.IP.String(), Port: uint32(addr.Port), InternalPort: uint32(addr.Port),
	}
	infra.ServiceAuth.Secret = "fixture-service-secret"
	infra.Secrets.RootKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))

	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	controltest.Tables(t, db)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, db.AutoMigrate(&rdb.PurgedTenant{}, &model.FleetOperation{}, &secrets.Secret{}))

	ctx := t.Context()
	now := time.Now().UTC()
	op := &model.FleetOperation{
		Token: token, Name: "Evidence fixture", Kind: model.FleetKindConfigSet, TargetKind: "DEVICE_LIST",
		DriverProtocol: 1, Dispatch: model.FleetDispatchDispatched, Evidence: model.FleetEvidenceOpen,
		CreatedAt: now,
	}
	require.NoError(t, db.WithContext(core.WithTenant(ctx, tenant)).Create(op).Error)
	var evidenceReads atomic.Int32
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:count_evidence_reads", func(tx *gorm.DB) {
		if tx.Statement.Table == op.TableName() {
			evidenceReads.Add(1)
		}
	}))

	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	gate := core.NewReadinessGate()
	policy, err := auth.NewPlanePolicy(config.TokenAudienceConfiguration{Enforcement: "enforce"}, area, nopRecorder{})
	require.NoError(t, err)
	gate.SetAudiencePolicy(policy)
	gate.MarkReady(auth.NewValidator(&key.PublicKey))

	oldMicroservice, oldRdbManager := Microservice, RdbManager
	t.Cleanup(func() { Microservice, RdbManager = oldMicroservice, oldRdbManager })
	Microservice = &core.Microservice{
		FunctionalArea: area, Readiness: gate,
		InstanceConfiguration: config.InstanceConfiguration{Infrastructure: infra},
	}
	RdbManager = &rdb.RdbManager{Database: db}
	api := &model.Api{RDB: RdbManager, PrincipalStanding: servedStanding{members: map[string]bool{tenant + "/alice": true}}}
	svc := wireEvidence(ctx, api, svcclient.NewPeers(infra, area), nil)
	mux := Microservice.Mux()
	mux.Handle("/graphql", gqlcore.NewHttpHandler(gqlcore.MustParseSchema(graphql.SchemaContent,
		&graphql.SchemaResolver{EvidenceExport: svc}), nil, gate))
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	s := &servedInstance{t: t, srv: server, key: key}
	bearer := s.access(tenant, "alice")
	route := evidenceexport.DownloadPath + "?token=" + token

	// Warm the real lifecycle cache, and prove both paths reach the source before any fence.
	status, out := s.graphQL("/graphql", bearer, metaQuery)
	require.Equal(t, http.StatusOK, status)
	data, _ := out["data"].(map[string]any)
	meta, _ := data["bulkChangeEvidenceExport"].(map[string]any)
	require.Equal(t, true, meta["ready"], "%v", out)
	require.EqualValues(t, 1, evidenceReads.Swap(0))
	// The SQLite fixture can do the lookup. Snapshot capture itself requires PostgreSQL.
	s.get(route, bearer)
	// The download reads the operation twice: once for what the caller must be allowed to read besides the
	// export (a firmware change names its artifact), once to stage the evidence.
	require.EqualValues(t, 2, evidenceReads.Swap(0))

	fence := &rdb.PurgedTenant{Token: tenant, Epoch: now, PlantedAt: now}
	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).Create(fence).Error)
	require.ErrorIs(t, rdb.CheckTenantFence(ctx, db, tenant), rdb.ErrTenantPurged)

	t.Run("GraphQL metadata", func(t *testing.T) {
		status, out := s.graphQL("/graphql", bearer, metaQuery)
		data, _ := out["data"].(map[string]any)
		if status != http.StatusOK || gqlErrors(out) != code || data["bulkChangeEvidenceExport"] != nil {
			t.Errorf("fenced metadata = %d %v, want %s with no metadata", status, out, code)
		}
		require.Zero(t, evidenceReads.Swap(0), "fenced metadata reached the source")
	})
	t.Run("HTTP download", func(t *testing.T) {
		resp, raw := s.get(route, bearer)
		if resp.StatusCode != http.StatusServiceUnavailable || strings.TrimSpace(string(raw)) != code {
			t.Errorf("fenced download = %d %q, want 503 %s", resp.StatusCode, raw, code)
		}
		require.Zero(t, evidenceReads.Swap(0), "fenced download reached the source")
	})
}
