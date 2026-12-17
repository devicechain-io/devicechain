// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@fontsource-variable/inter';
import './index.css';
import './i18n/config';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import { MemorySession } from './provider';

const router = createBrowserRouter(routes(new MemorySession()));
createRoot(document.getElementById('root')!).render(
  <StrictMode><RouterProvider router={router} /></StrictMode>,
);
