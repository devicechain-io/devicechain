// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { WidgetDataSource } from '@devicechain/dashboards';
import { createContext } from 'react';

// The host's source for static-channel widgets that own their reads.
export const WidgetDataSourceContext = createContext<WidgetDataSource | undefined>(undefined);
