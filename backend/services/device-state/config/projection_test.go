// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The projection settings load as written, and an empty document takes the defaults: 4
// writers, batches of up to 64, a 10 ms linger and device affinity off.
func TestProjectionWritersLoad(t *testing.T) {
	cfg := &DeviceStateConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte(`{"projection":{"writers":8,"maxBatch":16,"lingerMillis":5}}`), cfg))
	assert.Equal(t, ProjectionConfiguration{DeviceAffinity: DeviceAffinityOff, Writers: 8, MaxBatch: 16, LingerMillis: intp(5)}, cfg.Projection)
	assert.Equal(t, 5*time.Millisecond, cfg.Projection.Linger())

	cfg = &DeviceStateConfiguration{}
	require.NoError(t, core.LoadConfiguration([]byte(``), cfg))
	assert.Equal(t, ProjectionConfiguration{DeviceAffinity: DeviceAffinityOff, Writers: 4, MaxBatch: 64, LingerMillis: intp(10)}, cfg.Projection)
	assert.Equal(t, 4, DefaultProjectionWriters)
	assert.Equal(t, 64, DefaultProjectionMaxBatch)
}

// projection.writers is bounded by the relational pool it draws from — 20 unless
// rdbConfiguration sets one — the batch settings by the ranges event-management's share, and
// an out-of-range value stops the service, naming it. The edges of each range are accepted.
func TestProjectionWritersAreBounded(t *testing.T) {
	for _, tc := range []struct {
		name, doc, wantErr string
	}{
		{"negative", `{"projection":{"writers":-1}}`, "projection.writers must be at least 1, got -1"},
		{"at the default pool", `{"projection":{"writers":20}}`,
			"projection.writers is 20, but the connection pool holds 20; keep it below 20 so reads are not starved"},
		{"below the default pool", `{"projection":{"writers":19}}`, ""},
		// Defaulting runs before validation, so the same strict pool bound applies
		// when the writer count is omitted.
		{"default writers on a pool of 5", `{"rdbConfiguration":{"maxOpenConnections":5}}`, ""},
		{"default writers on a pool of 4", `{"rdbConfiguration":{"maxOpenConnections":4}}`,
			"projection.writers is 4, but the connection pool holds 4"},
		{"default writers on a pool of 3", `{"rdbConfiguration":{"maxOpenConnections":3}}`,
			"projection.writers is 4, but the connection pool holds 3"},
		{"writers set below a small pool", `{"rdbConfiguration":{"maxOpenConnections":4},"projection":{"writers":3}}`, ""},
		{"negative maxBatch", `{"projection":{"maxBatch":-1}}`, "projection.maxBatch must be between 1 and 64, got -1"},
		{"maxBatch above the cap", `{"projection":{"maxBatch":65}}`, "projection.maxBatch must be between 1 and 64, got 65"},
		{"maxBatch at the cap", `{"projection":{"maxBatch":64}}`, ""},
		{"maxBatch of one", `{"projection":{"maxBatch":1}}`, ""},
		{"negative lingerMillis", `{"projection":{"lingerMillis":-1}}`, "projection.lingerMillis must be between 0 and 1000, got -1"},
		{"lingerMillis above the cap", `{"projection":{"lingerMillis":1001}}`, "projection.lingerMillis must be between 0 and 1000, got 1001"},
		{"lingerMillis at the cap", `{"projection":{"lingerMillis":1000}}`, ""},
		{"negative coalesce window", `{"projection":{"coalesceWindowMillis":-1}}`, "projection.coalesceWindowMillis must be between 0 and 500"},
		{"coalesce window above the cap", `{"projection":{"coalesceWindowMillis":501}}`, "projection.coalesceWindowMillis must be between 0 and 500"},
		{"coalesce window at the cap", `{"projection":{"coalesceWindowMillis":500}}`, ""},
		{"coalesce window off", `{"projection":{"coalesceWindowMillis":0}}`, ""},
		{"a misspelled key", `{"projection":{"workers":8}}`, `unknown field "workers"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := core.LoadConfiguration([]byte(tc.doc), &DeviceStateConfiguration{})
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			if assert.Error(t, err) {
				assert.Contains(t, err.Error(), tc.wantErr)
			}
		})
	}
}

func intp(n int) *int { return &n }

// The linger defaults to 10 ms, and an EXPLICIT 0 stays 0: it is a pointer so that "not set"
// and "off" can be told apart, and a default that swallowed the 0 would make the wait
// impossible to turn off.
func TestTheDefaultProjectionLingers(t *testing.T) {
	for _, tc := range []struct {
		name string
		doc  string
		want time.Duration
	}{
		{"unset", `{}`, 10 * time.Millisecond},
		{"unset beside other settings", `{"projection":{"writers":4}}`, 10 * time.Millisecond},
		{"null", `{"projection":{"lingerMillis":null}}`, 10 * time.Millisecond},
		{"an explicit zero", `{"projection":{"lingerMillis":0}}`, 0},
		{"set", `{"projection":{"lingerMillis":3}}`, 3 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &DeviceStateConfiguration{}
			require.NoError(t, core.LoadConfiguration([]byte(tc.doc), cfg))
			require.NotNil(t, cfg.Projection.LingerMillis, "the load must leave the linger set")
			assert.Equal(t, tc.want, cfg.Projection.Linger())
		})
	}

	// A value built in code and never defaulted reads the same way a loaded one does.
	assert.Equal(t, 10*time.Millisecond, ProjectionConfiguration{}.Linger())
	assert.Equal(t, time.Duration(0), ProjectionConfiguration{LingerMillis: intp(0)}.Linger())
	var p ProjectionConfiguration
	p.ApplyDefaults()
	assert.Equal(t, DefaultProjectionLingerMillis, *p.LingerMillis)
	zero := ProjectionConfiguration{LingerMillis: intp(0)}
	zero.ApplyDefaults()
	assert.Equal(t, 0, *zero.LingerMillis, "ApplyDefaults must not overwrite an explicit 0")
}
