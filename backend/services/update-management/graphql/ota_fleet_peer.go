// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-update-management/model"
)

type otaFleetRequest struct {
	SourceInstance, OperationID, LineID, TenantEpoch string
	DeviceToken, DeviceIncarnation, ArtifactID       string
	ArtifactToken, Digest, Component, MinimumTrust   string
	SignerToken                                      string
	UnitGeneration                                   *string
}

func (in otaFleetRequest) request() (model.OTAAssignmentRequest, error) {
	op, e1 := strconv.ParseInt(in.OperationID, 10, 64)
	line, e2 := strconv.ParseInt(in.LineID, 10, 64)
	epoch, e3 := time.Parse(time.RFC3339Nano, in.TenantEpoch)
	device, e4 := strconv.ParseInt(in.DeviceIncarnation, 10, 64)
	artifact, e5 := strconv.ParseUint(in.ArtifactID, 10, strconv.IntSize)
	var generation sql.NullInt64
	var e6 error
	if in.UnitGeneration != nil {
		generation.Int64, e6 = strconv.ParseInt(*in.UnitGeneration, 10, 64)
		generation.Valid = true
	}
	return model.OTAAssignmentRequest{
		OTAReceiptKey: model.OTAReceiptKey{SourceInstance: in.SourceInstance, OperationID: op, LineID: line, TenantEpoch: epoch}, DeviceToken: in.DeviceToken, DeviceIncarnation: device,
		UnitGeneration: generation,
		OTAArtifactIdentity: model.OTAArtifactIdentity{ArtifactID: uint(artifact), ArtifactToken: in.ArtifactToken,
			Digest: in.Digest, Component: in.Component, MinimumTrust: in.MinimumTrust, SignerToken: in.SignerToken},
	}, errors.Join(e1, e2, e3, e4, e5, e6)
}

type otaFleetDecision struct{ value model.OTAAssignmentDecision }

func (r *otaFleetDecision) AssignmentToken() string { return r.value.AssignmentToken }
func (r *otaFleetDecision) AttemptToken() string    { return r.value.AttemptToken }
func (r *otaFleetDecision) RefusalCode() string     { return r.value.RefusalCode }
func (r *otaFleetDecision) RefusalDetail() string   { return r.value.RefusalDetail }

func (r *SchemaResolver) OTAFleetReceipt(ctx context.Context, args struct{ Request otaFleetRequest }) (*otaFleetDecision, error) {
	api, err := r.otaFleetAPI(ctx, auth.OTAFleetHandoff)
	if err != nil {
		return nil, err
	}
	req, err := args.Request.request()
	if err != nil {
		return nil, err
	}
	decision, err := api.ReadOTAReceipt(ctx, req)
	if decision == nil || err != nil {
		return nil, err
	}
	return &otaFleetDecision{*decision}, nil
}

func (r *SchemaResolver) OTAFleetHandoff(ctx context.Context, args struct{ Request otaFleetRequest }) (*otaFleetDecision, error) {
	api, err := r.otaFleetAPI(ctx, auth.OTAFleetHandoff)
	if err != nil {
		return nil, err
	}
	req, err := args.Request.request()
	if err != nil {
		return nil, err
	}
	decision, err := api.AssignWithOTAReceipt(ctx, req)
	return &otaFleetDecision{decision}, err
}

type otaFleetStatus struct{ ota.FleetAttemptStatus }

func (s *otaFleetStatus) State() string         { return string(s.FleetAttemptStatus.State) }
func (s *otaFleetStatus) Version() string       { return strconv.FormatInt(s.FleetAttemptStatus.Version, 10) }
func (s *otaFleetStatus) FailureCode() string   { return s.FleetAttemptStatus.FailureCode }
func (s *otaFleetStatus) FailureDetail() string { return s.FleetAttemptStatus.FailureDetail }

func (r *SchemaResolver) OTAFleetAttemptStatus(ctx context.Context, args struct {
	Request                       otaFleetRequest
	AssignmentToken, AttemptToken string
}) (*otaFleetStatus, error) {
	api, err := r.otaFleetAPI(ctx, auth.OTAFleetHandoff)
	if err != nil {
		return nil, err
	}
	req, err := args.Request.request()
	if err != nil {
		return nil, err
	}
	status, err := api.ReadOTAAttemptStatus(ctx, req.OTAReceiptKey, args.AssignmentToken, args.AttemptToken)
	if status == nil || err != nil {
		return nil, err
	}
	return &otaFleetStatus{*status}, nil
}
