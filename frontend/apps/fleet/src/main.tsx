// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@fontsource-variable/inter';
import './index.css';
import './i18n/config';
import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { createBrowserRouter, RouterProvider } from 'react-router-dom';
import { routes } from './App';
import { browserSession } from './provider';

const result = new URLSearchParams(location.search).get('signin');
if (result) history.replaceState(null, '', location.pathname);
const session = await browserSession(result);
const router = createBrowserRouter(routes(session));
createRoot(document.getElementById('root')!).render(
  <StrictMode><RouterProvider router={router} /></StrictMode>,
);
