// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

// Run a purge pass synchronously inside Put. The reservation has committed,
// but the handler has neither advertised the token nor promoted the row.
type purgeAtPut struct {
	blob.Store
	before bool
	pass   func()
	ref    blob.Ref
}

func (s *purgeAtPut) Put(ctx context.Context, key blob.Key, body io.Reader, opts blob.PutOptions) (blob.Ref, error) {
	if s.before {
		s.pass()
	}
	ref, err := s.Store.Put(ctx, key, body, opts)
	s.ref = ref
	if !s.before && err == nil {
		s.pass()
	}
	return ref, err
}

func TestBuildingPicturePurgeDuringUpload(t *testing.T) {
	for _, order := range []string{"bytes before sweep", "bytes after sweep"} {
		t.Run(order, func(t *testing.T) {
			const victim, neighbour = "acme", "acme2"
			h, upload, _ := uploadFixture(t, false)
			ctx := core.WithSystemContext(t.Context())
			db := h.api.RDB.DB(ctx)
			store, err := blob.NewFilesystemStore(blob.Config{Directory: t.TempDir()}, h.storage.Instance)
			require.NoError(t, err)
			h.storage.Store = store

			// Same building token and source PNG. Keep a real READY picture and
			// a version in each tenant, as well as the victim's in-flight row.
			other := db.WithContext(core.WithTenant(t.Context(), neighbour))
			require.NoError(t, other.Create(&model.Building{Token: "hq", Draft: datatypes.JSON("{}")}).Error)
			var survivor model.BuildingPicture
			for _, tenant := range []string{victim, neighbour} {
				req := upload.Clone(t.Context())
				pictureLogin(t, h, req, tenant, false, string(auth.DeviceWrite))
				req.Body = io.NopCloser(bytes.NewReader(samplePNG(t)))
				w := putPicture(h, req)
				require.Equal(t, 200, w.Code, w.Body.String())
				var picture struct{ Token string }
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &picture))
				area := db.WithContext(core.WithTenant(t.Context(), tenant))
				var row model.BuildingPicture
				require.NoError(t, area.Where("token = ?", picture.Token).Take(&row).Error)
				require.Equal(t, "READY", row.Status)
				require.NoError(t, area.Create(&model.BuildingVersion{
					BuildingId: row.BuildingId, Version: 1, PublishedBy: "a@b.c",
					Document: datatypes.JSON(`{"floors":[{"backdrop":{"pictureToken":"` + row.Token + `"}}]}`),
				}).Error)
				if tenant == neighbour {
					survivor = row
				}
			}

			// Use a different digest to avoid a deduplicated repair Put.
			raw := rgbaPNG(t, 2, 2, 2, 8, 0)
			pictureLogin(t, h, upload, victim, false, string(auth.DeviceWrite))
			upload.Body = io.NopCloser(bytes.NewReader(raw))
			upload.ContentLength = int64(len(raw))
			upload.URL.Path = fmt.Sprintf("/buildings/hq/pictures/%x", sha256.Sum256(raw))
			epoch := time.Now().UTC()
			plan := &tenantpurge.Plan{}
			for _, table := range []string{"building_picture_deletions", "building_pictures", "building_versions", "buildings"} {
				plan.Entries = append(plan.Entries, tenantpurge.Entry{
					Table: tenantpurge.Table{Schema: "main", Name: table}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
				})
			}
			intercept := &purgeAtPut{Store: store, before: order == "bytes after sweep"}
			intercept.pass = func() {
				var pending model.BuildingPicture
				require.NoError(t, db.Where("tenant_id = ? AND status = 'PENDING'", victim).Take(&pending).Error)
				require.NoError(t, db.Create(&rdb.PurgedTenant{Token: victim, Epoch: epoch, PlantedAt: epoch}).Error)
				res, err := tenantpurge.Sweep(ctx, db, plan, victim, epoch, nil)
				require.NoError(t, err)
				require.True(t, res.Complete())
				require.EqualValues(t, 4, res.Rows)
				_, err = store.DeleteTenant(ctx, victim)
				require.NoError(t, err)
			}
			h.storage.Store = intercept
			w := putPicture(h, upload)
			require.NotEmpty(t, intercept.ref.Key, "the object write must have landed")
			require.Contains(t, []int{403, 404}, w.Code, w.Body.String())

			// The first pass may miss the late Put. Repeat like the purge
			// coordinator, then demand a quiet pass before declaring success.
			_, err = store.DeleteTenant(ctx, victim)
			require.NoError(t, err)
			_, err = store.Stat(ctx, intercept.ref)
			require.ErrorIs(t, err, blob.ErrNotFound)
			n, err := store.DeleteTenant(ctx, victim)
			require.NoError(t, err)
			require.Zero(t, n)
			left, err := tenantpurge.Residue(ctx, db, plan, victim, epoch)
			require.NoError(t, err)
			require.Zero(t, left.Rows)

			var pictures []model.BuildingPicture
			require.NoError(t, other.Find(&pictures).Error)
			require.Equal(t, []model.BuildingPicture{survivor}, pictures)
			var version model.BuildingVersion
			require.NoError(t, other.Where("building_id = ? AND version = 1", survivor.BuildingId).Take(&version).Error)
			require.Contains(t, string(version.Document), survivor.Token)
			get := httptest.NewRequest("GET", "/buildings/hq/pictures/"+survivor.Token, nil)
			pictureLogin(t, h, get, neighbour, false, string(auth.DeviceRead), string(auth.LocationInstalledRead))
			got := (&pictureRead{Handler: h, r: get}).get()
			require.Equal(t, 200, got.Code, "acme2 picture after acme purge: %s", got.Body.String())
			want, err := CheckPNG(bytes.NewReader(samplePNG(t)))
			require.NoError(t, err)
			require.Equal(t, want.Bytes, got.Body.Bytes())
		})
	}
}
