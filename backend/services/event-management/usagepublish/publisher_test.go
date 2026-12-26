// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagepublish

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/incluster"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/usagereport"
)

type memorySlots struct {
	docs   map[int][]byte
	writes int
}

func (m *memorySlots) read(_ context.Context, slot int) ([]byte, string, error) {
	return m.docs[slot], "1", nil
}

func (m *memorySlots) write(_ context.Context, slot int, raw []byte, _ string) error {
	m.writes++
	m.docs[slot] = raw
	return nil
}

func (m *memorySlots) day(t *testing.T, day time.Time) usagereport.Report {
	t.Helper()
	r, err := usagereport.Decode(m.docs[usagereport.Slot(day)], "acme", usagereport.Slot(day))
	require.NoError(t, err)
	return r
}

type fakeUsage struct {
	asked   []time.Time
	events  int64
	open    time.Time // this day is not complete
	silent  bool      // a peer does not answer
	reading func()
}

func (f *fakeUsage) RefreshUsageDimensions(_ context.Context, _ string, from, _ time.Time, _, _ bool) bool {
	f.asked = append(f.asked, from)
	return !f.silent
}

func (f *fakeUsage) TenantEventUsage(_ context.Context, tenant string, from, to time.Time) ([]model.TenantEventUsageDay, error) {
	if f.reading != nil {
		defer f.reading()
	}
	var out []model.TenantEventUsageDay
	for d := from; !d.After(to); d = d.AddDate(0, 0, 1) {
		out = append(out, model.TenantEventUsageDay{TenantId: tenant, Day: d, EventsIngested: f.events, Complete: !d.Equal(f.open)})
	}
	return out, nil
}

func fixture() (*Publisher, *memorySlots, *fakeUsage, *time.Time) {
	now := time.Date(2026, 12, 25, 1, 0, 0, 0, time.UTC)
	slots, usage := &memorySlots{docs: map[int][]byte{}}, &fakeUsage{events: 5}
	return &Publisher{
		instance: "acme", usage: usage,
		tenants: func(context.Context) ([]admission, error) {
			return []admission{{Token: "south"}, {Token: "north"}}, nil
		},
		epoch: func(context.Context, string) (time.Time, error) { return time.Time{}, nil },
		now:   func(context.Context) (time.Time, error) { return now, nil },
		open:  func() (slotStore, func(), error) { return slots, func() {}, nil },
	}, slots, usage, &now
}

func TestPublishWritesEveryClosedDayOnceAndRewritesOnlyChanges(t *testing.T) {
	p, slots, usage, now := fixture()
	yesterday := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	usage.open = yesterday
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, usagereport.Slots, slots.writes)
	got := slots.day(t, yesterday)
	require.Equal(t, "north", got.Tenants[0].Token)
	require.Nil(t, got.Tenants[0].EventsIngested, "an open day is unknown, not zero")
	require.EqualValues(t, 5, *slots.day(t, yesterday.AddDate(0, 0, -61)).Tenants[1].EventsIngested)

	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, usagereport.Slots, slots.writes, "unchanged figures are not written again")
	require.Equal(t, yesterday.AddDate(0, 0, -61), usage.asked[0])
	require.Equal(t, yesterday.AddDate(0, 0, -6), usage.asked[2], "later passes ask for recent days only")

	// The clock goes back. The change waits until it is newer than what a reader has.
	usage.open = time.Time{}
	*now = now.Add(-30 * time.Minute)
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, usagereport.Slots, slots.writes)
	*now = now.Add(time.Hour)
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, usagereport.Slots+1, slots.writes)
	require.True(t, slots.day(t, yesterday).PublishedAt.After(got.PublishedAt))
}

