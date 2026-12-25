// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComponentProps } from 'react';

export function TextField(props: Omit<ComponentProps<'input'>, 'type' | 'className'>) {
  return <input {...props} type="text" className="field" />;
}

// Form data for full-page auth posts and React Router forms. These draw no UI.
export function HiddenField({ name, value }: { name: string; value: string }) {
  return <input type="hidden" name={name} value={value} />;
}
