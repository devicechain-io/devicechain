// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useLayoutEffect, useRef, type ComponentPropsWithoutRef } from 'react';

import { popupStyle } from './popup';

// The dialog supplies modal focus and inertness. The control supplies the surface and backdrop.
export function Modal({ onDismiss, style, ...props }: ComponentPropsWithoutRef<'dialog'> & { onDismiss: () => void }) {
  const ref = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const dialog = ref.current!;
    dialog.showModal();
    return () => dialog.close();
  }, []);
  return <dialog {...props} ref={ref} onCancel={(event) => { event.preventDefault(); onDismiss(); }}
    style={{
      ...popupStyle, margin: 'auto', maxHeight: 'calc(100dvh - 32px)',
      boxShadow: '0 0 0 100vmax #0007', ...style,
    }} />;
}
