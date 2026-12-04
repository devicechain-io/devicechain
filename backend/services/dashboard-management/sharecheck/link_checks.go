// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharecheck

import (
	"context"
	"errors"
	"strconv"

	"github.com/devicechain-io/dc-microservice/auth"
	"gorm.io/gorm"
)

type Issuers struct {
	client Querier
	url    string
}

func NewIssuers(client Querier, url string) *Issuers {
	return &Issuers{client: client, url: url}
}

const verifyMembership = `query($tenant: String!, $membership: ID!, $generation: String!) {
	verifyMembership(tenant: $tenant, membership: $membership, generation: $generation) { active generation }
}`

func (v *Issuers) VerifyMembershipGrant(ctx context.Context, tenant string, grant auth.MembershipGrant) (bool, int64, error) {
	var out struct {
		VerifyMembership *struct {
			Active     *bool
			Generation string
		}
	}
	err := v.client.Query(ctx, v.url, tenant, verifyMembership, map[string]any{
		"tenant": tenant, "membership": strconv.FormatUint(uint64(grant.ID), 10),
		"generation": strconv.FormatInt(grant.Generation, 10),
	}, &out)
	if err != nil {
		return false, 0, err
	}
	if out.VerifyMembership == nil || out.VerifyMembership.Active == nil {
		return false, 0, errors.New("membership verification answer is incomplete")
	}
	current, err := strconv.ParseInt(out.VerifyMembership.Generation, 10, 64)
	if err != nil || current < 0 {
		return false, 0, errors.New("membership verification answer has an invalid generation")
	}
	return *out.VerifyMembership.Active, current, nil
}

const customerIdentity = `query($tokens: [String!]!) { customersByToken(tokens: $tokens) { id token } }`

func (c *Checker) CustomerID(ctx context.Context, tenant, customer string) (string, error) {
	var out struct {
		CustomersByToken *[]struct{ ID, Token string }
	}
	if err := c.client.Query(ctx, c.url, tenant, customerIdentity, map[string]any{"tokens": []string{customer}}, &out); err != nil {
		return "", err
	}
	if out.CustomersByToken == nil || len(*out.CustomersByToken) != 1 {
		return "", gorm.ErrRecordNotFound
	}
	row := (*out.CustomersByToken)[0]
	if row.Token != customer || row.ID == "" {
		return "", errors.New("customer identity answer is invalid")
	}
	return row.ID, nil
}

// The device-management relationship criterion applies the live, tracked edge
// predicate in the store. Ordinary customerDevices offered to an unscoped
// caller also includes untracked relationships.
const eligibleDevice = `query($device: String!, $customer: String!) {
	entityRelationships(criteria: {pageNumber: 1, pageSize: 1, sourceType: "device", source: $device,
		targetType: "customer", target: $customer, tracked: true}) {
		results {
			source {
				id token
				... on Device {
					enabled
					deviceType { profile { activeProfileVersion { metrics { metricKey dataType } } } }
				}
			}
			target { id token }
		}
	}
}`

type shareDevice struct {
	ID, Token  string
	Enabled    bool
	DeviceType struct {
		Profile struct {
			ActiveProfileVersion struct {
				Metrics []struct{ MetricKey, DataType string }
			}
		}
	}
}

type shareOwnershipEdge struct {
	Source shareDevice
	Target struct{ ID, Token string }
}

func (c *Checker) EligibleDevice(ctx context.Context, tenant, customer, customerID, device string, measurements []string) (string, error) {
	var out struct {
		EntityRelationships *struct{ Results []shareOwnershipEdge }
	}
	if err := c.client.Query(ctx, c.url, tenant, eligibleDevice, map[string]any{"device": device, "customer": customer}, &out); err != nil {
		return "", err
	}
	if out.EntityRelationships == nil || len(out.EntityRelationships.Results) != 1 {
		return "", gorm.ErrRecordNotFound
	}
	edge := out.EntityRelationships.Results[0]
	if edge.Target.ID != customerID || edge.Target.Token != customer || edge.Source.Token != device ||
		edge.Source.ID == "" || !edge.Source.Enabled {
		return "", gorm.ErrRecordNotFound
	}
	numeric := make(map[string]bool)
	for _, metric := range edge.Source.DeviceType.Profile.ActiveProfileVersion.Metrics {
		numeric[metric.MetricKey] = metric.DataType == "DOUBLE" || metric.DataType == "INT"
	}
	for _, measurement := range measurements {
		if !numeric[measurement] {
			return "", gorm.ErrRecordNotFound
		}
	}
	return edge.Source.ID, nil
}
