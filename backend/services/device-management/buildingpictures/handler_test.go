// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package buildingpictures

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/auth/authtest"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

type captureStore struct {
	blob.Store
	data []byte
}

func (s *captureStore) Put(_ context.Context, key blob.Key, r io.Reader, opts blob.PutOptions) (blob.Ref, error) {
	var err error
	s.data, err = io.ReadAll(r)
	return blob.Ref{Backend: "filesystem", Key: "inst/" + key.Tenant + "/" + key.Purpose + "/" + key.ID}, err
}

func uploadFixture(t *testing.T, scoped bool) (*Handler, *http.Request, *captureStore) {
	t.Helper()
	db := putest.NewSQLiteDB(t, &model.Building{}, &model.BuildingPicture{})
	ctx := core.WithTenant(t.Context(), "acme")
	require.NoError(t, db.WithContext(ctx).Create(&model.Building{Token: "hq", Draft: datatypes.JSON("{}")}).Error)
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "https://as.example.com", time.Hour, time.Hour)
	rights := []string{string(auth.DeviceWrite)}
	token, err := issuer.IssueTenantAccess("acme", "a@b.c", nil, rights, false, "j")
	require.NoError(t, err)
	if scoped {
		scope, err := auth.NewScope([]string{"customer:west"})
		require.NoError(t, err)
		token, err = issuer.IssueScopedTenantAccess("acme", "a@b.c", nil, rights, scope, "s")
		require.NoError(t, err)
	}
	store := &captureStore{}
	h := New(model.NewApi(&rdb.RdbManager{Database: db}), func() *auth.Validator { return auth.NewValidator(&key.PublicKey) }, nil,
		true, model.PictureStorage{Store: store, Instance: "inst", Backend: "filesystem", Deleted: func(string) bool { return false }},
		func(context.Context) bool { return true })
	body := samplePNG(t)
	r := httptest.NewRequest("PUT", fmt.Sprintf("/buildings/hq/pictures/%x", sha256.Sum256(body)), bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token.Token)
	return h, r, store
}

func putPicture(h *Handler, r *http.Request) *httptest.ResponseRecorder {
	mux := http.NewServeMux()
	mux.Handle(Path, h)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestPictureBearer(t *testing.T) {
	authtest.RunBearerCases(t, auth.PlaneUpload, func(t *testing.T, c authtest.BearerCase) string {
		h := New(nil, func() *auth.Validator { return c.Validator }, func() *auth.PlanePolicy { return c.Policy },
			true, model.PictureStorage{}, nil)
		r := httptest.NewRequest("PUT", "/", strings.NewReader("pending"))
		r.Header.Set("Authorization", c.Header)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if c.Outcome == "valid" {
			require.Equal(t, 403, w.Code)
		} else {
			require.Equal(t, 401, w.Code)
		}
		return authtest.Response(w.Code, w.Header(), w.Body.String())
	})
}

func TestPictureScopeBeforeBody(t *testing.T) {
	h, r, _ := uploadFixture(t, true)
	body := bytes.NewReader(samplePNG(t))
	r.Body = io.NopCloser(body)
	require.Equal(t, 403, putPicture(h, r).Code)
	require.Equal(t, int(r.ContentLength), body.Len())
}

func TestPictureStreamLimit(t *testing.T) {
	h, r, _ := uploadFixture(t, false)
	body := strings.NewReader(strings.Repeat("x", MaxBytes+50))
	r.ContentLength = -1
	r.Body = io.NopCloser(body)
	require.Equal(t, 413, putPicture(h, r).Code)
	require.Equal(t, 49, body.Len())
}

func TestPictureAdmission(t *testing.T) {
	h, r, store := uploadFixture(t, false)
	body := bytes.NewReader(samplePNG(t))
	r.Body = io.NopCloser(body)
	n := r.ContentLength
	r.ContentLength = MaxBytes + 1
	require.Equal(t, 413, putPicture(h, r).Code)
	r.ContentLength = n
	h.storage.Deleted = func(string) bool { return true }
	require.Equal(t, 403, putPicture(h, r).Code)
	h.storage.Deleted = func(string) bool { return false }
	h.confirm = nil
	require.Equal(t, 503, putPicture(h, r).Code)
	h.confirm = func(context.Context) bool { return true }
	r.URL.Path = strings.Replace(r.URL.Path, "/hq/", "/missing/", 1)
	require.Equal(t, 404, putPicture(h, r).Code)
	r.URL.Path = strings.Replace(r.URL.Path, "/missing/", "/hq/", 1)
	checkSlot <- struct{}{}
	defer func() { <-checkSlot }()
	w := putPicture(h, r)
	require.Equal(t, 503, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	require.Equal(t, int(n), body.Len())
	require.Empty(t, store.data)
}

func TestPicturePut(t *testing.T) {
	h, r, store := uploadFixture(t, false)
	path := r.URL.Path
	r.Body = io.NopCloser(strings.NewReader("invalid"))
	require.Equal(t, 422, putPicture(h, r).Code)
	r.Body = io.NopCloser(bytes.NewReader(samplePNG(t)))
	r.URL.Path = path[:len(path)-64] + strings.Repeat("0", 64)
	require.Equal(t, 422, putPicture(h, r).Code)
	require.Empty(t, store.data)
	r.URL.Path = path
	raw := samplePNG(t)
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength--
	require.Equal(t, 400, putPicture(h, r).Code)
	r.ContentLength++
	r.Body = io.NopCloser(bytes.NewReader(raw))
	w := putPicture(h, r)
	require.Equal(t, 200, w.Code, w.Body.String())
	pic, err := CheckPNG(bytes.NewReader(raw))
	require.NoError(t, err)
	require.Equal(t, pic.Bytes, store.data)
	require.Contains(t, w.Body.String(), pic.SHA256)
	require.NotContains(t, w.Body.String(), "blob://")
}
