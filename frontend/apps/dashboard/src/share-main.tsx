// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { configureStrictCsp } from '@devicechain/widget-sdk';
import { createRoot } from 'react-dom/client';
import { useSyncExternalStore } from 'react';

import { SharedDashboard } from './SharedDashboard';
import { takeFragmentCredential } from './share-api';
import './i18n/config';
import './share.css';

// The credential arrives in the URL fragment, which browsers never send to a server and never
// put in a Referer. It is read once into memory and the fragment is then removed from the
// address bar and from this history entry, so a later copy of the address, a screen share or
// the browser's history does not carry it. A reload therefore shows "unavailable": the person
// opens the link they were sent again. The credential is never written to storage.
let entry = { credential: takeFragmentCredential(window.location, window.history), revision: 0 };

function subscribeToFragment(onChange: () => void) {
  // Pasting a different link into the same tab changes only the fragment.
  const listener = () => {
    if (!window.location.hash) return;
    entry = { credential: takeFragmentCredential(window.location, window.history), revision: entry.revision + 1 };
    onChange();
  };
  window.addEventListener('hashchange', listener);
  return () => window.removeEventListener('hashchange', listener);
}

function currentEntry() {
  return entry;
}

function SharePage() {
  const current = useSyncExternalStore(subscribeToFragment, currentEntry);
  return <SharedDashboard key={current.revision} credential={current.credential} />;
}

configureStrictCsp(true);
createRoot(document.getElementById('root')!).render(<SharePage />);
