// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { TypedDocument } from '@devicechain/client';

import type { DeviceInfo } from '../types';

export const DEVICE_INFO_QUERY = `
  query DashboardDeviceInfo($tokens: [String!]!) {
    devicesByToken(tokens: $tokens) {
      token
      name
      description
      externalId
      deviceType { token name }
      metadata
      installedPosition { latitude longitude }
      positionWithheld
    }
  }
` as unknown as TypedDocument<{ devicesByToken: DeviceInfo[] }, { tokens: string[] }>;

export const DEVICE_INFO_ANCHORS_QUERY = `
  query DashboardDeviceInfoAnchors($deviceTokens: [String!]!) {
    deviceScopeAnchors(deviceTokens: $deviceTokens) { deviceToken anchors }
  }
` as unknown as TypedDocument<
  { deviceScopeAnchors: Array<{ deviceToken: string; anchors: string[] }> },
  { deviceTokens: string[] }
>;
