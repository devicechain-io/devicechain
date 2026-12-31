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
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

type pictureSource struct {
	*captureStore
	size  int64
	opens int
}

func (s *pictureSource) Open(ctx context.Context, ref blob.Ref) (io.ReadCloser, blob.Info, error) {
	s.opens++
	if _, ok := ctx.Deadline(); !ok {
		return nil, blob.Info{}, context.DeadlineExceeded
	}
	return io.NopCloser(bytes.NewReader(s.data)), blob.Info{Size: s.size, Key: ref.Key}, nil
}

type pictureRead struct {
	*Handler
	*pictureSource
	r    *http.Request
	etag string
}

func readFixture(t *testing.T) *pictureRead {
	t.Helper()
	h, put, store := uploadFixture(t, false)
	w := putPicture(h, put)
	require.Equal(t, 200, w.Code, w.Body.String())
	var p struct{ Token string }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &p))
	src := &pictureSource{captureStore: store, size: int64(len(store.data))}
	h.storage.Store, h.confirm = src, nil
	r := httptest.NewRequest("GET", "/buildings/hq/pictures/"+p.Token, nil)
	f := &pictureRead{h, src, r, fmt.Sprintf(`"%x"`, sha256.Sum256(store.data))}
	pictureLogin(t, f.Handler, f.r, "acme", false, string(auth.DeviceRead), string(auth.LocationInstalledRead))
	return f
}

func (f *pictureRead) get() *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.Handle(ReadPath, http.HandlerFunc(f.Read))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, f.r)
	return w
}

func TestPictureRead(t *testing.T) {
	f := readFixture(t)
	w := f.get()
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, f.data, w.Body.Bytes())
	require.Equal(t, strconv.Itoa(len(f.data)), w.Header().Get("Content-Length"))
	require.Equal(t, "image/png", w.Header().Get("Content-Type"))
	require.Equal(t, "nosniff", w.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "private, no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, f.etag, w.Header().Get("ETag"))
	f.r.Header.Set("If-None-Match", `"other"`)
	require.Equal(t, 200, f.get().Code)
	for _, match := range []string{f.etag, `"old", W/` + f.etag, "*"} {
		f.r.Header.Set("If-None-Match", match)
		w = f.get()
		require.Equal(t, 304, w.Code)
		require.Empty(t, w.Body.Bytes())
		require.Equal(t, f.etag, w.Header().Get("ETag"))
	}
}

func TestPictureOtherBuilding(t *testing.T) {
	f := readFixture(t)
	db := f.api.RDB.DB(core.WithTenant(t.Context(), "acme"))
	require.NoError(t, db.Create(&model.Building{Token: "west", Draft: datatypes.JSON("{}")}).Error)
	f.r.URL.Path = strings.Replace(f.r.URL.Path, "/hq/", "/west/", 1)
	require.Equal(t, 404, f.get().Code)
	require.Zero(t, f.opens)
}

func TestPicturePending(t *testing.T) {
	f := readFixture(t)
	db := f.api.RDB.DB(core.WithTenant(t.Context(), "acme"))
	require.NoError(t, db.Model(&model.BuildingPicture{}).Where("status = 'READY'").
		Updates(map[string]any{"status": "PENDING", "lease_until": time.Now().Add(time.Minute)}).Error)
	require.Equal(t, 404, f.get().Code)
	require.Zero(t, f.opens)
}

func TestPictureNeedsInstalledPosition(t *testing.T) {
	f := readFixture(t)
	pictureLogin(t, f.Handler, f.r, "acme", false, string(auth.DeviceRead))
	require.Equal(t, 403, f.get().Code)
	f.r.Header.Set("If-None-Match", f.etag)
	require.Equal(t, 403, f.get().Code)
	require.Zero(t, f.opens)
	f.r.URL.Path = "/buildings/missing/pictures/missing"
	require.Equal(t, 403, f.get().Code)
}

func TestPictureAccessBefore304(t *testing.T) {
	f := readFixture(t)
	f.r.Header.Set("If-None-Match", f.etag)
	require.Equal(t, 304, f.get().Code)
	pictureLogin(t, f.Handler, f.r, "acme", true, string(auth.DeviceRead), string(auth.LocationInstalledRead))
	require.Equal(t, 403, f.get().Code)
	pictureLogin(t, f.Handler, f.r, "acme", false, string(auth.LocationInstalledRead))
	require.Equal(t, 403, f.get().Code)
	pictureLogin(t, f.Handler, f.r, "other", false, string(auth.DeviceRead), string(auth.LocationInstalledRead))
	db := f.api.RDB.DB(core.WithTenant(t.Context(), "other"))
	require.NoError(t, db.Create(&model.Building{Token: "hq", Draft: datatypes.JSON("{}")}).Error)
	require.Equal(t, 404, f.get().Code)
	f.r.Header.Del("Authorization")
	require.Equal(t, 401, f.get().Code)
	f.preview = false
	require.Equal(t, 404, f.get().Code)
}

func TestPictureForeignRef(t *testing.T) {
	f := readFixture(t)
	db := f.api.RDB.DB(core.WithTenant(t.Context(), "acme"))
	require.NoError(t, db.Model(&model.BuildingPicture{}).Where("status = 'READY'").
		Update("object_ref", "blob://filesystem/inst/other/building-plan/foreign.png").Error)
	require.Equal(t, 503, f.get().Code)
	require.Zero(t, f.opens)
}

func TestPictureShortObject(t *testing.T) {
	f := readFixture(t)
	f.data = f.data[:len(f.data)-1]
	require.PanicsWithValue(t, http.ErrAbortHandler, func() { f.get() })
	f.size--
	require.Equal(t, 503, f.get().Code)
}

func TestPictureWrongObject(t *testing.T) {
	f := readFixture(t)
	f.data[0] ^= 1
	require.PanicsWithValue(t, http.ErrAbortHandler, func() { f.get() })
	f.data[0] ^= 1
	f.data = append(f.data, 0)
	require.PanicsWithValue(t, http.ErrAbortHandler, func() { f.get() })
}

func TestPictureReadSlots(t *testing.T) {
	f := readFixture(t)
	whole := f.data
	f.data = whole[:len(whole)-1]
	for range cap(readSlots) + 1 { // each aborted transfer gives its slot back
		require.PanicsWithValue(t, http.ErrAbortHandler, func() { f.get() })
	}
	f.data = whole
	require.Equal(t, 200, f.get().Code)

	for range cap(readSlots) {
		readSlots <- struct{}{}
		defer func() { <-readSlots }()
	}
	opens := f.opens
	f.r.URL.Path = "/buildings/missing/pictures/missing" // busy is answered before any lookup
	w := f.get()
	require.Equal(t, 503, w.Code)
	require.Equal(t, "5", w.Header().Get("Retry-After"))
	require.Equal(t, opens, f.opens)
	pictureLogin(t, f.Handler, f.r, "acme", false, string(auth.DeviceRead))
	require.Equal(t, 403, f.get().Code)
}
