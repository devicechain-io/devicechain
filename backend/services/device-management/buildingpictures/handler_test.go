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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/schema"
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
	data   []byte
	during func() // runs in the middle of a Put
}

func (s *captureStore) Put(_ context.Context, key blob.Key, r io.Reader, opts blob.PutOptions) (blob.Ref, error) {
	var err error
	s.data, err = io.ReadAll(r)
	if s.during != nil {
		s.during()
	}
	return blob.Ref{Backend: "filesystem", Key: "inst/" + key.Tenant + "/" + key.Purpose + "/" + key.ID}, err
}

func (s *captureStore) Stat(_ context.Context, ref blob.Ref) (blob.Info, error) {
	if s.data == nil {
		return blob.Info{}, blob.ErrNotFound
	}
	return blob.Info{Key: ref.Key, Size: int64(len(s.data))}, nil
}

func (s *captureStore) Delete(context.Context, blob.Ref) error {
	s.data = nil
	return nil
}

func uploadFixture(t *testing.T, scoped bool) (*Handler, *http.Request, *captureStore) {
	t.Helper()
	return tenantUpload(t, "acme", scoped)
}

func tenantUpload(t *testing.T, tenant string, scoped bool) (*Handler, *http.Request, *captureStore) {
	t.Helper()
	db := putest.NewSQLiteDB(t, &model.Building{}, &model.BuildingVersion{}, &model.BuildingPicture{})
	require.NoError(t, schema.NewBuildingPictureDeletionsSchema().Migrate(db.WithContext(core.WithSystemContext(t.Context()))))
	ctx := core.WithTenant(t.Context(), tenant)
	require.NoError(t, db.WithContext(ctx).Create(&model.Building{Token: "hq", Draft: datatypes.JSON("{}")}).Error)
	store := &captureStore{}
	h := New(model.NewApi(&rdb.RdbManager{Database: db}), nil, nil,
		true, model.PictureStorage{Store: store, Instance: "inst", Backend: "filesystem", Deleted: func(string) bool { return false }},
		func(context.Context) bool { return true })
	body := samplePNG(t)
	r := httptest.NewRequest("PUT", fmt.Sprintf("/buildings/hq/pictures/%x", sha256.Sum256(body)), bytes.NewReader(body))
	pictureLogin(t, h, r, tenant, scoped, string(auth.DeviceWrite))
	return h, r, store
}

