// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

// Every registered area is coherent, and the listing covers all of them: one chain row per
// migration the area runs, and its legacy rows.
func TestChainIDsCoverEveryAreaTheirChainsRun(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, writeChainIDs(&buf, allAreas()))
	rows := map[string]int{}
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		f := strings.Split(line, "\t")
		require.Len(t, f, 3, line)
		rows[f[0]+" "+f[1]]++
	}
	for _, a := range allAreas() {
		require.Equal(t, len(a.migrations), rows["chain "+a.name], a.name)
		require.Equal(t, max(1, len(a.chain.Legacy())), rows["legacy "+a.name], a.name)
	}
}

func TestChainIDsRefuseAnIncoherentArea(t *testing.T) {
	m := &gormigrate.Migration{ID: "20260101000000"}
	other := &gormigrate.Migration{ID: "20260102000000"}
	chain := migrationreg.NewChain("a", m)
	for name, tc := range map[string]struct {
		a    area
		want string
	}{
		"no chain":        {area{name: "a", migrations: []*gormigrate.Migration{m}}, "has no migration chain"},
		"another's":       {area{name: "b", migrations: []*gormigrate.Migration{m}, chain: chain}, `registered with the migration chain of "a"`},
		"not its chain's": {area{name: "a", migrations: []*gormigrate.Migration{other}, chain: chain}, "not its chain's assembly"},
	} {
		t.Run(name, func(t *testing.T) {
			require.ErrorContains(t, writeChainIDs(&bytes.Buffer{}, []area{tc.a}), tc.want)
		})
	}
	require.ErrorContains(t, writeChainIDs(&bytes.Buffer{}, nil), "no area selected")
}

func TestChainIDsMarkAnEmptyLegacyPrefix(t *testing.T) {
	chain := migrationreg.NewChain("new-area")
	chain.Register(&gormigrate.Migration{ID: "20260101000000"})
	var buf bytes.Buffer
	require.NoError(t, writeChainIDs(&buf, []area{{name: "new-area", chain: chain, migrations: chain.MustAssemble()}}))
	require.Equal(t, "chain\tnew-area\t20260101000000\nlegacy\tnew-area\t\n", buf.String())
}
