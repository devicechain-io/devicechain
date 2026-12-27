// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Each entry is one history read, and four levels are what a card can label.
export const MAX_FLOW_ENTRIES = 24;
export const MAX_FLOW_LEVELS = 4;
export const FLOW_READINGS = ['amount', 'rate', 'total'] as const;
export type FlowReading = (typeof FLOW_READINGS)[number];
