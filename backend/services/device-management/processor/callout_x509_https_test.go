// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/x509trust"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
	"github.com/stretchr/testify/require"
)

type connectOverride struct {
	model.DeviceManagementApi
	change func(*model.X509Connect)
}

func (a *connectOverride) ResolveX509Connect(ctx context.Context, fp string, now time.Time) (*model.X509Connect, error) {
	found, err := a.DeviceManagementApi.ResolveX509Connect(ctx, fp, now)
	if err == nil {
		a.change(found)
	}
	return found, err
}

// Every refusal is the accepted request with one thing changed, and it is accepted again once
// that thing is put back.
func TestHTTPSCertificateRefusals(t *testing.T) {
	r := newJitRig(t, jitRigOpts{})
	r.device("sensor-001")
	r.device("sensor-002")
	leaf := r.ca.simDevice(t, "SN-1", 24*time.Hour)
	r.pin("c-1", "sensor-001", "maker", leaf)
	db := func(m any, where string, arg any, col string, val any) {
		t.Helper()
		res := r.api.RDB.DB(r.ctx).Model(m).Where(where, arg).Update(col, val)
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}
	check := func(tenant, device string, certs ...string) (bool, error) {
		return r.resp.CheckDeviceCertificate(t.Context(), tenant, &device, certs)
	}
	// The question asked before the event is read. It has no name to get wrong, and refuses for
	// every other reason.
	anyDevice := func(tenant string, certs ...string) bool {
		t.Helper()
		ok, err := r.resp.CheckDeviceCertificate(t.Context(), tenant, nil, certs)
		require.NoError(t, err)
		return ok
	}
	mine := pemsOf(leaf)
	granted := func() {
		t.Helper()
		ok, err := check(r.tenant, "sensor-001", mine...)
		require.NoError(t, err)
		require.True(t, ok, "the control is refused")
		require.True(t, anyDevice(r.tenant, mine...), "the control is refused before its event is read")
	}
	granted()

	unregistered := r.ca.simDevice(t, "SN-2", time.Hour)
	for _, tc := range []struct {
		attack, tenant, device string
		certs                  []string
	}{
		{"a device claiming to be another", r.tenant, "sensor-002", mine},
		{"a certificate used in another tenant", "other-tenant", "sensor-001", mine},
		{"a certificate of the same CA that is not registered", r.tenant, "sensor-001", pemsOf(unregistered)},
		{"no certificate", r.tenant, "sensor-001", nil},
		{"something that is not a certificate", r.tenant, "sensor-001", []string{"not a certificate"}},
		{"no device named", r.tenant, "", mine},
	} {
		ok, err := check(tc.tenant, tc.device, tc.certs...)
		require.NoError(t, err, tc.attack)
		require.False(t, ok, tc.attack)
		wrongName := tc.tenant == r.tenant && len(tc.certs) == 1 && tc.certs[0] == mine[0]
		require.Equal(t, wrongName, anyDevice(tc.tenant, tc.certs...), "%s, asked without a name", tc.attack)
	}
	require.EqualValues(t, 1, r.rows().credentials, "a check over HTTPS registers nothing")

	realApi, realNow, realGate, realFence := r.resp.api, r.resp.now, r.resp.tenantDeleted, r.resp.tenantFenced
	for attack, step := range map[string]struct{ do, undo func() }{
		"a revoked certificate": {func() { r.revokeCert(leaf) }, func() { r.unrevokeCert(leaf) }},
		"an expired certificate": {func() { r.resp.now = func() time.Time { return time.Now().Add(25 * time.Hour) } },
			func() { r.resp.now = realNow }},
		"a disabled credential": {func() { db(&model.DeviceCredential{}, "token = ?", "c-1", "enabled", false) },
			func() { db(&model.DeviceCredential{}, "token = ?", "c-1", "enabled", true) }},
		"a disabled trust anchor": {func() { db(&model.DeviceTrustAnchor{}, "token = ?", "maker", "enabled", false) },
			func() { db(&model.DeviceTrustAnchor{}, "token = ?", "maker", "enabled", true) }},
		"a disabled device": {func() { db(&model.Device{}, "token = ?", "sensor-001", "disabled_at", time.Now()) },
			func() { db(&model.Device{}, "token = ?", "sensor-001", "disabled_at", nil) }},
		"a replacement certificate its device has not connected with": {
			func() { db(&model.DeviceCredential{}, "token = ?", "c-1", "certificate_renewal_pending", true) },
			func() { db(&model.DeviceCredential{}, "token = ?", "c-1", "certificate_renewal_pending", false) }},
		"a unit that is being replaced": {func() {
			r.resp.api = &connectOverride{realApi, func(c *model.X509Connect) { c.Device.ConnectUnit.Pending = true }}
		}, func() { r.resp.api = realApi }},
		"a deleted tenant": {func() { r.resp.tenantDeleted = func(string) bool { return true } },
			func() { r.resp.tenantDeleted = realGate }},
		"a tenant being erased": {func() {
			r.resp.tenantFenced = func(context.Context, string) error { return rdb.ErrTenantPurged }
		}, func() { r.resp.tenantFenced = realFence }},
	} {
		step.do()
		ok, err := check(r.tenant, "sensor-001", mine...)
		require.NoError(t, err, attack)
		require.False(t, ok, attack)
		require.False(t, anyDevice(r.tenant, mine...), "%s, asked without a name", attack)
		step.undo()
		granted()
	}
}

// A check that could not be made is an error, never a refusal the caller would remember as one.
func TestHTTPSCertificateLookupFailureIsNoAnswer(t *testing.T) {
	r := newJitRig(t, jitRigOpts{})
	r.device("sensor-001")
	leaf := r.ca.simDevice(t, "SN-1", time.Hour)
	r.pin("c-1", "sensor-001", "maker", leaf)
	r.resp.api = &faultyRevocationApi{DeviceManagementApi: r.resp.api, err: errors.New("the database is unreachable")}
	ok, err := r.resp.CheckDeviceCertificate(t.Context(), r.tenant, new("sensor-001"), pemsOf(leaf))
	require.ErrorIs(t, err, errCertificateUndecided)
	require.False(t, ok)

	r = newJitRig(t, jitRigOpts{})
	r.device("sensor-001")
	leaf = r.ca.simDevice(t, "SN-1", time.Hour)
	r.pin("c-1", "sensor-001", "maker", leaf)
	r.resp.tenantFenced = func(context.Context, string) error { return errors.New("the fence could not be read") }
	ok, err = r.resp.CheckDeviceCertificate(t.Context(), r.tenant, new("sensor-001"), pemsOf(leaf))
	require.ErrorIs(t, err, errCertificateUndecided)
	require.False(t, ok)
}

func TestHTTPSCertificateIsRefusedOnOcsp(t *testing.T) {
	outcome := x509trust.OCSPGood
	r := newOcspRig(t, true, &scriptedOcsp{by: func(x509trust.OCSPTarget) (x509trust.OCSPOutcome, ocspclient.Reason) {
		return outcome, ocspclient.ReasonTimeout
	}})
	r.setOcsp(string(x509trust.OCSPRequireCurrent), "http://ocsp.example.com")
	for _, want := range []x509trust.OCSPOutcome{x509trust.OCSPGood, x509trust.OCSPRevoked, x509trust.OCSPNoAnswer} {
		outcome = want
		ok, err := r.resp.CheckDeviceCertificate(t.Context(), r.tenant, new("dev-1"), pemsOf(r.leaf, r.inter))
		require.NoError(t, err)
		require.Equal(t, want == x509trust.OCSPGood, ok, "%v", want)
	}
}
