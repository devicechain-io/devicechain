// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"math/big"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model/identity"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const crlUrl = "http://crl.example.com/ca.crl"

// fakeCrls serves lists by address; an address it does not know is unreachable.
type fakeCrls struct {
	mu    sync.Mutex
	lists map[string][]byte
	calls int
	// asker is the tenant of the last fetch, empty for the background refresh; busy refuses requests.
	asker string
	busy  bool
	// during runs once, while a request's list is being fetched.
	during func()
}

func (f *fakeCrls) FetchCRL(_ context.Context, url string, _ int) ([]byte, ocspclient.Reason) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.asker = ""
	if raw, ok := f.lists[url]; ok {
		return raw, ocspclient.ReasonNone
	}
	return nil, ocspclient.ReasonUnreachable
}

func (f *fakeCrls) FetchCRLFor(ctx context.Context, tenant, url string, maxBytes int) ([]byte, ocspclient.Reason) {
	if f.busy {
		return nil, ocspclient.ReasonSaturated
	}
	if run := f.during; run != nil {
		f.during = nil
		run()
	}
	raw, reason := f.FetchCRL(ctx, url, maxBytes)
	f.asker = tenant
	return raw, reason
}

func newCrlSourceFixture(t *testing.T) (*revFixture, *fakeCrls) {
	f := newRevFixture(t)
	fake := &fakeCrls{lists: map[string][]byte{}}
	f.api.CrlFetcher = fake
	return f, fake
}

func (f *revFixture) setSource(mutate func(*DeviceRevocationListSourceSetRequest)) (*DeviceRevocationListSource, error) {
	req := &DeviceRevocationListSourceSetRequest{AnchorToken: f.anchor.Token, Url: crlUrl}
	if mutate != nil {
		mutate(req)
	}
	return f.api.SetDeviceRevocationListSource(f.ctx, req)
}

func (f *revFixture) source() DeviceRevocationListSource {
	f.t.Helper()
	all, err := f.api.DeviceRevocationListSourcesOf(f.ctx, f.anchor.ID)
	require.NoError(f.t, err)
	require.Len(f.t, all, 1)
	return all[0]
}

// due makes every source due, as time passing does.
func (f *revFixture) due() {
	f.t.Helper()
	require.NoError(f.t, f.api.RDB.DB(f.ctx).Model(&DeviceRevocationListSource{}).Where("trust_anchor_id = ?", f.anchor.ID).
		Update("next_fetch_at", time.Now().UTC().Add(-time.Second)).Error)
}

func (f *revFixture) mode() x509trust.Mode {
	f.t.Helper()
	m, err := f.freshAnchor().RevocationModeOf()
	require.NoError(f.t, err)
	return m
}

func TestCrlSourceLaterSourceLeavesTheModeAlone(t *testing.T) {
	f, fake := newCrlSourceFixture(t)
	fake.lists[crlUrl] = f.ca.crl(t, crlSpec{number: big.NewInt(1)})
	fake.lists[crlUrl+"2"] = f.ca.crl(t, crlSpec{number: big.NewInt(2)})
	entries := string(x509trust.ModeEntries)
	_, err := f.setSource(func(r *DeviceRevocationListSourceSetRequest) { r.RevocationMode = &entries })
	require.NoError(t, err)
	_, err = f.setSource(func(r *DeviceRevocationListSourceSetRequest) { r.Url += "2" })
	require.NoError(t, err)
	assert.Equal(t, x509trust.ModeEntries, f.mode())
}

