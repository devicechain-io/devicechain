// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package callerread reads other areas' GraphQL endpoints as the person who is asking. It is
// what the MCP server and the Console assistant have in common: the request that carries the
// caller's own token, and the fixed documents and row shapes of a device and its state. Each of
// them keeps its own way of verifying the caller and of presenting an answer.
//
// The token is an argument of every call. Nothing here stores one, so one caller's token cannot
// serve another caller's read, and nothing here can obtain a service token in its place. The
// area that answers applies the caller's tenant, authorities and customer scope itself.
//
// Pattern: read another area's GraphQL under the caller's own token, never a service token
// Use: Post, NewHTTPClient, AreaURL, Devices, DeviceList, DeviceStates
// Replaces: a hand-written GraphQL POST that forwards a user's bearer, or a second copy of a device read's document
// Example: backend/services/mcp/server/graphql.go GraphQLClient.Query sends every tool's document through Post
// Not for: a service's own reads of a peer, which use core/svcclient and a service token
// Tags: bearer, confused deputy, assistant, MCP
package callerread

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-microservice/httptransport"
)

// MaxResponseBytes caps one answer so a pathological result cannot exhaust memory. The MCP
// server's memory bounds multiply these bytes (decoding, provenance marking and its two
// representations of a result), so raise it only with them in view.
const MaxResponseBytes = 256 << 10 // 256 KiB

const (
	graphqlPort = 8080 // the shared data-plane port every service serves /graphql on
	timeout     = 30 * time.Second
)

// transport is the one connection pool of this package. It is httptransport.New, not
// http.DefaultTransport: the default honours HTTP_PROXY and HTTPS_PROXY from the environment,
// and every request sent here carries a caller's bearer token, so a proxy set in the pod's
// environment would receive that token.
var transport = httptransport.New()

// NewHTTPClient builds the client to pass to Post. It uses no proxy and follows no redirect: Go
// re-sends the Authorization header on a redirect to the same host, so following one would
// forward the caller's token to whatever path the peer named. A GraphQL endpoint has no reason
// to redirect, and the 3xx is reported as the non-2xx status it is.
func NewHTTPClient() *http.Client {
	return &http.Client{Timeout: timeout, Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// AreaURL is an area's data-plane GraphQL endpoint by in-cluster Service DNS, never the ingress.
func AreaURL(area string) string { return fmt.Sprintf("http://%s:%d/graphql", area, graphqlPort) }

// GraphQLError is one entry of a GraphQL response's errors array.
type GraphQLError struct {
	Message   string `json:"message"`
	Locations []struct {
		Line   int `json:"line"`
		Column int `json:"column"`
	} `json:"locations"`
	Path       []any          `json:"path"`
	Extensions map[string]any `json:"extensions"`
}

// ResponseError is an area's refusal. Its text leaves the peer's messages out, because they can
// echo tenant text; a caller that shows them marks them as data first.
type ResponseError struct {
	Area   string
	Errors []GraphQLError
	// Validation is true when the area's schema refused the document, as an older pod does.
	Validation bool
}

func (e *ResponseError) Error() string { return e.Area + " refused the graphql request" }

// graphql-go does not serialize QueryError.Rule. Request validation errors have
// locations, no execution path, and no data. Prefer an explicit extension code
// when present (including peers that encode data:null); an auth/resolver error
// must not be called an old-server response.
func validationResponse(data json.RawMessage, errs []GraphQLError) bool {
	if len(errs) == 0 || (len(data) != 0 && !bytes.Equal(bytes.TrimSpace(data), []byte("null"))) {
		return false
	}
	for _, e := range errs {
		if code, ok := e.Extensions["code"].(string); ok {
			if code != "GRAPHQL_VALIDATION_FAILED" && code != "VALIDATION" {
				return false
			}
		} else if len(data) != 0 || len(e.Locations) == 0 {
			return false
		}
		if len(e.Path) != 0 {
			return false
		}
	}
	return true
}

// Post sends one document to area at url under bearer and unmarshals its data into out. A
// transport failure, a non-2xx status, an answer over MaxResponseBytes and any GraphQL error
// (as a *ResponseError) are errors: a failed read is never an empty one.
func Post(ctx context.Context, client *http.Client, area, url, bearer, document string, variables map[string]any, out any) error {
	body, err := json.Marshal(map[string]any{"query": document, "variables": variables})
	if err != nil {
		return fmt.Errorf("marshaling query: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("calling %s graphql: %w", area, err)
	}
	defer resp.Body.Close()

	// Read one byte past the cap so that outgrowing it is DETECTED rather than inferred.
	// io.LimitReader stops silently at its limit, so without the extra byte an oversized
	// response arrives as half a JSON document and is reported as a decoding failure —
	// which sends the model, and whoever is reading its output, after a peer that is
	// working correctly. Status is still decided first: a large error page is a failing
	// peer, not a request that asked for too much.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("reading %s graphql response: %w", area, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s graphql returned HTTP %d", area, resp.StatusCode)
	}
	if len(raw) > MaxResponseBytes {
		return fmt.Errorf("the %s response exceeded %d bytes; narrow the request (fewer tokens, "+
			"a smaller page, or a shorter time range) and try again", area, MaxResponseBytes)
	}

	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors []GraphQLError  `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decoding %s graphql response: %w", area, err)
	}
	if len(envelope.Errors) > 0 {
		return &ResponseError{Area: area, Errors: envelope.Errors, Validation: validationResponse(envelope.Data, envelope.Errors)}
	}
	if out != nil && len(envelope.Data) > 0 {
		if err := json.Unmarshal(envelope.Data, out); err != nil {
			return fmt.Errorf("unmarshaling %s graphql data: %w", area, err)
		}
	}
	return nil
}
