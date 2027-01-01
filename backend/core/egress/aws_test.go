// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package egress

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAWSSecondDialBlocked(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	defer srv.Close()
	client, tr := NewGuard(nil).AWSClient(8)
	defer tr.CloseIdleConnections()
	// Simulate an admitted first connection. The next dial must face the guard again.
	guarded := tr.DialContext
	var dials atomic.Int32
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if dials.Add(1) == 1 {
			return NewGuard([]netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}).Dialer().DialContext(ctx, network, addr)
		}
		return guarded(ctx, network, addr)
	}
	resp, err := client.Get(srv.URL)
	require.NoError(t, err)
	resp.Body.Close()
	tr.CloseIdleConnections()
	_, err = client.Get(srv.URL)
	require.ErrorIs(t, err, ErrBlocked)
	require.Equal(t, int32(1), hits.Load())
}

func TestCappedBody(t *testing.T) {
	read := func(n int) error {
		b := &cappedBody{rc: io.NopCloser(bytes.NewReader(make([]byte, n))), left: 8}
		_, err := io.ReadAll(b)
		return err
	}
	assert.NoError(t, read(8))
	assert.ErrorIs(t, read(9), ErrAWSBodyCap)
}