func TestCrlSourceIsRefusedWhenItsFirstFetchFails(t *testing.T) {
	f, fake := newCrlSourceFixture(t)
	fake.lists["http://crl.example.com/other.crl"] = newRootCA(t, "Other Root").crl(t, crlSpec{})
	// Served, so that only the check of the request itself refuses the cases that use them.
	for _, url := range []string{crlUrl, "ldap://crl.example.com/ca", "http://user@crl.example.com/ca.crl"} {
		fake.lists[url] = f.ca.crl(t, crlSpec{})
	}
	short, long := int32(identity.MinCrlRefreshSeconds-1), int32(identity.MaxCrlRefreshSeconds+1)
	for name, mutate := range map[string]func(*DeviceRevocationListSourceSetRequest){
		"unreachable":      func(r *DeviceRevocationListSourceSetRequest) { r.Url = "http://crl.example.com/gone.crl" },
		"another CA":       func(r *DeviceRevocationListSourceSetRequest) { r.Url = "http://crl.example.com/other.crl" },
		"not http":         func(r *DeviceRevocationListSourceSetRequest) { r.Url = "ldap://crl.example.com/ca" },
		"with credentials": func(r *DeviceRevocationListSourceSetRequest) { r.Url = "http://user@crl.example.com/ca.crl" },
		"too often":        func(r *DeviceRevocationListSourceSetRequest) { r.RefreshSeconds = &short },
		"too rarely":       func(r *DeviceRevocationListSourceSetRequest) { r.RefreshSeconds = &long },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := f.setSource(mutate)
			requireInvalid(t, err, name)
			all, err := f.api.DeviceRevocationListSourcesOf(f.ctx, f.anchor.ID)
			require.NoError(t, err)
			assert.Empty(t, all)
			assert.Equal(t, x509trust.ModeEntries, f.mode())
		})
	}
}

func TestCrlSourcesPerAnchorAreBounded(t *testing.T) {
	f, fake := newCrlSourceFixture(t)
	lim := DefaultRevocationLimits()
	lim.MaxListsPerAnchor = 1
	require.NoError(t, f.api.SetRevocationLimits(lim))
	fake.lists[crlUrl] = f.ca.crl(t, crlSpec{number: big.NewInt(1)})
	fake.lists[crlUrl+"2"] = f.ca.crl(t, crlSpec{number: big.NewInt(2)})
	_, err := f.setSource(nil)
	require.NoError(t, err)
	_, err = f.setSource(func(r *DeviceRevocationListSourceSetRequest) { r.Url += "2" })
	requireInvalid(t, err, "one more than the limit")
	refresh := int32(600)
	fake.lists[crlUrl] = f.ca.crl(t, crlSpec{number: big.NewInt(3)})
	src, err := f.setSource(func(r *DeviceRevocationListSourceSetRequest) { r.RefreshSeconds = &refresh })
	require.NoError(t, err, "changing the one there is stays possible")
	assert.Equal(t, refresh, src.RefreshSeconds)
	assert.Equal(t, refresh, f.source().RefreshSeconds)
}

func TestCrlSourceIsIsolatedByTenant(t *testing.T) {
	f, fake := newCrlSourceFixture(t)
	fake.lists[crlUrl] = f.ca.crl(t, crlSpec{})
	_, err := f.setSource(nil)
	require.NoError(t, err)
	other := core.WithTenant(context.Background(), "globex")
	all, err := f.api.DeviceRevocationListSourcesOf(other, f.anchor.ID)
	require.NoError(t, err)
	assert.Empty(t, all)
	_, err = f.api.DeleteDeviceRevocationListSource(other, f.anchor.Token, crlUrl)
	require.Error(t, err)
	_, err = f.api.SetDeviceRevocationListSource(other, &DeviceRevocationListSourceSetRequest{AnchorToken: f.anchor.Token, Url: crlUrl})
	require.Error(t, err)

	deleted, err := f.api.DeleteDeviceRevocationListSource(f.ctx, f.anchor.Token, crlUrl)
	require.NoError(t, err)
	assert.True(t, deleted)
	lists, err := f.api.DeviceRevocationListsOf(f.ctx, f.anchor.ID)
	require.NoError(t, err)
	assert.Len(t, lists, 1, "the list stays in force")
}

func TestNextCrlFetch(t *testing.T) {
	now := time.Now().UTC()
	hour := int32(3600)
	assert.Equal(t, now.Add(time.Hour), nextCrlFetch(now, hour, now.Add(24*time.Hour)))
	assert.Equal(t, now.Add(20*time.Minute), nextCrlFetch(now, hour, now.Add(20*time.Minute)), "when the list expires")
	assert.Equal(t, now.Add(crlFetchRetry), nextCrlFetch(now, hour, now.Add(time.Second)), "never in a loop")
}

