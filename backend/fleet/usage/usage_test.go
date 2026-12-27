// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devicechain-io/dc-microservice/usagereport"
)

// cluster answers reads from published reports, or with err.
type cluster struct {
	client.Reader
	docs map[string][]byte
	err  error
	// reading runs before each read.
	reading func()
	// live is the UID of the enrollment the endpoint serves.
	live string
	// gone names the slots without a ConfigMap.
	gone map[int]bool
}

func (c *cluster) Get(_ context.Context, key client.ObjectKey, object client.Object, _ ...client.GetOption) error {
	if c.reading != nil {
		c.reading()
	}
	if c.err != nil {
		return c.err
	}
	if key.Namespace != "dci-acme" {
		return apierrors.NewNotFound(schema.GroupResource{}, key.Name)
	}
	for slot := range c.gone {
		if key.Name == usagereport.ConfigMapName("acme", slot) {
			return apierrors.NewNotFound(schema.GroupResource{}, key.Name)
		}
	}
	object.(*corev1.ConfigMap).BinaryData = map[string][]byte{usagereport.Key: c.docs[key.Name]}
	return nil
}

// verified stands in for provider.VerifiedRead, which has its own tests.
func (c *cluster) verified(_ context.Context, _ client.Reader, read func() error) string {
	before := c.live
	if err := read(); err != nil || c.live != before {
		return ""
	}
	return c.live
}

func (c *cluster) publish(t *testing.T, day string, at time.Time, tenants ...usagereport.Tenant) {
	t.Helper()
	raw, err := usagereport.Encode(usagereport.Report{Instance: "acme", Day: day, PublishedAt: at, Tenants: tenants})
	require.NoError(t, err)
	parsed, err := time.Parse(time.DateOnly, day)
	require.NoError(t, err)
	c.docs[usagereport.ConfigMapName("acme", usagereport.Slot(parsed))] = raw
}

type usageFixture struct {
	*Store
	*cluster
	t   *testing.T
	at  time.Time
	row *gorm.DB
}

func newFixture(t *testing.T) *usageFixture {
	db := openDB(t)
	f := &usageFixture{Store: NewStore(db), cluster: &cluster{docs: map[string][]byte{}, live: "e1"}, t: t, row: db,
		at: time.Date(2026, 12, 5, 6, 0, 0, 0, time.UTC)}
	f.now = func() time.Time { return f.at }
	return f
}

func (f *usageFixture) collect() {
	f.t.Helper()
	require.NoError(f.t, f.CollectCluster(f.t.Context(), "p", "east", f.cluster, f.verified))
}

func TestAReplacedEnrollmentDuringTheReadStoresNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	f.reading = func() {
		require.NoError(t, f.row.Exec("UPDATE provider_clusters SET registered_enrollment_uid='e2', current_enrollment_uid='e2'").Error)
	}
	f.collect()
	require.Zero(t, f.rows())
}

func (f *usageFixture) rows() (n int64) {
	f.t.Helper()
	require.NoError(f.t, f.row.Model(&dayRow{}).Count(&n).Error)
	return n
}

func TestAnotherClusterBehindTheSameEndpointStoresNothing(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	// The inventory has not noticed: the database still names e1.
	f.live = "other"
	f.collect()
	require.Zero(t, f.rows())
	f.live = "e1"
	f.reading = func() { f.live = "other" }
	f.collect()
	require.Zero(t, f.rows(), "switched during the read")
	f.live, f.reading = "e1", nil
	f.collect()
	require.EqualValues(t, 1, f.rows())
}

func TestOneDayNeverHoldsMoreThanTheTenantLimit(t *testing.T) {
	f := newFixture(t)
	f.seed(t, maxHeld)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "b", EventsIngested: count(1)})
	f.collect()
	require.EqualValues(t, maxHeld, f.rows())
	var source Source
	require.NoError(t, f.row.First(&source).Error)
	require.Equal(t, ProblemDamaged, source.Problem)
	require.Positive(t, 31*maxHeld*int64(100_000_000_000), "a full month of the highest figures fits 64 bits")
	source = Source{ProjectID: "p", ClusterID: "east", InstanceName: "acme", EnrollmentUID: "e1"}
	require.ErrorIs(t, f.Apply(t.Context(), source, usagereport.Report{Instance: "acme", Day: "2026-12-02", PublishedAt: f.at,
		Tenants: make([]usagereport.Tenant, usagereport.MaxTenants+1)}), errRefused)
	// A tenant that is already held is still corrected.
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a0", EventsIngested: count(0)})
	f.collect()
	var kept dayRow
	require.NoError(t, f.row.First(&kept, "tenant = 'a0'").Error)
	require.Equal(t, count(0), kept.EventsIngested)
}

// seed stores a day that already holds n tenants with the highest valid figure.
func (f *usageFixture) seed(t *testing.T, n int) {
	t.Helper()
	require.NoError(t, f.row.Exec(`INSERT INTO provider_usage_days (project_id, cluster_id, instance_name, tenant, epoch, day, events_ingested)
		WITH RECURSIVE n(i) AS (SELECT 0 UNION ALL SELECT i + 1 FROM n WHERE i + 1 < ?)
		SELECT 'p', 'east', 'acme', 'a' || i, '', '2026-12-01', 100000000000 FROM n`, n).Error)
}
