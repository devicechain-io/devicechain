// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture

package ownerqual

import (
	"context"
	"testing"

	j "github.com/devicechain-io/dc-microservice/controljournal"
)

// Owned binds ctx to a fresh owner process as the renewal request does, so that
// its steps pass an enforcing build's placement check. release returns the
// transport holding the release that writes of an ENFORCE tenant then ask for.
func Owned(t testing.TB, ctx context.Context, api j.OwnerAPI, op *j.OwnerOperation) (bound context.Context, release func() *j.OwnerTransport) {
	t.Helper()
	o := New(t, op.Boot)
	o.Table.Generation = uint64(op.PlacementEpoch)
	bound = o.Bind(t, ctx, op)
	return bound, func() *j.OwnerTransport {
		tr := j.NewOwnerTransport(o.OwnerProcess, api)
		tr.OwnerServerForTest(t, o.Table)
		tr.InstallReleaseForTest(t, bound)
		return tr
	}
}
