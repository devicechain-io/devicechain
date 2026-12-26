// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usage

import (
	"context"
	"errors"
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

func (f *usageFixture) month() Month {
	f.t.Helper()
	m, err := f.Month(f.t.Context(), "p", "2026-12")
	require.NoError(f.t, err)
	return m
}

func TestMonthShowsMissingDaysAndNeverCountsThemAsZero(t *testing.T) {
	f := newFixture(t)
	f.collect()
	m := f.month()
	require.Equal(t, 4, m.ClosedDays)
	require.Nil(t, m.Instances[0].Totals.EventsIngested.Total, "nothing sealed is unknown, not zero")
	require.Equal(t, 4, m.Instances[0].Totals.EventsIngested.MissingDays)

	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10), RegisteredDevices: count(3)},
		usagereport.Tenant{Token: "b", EventsIngested: count(0)})
	f.publish(t, "2026-12-02", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(5), RegisteredDevices: count(4)})
	f.publish(t, "2026-12-03", f.at, usagereport.Tenant{Token: "a", RegisteredDevices: count(4)})
	f.collect()
	m = f.month()
	got := m.Instances[0]
	require.Equal(t, Total{count(15), 2, 2}, got.Totals.EventsIngested)
	require.Equal(t, Total{count(11), 2, 2}, got.Totals.RegisteredDeviceDays, "b has no figure for day 1")
	require.Nil(t, got.Totals.CommandsAccepted.Total)
	require.Equal(t, []string{"2026-12-04"}, got.UnreportedDays)
	require.Equal(t, Day{Day: "2026-12-02", EventsIngested: count(5), RegisteredDevices: count(4), Missing: []string{figureCommands}}, m.Days[1])
	require.Equal(t, []string{figureEvents, figureDevices, figureCommands}, m.Days[3].Missing)
	require.Equal(t, NotAvailable, m.NotAvailable)

	tenants, err := f.Tenants(t.Context(), "p", "2026-12", "east", "acme", "", 1)
	require.NoError(t, err)
	require.Len(t, tenants, 1)
	require.Equal(t, Total{count(15), 2, 2}, tenants[0].Totals.EventsIngested)
	tenants, err = f.Tenants(t.Context(), "p", "2026-12", "east", "acme", tenants[0].Cursor(), 10)
	require.NoError(t, err)
	require.Len(t, tenants, 1)
	require.Equal(t, Total{count(0), 1, 1}, tenants[0].Totals.EventsIngested, "absent days are not missing, a sealed zero counts")

	detail, err := f.Tenant(t.Context(), "p", "2026-12", "east", "acme", "b", "")
	require.NoError(t, err)
	require.Equal(t, []string{"reported", "absent", "absent", "missing"},
		[]string{detail.Days[0].State, detail.Days[1].State, detail.Days[2].State, detail.Days[3].State})
	_, err = f.Tenant(t.Context(), "p", "2026-12", "east", "acme", "nobody", "")
	require.ErrorIs(t, err, ErrNotFound)
	other, err := f.Month(t.Context(), "q", "2026-12")
	require.NoError(t, err)
	require.Empty(t, other.Instances, "another project sees nothing")
}

