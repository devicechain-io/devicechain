// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	util "github.com/devicechain-io/dc-microservice/graphql"
	gql "github.com/graph-gophers/graphql-go"
)

type certificateRenewalResolver struct {
	model.DeviceCertificateRenewal
}

func (r *certificateRenewalResolver) Id() gql.ID { return gql.ID(fmt.Sprint(r.ID)) }

func (r *certificateRenewalResolver) PredecessorToken() string {
	return r.DeviceCertificateRenewal.PredecessorToken
}

func (r *certificateRenewalResolver) ReplacementToken() string {
	return r.DeviceCertificateRenewal.ReplacementToken
}

func (r *certificateRenewalResolver) PredecessorFingerprint() string {
	return r.DeviceCertificateRenewal.PredecessorFingerprint
}

func (r *certificateRenewalResolver) ReplacementFingerprint() string {
	return r.DeviceCertificateRenewal.ReplacementFingerprint
}

func (r *certificateRenewalResolver) PredecessorExpiresAt() string {
	return r.DeviceCertificateRenewal.PredecessorExpiresAt.UTC().Format(time.RFC3339Nano)
}

func (r *certificateRenewalResolver) CreatedAt() string {
	return r.DeviceCertificateRenewal.CreatedAt.UTC().Format(time.RFC3339Nano)
}

func (r *certificateRenewalResolver) FirstUsedAt() *string {
	return util.FormatTime(r.DeviceCertificateRenewal.FirstUsedAt.Time)
}

func (r *certificateRenewalResolver) RetiredAt() *string {
	return util.FormatTime(r.DeviceCertificateRenewal.RetiredAt.Time)
}

func (r *certificateRenewalResolver) SupersededAt() *string {
	return util.FormatTime(r.DeviceCertificateRenewal.SupersededAt.Time)
}

func (r *certificateRenewalResolver) KeyChanged() bool {
	return r.DeviceCertificateRenewal.KeyChanged
}

func (r *SchemaResolver) DeviceCertificateRenewals(ctx context.Context, args struct {
	DeviceToken string
	BeforeId    *gql.ID
	PageSize    *int32
}) ([]*certificateRenewalResolver, error) {
	if err := auth.Authorize(ctx, auth.DeviceWrite); err != nil {
		return nil, err
	}
	var beforeID *uint
	if args.BeforeId != nil {
		ids, err := util.AsUintIds([]string{string(*args.BeforeId)})
		if err != nil {
			return nil, err
		}
		beforeID = &ids[0]
	}
	var size int32
	if args.PageSize != nil {
		size = *args.PageSize
	}
	rows, err := r.GetApi(ctx).DeviceCertificateRenewals(ctx, args.DeviceToken, beforeID, size)
	if err != nil {
		return nil, err
	}
	result := make([]*certificateRenewalResolver, 0, len(rows))
	for _, row := range rows {
		result = append(result, &certificateRenewalResolver{DeviceCertificateRenewal: row})
	}
	return result, nil
}
