// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import "context"

func (r *SchemaResolver) CrashFileConsent(ctx context.Context, args struct{ DeviceToken *string }) (bool, error) {
	return r.GetApi(ctx).CrashConsent(ctx, args.DeviceToken, nil)
}

func (r *SchemaResolver) SetCrashFileConsent(ctx context.Context, args struct {
	DeviceToken *string
	Enabled     bool
}) (bool, error) {
	return r.GetApi(ctx).CrashConsent(ctx, args.DeviceToken, &args.Enabled)
}