func TestCollectingAgainCountsOnceAndCorrectionsLeaveATrace(t *testing.T) {
	f := newFixture(t)
	first := f.at
	f.publish(t, "2026-12-01", first, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	f.collect()
	f.collect()
	// The instance is enrolled again and its Instance object re-created. It stays one source.
	require.NoError(t, f.row.Exec("UPDATE provider_clusters SET registered_enrollment_uid='e2', current_enrollment_uid='e2'").Error)
	require.NoError(t, f.row.Exec("INSERT INTO provider_instances VALUES ('p', 'east', 'e2', 'acme', 'u2', false)").Error)
	f.live = "e2"
	f.collect()
	require.Len(t, f.month().Instances, 1)
	require.EqualValues(t, 10, *f.month().Instances[0].Totals.EventsIngested.Total)

	f.at = first.Add(2 * time.Hour)
	f.publish(t, "2026-12-01", first.Add(time.Hour), usagereport.Tenant{Token: "a", EventsIngested: count(12), CommandsAccepted: count(1)})
	f.collect()
	// An older publication and a missing figure change nothing.
	f.publish(t, "2026-12-01", first, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	f.collect()
	f.publish(t, "2026-12-01", first.Add(2*time.Hour), usagereport.Tenant{Token: "a", CommandsAccepted: count(1)})
	f.collect()
	require.EqualValues(t, 12, *f.month().Instances[0].Totals.EventsIngested.Total)
	detail, err := f.Tenant(t.Context(), "p", "2026-12", "east", "acme", "a", "")
	require.NoError(t, err)
	require.Len(t, detail.Corrections, 1, "a first value is not a correction")
	require.Equal(t, Correction{"2026-12-01", "eventsIngested", 10, 12, f.at}, detail.Corrections[0])
	tenants, err := f.Tenants(t.Context(), "p", "2026-12", "east", "acme", "", 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, tenants[0].Corrections)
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

func TestAMissingSlotDoesNotHideTheOthers(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	day, _ := time.Parse(time.DateOnly, "2026-12-01")
	f.gone = map[int]bool{(usagereport.Slot(day) + usagereport.Slots - 1) % usagereport.Slots: true, 0: true}
	f.collect()
	got := f.month().Instances[0]
	require.Equal(t, ProblemDamaged, got.Problem)
	require.NotNil(t, got.Totals.EventsIngested.Total)
	require.EqualValues(t, 10, *got.Totals.EventsIngested.Total)
}

func TestAnUnverifiedOrUnreachableClusterShowsAsSuch(t *testing.T) {
	f := newFixture(t)
	f.collect()
	require.Equal(t, ProblemNone, f.month().Instances[0].Problem)
	for change, want := range map[string]Problem{
		"connected = false, enrollment_verified = false, current_enrollment_uid = ''":  ProblemUnreachable,
		"connected = true, enrollment_verified = false, current_enrollment_uid = 'e1'": ProblemUnverified,
		"connected = true, enrollment_verified = true, current_enrollment_uid = 'e2'":  ProblemUnverified,
	} {
		require.NoError(t, f.row.Exec("UPDATE provider_clusters SET "+change).Error)
		collected := f.at
		f.at = f.at.Add(time.Hour)
		f.collect()
		got := f.month().Instances[0]
		require.Equal(t, want, got.Problem, change)
		require.EqualValues(t, 3600, *got.AgeSeconds, "the time of the last good read stays")
		f.at = collected
	}
}

func TestAReportFromTheFutureDoesNotFreezeTheDay(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "2026-12-01", f.at.AddDate(70, 0, 0), usagereport.Tenant{Token: "a", EventsIngested: count(99)})
	f.publish(t, "2026-12-05", f.at.AddDate(0, 0, 1), usagereport.Tenant{Token: "a", EventsIngested: count(99)})
	f.collect()
	require.Zero(t, f.rows())
	require.Equal(t, ProblemDamaged, f.month().Instances[0].Problem)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	f.collect()
	require.EqualValues(t, 10, *f.month().Instances[0].Totals.EventsIngested.Total)
}

// Each publication names other tenants, and the store keeps those it no longer names.
func TestTenantsKeptFromEarlierReportsDoNotBlockACorrection(t *testing.T) {
	f := newFixture(t)
	f.seed(t, usagereport.MaxTenants)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a0", EventsIngested: count(7)}, usagereport.Tenant{Token: "b", EventsIngested: count(3)})
	f.collect()
	got := f.month().Instances[0]
	require.EqualValues(t, usagereport.MaxTenants+1, f.rows())
	require.EqualValues(t, 999_900_000_000_010, *got.Totals.EventsIngested.Total)
	require.NotEqual(t, ProblemDamaged, got.Problem)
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

func TestReusedTenantNameIsAnotherTenant(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	f.collect()
	f.publish(t, "2026-12-02", f.at, usagereport.Tenant{Token: "a", Epoch: "2026-12-02T01:00:00Z", EventsIngested: count(1)})
	f.publish(t, "2026-12-01", f.at.Add(time.Hour))
	f.collect()
	tenants, err := f.Tenants(t.Context(), "p", "2026-12", "east", "acme", "", 10)
	require.NoError(t, err)
	require.Len(t, tenants, 2)
	require.EqualValues(t, 10, *tenants[0].Totals.EventsIngested.Total, "a purge at the source does not erase collected usage")
}

func TestUnreachableInstanceKeepsItsValuesAndTheirAge(t *testing.T) {
	f := newFixture(t)
	f.publish(t, "2026-12-01", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(10)})
	f.collect()
	f.at = f.at.Add(time.Hour)
	for want, err := range map[Problem]error{
		ProblemUnreachable: errors.New("dial timeout"),
		ProblemDenied:      apierrors.NewForbidden(schema.GroupResource{}, "x", nil),
		ProblemOff:         apierrors.NewNotFound(schema.GroupResource{}, "x"),
	} {
		f.cluster.err = err
		f.collect()
		got := f.month().Instances[0]
		require.Equal(t, want, got.Problem)
		require.EqualValues(t, 3600, *got.AgeSeconds)
		require.EqualValues(t, 10, *got.Totals.EventsIngested.Total)
	}
	f.cluster.err = nil
	f.docs[usagereport.ConfigMapName("acme", 0)] = []byte("junk")
	f.publish(t, "2026-12-02", f.at, usagereport.Tenant{Token: "a", EventsIngested: count(1)})
	f.collect()
	got := f.month().Instances[0]
	require.Equal(t, ProblemDamaged, got.Problem)
	require.EqualValues(t, 11, *got.Totals.EventsIngested.Total, "a damaged report does not hold back the others")
}

func TestClosedDays(t *testing.T) {
	now := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	for month, want := range map[string]int{"2026-12": 4, "2026-11": 30, "2028-02": 0, "2024-02": 29, "2027-01": 0} {
		days, err := closedDays(month, now)
		require.NoError(t, err)
		require.Len(t, days, want, month)
	}
	for _, month := range []string{"", "2026", "2026-13", "2026-1", "2026-12-01"} {
		_, err := closedDays(month, now)
		require.ErrorIs(t, err, ErrMonth, month)
	}
}
