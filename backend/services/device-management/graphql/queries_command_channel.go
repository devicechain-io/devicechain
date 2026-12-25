// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/unitswap"
)

// CommandChannelAccessResolver exposes what the HTTP command endpoints learn about a device.
type CommandChannelAccessResolver struct{ M model.CommandChannelAccess }

func (r *CommandChannelAccessResolver) DeviceToken() string     { return r.M.DeviceToken }
func (r *CommandChannelAccessResolver) DeviceTypeToken() string { return r.M.DeviceTypeToken }
func (r *CommandChannelAccessResolver) CommandChannel() *string {
	if r.M.CommandChannel == "" {
		return nil
	}
	return &r.M.CommandChannel
}

type commandPullUnitResolver struct{ unit *unitswap.ResolvedUnit }

func (r *commandPullUnitResolver) Tenant() string { return r.unit.Tenant }
func (r *commandPullUnitResolver) DeviceId() string {
	return strconv.FormatUint(uint64(r.unit.DeviceID), 10)
}
func (r *commandPullUnitResolver) Generation() string {
	return strconv.FormatUint(uint64(r.unit.Generation), 10)
}

func (r *CommandChannelAccessResolver) Unit() *commandPullUnitResolver {
	if r.M.Unit == nil {
		return nil
	}
	return &commandPullUnitResolver{r.M.Unit}
}

// AuthenticateCommandChannel proves a device's access token for the HTTP command endpoints.
// Null for every way a device can fail to authenticate; an error only when the platform could
// not decide. See SDL.
func (r *SchemaResolver) AuthenticateCommandChannel(ctx context.Context, args struct {
	CredentialId string
}) (*CommandChannelAccessResolver, error) {
	// Service plane: a tenant user's token must not be able to probe device access tokens.
	if err := auth.AuthorizeService(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	access, err := r.GetApi(ctx).AuthenticateCommandChannel(ctx, args.CredentialId, time.Now())
	if err != nil || access == nil {
		return nil, err
	}
	return &CommandChannelAccessResolver{M: *access}, nil
}

// CommandPullDevices names which of the given devices take their commands over HTTP_PULL.
func (r *SchemaResolver) CommandPullDevices(ctx context.Context, args struct {
	DeviceTokens []string
}) ([]string, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	return r.GetApi(ctx).PullDevices(ctx, args.DeviceTokens)
}

// CommandGatewayResolver exposes one device's gateway.
type CommandGatewayResolver struct{ M model.CommandGateway }

func (r *CommandGatewayResolver) DeviceToken() string  { return r.M.DeviceToken }
func (r *CommandGatewayResolver) GatewayToken() string { return r.M.GatewayToken }
func (r *CommandGatewayResolver) DeviceId() string {
	return strconv.FormatUint(uint64(r.M.DeviceID), 10)
}
func (r *CommandGatewayResolver) StoreId() *string {
	if r.M.StoreID == "" {
		return nil
	}
	return &r.M.StoreID
}
func (r *CommandGatewayResolver) Enabled() bool { return r.M.Enabled }

// CommandGateways names the gateway of each given device that is behind one.
func (r *SchemaResolver) CommandGateways(ctx context.Context, args struct {
	DeviceTokens []string
}) ([]*CommandGatewayResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceRead); err != nil {
		return nil, err
	}
	found, err := r.GetApi(ctx).CommandGateways(ctx, args.DeviceTokens)
	if err != nil {
		return nil, err
	}
	out := make([]*CommandGatewayResolver, len(found))
	for i := range found {
		out[i] = &CommandGatewayResolver{M: found[i]}
	}
	return out, nil
}
