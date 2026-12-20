// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
	"github.com/stretchr/testify/require"
)

type lifecycleCall struct {
	field string
	vars  map[string]any
	reply string
}

type lifecycleQuerier struct {
	t      *testing.T
	schema *graphql.Schema
	calls  []lifecycleCall
	next   int
}

func (q *lifecycleQuerier) Query(ctx context.Context, url, doc string, vars map[string]any, out any) error {
	q.t.Helper()
	require.Less(q.t, q.next, len(q.calls), "unexpected call: %s", doc)
	want := q.calls[q.next]
	q.next++
	require.Contains(q.t, doc, "{"+want.field+"(")
	require.Equal(q.t, want.vars, vars)
	require.Empty(q.t, q.schema.ValidateWithVariables(doc, vars))
	stub := stubQuerier{responses: []string{want.reply}}
	return stub.Query(ctx, url, doc, vars, out)
}

func TestSeedDeviceLifecycle(t *testing.T) {
	const area = "device-management"
	st := newState("probe")
	st.tokens["deviceType"] = "seeded-type"
	st.tokens["device"] = "spine-device"
	schema := servedSchema(t, area, schemaplane.MountTenant)
	tombstone := []lifecycleCall{
		{"createDevice", map[string]any{"req": map[string]any{
			"token": "apiprobe-deleted-device", "deviceTypeToken": "seeded-type",
		}}, `{"createDevice":{"token":"apiprobe-deleted-device"}}`},
		{"deleteDevice", map[string]any{"token": "apiprobe-deleted-device"}, `{"deleteDevice":true}`},
	}
	reset := []lifecycleCall{
		{"createProvisioningProfile", map[string]any{"req": map[string]any{
			"token": "apiprobe-certificate-reset-profile", "provisionKey": "apiprobe-certificate-reset-probe",
			"deviceTypeToken": "seeded-type", "strategy": "CHECK_PRE_PROVISIONED",
			"credentialType": "X509_CERTIFICATE", "enabled": false,
			"trustAnchorToken": "apiprobe-device-trust-anchor",
		}}, `{"createProvisioningProfile":{"profile":{"token":"apiprobe-certificate-reset-profile"}}}`},
		{"createDevice", map[string]any{"req": map[string]any{
			"token": "", "externalId": "apiprobe-certificate-reset-device", "deviceTypeToken": "seeded-type",
			"provisioningProfileToken": "apiprobe-certificate-reset-profile",
		}}, `{"createDevice":{"token":"server-derived-certificate-device"}}`},
		{"resetDeviceCertificates", map[string]any{"deviceToken": "server-derived-certificate-device"}, `{"resetDeviceCertificates":0}`},
	}
	esim := lifecycleCall{"seedDeviceEsim", map[string]any{"req": map[string]any{
		"deviceToken": "spine-device", "iccid": "8947010000123456784",
	}}, `{"seedDeviceEsim":true}`}
	both := append(append([]lifecycleCall{}, tombstone...), reset...)
	all := append(slices.Clone(both), esim)

	for _, tc := range []struct {
		name        string
		useBaseline bool
		omit        []string
		deployed    deployedAreas
		calls       []lifecycleCall
	}{
		{name: "upgraded seed", calls: all},
		{name: "supporting baseline", useBaseline: true, calls: all},
		{name: "pre-inventory baseline", useBaseline: true, omit: []string{"seedDeviceEsim"}, calls: both},
		{name: "v1.11.0 doors absent", useBaseline: true, omit: []string{"seedDeviceEsim", "deviceTokenQuarantine", "resetDeviceCertificates"}},
		{name: "only certificate reset", useBaseline: true, omit: []string{"seedDeviceEsim", "deviceTokenQuarantine"}, calls: reset},
		{name: "only tombstone", useBaseline: true, omit: []string{"seedDeviceEsim", "resetDeviceCertificates"}, calls: tombstone},
		{name: "delete unavailable", useBaseline: true, omit: []string{"seedDeviceEsim", "deleteDevice"}, calls: reset},
		{name: "area undeployed", deployed: deployedAreas{"user-management": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var base *baseline
			if tc.useBaseline {
				var err error
				base, err = loadBaseline(filepath.Join("..", "..", "services"))
				require.NoError(t, err)
				for _, op := range []string{"query", "mutation"} {
					root := base.schemas[area].RootOperationTypes[op].(*ast.ObjectTypeDefinition)
					root.Fields = slices.DeleteFunc(root.Fields, func(f *ast.FieldDefinition) bool {
						return slices.Contains(tc.omit, f.Name)
					})
				}
			}
			q := &lifecycleQuerier{t: t, schema: schema, calls: tc.calls}
			require.NoError(t, seedDeviceLifecycle(context.Background(), q, "http://probe.invalid", base, tc.deployed, st, io.Discard))
			require.Equal(t, len(tc.calls), q.next)
			require.Equal(t, map[string]string{"deviceType": "seeded-type", "device": "spine-device"}, st.tokens)
		})
	}

	t.Run("delete must succeed", func(t *testing.T) {
		calls := append([]lifecycleCall{}, tombstone...)
		calls[1].reply = strings.Replace(calls[1].reply, "true", "false", 1)
		q := &lifecycleQuerier{t: t, schema: schema, calls: calls}
		err := seedDeviceLifecycle(context.Background(), q, "http://probe.invalid", nil, nil, st, io.Discard)
		require.ErrorContains(t, err, "delete")
		require.Equal(t, len(calls), q.next)
	})
}
