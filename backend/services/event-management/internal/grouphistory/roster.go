// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package grouphistory resolves today's device group for a historical read.
package grouphistory

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/fleetseries"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
)

const MaxMembers = fleetseries.MaxMembers

// budget bounds one whole request: both roster reads and the stored readings.
const budget = 5 * time.Second

var (
	ErrTooLarge   = fmt.Errorf("group exceeds %d devices", MaxMembers)
	ErrUnverified = errors.New("could not verify group membership")
)

// Reader holds only the configured peer and a redirect-refusing client.
type Reader struct {
	url    string
	client *http.Client
}

func NewReader(dm config.DeviceManagementConfiguration) (*Reader, error) {
	endpoint := dm.Endpoint()
	if !endpoint.Configured() {
		return nil, ErrUnverified
	}
	return newReader(endpoint.GraphQLURL()), nil
}

func newReader(url string) *Reader {
	return &Reader{url: url, client: callerread.NewHTTPClient()}
}

// The fleet read resolves static edges or the active published selector in
// one snapshot. Paging entityGroupsByToken.members would read the draft and
// could splice together memberships that never existed at the same time.
const rosterQuery = `query GroupRoster($groupToken: String!, $cap: Int!) {
	fleetMeasurementRoster(groupToken: $groupToken, cap: $cap) { groupId version epoch members { token id } }
}`

type roster struct {
	GroupID, Epoch string
	Version        *int32
	Members        map[string]uint64
}

// Raw SQL bypasses model scoping. Require the same tenant-wide viewer on
// both sides of the roster / event store boundary.
func historyTenant(ctx context.Context) (string, error) {
	if err := auth.Authorize(ctx, auth.EventRead); err != nil {
		return "", err
	}
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return "", err
	}
	claims, _ := auth.ClaimsFromContext(ctx)
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || core.IsSystemContext(ctx) || claims.Tenant != tenant || !auth.IsHumanSession(claims) {
		return "", auth.ErrForbidden
	}
	return tenant, nil
}

// Members returns the complete current device token -> registry ID mapping.
// The same identities apply throughout the requested history range.
func (r *Reader) Members(ctx context.Context, group string) (*roster, error) {
	if _, err := historyTenant(ctx); err != nil {
		return nil, err
	}
	bearer, ok := auth.BearerFromContext(ctx)
	if !ok {
		return nil, auth.ErrUnauthenticated
	}
	if core.ValidateToken(group) != nil {
		return nil, ErrUnverified
	}

	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var envelope struct {
		FleetMeasurementRoster struct {
			GroupID, Epoch string
			Version        *int32
			Members        []struct{ Token, ID string }
		}
	}
	vars := map[string]any{"groupToken": group, "cap": MaxMembers}
	err := callerread.Post(ctx, r.client, "device-management", r.url, bearer, rosterQuery, vars, &envelope)
	if err != nil {
		// Discard transport details and any text echoed by the peer.
		var refusal *callerread.ResponseError
		if errors.As(err, &refusal) && len(refusal.Errors) == 1 {
			switch refusal.Errors[0].Extensions["code"] {
			case fmt.Sprintf("FLEET_LIMIT_%d", MaxMembers):
				return nil, ErrTooLarge
			case "FORBIDDEN":
				return nil, auth.ErrForbidden
			}
		}
		return nil, ErrUnverified
	}
	data := envelope.FleetMeasurementRoster
	if _, err := deviceidentity.ParseID(data.GroupID); err != nil || data.Epoch == "" ||
		data.Version == nil || *data.Version < 0 || data.Members == nil {
		return nil, ErrUnverified
	}
	if len(data.Members) > MaxMembers {
		return nil, ErrTooLarge
	}

	members := make(map[string]uint64, len(data.Members))
	seen := make(map[uint64]bool, len(data.Members))
	for _, member := range data.Members {
		id, err := deviceidentity.ParseID(member.ID)
		if err != nil || seen[id] || core.ValidateToken(member.Token) != nil || members[member.Token] != 0 {
			return nil, ErrUnverified
		}
		members[member.Token] = id
		seen[id] = true
	}
	return &roster{data.GroupID, data.Epoch, data.Version, members}, nil
}
