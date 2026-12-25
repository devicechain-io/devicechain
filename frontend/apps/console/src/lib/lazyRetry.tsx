// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { lazy as reactLazy, type ComponentType } from 'react';
import { ErrorBoundary } from '@/components/ui/error-boundary';

// React.lazy remembers a rejected import for good, so after one failed chunk load (the files under an
// open tab replaced by an upgrade, a dropped connection) an error boundary's "Try again" would
// re-throw the cached rejection at once and do nothing. This keeps the `lazy` call shape, but the
// component it returns carries its OWN boundary: a failed load shows the normal error with Try again
// and Reload in place of that component only (a drawer's form does not blank the app), and Try again
// builds a fresh lazy component, so the network is asked again. If the files really are gone the same
// error comes back and Reload (a new index.html with the current chunk names) is the remedy.
// `any` is the same generic bound React.lazy itself uses.
export function lazyRetry<C extends ComponentType<any>>(
  load: () => Promise<{ default: C }>,
): C {
  let Inner = reactLazy(load) as unknown as ComponentType<object>;
  // Read at render, not captured: after Try again the boundary mounts its children afresh, and this
  // is what hands them the new lazy component.
  const Current = (props: object) => <Inner {...props} />;
  const Retryable = (props: object) => (
    <ErrorBoundary
      onReset={() => {
        Inner = reactLazy(load) as unknown as ComponentType<object>;
      }}
    >
      <Current {...props} />
    </ErrorBoundary>
  );
  return Retryable as unknown as C;
}
