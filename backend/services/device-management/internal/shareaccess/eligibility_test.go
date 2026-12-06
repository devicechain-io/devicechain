// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package shareaccess

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type eligibilityEnv struct {
	db     *gorm.DB
	reader Reader
}

func newEligibilityEnv(t *testing.T) *eligibilityEnv {
	t.Helper()
	db := putest.NewSQLiteDB(t, &model.Customer{}, &model.Device{}, &model.EntityRelationshipType{}, &model.EntityRelationship{})
	return &eligibilityEnv{db: db, reader: Reader{RDB: &rdb.RdbManager{Database: db}, MaxFutureSkew: 5 * time.Minute}}
}

func (e *eligibilityEnv) in(tenant string) *gorm.DB {
	return e.db.WithContext(core.WithTenant(context.Background(), tenant))
}

func (e *eligibilityEnv) customer(t *testing.T, tenant, token string) model.Customer {
	t.Helper()
	c := model.Customer{TokenReference: rdb.TokenReference{Token: token}}
	require.NoError(t, e.in(tenant).Create(&c).Error)
	return c
}

func (e *eligibilityEnv) device(t *testing.T, tenant, token string) model.Device {
	t.Helper()
	d := model.Device{TokenReference: rdb.TokenReference{Token: token}}
	require.NoError(t, e.in(tenant).Omit("DeviceType").Create(&d).Error)
	return d
}

func (e *eligibilityEnv) relationshipType(t *testing.T, tenant, token string, tracked bool) model.EntityRelationshipType {
	t.Helper()
	rt := model.EntityRelationshipType{TokenReference: rdb.TokenReference{Token: token}, Tracked: tracked}
	// Types predate every edge below, as they must: an edge names an existing type.
	rt.CreatedAt = time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	rt.UpdatedAt = rt.CreatedAt
	require.NoError(t, e.in(tenant).Create(&rt).Error)
	return rt
}

func (e *eligibilityEnv) edge(t *testing.T, tenant string, d model.Device, c model.Customer, rt model.EntityRelationshipType, at time.Time) model.EntityRelationship {
	t.Helper()
	r := model.EntityRelationship{
		TokenReference: rdb.TokenReference{Token: d.Token + "-" + c.Token + "-" + at.Format("150405")},
		SourceType:     string(entity.TypeDevice), SourceId: d.ID,
		TargetType: string(entity.TypeCustomer), TargetId: c.ID, TargetToken: c.Token,
		RelationshipTypeId: rt.ID,
	}
	r.CreatedAt = at
	require.NoError(t, e.in(tenant).Omit("RelationshipType").Create(&r).Error)
	return r
}

func (e *eligibilityEnv) ask(t *testing.T, tenant string, in sharelink.EligibilityInput) sharelink.EligibilityResult {
	t.Helper()
	out, err := e.reader.Eligibility(core.WithTenant(context.Background(), tenant), in)
	require.NoError(t, err)
	return out
}

func TestEligibilityIsTheCustomersTrackedOwnershipInOneTenant(t *testing.T) {
	e := newEligibilityEnv(t)
	owned := time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	// Two tenants with identical tokens throughout: nothing of tenant-b may answer tenant-a.
	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		e.customer(t, tenant, "acme")
		e.customer(t, tenant, "globex")
	}
	acme := e.customer(t, "tenant-a", "acme-2") // a distinct row, to show ids are honoured below
	_ = acme
	var cA, cGlobex model.Customer
	require.NoError(t, e.in("tenant-a").Where("token = ?", "acme").Take(&cA).Error)
	require.NoError(t, e.in("tenant-a").Where("token = ?", "globex").Take(&cGlobex).Error)
	tracked := e.relationshipType(t, "tenant-a", "owns", true)
	untracked := e.relationshipType(t, "tenant-a", "near", false)
	pump := e.device(t, "tenant-a", "pump-1")
	valve := e.device(t, "tenant-a", "valve-1")
	meter := e.device(t, "tenant-a", "meter-1")
	e.edge(t, "tenant-a", pump, cA, tracked, owned)
	e.edge(t, "tenant-a", valve, cA, untracked, owned)    // related, but not in the customer's scope
	e.edge(t, "tenant-a", meter, cGlobex, tracked, owned) // another customer's device
	// tenant-b: the same tokens, owned by tenant-b's acme. They must never surface in tenant-a.
	var bAcme model.Customer
	require.NoError(t, e.in("tenant-b").Where("token = ?", "acme").Take(&bAcme).Error)
	bTracked := e.relationshipType(t, "tenant-b", "owns", true)
	for _, token := range []string{"valve-1", "meter-1"} {
		e.edge(t, "tenant-b", e.device(t, "tenant-b", token), bAcme, bTracked, owned)
	}

	got := e.ask(t, "tenant-a", sharelink.EligibilityInput{
		Customer: sharelink.Ref{Token: "acme"},
		Devices:  []sharelink.Ref{{Token: "pump-1"}, {Token: "valve-1"}, {Token: "meter-1"}, {Token: "nope"}},
	})
	require.Equal(t, int64(cA.ID), got.CustomerID)
	require.Len(t, got.Devices, 1)
	require.Equal(t, sharelink.DeviceEligibility{ID: int64(pump.ID), Token: "pump-1", ReadableFrom: owned.Add(5 * time.Minute)}, got.Devices[0])

	// tenant-b's acme owns valve-1 and meter-1; tenant-a's pump-1 is not visible there.
	gotB := e.ask(t, "tenant-b", sharelink.EligibilityInput{
		Customer: sharelink.Ref{Token: "acme"}, Devices: []sharelink.Ref{{Token: "pump-1"}, {Token: "valve-1"}},
	})
	require.Equal(t, int64(bAcme.ID), gotB.CustomerID)
	require.Len(t, gotB.Devices, 1)
	require.Equal(t, "valve-1", gotB.Devices[0].Token)
}

