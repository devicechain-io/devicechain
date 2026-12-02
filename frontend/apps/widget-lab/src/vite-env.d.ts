// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="vite/client" />

// The module the build aliases to the widgets under test (vite.config.ts).
declare module 'widget-lab:entry' {
  import type { ErasedWidgetDefinition } from '@devicechain/widget-sdk';
  export const widgets: readonly ErasedWidgetDefinition[];
}
