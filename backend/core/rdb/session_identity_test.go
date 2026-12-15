// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestOwnerConnectionIdentity(t *testing.T) {
	const uid = "01234567-89ab-4def-8123-456789abcdef"
	t.Setenv("DC_POD_UID", uid)
	require.Regexp(t, "^[0-9a-f]{12}$", ownerBuild())
	for area, code := range map[string]string{"device-management": "dm", "command-delivery": "cd", "update-management": "ota"} {
		m := rdbFixture(t, nil)
		m.Microservice.FunctionalArea = area
		prefix := "dc1/" + code + "/" + ownerBuild() + "/0123456789ab4def8123456789abcdef/"
		pg := basePg("prefer")
		dsn, err := m.computePostgresDsn(pg)
		require.NoError(t, err)
		require.Equal(t, prefix+"main", parse(t, dsn).RuntimeParams["application_name"])
		u, err := m.computePostgresInstanceDatabaseUrl(pg)
		require.NoError(t, err)
		require.Equal(t, prefix+"maint", parse(t, u).RuntimeParams["application_name"])
		dsn, err = m.computePostgresPoolDsn(pg, "shard")
		require.NoError(t, err)
		cfg, err := pgx.ParseConfig(dsn)
		require.NoError(t, err)
		require.Equal(t, prefix+"shard", cfg.RuntimeParams["application_name"])
		require.NoError(t, evidenceSession(t.Context(), cfg))
		require.Equal(t, prefix+"evidence", cfg.RuntimeParams["application_name"])
		require.LessOrEqual(t, len(prefix+"evidence"), 63)
		m.applyGrantsTo = "runtime"
		require.Equal(t, prefix+"migrate", m.poolParameters("main", map[string]string{"application_name": "override"})["application_name"])
	}
	for _, invalid := range []string{"", "00000000-0000-0000-0000-000000000000", uid + "x", "bad/uid"} {
		t.Setenv("DC_POD_UID", invalid)
		require.Equal(t, "dc1/dm/unattributed/main", ownerParameters("device-management", "main", map[string]string{})["application_name"])
	}
	require.Empty(t, ownerParameters("other", "main", map[string]string{}))
}

// pgx gives BeforeConnect a shallow copy of the pool's config (stdlib's
// connector does `connConfig := *c.ConnConfig`), so every concurrent dial
// sees the same RuntimeParams map. The hook must leave that map untouched;
// run under -race, a write into it is also reported as a data race.
func TestEvidenceSessionLeavesTheSharedConfigAlone(t *testing.T) {
	const stamped = "dc1/dm/0123456789ab/0123456789ab4def8123456789abcdef/shard"
	pool := &pgx.ConnConfig{}
	pool.RuntimeParams = map[string]string{"application_name": stamped}
	// Workers only record; FailNow must run on the test goroutine.
	errs := make([]error, 8)
	names := make([]string, 8)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			dial := *pool
			errs[i] = evidenceSession(t.Context(), &dial)
			names[i] = dial.RuntimeParams["application_name"]
		})
	}
	wg.Wait()
	for i := range errs {
		require.NoError(t, errs[i])
		require.Equal(t, strings.TrimSuffix(stamped, "shard")+"evidence", names[i])
	}
	require.Equal(t, stamped, pool.RuntimeParams["application_name"], "the pool's own config was rewritten")
}