// A request that cannot succeed whatever the list says is refused before anything is downloaded,
// so a refused request has not put a list in force.
func TestCrlSourceRefusedForItsOwnSettingsFetchesNothing(t *testing.T) {
	f, fake := newCrlSourceFixture(t)
	fake.lists[crlUrl] = f.ca.crl(t, crlSpec{number: big.NewInt(1)})
	bad, long := "SOMETIMES", strings.Repeat("x", maxIssuerChainBytes+1)
	refused := func(name string, stored int, mutate func(*DeviceRevocationListSourceSetRequest)) {
		calls := fake.calls
		_, err := f.setSource(mutate)
		requireInvalid(t, err, name)
		assert.Equal(t, calls, fake.calls, "%s: nothing is downloaded", name)
		lists, err := f.api.DeviceRevocationListsOf(f.ctx, f.anchor.ID)
		require.NoError(t, err)
		assert.Len(t, lists, stored, name)
	}
	refused("an unknown mode", 0, func(r *DeviceRevocationListSourceSetRequest) { r.RevocationMode = &bad })
	refused("a chain that is too long", 0, func(r *DeviceRevocationListSourceSetRequest) { r.IssuerChainPem = &long })

	lim := DefaultRevocationLimits()
	lim.MaxListsPerAnchor = 1
	require.NoError(t, f.api.SetRevocationLimits(lim))
	_, err := f.setSource(nil)
	require.NoError(t, err)
	refused("one source more than the limit", 1, func(r *DeviceRevocationListSourceSetRequest) { r.Url += "2" })
}

// Two requests for the last free place both find it free before their downloads.
func TestCrlSourceLimitHoldsForRequestsAtOnce(t *testing.T) {
	f, fake := newCrlSourceFixture(t)
	lim := DefaultRevocationLimits()
	lim.MaxListsPerAnchor = 1
	require.NoError(t, f.api.SetRevocationLimits(lim))
	fake.lists[crlUrl] = f.ca.crl(t, crlSpec{number: big.NewInt(1)})
	fake.lists[crlUrl+"2"] = f.ca.crl(t, crlSpec{number: big.NewInt(2)})
	fake.during = func() {
		_, err := f.setSource(nil)
		require.NoError(t, err)
	}
	_, err := f.setSource(func(r *DeviceRevocationListSourceSetRequest) { r.Url += "2" })
	requireInvalid(t, err, "the other request took it")
	assert.Contains(t, err.Error(), "already has 1 revocation list sources")
	assert.Contains(t, err.Error(), "was fetched and is stored")
	assert.Equal(t, crlUrl, f.source().Url)
}

// Whether every issuer has a current list can only be judged with this one stored. The refusal
// says that it is.
func TestCrlSourceRefusedAfterItsFetchSaysTheListIsStored(t *testing.T) {
	for name, mode := range map[string]*string{"by default": nil, "asked for": strp(string(x509trust.ModeRequireCurrent))} {
		t.Run(name, func(t *testing.T) {
			f, fake := newCrlSourceFixture(t)
			inter := newPki(t, f.ca, pkiOpts{cn: "Line CA", ca: true})
			_, err := f.api.CreateDeviceCredential(f.ctx, x509Create("c-1", "dev", inter.leaf(t, "SN-1").pem()+inter.pem(), "maker"))
			require.NoError(t, err)
			fake.lists[crlUrl] = f.ca.crl(t, crlSpec{})
			_, err = f.setSource(func(r *DeviceRevocationListSourceSetRequest) { r.RevocationMode = mode })
			requireInvalid(t, err, "the intermediate has no list")
			assert.Contains(t, err.Error(), "was fetched and is stored")
			lists, err := f.api.DeviceRevocationListsOf(f.ctx, f.anchor.ID)
			require.NoError(t, err)
			assert.Len(t, lists, 1)
		})
	}
}