func TestATenantStartsOnTheDayItWasCreated(t *testing.T) {
	p, slots, _, _ := fixture()
	created := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	p.tenants = func(context.Context) ([]admission, error) {
		return []admission{{Token: "old"}, {Token: "young", CreatedAt: created}}, nil
	}
	require.NoError(t, p.publish(t.Context()))
	require.Len(t, slots.day(t, created.AddDate(0, 0, -1).Truncate(24*time.Hour)).Tenants, 1)
	require.Len(t, slots.day(t, created.Truncate(24*time.Hour)).Tenants, 2)
}

func TestTheTenantListIsReadToItsLastPageOrNotAtAll(t *testing.T) {
	var asked []any
	failing := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == auth.ServiceTokenPath {
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "t", ExpiresAt: 1 << 40})
			return
		}
		var body struct{ Variables map[string]any }
		_ = json.NewDecoder(r.Body).Decode(&body)
		asked = append(asked, body.Variables["after"])
		switch {
		case body.Variables["after"] == nil:
			_, _ = io.WriteString(w, `{"data":{"tenantAdmissions":{"entries":[{"token":"north","createdAt":"2026-06-01T08:00:00Z"}],"nextCursor":"n1"}}}`)
		case failing:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			_, _ = io.WriteString(w, `{"data":{"tenantAdmissions":{"entries":[{"token":"south","createdAt":"2026-12-20T08:00:00Z"}],"nextCursor":null}}}`)
		}
	}))
	defer srv.Close()
	host, portText, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.ParseUint(portText, 10, 32)
	require.NoError(t, err)
	um := svcclient.Seam{URL: srv.URL, Client: svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		"s", "event-management", []string{string(auth.TenantRead)})}
	p, slots, _, _ := fixture()
	p.tenants = func(ctx context.Context) ([]admission, error) { return admissions(ctx, um, "acme") }
	failing = true
	require.Error(t, p.publish(t.Context()))
	require.Zero(t, slots.writes)
	failing, asked = false, nil
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, []any{nil, "n1"}, asked)
	require.Len(t, slots.day(t, time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)).Tenants, 1)
	require.Len(t, slots.day(t, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)).Tenants, 2)
}

func TestTheWholeWindowIsAskedForUntilEveryPeerAnswered(t *testing.T) {
	p, _, usage, _ := fixture()
	first := time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC)
	usage.silent = true
	require.NoError(t, p.publish(t.Context()))
	usage.silent = false
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, first, usage.asked[2], "the first pass was not answered")
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, first.AddDate(0, 0, 55), usage.asked[4])
}

func TestAReplicaThatLostTheLockDropsItsOlderSnapshot(t *testing.T) {
	stale, slots, usage, now := fixture()
	yesterday := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	peer, _, corrected, _ := fixture()
	corrected.events = 7
	peer.open = stale.open
	peer.now = func(context.Context) (time.Time, error) { return now.Add(time.Minute), nil }
	usage.reading = func() {
		usage.reading = nil
		require.NoError(t, peer.publish(t.Context()))
	}
	require.NoError(t, stale.publish(t.Context()))
	require.EqualValues(t, 7, *slots.day(t, yesterday).Tenants[0].EventsIngested)
}

func TestADocumentDatedFarAheadIsReplaced(t *testing.T) {
	p, slots, usage, now := fixture()
	yesterday := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	*now = now.AddDate(70, 0, 0)
	require.NoError(t, p.publishDay(t.Context(), slots, usagereport.Report{Instance: "acme", Day: "2026-12-24", Tenants: []usagereport.Tenant{}}, *now))
	*now = now.AddDate(-70, 0, 0)
	usage.events = 6
	require.NoError(t, p.publish(t.Context()))
	require.EqualValues(t, 6, *slots.day(t, yesterday).Tenants[0].EventsIngested)
}

