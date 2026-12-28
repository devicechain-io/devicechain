// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package credcheck

import (
	"context"
	"errors"
	"strings"
)

// ErrNoVerdict is a peer answer that carried no verdict at all. It is an error, never a
// rejection: the verifier reads it as UNKNOWN, so a faulty peer cannot turn a legitimate
// credential into a cached 401.
var ErrNoVerdict = errors.New("credcheck: the answer carried no verdict")

// GraphQLClient is the slice of svcclient.Client the backend needs.
type GraphQLClient interface {
	Query(ctx context.Context, baseURL, tenant, query string, variables map[string]any, out any) error
}

// checkQuery is device-management's checkDeviceCredential. The field names are pinned to the
// schema, and graphql-go rejects an unknown one, so a drift between the two fails the call
// loudly (which the verifier reads as UNKNOWN and counts as an error).
const checkQuery = `query($device: String!, $type: String!, $id: String!, $secret: String) {
  checkDeviceCredential(device: $device, credentialType: $type, credentialId: $id, secret: $secret)
}`

// DM is the Backend over device-management's GraphQL endpoint, on the service plane.
type DM struct {
	client GraphQLClient
	url    string
	// query is checkQuery, or certificateQuery for the client certificate check.
	query string
}

// NewDM binds a backend to a service-token client and device-management's GraphQL URL.
func NewDM(client GraphQLClient, graphqlURL string) *DM {
	return &DM{client: client, url: graphqlURL, query: checkQuery}
}

// certificateQuery is device-management's checkDeviceCertificate, answered under the same field
// name. A device-management from before it refuses the field, which is an error and so UNKNOWN.
const certificateQuery = `query($device: String, $certificates: [String!]!) {
  checkDeviceCredential: checkDeviceCertificate(device: $device, certificates: $certificates)
}`

// AnyDevice is the Presented.Type that asks whether a client certificate authenticates any device of
// the tenant, before the device is known. An empty Device never asks that: it is refused.
const AnyDevice = "any device"

// NewCertificateDM is NewDM for a client certificate. The presented Id is the chain, PEM.
func NewCertificateDM(client GraphQLClient, graphqlURL string) *DM {
	return &DM{client: client, url: graphqlURL, query: certificateQuery}
}

// Check asks whether the credential would authenticate.
func (d *DM) Check(ctx context.Context, tenant string, p Presented) (bool, error) {
	vars := map[string]any{"device": p.Device, "type": p.Type, "id": p.Id}
	if d.query == certificateQuery {
		certs := strings.SplitAfter(p.Id, "-----END CERTIFICATE-----\n")
		vars = map[string]any{"device": p.Device, "certificates": certs[:len(certs)-1]}
		if p.Type == AnyDevice {
			vars["device"] = nil
		}
	}
	if p.Secret != "" {
		vars["secret"] = p.Secret
	}
	// A pointer, so an answer that carries no verdict ({}, {"data":null}, a null field) is told
	// apart from an explicit false. Only an explicit false is a rejection.
	var out struct {
		Accepted *bool `json:"checkDeviceCredential"`
	}
	if err := d.client.Query(ctx, d.url, tenant, d.query, vars, &out); err != nil {
		return false, err
	}
	if out.Accepted == nil {
		return false, ErrNoVerdict
	}
	return *out.Accepted, nil
}
