// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useState, type ComponentPropsWithoutRef, type ReactNode } from 'react';

import { TooltipButton } from './tooltip';

export function Disclosure({ label, tip, children, ...props }: ComponentPropsWithoutRef<'div'> & {
  label: ReactNode;
  tip?: string;
}) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return <div data-disclosure="" {...props}>
    <TooltipButton tip={tip} aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}
      style={{ display: 'inline-flex', alignItems: 'baseline', gap: 6, textAlign: 'start', border: 0, background: 'none', padding: '3px 0' }}>
      <svg aria-hidden="true" width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor"
        style={{ flex: 'none', transform: open ? 'rotate(90deg)' : undefined }}><path d="m4 2 4 4-4 4" /></svg>
      <span>{label}</span>
    </TooltipButton>
    <div id={id} hidden={!open}>{children}</div>
  </div>;
}
