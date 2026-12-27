// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext } from 'react';
import type { ChartNotesSource } from '@devicechain/dashboards';
import type { EventPageReader } from './event-page';
import type { TimeRangeControls } from './time-range-bar';

export const IncidentContext = createContext<{
  setAbsolute?: TimeRangeControls['setAbsolute'];
  readEventPage?: EventPageReader;
  chartNotes?: ChartNotesSource;
}>({});
