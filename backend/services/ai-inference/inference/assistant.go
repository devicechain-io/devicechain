// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"errors"
	"net/http"

	"github.com/devicechain-io/dc-microservice/egress"
	"time"
)

// NewAssistantClient builds the provider client once per assistant guard.
// The guard checks the resolved address at dial time and ignores environment proxies.
func NewAssistantClient(guard *egress.Guard) *http.Client {
	return &http.Client{CheckRedirect: noFollowRedirect, Transport: &assistantTransport{
		https: guard.Transport(),
		plain: guard.ListedTransport("a provider without HTTPS must be in assistantAllowedDestinations, and its name"),
	}}
}

// assistantTransport requires HTTPS, except to an address the operator listed: a self-hosted
// model in the cluster often has no certificate. The two schemes use separate transports, so
// the exception is decided on the address dialled, never on the URL's host name.
type assistantTransport struct{ https, plain *http.Transport }

func (t *assistantTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme == "https" {
		return t.https.RoundTrip(req)
	}
	return t.plain.RoundTrip(req)
}

func (t *assistantTransport) CloseIdleConnections() {
	t.https.CloseIdleConnections()
	t.plain.CloseIdleConnections()
}

// assistantCallTimeout bounds the assistant's provider call, so that a slow model leaves time in the
// turn's 30 seconds to read the answer.
const assistantCallTimeout = 20 * time.Second

// WithAssistantClient shares the drafting resolver's tenant budget, facts, store
// and bounds, with a call timeout of at most assistantCallTimeout. Both nil client and nil transport would select the default transport.
func (r *Resolver) WithAssistantClient(client *http.Client) (*Resolver, error) {
	if client == nil || client.Transport == nil {
		return nil, errors.New("assistant inference requires a guarded HTTP client")
	}
	assistant := *r
	assistant.client = client
	assistant.bounds.Timeout = min(assistant.bounds.Timeout, assistantCallTimeout)
	return &assistant, nil
}
