// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	rc "github.com/devicechain-io/dc-microservice/replaycoverage"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type coverageCA struct {
	cert *x509.Certificate
	der  []byte
	key  ed25519.PrivateKey
}

func newCoverageCA(t *testing.T) coverageCA {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return coverageCA{cert: cert, der: der, key: key}
}

func (ca coverageCA) mount(t *testing.T, uri string, trust []byte, trustFile string) string {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(now.UnixNano()), NotBefore: now.Add(-time.Minute),
		NotAfter: now.Add(time.Hour), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth}}
	if uri != "" {
		u, err := url.Parse(uri)
		require.NoError(t, err)
		leaf.URIs = []*url.URL{u}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, ca.cert, pub, ca.key)
	require.NoError(t, err)
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	dir := t.TempDir()
	for name, block := range map[string]*pem.Block{
		rc.CertFile: {Type: "CERTIFICATE", Bytes: der},
		rc.KeyFile:  {Type: "PRIVATE KEY", Bytes: pkcs8},
		trustFile:   {Type: "CERTIFICATE", Bytes: trust},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600))
	}
	return dir
}

func coverageRoutes(t *testing.T, db *gorm.DB, tenant string) []string {
	t.Helper()
	var rows []model.ReplayCoverageRoute
	require.NoError(t, db.WithContext(core.WithTenant(context.Background(), tenant)).Order("owner, route_key").Find(&rows).Error)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Owner+"/"+r.RouteKey+":"+r.Class)
	}
	return out
}

// The listener drives the real ledger: the census lands under the certificate's owner and the
// request's tenant, another owner cannot retire it, and a request the model refuses reaches the
// owner as a refusal, not an outage.
func TestReplayCoverageServerDrivesTheLedgerAsTheCertificateOwner(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayQuotaAccount{}, &model.ReplayQuotaRegistration{},
		&model.ReplayCoverageInventory{}, &model.ReplayCoverageOwner{}, &model.ReplayCoverageReplica{}, &model.ReplayCoverageReplicaRoute{}, &model.ReplayCoverageRoute{}, &model.ReplayCoverageProof{}))

	owners, ledger := newCoverageCA(t), newCoverageCA(t)
	serverTLS, err := rc.LoadServerTLS(ledger.mount(t, "", owners.der, rc.OwnerCAFile))
	require.NoError(t, err)
	server, err := NewReplayCoverageServer("127.0.0.1:0", "dc", serverTLS, api, coverageTenants{gone: "gone"})
	require.NoError(t, err)
	listener := httptest.NewUnstartedServer(server.Handler)
	listener.TLS = serverTLS
	listener.StartTLS()
	t.Cleanup(listener.Close)

	client := func(owner rc.Owner) *rc.Client {
		c, err := rc.NewClient(listener.URL, owners.mount(t, rc.IdentityScheme+"://dc/"+string(owner), ledger.der, rc.LedgerCAFile), "dc")
		require.NoError(t, err)
		return c
	}
	es, dm := client(rc.OwnerEventSources), client(rc.OwnerDeviceManagement)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	mqtt := rc.Route{Owner: rc.OwnerEventSources, Key: "mqtt", Class: rc.ClassDeviceMQTT}
	revision, err := es.Census(ctx, "acme", []rc.Route{mqtt})
	require.NoError(t, err)
	require.EqualValues(t, 1, revision)
	require.Equal(t, []string{"event-sources/mqtt:device-mqtt"}, coverageRoutes(t, db, "acme"))
	require.Empty(t, coverageRoutes(t, db, "beta"), "a call is scoped to the tenant it names")

	// device-management retiring "mqtt" retires its OWN (absent) route, not event-sources'.
	_, err = dm.RetireRoute(ctx, "acme", "mqtt")
	require.NoError(t, err)
	require.Equal(t, []string{"event-sources/mqtt:device-mqtt"}, coverageRoutes(t, db, "acme"))
	// device-management can still declare a blocker, under its own name.
	_, err = dm.InvalidateRoute(ctx, "acme", rc.Route{Owner: rc.OwnerDeviceManagement, Key: "mqtt", Class: rc.ClassIntegration})
	require.NoError(t, err)
	require.Equal(t, []string{"device-management/mqtt:integration", "event-sources/mqtt:device-mqtt"}, coverageRoutes(t, db, "acme"))

	_, err = es.Census(ctx, "acme", []rc.Route{mqtt, mqtt})
	require.ErrorIs(t, err, rc.ErrInvalidRoute, "the model's own refusal is not retried as an outage")

	_, err = es.Census(ctx, "gone", []rc.Route{mqtt})
	require.ErrorIs(t, err, rc.ErrTenantGone)
	require.Empty(t, coverageRoutes(t, db, "gone"))

	// Retiring a route its replica still declares withdraws the proof, not the route...
	_, err = es.RetireRoute(ctx, "acme", "mqtt")
	require.NoError(t, err)
	require.Equal(t, []string{"device-management/mqtt:integration", "event-sources/mqtt:device-mqtt"}, coverageRoutes(t, db, "acme"))
	// ...and a later process of the same replica (the same pod) supersedes this one, whose
	// census is then a refusal rather than an outage.
	successor := client(rc.OwnerEventSources)
	require.Equal(t, es.Replica().Name, successor.Replica().Name)
	require.Greater(t, successor.Replica().Incarnation, es.Replica().Incarnation)
	_, err = successor.Census(ctx, "acme", []rc.Route{mqtt})
	require.NoError(t, err)
	_, err = es.Census(ctx, "acme", nil)
	require.ErrorIs(t, err, rc.ErrInvalidRoute)
	require.Equal(t, []string{"device-management/mqtt:integration", "event-sources/mqtt:device-mqtt"}, coverageRoutes(t, db, "acme"))
	// The successor departs once it has stopped serving: its routes go.
	_, err = successor.Depart(ctx, "acme")
	require.NoError(t, err)
	require.Equal(t, []string{"device-management/mqtt:integration"}, coverageRoutes(t, db, "acme"))
}

func TestReplayCoverageModelRefusalIsARefusal(t *testing.T) {
	err := coverageError(model.ErrReplayCoverageInvalid)
	require.ErrorIs(t, err, rc.ErrInvalidRoute)
	require.ErrorIs(t, err, model.ErrReplayCoverageInvalid)
	require.NoError(t, coverageError(nil))
	require.NotErrorIs(t, coverageError(context.DeadlineExceeded), rc.ErrInvalidRoute)
}

func TestReplayCoverageServerNeedsTheLedger(t *testing.T) {
	_, err := NewReplayCoverageServer("127.0.0.1:0", "dc", &tls.Config{}, nil, coverageTenants{})
	require.Error(t, err)
}

// coverageTenants is a tenant directory in which every tenant is active except gone, which has
// been deleted.
type coverageTenants struct{ gone string }

func (d coverageTenants) Deleted(tenant string) bool          { return tenant == d.gone }
func (d coverageTenants) GoneOrUnverified(tenant string) bool { return tenant == d.gone }
