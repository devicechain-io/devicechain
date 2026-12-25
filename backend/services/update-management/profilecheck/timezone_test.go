// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package profilecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	gqlgo "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// zoneAnswers answers the attribute query by "entityType:entity", and the areas of the devices.
type zoneAnswers struct {
	zones   map[string]string
	anchors map[string][]string
	calls   int
}

func (z *zoneAnswers) Query(_ context.Context, _, _, query string, vars map[string]any, out any) error {
	z.calls++
	answer := map[string]any{}
	if tokens, ok := vars["tokens"].([]string); ok {
		list := []map[string]any{}
		for _, t := range tokens {
			list = append(list, map[string]any{"deviceToken": t, "anchors": z.anchors[t]})
		}
		answer["deviceScopeAnchors"] = list
	}
	for name, v := range vars {
		if entity, ok := v.(string); ok && name != "type" {
			results, known := z.zones[vars["type"].(string)+":"+entity]
			if !known {
				return errors.New("unexpected entity")
			}
			answer[name] = json.RawMessage(`{"results":[` + results + `]}`)
		}
	}
	b, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func TestDeviceTimezones(t *testing.T) {
	const berlin, tokyo = `{"scope":"SERVER","value":"Europe/Berlin"}`, `{"scope":"SHARED","value":"Asia/Tokyo"}`
	const reported = `{"scope":"CLIENT","value":"America/New_York"}`
	z := &zoneAnswers{
		zones: map[string]string{"device:own": tokyo + "," + berlin, "device:reported": reported, "device:two-areas": "", "device:none": "", "device:apart": "",
			"area:a": berlin, "area:b": tokyo, "area:c": ""},
		anchors: map[string][]string{"reported": {"area:b"}, "two-areas": {"customer:c", "area:b", "area:c", "area:a"}, "none": {"area:c"}},
	}
	got, err := New(z, "http://dm/graphql").DeviceTimezones(context.Background(), "acme", []string{"own", "reported", "two-areas", "none", "apart"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"own":       "Europe/Berlin", // the platform's own value wins
		"reported":  "Asia/Tokyo",    // a value the device reports is not one
		"two-areas": "Europe/Berlin", // the first area by token
	}, got)
	require.Equal(t, 3, z.calls, "one request for the devices, one for their areas, one for the areas' zones")

	_, err = New(&zoneAnswers{}, "http://dm/graphql").DeviceTimezones(context.Background(), "acme", []string{"d"})
	require.Error(t, err, "an answer that could not be read is not 'no zone'")
}

// checkedAnswers refuses a query that device-management's own schema and limits would refuse.
type checkedAnswers struct {
	zoneAnswers
	limits *graphql.Schema
	schema *gqlgo.Schema
}

func (c *checkedAnswers) Query(ctx context.Context, url, tenant, query string, vars map[string]any, out any) error {
	if err := c.limits.CheckWork(query, vars); err != nil {
		return err
	}
	var sent map[string]any
	if b, err := json.Marshal(vars); err != nil || json.Unmarshal(b, &sent) != nil {
		return errors.New("variables are not JSON")
	}
	if errs := c.schema.ValidateWithVariables(query, sent); len(errs) > 0 {
		return errs[0]
	}
	return c.zoneAnswers.Query(ctx, url, tenant, query, vars, out)
}

// A step asks for the zones of up to a hundred devices, each of which may be in an area of its own.
func TestDeviceTimezonesStaysWithinTheServersLimits(t *testing.T) {
	sdl, served, err := schemaplane.SDLAt(filepath.Join("..", "..", "device-management", "graphql"), schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served)
	schema, err := gqlgo.ParseSchema(sdl, nil, gqlgo.UseFieldResolvers())
	require.NoError(t, err)
	c := &checkedAnswers{limits: graphql.MustParseSchema(sdl, nil), schema: schema, zoneAnswers: zoneAnswers{zones: map[string]string{}, anchors: map[string][]string{}}}
	var devices []string
	want := map[string]string{}
	for i := range 100 {
		d := fmt.Sprintf("d%d", i)
		devices, want[d] = append(devices, d), "Asia/Tokyo"
		c.zones["device:"+d], c.anchors[d] = "", []string{"area:a" + d}
		c.zones["area:a"+d] = `{"scope":"SHARED","value":"Asia/Tokyo"}`
	}
	got, err := New(c, "http://dm/graphql").DeviceTimezones(context.Background(), "acme", devices)
	require.NoError(t, err)
	require.Equal(t, want, got)
}
