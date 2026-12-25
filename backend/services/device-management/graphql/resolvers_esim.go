// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
)

type ESIMInventoryResolver struct {
	inventory model.ESIMInventory
	showIDs   bool
}

func (r *DeviceResolver) ESIM(ctx context.Context) *ESIMInventoryResolver {
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceRead); err != nil || r.M.ESIM.ObservedAt == nil {
		return nil
	}
	_, err := auth.AuthorizeScoped(ctx, auth.DeviceESIMIdentifiersRead)
	return &ESIMInventoryResolver{inventory: r.M.ESIM, showIDs: err == nil}
}

func (r *ESIMInventoryResolver) EID() *string   { return r.identifier(r.inventory.EID) }
func (r *ESIMInventoryResolver) ICCID() *string { return r.identifier(r.inventory.ICCID) }

func (r *ESIMInventoryResolver) identifier(id *string) *string {
	if id == nil || r.showIDs {
		return id
	}
	masked := "****"
	if len(*id) >= 4 {
		masked += (*id)[len(*id)-4:]
	}
	return &masked
}

func (r *ESIMInventoryResolver) ActiveProfile() *string { return r.inventory.ActiveProfile }
func (r *ESIMInventoryResolver) ConnectivityProvider() *string {
	return r.inventory.ConnectivityProvider
}
func (r *ESIMInventoryResolver) Source() string { return string(r.inventory.Source) }
func (r *ESIMInventoryResolver) ObservedAt() string {
	return *util.FormatTime(*r.inventory.ObservedAt)
}

// SeedDeviceEsim also requires exact-match authority: even a boolean write
// result with a CONFLICT error would otherwise let callers probe identifiers.
func (r *SchemaResolver) SeedDeviceEsim(ctx context.Context, args struct {
	Request struct {
		DeviceToken          string
		EID                  *string
		ICCID                *string
		ActiveProfile        *string
		ConnectivityProvider *string
	}
}) (bool, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return false, err
	}
	if _, err := auth.AuthorizeScoped(ctx, auth.DeviceESIMIdentifiersRead); err != nil {
		return false, err
	}
	in := args.Request
	return r.GetApi(ctx).SeedDeviceESIM(ctx, in.DeviceToken, model.ESIMInventory{
		EID: in.EID, ICCID: in.ICCID, ActiveProfile: in.ActiveProfile, ConnectivityProvider: in.ConnectivityProvider,
	})
}
