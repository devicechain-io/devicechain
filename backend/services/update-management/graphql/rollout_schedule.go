// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
)

func (r *UpdateRolloutResolver) StartAt() *string {
	if !r.M.Rollout.StartAt.Valid {
		return nil
	}
	return gqlcore.FormatTime(r.M.Rollout.StartAt.Time)
}

func (r *UpdateRolloutResolver) WaitingUntil() *string {
	at := r.api.RolloutWaitingUntil(r.M.Rollout)
	if at == nil {
		return nil
	}
	return gqlcore.FormatTime(*at)
}
