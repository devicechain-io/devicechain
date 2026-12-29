// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ota

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatewayRevisionKeepsExactBytes(t *testing.T) {
	b, err := os.ReadFile("testdata/config/desired/config-revision.json")
	require.NoError(t, err)
	// A valid, noncanonical encoding detects even a digest-preserving re-marshal.
	b = append([]byte(" \n"), bytes.Replace(b, []byte("sample"), []byte(`\u0073ample`), 1)...)
	b = append(b, '\n')
	route := GatewayConfigRoute{SessionID: "session", AssignmentID: "binding", AttemptID: "send-1"}
	wire, err := EncodeGatewayDesired(route, b)
	require.NoError(t, err)
	got, inner, err := DecodeGatewayDesired(wire)
	require.NoError(t, err)
	require.Equal(t, route, got)
	require.Equal(t, b, inner)
	_, _, err = DecodeGatewayReport(wire)
	require.Error(t, err)
}

func TestGatewayReports(t *testing.T) {
	for _, name := range []string{"sync-fresh", "sync", "status-applied", "status-rejected"} {
		b, err := os.ReadFile("testdata/config/valid/" + name + ".json")
		require.NoError(t, err)
		route := GatewayConfigRoute{SessionID: "session", AssignmentID: "binding"}
		if name == "sync-fresh" {
			route.AssignmentID = ""
		}
		wire, err := EncodeGatewayReport(route, b)
		require.NoError(t, err)
		got, inner, err := DecodeGatewayReport(wire)
		require.NoError(t, err)
		require.Equal(t, route, got)
		require.Equal(t, b, inner)
		_, _, err = DecodeGatewayDesired(wire)
		require.Error(t, err)
		if name == "status-applied" {
			route.AssignmentID = ""
			_, err = EncodeGatewayReport(route, b)
			require.Error(t, err)
		}
	}
}

func TestGatewayRefusesFirmware(t *testing.T) {
	update, err := json.Marshal(inventoryReport("v1", "boot"))
	require.NoError(t, err)
	_, err = DecodeDeviceReport(update)
	require.NoError(t, err)
	route := GatewayConfigRoute{SessionID: "s", AssignmentID: "a"}
	wire := fmt.Sprintf(`{"v":1,"sessionId":"s","assignmentId":"a","message":"%s"}`, base64.StdEncoding.EncodeToString(update))
	_, _, err = DecodeGatewayReport([]byte(wire))
	require.Error(t, err)
	_, err = EncodeGatewayReport(route, update)
	require.Error(t, err)
	cancel, err := EncodeUpdateCancel("attempt", "assignment")
	require.NoError(t, err)
	route.AttemptID = "send"
	_, err = EncodeGatewayDesired(route, cancel)
	require.Error(t, err)
}

func TestGatewayStrictEnvelope(t *testing.T) {
	sync := []byte(`{"v":1,"kind":"sync","config":{"haveRevision":0}}`)
	msg := base64.StdEncoding.EncodeToString(sync)
	for _, fields := range []string{
		`"v":2,"sessionId":"s"`, `"v":1,"sessionId":"s","sessionId":"x"`,
		`"v":1,"SessionId":"s"`, `"v":1,"sessionId":"s","tenant":"other"`,
		`"v":1,"sessionId":"s","attemptId":null`, `"v":1,"sessionId":"s","assignmentId":null`,
		`"v":1,"sessionId":"s","assignmentId":"a.b"`, `"v":1,"sessionId":"*"`, `"v":1`,
	} {
		_, _, err := DecodeGatewayReport([]byte(`{` + fields + `,"message":"` + msg + `"}`))
		require.Error(t, err, fields)
	}
	wire, err := EncodeGatewayReport(GatewayConfigRoute{SessionID: "s"}, sync)
	require.NoError(t, err)
	_, _, err = DecodeGatewayReport(append(wire, []byte("{}")...))
	require.Error(t, err)
	_, err = EncodeGatewayReport(GatewayConfigRoute{SessionID: "s"}, append(bytes.Repeat([]byte(" "), MaxReportBytes), sync...))
	require.Error(t, err)
}

func TestGatewayDesiredBounds(t *testing.T) {
	route := GatewayConfigRoute{SessionID: "s", AssignmentID: "a", AttemptID: "send"}
	for _, size := range []int{64 << 10, 64<<10 + 1} {
		doc := strings.Repeat("x", size)
		b, err := EncodeConfigRevision(1, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(doc))), doc)
		require.NoError(t, err)
		_, err = EncodeGatewayDesired(route, b)
		if size > 64<<10 {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		for _, bad := range []GatewayConfigRoute{{SessionID: "s", AssignmentID: "a"}, {SessionID: "s", AttemptID: "send"}} {
			_, err = EncodeGatewayDesired(bad, b)
			require.Error(t, err)
		}
		b[len(b)-3] = 'y'
		_, err = EncodeGatewayDesired(route, b)
		require.Error(t, err)
	}
}
