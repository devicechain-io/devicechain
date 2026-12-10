// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSetResponseCookieNeedsAResponse(t *testing.T) {
	c := &http.Cookie{Name: "k", Value: "v", Path: "/", HttpOnly: true}
	require.False(t, SetResponseCookie(context.Background(), c), "no response to set it on")
	require.False(t, CanSetResponseCookie(context.Background()))

	h := http.Header{}
	ctx := WithResponseCookies(context.Background(), h)
	require.True(t, CanSetResponseCookie(ctx))
	require.False(t, SetResponseCookie(ctx, nil))
	require.False(t, SetResponseCookie(ctx, &http.Cookie{Name: "bad name", Value: "v"}), "an invalid cookie is not set")
	require.Empty(t, h.Values("Set-Cookie"))

	require.True(t, SetResponseCookie(ctx, c))
	require.Equal(t, []string{"k=v; Path=/; HttpOnly"}, h.Values("Set-Cookie"))
}

// A sink installed over no header has no response behind it: it is not one a cookie can be set
// on, and setting one neither panics nor reports success.
func TestASinkWithNoHeaderTakesNoCookie(t *testing.T) {
	ctx := WithResponseCookies(context.Background(), nil)
	require.False(t, CanSetResponseCookie(ctx))
	require.NotPanics(t, func() {
		require.False(t, SetResponseCookie(ctx, &http.Cookie{Name: "k", Value: "v", Path: "/"}))
	})
}

type cookieResolver struct{}

func (cookieResolver) Ok() *bool { return nil }

func (cookieResolver) SetIt(ctx context.Context) bool {
	return SetResponseCookie(ctx, &http.Cookie{Name: "bound", Value: "secret", Path: "/", HttpOnly: true})
}

// A resolver's cookie goes out on the HTTP response the handler writes.
func TestResolverCookieReachesTheResponse(t *testing.T) {
	schema := MustParseSchema(`schema { query: Query mutation: Mutation } type Query { ok: Boolean } type Mutation { setIt: Boolean! }`, &cookieResolver{})
	h := NewHttpHandler(schema, nil, nil)
	body, err := json.Marshal(map[string]any{"query": `mutation { setIt }`})
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/graphql", bytes.NewReader(body)))
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"data":{"setIt":true}}`, rec.Body.String())
	cookies := rec.Result().Cookies()
	require.Len(t, cookies, 1)
	require.Equal(t, "bound", cookies[0].Name)
	require.Equal(t, "secret", cookies[0].Value)
}
