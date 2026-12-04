// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package migrationreg_test

import (
	"strings"
	"testing"

	"github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/rdb/migrationreg"
)

func m(id string) *gormigrate.Migration { return &gormigrate.Migration{ID: id} }

func ids(chain []*gormigrate.Migration) []string {
	out := make([]string, 0, len(chain))
	for _, x := range chain {
		out = append(out, x.ID)
	}
	return out
}

// The control: the legacy prefix keeps its own order, out-of-order IDs included, and the tail
// follows it sorted by ID whatever order it was registered in. Without this, an assembler that
// refused everything would satisfy every negative case below.
func TestAssembleKeepsTheLegacyOrderAndSortsTheTail(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"), m("20270107120000"), m("20261112100000"))
	c.Register(m("20270301000000"))
	c.Register(m("20270201000000"))
	c.Register(m("20270215000000"))
	chain, err := c.Assemble()
	require.NoError(t, err)
	assert.Equal(t, []string{
		"20260101000000", "20270107120000", "20261112100000", // frozen, inversion and all
		"20270201000000", "20270215000000", "20270301000000", // ID order, not registration order
	}, ids(chain))
}

// A chain with nothing registered is its legacy prefix exactly: the same entries, not copies.
func TestAssembleWithNoRegistrationsIsTheLegacyPrefix(t *testing.T) {
	legacy := []*gormigrate.Migration{m("20260101000000"), m("20260102000000")}
	c := migrationreg.NewChain("area", legacy...)
	chain, err := c.Assemble()
	require.NoError(t, err)
	require.Len(t, chain, 2)
	assert.Same(t, legacy[0], chain[0])
	assert.Same(t, legacy[1], chain[1])
}

func TestAssembleRefusesADuplicateWithinTheTail(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"))
	c.Register(m("20270101000000"))
	c.Register(m("20270101000000"))
	_, err := c.Assemble()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `migrations[2] reuses the ID "20270101000000" already taken by migrations[1]`)
}

// A registered migration that reuses a LEGACY ID is caught across the boundary, before the tail
// is sorted or keyed: nothing collapses the two into one.
func TestAssembleRefusesADuplicateAcrossTheBoundary(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"), m("20260102000000"))
	c.Register(m("20260101000000"))
	_, err := c.Assemble()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `migrations[2] reuses the ID "20260101000000" already taken by migrations[0]`)
}

func TestAssembleRefusesEmptyReservedNilAndMalformedIDs(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"))
	c.Register(m(""))
	c.Register(m("SCHEMA_INIT"))
	c.Register(nil)
	c.Register(m("2027010100000"))   // 13 digits
	c.Register(m("x20270101000000")) // prefixed
	_, err := c.Assemble()
	require.Error(t, err)
	msg := err.Error()
	assert.Contains(t, msg, "migrations[1] has an empty ID")
	assert.Contains(t, msg, `migrations[2] uses the ID "SCHEMA_INIT", which gormigrate reserves`)
	assert.Contains(t, msg, "migrations[3] is nil")
	assert.Contains(t, msg, `registered migration "2027010100000" is not a 14-digit UTC timestamp`)
	assert.Contains(t, msg, `registered migration "x20270101000000" is not a 14-digit UTC timestamp`)
	assert.True(t, strings.HasPrefix(msg, "migrationreg: area: "), msg)
}

func TestAssembleRefusesAnEmptyChain(t *testing.T) {
	_, err := migrationreg.NewChain("area").Assemble()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "migration chain is empty")
}

func TestAssembleRequiresRealUTCIDs(t *testing.T) {
	for _, id := range []string{"20270229000000", "20270101240000", "20270101000060"} {
		c := migrationreg.NewChain("area")
		c.Register(m(id))
		_, err := c.Assemble()
		require.ErrorContains(t, err, "not a 14-digit UTC timestamp", id)
	}
}

func TestAssembleAcceptsValidIDsIndependentOfTheRuntimeClock(t *testing.T) {
	c := migrationreg.NewChain("area")
	c.Register(m("99991231235959"))
	chain, err := c.Assemble()
	require.NoError(t, err)
	assert.Equal(t, []string{"99991231235959"}, ids(chain))
}

func TestCheckFrozenAcceptsExplicitlyEmptyLegacyPrefix(t *testing.T) {
	c := migrationreg.NewChain("new area")
	c.Register(m("20260101000000"))
	require.NoError(t, c.CheckFrozen([]byte{}, c.MustAssemble()))
}

