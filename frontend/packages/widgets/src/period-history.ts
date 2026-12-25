// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { WidgetDescriptor } from '@devicechain/dashboards';

import { builtinWidgetDescriptors } from './builtin-descriptors';

// Only a built-in descriptor that declares seriesType reads bucket history for bars, areas and
// comparisons. A registered widget that declares its own seriesType keeps its measurement stream.
// Decided from the built-in descriptors' data, never from a widget id.
export function readsPeriodHistory(descriptor: WidgetDescriptor): boolean {
  return 'seriesType' in descriptor.options &&
    Object.values(builtinWidgetDescriptors).some((builtin) => builtin === descriptor || builtin.id === descriptor.id);
}
