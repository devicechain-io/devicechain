// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/devicechain-io/dc-update-management/model"
)

// otaUnitBinding is one step of device-management's replacement exchange, as sent.
type otaUnitBinding struct {
	Tenant, TenantEpoch, DeviceID, Expected, Next, Operation string
}

func (in otaUnitBinding) binding() (unitswap.Binding, error) {
	epoch, e1 := time.Parse(time.RFC3339Nano, in.TenantEpoch)
	device, e2 := strconv.ParseUint(in.DeviceID, 10, strconv.IntSize)
	expected, e3 := strconv.ParseUint(in.Expected, 10, strconv.IntSize)
	next, e4 := strconv.ParseUint(in.Next, 10, strconv.IntSize)
	return unitswap.Binding{Tenant: in.Tenant, Incarnation: rdb.TenantIncarnation{Epoch: epoch, Known: true},
		DeviceID: uint(device), Expected: uint(expected), Next: uint(next), Operation: in.Operation}, errors.Join(e1, e2, e3, e4)
}

type otaUnitReceipt struct {
	value unitswap.Receipt
	open  []model.OpenPublication
}

type otaOpenPublication struct{ m model.OpenPublication }

func (r otaOpenPublication) Ticket() string { return r.m.Ticket }
func (r otaOpenPublication) PodUid() string { return r.m.PodUID }
func (r otaOpenPublication) Ended() bool    { return r.m.Ended }

func (r *otaUnitReceipt) OpenPublications() []otaOpenPublication {
	out := make([]otaOpenPublication, len(r.open))
	for i, m := range r.open {
		out[i] = otaOpenPublication{m}
	}
	return out
}

func (r *otaUnitReceipt) Tenant() string { return r.value.Tenant }
func (r *otaUnitReceipt) TenantEpoch() string {
	return r.value.Incarnation.Epoch.UTC().Format(time.RFC3339Nano)
}
func (r *otaUnitReceipt) DeviceID() string   { return decimal(r.value.DeviceID) }
func (r *otaUnitReceipt) Expected() string   { return decimal(r.value.Expected) }
func (r *otaUnitReceipt) Next() string       { return decimal(r.value.Next) }
func (r *otaUnitReceipt) Operation() string  { return r.value.Operation }
func (r *otaUnitReceipt) Owner() string      { return r.value.Owner }
func (r *otaUnitReceipt) Generation() string { return decimal(r.value.Generation) }
func (r *otaUnitReceipt) Routes() []string {
	out := make([]string, len(r.value.Routes))
	for i, route := range r.value.Routes {
		out[i] = string(route)
	}
	return out
}

func decimal(v uint) string { return strconv.FormatUint(uint64(v), 10) }

func (r *SchemaResolver) OTAFleetUnitClose(ctx context.Context, args otaUnitBinding) (*otaUnitReceipt, error) {
	var open []model.OpenPublication
	receipt, err := r.otaUnitStep(ctx, args, func(api *model.Api, ctx context.Context, b unitswap.Binding) (receipt unitswap.Receipt, err error) {
		receipt, open, err = api.CloseReplacedUnit(ctx, b)
		return receipt, err
	})
	if err != nil {
		return nil, err
	}
	receipt.open = open
	return receipt, nil
}

func (r *SchemaResolver) OTAFleetUnitRelease(ctx context.Context, args otaUnitBinding) (*otaUnitReceipt, error) {
	return r.otaUnitStep(ctx, args, (*model.Api).ReleaseReplacedUnit)
}

// otaUnitStep refuses before any database work while the exchange is switched off. The owner gate
// refuses a binding of another tenant than the request's, checks the tenant incarnation, generation
// and operation inside its own transaction, and answers only after that transaction commits.
func (r *SchemaResolver) otaUnitStep(ctx context.Context, in otaUnitBinding,
	step func(*model.Api, context.Context, unitswap.Binding) (unitswap.Receipt, error)) (*otaUnitReceipt, error) {
	api, err := r.otaFleetAPI(ctx, auth.OTAFleetHandoff)
	if err != nil {
		return nil, err
	}
	if !r.UnitExchange {
		return nil, unitswap.ErrUnavailable
	}
	b, err := in.binding()
	if err != nil {
		return nil, unitswap.ErrBlocked
	}
	receipt, err := step(api, ctx, b)
	if err != nil {
		return nil, err
	}
	return &otaUnitReceipt{value: receipt}, nil
}
