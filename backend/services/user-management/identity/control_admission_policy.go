// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-user-management/iam"
)

func (m *Manager) ControlAdmissionPolicy(ctx context.Context, tenant string) (iam.ControlAdmissionPolicyRevision, error) {
	return m.iam.ControlAdmissionPolicy(ctx, tenant)
}

func (m *Manager) SetControlAdmissionPolicy(ctx context.Context, tenant string, requested control.Mode, expected int64,
	actor, reason string) (iam.ControlAdmissionPolicyRevision, error) {
	return m.iam.SetControlAdmissionPolicy(ctx, tenant, requested, expected, actor, reason)
}
