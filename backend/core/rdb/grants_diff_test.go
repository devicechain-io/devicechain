// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDiffTreatsATablePrivilegeAsCoveringItsColumns(t *testing.T) {
	want := map[string]bool{columnKey("w", "name", "UPDATE"): true, columnKey("w", "x", "SELECT"): true}
	d := diffPrivileges(want, map[string]bool{tableKey("w", "UPDATE"): true})
	assert.Equal(t, []string{columnKey("w", "x", "SELECT")}, d.Missing, "UPDATE is covered, SELECT is not")
}

func TestForeignGrantStampNeedsAWellFormedStampOfAnotherManifest(t *testing.T) {
	mine, other := minimalManifest("a"), append(minimalManifest("a"), Grant{Table: "t", Privs: []Priv{PrivSelect}})
	assert.True(t, foreignGrantStamp(grantStamp(other), mine))
	for name, c := range map[string]string{
		"own": grantStamp(mine), "empty": "", "ordinary": "notes", "bad hex": grantStampPrefix + "zz",
		"short": grantStampPrefix + "ab",
	} {
		assert.False(t, foreignGrantStamp(c, mine), name)
	}
}
