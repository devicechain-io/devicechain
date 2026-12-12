// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	putest "github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuildApisWiresDelegatedAlarmAuthority(t *testing.T) {
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		assert.Equal(t, "/graphql", req.URL.Path)
		assert.Equal(t, "Bearer console-bearer", req.Header.Get("Authorization"))
		_, _ = io.WriteString(w, `{"data":{"delegatedAlarmAckProposalAuthority":null}}`)
	}))
	defer peer.Close()

	host, port := startEmbeddedNats(t)
	nmgr := startNatsManager(t, host, port, fmt.Sprintf("delegatedackwiring%d", time.Now().UnixNano()))
	addr := peer.Listener.Addr().(*net.TCPAddr)
	um := &nmgr.Microservice.InstanceConfiguration.Infrastructure.UserManagement
	um.Hostname, um.Port = addr.IP.String(), uint32(addr.Port)
	api, _, err := buildApis(nmgr, &rdb.RdbManager{Database: putest.NewSQLiteDB(t, credentialTables()...)},
		nil, nil, config.NewDeviceManagementConfiguration())
	require.NoError(t, err)
	require.NotNil(t, api.DelegatedAlarmAuthority)
	ctx := auth.WithBearer(auth.WithClaims(t.Context(), &auth.Claims{Username: "proposer@example.com"}), "console-bearer")
	_, err = api.DelegatedAlarmAuthority.AuthorizeDelegatedAlarm(ctx, "acme")
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.EqualValues(t, 1, calls.Load())
}
