// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext } from 'react';

/** True only for an on-air scene with full effects. Ordinary widgets keep their usual markup. */
export const BroadcastMotionContext = createContext(false);
