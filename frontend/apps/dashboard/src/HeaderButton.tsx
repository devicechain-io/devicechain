// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { Button } from '../../../packages/widgets/src/controls/base';

/** Every button of the viewer's own chrome, so they are all one size. */
export function HeaderButton({
  children,
  onClick,
  disabled,
  primary,
  type = 'button',
  'data-shot': shot,
}: {
  children: ReactNode;
  onClick?: () => void;
  disabled?: boolean;
  primary?: boolean;
  type?: 'button' | 'submit';
  'data-shot'?: string;
}) {
  return (
    <Button
      data-shot={shot}
      type={type}
      onClick={onClick}
      disabled={disabled}
      style={{
        fontSize: 14,
        padding: '6px 14px',
        borderRadius: 6,
        border: '1px solid hsl(var(--input))',
        cursor: disabled ? 'default' : 'pointer',
        opacity: disabled ? 0.5 : 1,
        color: primary ? 'hsl(var(--primary-foreground))' : 'hsl(var(--foreground))',
        background: primary ? 'hsl(var(--primary))' : 'hsl(var(--card))',
        flex: '0 0 auto',
      }}
    >
      {children}
    </Button>
  );
}
