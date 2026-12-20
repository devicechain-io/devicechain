// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComponentProps } from 'react';

const variants = {
  default: 'h-10 px-4 bg-primary text-primary-foreground hover:bg-primary/90',
  outline: 'h-10 px-4 border border-input bg-background hover:bg-muted',
  icon: 'p-2 hover:bg-muted',
};

export function Button({ variant = 'default', type = 'button', ...props }: Omit<ComponentProps<'button'>, 'className'> & {
  variant?: keyof typeof variants;
}) {
  return <button {...props} type={type} className={`inline-flex items-center justify-center gap-2 rounded-md text-sm font-medium transition-colors disabled:pointer-events-none disabled:opacity-50 ${variants[variant]}`} />;
}
