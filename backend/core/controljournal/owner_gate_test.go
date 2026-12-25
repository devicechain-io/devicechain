// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controljournal

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

type gateWire struct {
	wireAPI
	seals, reopens [][]byte
	views          []string
	err            error
	reply          []byte
}

func (g *gateWire) AnswerSeal(_ context.Context, raw []byte) ([]byte, error) {
	g.seals = append(g.seals, bytes.Clone(raw))
	return g.reply, g.err
}

func (g *gateWire) AnswerReopen(_ context.Context, raw []byte) ([]byte, error) {
	g.reopens = append(g.reopens, bytes.Clone(raw))
	return g.reply, g.err
}

func (g *gateWire) AnswerView(_ context.Context, tenant string) ([]byte, error) {
	g.views = append(g.views, tenant)
	return g.reply, g.err
}

func gatePost(h http.Handler, path string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, ownerPrefix+path, bytes.NewReader(body))
	r.RemoteAddr = "192.0.2.1:1234"
	r.Header.Set("Content-Type", ownerMedia)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// The gate paths hand a signed handoff envelope to the owner's gate API and nothing else, and
// the owner paths never take one.
func TestOwnerGatePaths(t *testing.T) {
	f := newOperationFixture(t)
	tr, _ := f.renewalFixture(t, 0)
	gate := &gateWire{reply: []byte("the signed answer")}
	tr.api = gate
	h := tr.newServer(t.Context()).Handler
	envelope := []byte(`{"Certificate":{},"Body":{},"Signature":"` + string(bytes.Repeat([]byte("x"), 120)) + `"}`)

	w := gatePost(h, "gate/seal", envelope)
	require.Equal(t, 200, w.Code)
	body, _ := io.ReadAll(w.Body)
	require.Equal(t, "the signed answer", string(body))
	require.Equal(t, [][]byte{envelope}, gate.seals, "the body reaches the gate untouched")
	require.Equal(t, 200, gatePost(h, "gate/reopen", envelope).Code)
	require.Equal(t, [][]byte{envelope}, gate.reopens)

	t.Run("an envelope is no owner operation", func(t *testing.T) {
		for _, action := range []string{"operation", "floor", "delivery", "identify"} {
			require.Equal(t, 403, gatePost(h, action, envelope).Code, action)
		}
		require.Zero(t, gate.writes.Load(), "no owner operation ran")
	})
	t.Run("an owner operation is no envelope", func(t *testing.T) {
		gate.err = ErrGateRequest
		defer func() { gate.err = nil }()
		require.Equal(t, 400, gatePost(h, "gate/seal", f.authorize(t, f.op)).Code)
		require.Zero(t, gate.writes.Load())
	})
	t.Run("an unknown gate path", func(t *testing.T) {
		require.Equal(t, 404, gatePost(h, "gate/delete", envelope).Code)
		require.Equal(t, 404, gatePost(h, "gate/", envelope).Code)
	})
	t.Run("what the gate says", func(t *testing.T) {
		for _, c := range []struct {
			err   error
			reply []byte
			code  int
		}{
			{ErrGateRequest, nil, 400}, {ErrStoreUnavailable, nil, 503}, {errors.New("refused"), nil, 409},
			{nil, nil, 503}, {nil, make([]byte, MaxOwnerBytes+1), 413},
		} {
			gate.err, gate.reply = c.err, c.reply
			require.Equal(t, c.code, gatePost(h, "gate/seal", envelope).Code, "%v", c.err)
		}
	})
	t.Run("an owner without the gate API", func(t *testing.T) {
		var old atomic.Pointer[wireAPI]
		old.Store(&wireAPI{})
		tr.api = old.Load()
		require.Equal(t, 404, gatePost(h, "gate/seal", envelope).Code, "an old pod: refused, and the caller retries")
	})
}
