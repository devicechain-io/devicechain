// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharecheck

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-microservice/sharelink"
)

// SharePeers asks the three services behind a public share link (Preview). Each call carries a
// service token minted with exactly the authority that peer answers: member:verify for
// user-management, share-link:read for device-management and event-management.
type SharePeers struct {
	Issuer                                 Querier
	Readers                                Querier
	IssuerURL, EligibilityURL, ReadingsURL string
}

var (
	_ model.IssuerChecker    = (*SharePeers)(nil)
	_ model.OwnershipChecker = (*SharePeers)(nil)
	_ model.ReadingsReader   = (*SharePeers)(nil)
)

// errMalformedAnswer is a peer answer that does not carry what was asked.
var errMalformedAnswer = errors.New("share peer: the answer is malformed")

// IssuerStanding asks user-management for the person's standing in the tenant.
func (p *SharePeers) IssuerStanding(ctx context.Context, tenant, principal string) (sharelink.IssuerStanding, error) {
	var out struct {
		Issuer *sharelink.IssuerStanding `json:"issuer"`
	}
	if err := p.Issuer.Query(ctx, p.IssuerURL, tenant, sharelink.MemberVerifyDocument,
		map[string]any{"input": sharelink.IssuerInput{Principal: principal}}, &out); err != nil {
		return sharelink.IssuerStanding{}, err
	}
	if out.Issuer == nil || (out.Issuer.Qualifies && len(out.Issuer.Grant) != 64) {
		return sharelink.IssuerStanding{}, errMalformedAnswer
	}
	return *out.Issuer, nil
}

// Eligibility asks device-management which of the customer's devices it owns, since when.
func (p *SharePeers) Eligibility(ctx context.Context, tenant string, in sharelink.EligibilityInput) (sharelink.EligibilityResult, error) {
	var out struct {
		Eligibility *sharelink.EligibilityResult `json:"eligibility"`
	}
	if err := p.Readers.Query(ctx, p.EligibilityURL, tenant, sharelink.EligibilityDocument,
		map[string]any{"input": in}, &out); err != nil {
		return sharelink.EligibilityResult{}, err
	}
	if out.Eligibility == nil {
		return sharelink.EligibilityResult{}, errMalformedAnswer
	}
	// Only devices that were asked about, as asked: a peer cannot add a device to the answer.
	asked := make(map[string]int64, len(in.Devices))
	for _, d := range in.Devices {
		asked[d.Token] = d.ID
	}
	for _, d := range out.Eligibility.Devices {
		id, ok := asked[d.Token]
		if !ok || d.ID <= 0 || (id != 0 && id != d.ID) || d.ReadableFrom.IsZero() {
			return sharelink.EligibilityResult{}, errMalformedAnswer
		}
	}
	if in.Customer.ID != 0 && out.Eligibility.CustomerID != 0 && out.Eligibility.CustomerID != in.Customer.ID {
		return sharelink.EligibilityResult{}, errMalformedAnswer
	}
	return *out.Eligibility, nil
}

// Readings asks event-management for the readings of each series.
func (p *SharePeers) Readings(ctx context.Context, tenant string, in sharelink.ReadingsInput) ([][]sharelink.Point, error) {
	var out struct {
		Readings *[][]sharelink.Point `json:"readings"`
	}
	if err := p.Readers.Query(ctx, p.ReadingsURL, tenant, sharelink.ReadingsDocument,
		map[string]any{"input": in}, &out); err != nil {
		return nil, err
	}
	if out.Readings == nil || len(*out.Readings) != len(in.Series) {
		return nil, errMalformedAnswer
	}
	return *out.Readings, nil
}
