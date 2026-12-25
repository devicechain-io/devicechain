// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { WidgetDataSource } from '@devicechain/dashboards';
import { createContext } from 'react';

export const DeviceInfoSource = createContext<Pick<WidgetDataSource, 'readDeviceInfo' | 'subscribeDevicePresence'> | undefined>(undefined);
