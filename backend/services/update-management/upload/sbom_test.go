// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package upload

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-update-management/config"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/devicechain-io/dc-update-management/sbom"
	"github.com/stretchr/testify/require"
)

const emptyFeed = `{"source":"sample","complete":true,"count":0,"advisories":[]}`

type feedFixture struct {
	*env
	mux *http.ServeMux
}

func feedEnv(t *testing.T) *feedFixture {
	e := newEnv(t)
	require.NoError(t, e.api.RDB.Database.AutoMigrate(&rdb.PurgedTenant{}))
	e.api.SBOMPreview = config.SBOMPreview{Enabled: true, Tenants: map[string]bool{"a": true, "b": true, "c": true}}
	mux := http.NewServeMux()
	RegisterFeed(mux, e.api, e.h.validator, nil)
	return &feedFixture{e, mux}
}

func (e *env) feedRequest(tenant, id string, body io.Reader) *http.Request {
	r := httptest.NewRequest(http.MethodPut, "/updates/advisories/"+id, body)
	r.Header.Set("Authorization", "Bearer "+e.token(tenant, auth.ArtifactRead, auth.ArtifactTrust))
	return r
}

func (e *feedFixture) sendFeed(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	return w
}

func TestFeedAuthorizeBeforeRead(t *testing.T) {
	e := feedEnv(t)
	r := e.feedRequest("a", "sample", panicBody{t})
	r.Header.Del("Authorization")
	require.Equal(t, 401, e.sendFeed(r).Code)
	r.Header.Set("Authorization", "Bearer "+e.token("a", auth.ArtifactRead))
	require.Equal(t, 403, e.sendFeed(r).Code)
	require.Equal(t, 403, e.sendFeed(e.feedRequest("other", "sample", panicBody{t})).Code)
}

func TestFeedBodyCap(t *testing.T) {
	e := feedEnv(t)
	r := e.feedRequest("a", "large", panicBody{t})
	r.ContentLength = sbom.MaxFeedBytes + 1
	require.Equal(t, 413, e.sendFeed(r).Code)
	body := new(endless)
	require.Equal(t, 413, e.sendFeed(e.feedRequest("a", "large", body)).Code)
	require.EqualValues(t, sbom.MaxFeedBytes+1, body.served)
}

func TestFeedReplay(t *testing.T) {
	e := feedEnv(t)
	send := func(id, body string) *httptest.ResponseRecorder {
		return e.sendFeed(e.feedRequest("a", id, strings.NewReader(body)))
	}
	for range 2 {
		require.Equal(t, 204, send("first", emptyFeed).Code)
		w := send("second", "private file content")
		require.Equal(t, 400, w.Code)
		require.NotContains(t, w.Body.String(), "private")
	}
	require.Equal(t, 409, send("first", emptyFeed+" ").Code)
	require.Equal(t, 409, send("second", emptyFeed).Code)
	var attempts []model.SBOMImportAttempt
	require.NoError(t, e.api.RDB.DB(ctxFor("a")).Find(&attempts).Error)
	require.Len(t, attempts, 2)
}

func TestFeedTwoPerPod(t *testing.T) {
	e := feedEnv(t)
	var handlers sync.WaitGroup
	defer handlers.Wait()
	for _, tenant := range []string{"a", "b"} {
		body := &heldShareBody{Reader: strings.NewReader(emptyFeed), started: make(chan struct{}), release: make(chan struct{})}
		done := make(chan *httptest.ResponseRecorder, 1)
		r := e.feedRequest(tenant, "first", body)
		handlers.Go(func() { done <- e.sendFeed(r) })
		defer close(body.release)
		select {
		case <-body.started:
		case w := <-done:
			t.Fatal(w.Body.String())
		case <-time.After(5 * time.Second):
			t.Fatal("body never started")
		}
	}
	require.Equal(t, 429, e.sendFeed(e.feedRequest("c", "other", panicBody{t})).Code)
}

func TestFeedLastGoodAfterRejection(t *testing.T) {
	e := feedEnv(t)
	send := func(id, body string, status int) {
		w := e.sendFeed(e.feedRequest("a", id, strings.NewReader(body)))
		require.Equal(t, status, w.Code, w.Body.String())
	}
	snapshot := func(revision string) string {
		return strings.Replace(emptyFeed, `"count"`, `"revision":"`+revision+`","count"`, 1)
	}
	db := e.api.RDB.DB(ctxFor("a"))
	send("good", snapshot("12"), 204)
	var good model.SBOMFeedHead
	require.NoError(t, db.First(&good).Error)
	send("duplicate", snapshot("12"), 204)
	send("broken", snapshot("invalid"), 400)
	var afterInvalid model.SBOMFeedHead
	require.NoError(t, db.First(&afterInvalid).Error)
	require.Equal(t, good, afterInvalid)
	send("old", snapshot("11"), 400)
	send("old", snapshot("11"), 400)
	var current model.SBOMFeedHead
	require.NoError(t, db.First(&current).Error)
	require.Equal(t, good, current)
	var attempts []model.SBOMImportAttempt
	require.NoError(t, db.Order("request_id").Find(&attempts).Error)
	require.Len(t, attempts, 4)
	require.Equal(t, "rejected", attempts[0].State)
	require.Equal(t, "activated", attempts[2].State)
	require.Equal(t, "rejected", attempts[3].State)
}
