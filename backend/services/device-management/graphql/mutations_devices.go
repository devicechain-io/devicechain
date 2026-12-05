// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/graph-gophers/graphql-go"
)

// Create a new device type.
func (r *SchemaResolver) CreateDeviceType(ctx context.Context, args struct {
	Request *model.DeviceTypeCreateRequest
}) (*DeviceTypeResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	created, err := api.CreateDeviceType(ctx, args.Request)
	if err != nil {
		return nil, err
	}

	dt := &DeviceTypeResolver{
		M: *created,
		S: r,
		C: ctx,
	}
	return dt, nil
}

// Update an existing device type. The request is a PARTIAL update: a field the
// caller omitted is left alone, an explicit null clears it, a value sets it.
//
// Request is declared non-null in the schema and therefore a VALUE here, not a
// pointer — graphql-go refuses a pointer field for a required argument. That is
// the right contract anyway: an update naming no fields at all is a caller error,
// not a no-op to be absorbed silently.
func (r *SchemaResolver) UpdateDeviceType(ctx context.Context, args struct {
	Token            string
	Request          model.DeviceTypeUpdateRequest
	BreakGlassReason *string
}) (*DeviceTypeResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}

	// Route through the caching decorator: attaching/detaching/changing the
	// profile (ADR-045) changes what the ingest path resolves for this type, so
	// the update must evict the type's cached metric definitions.
	api := r.GetCachedApi(ctx)
	updated, err := api.UpdateDeviceTypeWithBreakGlass(ctx, args.Token, &args.Request, args.BreakGlassReason)
	if err != nil {
		return nil, err
	}

	dt := &DeviceTypeResolver{
		M: *updated,
		S: r,
		C: ctx,
	}
	return dt, nil
}

// Create a new device.
func (r *SchemaResolver) CreateDevice(ctx context.Context, args struct {
	Request            *model.DeviceCreateRequest
	OverrideQuarantine *bool
	DeletionGeneration *graphql.ID
}) (*DeviceResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	var created *model.Device
	var err error
	if args.OverrideQuarantine != nil && *args.OverrideQuarantine {
		if args.DeletionGeneration == nil {
			return nil, &model.InvalidArgumentError{Msg: "a deletion generation is required to override quarantine"}
		}
		generation, parseErr := strconv.ParseInt(string(*args.DeletionGeneration), 10, 64)
		if parseErr != nil || generation <= 0 {
			return nil, &model.InvalidArgumentError{Msg: "invalid device token deletion generation"}
		}
		created, err = api.CreateDeviceWithTokenOverride(ctx, args.Request, generation)
	} else {
		created, err = api.CreateDevice(ctx, args.Request)
	}
	if err != nil {
		return nil, err
	}

	dt := &DeviceResolver{
		M: *created,
		S: r,
		C: ctx,
	}
	return dt, nil
}

// Create many devices in one transaction from a template (bulk fleet
// provisioning). The server renders the batch from the request's templates and
// creates them all-or-nothing — an invalid template, a rendered token that
// collides within the batch or with an existing device, or an unknown device
// type fails them all.
func (r *SchemaResolver) CreateDevices(ctx context.Context, args struct {
	Request model.DeviceBulkCreateRequest
}) ([]*DeviceResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	created, err := api.CreateDevicesFromTemplate(ctx, &args.Request)
	if err != nil {
		var quarantined *model.TokenQuarantinedError
		if errors.As(err, &quarantined) {
			return nil, quarantined
		}
		return nil, err
	}
	resolvers := make([]*DeviceResolver, 0, len(created))
	for _, c := range created {
		resolvers = append(resolvers, &DeviceResolver{M: *c, S: r, C: ctx})
	}
	return resolvers, nil
}

func (r *SchemaResolver) RecoverDeletedCertificateToken(ctx context.Context, args struct {
	DeviceToken            string
	CertificateFingerprint string
	DeletionGeneration     graphql.ID
}) (bool, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return false, err
	}
	generation, err := strconv.ParseInt(string(args.DeletionGeneration), 10, 64)
	if err != nil || generation <= 0 {
		return false, &model.InvalidArgumentError{Msg: "invalid device token deletion generation"}
	}
	return r.GetApi(ctx).RecoverDeletedCertificateToken(ctx, args.DeviceToken, args.CertificateFingerprint, generation)
}