// The legacy prefix's high-water mark is its HIGHEST ID, not its last: device-management's
// prefix ends below an ID it already ran. A registration at or below the mark is refused.
func TestAssembleRefusesATailIDThatDoesNotSortAfterThePrefix(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"), m("20270107120000"), m("20261112100000"))
	c.Register(m("20270107120000")) // equal to the mark: also a duplicate
	c.Register(m("20261201000000")) // after the LAST legacy ID, before the highest
	_, err := c.Assemble()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `registered migration "20261201000000" does not sort after the frozen prefix, whose highest ID is "20270107120000"`)
	assert.Contains(t, err.Error(), `migrations[3] reuses the ID "20270107120000" already taken by migrations[1]`)
	assert.NotContains(t, err.Error(), `registered migration "20270107120000"`, "a reused legacy ID is reported once, as a duplicate")

	ok := migrationreg.NewChain("area", m("20260101000000"), m("20270107120000"), m("20261112100000"))
	ok.Register(m("20270107120001"))
	_, err = ok.Assemble()
	require.NoError(t, err)
}

// What an area's init function calls: a fault panics with the area and the reason, so the
// process refuses to start and every test of the package fails.
func TestMustAssemblePanicsNamingTheFault(t *testing.T) {
	c := migrationreg.NewChain("device-management", m("20260101000000"))
	c.Register(m("20260101000000"))
	assert.PanicsWithValue(t,
		`migrationreg: device-management: migrations[1] reuses the ID "20260101000000" already taken by migrations[0]; `+
			`gormigrate refuses the whole chain, so no instance would start`,
		func() { c.MustAssemble() })
}

// A registration after assembly would never run. It panics instead of being dropped.
func TestRegisterAfterAssemblyPanics(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"))
	c.MustAssemble()
	assert.PanicsWithValue(t,
		"migrationreg: area: migration 20270101000000 was registered after the chain was assembled, so it would never "+
			"run; register it from a package-level variable (var _ = MigrationChain.Register(...)), not from an init function",
		func() { c.Register(m("20270101000000")) })
}

func TestRegisterReturnsItsMigration(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"))
	x := m("20270101000000")
	assert.Same(t, x, c.Register(x))
}

func TestCheckFrozenAcceptsTheExactPrefix(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"), m("20260102000000"))
	c.Register(m("20270101000000"))
	chain := c.MustAssemble()
	require.NoError(t, c.CheckFrozen([]byte("20260101000000\n20260102000000\n"), chain))
}

func TestCheckFrozenRefusesAnyChangeToTheLegacyPrefix(t *testing.T) {
	frozen := []byte("20260101000000\n20260102000000\n20260103000000\n")
	cases := map[string]struct {
		legacy []string
		want   string
	}{
		"reordered": {[]string{"20260101000000", "20260103000000", "20260102000000"}, `line 2: frozen "20260102000000", found "20260103000000"`},
		"removed":   {[]string{"20260101000000", "20260102000000"}, `line 3: frozen "20260103000000" is missing`},
		"appended":  {[]string{"20260101000000", "20260102000000", "20260103000000", "20260104000000"}, `line 4: "20260104000000" is not in the frozen list`},
		"inserted":  {[]string{"20260101000000", "20260101120000", "20260102000000", "20260103000000"}, `line 2: frozen "20260102000000", found "20260101120000"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			legacy := make([]*gormigrate.Migration, 0, len(tc.legacy))
			for _, id := range tc.legacy {
				legacy = append(legacy, m(id))
			}
			c := migrationreg.NewChain("area", legacy...)
			err := c.CheckFrozen(frozen, c.MustAssemble())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "the legacy prefix no longer matches its frozen list")
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// The value the area actually hands its RdbManager is checked too, not only the chain's own
// legacy list: a Migrations variable assembled from something else is refused.
func TestCheckFrozenRefusesAnAssembledChainThatDoesNotStartWithThePrefix(t *testing.T) {
	frozen := []byte("20260101000000\n20260102000000\n")
	c := migrationreg.NewChain("area", m("20260101000000"), m("20260102000000"))
	require.ErrorContains(t, c.CheckFrozen(frozen, []*gormigrate.Migration{m("20260101000000")}), "fewer than the 2 of its frozen prefix")
	require.ErrorContains(t, c.CheckFrozen(frozen, []*gormigrate.Migration{m("20260102000000"), m("20260101000000")}), "does not start with its frozen prefix")
	require.ErrorContains(t, c.CheckFrozen(frozen, []*gormigrate.Migration{m("20260101000000"), m("20260102000000")}), "is not the legacy entry itself")
}

// An empty list cannot pin a non-empty prefix; a CRLF checkout of the right list is the same
// list; an unterminated last line is not.
func TestCheckFrozenRefusesAnEmptyListAndReadsCRLFAsLF(t *testing.T) {
	c := migrationreg.NewChain("area", m("20260101000000"))
	chain := c.MustAssemble()
	require.ErrorContains(t, c.CheckFrozen(nil, chain), "the legacy prefix no longer matches")
	require.NoError(t, c.CheckFrozen([]byte("20260101000000\r\n"), chain))
	require.ErrorContains(t, c.CheckFrozen([]byte("20260101000000"), chain), "line endings")
}