func TestEligibilityHonoursPinnedIncarnationsAndOnlyTheCurrentOwnership(t *testing.T) {
	e := newEligibilityEnv(t)
	c := e.customer(t, "tenant-a", "acme")
	rt := e.relationshipType(t, "tenant-a", "owns", true)
	d := e.device(t, "tenant-a", "pump-1")
	first := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	old := e.edge(t, "tenant-a", d, c, rt, first)
	pinned := sharelink.EligibilityInput{Customer: sharelink.Ref{ID: int64(c.ID), Token: "acme"},
		Devices: []sharelink.Ref{{ID: int64(d.ID), Token: "pump-1"}}}
	require.Len(t, e.ask(t, "tenant-a", pinned).Devices, 1)

	// Moved away and back: the earlier period is not readable, only the edge that is live now.
	require.NoError(t, e.in("tenant-a").Delete(&old).Error)
	require.Empty(t, e.ask(t, "tenant-a", pinned).Devices, "a removed edge still granted the device")
	back := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	e.edge(t, "tenant-a", d, c, rt, back)
	got := e.ask(t, "tenant-a", pinned)
	require.Len(t, got.Devices, 1)
	require.Equal(t, back.Add(5*time.Minute), got.Devices[0].ReadableFrom)

	// A device deleted and created again with the same token is another incarnation.
	require.NoError(t, e.in("tenant-a").Delete(&d).Error)
	again := e.device(t, "tenant-a", "pump-1")
	e.edge(t, "tenant-a", again, c, rt, back.Add(time.Hour))
	require.Empty(t, e.ask(t, "tenant-a", pinned).Devices, "a re-created device answered for the pinned one")

	// A customer deleted and created again with the same token is another incarnation too.
	require.NoError(t, e.in("tenant-a").Delete(&c).Error)
	e.customer(t, "tenant-a", "acme")
	require.Zero(t, e.ask(t, "tenant-a", pinned).CustomerID, "a re-created customer answered for the pinned one")
}

func TestEligibilityStartsWhenTheTypeBecameTracked(t *testing.T) {
	e := newEligibilityEnv(t)
	c := e.customer(t, "tenant-a", "acme")
	rt := e.relationshipType(t, "tenant-a", "owns", false)
	d := e.device(t, "tenant-a", "pump-1")
	e.edge(t, "tenant-a", d, c, rt, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	in := sharelink.EligibilityInput{Customer: sharelink.Ref{Token: "acme"}, Devices: []sharelink.Ref{{Token: "pump-1"}}}
	require.Empty(t, e.ask(t, "tenant-a", in).Devices)
	madeTracked := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, e.in("tenant-a").Model(&rt).Updates(map[string]any{"tracked": true, "updated_at": madeTracked}).Error)
	got := e.ask(t, "tenant-a", in)
	require.Len(t, got.Devices, 1)
	require.True(t, got.Devices[0].ReadableFrom.Equal(madeTracked.Add(5*time.Minute)), "readable from %s", got.Devices[0].ReadableFrom)
}
