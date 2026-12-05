// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sharecheck

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/sharelink"
)

type PublicReader struct {
	client          Querier
	eligibilityURL  string
	measurementsURL string
}

func NewPublicReader(client Querier, eligibilityURL, measurementsURL string) *PublicReader {
	return &PublicReader{client: client, eligibilityURL: eligibilityURL, measurementsURL: measurementsURL}
}

func (r *PublicReader) Eligible(ctx context.Context, tenant string, input sharelink.Eligibility) (bool, error) {
	var output struct{ Eligible *bool }
	err := r.client.Query(ctx, r.eligibilityURL, tenant, sharelink.VerifyDocument, map[string]any{"input": input}, &output)
	if err != nil {
		return false, err
	}
	if output.Eligible == nil {
		return false, errors.New("share eligibility answer is incomplete")
	}
	return *output.Eligible, nil
}

func (r *PublicReader) Measurements(ctx context.Context, tenant string, input sharelink.Read) ([][]sharelink.Point, error) {
	var output struct{ Readings [][]sharelink.Point }
	err := r.client.Query(ctx, r.measurementsURL, tenant, sharelink.ReadDocument, map[string]any{"input": input}, &output)
	return output.Readings, err
}
