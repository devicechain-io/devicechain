// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"

	"github.com/devicechain-io/dc-automation/model"
)

// readIntentJournal is the guarded, in-process entry point for journal reads.
func (r *SchemaResolver) readIntentJournal(ctx context.Context, token string, after *model.JournalPosition, first int) (*model.JournalPage, error) {
	api, err := r.intentReader(ctx)
	if err != nil {
		return nil, err
	}
	return api.ReadJournal(ctx, token, after, first)
}