type deviceTokenQuarantineResolver struct {
	generation  graphql.ID
	quarantined bool
	availableAt *string
}

func (r *deviceTokenQuarantineResolver) DeletionGeneration() graphql.ID { return r.generation }
func (r *deviceTokenQuarantineResolver) Quarantined() bool              { return r.quarantined }
func (r *deviceTokenQuarantineResolver) AvailableAt() *string           { return r.availableAt }

func (r *SchemaResolver) DeviceTokenQuarantine(ctx context.Context, args struct{ Token string }) (*deviceTokenQuarantineResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	row, refusal, err := r.GetApi(ctx).DeviceTokenQuarantineStatus(ctx, args.Token)
	if err != nil || row == nil {
		return nil, err
	}
	var availableAt *string
	if refusal != nil && !refusal.AvailableAt.IsZero() {
		value := refusal.AvailableAt.UTC().Format(time.RFC3339Nano)
		availableAt = &value
	}
	return &deviceTokenQuarantineResolver{
		generation:  graphql.ID(strconv.FormatInt(row.Generation, 10)),
		quarantined: refusal != nil,
		availableAt: availableAt,
	}, nil
}

func (r *SchemaResolver) ResetDeviceCertificates(ctx context.Context, args struct {
	DeviceToken string
}) (int32, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return 0, err
	}
	removed, err := r.GetApi(ctx).ResetDeviceCertificates(ctx, args.DeviceToken)
	return int32(removed), err
}

// Update an existing device.
// The request is a PARTIAL update: a field the caller omitted is left alone, an
// explicit null clears it, a value sets it. It is declared non-null in the schema and
// is therefore a VALUE here, not a pointer — graphql-go refuses a pointer field for a
// required argument.
//
// 🔴 Non-null refuses a MISSING request (`request: null`), not an EMPTY one. `{}` is a
// perfectly good non-null input object, and it is accepted as a no-op — which is the
// correct reading of "change nothing", and what the harness's
// EmptyRequestChangesNothing asserts. An earlier version of this comment claimed an
// update naming no fields was a caller error; nothing enforced that, and nothing
// should.
func (r *SchemaResolver) UpdateDevice(ctx context.Context, args struct {
	Token            string
	Request          model.DeviceUpdateRequest
	BreakGlassReason *string
}) (*DeviceResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	updated, err := api.UpdateDeviceWithBreakGlass(ctx, args.Token, &args.Request, args.BreakGlassReason)
	if err != nil {
		return nil, err
	}

	dt := &DeviceResolver{
		M: *updated,
		S: r,
		C: ctx,
	}
	return dt, nil
}

// Put a device behind a gateway device. The model owns every rule; this only authorizes.
//
// The authority is the one that manages device credentials (device:write): assigning a gateway
// gives it the same standing over the device as issuing the device a credential. Authorize
// refuses a member limited to part of the tenant outright, so both devices are necessarily in
// the caller's scope: a scoped caller cannot reach this at all.
func (r *SchemaResolver) AssignDeviceGateway(ctx context.Context, args struct {
	DeviceToken  string
	GatewayToken string
}) (*DeviceResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	updated, err := r.GetApi(ctx).AssignDeviceGateway(ctx, args.DeviceToken, args.GatewayToken)
	if err != nil {
		return nil, err
	}
	return &DeviceResolver{M: *updated, S: r, C: ctx}, nil
}

// Take a device out from behind its gateway.
func (r *SchemaResolver) ClearDeviceGateway(ctx context.Context, args struct {
	DeviceToken string
}) (*DeviceResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	updated, err := r.GetApi(ctx).ClearDeviceGateway(ctx, args.DeviceToken)
	if err != nil {
		return nil, err
	}
	return &DeviceResolver{M: *updated, S: r, C: ctx}, nil
}

// Import devices from rows, one transaction per row, reporting the outcome of each. The
// model owns every rule; this only authorizes. Rows (and the credential secrets they may
// carry) are passed through and never logged here.
func (r *SchemaResolver) ImportDevices(ctx context.Context, args struct {
	Rows   []*model.DeviceImportRow
	Mode   string
	DryRun bool
}) (*DeviceImportResultResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}

	api := r.GetApi(ctx)
	result, err := api.ImportDevices(ctx, args.Rows, args.Mode, args.DryRun)
	if err != nil {
		return nil, err
	}
	return &DeviceImportResultResolver{M: result}, nil
}
