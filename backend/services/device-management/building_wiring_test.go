// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	dmconfig "github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
	dmtest "github.com/devicechain-io/dc-device-management/test"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestWriterCensusStartup(t *testing.T) {
	host, port := startEmbeddedNats(t)
	db := putest.NewSQLiteDB(t, evictionTables()...)
	for _, tc := range []struct {
		name, buildings, bulk string
	}{
		{"defaults", "", ""},
		{"buildings alone", "true", "false"},
		{"bulk alone", "false", "true"},
		{"both", "true", "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(model.EnvBuildingsPreview, tc.buildings)
			t.Setenv(model.EnvSnapshotScalePreview, tc.bulk)
			nmgr := startNatsManager(t, host, port, fmt.Sprintf("writers%d", time.Now().UnixNano()))
			api, _, err := buildApis(nmgr, &rdb.RdbManager{Database: db}, dmtest.DeviceSecretKey(), dmtest.EnrollmentKeys(), dmconfig.NewDeviceManagementConfiguration())
			require.NoError(t, err)
			require.Equal(t, tc.buildings == "true" || tc.bulk == "true", api.WriterCensusEnabled())
			require.Equal(t, tc.bulk == "true", api.SnapshotScalePreview(), "bulk changes require their own switch")
			require.False(t, api.SnapshotCapabilities().StartActivated)
			require.False(t, api.FleetScalePacing())
		})
	}
}

func TestBuildingsPreviewInvalidStopsStartup(t *testing.T) {
	host, port := startEmbeddedNats(t)
	db := putest.NewSQLiteDB(t, evictionTables()...)
	for _, tc := range []struct{ preview, writes, v3, invalid string }{
		{"true", "true", "true", ""},
		{"yes", "", "", "DC_BUILDINGS_PREVIEW"},
		{"false", "yes", "", "DC_BUILDINGS_V2_WRITES"},
		{"false", "", "yes", "DC_BUILDINGS_V3_WRITES"},
	} {
		t.Setenv("DC_BUILDINGS_PREVIEW", tc.preview)
		t.Setenv("DC_BUILDINGS_V2_WRITES", tc.writes)
		t.Setenv("DC_BUILDINGS_V3_WRITES", tc.v3)
		nmgr := startNatsManager(t, host, port, fmt.Sprintf("buildings%d", time.Now().UnixNano()))
		_, _, err := buildApis(nmgr, &rdb.RdbManager{Database: db}, dmtest.DeviceSecretKey(), dmtest.EnrollmentKeys(), dmconfig.NewDeviceManagementConfiguration())
		if tc.invalid == "" {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, tc.invalid+" must be true or false")
		}
	}
}

func TestBuildingPicturesPreviewOff(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "false")
	ms := &core.Microservice{InstanceId: "inst", Readiness: core.NewReadinessGate()}
	dir := filepath.Join(t.TempDir(), "unmounted")
	ms.InstanceConfiguration.Infrastructure.Blob = config.BlobConfiguration{Backend: blob.BackendFilesystem, Directory: dir}
	wireBuildingPictures(t.Context(), &model.Api{}, ms)
	require.NoDirExists(t, dir)
	previous := provisioningTenantGate
	t.Cleanup(func() { provisioningTenantGate = previous })
	provisioningTenantGate = func(config.InfrastructureConfiguration) func(string) bool {
		return func(string) bool { return false }
	}
	api := &model.Api{}
	ms.InstanceConfiguration.Infrastructure.Blob.Directory = t.TempDir()
	wireBuildingPictures(t.Context(), api, ms)
	require.NotNil(t, api.BuildingPictureStorage.Store)
	for _, method := range []string{"GET", "PUT"} {
		r := httptest.NewRequest(method, "/buildings/hq/pictures/pic", nil)
		_, pattern := ms.Mux().Handler(r)
		require.Empty(t, pattern)
		w := httptest.NewRecorder()
		ms.Mux().ServeHTTP(w, r)
		require.Equal(t, 404, w.Code)
	}
}

func TestBuildingPicturesNoStore(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	for _, cfg := range []config.BlobConfiguration{
		{Backend: blob.BackendFilesystem},
		{Backend: blob.BackendFilesystem, Directory: filepath.Join(t.TempDir(), "absent")},
		{Backend: blob.BackendS3},
	} {
		ms := &core.Microservice{InstanceId: "inst", Readiness: core.NewReadinessGate()}
		ms.InstanceConfiguration.Infrastructure.Blob = cfg
		wireBuildingPictures(t.Context(), &model.Api{}, ms)
		for _, method := range []string{"PUT", "GET"} {
			w := httptest.NewRecorder()
			ms.Mux().ServeHTTP(w, httptest.NewRequest(method, "/buildings/hq/pictures/pic", nil))
			require.Equal(t, 503, w.Code, "%s %v", method, cfg)
			require.Contains(t, w.Body.String(), "picture storage unavailable")
		}
	}
}

func TestBuildingPicturesSharedStore(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	dir := t.TempDir()
	ms := &core.Microservice{InstanceId: "inst", Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Blob.Directory = dir
	db := putest.NewSQLiteDB(t, &model.Building{}, &model.BuildingPicture{})
	require.NoError(t, schema.NewBuildingPictureDeletionsSchema().Migrate(db.WithContext(core.WithSystemContext(t.Context()))))
	api := model.NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(t.Context(), "acme")
	require.NoError(t, db.WithContext(ctx).Create(&model.Building{Token: "hq", Draft: datatypes.JSON("{}")}).Error)
	store, err := blob.New(ctx, blob.Config{Directory: dir}, "inst")
	require.NoError(t, err)
	deleted := false
	previous := provisioningTenantGate
	t.Cleanup(func() { provisioningTenantGate = previous })
	provisioningTenantGate = func(config.InfrastructureConfiguration) func(string) bool {
		return func(string) bool { return deleted }
	}
	dst, err := api.PictureTarget(ctx, "hq", model.PictureStorage{Store: store, Backend: blob.BackendFilesystem,
		Instance: "inst", Deleted: func(string) bool { return false }})
	require.NoError(t, err)
	data := []byte("picture")
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	pic, err := dst.Save(model.BuildingPicture{SHA256: sum, WidthPx: 1, HeightPx: 1, CreatedBy: "alice"}, data)
	require.NoError(t, err)

	checked := false
	api.EnableBuildingCensus("self", func(context.Context) ([]model.SnapshotScalePod, error) {
		checked = true
		return nil, nil
	})
	wireBuildingPictures(ctx, api, ms)
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	token, err := auth.NewIssuer(key, "https://as.example.com", time.Hour, time.Hour).IssueTenantAccess(
		"acme", "alice", nil, []string{string(auth.DeviceWrite), string(auth.DeviceRead), string(auth.LocationInstalledRead)}, false, "j")
	require.NoError(t, err)
	request := func(method, id string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/buildings/hq/pictures/"+id, nil)
		r.Header.Set("Authorization", "Bearer "+token.Token)
		w := httptest.NewRecorder()
		ms.Mux().ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 401, request("GET", pic.Token).Code)
	ms.Readiness.MarkReady(auth.NewValidator(&key.PublicKey))
	w := request("GET", pic.Token)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, data, w.Body.Bytes())
	deleted = true
	require.Equal(t, 403, request("GET", pic.Token).Code)
	deleted = false
	w = request("PUT", sum)
	require.True(t, checked, "upload must consult the writer census")
	require.Equal(t, 503, w.Code)
	require.Contains(t, w.Body.String(), "picture uploads unavailable")
}