func TestAFarDateIsRepairedWhenTheFiguresAreRight(t *testing.T) {
	p, slots, _, now := fixture()
	yesterday := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	require.NoError(t, p.publish(t.Context()))
	report := slots.day(t, yesterday)
	report.PublishedAt = time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	raw, err := usagereport.Encode(report)
	require.NoError(t, err)
	slots.docs[usagereport.Slot(yesterday)] = raw
	*now = now.Add(time.Hour)
	require.NoError(t, p.publish(t.Context()))
	require.Equal(t, *now, slots.day(t, yesterday).PublishedAt)
	require.Equal(t, usagereport.Slots+1, slots.writes, "the other days keep their date")
}

func TestPublishDropsPurgedTenantsAndKeepsReusedNamesApart(t *testing.T) {
	p, slots, _, now := fixture()
	require.NoError(t, p.publish(t.Context()))
	*now = now.Add(time.Hour)
	cut := time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	p.epoch = func(_ context.Context, tenant string) (time.Time, error) {
		if tenant == "south" {
			return time.Time{}, rdb.ErrTenantPurged
		}
		return cut, nil
	}
	require.NoError(t, p.publish(t.Context()))
	require.Empty(t, slots.day(t, cut.Truncate(24*time.Hour).AddDate(0, 0, -1)).Tenants)
	got := slots.day(t, cut.Truncate(24*time.Hour)).Tenants
	require.Len(t, got, 1)
	require.Equal(t, usagereport.FormatEpoch(cut), got[0].Epoch)
}

func TestPublishFailsWholeWhenATenantCannotBeRead(t *testing.T) {
	p, slots, _, _ := fixture()
	p.epoch = func(_ context.Context, tenant string) (time.Time, error) {
		if tenant == "south" {
			return time.Time{}, errors.New("database unavailable")
		}
		return time.Time{}, nil
	}
	require.ErrorContains(t, p.publish(t.Context()), "south")
	require.Zero(t, slots.writes)
}

func TestConfigMapsReadAndReplaceOneNamedObject(t *testing.T) {
	stored, version := []byte("old"), "7"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/v1/namespaces/dci-acme/configmaps/dc-acme-usage-03", r.URL.Path)
		require.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		if r.Method == http.MethodPatch {
			require.Equal(t, "application/merge-patch+json", r.Header.Get("Content-Type"))
			var patch map[string]map[string]any
			body, _ := io.ReadAll(r.Body)
			require.NoError(t, json.Unmarshal(body, &patch))
			if patch["metadata"]["resourceVersion"] != version {
				w.WriteHeader(http.StatusConflict)
				return
			}
			if patch["binaryData"][usagereport.Key] == nil {
				stored = nil
			}
			version = "8"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"resourceVersion": version},
			"binaryData": map[string][]byte{usagereport.Key: stored}})
	}))
	defer srv.Close()
	mount := t.TempDir()
	for name, body := range map[string]string{"namespace": "dci-acme", "token": "tok\n",
		"ca.crt": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))} {
		require.NoError(t, os.WriteFile(filepath.Join(mount, name), []byte(body), 0o600))
	}
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	host, port, err := net.SplitHostPort(u.Host)
	require.NoError(t, err)
	cluster, err := incluster.Open(func(k string) string {
		return map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}[k]
	}, mount)
	require.NoError(t, err)
	defer cluster.Close()
	store := configMaps{cluster, "acme"}
	raw, at, err := store.read(t.Context(), 3)
	require.NoError(t, err)
	require.Equal(t, "old", string(raw))
	require.NoError(t, store.write(t.Context(), 3, nil, at))
	require.Nil(t, stored, "a nil document empties the slot")
	require.ErrorContains(t, store.write(t.Context(), 3, []byte("x"), at), "409")
	_, err = incluster.Open(func(string) string { return "" }, mount)
	require.Error(t, err)
}

func TestEnabledRefusesATypo(t *testing.T) {
	for value, want := range map[string]bool{"": false, "false": false, "true": true} {
		got, err := Enabled(func(string) string { return value })
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	_, err := Enabled(func(string) string { return strings.ToUpper("true") })
	require.Error(t, err)
}
