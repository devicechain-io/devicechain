// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type countingDesiredPublisher struct{ n int }

func (p *countingDesiredPublisher) PublishDesiredConfiguration(context.Context, string, *DeviceConfigurationRevision) DesiredPublishResult {
	p.n++
	return DesiredPublishResult{Outcome: DesiredSentAndFlushed}
}

// BenchmarkDMDesiredPublishNoClosure times the desired-configuration publish boundary for a
// tenant that has no route record: the cost every ordinary delivery pays for the fence. The
// build as shipped (dormant) must pay nothing; one that enforces claims pays the fence.
//
//	DC_IT_PGHOST=127.0.0.1 go test -tags integration -run '^$' -bench DMDesiredPublishNoClosure -benchtime 3000x -count 5 ./model/
func BenchmarkDMDesiredPublishNoClosure(b *testing.B) {
	api := NewApi(postgresRdbManagerWithMigrations(b, "dcroutebench", schema.Migrations))
	publisher := &countingDesiredPublisher{}
	api.DeviceDesiredPublisher = publisher
	ctx := core.WithTenant(context.Background(), uuid.NewString())
	_, err := api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(b, err)
	_, err = api.CreateDevice(ctx, &DeviceCreateRequest{Token: "device", DeviceTypeToken: "sensor"})
	require.NoError(b, err)
	rev := desiredRouteRevision(b, api, ctx, "device")
	for _, enforcing := range []bool{false, true} {
		name := "dormant"
		if enforcing {
			name = "enforcing"
		}
		b.Run(name, func(b *testing.B) {
			oldClaims, oldRoutes := attributeClaimsEnabled, routeExclusionEnabled
			attributeClaimsEnabled, routeExclusionEnabled = enforcing, enforcing
			defer func() { attributeClaimsEnabled, routeExclusionEnabled = oldClaims, oldRoutes }()
			publisher.n = 0
			b.ResetTimer()
			for range b.N {
				if err := api.sendDesiredConfiguration(ctx, "device", rev); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if publisher.n != b.N {
				b.Fatalf("published %d of %d", publisher.n, b.N)
			}
		})
	}
}
