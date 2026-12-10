// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"net/http"
	"sync"
)

// contextResponseCookiesKey carries the request's cookie sink (see SetResponseCookie).
const contextResponseCookiesKey ContextKey = "response-cookies"

// responseCookies is where a resolver's cookies go: the header map of the HTTP response the
// request is answered with. A resolver runs before that response is written, so a cookie
// added here goes out with it. The lock is for resolvers that run concurrently in one request.
type responseCookies struct {
	mu     sync.Mutex
	header http.Header
}

// WithResponseCookies returns ctx carrying a sink that adds cookies to header. The HTTP
// handler installs one for every request it executes; a test installs one to see what a
// resolver set.
func WithResponseCookies(ctx context.Context, header http.Header) context.Context {
	return context.WithValue(ctx, contextResponseCookiesKey, &responseCookies{header: header})
}

// SetResponseCookie adds c to the HTTP response of the request ctx belongs to. It reports
// false, and sets nothing, when there is no such response (a subscription over a websocket,
// a call outside a handler) or c is not a valid cookie, so a resolver whose result is useless
// without its cookie can refuse instead of answering without one.
func SetResponseCookie(ctx context.Context, c *http.Cookie) bool {
	s := responseCookieSink(ctx)
	if s == nil || c == nil || c.Valid() != nil {
		return false
	}
	v := c.String()
	if v == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.header.Add("Set-Cookie", v)
	return true
}

// CanSetResponseCookie reports whether ctx's request has an HTTP response a cookie can be set
// on, for a resolver that must know before it does anything the cookie would be needed for.
func CanSetResponseCookie(ctx context.Context) bool {
	return responseCookieSink(ctx) != nil
}

// responseCookieSink is ctx's cookie sink, or nil when it has none it could add a cookie to: a
// sink installed over a nil header has no response behind it, and adding to it would panic.
func responseCookieSink(ctx context.Context) *responseCookies {
	s, _ := ctx.Value(contextResponseCookiesKey).(*responseCookies)
	if s == nil || s.header == nil {
		return nil
	}
	return s
}
