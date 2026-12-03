// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-automation/seamclient"
	"github.com/devicechain-io/dc-automation/seamclient/seamtest"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

const (
	seamTenant = "acme"
	seamPerson = "jane@acme.test"
)

func seamTenantCtx() context.Context {
	ctx := core.WithTenant(context.Background(), seamTenant)
	return auth.WithClaims(ctx, &auth.Claims{Tenant: seamTenant, Username: seamPerson, TokenType: auth.TokenTypeAccess})
}

// deviceManagementClient is what wirePeers builds for device-management, with the same query
// option, except that it mints through the shared-secret fake: an area-bound credential cannot be
// mounted in a test.
func deviceManagementClient(t *testing.T, dm *seamtest.DeviceManagement) *svcclient.Seam {
	t.Helper()
	return deviceManagementClientAt(t, dm.URL)
}

func deviceManagementClientAt(t *testing.T, url string) *svcclient.Seam {
	t.Helper()
	mint := seamtest.MintServer(t)
	host, portStr, err := net.SplitHostPort(mint.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)
	c := svcclient.New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
		seamtest.Secret, "automation-wiring-test", []string{string(auth.DeviceRead)}, deviceManagementQuery)
	return &svcclient.Seam{Client: c, URL: url}
}

func sqliteManager(t *testing.T) *rdb.RdbManager {
	t.Helper()
	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	return &rdb.RdbManager{Database: db}
}

func seamSpec(group, value string) string {
	return fmt.Sprintf(`{"target":{"groupToken":%q,"groupVersion":3},"point":{"configKey":"dim"},`+
		`"value":{"valueType":"LONG","value":%q},"class":"SCHEDULE","ceiling":{"maxDevices":2000},`+
		`"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":500,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}`,
		group, value)
}

func versionCount(t *testing.T, m *rdb.RdbManager) int64 {
	t.Helper()
	var n int64
	require.NoError(t, m.Database.WithContext(seamTenantCtx()).Model(&model.IntentVersion{}).Count(&n).Error)
	return n
}

// 🔴 THE INTENT STORE THIS AREA SERVES ASKS DEVICE-MANAGEMENT. intentStore is what
// afterMicroserviceInitialized hands the resolver; given the client wirePeers builds, a publish
// through it reaches the seam over HTTP, with the registered documents, and writes a version. An
// overlap device-management reports is refused, and an older device-management (a rolling upgrade
// from v1.10) is refused DEPENDENCY_UNAVAILABLE with nothing written. The control is the same
// store with no client, which refuses every publish, loudly and without a panic.
func TestTheServedIntentStoreAsksDeviceManagement(t *testing.T) {
	var intersects atomic.Bool
	dm := seamtest.NewDeviceManagement(t, func(r seamtest.Request) seamtest.Reply {
		if r.Field() == "configurationKeyStateDigest" {
			return seamtest.Accepted(3, 5)
		}
		return seamtest.Intersects(intersects.Load())
	})
	m := sqliteManager(t)
	api := intentStore(m, deviceManagementClient(t, dm))
	ctx := seamTenantCtx()

	first, err := api.Create(ctx, model.CreateRequest{Token: "first", Name: "first", Spec: seamSpec("quay-lamps", "40")}, seamPerson)
	require.NoError(t, err)
	_, err = api.Publish(ctx, first.Token, first.DraftDigest.String, seamPerson)
	require.NoError(t, err)
	require.Equal(t, int64(1), versionCount(t, m))
	reqs := dm.Requests()
	require.Len(t, reqs, 1, "one digest; no candidate yet")
	require.Equal(t, seamclient.Documents()[0].Text, reqs[0].Query)
	require.Equal(t, seamTenant, reqs[0].Tenant)

	// A second intent on the same key and class: device-management decides the overlap.
	second, err := api.Create(ctx, model.CreateRequest{Token: "second", Name: "second", Spec: seamSpec("pier-lamps", "41")}, seamPerson)
	require.NoError(t, err)
	intersects.Store(true)
	_, err = api.Publish(ctx, second.Token, second.DraftDigest.String, seamPerson)
	require.Equal(t, model.CodeOverlappingIntent, model.CodeOf(err), "%v", err)
	require.Equal(t, int64(1), versionCount(t, m))

	// A pod of the previous release answers the intersection.
	dm.Respond(func(r seamtest.Request) seamtest.Reply {
		if r.Field() == "configurationKeyStateDigest" {
			return seamtest.Accepted(3, 5)
		}
		return seamtest.OldPod("groupTargetsIntersect")
	})
	_, err = api.Publish(ctx, second.Token, second.DraftDigest.String, seamPerson)
	require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
	require.Equal(t, int64(1), versionCount(t, m), "nothing written on no answer")

	t.Run("control: with no device-management client every publish is refused", func(t *testing.T) {
		bare := intentStore(m, nil)
		before := len(dm.Requests())
		_, err := bare.Publish(ctx, second.Token, second.DraftDigest.String, seamPerson)
		require.Equal(t, model.CodeDependencyUnavailable, model.CodeOf(err), "%v", err)
		require.Len(t, dm.Requests(), before)
	})
}

// A client that could not be built is NO seam, an untyped nil, so PhaseA refuses instead of
// calling through a nil pointer.
func TestNoDeviceManagementClientIsNoSeam(t *testing.T) {
	require.True(t, seamOf(nil) == nil)
	require.True(t, seamOf(&svcclient.Seam{}) == nil)
	require.True(t, intentStore(nil, nil).Seam == nil)
	require.NotNil(t, seamOf(&svcclient.Seam{Client: &svcclient.Client{}, URL: "http://dm"}))
}

// The served resolver's store is intentStore over the device-management client wirePeers built,
// and intentStore is the only place this binary builds the Api. Read from the source, since the
// serving path needs a mounted area credential.
func TestMainServesTheIntentStoreOverTheWiredSeam(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)
	var newApi []string
	served := false
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := fun.X.(*ast.Ident); ok && x.Name == "model" && fun.Sel.Name == "NewApi" {
					newApi = append(newApi, fn.Name.Name)
					require.Len(t, call.Args, 2)
					arg, ok := call.Args[1].(*ast.CallExpr)
					require.True(t, ok, "NewApi's seam is seamOf(...)")
					require.Equal(t, "seamOf", arg.Fun.(*ast.Ident).Name)
				}
			case *ast.Ident:
				if fun.Name == "intentStore" && fn.Name.Name == "afterMicroserviceInitialized" {
					require.Len(t, call.Args, 2)
					sel, ok := call.Args[1].(*ast.SelectorExpr)
					require.True(t, ok)
					require.Equal(t, "w", sel.X.(*ast.Ident).Name)
					require.Equal(t, "device", sel.Sel.Name)
					served = true
				}
			}
			return true
		})
	}
	require.Equal(t, []string{"intentStore"}, newApi)
	require.True(t, served, "afterMicroserviceInitialized serves intentStore(m.Rdb, w.device)")
}
