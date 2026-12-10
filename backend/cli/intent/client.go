// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/devicechain-io/dc-microservice/userclient"
	graphql "github.com/graph-gophers/graphql-go"
)

type Support int

const (
	Supported Support = iota
	RouteAbsent
	FieldAbsent
	PreviewAbsent
)

type Client interface {
	Query(context.Context, string, string, map[string]any, any) error
	Probe(context.Context, string, string, map[string]any) (Support, error)
}

type sessionClient struct{ *userclient.TenantSession }

func NewClient(session *userclient.TenantSession) Client {
	return &sessionClient{session.WithSchemaNegotiation(nil)}
}

// Probe samples the authenticated discovery contract, never introspection or a
// redirected endpoint. Validate the actual operation, including its variables.
func (c *sessionClient) Probe(ctx context.Context, endpoint, document string, vars map[string]any) (Support, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodOptions, endpoint, nil)
	if err != nil {
		return Supported, errors.New("invalid intent schema discovery endpoint")
	}
	req.Header.Set("Accept", "application/vnd.devicechain.schema+json")
	httpc := c.HTTPClient(endpoint)
	httpc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := httpc.Do(req)
	if err != nil {
		return Supported, probeRequestError(err)
	}
	defer resp.Body.Close()
	const limit = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return Supported, probeRequestError(err)
	}
	if len(raw) > limit {
		return Supported, errors.New("intent schema discovery response too large")
	}
	if resp.StatusCode == http.StatusNotFound {
		return RouteAbsent, nil
	}
	if resp.StatusCode != http.StatusOK {
		return Supported, &userclient.StatusError{URL: endpoint, StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	}
	var manifest struct {
		Format int
		Schema string
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return Supported, errors.New("could not decode the intent schema discovery response")
	}
	if manifest.Format != 1 || strings.TrimSpace(manifest.Schema) == "" {
		return Supported, errors.New("invalid intent schema capability manifest")
	}
	schema, err := graphql.ParseSchema(manifest.Schema, nil, graphql.UseStringDescriptions())
	if err != nil {
		return Supported, errors.New("instance returned an invalid intent schema contract")
	}
	if len(schema.ValidateWithVariables(document, vars)) > 0 {
		switch document {
		case statusQuery, plansQuery, shadowReportQuery, configurationCountsQuery:
			if len(schema.Validate(`{ intent(token: "probe") { token } }`)) == 0 {
				return PreviewAbsent, nil
			}
		}
		return FieldAbsent, nil
	}
	return Supported, nil
}

// The session transport can fail while signing in. Keep its typed refusals
// without displaying net/http's URL or an error supplied by the peer.
func probeRequestError(err error) error {
	var status *userclient.StatusError
	var gql *userclient.GraphQLError
	var mfa *userclient.MfaRequiredError
	var network net.Error
	switch {
	case errors.As(err, &status):
		return status
	case errors.As(err, &gql):
		return gql
	case errors.As(err, &mfa):
		return mfa
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return context.DeadlineExceeded
	default:
		return errors.New("intent schema discovery request failed")
	}
}

type API struct {
	Client   Client
	Endpoint string
	// A successful contract is evidence for the entire command, including later pages.
	seen bool
}

func (a *API) query(ctx context.Context, document string, vars map[string]any, out any) error {
	first := Supported
	mixed := false
	absent := 0
	for i := range 3 {
		support, err := a.Client.Probe(ctx, a.Endpoint, document, vars)
		if err != nil {
			var status *userclient.StatusError
			if errors.As(err, &status) && (status.StatusCode == 403 || status.StatusCode == 503 || status.StatusCode == 401) {
				return err
			}
			var gql *userclient.GraphQLError
			if errors.As(err, &gql) {
				return refusal(err)
			}
			return fmt.Errorf("still upgrading; retry (intent support unknown: %w)", err)
		}
		if i == 0 {
			first = support
		} else if support != first {
			mixed = true
		}
		if support == Supported {
			a.seen = true
		} else {
			absent++
		}
	}
	if absent > 0 {
		if document == configurationCountsQuery && first != RouteAbsent && !a.seen && !mixed {
			return errors.New("intent configuration counts are unavailable on this automation version")
		}
		if a.seen || mixed || first == PreviewAbsent {
			return errors.New("still upgrading; retry")
		}
		if first == RouteAbsent {
			return errors.New("this instance does not serve intents (automation route absent)")
		}
		return errors.New("this instance does not serve intents (intent field absent)")
	}
	err := a.Client.Query(ctx, a.Endpoint, document, vars, out)
	if mismatch(err, a.Endpoint) {
		if document == configurationCountsQuery {
			return errors.New("intent configuration counts are unavailable on this pod; retry after the upgrade")
		}
		return errors.New("still upgrading; retry")
	}
	return refusal(err)
}

// refusal keeps extension codes visible at the front, as the intent commands always have:
// automation puts its machine-readable refusal in extensions.code. The codes come in the
// order served, joined by "; "; only codes a DeviceChain server emits are printed, and an
// error that already starts that way is returned unchanged.
func refusal(err error) error {
	codes := userclient.ShownCodes(err)
	if len(codes) == 0 {
		return err
	}
	prefix := strings.Join(codes, "; ") + ": "
	if strings.HasPrefix(err.Error(), prefix) {
		return err
	}
	return fmt.Errorf("%s%w", prefix, err)
}

func mismatch(err error, endpoint string) bool {
	var status *userclient.StatusError
	if errors.As(err, &status) && status.StatusCode == 404 && status.URL == endpoint {
		return true
	}
	var unsupported *userclient.UnsupportedFeatureError
	if errors.As(err, &unsupported) {
		return true
	}
	var gql *userclient.GraphQLError
	if !errors.As(err, &gql) {
		return false
	}
	for _, code := range gql.Codes {
		if code != "" {
			return false
		}
	}
	for _, msg := range gql.Messages {
		m := strings.ToLower(msg)
		if strings.Contains(m, "cannot query field") || strings.Contains(m, "unknown field") || strings.Contains(m, "has no field") || strings.Contains(m, "unknown type") {
			return true
		}
	}
	return false
}
