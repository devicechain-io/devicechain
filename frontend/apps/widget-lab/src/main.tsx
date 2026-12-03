// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { widgets } from 'widget-lab:entry';

import { Lab } from './Lab';

const el = document.getElementById('widget-lab');
if (el) {
  createRoot(el).render(
    <StrictMode>
      <Lab widgets={widgets} />
    </StrictMode>,
  );
}
