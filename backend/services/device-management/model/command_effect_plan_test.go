// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/effect"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func planFixture(t *testing.T, n int, external bool) (*decoderFixture, []*Device) {
	t.Helper()
	f, req := effectFixture(t)
	db := f.api.RDB.Database.WithContext(core.WithSystemContext(f.ctx))
	require.NoError(t, db.AutoMigrate(&DeviceReplacement{}, &rdb.PurgedTenant{}))
	f.ctx = auth.WithClaims(f.ctx, &auth.Claims{Tenant: partialUpdateTenant, Authorities: []string{"device:read", "event:read"}})
	kind := &DeviceType{ProfileId: new(f.profile().ID)}
	kind.Token = "fixture-type"
	require.NoError(t, f.api.RDB.DB(f.ctx).Create(kind).Error)
	devices := make([]*Device, n)
	for i := range devices {
		d := &Device{DeviceTypeId: kind.ID}
		d.Token = fmt.Sprintf("fixture-%d", i)
		require.NoError(t, f.api.RDB.DB(f.ctx).Create(d).Error)
		devices[i] = d
	}
	if external {
		req.ExpectedEffect = new(strings.Replace(lampEffect, "SELF", strconv.Itoa(int(devices[1].ID)), 1))
	}
	_, err := f.api.CreateCommandDefinition(f.ctx, req)
	require.NoError(t, err)
	_, err = f.publish()
	require.NoError(t, err)
	return f, devices
}

func (f *decoderFixture) resolve(ctx context.Context, tokens ...string) map[string]CommandEffect {
	return f.api.ResolveCommandEffects(ctx, tokens, "light")
}

func TestEnqueueEffectSnapshot(t *testing.T) {
	f, devices := planFixture(t, 2, false)
	db := f.api.RDB.Database
	actor, _ := auth.ClaimsFromContext(f.ctx)
	actor.TokenType = auth.TokenTypeAccess
	service := auth.WithClaims(f.ctx, &auth.Claims{TokenType: auth.TokenTypeService, Authorities: []string{"device:read"}})
	var pool gorm.ConnPool
	var queries int
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:effect_admission", func(db *gorm.DB) {
		queries++
		if pool == nil {
			pool = db.Statement.ConnPool
		}
		assert.Implements(t, (*gorm.TxCommitter)(nil), db.Statement.ConnPool)
		assert.Same(t, pool, db.Statement.ConnPool)
	}))
	a, b := devices[0].Token, devices[1].Token
	for _, tokens := range [][]string{{a}, {a, b}} {
		pool, queries = nil, 0
		rows, plans, err := f.api.EnqueueWithEffects(service, actor, tokens, "light", nil, false)
		require.NoError(t, err)
		require.Positive(t, queries)
		require.Len(t, rows, len(tokens))
		require.NotEmpty(t, plans[a].Plan)
	}
}

func TestEffectPublishedPlan(t *testing.T) {
	f, devices := planFixture(t, 2, false)
	a, b := devices[0].Token, devices[1].Token
	before := f.resolve(f.ctx, a)[a]
	p, err := effect.DecodePlan(before.Plan)
	require.NoError(t, err, before.Reason)
	require.Nil(t, p.Target.Generation)
	require.Equal(t, uint64(devices[0].ID), p.Target.DeviceID)
	require.Equal(t, p.Target, p.Sensor)
	require.Equal(t, partialUpdateTenant, p.Tenant)
	require.Equal(t, int32(1), p.Target.Version)
	require.Equal(t, before, f.resolve(f.ctx, b, a)[a])

	changed := strings.Replace(lampEffect, "20", "25", 1)
	_, err = f.api.UpdateCommandDefinition(f.ctx, "light", &CommandDefinitionUpdateRequest{ExpectedEffect: dcgraphql.OptionalStringOf(changed)})
	require.NoError(t, err)
	require.Equal(t, before, f.resolve(f.ctx, a)[a], "a draft must be inert")
	_, err = f.publish()
	require.NoError(t, err)
	next, err := effect.DecodePlan(f.resolve(f.ctx, a)[a].Plan)
	require.NoError(t, err)
	require.Equal(t, int32(2), next.Target.Version)
	require.Equal(t, float64(25), next.Definition.Change.Minimum)
	frozen, err := effect.DecodePlan(before.Plan)
	require.NoError(t, err)
	require.Equal(t, p, frozen)
	require.Equal(t, float64(20), frozen.Definition.Change.Minimum)
}

