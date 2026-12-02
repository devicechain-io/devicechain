// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The widgets the lab opens on when WIDGET_LAB_ENTRY is not set.
//
// An entry module exports `widgets`: the ErasedWidgetDefinition values (the result of
// defineWidget) a package ships. Point WIDGET_LAB_ENTRY at your own module to load yours:
//
//   WIDGET_LAB_ENTRY=../../../examples/widget-tank-level/src/index.ts npm run widget-lab
//
// The lab composes them with the built-in widgets through the same sealed registry every
// DeviceChain host builds, so a descriptor the registry refuses is reported here, not
// silently dropped.
import type { ErasedWidgetDefinition } from '@devicechain/widget-sdk';
import { acmeTankWidget } from '@devicechain/host-widgets/fixtures/acme-tank';

import { contextProbeWidget } from './probe-widget';

export const widgets: readonly ErasedWidgetDefinition[] = [acmeTankWidget, contextProbeWidget];