func pictureLogin(t *testing.T, h *Handler, r *http.Request, tenant string, scoped bool, rights ...string) {
	t.Helper()
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	issuer := auth.NewIssuer(key, "https://as.example.com", time.Hour, time.Hour)
	token, err := issuer.IssueTenantAccess(tenant, "a@b.c", nil, rights, false, "j")
	require.NoError(t, err)
	if scoped {
		scope, err := auth.NewScope([]string{"customer:west"})
		require.NoError(t, err)
		token, err = issuer.IssueScopedTenantAccess(tenant, "a@b.c", nil, rights, scope, "s")
		require.NoError(t, err)
	}
	h.bearer.Verify = auth.AccessVerifier(func() *auth.Validator { return auth.NewValidator(&key.PublicKey) })
	r.Header.Set("Authorization", "Bearer "+token.Token)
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

func TestPictureNeedsPlacesOfDraft(t *testing.T) {
	for _, field := range []string{"equipment", "pipes"} {
		h, r, store := uploadFixture(t, false)
		db := h.api.RDB.DB(core.WithTenant(t.Context(), "acme"))
		draft := datatypes.JSON(`{"schemaVersion":3,"` + field + `":[{"key":"p1"}]}`)
		require.NoError(t, db.Model(&model.Building{}).Where("token = ?", "hq").Update("draft", draft).Error)
		body := bytes.NewReader(samplePNG(t))
		r.Body = io.NopCloser(body)
		require.Equal(t, 403, putPicture(h, r).Code)
		require.Equal(t, int(r.ContentLength), body.Len())
		require.Empty(t, store.data)
		var rows int64
		require.NoError(t, db.Model(&model.BuildingPicture{}).Count(&rows).Error)
		require.Zero(t, rows)

		pictureLogin(t, h, r, "acme", false, string(auth.DeviceWrite), string(auth.LocationInstalledRead))
		w := putPicture(h, r)
		require.Equal(t, 200, w.Code, w.Body.String())
	}
}

// callReader runs a step when the first byte is asked for.
type callReader struct {
	io.Reader
	step func()
}

func (r *callReader) Read(p []byte) (int, error) {
	if r.step != nil {
		r.step()
		r.step = nil
	}
	return r.Reader.Read(p)
}

func TestPictureDraftGainsPlaces(t *testing.T) {
	for _, during := range []string{"body", "put"} {
		t.Run(during, func(t *testing.T) {
			h, r, store := uploadFixture(t, false)
			db := h.api.RDB.DB(core.WithTenant(t.Context(), "acme"))
			saved := false
			save := func() {
				saved = true
				draft := datatypes.JSON(`{"schemaVersion":3,"equipment":[{"key":"p1"}]}`)
				require.NoError(t, db.Model(&model.Building{}).Where("token = ?", "hq").Update("draft", draft).Error)
			}
			if during == "body" {
				r.Body = io.NopCloser(&callReader{r.Body, save})
			} else {
				store.during = save
			}
			require.Equal(t, 403, putPicture(h, r).Code)
			require.True(t, saved)
			require.Empty(t, store.data)
			var rows int64
			require.NoError(t, db.Model(&model.BuildingPicture{}).Count(&rows).Error)
			require.Zero(t, rows)
		})
	}
}

func TestPictureForbiddenResponse(t *testing.T) {
	w := httptest.NewRecorder()
	fail(w, auth.ErrForbidden)
	require.Equal(t, 403, w.Code)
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
	for i := range maxUploads {
		other := fmt.Sprint("other-", i)
		require.True(t, uploads.enter(other))
		defer uploads.leave(other)
	}
	w := putPicture(h, r)
	require.Equal(t, 503, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	require.Equal(t, int(n), body.Len())
	require.Empty(t, store.data)
}

func TestPicturePut(t *testing.T) {
	h, r, store := uploadFixture(t, false)
	path := r.URL.Path
	junk := bytes.Repeat([]byte("x"), int(r.ContentLength))
	r.URL.Path = fmt.Sprintf("%s%x", path[:len(path)-64], sha256.Sum256(junk))
	r.Body = io.NopCloser(bytes.NewReader(junk))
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

	// A database-only restore keeps the token that the floor plan names.
	store.data = nil
	r.Body = io.NopCloser(bytes.NewReader(raw))
	retry := putPicture(h, r)
	require.Equal(t, 200, retry.Code)
	require.JSONEq(t, w.Body.String(), retry.Body.String())
	require.Equal(t, pic.Bytes, store.data)
}

// stalledBody sends nothing until released, and says when it is first read.
type stalledBody struct {
	io.Reader
	reading chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *stalledBody) Read(p []byte) (int, error) {
	b.once.Do(func() { close(b.reading) })
	<-b.release
	return b.Reader.Read(p)
}

func TestPictureStalledSender(t *testing.T) {
	slow, r, _ := tenantUpload(t, "slow", false)
	again := r.Clone(r.Context())
	again.Body = io.NopCloser(bytes.NewReader(samplePNG(t)))
	body := &stalledBody{Reader: bytes.NewReader(samplePNG(t)), reading: make(chan struct{}), release: make(chan struct{})}
	r.Body = io.NopCloser(body)
	done := make(chan int, 1)
	go func() { done <- putPicture(slow, r).Code }()
	<-body.reading
	checkWait = 100 * time.Millisecond
	defer func() { checkWait = 10 * time.Second }()

	other, r2, _ := tenantUpload(t, "other", false)
	w := putPicture(other, r2)
	require.Equal(t, 200, w.Code, w.Body.String())
	w = putPicture(slow, again)
	require.Equal(t, 503, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	close(body.release)
	require.Equal(t, 200, <-done)
	again.Body = io.NopCloser(bytes.NewReader(samplePNG(t)))
	require.Equal(t, 200, putPicture(slow, again).Code)
}

func TestPictureChecksDoNotOverlap(t *testing.T) {
	var running, most atomic.Int32
	check := func(r io.Reader) (Picture, error) {
		most.Store(max(most.Load(), running.Add(1)))
		time.Sleep(20 * time.Millisecond) // sleep-ok: gives an overlapping check time to start
		defer running.Add(-1)
		return CheckPNG(r)
	}
	codes := make(chan int, maxUploads)
	for i := range maxUploads {
		h, r, _ := tenantUpload(t, fmt.Sprint("tenant-", i), false)
		h.check = check
		go func() { codes <- putPicture(h, r).Code }()
	}
	for range maxUploads {
		require.Equal(t, 200, <-codes)
	}
	require.EqualValues(t, 1, most.Load())

	// A decoder that stays busy answers with a retry, not a wait without end.
	checkWait = 10 * time.Millisecond
	defer func() { checkWait = 10 * time.Second }()
	checkSlot <- struct{}{}
	defer func() { <-checkSlot }()
	h, r, store := uploadFixture(t, false)
	w := putPicture(h, r)
	require.Equal(t, 503, w.Code)
	require.NotEmpty(t, w.Header().Get("Retry-After"))
	require.Empty(t, store.data)
}

func TestPictureQuotaResponse(t *testing.T) {
	w := httptest.NewRecorder()
	fail(w, model.ErrPictureQuota)
	require.Equal(t, http.StatusInsufficientStorage, w.Code)
	require.Contains(t, w.Body.String(), "256 MiB")
	require.Empty(t, w.Header().Get("Retry-After"))
}