func TestEffectSensorIncarnation(t *testing.T) {
	f, devices := planFixture(t, 2, true)
	a, sensor := devices[0].Token, devices[1]
	f.api.Replacement = testBoundary{}
	db := f.api.RDB.DB(f.ctx)
	swap := &DeviceReplacement{DeviceId: sensor.ID, RetiredCredentialTokens: []byte("[]")}
	require.NoError(t, db.Create(swap).Error)
	check := f.resolve(f.ctx, a)[a]
	p, err := effect.DecodePlan(check.Plan)
	require.NoError(t, err, check.Reason)
	require.Equal(t, uint64(sensor.ID), p.Sensor.DeviceID)
	require.Equal(t, new(uint64(swap.ID)), p.Sensor.Generation)
	require.Equal(t, new(uint64(0)), p.Target.Generation)
	require.NoError(t, db.Delete(sensor).Error)
	reused := &Device{DeviceTypeId: sensor.DeviceTypeId}
	reused.Token = sensor.Token
	require.NoError(t, db.Create(reused).Error)
	require.NotEqual(t, sensor.ID, reused.ID)
	require.Equal(t, CommandEffect{Reason: EffectUnavailable}, f.resolve(f.ctx, a)[a])
}

func TestEffectHiddenSensor(t *testing.T) {
	f, devices := planFixture(t, 2, true)
	a := devices[0].Token
	require.NotEmpty(t, f.resolve(f.ctx, a)[a].Plan)
	claims := &auth.Claims{Tenant: partialUpdateTenant, Authorities: []string{"device:read", "event:read"}, ScopeAnchors: []string{"group:fixture"}}
	hidden := f.resolve(auth.WithClaims(f.ctx, claims), a)
	require.Equal(t, map[string]CommandEffect{a: {Reason: EffectUnavailable}}, hidden)
	claims.ScopeAnchors, claims.Authorities = nil, []string{"device:read"}
	require.Equal(t, hidden, f.resolve(auth.WithClaims(f.ctx, claims), a))
}

func TestEffectBatchReads(t *testing.T) {
	f, devices := planFixture(t, 50, false)
	var reads int
	require.NoError(t, f.api.RDB.Database.Callback().Query().After("gorm:query").Register("test:effect_reads", func(*gorm.DB) {
		reads++
	}))
	a := devices[0].Token
	f.api.EffectChecks = false
	require.Equal(t, CommandEffect{Reason: ErrEffectChecksDisabled}, f.resolve(f.ctx, a)[a])
	require.Zero(t, reads)
	f.api.EffectChecks = true
	require.Equal(t, EffectAbsent, f.api.ResolveCommandEffects(f.ctx, []string{a}, "other")[a].Reason)
	absent := reads
	reads = 0
	single := f.resolve(f.ctx, a)[a]
	require.NotEmpty(t, single.Plan)
	require.Greater(t, reads, absent)
	one := reads
	reads = 0
	var tokens []string
	for _, d := range devices {
		tokens = append(tokens, d.Token)
	}
	batch := f.resolve(f.ctx, tokens...)
	require.Equal(t, one, reads)
	require.Equal(t, single, batch[a])
	for _, d := range devices {
		require.NotEmpty(t, batch[d.Token].Plan)
	}
}

func TestEffectBatchVersions(t *testing.T) {
	f, devices := planFixture(t, 2, false)
	seedDeviceProfile(t, f.api, f.ctx, "other")
	_, err := f.api.PublishDeviceProfile(f.ctx, "other", nil, nil, "tester")
	require.NoError(t, err)
	_, err = f.api.CreateMetricDefinition(f.ctx, &MetricDefinitionCreateRequest{
		DeviceProfileToken: "other", Token: "other-power", MetricKey: "watts", DataType: "DOUBLE", Unit: new("W"),
	})
	require.NoError(t, err)
	_, err = f.api.CreateCommandDefinition(f.ctx, &CommandDefinitionCreateRequest{
		DeviceProfileToken: "other", Token: "other-light", CommandKey: "light", ExpectedEffect: new(lampEffect),
	})
	require.NoError(t, err)
	v, err := f.api.PublishDeviceProfile(f.ctx, "other", nil, nil, "tester")
	require.NoError(t, err)
	db := f.api.RDB.DB(f.ctx)
	kind := &DeviceType{ProfileId: &v.DeviceProfileId}
	kind.Token = "other-type"
	require.NoError(t, db.Create(kind).Error)
	require.NoError(t, db.Model(devices[1]).Update("device_type_id", kind.ID).Error)
	at := time.Unix(100, 0).UTC()
	require.NoError(t, db.Create(&rdb.PurgedTenant{Token: partialUpdateTenant, Epoch: at, CompletedAt: new(at.Add(time.Hour))}).Error)
	a, b := devices[0].Token, devices[1].Token
	batch := f.resolve(f.ctx, a, b)
	p, err := effect.DecodePlan(batch[a].Plan)
	require.NoError(t, err)
	q, err := effect.DecodePlan(batch[b].Plan)
	require.NoError(t, err)
	require.Equal(t, at, q.Epoch)
	require.Equal(t, int32(1), p.Target.Version)
	require.Equal(t, int32(2), q.Target.Version)
	require.NotEqual(t, p.MetricID, q.MetricID)
	require.Equal(t, batch[b], f.resolve(f.ctx, b)[b])
}
