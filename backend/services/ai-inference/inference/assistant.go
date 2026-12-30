// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package inference

import (
	"errors"
	"net/http"

	"github.com/devicechain-io/dc-microservice/egress"
)

// NewAssistantClient builds the provider client once per assistant guard.
// The guard checks the resolved address at dial time and ignores environment proxies.
func NewAssistantClient(guard *egress.Guard) *http.Client {
	return &http.Client{Transport: guard.Transport(), CheckRedirect: noFollowRedirect}
}

// WithAssistantClient shares the drafting resolver's tenant budget, facts, store
// and bounds. Both nil client and nil transport would select the default transport.
func (r *Resolver) WithAssistantClient(client *http.Client) (*Resolver, error) {
	if client == nil || client.Transport == nil {
		return nil, errors.New("assistant inference requires a guarded HTTP client")
	}
	assistant := *r
	assistant.client = client
	return &assistant, nil
}
