// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/control"
)

// servedOriginClass serves a stored origin class: the class when it was recorded, null when it was
// not. 🔴 NEVER the OPTIMIZATION that control.Parse answers for an unrecorded row: that is a
// plausible value standing in for a missing one, and reading a missing class as the lowest is an
// admission rule, not a display rule.
func servedOriginClass(stored sql.NullString) *string {
	c, recorded := control.Parse(stored)
	if !recorded {
		return nil
	}
	s := string(c)
	return &s
}

// OriginClass is how the platform classified the command's arrival; null when it was not recorded.
// Any caller who can read the command reads it: it names no principal and no rule.
func (r *CommandResolver) OriginClass() *string { return servedOriginClass(r.M.OriginClass) }

// OriginClass is how the platform classified the batch's arrival; null when it was not recorded.
func (r *CommandBatchResolver) OriginClass() *string { return servedOriginClass(r.M.OriginClass) }
