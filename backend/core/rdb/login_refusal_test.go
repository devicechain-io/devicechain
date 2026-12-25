// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRuntimeLoginRefusalDiagnostic(t *testing.T) {
	for _, code := range []string{"28P01", "28000"} {
		t.Run(code, func(t *testing.T) {
			cause := &pgconn.PgError{Code: code}
			wrapped := fmt.Errorf("connect: %w", cause)
			mgr := verifyOnlyManager(nil)
			err := mgr.postgresConnectError("restored_automation", wrapped)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `the database login "restored_automation" was refused (absent, disabled or wrong password)`)
			assert.Contains(t, err.Error(), "`dcctl upgrade` recreates it")
			assert.ErrorIs(t, err, cause)
			mgr.Mode = ModeOwner
			assert.Same(t, wrapped, mgr.postgresConnectError("owner", wrapped))
			mgr.Microservice = &core.Microservice{FunctionalArea: "device-management"}
			assert.ErrorContains(t, mgr.postgresConnectError("acme_dm-serve", wrapped), `the database login "acme_dm-serve" was refused`)
		})
	}
	mgr := verifyOnlyManager(nil)
	for _, err := range []error{nil, context.Canceled, errors.New("dial refused"),
		&pgconn.PgError{Code: "53300"}, &pgconn.PgError{Code: "42501"},
		&pgconn.PgError{Code: "3D000"}} {
		assert.Equal(t, err, mgr.postgresConnectError("runtime", err))
	}
}

// Exercise the serving startup path with actual pgx connection errors, rather than
// only the formatter. The retry diagnostic must already name the login and remedy;
// cancel after observing it rather than waiting out the production retry budget.
func TestVerifyOnlyStartNamesRefusedLogin(t *testing.T) {
	for _, code := range []string{"28P01", "28000"} {
		t.Run(code, func(t *testing.T) {
			logs := logSink.Capture(t)
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			t.Cleanup(func() { _ = ln.Close() })
			go func() {
				for {
					conn, err := ln.Accept()
					if err != nil {
						return
					}
					_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
					backend := pgproto3.NewBackend(conn, conn)
					if _, err := backend.ReceiveStartupMessage(); err == nil {
						backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", Code: code, Message: "login refused"})
						_ = backend.Flush()
					}
					_ = conn.Close()
				}
			}()
			host, portString, err := net.SplitHostPort(ln.Addr().String())
			require.NoError(t, err)
			port, err := strconv.Atoi(portString)
			require.NoError(t, err)
			mgr := verifyOnlyManager(map[string]interface{}{
				"hostname": host, "port": port, "username": "restored_automation",
			})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- mgr.ExecuteInitialize(ctx) }()
			require.Eventually(t, func() bool {
				return strings.Contains(logs.String(), "Infrastructure dependency not ready; retrying.")
			}, 5*time.Second, 10*time.Millisecond)
			cancel()
			require.ErrorIs(t, <-done, context.Canceled)
			assert.Contains(t, logs.String(), `the database login \"restored_automation\" was refused (absent, disabled or wrong password)`)
			assert.Contains(t, logs.String(), "`dcctl upgrade` recreates it")
			assert.Contains(t, logs.String(), "SQLSTATE "+code)
			assert.Nil(t, mgr.Database, "a refused start must not expose a database handle")
		})
	}
}
