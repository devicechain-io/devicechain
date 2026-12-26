// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/** True for an ID whose page would be the create page (`/roles/new`). The router ignores case. */
export const isCreateAddress = (id: string) => id.trim().toLowerCase() === 'new';
