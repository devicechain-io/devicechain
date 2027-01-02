// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package agent

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-edge-agent/config"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/webhooksig"
)

type outputQueue struct {
	pending []edgeDelivery
	failAck bool
}

func (q *outputQueue) Head() (edgeDelivery, bool, error) {
	if len(q.pending) == 0 {
		return edgeDelivery{}, false, nil
	}
	return q.pending[0], true, nil
}

func (q *outputQueue) Accept(serial uint64) error {
	if q.failAck || q.pending[0].Serial != serial {
		return errEdgeMismatch
	}
	q.pending = q.pending[1:]
	return nil
}

type outputRoundTrip func(*http.Request) (*http.Response, error)

func (f outputRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type outputTrial struct {
	*edgeSender
	q      *outputQueue
	clock  time.Time
	secret string
	calls  []edgeNotice
	reply  outputRoundTrip
}

func outputFixture(t *testing.T) *outputTrial {
	t.Helper()
	key, err := webhooksig.GenerateSecret()
	require.NoError(t, err)
	f := &outputTrial{q: &outputQueue{}, clock: time.Unix(100, 0).UTC(), secret: key}
	for i, kind := range []string{"raised", "cleared", "ended"} {
		f.q.pending = append(f.q.pending, edgeDelivery{
			Installation: "test-box", Epoch: "stream", Generation: 1,
			Serial: uint64(i + 1), Kind: kind,
			Child: "pump", Rule: "hot", Time: f.clock.Add(time.Duration(i) * time.Millisecond),
			Output: config.EdgeOutput{Address: "10.1.2.3:9443", Path: "/alerts"},
		})
	}
	f.restart(t)
	return f
}

func (f *outputTrial) restart(t *testing.T) {
	f.edgeSender = newEdgeSender(f.q, func() time.Time { return f.clock })
	f.open = func(o config.EdgeOutput) (http.RoundTripper, string, error) {
		return outputRoundTrip(func(r *http.Request) (*http.Response, error) {
			require.Equal(t, "POST", r.Method)
			require.Equal(t, "https://"+o.Address+o.Path, r.URL.String())
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.NoError(t, webhooksig.Verify(r.Header, body, f.clock, 0, f.secret))
			var n edgeNotice
			require.NoError(t, json.Unmarshal(body, &n))
			require.NotEmpty(t, n.ID)
			require.Equal(t, n.ID, r.Header.Get(webhooksig.HeaderID))
			require.Equal(t, webhooksig.Timestamp(f.clock), r.Header.Get(webhooksig.HeaderTimestamp))
			f.calls = append(f.calls, n)
			if f.reply != nil {
				return f.reply(r)
			}
			return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
		}), f.secret, nil
	}
}

func TestEdgeOutputBriefExcursion(t *testing.T) {
	f := outputFixture(t)
	f.q.pending[2].Output.Address = "10.1.2.4:443"
	f.reply = func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "10.1.2.3:9443", r.Host)
		return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
	}
	wait, err := f.Step(t.Context())
	require.Error(t, err)
	require.Len(t, f.calls, 1)
	require.Equal(t, "raised", f.calls[0].Transition)
	require.Len(t, f.q.pending, 3)
	f.clock = f.clock.Add(wait)
	f.reply = nil
	for i, word := range []string{"raised", "cleared", "ended"} {
		_, err = f.Step(t.Context())
		require.NoError(t, err)
		require.Len(t, f.q.pending, 2-i)
		n := f.calls[i+1]
		require.Equal(t, word, n.Transition)
		require.Equal(t, "pump", n.Child)
		require.Equal(t, "hot", n.Rule)
		require.Equal(t, time.Unix(100, int64(i)*1e6).UTC(), n.Time)
	}
	require.Equal(t, f.calls[0], f.calls[1])
	require.NotEqual(t, f.calls[1].ID, f.calls[2].ID)
	require.NotEqual(t, f.calls[2].ID, f.calls[3].ID)
}

func TestEdgeOutputDown(t *testing.T) {
	f := outputFixture(t)
	f.reply = func(*http.Request) (*http.Response, error) { return nil, io.ErrClosedPipe }
	for i := range 10 {
		wait, err := f.Step(t.Context())
		require.Error(t, err)
		require.Equal(t, min(time.Second<<i, time.Minute), wait)
		_, err = f.Step(t.Context())
		require.NoError(t, err)
		require.Len(t, f.calls, i+1)
		require.Equal(t, f.calls[0], f.calls[i])
		f.clock = f.clock.Add(wait)
	}
}

func TestEdgeOutputLostAnswerAndRestart(t *testing.T) {
	f := outputFixture(t)
	f.reply = func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF }
	wait, err := f.Step(t.Context())
	require.Error(t, err)
	f.clock = f.clock.Add(wait)
	f.reply = nil
	f.q.failAck = true
	_, err = f.Step(t.Context())
	require.ErrorIs(t, err, errEdgeMismatch)
	require.Len(t, f.q.pending, 3)
	f.restart(t)
	f.q.failAck = false
	_, err = f.Step(t.Context())
	require.NoError(t, err)
	require.Equal(t, []edgeNotice{f.calls[0], f.calls[0], f.calls[0]}, f.calls)
	require.Equal(t, "cleared", f.q.pending[0].Kind)
}

func TestEdgeOutputSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := outputFixture(t)
		f.reply = func(r *http.Request) (*http.Response, error) {
			_, bounded := r.Context().Deadline()
			require.True(t, bounded)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		_, err := f.Step(t.Context())
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Len(t, f.q.pending, 3)
	})
}

func TestEdgeOutputOversized(t *testing.T) {
	f := outputFixture(t)
	f.reply = func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("a", edgeReplyLimit+1)))}, nil
	}
	_, err := f.Step(t.Context())
	require.Error(t, err)
	require.Len(t, f.q.pending, 3)
}

func TestEdgeOutputRefusesRedirect(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/alerts" {
			http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
		}
	}))
	defer server.Close()
	f := outputFixture(t)
	o := &f.q.pending[0].Output
	o.CAFile = filepath.Join(t.TempDir(), "site.pem")
	o.SigningKeyFile = filepath.Join(t.TempDir(), "signing")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	require.NoError(t, os.WriteFile(o.CAFile, cert, 0600))
	require.NoError(t, os.WriteFile(o.SigningKeyFile, []byte(f.secret), 0600))
	rt, _, err := openEdgeReceiver(*o)
	require.NoError(t, err)
	tr := rt.(*http.Transport)
	require.Nil(t, tr.Proxy)
	_, err = tr.DialContext(t.Context(), "tcp", "127.0.0.1:443")
	require.ErrorIs(t, err, egress.ErrBlocked)
	// Route the test socket to the fixture. Its certificate omits the site IP.
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != o.Address {
			return nil, errEdgeMismatch
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	f.open = func(config.EdgeOutput) (http.RoundTripper, string, error) { return tr, f.secret, nil }
	wait, err := f.Step(t.Context())
	require.ErrorContains(t, err, "certificate")
	require.Zero(t, hits.Load())
	f.clock = f.clock.Add(wait)
	tr = tr.Clone()
	tr.TLSClientConfig.ServerName = server.Certificate().IPAddresses[0].String()
	_, err = f.Step(t.Context())
	require.ErrorContains(t, err, "307")
	require.EqualValues(t, 1, hits.Load())
	require.Len(t, f.q.pending, 3)
}
