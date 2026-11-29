// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

// A served logo is tenant-uploaded bytes on the console's origin, so it is offered as an inert
// attachment: no sniffing, a sandboxing policy, and a disposition that saves rather than renders.
// The bytes themselves are returned unchanged.
func TestAServedLogoIsAnInertAttachment(t *testing.T) {
	ts, iss := logoServerWithPolicy(t, nil)
	token := logoToken(t, iss, nil)
	require.Equal(t, http.StatusOK, do(t, ts, http.MethodPost, token, bytes.NewReader(tinyPNG)))

	req, err := http.NewRequest(http.MethodGet, ts.URL+brandingLogoPath, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, tinyPNG, body)
	require.Equal(t, "image/png", resp.Header.Get("Content-Type"))
	require.Equal(t, "nosniff", resp.Header.Get("X-Content-Type-Options"))
	require.Equal(t, "sandbox; default-src 'none'", resp.Header.Get("Content-Security-Policy"))
	require.Equal(t, `attachment; filename="logo"`, resp.Header.Get("Content-Disposition"))
}
